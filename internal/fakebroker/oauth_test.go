// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

const jwt = "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.c2ln"

func TestStartSession_Answer(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	got := m.start(map[string]string{"providers": "gcp github gcp", "grant_seconds": "3600"})
	require.Regexp(t, `^[0-9B-DF-HJKMNP-TV-Z]{4}-[0-9B-DF-HJKMNP-TV-Z]{4}$`, got.UserCode)
	require.Equal(t, s.url+"/approve", got.VerificationURI)
	require.Equal(t, s.url+"/approve?code="+got.UserCode, got.VerificationURIComplete)
	require.Equal(t, 300, got.ExpiresIn)
	require.Equal(t, 5, got.Interval)
	require.Empty(t, got.Number)
	require.Equal(t, "brave-otter", got.SessionName)

	snap := s.Sessions()[0]
	require.Equal(t, gen.SessionStatePENDING, snap.Session.State)
	require.Nil(t, snap.Session.Organization)
	require.Equal(t, []gen.AskProvider{{Provider: "gcp", GrantSeconds: 3600}, {Provider: "github", GrantSeconds: 3600}}, snap.Asks[0].Providers)
	require.Empty(t, snap.PushedTo)

	require.Equal(t, "brave-otter-2", newMachine(t, s).start(nil).SessionName)
	long := map[string]string{"session_name": strings.Repeat("a", 48)}
	newMachine(t, s).start(long)
	require.Equal(t, strings.Repeat("a", 46)+"-2", newMachine(t, s).start(long).SessionName)
}

func TestStartSession_Refusals(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	for name, tt := range map[string]struct {
		change map[string]string
		code   gen.OAuthErrorError
		status int
	}{
		"no client":            {map[string]string{"client_id": ""}, gen.OAuthErrorErrorInvalidRequest, 400},
		"another client":       {map[string]string{"client_id": "curl"}, gen.OAuthErrorErrorInvalidClient, 400},
		"another scope":        {map[string]string{"scope": "admin"}, gen.OAuthErrorErrorInvalidScope, 400},
		"no name":              {map[string]string{"session_name": ""}, gen.OAuthErrorErrorInvalidRequest, 400},
		"bad name":             {map[string]string{"session_name": "Brave Otter"}, gen.OAuthErrorErrorInvalidRequest, 400},
		"name ends in hyphen":  {map[string]string{"session_name": "otter-"}, gen.OAuthErrorErrorInvalidRequest, 400},
		"long name":            {map[string]string{"session_name": strings.Repeat("a", 49)}, gen.OAuthErrorErrorInvalidRequest, 400},
		"no key":               {map[string]string{"dpop_jkt": ""}, gen.OAuthErrorErrorInvalidRequest, 400},
		"short key":            {map[string]string{"dpop_jkt": "abc"}, gen.OAuthErrorErrorInvalidRequest, 400},
		"no source":            {map[string]string{"source": ""}, gen.OAuthErrorErrorInvalidRequest, 400},
		"source lacks a field": {map[string]string{"source": strings.Replace(sourceJSON, `"os":"linux",`, "", 1)}, gen.OAuthErrorErrorInvalidRequest, 400},
		"source repeats one":   {map[string]string{"source": strings.Replace(sourceJSON, `"os":`, `"os":"x","os":`, 1)}, gen.OAuthErrorErrorInvalidRequest, 400},
		"unknown platform":     {map[string]string{"source": strings.Replace(sourceJSON, "CLAUDE", "TOASTER", 1)}, gen.OAuthErrorErrorInvalidRequest, 400},
		"unknown provider":     {map[string]string{"providers": "gcp gpc"}, gen.OAuthErrorErrorInvalidRequest, 400},
		"grant too long":       {map[string]string{"grant_seconds": "129601"}, gen.OAuthErrorErrorInvalidRequest, 400},
		"no grant at all":      {map[string]string{"grant_seconds": "0"}, gen.OAuthErrorErrorInvalidRequest, 400},
		"grant as text":        {map[string]string{"grant_seconds": "30m"}, gen.OAuthErrorErrorInvalidRequest, 400},
		"sample with a provider": {
			map[string]string{"sample": "true", "providers": "gcp"}, gen.OAuthErrorErrorInvalidRequest, 400,
		},
		"sample as text":            {map[string]string{"sample": "yes"}, gen.OAuthErrorErrorInvalidRequest, 400},
		"declines not a list":       {map[string]string{"local_declines": "gcp"}, gen.OAuthErrorErrorInvalidRequest, 400},
		"declines for nothing":      {map[string]string{"local_declines": `[{"provider":"gcp","reason":"X"}]`}, gen.OAuthErrorErrorInvalidRequest, 400},
		"declines of a string":      {map[string]string{"local_declines": `["gcp"]`}, gen.OAuthErrorErrorInvalidRequest, 400},
		"attestation with no type":  {map[string]string{"attestation": jwt}, gen.OAuthErrorErrorInvalidRequest, 400},
		"type with no attestation":  {map[string]string{"attestation_type": "claude"}, gen.OAuthErrorErrorInvalidRequest, 400},
		"unknown attestation type":  {map[string]string{"attestation": jwt, "attestation_type": "x"}, gen.OAuthErrorErrorInvalidRequest, 400},
		"attestation not a JWT":     {map[string]string{"attestation": "abc", "attestation_type": "claude"}, gen.OAuthErrorErrorAttestationInvalid, 422},
		"attestation of three dots": {map[string]string{"attestation": "a.b.c", "attestation_type": "claude"}, gen.OAuthErrorErrorAttestationInvalid, 422},
	} {
		t.Run(name, func(t *testing.T) {
			got := m.postWith("/oauth/device_authorization", m.startForm(tt.change))
			got.t = t
			require.NotEmpty(t, *got.oauthError(tt.status, tt.code).ErrorDescription)
		})
	}
	require.Empty(t, s.Sessions())

	rejecting := newMachine(t, newServer(t, fakebroker.Options{RejectAttestation: true}))
	rejecting.postWith("/oauth/device_authorization", rejecting.startForm(map[string]string{"attestation": jwt, "attestation_type": "claude"})).
		oauthError(http.StatusUnprocessableEntity, gen.OAuthErrorErrorAttestationInvalid)
}

