// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

func TestGetSession_ETag(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp github")
	first := m.call(http.MethodGet, sessionPath, "")
	tag := first.header.Get("ETag")
	require.Regexp(t, `^"[^"]+"$`, tag)

	conditional := func(header string) *reply {
		req := m.request(http.MethodGet, sessionPath, "")
		req.Header.Set("If-None-Match", header)
		return s.send(t, req)
	}
	for _, header := range []string{tag, "W/" + tag, `"other", ` + tag, "*"} {
		got := conditional(header)
		require.Equal(t, http.StatusNotModified, got.status, header)
		require.Empty(t, got.body)
		require.Equal(t, tag, got.header.Get("ETag"))
	}
	require.Equal(t, http.StatusOK, conditional(`"other"`).status)

	require.NoError(t, s.RevokeGrant("brave-otter", "gcp"))
	changed := conditional(tag)
	require.Equal(t, http.StatusOK, changed.status)
	require.NotEqual(t, tag, changed.header.Get("ETag"))
}

func TestGetSession_StillAnswersWhenOver(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	require.NoError(t, s.RevokeSession("brave-otter", fakebroker.Revocation{From: gen.SessionRevokedEventRevokedFromCONSOLE}))
	got := m.session()
	require.Equal(t, gen.SessionStateREVOKED, got.State)
	require.Equal(t, epoch, *got.EndedAt)
	require.Equal(t, gen.GrantStateREVOKED, got.Grants[0].State)
	require.Nil(t, got.RevokedReason, "a person did it")
	require.Nil(t, got.HelpURL)
	require.Nil(t, got.Grants[0].RevokedReason)

	over := m.mint("gcp").problem(http.StatusForbidden, gen.ProblemTypeSessionOver)
	require.Nil(t, over.RevokedReason)
	m.call(http.MethodGet, sessionPath+"/events", "").problem(http.StatusForbidden, gen.ProblemTypeSessionOver)
	s.clock.Advance(10 * time.Minute)
	m.call(http.MethodGet, sessionPath, "").problem(http.StatusUnauthorized, gen.ProblemTypeAboutBlank)
}

func TestSession_EndsWithItsLastGrant(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	started(t, s, "gcp github")
	now := func() gen.Session { return s.Sessions()[0].Session }

	require.NoError(t, s.RevokeGrant("brave-otter", "gcp"))
	require.NoError(t, s.RevokeGrant("brave-otter", "github"))
	require.ErrorIs(t, s.RevokeGrant("brave-otter", "github"), fakebroker.ErrNotFound)
	require.NoError(t, s.RemoveGrant("brave-otter", "gcp"))
	require.NoError(t, s.RemoveGrant("brave-otter", "github"))
	require.Empty(t, now().Grants)
	s.clock.Advance(30*time.Minute - time.Microsecond)
	require.Equal(t, gen.SessionStateACTIVE, now().State, "a provider can still be added back")
	s.clock.Advance(time.Hour)
	require.Equal(t, gen.SessionStateENDED, now().State)
	require.Equal(t, epoch.Add(30*time.Minute), *now().EndedAt, "when it was due, not when it was seen")
	require.ErrorIs(t, s.RevokeSession("brave-otter", fakebroker.Revocation{From: gen.SessionRevokedEventRevokedFromMCP}), fakebroker.ErrSettled)
}

func TestSession_AThirtySixHourGrant(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	m.start(map[string]string{"providers": "gcp aws", "grant_seconds": "129600"})
	_, err := s.Approve(m.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)
	got := m.redeem()
	require.Equal(t, epoch.Add(36*time.Hour), grantOf(t, got.Session, "gcp").ExpiresAt)
	require.Equal(t, epoch.Add(12*time.Hour), grantOf(t, got.Session, "aws").ExpiresAt, "its own maximum")

	s.clock.Advance(12 * time.Hour)
	m.access = read[gen.TokenResponse](m.renew(), http.StatusOK).AccessToken
	m.mint("aws").problem(http.StatusForbidden, gen.ProblemTypeGrantNotActive)
	require.Equal(t, http.StatusOK, m.mint("gcp").status)
	s.clock.Advance(24 * time.Hour)
	require.Equal(t, gen.SessionStateENDED, s.Sessions()[0].Session.State)
	require.Equal(t, gen.GrantStateLAPSED, s.Sessions()[0].Session.Grants[0].State)
}

