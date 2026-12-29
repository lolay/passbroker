// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker_test

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

const sessionPath = "/session/v1/session"

// getWith reads the session with the proofs given and nothing else changed.
func (m *machine) getWith(proofs ...string) *reply {
	m.t.Helper()
	req := request(m.t, http.MethodGet, m.s.url+sessionPath, "", "")
	req.Header.Set("Authorization", "DPoP "+m.access)
	req.Header["Dpop"] = proofs
	return m.s.send(m.t, req)
}

// badProofs are proofs no route may take, made from a good one's claims.
func badProofs(m *machine, good map[string]any) map[string]string {
	other := newMachine(m.t, m.s)
	private := m.jwk()
	private["d"] = b64(make([]byte, 32))
	offCurve := m.jwk()
	offCurve["y"] = offCurve["x"]
	header := func(name string, value any) map[string]any {
		return with(map[string]any{"typ": "dpop+jwt", "alg": "ES256", "jwk": m.jwk()}, name, value)
	}
	fresh := func() map[string]any { return with(good, "jti", newJTI()) }
	encoded := func(v any) string {
		data, err := json.Marshal(v)
		require.NoError(m.t, err)
		return string(data)
	}
	// repeated is v's JSON with one member written a second time, which no JWT
	// library refuses on its own.
	repeated := func(v any, member string) []byte { return []byte("{" + member + "," + encoded(v)[1:]) }
	goodHeader := header("typ", "dpop+jwt")
	jwkTwice := `{"typ":"dpop+jwt","alg":"ES256","jwk":` + string(repeated(m.jwk(), `"kty":"EC"`)) + "}"
	parts := strings.Split(m.proof(fresh()), ".")
	otherParts := strings.Split(m.proof(fresh()), ".")
	return map[string]string{
		"not a JWT":                   "nonsense",
		"empty":                       "",
		"no signature":                parts[0] + "." + parts[1] + ".",
		"another proof's signature":   parts[0] + "." + parts[1] + "." + otherParts[2],
		"another proof's claims":      parts[0] + "." + otherParts[1] + "." + parts[2],
		"padded":                      parts[0] + "=." + parts[1] + "." + parts[2],
		"typ JWT":                     m.sign(header("typ", "JWT"), fresh()),
		"no typ":                      m.sign(header("typ", nil), fresh()),
		"alg none":                    m.sign(header("alg", "none"), fresh()),
		"alg HS256":                   m.sign(header("alg", "HS256"), fresh()),
		"crit":                        m.sign(header("crit", []string{"exp"}), fresh()),
		"alg twice":                   m.signRaw(repeated(goodHeader, `"alg":"ES256"`), []byte(encoded(fresh()))),
		"a claim twice":               m.signRaw([]byte(encoded(goodHeader)), repeated(fresh(), `"htm":"GET"`)),
		"a jwk member twice":          m.signRaw([]byte(jwkTwice), []byte(encoded(fresh()))),
		"four parts":                  parts[0] + "." + parts[1] + "." + parts[2] + "." + parts[2],
		"no jwk":                      m.sign(header("jwk", nil), fresh()),
		"private jwk":                 m.sign(header("jwk", private), fresh()),
		"jwk off the curve":           m.sign(header("jwk", offCurve), fresh()),
		"jwk of another key":          m.sign(header("jwk", other.jwk()), fresh()),
		"no jti":                      m.proof(with(good, "jti", nil)),
		"empty jti":                   m.proof(with(good, "jti", "")),
		"long jti":                    m.proof(with(good, "jti", strings.Repeat("x", 257))),
		"no htm":                      m.proof(with(fresh(), "htm", nil)),
		"another htm":                 m.proof(with(fresh(), "htm", http.MethodDelete)),
		"htm in another case":         m.proof(with(fresh(), "htm", strings.ToLower(good["htm"].(string)))),
		"no htu":                      m.proof(with(fresh(), "htu", nil)),
		"another path":                m.proof(with(fresh(), "htu", m.s.url+"/session/v1/config")),
		"another host":                m.proof(with(fresh(), "htu", strings.Replace(good["htu"].(string), "127.0.0.1", "evil.example", 1))),
		"another scheme":              m.proof(with(fresh(), "htu", strings.Replace(good["htu"].(string), "http:", "https:", 1))),
		"htu with a user":             m.proof(with(fresh(), "htu", strings.Replace(good["htu"].(string), "//", "//a@", 1))),
		"relative htu":                m.proof(with(fresh(), "htu", sessionPath)),
		"no iat":                      m.proof(with(fresh(), "iat", nil)),
		"iat as text":                 m.proof(with(fresh(), "iat", "now")),
		"stale iat":                   m.proof(with(fresh(), "iat", m.s.clock.Now().Add(-61*time.Second).Unix())),
		"iat ahead":                   m.proof(with(fresh(), "iat", m.s.clock.Now().Add(61*time.Second).Unix())),
		"iat out of any time's range": m.proof(with(fresh(), "iat", 1e300)),
	}
}

