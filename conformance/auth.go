// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// deviceCode is operation 1's answer and RFC 8628's errors on operation 2.
func (s *suite) deviceCode(t *testing.T) {
	t.Run("the authorization", func(t *testing.T) {
		m := s.machine(t)
		got := m.begin(t, nil)
		require.Regexp(t, `^[0-9BCDFGHJKMNPQRSTVWXYZ]{4}-[0-9BCDFGHJKMNPQRSTVWXYZ]{4}$`, got.UserCode)
		require.Equal(t, s.config.AskSeconds, got.ExpiresIn)
		require.Equal(t, s.config.PollIntervalSeconds, got.Interval)
		require.Empty(t, got.Number)
		require.NotEmpty(t, got.VerificationURI)
		require.NotEmpty(t, got.VerificationURIComplete)
		require.NotEmpty(t, got.DeviceCode)
		require.NotEmpty(t, got.SessionName)

		// A hint gets a number whether or not anyone answers to it, so the answer
		// can't tell which accounts exist.
		for _, hint := range []string{s.target.Account, "nobody-" + got.SessionName + "@example.invalid"} {
			other := s.machine(t)
			require.Regexp(t, `^[1-9][0-9]$`, other.begin(t, map[string]string{"login_hint": hint}).Number)
		}
	})

	t.Run("pending, then slow_down when polled early", func(t *testing.T) {
		m := s.started(t, nil)
		oauthError(t, m.poll(t), http.StatusBadRequest, gen.OAuthErrorErrorAuthorizationPending)
		early := m.post(t, s.endpoints.TokenEndpoint, m.pollForm())
		oauthError(t, early, http.StatusBadRequest, gen.OAuthErrorErrorSlowDown)
	})

	t.Run("access_denied", func(t *testing.T) {
		m := s.started(t, nil)
		s.deny(t, m.code())
		oauthError(t, m.poll(t), http.StatusBadRequest, gen.OAuthErrorErrorAccessDenied)
	})

	t.Run("a code works once", func(t *testing.T) {
		m := s.started(t, nil)
		s.approve(t, m.code(), Approval{})
		m.redeem(t)
		oauthError(t, m.poll(t), http.StatusBadRequest, gen.OAuthErrorErrorInvalidGrant)
	})

	t.Run("requests it can't take", func(t *testing.T) {
		m := s.started(t, nil)
		token := s.endpoints.TokenEndpoint
		for name, tt := range map[string]struct {
			form url.Values
			want gen.OAuthErrorError
		}{
			"no grant type":    {url.Values{"client_id": {clientID}}, gen.OAuthErrorErrorInvalidRequest},
			"another grant":    {url.Values{"grant_type": {"password"}, "client_id": {clientID}}, gen.OAuthErrorErrorUnsupportedGrantType},
			"no device code":   {url.Values{"grant_type": {deviceGrant}, "client_id": {clientID}}, gen.OAuthErrorErrorInvalidRequest},
			"an unknown code":  {url.Values{"grant_type": {deviceGrant}, "client_id": {clientID}, "device_code": {"x"}}, gen.OAuthErrorErrorInvalidGrant},
			"another client":   {url.Values{"grant_type": {deviceGrant}, "client_id": {"x"}, "device_code": {m.start.DeviceCode}}, gen.OAuthErrorErrorInvalidClient},
			"an unknown token": {url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"x"}}, gen.OAuthErrorErrorInvalidGrant},
		} {
			t.Run(name, func(t *testing.T) {
				other := s.machine(t)
				oauthError(t, other.post(t, token, tt.form), http.StatusBadRequest, tt.want)
			})
		}
		for name, tt := range map[string]struct {
			params map[string]string
			want   gen.OAuthErrorError
		}{
			"another scope":           {map[string]string{"scope": "admin"}, gen.OAuthErrorErrorInvalidScope},
			"an unknown provider":     {map[string]string{"providers": "gpc"}, gen.OAuthErrorErrorInvalidRequest},
			"no key":                  {map[string]string{"dpop_jkt": ""}, gen.OAuthErrorErrorInvalidRequest},
			"no source":               {map[string]string{"source": ""}, gen.OAuthErrorErrorInvalidRequest},
			"a sample with providers": {map[string]string{"sample": "true"}, gen.OAuthErrorErrorInvalidRequest},
		} {
			t.Run(name, func(t *testing.T) {
				r := s.send(t, s.request(t, http.MethodPost, s.endpoints.DeviceAuthorizationEndpoint,
					"application/x-www-form-urlencoded", s.machine(t).startForm(t, tt.params).Encode()))
				oauthError(t, r, http.StatusBadRequest, tt.want)
			})
		}
	})
}