func TestCreateAsk_AddThenExtend(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")

	made := m.createAsk("key-1", `{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":7200}]}`)
	ask := read[gen.AskEnvelope](made, http.StatusCreated).Data
	require.Equal(t, sessionPath+"/asks/"+ask.ID.String(), made.header.Get("Location"))
	require.Regexp(t, `^[1-9][0-9]$`, ask.Number)
	require.Equal(t, gen.Ask{
		ID: ask.ID, Kind: gen.AskKindADD, State: gen.AskStatePENDING, Number: ask.Number,
		Providers: []gen.AskProvider{{Provider: "aws", GrantSeconds: 7200}}, Results: []gen.Result{},
		ExpiresAt: epoch.Add(5 * time.Minute),
	}, ask)
	require.Equal(t, "acct_alex", s.Sessions()[0].PushedTo)

	open := m.createAsk("key-2", `{"kind":"EXTEND","providers":[]}`).problem(http.StatusConflict, gen.ProblemTypeAskPending)
	require.Equal(t, ask.ID, *open.AskID)
	require.Equal(t, ask.Number, *open.Number)

	_, err := s.Approve(ask.ID.String(), fakebroker.Approval{Number: ask.Number, GrantSeconds: 3600})
	require.NoError(t, err)
	require.Equal(t, epoch.Add(time.Hour), grantOf(t, m.session(), "aws").ExpiresAt, "shortened")

	s.clock.Advance(5 * time.Minute)
	extend := m.ask(`{"kind":"EXTEND","providers":[]}`)
	require.Equal(t, []gen.AskProvider{{Provider: "gcp", GrantSeconds: 1800}, {Provider: "aws", GrantSeconds: 1800}}, extend.Providers)
	_, err = s.Approve(extend.ID.String(), fakebroker.Approval{})
	require.NoError(t, err)
	require.Equal(t, epoch.Add(35*time.Minute), grantOf(t, m.session(), "gcp").ExpiresAt)
	require.Equal(t, epoch.Add(time.Hour), grantOf(t, m.session(), "aws").ExpiresAt, "already longer")
}

func TestCreateAsk_AddsBackARevokedProvider(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	require.NoError(t, s.RevokeGrant("brave-otter", "gcp"))
	refused := m.createAsk("e", `{"kind":"EXTEND","providers":[{"provider":"gcp","grantSeconds":60}]}`).
		problem(http.StatusForbidden, gen.ProblemTypeGrantNotActive)
	require.Equal(t, "gcp", *refused.Provider)
	m.createAsk("f", `{"kind":"EXTEND","providers":[]}`).problem(http.StatusUnprocessableEntity, gen.ProblemTypeValidationError)

	ask := m.ask(`{"kind":"ADD","providers":[{"provider":"gcp","grantSeconds":60}]}`)
	_, err := s.Approve(ask.ID.String(), fakebroker.Approval{})
	require.NoError(t, err)
	require.Len(t, m.session().Grants, 1)
	require.Equal(t, gen.GrantStateGRANTED, m.session().Grants[0].State)
	s.clock.Advance(time.Minute)
	require.Equal(t, gen.SessionStateENDED, m.session().State, "the replaced grant no longer counts")
}