func TestOAuthForms(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	const formType = "application/x-www-form-urlencoded"
	good := m.startForm(nil)
	good.Set("unknown", "ignored")
	send := func(query, contentType, body string) *reply {
		return s.send(t, request(t, http.MethodPost, s.url+"/oauth/device_authorization"+query, contentType, body))
	}
	read[gen.DeviceAuthorizationResponse](send("", formType+"; charset=utf-8", good.Encode()), http.StatusOK)

	send("", "application/json", "{}").oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidRequest)
	send("", formType, "%zz").oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidRequest)
	send("", formType, good.Encode()+"&scope=session").oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidRequest)
	send("?"+good.Encode(), formType, "").oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidRequest)
	send("", formType, strings.Repeat("a", 65<<10)).oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidRequest)

	for name, tt := range map[string]struct {
		form url.Values
		code gen.OAuthErrorError
	}{
		"no grant type":      {url.Values{}, gen.OAuthErrorErrorInvalidRequest},
		"another grant type": {url.Values{"grant_type": {"password"}}, gen.OAuthErrorErrorUnsupportedGrantType},
		"poll with no client": {
			url.Values{"grant_type": {deviceGrant}, "device_code": {"x"}}, gen.OAuthErrorErrorInvalidRequest,
		},
		"poll with no code": {
			url.Values{"grant_type": {deviceGrant}, "client_id": {"passbroker-cli"}}, gen.OAuthErrorErrorInvalidRequest,
		},
		"unknown code": {
			url.Values{"grant_type": {deviceGrant}, "client_id": {"passbroker-cli"}, "device_code": {"x"}}, gen.OAuthErrorErrorInvalidGrant,
		},
		"refresh with no token": {url.Values{"grant_type": {"refresh_token"}}, gen.OAuthErrorErrorInvalidRequest},
		"refresh by another client": {
			url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"x"}, "client_id": {"x"}}, gen.OAuthErrorErrorInvalidClient,
		},
		"unknown refresh token": {url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"x"}}, gen.OAuthErrorErrorInvalidGrant},
	} {
		t.Run(name, func(t *testing.T) {
			got := m.post("/oauth/token", tt.form)
			got.t = t
			got.oauthError(http.StatusBadRequest, tt.code)
		})
	}
	m.post("/oauth/revoke", url.Values{}).oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidRequest)
	m.post("/oauth/revoke", url.Values{"token": {"x"}, "client_id": {"x"}}).oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidClient)
}