func newJTI() string { return rand.Text() }

func TestDPoP_ResourceRoutesRefuseABadProof(t *testing.T) {
	t.Parallel()
	m := started(t, newServer(t, fakebroker.Options{}), "gcp")
	good := m.claims(http.MethodGet, m.s.url+sessionPath, m.access)

	bad := badProofs(m, good)
	bad["no ath"] = m.proof(with(good, "ath", nil))
	bad["another token's ath"] = m.proof(with(good, "ath", b64([]byte("not the hash"))))
	for name, proof := range bad {
		t.Run(name, func(t *testing.T) {
			got := m.getWith(proof)
			got.t = t
			p := got.problem(http.StatusUnauthorized, gen.ProblemTypeDPoPProofInvalid)
			require.NotEmpty(t, *p.Detail)
			require.Contains(t, got.header.Get("WWW-Authenticate"), `DPoP error="invalid_dpop_proof"`)
		})
	}
	m.getWith().problem(http.StatusUnauthorized, gen.ProblemTypeDPoPProofInvalid)
	m.getWith(m.proof(good), m.proof(with(good, "jti", "second"))).
		problem(http.StatusUnauthorized, gen.ProblemTypeDPoPProofInvalid)

	require.Equal(t, http.StatusOK, m.getWith(m.proof(with(good, "jti", "last"))).status, "and the claims were good")
}

func TestDPoP_OAuthRoutesRefuseABadProof(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	m.start(map[string]string{"providers": "gcp"})
	form := url.Values{"grant_type": {deviceGrant}, "device_code": {m.device.DeviceCode}, "client_id": {"passbroker-cli"}}
	for name, proof := range badProofs(m, m.claims(http.MethodPost, s.url+"/oauth/token", "")) {
		t.Run(name, func(t *testing.T) {
			got := m.postWith("/oauth/token", form, proof)
			got.t = t
			got.oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidDpopProof)
		})
	}
	m.postWith("/oauth/token", form).oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidDpopProof)
	m.postWith("/oauth/revoke", url.Values{"token": {m.device.DeviceCode}}).
		oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidDpopProof)
	m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorAuthorizationPending)
}