func TestCreateAsk_Idempotency(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	const body = `{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`
	made := m.createAsk(`"abc"`, body)
	require.Equal(t, http.StatusCreated, made.status)

	replay := m.createAsk("abc", `{ "providers": [ {"grantSeconds":60, "provider":"aws"} ], "kind": "ADD" }`)
	require.Equal(t, http.StatusSeeOther, replay.status, "the same request, spelled otherwise")
	require.Empty(t, replay.body)
	require.Equal(t, made.header.Get("Location"), replay.header.Get("Location"))
	require.Len(t, s.Sessions()[0].Asks, 2)
	m.createAsk("abc", strings.Replace(body, "60", "61", 1)).
		problem(http.StatusUnprocessableEntity, gen.ProblemTypeIdempotencyKeyReused)

	for _, key := range []string{"", `"`, `""`, "a b", `a"b`, `a\b`, strings.Repeat("k", 256)} {
		p := m.createAsk(key, body).problem(http.StatusBadRequest, gen.ProblemTypeIdempotencyKeyMalformed)
		require.Equal(t, "Idempotency-Key", *(*p.Errors)[0].Header)
	}
	m.call(http.MethodPost, sessionPath+"/asks", body).
		problem(http.StatusBadRequest, gen.ProblemTypeIdempotencyKeyMalformed)

	other := started(t, s, "gcp")
	require.Equal(t, http.StatusCreated, other.createAsk("abc", body).status, "a key is one session's")
}

func TestCreateAsk_StrictBody(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	for name, tt := range map[string]struct {
		body     string
		pointers []string
	}{
		"unknown member":         {`{"kind":"EXTEND","providers":[],"a/b":1}`, []string{"#/a~1b"}},
		"member in another case": {`{"Kind":"EXTEND","providers":[]}`, []string{"#/Kind", "#/kind"}},
		"unknown inner member": {
			`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60,"why":""}]}`, []string{"#/providers/0/why"},
		},
		"missing members":   {`{}`, []string{"#/kind", "#/providers"}},
		"null members":      {`{"kind":null,"providers":null}`, []string{"#/kind", "#/providers"}},
		"a START":           {`{"kind":"START","providers":[]}`, []string{"#/kind"}},
		"an ADD of nothing": {`{"kind":"ADD","providers":[]}`, []string{"#/providers"}},
		"wrong types": {
			`{"kind":"ADD","providers":[{"provider":1,"grantSeconds":"60"},"aws"]}`,
			[]string{"#/providers/0/provider", "#/providers/0/grantSeconds", "#/providers/1"},
		},
		"no seconds":       {`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":0}]}`, []string{"#/providers/0/grantSeconds"}},
		"part of a second": {`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":1.5}]}`, []string{"#/providers/0/grantSeconds"}},
		"one provider twice": {
			`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":1},{"provider":"aws","grantSeconds":2}]}`,
			[]string{"#/providers/1/provider"},
		},
		"not an object": {`[]`, []string{"#"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := m.createAsk("k", tt.body)
			got.t = t
			p := got.problem(http.StatusUnprocessableEntity, gen.ProblemTypeValidationError)
			var pointers []string
			for _, e := range *p.Errors {
				pointers = append(pointers, *e.Pointer)
			}
			require.Equal(t, tt.pointers, pointers)
		})
	}
	for name, body := range map[string]string{
		"not JSON": `{"kind":`, "two values": `{} {}`, "repeated member": `{"kind":"ADD","kind":"EXTEND","providers":[]}`,
		"repeated in a provider": `{"kind":"ADD","providers":[{"provider":"aws","provider":"gcp","grantSeconds":60}]}`,
		"not UTF-8":              "{\"kind\":\"\xff\"}",
	} {
		t.Run(name, func(t *testing.T) {
			got := m.createAsk("k", body)
			got.t = t
			got.problem(http.StatusBadRequest, gen.ProblemTypeAboutBlank)
		})
	}
	m.createAsk("k", `{"a":"`+strings.Repeat("a", 65<<10)+`"}`).problem(http.StatusRequestEntityTooLarge, gen.ProblemTypeAboutBlank)
	req := m.request(http.MethodPost, sessionPath+"/asks", `{}`)
	req.Header.Set("Idempotency-Key", "k")
	req.Header.Set("Content-Type", "text/plain")
	s.send(t, req).problem(http.StatusUnsupportedMediaType, gen.ProblemTypeAboutBlank)
	require.Len(t, s.Sessions()[0].Asks, 1)
}