// An unauthenticated caller must learn nothing about an account or an
// organization from the answer, so with the same randomness it is the same bytes.
func TestStartSession_SaysNothingAboutAccountsOrOrganizations(t *testing.T) {
	t.Parallel()
	refusals := []fakebroker.Refusal{
		{Reason: gen.RefusalReasonORGSUSPENDED, Organization: "globex"},
		{Reason: gen.RefusalReasonMEMBERSUSPENDED, Organization: "acme", Account: "alex"},
	}
	answer := func(extra map[string]string) string {
		s := newServer(t, fakebroker.Options{Random: seeded(7), Refusals: refusals})
		m := newMachine(t, s)
		got := m.postWith("/oauth/device_authorization", m.startForm(extra))
		require.Equal(t, http.StatusOK, got.status)
		return strings.ReplaceAll(string(got.body), s.url, "")
	}

	unhinted := answer(nil)
	for _, org := range []string{"acme", "globex", "no-such-org"} {
		assert.Equal(t, unhinted, answer(map[string]string{"organization": org}), org)
	}
	hinted := answer(map[string]string{"login_hint": "nobody@example.com"})
	require.NotEqual(t, unhinted, hinted, "it has a number")
	for _, hint := range []string{"alex@example.com", "alex", "acct_alex", "sam@example.com"} {
		assert.Equal(t, hinted, answer(map[string]string{"login_hint": hint}), hint)
		assert.Equal(t, hinted, answer(map[string]string{"login_hint": hint, "organization": "globex"}), hint)
	}
}

func TestPoll_WaitsThenSucceeds(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	m.start(map[string]string{"providers": "gcp github", "organization": "acme"})

	pending := m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorAuthorizationPending)
	require.Equal(t, gen.OAuthError{Error: gen.OAuthErrorErrorAuthorizationPending}, pending)
	s.clock.Advance(4 * time.Second)
	m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorSlowDown)
	s.clock.Advance(5 * time.Second)
	m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorSlowDown) // 10 seconds now
	s.clock.Advance(14 * time.Second)
	m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorAuthorizationPending) // within a tenth of 15

	_, err := s.Approve(strings.ToLower(strings.ReplaceAll(m.device.UserCode, "-", "")), fakebroker.Approval{
		Providers: []string{"gcp"}, Added: []string{"azure"},
	})
	require.NoError(t, err)
	got := m.redeem()
	until := s.clock.Now().Add(30 * time.Minute)
	removed := gen.ResultReasonREMOVEDBYPERSON
	require.Equal(t, []gen.Result{
		{Provider: "gcp", Result: gen.ResultOutcomeGRANTED, ExpiresAt: &until},
		{Provider: "github", Result: gen.ResultOutcomeDECLINED, Reason: &removed},
		{Provider: "azure", Result: gen.ResultOutcomeADDED, ExpiresAt: &until},
	}, got.Results)
	require.Equal(t, gen.PollTokenResponseTokenTypeDPoP, got.TokenType)
	require.Equal(t, 600, got.ExpiresIn)
	require.NotNil(t, got.RefreshToken)
	require.Equal(t, m.session(), got.Session)

	longest := 129600
	require.Equal(t, gen.Session{
		ID: m.device.SessionID, Name: "brave-otter", State: gen.SessionStateACTIVE,
		Organization: &gen.Organization{Slug: "acme", Name: "Acme"},
		Approver:     &gen.Approver{AccountID: "acct_alex", Email: "alex@example.com", DisplayName: "Alex Example"},
		Source: gen.Source{
			Platform: gen.PlatformCLAUDE, Repository: "lolay/agent-images", Ref: "main", Host: "vm", Os: "linux", Arch: "amd64", CliVersion: "0.3.1",
		},
		MaxGrantSeconds: &longest, CreatedAt: epoch,
		Grants: []gen.Grant{
			{
				Provider: "gcp", State: gen.GrantStateGRANTED, Origin: gen.GrantOriginASKED,
				Identity: "alex@example.com", ConnectionKind: gen.ConnectionKindOAUTH, ExpiresAt: until,
			},
			{
				Provider: "azure", State: gen.GrantStateGRANTED, Origin: gen.GrantOriginADDEDBYPERSON,
				Identity: "alex@example.com", ConnectionKind: gen.ConnectionKindOAUTH, ExpiresAt: until,
			},
		},
		Requestable: []string{"gcp", "github", "aws", "azure", "databricks", "fake"}, NotAllowed: []string{},
		WebURL: s.url + "/acme/sessions/brave-otter",
	}, got.Session)

	m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidGrant) // a code works once
}