func TestDPoP_AnotherMachinesKeyIsRefusedEverywhere(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	waiting := newMachine(t, s)
	waiting.start(nil)

	thief := newMachine(t, s)
	thief.access, thief.refresh, thief.device = m.access, m.refresh, waiting.device
	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, sessionPath, ""},
		{http.MethodGet, sessionPath + "/events", ""},
		{http.MethodPost, sessionPath + "/asks", `{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`},
		{http.MethodGet, sessionPath + "/asks/0", ""},
		{http.MethodPost, sessionPath + "/asks/0:cancel", ""},
		{http.MethodPost, sessionPath + "/grants/gcp:mintToken", ""},
		{http.MethodPost, sessionPath + ":end", ""},
		{http.MethodPost, sessionPath + ":confirmCleared", `{"providers":[]}`},
	} {
		thief.call(route.method, route.path, route.body).problem(http.StatusUnauthorized, gen.ProblemTypeDPoPProofInvalid)
	}
	thief.renew().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidDpopProof)
	thief.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidDpopProof)
	thief.post("/oauth/revoke", url.Values{"token": {waiting.device.DeviceCode}}).
		oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidDpopProof)

	require.Equal(t, gen.SessionStateACTIVE, m.session().State)
	waiting.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorAuthorizationPending)
}

func TestDPoP_AProofWorksOnce(t *testing.T) {
	t.Parallel()
	m := started(t, newServer(t, fakebroker.Options{}), "gcp")
	// Dated as far ahead as is taken, so it outlives a window that forgot too soon.
	ahead := with(m.claims(http.MethodGet, m.s.url+sessionPath, m.access), "iat", epoch.Add(60*time.Second).Unix())
	proof := m.proof(ahead)
	require.Equal(t, http.StatusOK, m.getWith(proof).status)
	m.getWith(proof).problem(http.StatusUnauthorized, gen.ProblemTypeDPoPProofInvalid)

	m.s.clock.Advance(120 * time.Second)
	require.Equal(t, http.StatusOK, m.call(http.MethodGet, sessionPath, "").status, "which also prunes")
	replayed := m.getWith(proof).problem(http.StatusUnauthorized, gen.ProblemTypeDPoPProofInvalid)
	require.Contains(t, *replayed.Detail, "jti", "its iat is still in the window")

	resigned := m.proof(ahead) // the same claims, another signature
	replayed = m.getWith(resigned).problem(http.StatusUnauthorized, gen.ProblemTypeDPoPProofInvalid)
	require.Contains(t, *replayed.Detail, "jti")

	// Another key's proof may have the same jti.
	other := started(t, m.s, "gcp")
	claims := with(other.claims(http.MethodGet, m.s.url+sessionPath, other.access), "jti", ahead["jti"])
	require.Equal(t, http.StatusOK, other.getWith(other.proof(claims)).status)
}

func TestDPoP_WhatAProofMayVary(t *testing.T) {
	t.Parallel()
	m := started(t, newServer(t, fakebroker.Options{}), "gcp")
	good := m.claims(http.MethodGet, m.s.url+sessionPath, m.access)
	for name, claims := range map[string]map[string]any{
		"iat a window old":   with(good, "iat", epoch.Add(-60*time.Second).Unix()),
		"iat a window ahead": with(good, "iat", epoch.Add(60*time.Second).Unix()),
		"fractional iat":     with(good, "iat", float64(epoch.Unix())+0.5),
		"query and fragment": with(good, "htu", m.s.url+sessionPath+"?a=b#c"),
		"scheme in capitals": with(good, "htu", strings.Replace(m.s.url, "http", "HTTP", 1)+sessionPath),
		"a nonce unasked":    with(good, "nonce", "anything"),
		"an unknown claim":   with(good, "extra", true),
	} {
		t.Run(name, func(t *testing.T) {
			claims["jti"] = name
			require.Equal(t, http.StatusOK, m.getWith(m.proof(claims)).status)
		})
	}
}