func TestCreateAsk_ProviderAndLength(t *testing.T) {
	t.Parallel()
	config := fakebroker.DefaultConfig()
	config.MaxGrantSeconds = 999999 // the config can lie; a grant still stops at 36 hours
	s := newServer(t, fakebroker.Options{Config: &config, Organizations: []fakebroker.Organization{
		{Slug: "acme", Name: "Acme", DefaultProviders: []string{"gcp"}},
		{Slug: "globex", Name: "Globex", DefaultProviders: []string{"gcp"}, MaxGrantSeconds: 600},
	}})
	m := started(t, s, "gcp")
	ask := func(m *machine, provider, length string) *reply {
		return m.createAsk("k", `{"kind":"ADD","providers":[{"provider":"`+provider+`","grantSeconds":`+length+`}]}`)
	}
	unknown := ask(m, "gpc", "60").problem(http.StatusUnprocessableEntity, gen.ProblemTypeProviderUnknown)
	require.Equal(t, "gpc", *unknown.Provider)
	for provider, tt := range map[string]struct {
		length string
		limit  int
	}{"github": {"129601", 129600}, "aws": {"43201", 43200}} {
		long := ask(m, provider, tt.length).problem(http.StatusUnprocessableEntity, gen.ProblemTypeGrantTooLong)
		require.Equal(t, provider, *long.Provider)
		require.Equal(t, tt.limit, *long.MaxGrantSeconds)
	}

	// An organization's own, lower maximum.
	sam := newMachine(t, s)
	sam.start(map[string]string{"grant_seconds": "3600"})
	_, err := s.Approve(sam.device.UserCode, fakebroker.Approval{Account: "sam"})
	require.NoError(t, err)
	got := sam.redeem()
	require.Equal(t, 600, *got.Session.MaxGrantSeconds)
	require.Equal(t, epoch.Add(10*time.Minute), got.Session.Grants[0].ExpiresAt)
	long := ask(sam, "aws", "601").problem(http.StatusUnprocessableEntity, gen.ProblemTypeGrantTooLong)
	require.Equal(t, 600, *long.MaxGrantSeconds)
	extend := sam.ask(`{"kind":"EXTEND","providers":[]}`)
	require.Equal(t, 600, extend.Providers[0].GrantSeconds, "the default, within the maximum")
}