// dpop is that the key the session started with is the only one that can use it
// (RFC 9449).
func (s *suite) dpop(t *testing.T) {
	// refused is a call that must not work: a proof problem, or for the token
	// itself a plain 401.
	refused := func(t *testing.T, r *reply, kind gen.ProblemType) {
		t.Helper()
		problem(t, r, http.StatusUnauthorized, kind)
		require.Contains(t, r.header.Get("WWW-Authenticate"), "DPoP")
	}

	t.Run("a token replayed with another key", func(t *testing.T) {
		m := s.active(t)
		require.Equal(t, gen.SessionStateACTIVE, m.getSession(t).State)
		thief := s.machine(t)
		thief.access, thief.refresh, thief.nonce = m.access, m.refresh, m.nonce
		for _, call := range []struct{ method, path string }{
			{http.MethodGet, sessionPath},
			{http.MethodGet, sessionPath + "/events"},
			{http.MethodPost, sessionPath + "/grants/" + s.target.Providers[0] + ":mintToken"},
			{http.MethodPost, sessionPath + ":end"},
		} {
			refused(t, thief.call(t, call.method, call.path, ""), gen.ProblemTypeDPoPProofInvalid)
		}
		oauthError(t, thief.renew(t), http.StatusBadRequest, gen.OAuthErrorErrorInvalidDpopProof)
		require.Equal(t, gen.SessionStateACTIVE, m.getSession(t).State)
		require.Equal(t, http.StatusOK, m.renew(t).status, "the machine's own key still works")
	})

	t.Run("a device code polled or cancelled with another key", func(t *testing.T) {
		m := s.started(t, nil)
		thief := s.machine(t)
		thief.start = m.start
		oauthError(t, thief.poll(t), http.StatusBadRequest, gen.OAuthErrorErrorInvalidDpopProof)
		r := thief.post(t, s.endpoints.RevocationEndpoint, url.Values{"token": {m.start.DeviceCode}, "client_id": {clientID}})
		oauthError(t, r, http.StatusBadRequest, gen.OAuthErrorErrorInvalidDpopProof)
		s.approve(t, m.code(), Approval{})
		m.redeem(t)
	})

	t.Run("proofs it can't take", func(t *testing.T) {
		m := s.active(t)
		m.getSession(t) // for the nonce, if the broker asks for one
		target := s.target.BaseURL + sessionPath
		claims := func(change func(map[string]any)) string {
			c := m.claims(t, http.MethodGet, target, m.access)
			change(c)
			return m.sign(t, c)
		}
		send := func(t *testing.T, proof ...string) *reply {
			t.Helper()
			req := s.request(t, http.MethodGet, sessionPath, "", "")
			req.Header.Set("Authorization", "DPoP "+m.access)
			for _, p := range proof {
				req.Header.Add("DPoP", p)
			}
			return s.send(t, req)
		}
		used := claims(func(map[string]any) {})
		require.Equal(t, http.StatusOK, send(t, used).status)
		for name, proof := range map[string][]string{
			"none":           nil,
			"two":            {claims(func(map[string]any) {}), claims(func(map[string]any) {})},
			"not a JWT":      {"nonsense"},
			"used before":    {used},
			"another method": {claims(func(c map[string]any) { c["htm"] = http.MethodPost })},
			"another URI":    {claims(func(c map[string]any) { c["htu"] = target + "/x" })},
			"no ath":         {claims(func(c map[string]any) { delete(c, "ath") })},
			"an old iat":     {claims(func(c map[string]any) { c["iat"] = s.now(t).Add(-5 * time.Minute).Unix() })},
			"a future iat":   {claims(func(c map[string]any) { c["iat"] = s.now(t).Add(5 * time.Minute).Unix() })},
		} {
			t.Run(name, func(t *testing.T) {
				refused(t, send(t, proof...), gen.ProblemTypeDPoPProofInvalid)
			})
		}
	})

	t.Run("a token it can't take", func(t *testing.T) {
		m := s.active(t)
		m.getSession(t)
		bearer := m.authorized(t, http.MethodGet, sessionPath, "")
		bearer.Header.Set("Authorization", "Bearer "+m.access)
		refused(t, s.send(t, bearer), gen.ProblemTypeAboutBlank)
		m.access = "unknown"
		refused(t, m.call(t, http.MethodGet, sessionPath, ""), gen.ProblemTypeAboutBlank)
		refused(t, s.get(t, sessionPath), gen.ProblemTypeAboutBlank)
	})
}
