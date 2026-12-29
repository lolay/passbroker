// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

// control calls the control API, with a JSON body when there is one.
func (s *server) control(t *testing.T, method, path, body string) *reply {
	t.Helper()
	contentType := ""
	if body != "" {
		contentType = "application/json"
	}
	return s.send(t, request(t, method, s.url+"/_fake/"+path, contentType, body))
}

type answeredAsk struct {
	Meta struct{} `json:"meta"`
	Data gen.Ask  `json:"data"`
}

type controlledSession struct {
	Meta struct{}    `json:"meta"`
	Data gen.Session `json:"data"`
}

type controlState struct {
	Meta struct{}         `json:"meta"`
	Data fakebroker.State `json:"data"`
}

func (s *server) state(t *testing.T) fakebroker.State {
	t.Helper()
	return read[controlState](s.control(t, http.MethodGet, "state", ""), 200).Data
}

func TestControl_PlaysThePerson(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := begin(t, s, map[string]string{"providers": "gcp github"})

	state := s.state(t)
	require.Equal(t, epoch, state.Now)
	require.Len(t, state.Sessions, 1)
	require.Equal(t, gen.AskStatePENDING, state.Sessions[0].Asks[0].State)

	ask := read[answeredAsk](s.control(t, http.MethodPost, "asks/"+m.device.UserCode+":approve",
		`{"providers":["gcp"],"added":["azure"],"grantSeconds":600,"account":"alex"}`), 200).Data
	require.Equal(t, gen.AskStateAPPROVED, ask.State)
	require.Equal(t, []string{"gcp GRANTED", "github DECLINED REMOVED_BY_PERSON", "azure ADDED"}, outcomes(ask.Results))
	require.Equal(t, epoch.Add(10*time.Minute), *ask.Results[0].ExpiresAt)
	m.redeem()

	add := m.ask(`{"kind":"ADD","providers":[{"provider":"github","grantSeconds":60}]}`)
	denied := read[answeredAsk](s.control(t, http.MethodPost, "asks/"+add.ID.String()+":deny", ""), 200).Data
	require.Equal(t, gen.AskStateDENIED, denied.State)

	got := read[controlledSession](s.control(t, http.MethodPost, "sessions/brave-otter/grants/gcp:revoke", ""), 200).Data
	require.Equal(t, gen.GrantStateREVOKED, grantOf(t, got, "gcp").State)

	require.Equal(t, 204, s.control(t, http.MethodPost, "mint-failures", `{"provider":"azure"}`).status)
	m.mint("azure").problem(http.StatusBadGateway, gen.ProblemTypeProviderRefused)
	require.Equal(t, 204, s.control(t, http.MethodDelete, "mint-failures", "").status)
	require.Equal(t, 200, m.mint("azure").status)

	require.Equal(t, 204, s.control(t, http.MethodPost, "refusals",
		`{"reason":"PAUSED_BY_ORG","provider":"azure","organization":"acme"}`).status)
	m.mint("azure").problem(http.StatusForbidden, gen.ProblemTypeGrantNotActive)
	require.Equal(t, 204, s.control(t, http.MethodDelete, "refusals", "").status)
	require.Equal(t, gen.AskStatePENDING, m.ask(`{"kind":"ADD","providers":[{"provider":"azure","grantSeconds":60}]}`).State)

	revoked := read[controlledSession](s.control(t, http.MethodPost, "sessions/brave-otter:revoke", ""), 200).Data
	require.Equal(t, gen.SessionStateREVOKED, revoked.State)

	raw := s.control(t, http.MethodGet, "state", "")
	for _, secret := range []string{m.device.DeviceCode, m.access, m.refresh} {
		require.NotContains(t, string(raw.body), secret)
	}
}

func TestControl_ChoosesWhoRevokes(t *testing.T) {
	t.Parallel()
	for body, by := range map[string]string{"": "PERSON", `{"by":"PERSON"}`: "PERSON", `{"by":"ADMIN"}`: "ADMIN"} {
		t.Run(by+" "+body, func(t *testing.T) {
			t.Parallel()
			s := newServer(t, fakebroker.Options{})
			m := started(t, s, "gcp")
			events := m.watch("")
			events.next()
			require.Equal(t, 200, s.control(t, http.MethodPost, "sessions/brave-otter:revoke", body).status)
			require.Equal(t, by, revokedData(t, events)["revokedBy"])
		})
	}
}