func TestGetAsk_LongPoll(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	ask := m.ask(`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`)
	path := sessionPath + "/asks/" + ask.ID.String()
	require.Equal(t, ask, read[gen.AskEnvelope](m.call(http.MethodGet, path, ""), http.StatusOK).Data)

	// wait parks a request, does something once it is parked, and returns the answer.
	wait := func(query string, then func()) gen.Ask {
		answered := make(chan *reply, 1)
		req := m.request(http.MethodGet, path+query, "")
		go func() { answered <- s.send(t, req) }()
		require.NoError(t, s.clock.WaitForTimers(t.Context(), 2)) // its own, and the ask's end
		then()
		return read[gen.AskEnvelope](<-answered, http.StatusOK).Data
	}
	require.Equal(t, gen.AskStatePENDING, wait("?waitSeconds=30", func() { s.clock.Advance(30 * time.Second) }).State)
	settled := wait("?waitSeconds=30", func() {
		_, err := s.Approve(ask.ID.String(), fakebroker.Approval{})
		require.NoError(t, err)
	})
	require.Equal(t, gen.AskStateAPPROVED, settled.State)
	require.Equal(t, gen.ResultOutcomeGRANTED, settled.Results[0].Result)
	at := read[gen.AskEnvelope](m.call(http.MethodGet, path+"?waitSeconds=30", ""), http.StatusOK)
	require.Equal(t, settled, at.Data, "a settled ask answers at once")

	ask = m.ask(`{"kind":"ADD","providers":[{"provider":"github","grantSeconds":60}]}`)
	path = sessionPath + "/asks/" + ask.ID.String()
	s.clock.Advance(4*time.Minute + 50*time.Second)
	expired := wait("?waitSeconds=30", func() { s.clock.Advance(10 * time.Second) })
	require.Equal(t, gen.AskStateEXPIRED, expired.State)
	require.Equal(t, []gen.Result{{Provider: "github", Result: gen.ResultOutcomeDECLINED}}, expired.Results)

	ask = m.ask(`{"kind":"ADD","providers":[{"provider":"github","grantSeconds":60}]}`)
	path = sessionPath + "/asks/" + ask.ID.String()
	cancelled := wait("?waitSeconds=30", func() {
		require.NoError(t, s.RevokeSession("brave-otter", fakebroker.Revocation{From: gen.SessionRevokedEventRevokedFromPHONE}))
	})
	require.Equal(t, gen.AskStateCANCELLED, cancelled.State, "and it answers though the session is over")
}

func TestGetAsk_Refusals(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	other := started(t, s, "gcp")
	theirs := other.ask(`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`)
	start := s.Sessions()[0].Asks[0]
	for _, id := range []string{theirs.ID.String(), "nothing", "a%3Ab"} {
		m.call(http.MethodGet, sessionPath+"/asks/"+id, "").problem(http.StatusNotFound, gen.ProblemTypeAboutBlank)
		m.call(http.MethodPost, sessionPath+"/asks/"+id+":cancel", "").problem(http.StatusNotFound, gen.ProblemTypeAboutBlank)
	}
	require.Equal(t, gen.AskStatePENDING, s.Sessions()[1].Asks[1].State)

	path := sessionPath + "/asks/" + start.ID.String()
	got := read[gen.AskEnvelope](m.call(http.MethodGet, path, ""), http.StatusOK).Data
	require.Equal(t, m.device.UserCode, *got.UserCode)
	require.Equal(t, m.device.VerificationURIComplete, *got.VerificationURIComplete)
	for _, query := range []string{"31", "-1", "soon", "1&waitSeconds=1", ""} {
		p := m.call(http.MethodGet, path+"?waitSeconds="+query, "").
			problem(http.StatusUnprocessableEntity, gen.ProblemTypeValidationError)
		require.Equal(t, "waitSeconds", *(*p.Errors)[0].Parameter)
	}

	got405 := m.call(http.MethodPost, path, "")
	got405.problem(http.StatusMethodNotAllowed, gen.ProblemTypeAboutBlank)
	require.Equal(t, "GET, HEAD", got405.header.Get("Allow"))
	m.call(http.MethodPost, path+":approve", "").problem(http.StatusNotFound, gen.ProblemTypeAboutBlank)
}

func TestCancelAsk(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	ask := m.ask(`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`)
	path := sessionPath + "/asks/" + ask.ID.String() + ":cancel"
	for range 2 {
		got := read[gen.AskEnvelope](m.call(http.MethodPost, path, ""), http.StatusOK).Data
		require.Equal(t, gen.AskStateCANCELLED, got.State)
	}
	_, err := s.Approve(ask.ID.String(), fakebroker.Approval{})
	require.ErrorIs(t, err, fakebroker.ErrSettled)
	next := m.ask(`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`)
	_, err = s.Deny(next.ID.String())
	require.NoError(t, err)
	got := read[gen.AskEnvelope](m.call(http.MethodPost, sessionPath+"/asks/"+next.ID.String()+":cancel", ""), http.StatusOK).Data
	require.Equal(t, gen.AskStateDENIED, got.State, "a settled ask is left as it is")
	require.Equal(t, gen.SessionStateACTIVE, m.session().State)
}