func TestDPoP_ServerNonce(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{RequireNonce: true})
	m := newMachine(t, s)
	m.start(map[string]string{"providers": "gcp"})
	_, err := s.Approve(m.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)

	refused := m.poll()
	refused.oauthError(http.StatusBadRequest, gen.OAuthErrorErrorUseDpopNonce)
	m.nonce = refused.header.Get("DPoP-Nonce")
	require.NotEmpty(t, m.nonce)
	m.redeem()
	require.Equal(t, http.StatusOK, m.call(http.MethodGet, sessionPath, "").status)

	first := m.nonce
	for name, nonce := range map[string]any{"none": nil, "wrong": "guess", "a number": 7} {
		t.Run(name, func(t *testing.T) {
			got := m.getWith(m.proof(with(m.claims(http.MethodGet, s.url+sessionPath, m.access), "nonce", nonce)))
			got.t = t
			got.problem(http.StatusUnauthorized, gen.ProblemTypeAboutBlank)
			require.Contains(t, got.header.Get("WWW-Authenticate"), `error="use_dpop_nonce"`)
			require.Equal(t, first, got.header.Get("DPoP-Nonce"))
		})
	}

	// A proof refused for its nonce alone hasn't spent its jti, and one whose
	// signature is bad isn't told to try another nonce.
	claims := m.claims(http.MethodGet, s.url+sessionPath, m.access)
	m.getWith(m.proof(with(claims, "nonce", "guess"))).problem(http.StatusUnauthorized, gen.ProblemTypeAboutBlank)
	require.Equal(t, http.StatusOK, m.getWith(m.proof(claims)).status)

	s.clock.Advance(5 * time.Minute)
	previous := m.call(http.MethodGet, sessionPath, "")
	require.Equal(t, http.StatusOK, previous.status, "the one before still works")
	second := previous.header.Get("DPoP-Nonce")
	require.NotEqual(t, first, second, "and the next comes with the answer")
	s.clock.Advance(4 * time.Minute)
	m.nonce = second
	require.Equal(t, http.StatusOK, m.renew().status)
	s.clock.Advance(time.Minute)
	m.nonce = first
	m.renew().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorUseDpopNonce)
}

func TestAccessToken_Refusals(t *testing.T) {
	t.Parallel()
	m := started(t, newServer(t, fakebroker.Options{}), "gcp")
	for name, authorization := range map[string][]string{
		"none":        nil,
		"Bearer":      {"Bearer " + m.access},
		"no token":    {"DPoP "},
		"two headers": {"DPoP " + m.access, "DPoP " + m.access},
		"unknown":     {"DPoP nobody-issued-this"},
	} {
		t.Run(name, func(t *testing.T) {
			req := m.request(http.MethodGet, sessionPath, "")
			req.Header["Authorization"] = authorization
			got := m.s.send(t, req)
			got.problem(http.StatusUnauthorized, gen.ProblemTypeAboutBlank)
			require.True(t, strings.HasPrefix(got.header.Get("WWW-Authenticate"), "DPoP "))
			require.Contains(t, got.header.Get("WWW-Authenticate"), `algs="ES256"`)
		})
	}

	m.s.clock.Advance(599 * time.Second)
	require.Equal(t, http.StatusOK, m.call(http.MethodGet, sessionPath, "").status)
	m.s.clock.Advance(time.Second)
	m.call(http.MethodGet, sessionPath, "").problem(http.StatusUnauthorized, gen.ProblemTypeAboutBlank)
	renewed := read[gen.TokenResponse](m.renew(), http.StatusOK)
	m.access = renewed.AccessToken
	require.Equal(t, http.StatusOK, m.call(http.MethodGet, sessionPath, "").status)
}

func TestOrigins_AProofForAnotherHostIsRefused(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{Origins: []string{"https://Broker.example:443", "http://127.0.0.1:1"}})
	s.get(t, "/session/v1/config").problem(http.StatusMisdirectedRequest, gen.ProblemTypeAboutBlank)

	// The Host names the origin, whatever scheme reached this process.
	req := request(t, http.MethodGet, s.url+"/session/v1", "", "")
	req.Host = "broker.example"
	index := read[gen.IndexEnvelope](s.send(t, req), http.StatusOK)
	require.Equal(t, "https://broker.example/session/v1/docs", index.Data.Docs)

	_, err := fakebroker.New(fakebroker.Options{Origins: []string{"broker.example"}})
	require.Error(t, err)
}