func TestControl_AWrongNumber(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := begin(t, s, map[string]string{"login_hint": "alex"})
	wrong := "10"
	if m.device.Number == wrong {
		wrong = "11"
	}
	ask := read[answeredAsk](s.control(t, http.MethodPost, "asks/"+m.device.UserCode+":approve",
		`{"number":"`+wrong+`"}`), 200).Data
	require.Equal(t, gen.EndReasonNUMBERMISMATCH, *ask.EndReason)
}

func TestControl_Errors(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := begin(t, s, map[string]string{"organization": "globex", "providers": "gcp"})
	code := m.device.UserCode
	for name, tt := range map[string]struct {
		method, path, body string
		status             int
	}{
		"no such ask":        {"POST", "asks/nothing:approve", "", 404},
		"no such method":     {"POST", "asks/" + code + ":expire", "", 404},
		"no method":          {"POST", "asks/" + code, "", 404},
		"not a member":       {"POST", "asks/" + code + ":approve", `{"account":"alex"}`, 403},
		"no such account":    {"POST", "asks/" + code + ":approve", `{"account":"nobody"}`, 422},
		"an unasked one":     {"POST", "asks/" + code + ":approve", `{"account":"sam","providers":["aws"]}`, 422},
		"an unknown member":  {"POST", "asks/" + code + ":approve", `{"provider":"gcp"}`, 422},
		"a wrong type":       {"POST", "asks/" + code + ":approve", `{"providers":"gcp"}`, 422},
		"a null":             {"POST", "asks/" + code + ":approve", `{"account":null}`, 422},
		"a zero grant":       {"POST", "asks/" + code + ":approve", `{"grantSeconds":0}`, 422},
		"not JSON":           {"POST", "asks/" + code + ":approve", `{`, 400},
		"deny with a member": {"POST", "asks/" + code + ":deny", `{"account":"sam"}`, 422},
		"no such session":    {"POST", "sessions/quiet-owl:revoke", "", 404},
		"a pending session":  {"POST", "sessions/brave-otter:revoke", "", 409},
		"a session method":   {"POST", "sessions/brave-otter:end", "", 404},
		"revoke body":        {"POST", "sessions/brave-otter:revoke", `{"from":"MCP"}`, 422},
		"no such revoker":    {"POST", "sessions/brave-otter:revoke", `{"by":"OWNER"}`, 422},
		"revoker type":       {"POST", "sessions/brave-otter:revoke", `{"by":1}`, 422},
		"a grant method":     {"POST", "sessions/brave-otter/grants/gcp:remove", "", 404},
		"a pending grant":    {"POST", "sessions/brave-otter/grants/gcp:revoke", "", 409},
		"no such reason":     {"POST", "refusals", `{"reason":"BUSY"}`, 422},
		"no reason":          {"POST", "refusals", "", 422},
		"reason type":        {"POST", "refusals", `{"reason":1}`, 422},
		"no such provider":   {"POST", "mint-failures", `{"provider":"gpc"}`, 422},
		"provider type":      {"POST", "mint-failures", `{"provider":1}`, 422},
		"unknown path":       {"GET", "nothing", "", 404},
		"wrong verb":         {"GET", "refusals", "", 405},
		"no seconds":         {"POST", "clock:advance", "", 422},
		"negative seconds":   {"POST", "clock:advance", `{"seconds":-1}`, 422},
		"too many seconds":   {"POST", "clock:advance", `{"seconds":999999999999}`, 422},
	} {
		got := s.control(t, tt.method, tt.path, tt.body)
		require.Equal(t, tt.status, got.status, "%s: %s", name, got.body)
		require.Equal(t, "application/problem+json", got.header.Get("Content-Type"), name)
	}
	require.Equal(t, 415, s.send(t, request(t, "POST", s.url+"/_fake/refusals", "text/plain", `{}`)).status)
	require.Equal(t, gen.AskStatePENDING, s.state(t).Sessions[0].Asks[0].State, "nothing answered it")

	read[answeredAsk](s.control(t, http.MethodPost, "asks/"+code+":deny", ""), 200)
	require.Equal(t, 409, s.control(t, http.MethodPost, "asks/"+code+":deny", "").status)
}