func TestMintToken_Shapes(t *testing.T) {
	t.Parallel()
	providers := append(fakebroker.DefaultProviders(), fakebroker.Provider{
		Connection: gen.ConnectionKindAPITOKEN,
		ID:         "keyed", MaxGrantSeconds: 60,
	})
	s := newServer(t, fakebroker.Options{Providers: providers})
	m := started(t, s, "gcp github aws azure databricks fake keyed")
	mint := func(provider string) any {
		token := read[gen.MintedTokenEnvelope](m.mint(provider), http.StatusOK).Data
		v, err := token.ValueByDiscriminator()
		require.NoError(t, err)
		return v
	}
	expires, renew := epoch.Add(2*time.Minute), epoch.Add(96*time.Second)
	for i, tt := range []struct{ provider, token string }{
		{"gcp", "ya29.FAKE-brave-otter-1"},
		{"github", "gho_FAKE-brave-otter-2"},
		{"azure", "FAKE-brave-otter-3"},
		{"databricks", "FAKE-brave-otter-4"},
		{"fake", "FAKE-brave-otter-5"},
	} {
		require.Equal(t, gen.OAuth2AccessToken{
			Kind: gen.OAuth2AccessTokenKindOAUTH2ACCESSTOKEN, Provider: tt.provider,
			AccessToken: tt.token, ExpiresAt: expires, RenewAfter: renew,
		}, mint(tt.provider), i)
	}
	require.Equal(t, gen.AWSCredentials{
		Kind: gen.AWSCredentialsKindAWSCREDENTIALS, Provider: "aws", AccessKeyID: "ASIAFAKE000000000006",
		SecretAccessKey: "FAKE-brave-otter-6", SessionToken: "FAKE-brave-otter-6", ExpiresAt: expires, RenewAfter: renew,
	}, mint("aws"))
	require.Equal(t, gen.APIToken{
		Kind: gen.APITokenKindAPITOKEN, Provider: "keyed", Token: "FAKE-brave-otter-7",
	}, mint("keyed"))
	require.Equal(t, gen.ConnectionKindAPITOKEN, grantOf(t, m.session(), "keyed").ConnectionKind)
}

func TestMintToken_Refusals(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	require.Equal(t, "gpc", *m.mint("gpc").problem(http.StatusUnprocessableEntity, gen.ProblemTypeProviderUnknown).Provider)
	require.Equal(t, "aws", *m.mint("aws").problem(http.StatusForbidden, gen.ProblemTypeGrantNotActive).Provider)
	m.call(http.MethodPost, sessionPath+"/grants/gcp", "").problem(http.StatusNotFound, gen.ProblemTypeAboutBlank)
	m.call(http.MethodPost, sessionPath+"/grants/gcp:steal", "").problem(http.StatusNotFound, gen.ProblemTypeAboutBlank)

	require.ErrorIs(t, s.FailMints("gpc"), fakebroker.ErrInvalid)
	require.NoError(t, s.FailMints("gcp"))
	refused := m.mint("gcp").problem(http.StatusBadGateway, gen.ProblemTypeProviderRefused)
	require.Equal(t, "gcp", *refused.Provider)
	require.NotEmpty(t, *refused.Detail)
	require.Equal(t, gen.GrantStateGRANTED, m.session().Grants[0].State)
	s.AllowMints()
	require.Equal(t, http.StatusOK, m.mint("gcp").status)

	require.NoError(t, s.RevokeGrant("brave-otter", "gcp"))
	revoked := m.mint("gcp").problem(http.StatusForbidden, gen.ProblemTypeGrantNotActive)
	require.Nil(t, revoked.RevokedReason)
}