func TestPoll_Denials(t *testing.T) {
	t.Parallel()
	removed := gen.ResultReasonREMOVEDBYPERSON
	declined := []gen.Result{{Provider: "gcp", Result: gen.ResultOutcomeDECLINED, Reason: &removed}}
	unanswered := []gen.Result{{Provider: "gcp", Result: gen.ResultOutcomeDECLINED}}
	mismatch, help := gen.EndReasonNUMBERMISMATCH, "https://api.passbroker.io/problems/number-mismatch"

	for name, tt := range map[string]struct {
		answer func(*server, *machine) error
		want   gen.OAuthError
	}{
		"denied": {
			func(s *server, m *machine) error { _, err := s.Deny(m.device.UserCode); return err },
			gen.OAuthError{Error: gen.OAuthErrorErrorAccessDenied, Results: &declined},
		},
		"denied after the code was entered": {
			func(s *server, m *machine) error {
				if _, err := s.EnterCode(m.device.UserCode, "alex"); err != nil {
					return err
				}
				_, err := s.Deny(m.device.UserCode)
				return err
			},
			gen.OAuthError{Error: gen.OAuthErrorErrorAccessDenied, Results: &declined},
		},
		"nothing left ticked": {
			func(s *server, m *machine) error {
				_, err := s.Approve(m.device.UserCode, fakebroker.Approval{Providers: []string{}})
				return err
			},
			gen.OAuthError{Error: gen.OAuthErrorErrorAccessDenied, Results: &declined},
		},
		"wrong number": {
			func(s *server, m *machine) error {
				_, err := s.Approve(m.device.UserCode, fakebroker.Approval{Number: "00"})
				return err
			},
			gen.OAuthError{
				Error: gen.OAuthErrorErrorAccessDenied, Results: &unanswered, EndReason: &mismatch, HelpURL: &help,
			},
		},
		"expired": {
			func(s *server, _ *machine) error { s.clock.Advance(5 * time.Minute); return nil },
			gen.OAuthError{Error: gen.OAuthErrorErrorExpiredToken},
		},
		"revoked before it was redeemed": {
			func(s *server, m *machine) error {
				if _, err := s.Approve(m.device.UserCode, fakebroker.Approval{}); err != nil {
					return err
				}
				return s.RevokeSession("brave-otter", fakebroker.Revocation{From: gen.SessionRevokedEventRevokedFromPHONE})
			},
			gen.OAuthError{Error: gen.OAuthErrorErrorExpiredToken},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newServer(t, fakebroker.Options{})
			m := newMachine(t, s)
			m.start(map[string]string{"providers": "gcp", "organization": "acme", "login_hint": "alex@example.com"})
			require.NoError(t, tt.answer(s, m))
			got := read[gen.OAuthError](m.poll(), http.StatusBadRequest)
			got.ErrorDescription = nil
			require.Equal(t, tt.want, got, "and no organization, though the request named one")
			require.Equal(t, got.Error, read[gen.OAuthError](m.poll(), http.StatusBadRequest).Error, "and again")
		})
	}
}

func TestPoll_RedeemsAnApprovalAfterTheAskWouldHaveExpired(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	m.start(nil)
	s.clock.Advance(299 * time.Second)
	_, err := s.Approve(m.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)
	s.clock.Advance(time.Minute)
	require.Len(t, m.redeem().Results, 2, "acme's defaults count as asked for")
}

func TestPoll_SignUp(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	m.start(map[string]string{"providers": "gcp"})
	s.clock.Advance(4 * time.Minute)
	_, err := s.StartSignUp(m.device.UserCode)
	require.NoError(t, err)
	require.Equal(t, 900, *m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorAuthorizationPending).ExpiresIn)
	s.clock.Advance(10*time.Minute + time.Millisecond)
	_, err = s.StartSignUp(m.device.UserCode)
	require.NoError(t, err)
	require.Equal(t, 300, *m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorAuthorizationPending).ExpiresIn,
		"entering the code again buys no more time")
	s.clock.Advance(5 * time.Minute)
	m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorExpiredToken)
	require.Equal(t, gen.SessionStateEXPIRED, s.Sessions()[0].Session.State)
	require.Equal(t, epoch.Add(19*time.Minute), *s.Sessions()[0].Session.EndedAt)
}

