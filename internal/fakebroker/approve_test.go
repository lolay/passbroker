// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker_test

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

// page reads the approve page at a query.
func (s *server) page(t *testing.T, status int, query string) string {
	t.Helper()
	got := s.get(t, "/approve"+query)
	require.Equal(t, status, got.status, "%s", got.body)
	require.Equal(t, "text/html; charset=utf-8", got.header.Get("Content-Type"))
	require.Contains(t, got.header.Get("Content-Security-Policy"), "frame-ancestors 'none'")
	require.Equal(t, "DENY", got.header.Get("X-Frame-Options"))
	require.Contains(t, string(got.body), "fake broker: no real approval")
	return string(got.body)
}

// press submits the page's form.
func (s *server) press(t *testing.T, form url.Values) *reply {
	t.Helper()
	return s.send(t, request(t, http.MethodPost, s.url+"/approve", "application/x-www-form-urlencoded", form.Encode()))
}

// follow is the page a button led to.
func (s *server) follow(t *testing.T, r *reply) string {
	t.Helper()
	require.Equal(t, http.StatusSeeOther, r.status, "%s", r.body)
	return s.page(t, 200, strings.TrimPrefix(r.header.Get("Location"), "/approve"))
}

func (s *server) askOf(t *testing.T) gen.Ask {
	t.Helper()
	sessions := s.Sessions()
	asks := sessions[len(sessions)-1].Asks
	return asks[len(asks)-1]
}

func TestApprovePage_AStartByItsCode(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{NotConnected: []string{"databricks"}})
	require.Contains(t, s.page(t, 200, ""), `name="code"`)

	m := begin(t, s, map[string]string{
		"providers": "gcp github databricks", "local_declines": `[{"provider":"aws","reason":"SIGNED_IN_AS_ANOTHER"}]`,
	})
	complete, found := strings.CutPrefix(m.device.VerificationURIComplete, s.url+"/approve")
	require.True(t, found)
	html := s.page(t, 200, complete)
	for _, want := range []string{
		"brave-otter", m.device.UserCode, "CLAUDE", "lolay/agent-images", "vm (linux/amd64)",
		`name="provider" value="gcp" checked`, `name="provider" value="github" checked`,
		`name="provider" value="databricks" disabled`, "NOT_CONNECTED", "SIGNED_IN_AS_ANOTHER",
		`name="add" value="azure"`, `value="129600">36h (the maximum)`, `value="3600">1h<`,
		`name="action" value="approve"`, `name="action" value="deny"`,
	} {
		require.Contains(t, html, want)
	}
	require.NotContains(t, html, `name="number"`, "having the code is proof enough")
	require.NotContains(t, html, `name="add" value="databricks"`)
	require.Equal(t, gen.AskStatePENDING, s.askOf(t).State, "looking answers nothing")

	// A code typed loosely is the same code.
	require.Contains(t, s.page(t, 200, "?code="+strings.ToLower(strings.ReplaceAll(m.device.UserCode, "-", ""))), "brave-otter")

	done := s.follow(t, s.press(t, url.Values{
		"action": {"approve"}, "ask": {s.askOf(t).ID.String()}, "account": {"acct_alex"},
		"provider": {"gcp"}, "add": {"azure"}, "grant": {"3600"},
	}))
	for _, want := range []string{"APPROVED", "gcp: GRANTED", "github: DECLINED (REMOVED_BY_PERSON)", "azure: ADDED"} {
		require.Contains(t, done, want)
	}
	require.NotContains(t, done, "<form")
	require.Equal(t, epoch.Add(time.Hour), *m.redeem().Results[0].ExpiresAt)

	// Pressing again says it is settled.
	again := s.press(t, url.Values{"action": {"deny"}, "ask": {s.askOf(t).ID.String()}})
	require.Equal(t, http.StatusConflict, again.status)
}

func TestApprovePage_NothingTickedAndDeny(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"approve", "deny"} {
		s := newServer(t, fakebroker.Options{})
		m := begin(t, s, map[string]string{"providers": "gcp"})
		done := s.follow(t, s.press(t, url.Values{"action": {action}, "ask": {m.device.UserCode}}))
		require.Contains(t, done, "gcp: DECLINED (REMOVED_BY_PERSON)")
		m.poll().oauthError(400, gen.OAuthErrorErrorAccessDenied)
	}
}

// What the machine reports reaches the page as text, never as markup.
func TestApprovePage_EscapesTheMachine(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := begin(t, s, map[string]string{"source": strings.Replace(sourceJSON, `"vm"`, `"<script>alert(1)</script>"`, 1)})
	html := s.page(t, 200, "?code="+m.device.UserCode)
	require.NotContains(t, html, "<script>")
	require.Contains(t, html, "&lt;script&gt;")
}