// sourceFunc is a TokenSource made of one function.
type sourceFunc func(fakebroker.MintRequest) (gen.MintedToken, error)

func (f sourceFunc) Mint(_ context.Context, req fakebroker.MintRequest) (gen.MintedToken, error) {
	return f(req)
}

func TestMintToken_AnotherSource(t *testing.T) {
	t.Parallel()
	var answer func(fakebroker.MintRequest) (gen.MintedToken, error)
	var log bytes.Buffer // read once each request is over
	s := newServer(t, fakebroker.Options{Logger: slog.New(slog.NewTextHandler(&log, nil)), Tokens: sourceFunc(func(req fakebroker.MintRequest) (gen.MintedToken, error) {
		return answer(req)
	})})
	m := started(t, s, "gcp")

	answer = func(req fakebroker.MintRequest) (gen.MintedToken, error) {
		require.Equal(t, fakebroker.MintRequest{
			Now: epoch, Provider: "gcp", Identity: "alex@example.com", Session: "brave-otter",
			Connection: gen.ConnectionKindOAUTH, Count: 1,
		}, req)
		return gen.MintedToken{}, &fakebroker.ProviderError{Detail: "invalid_grant: session expired"}
	}
	refused := m.mint("gcp").problem(http.StatusBadGateway, gen.ProblemTypeProviderRefused)
	require.Equal(t, "invalid_grant: session expired", *refused.Detail)

	answer = func(fakebroker.MintRequest) (gen.MintedToken, error) {
		return gen.MintedToken{}, errors.New("exec gcloud: a secret path")
	}
	broken := m.mint("gcp")
	broken.problem(http.StatusInternalServerError, gen.ProblemTypeAboutBlank)
	require.NotContains(t, string(broken.body), "secret")
	require.Contains(t, log.String(), "exec gcloud: a secret path", "the cause goes to the log alone")
	require.Contains(t, log.String(), "request_id="+broken.header.Get("Passbroker-Request-Id"))
	require.Contains(t, log.String(), `route="POST /session/v1/session/grants/{grant}"`)
	require.NotContains(t, log.String(), "gcp:mintToken", "a path can hold a user code")

	answer = func(fakebroker.MintRequest) (gen.MintedToken, error) { panic("a bug") }
	m.mint("gcp").problem(http.StatusInternalServerError, gen.ProblemTypeAboutBlank)
	require.Contains(t, log.String(), "a bug")
	for _, secret := range []string{m.access, m.refresh, m.device.DeviceCode, m.device.UserCode, "eyJ"} {
		require.NotContains(t, log.String(), secret)
	}

	// A revoke while the source works wins: the token is not handed over.
	answer = func(fakebroker.MintRequest) (gen.MintedToken, error) {
		var token gen.MintedToken
		err := token.FromAPIToken(gen.APIToken{Kind: gen.APITokenKindAPITOKEN, Provider: "gcp", Token: "late"})
		return token, errors.Join(err, s.RevokeGrant("brave-otter", "gcp"))
	}
	late := m.mint("gcp")
	late.problem(http.StatusForbidden, gen.ProblemTypeGrantNotActive)
	require.NotContains(t, string(late.body), "late")
}

func TestEndSession(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	ask := m.ask(`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`)
	s.clock.Advance(20 * time.Minute) // the access token is long expired
	for range 2 {
		got := read[gen.SessionEnvelope](m.call(http.MethodPost, sessionPath+":end", ""), http.StatusOK).Data
		require.Equal(t, gen.SessionStateENDED, got.State)
		require.Equal(t, epoch.Add(20*time.Minute), *got.EndedAt)
		require.Equal(t, gen.GrantStateREVOKED, got.Grants[0].State)
	}
	require.Equal(t, gen.AskStateEXPIRED, s.Sessions()[0].Asks[1].State)
	require.Equal(t, ask.ID, s.Sessions()[0].Asks[1].ID)
	m.renew().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidGrant)

	revoked := started(t, s, "gcp")
	revoked.ask(`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`)
	name := revoked.session().Name
	require.NoError(t, s.RevokeSession(name, fakebroker.Revocation{From: gen.SessionRevokedEventRevokedFromPHONE}))
	got := read[gen.SessionEnvelope](revoked.call(http.MethodPost, sessionPath+":end", ""), http.StatusOK).Data
	require.Equal(t, gen.SessionStateREVOKED, got.State)
	require.Equal(t, gen.AskStateCANCELLED, s.Sessions()[1].Asks[1].State)
}