func TestSample(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	m.start(map[string]string{"sample": "true"})
	_, err := s.Approve(m.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)
	raw := m.poll()
	require.Contains(t, string(raw.body), `"results":[]`)
	got := read[gen.PollTokenResponse](raw, http.StatusOK)
	require.Nil(t, got.RefreshToken)
	require.True(t, got.Session.Sample)
	require.Equal(t, gen.SessionStateENDED, got.Session.State)
	require.Empty(t, got.Session.Grants)
	require.Equal(t, "alex@example.com", got.Session.Approver.Email)

	m.access = got.AccessToken
	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, sessionPath, ""},
		{http.MethodGet, sessionPath + "/events", ""},
		{http.MethodPost, sessionPath + "/asks", `{}`},
		{http.MethodPost, sessionPath + "/grants/gcp:mintToken", ""},
		{http.MethodPost, sessionPath + ":end", ""},
		{http.MethodPost, sessionPath + ":confirmCleared", `{"providers":[]}`},
	} {
		m.call(call.method, call.path, call.body).problem(http.StatusForbidden, gen.ProblemTypeSessionOver)
	}
}

// Whoever gave the code up can't redeem it, though a sample is over either way.
func TestSample_RevokedBeforeItWasRedeemed(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	m.start(map[string]string{"sample": "true"})
	_, err := s.Approve(m.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, m.post("/oauth/revoke", url.Values{"token": {m.device.DeviceCode}}).status)
	for range 2 {
		m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorExpiredToken)
	}
}

func TestRevokeDeviceCode(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	revoke := func(m *machine) {
		got := m.post("/oauth/revoke", url.Values{"token": {m.device.DeviceCode}, "token_type_hint": {"device_code"}})
		require.Equal(t, http.StatusOK, got.status)
		require.Empty(t, got.body)
	}

	waiting := newMachine(t, s)
	waiting.start(nil)
	revoke(waiting)
	revoke(waiting)
	waiting.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorExpiredToken)
	require.Equal(t, gen.SessionStateENDED, s.Sessions()[0].Session.State)
	require.Equal(t, gen.AskStateCANCELLED, s.Sessions()[0].Asks[0].State)
	_, err := s.Approve(waiting.device.UserCode, fakebroker.Approval{})
	require.ErrorIs(t, err, fakebroker.ErrSettled)

	approved := newMachine(t, s)
	approved.start(nil)
	_, err = s.Approve(approved.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)
	revoke(approved)
	approved.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorExpiredToken)
	require.Equal(t, gen.SessionStateENDED, s.Sessions()[1].Session.State)
	require.Equal(t, gen.AskStateAPPROVED, s.Sessions()[1].Asks[0].State)
	require.Equal(t, gen.GrantStateREVOKED, s.Sessions()[1].Session.Grants[0].State)

	live := started(t, s, "gcp")
	revoke(live) // the code is spent
	require.Equal(t, gen.SessionStateACTIVE, live.session().State)

	unknown := newMachine(t, s)
	unknown.device.DeviceCode = "nothing"
	revoke(unknown)
}

func TestRefresh_EndsWithTheSession(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	got := read[gen.TokenResponse](m.renew(), http.StatusOK)
	require.NotEqual(t, m.access, got.AccessToken)
	require.Equal(t, gen.TokenResponse{AccessToken: got.AccessToken, TokenType: gen.TokenResponseTokenTypeDPoP, ExpiresIn: 600}, got)
	read[gen.TokenResponse](m.renew(), http.StatusOK) // the refresh token stays good

	s.clock.Advance(30 * time.Minute)
	over := m.renew().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidGrant)
	require.Nil(t, over.EndReason)
	require.Nil(t, over.HelpURL)
}

func TestOAuthMetadata(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	require.Equal(t, gen.OAuthMetadata{
		Issuer:                            s.url,
		DeviceAuthorizationEndpoint:       s.url + "/oauth/device_authorization",
		TokenEndpoint:                     s.url + "/oauth/token",
		RevocationEndpoint:                s.url + "/oauth/revoke",
		GrantTypesSupported:               []string{deviceGrant, "refresh_token"},
		ResponseTypesSupported:            []string{"none"},
		TokenEndpointAuthMethodsSupported: []string{"none"},
		DpopSigningAlgValuesSupported:     &[]string{"ES256"},
	}, read[gen.OAuthMetadata](s.get(t, "/.well-known/oauth-authorization-server"), http.StatusOK))
}