func TestApprovePage_Accounts(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := begin(t, s, map[string]string{"organization": "globex"})
	code := "?code=" + m.device.UserCode
	html := s.page(t, 200, code)
	require.Contains(t, html, `value="acct_sam" selected`, "someone who can answer")
	require.Contains(t, html, `name="action"`)

	alex := s.page(t, 200, code+"&account=alex")
	require.Contains(t, alex, "alex@example.com is not a member of")
	require.NotContains(t, alex, `name="action"`)

	refused := s.press(t, url.Values{"action": {"approve"}, "ask": {m.device.UserCode}, "account": {"acct_alex"}})
	require.Equal(t, http.StatusForbidden, refused.status)
	require.Equal(t, gen.AskStatePENDING, s.askOf(t).State)

	nobody := begin(t, s, map[string]string{"organization": "initech"})
	require.Contains(t, s.page(t, 200, "?code="+nobody.device.UserCode), "Nobody here belongs")
}

func TestApprovePage_APushPicksItsNumber(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	ask := m.ask(`{"kind":"ADD","providers":[{"provider":"github","grantSeconds":60}]}`)
	link := "/approve?ask=" + ask.ID.String()

	home := s.page(t, 200, "")
	require.Contains(t, home, `href="`+link+`"`)
	require.NotContains(t, home, ">"+ask.Number+"<", "the number is the terminal's to show")

	html := s.page(t, 200, "?ask="+ask.ID.String())
	require.Equal(t, 3, strings.Count(html, `name="number"`))
	require.Contains(t, html, `name="number" value="`+ask.Number+`"`)
	require.Contains(t, html, "Signed in as alex@example.com")

	form := url.Values{"action": {"approve"}, "ask": {ask.ID.String()}, "provider": {"github"}}
	missing := s.press(t, form)
	require.Equal(t, http.StatusUnprocessableEntity, missing.status)
	require.Contains(t, string(missing.body), "Pick the number")

	wrong := "10"
	if ask.Number == wrong {
		wrong = "11"
	}
	form.Set("number", wrong)
	done := s.follow(t, s.press(t, form))
	require.Contains(t, done, "NUMBER_MISMATCH")
	require.Contains(t, done, "https://api.passbroker.io/problems/number-mismatch")

	ask = m.ask(`{"kind":"ADD","providers":[{"provider":"github","grantSeconds":60}]}`)
	form.Set("ask", ask.ID.String())
	form.Set("number", ask.Number)
	require.Contains(t, s.follow(t, s.press(t, form)), "github: GRANTED")
}

func TestApprovePage_SignUpFirst(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{Scenarios: []string{"no-account"}})
	m := begin(t, s, map[string]string{"providers": "gcp"})
	code := "?code=" + m.device.UserCode
	html := s.page(t, 200, code)
	require.Contains(t, html, `value="signup"`)
	require.NotContains(t, html, `value="approve"`)

	next := s.press(t, url.Values{"action": {"signup"}, "ask": {m.device.UserCode}})
	require.Equal(t, "/approve"+code, next.header.Get("Location"))
	require.Contains(t, s.follow(t, next), `value="approve"`)
	e := m.poll().oauthError(400, gen.OAuthErrorErrorAuthorizationPending)
	require.Equal(t, 900, *e.ExpiresIn, "a sign-up takes longer")
}

func TestApprovePage_SampleAndErrors(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := begin(t, s, map[string]string{"sample": "true"})
	html := s.page(t, 200, "?code="+m.device.UserCode)
	require.Contains(t, html, "Sample: grants nothing")
	require.NotContains(t, html, `type="checkbox"`)

	require.Contains(t, s.page(t, 404, "?code=NOPE"), "No ask for that code")
	require.Contains(t, s.page(t, 404, "?ask=nothing"), "No ask for that code")

	ref := []string{m.device.UserCode}
	for name, tt := range map[string]struct {
		form   url.Values
		status int
	}{
		"no action":              {url.Values{"ask": ref}, 422},
		"no ask":                 {url.Values{"action": {"deny"}, "ask": {"nothing"}}, 404},
		"a bad grant":            {url.Values{"action": {"approve"}, "ask": ref, "grant": {"lots"}}, 422},
		"a sign-up with no code": {url.Values{"action": {"signup"}, "ask": {"nothing"}}, 404},
	} {
		require.Equal(t, tt.status, s.press(t, tt.form).status, name)
	}
	bad := s.send(t, request(t, http.MethodPost, s.url+"/approve", "application/x-www-form-urlencoded", "%zz"))
	require.Equal(t, http.StatusBadRequest, bad.status)
	require.Contains(t, s.follow(t, s.press(t, url.Values{"action": {"approve"}, "ask": ref})), "APPROVED")
}