func TestConfirmCleared_AfterEndNeedsALiveToken(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	confirm := func() *reply { return m.call(http.MethodPost, sessionPath+":confirmCleared", `{"providers":[]}`) }
	require.Equal(t, http.StatusOK, m.call(http.MethodPost, sessionPath+":end", "").status)
	require.Equal(t, http.StatusOK, confirm().status)
	s.clock.Advance(10 * time.Minute)
	confirm().problem(http.StatusUnauthorized, gen.ProblemTypeAboutBlank)
}

func TestConfirmCleared(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp github")
	confirm := func(providers string) *reply {
		return m.call(http.MethodPost, sessionPath+":confirmCleared", `{"providers":[`+providers+`]}`)
	}
	require.Equal(t, "gcp", *confirm(`"gcp"`).problem(http.StatusConflict, gen.ProblemTypeGrantNotRevoked).Provider)
	require.NoError(t, s.RevokeGrant("brave-otter", "gcp"))
	confirm(`"gcp","github"`).problem(http.StatusConflict, gen.ProblemTypeGrantNotRevoked)
	confirm(``).problem(http.StatusConflict, gen.ProblemTypeGrantNotRevoked)
	require.Nil(t, grantOf(t, m.session(), "gcp").ClearedAt, "all or nothing")

	// An expired token is for a session that was revoked, not one with a revoked grant.
	s.clock.Advance(10 * time.Minute)
	expired := confirm(`"gcp"`)
	expired.problem(http.StatusUnauthorized, gen.ProblemTypeAboutBlank)
	require.Contains(t, expired.header.Get("WWW-Authenticate"), `error="invalid_token"`)
	m.access = read[gen.TokenResponse](m.renew(), http.StatusOK).AccessToken

	at := s.clock.Now()
	for range 2 {
		got := read[gen.SessionEnvelope](confirm(`"gcp","aws"`), http.StatusOK).Data
		require.Equal(t, at, *grantOf(t, got, "gcp").ClearedAt, "the first time stays")
		require.Nil(t, got.ClearedAt)
		s.clock.Advance(time.Minute)
	}

	require.NoError(t, s.RevokeSession("brave-otter", fakebroker.Revocation{From: gen.SessionRevokedEventRevokedFromPHONE}))
	s.clock.Advance(time.Hour) // an expired token is fine
	got := read[gen.SessionEnvelope](confirm(``), http.StatusOK).Data
	require.Equal(t, s.clock.Now(), *got.ClearedAt)
	require.Equal(t, at, *grantOf(t, got, "gcp").ClearedAt)
	require.Equal(t, s.clock.Now(), *grantOf(t, got, "github").ClearedAt)

	require.Equal(t, "gpc", *confirm(`"gpc"`).problem(http.StatusUnprocessableEntity, gen.ProblemTypeProviderUnknown).Provider)
	for body, pointer := range map[string]string{
		`{}`: "#/providers", `{"providers":[1]}`: "#/providers/0", `{"providers":[],"x":1}`: "#/x",
	} {
		p := m.call(http.MethodPost, sessionPath+":confirmCleared", body).
			problem(http.StatusUnprocessableEntity, gen.ProblemTypeValidationError)
		require.Equal(t, pointer, *(*p.Errors)[0].Pointer)
	}
}