func TestControl_Clock(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	got := s.control(t, http.MethodPost, "clock:advance", `{"seconds":90}`)
	require.Equal(t, 200, got.status)
	require.Equal(t, epoch.Add(90*time.Second), s.state(t).Now)

	// Only a clock that can be moved: the binary's real one can't.
	b, err := fakebroker.New(fakebroker.Options{})
	require.NoError(t, err)
	srv := httptest.NewServer(b)
	defer srv.Close()
	running := &server{Broker: b, url: srv.URL}
	require.Equal(t, 404, running.control(t, http.MethodPost, "clock:advance", `{"seconds":90}`).status)
}

// The control API has no credential, so a caller from another machine gets
// nothing, as one could when the broker listens beyond loopback.
func TestControl_LoopbackOnly(t *testing.T) {
	t.Parallel()
	b, err := fakebroker.New(fakebroker.Options{})
	require.NoError(t, err)
	for remote, status := range map[string]int{
		"127.0.0.1:5000": 200, "[::1]:5000": 200,
		"192.168.64.2:5000": 403, "[2001:db8::1]:5000": 403, "nonsense": 403,
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:8787/_fake/state", http.NoBody)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		b.ServeHTTP(rec, req)
		require.Equal(t, status, rec.Code, remote)
	}
}

// A web page the person has open can post to the loopback broker. It names the
// broker's own host, so only what the browser says about the page stops it.
func TestCrossOriginPostsAreRefused(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := begin(t, s, map[string]string{"providers": "gcp"})
	ask := s.state(t).Sessions[0].Asks[0]

	posts := map[string]struct{ path, contentType, body string }{
		"the form": {"/approve", "application/x-www-form-urlencoded",
			"action=approve&via=code&ask=" + ask.ID.String() + "&provider=gcp"},
		"the form's deny": {"/approve", "application/x-www-form-urlencoded", "action=deny&ask=" + ask.ID.String()},
		"approve":         {"/_fake/asks/" + m.device.UserCode + ":approve", "", ""},
		"refusals":        {"/_fake/refusals", "text/plain", `{"reason":"ORG_PAUSED"}`},
		"mint failures":   {"/_fake/mint-failures", "application/json", `{"provider":"gcp"}`},
		"clock":           {"/_fake/clock:advance", "application/json", `{"seconds":900}`},
	}
	origins := map[string]map[string]string{
		"another site":         {"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"},
		"another port":         {"Sec-Fetch-Site": "same-site", "Origin": "http://localhost:3000"},
		"an older browser":     {"Origin": "https://evil.example"},
		"a sandboxed frame":    {"Origin": "null"},
		"fetch metadata alone": {"Sec-Fetch-Site": "cross-site"},
	}
	for name, headers := range origins {
		for post, tt := range posts {
			req := request(t, http.MethodPost, s.url+tt.path, tt.contentType, tt.body)
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			require.Equal(t, http.StatusForbidden, s.send(t, req).status, "%s: %s", name, post)
		}
	}
	state := s.state(t)
	require.Equal(t, epoch, state.Now)
	require.Equal(t, gen.AskStatePENDING, state.Sessions[0].Asks[0].State)

	// The page's own form goes through.
	req := request(t, http.MethodPost, s.url+"/approve", "application/x-www-form-urlencoded",
		"action=approve&via=code&ask="+ask.ID.String()+"&provider=gcp")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", s.url)
	require.Equal(t, http.StatusSeeOther, s.send(t, req).status)
	req = request(t, http.MethodPost, s.url+"/_fake/refusals", "application/json", `{"reason":"ORG_PAUSED"}`)
	req.Header.Set("Origin", strings.ToUpper(s.url[:4])+s.url[4:])
	require.Equal(t, http.StatusNoContent, s.send(t, req).status)
}