// A sample pushed to someone takes its number like any other push.
func TestApprovePage_APushedSample(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := begin(t, s, map[string]string{"sample": "true", "login_hint": "alex"})
	id := s.askOf(t).ID.String()
	require.Contains(t, s.page(t, 200, ""), `href="/approve?ask=`+id+`"`)

	html := s.page(t, 200, "?ask="+id)
	require.Equal(t, 3, strings.Count(html, `name="number"`))
	require.Contains(t, html, `name="number" value="`+m.device.Number+`"`)

	form := url.Values{"action": {"approve"}, "ask": {id}, "number": {m.device.Number}}
	require.Contains(t, s.follow(t, s.press(t, form)), "APPROVED")
}

// Only the code stands in for a push's number, whatever else the form says.
func TestApprovePage_OnlyTheCodeWaivesTheNumber(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := begin(t, s, map[string]string{"providers": "gcp", "login_hint": "alex"})
	id := s.askOf(t).ID.String()

	// The pushed page doesn't hand out the code, however it is asked for.
	for _, query := range []string{"?ask=" + id, "?code=" + id} {
		html := s.page(t, 200, query)
		require.NotContains(t, html, m.device.UserCode, query)
		require.Contains(t, html, `name="number"`, query)
	}
	for _, via := range []string{"", "code", "request"} {
		refused := s.press(t, url.Values{"action": {"approve"}, "via": {via}, "ask": {id}, "provider": {"gcp"}})
		require.Equal(t, http.StatusUnprocessableEntity, refused.status, via)
		require.Contains(t, string(refused.body), "Pick the number", via)
		require.NotContains(t, string(refused.body), m.device.UserCode, via)
	}
	require.Equal(t, gen.AskStatePENDING, s.askOf(t).State)

	typed := strings.ToLower(strings.ReplaceAll(m.device.UserCode, "-", ""))
	html := s.page(t, 200, "?code="+typed)
	require.Contains(t, html, `name="ask" value="`+typed+`"`)
	require.NotContains(t, html, `name="number"`)
	form := url.Values{"action": {"approve"}, "ask": {typed}, "provider": {"gcp"}}
	require.Contains(t, s.follow(t, s.press(t, form)), "gcp: GRANTED")
}

// The wrong numbers can't be worked out from the right one, and stay put.
func TestApprovePage_WrongNumbersAreDrawn(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{Random: seeded(3)})
	m := started(t, s, "gcp")
	radio := regexp.MustCompile(`name="number" value="([0-9]+)"`)
	predictable := 0
	const asks = 5
	for range asks {
		ask := m.ask(`{"kind":"ADD","providers":[{"provider":"github","grantSeconds":60}]}`)
		query := "?ask=" + ask.ID.String()
		var offered []string
		for _, found := range radio.FindAllStringSubmatch(s.page(t, 200, query), -1) {
			offered = append(offered, found[1])
		}
		require.Len(t, offered, 3)
		require.IsIncreasing(t, offered)
		require.Contains(t, offered, ask.Number)
		for _, number := range offered {
			require.Contains(t, s.page(t, 200, query), `value="`+number+`"`, "a reload offers the same")
		}

		n, err := strconv.Atoi(ask.Number)
		require.NoError(t, err)
		guess := []string{ask.Number, strconv.Itoa((n-10+31)%90 + 10), strconv.Itoa((n-10+62)%90 + 10)}
		slices.Sort(guess)
		if slices.Equal(offered, guess) {
			predictable++
		}
		_, err = s.Deny(ask.ID.String())
		require.NoError(t, err)
	}
	require.Less(t, predictable, asks)
}

func TestApprovePage_SignUpKeepsTheAccount(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{Scenarios: []string{"no-account"}})
	m := begin(t, s, map[string]string{"providers": "gcp", "organization": "globex"})
	code := m.device.UserCode
	require.Contains(t, s.page(t, 200, "?code="+code+"&account=acct_sam"), `name="account" value="acct_sam"`)

	next := s.press(t, url.Values{"action": {"signup"}, "ask": {code}, "account": {"acct_alex"}})
	require.Equal(t, "/approve?account=acct_alex&code="+code, next.header.Get("Location"))
	require.Contains(t, s.follow(t, next), `value="acct_alex" selected`)

	// Signing up by an ask's id doesn't turn it into the code.
	other := begin(t, s, map[string]string{"providers": "gcp"})
	id := s.askOf(t).ID.String()
	next = s.press(t, url.Values{"action": {"signup"}, "ask": {id}})
	require.Equal(t, "/approve?ask="+id, next.header.Get("Location"))
	require.NotContains(t, s.follow(t, next), `value="`+other.device.UserCode+`"`)
}
