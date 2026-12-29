// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"math/big"
	mathrand "math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

var epoch = time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)

const (
	deviceGrant = "urn:ietf:params:oauth:grant-type:device_code"
	sourceJSON  = `{"platform":"CLAUDE","repository":"lolay/agent-images","ref":"main","commit":"","host":"vm","os":"linux","arch":"amd64","cliVersion":"0.3.1"}`
)

// server is a broker on a real listener, with a clock that stands still.
type server struct {
	*fakebroker.Broker
	clock *fakebroker.FakeClock
	url   string
}

func newServer(t *testing.T, opts fakebroker.Options) *server {
	t.Helper()
	clock := fakebroker.NewFakeClock(epoch)
	opts.Clock = clock
	b, err := fakebroker.New(opts)
	require.NoError(t, err)
	srv := httptest.NewServer(b)
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	return &server{Broker: b, clock: clock, url: srv.URL}
}

// machine is a VM: a key, and the codes and tokens it was given.
type machine struct {
	t       *testing.T
	s       *server
	key     *ecdsa.PrivateKey
	device  gen.DeviceAuthorizationResponse
	access  string
	refresh string
	nonce   string
}

func newMachine(t *testing.T, s *server) *machine {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return &machine{t: t, s: s, key: key}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (m *machine) jwk() map[string]any {
	point, err := m.key.PublicKey.Bytes()
	require.NoError(m.t, err)
	return map[string]any{"kty": "EC", "crv": "P-256", "x": b64(point[1:33]), "y": b64(point[33:])}
}

func (m *machine) thumbprint() string {
	jwk := m.jwk()
	sum := sha256.Sum256([]byte(`{"crv":"P-256","kty":"EC","x":"` + jwk["x"].(string) + `","y":"` + jwk["y"].(string) + `"}`))
	return b64(sum[:])
}

// claims are a good proof's, for one call.
func (m *machine) claims(method, target, token string) map[string]any {
	c := map[string]any{
		"jti": rand.Text(), "htm": method, "htu": target, "iat": m.s.clock.Now().Unix(),
	}
	if token != "" {
		sum := sha256.Sum256([]byte(token))
		c["ath"] = b64(sum[:])
	}
	if m.nonce != "" {
		c["nonce"] = m.nonce
	}
	return c
}

func (m *machine) sign(header, claims map[string]any) string {
	h, err := json.Marshal(header)
	require.NoError(m.t, err)
	c, err := json.Marshal(claims)
	require.NoError(m.t, err)
	return m.signRaw(h, c)
}

// signRaw signs a header and a payload as they are, JSON or not.
func (m *machine) signRaw(header, payload []byte) string {
	input := b64(header) + "." + b64(payload)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, m.key, digest[:])
	require.NoError(m.t, err)
	return input + "." + b64(append(fixed(r), fixed(s)...))
}

func fixed(n *big.Int) []byte { return n.FillBytes(make([]byte, 32)) }

func (m *machine) proof(claims map[string]any) string {
	return m.sign(map[string]any{"typ": "dpop+jwt", "alg": "ES256", "jwk": m.jwk()}, claims)
}

// reply is a response, read to the end.
type reply struct {
	t      *testing.T
	header http.Header
	body   []byte
	status int
}

func (s *server) send(t *testing.T, req *http.Request) *reply {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Regexp(t, `^\d+\.\d+\.\d+$`, resp.Header.Get("Passbroker-Contract"))
	require.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`, resp.Header.Get("Passbroker-Request-Id"))
	return &reply{t: t, status: resp.StatusCode, header: resp.Header, body: body}
}

// read decodes the whole body as a T, and fails on a member the contract's type
// doesn't have.
func read[T any](r *reply, status int) T {
	r.t.Helper()
	require.Equal(r.t, status, r.status, "%s", r.body)
	var v T
	dec := json.NewDecoder(bytes.NewReader(r.body))
	dec.DisallowUnknownFields()
	require.NoError(r.t, dec.Decode(&v), "%s", r.body)
	return v
}

func (r *reply) problem(status int, kind gen.ProblemType) gen.Problem {
	r.t.Helper()
	p := read[gen.Problem](r, status)
	require.Equal(r.t, kind, p.Type)
	require.Equal(r.t, status, p.Status)
	require.NotEmpty(r.t, p.Title)
	require.Equal(r.t, "urn:uuid:"+r.header.Get("Passbroker-Request-Id"), p.Instance)
	require.Equal(r.t, "application/problem+json", r.header.Get("Content-Type"))
	return p
}

func (r *reply) oauthError(status int, code gen.OAuthErrorError) gen.OAuthError {
	r.t.Helper()
	e := read[gen.OAuthError](r, status)
	require.Equal(r.t, code, e.Error)
	require.Equal(r.t, "no-store", r.header.Get("Cache-Control"))
	return e
}

func request(t *testing.T, method, target, contentType, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	require.NoError(t, err)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return req
}

func (s *server) get(t *testing.T, path string) *reply {
	t.Helper()
	return s.send(t, request(t, http.MethodGet, s.url+path, "", ""))
}

// post sends an OAuth form with a good proof.
func (m *machine) post(path string, form url.Values) *reply {
	m.t.Helper()
	return m.postWith(path, form, m.proof(m.claims(http.MethodPost, m.s.url+path, "")))
}

func (m *machine) postWith(path string, form url.Values, proofs ...string) *reply {
	m.t.Helper()
	req := request(m.t, http.MethodPost, m.s.url+path, "application/x-www-form-urlencoded", form.Encode())
	req.Header["Dpop"] = proofs
	return m.s.send(m.t, req)
}

func (m *machine) startForm(extra map[string]string) url.Values {
	form := url.Values{
		"client_id": {"passbroker-cli"}, "scope": {"session"}, "session_name": {"brave-otter"},
		"source": {sourceJSON}, "dpop_jkt": {m.thumbprint()},
	}
	for name, value := range extra {
		form.Set(name, value)
	}
	return form
}

// start asks for a session.
func (m *machine) start(extra map[string]string) gen.DeviceAuthorizationResponse {
	m.t.Helper()
	m.device = read[gen.DeviceAuthorizationResponse](m.postWith("/oauth/device_authorization", m.startForm(extra)), 200)
	return m.device
}

func (m *machine) poll() *reply {
	m.t.Helper()
	return m.post("/oauth/token", url.Values{
		"grant_type": {deviceGrant}, "device_code": {m.device.DeviceCode}, "client_id": {"passbroker-cli"},
	})
}

// redeem polls an approved start and keeps its tokens.
func (m *machine) redeem() gen.PollTokenResponse {
	m.t.Helper()
	got := read[gen.PollTokenResponse](m.poll(), 200)
	m.access = got.AccessToken
	if got.RefreshToken != nil {
		m.refresh = *got.RefreshToken
	}
	return got
}

func (m *machine) renew() *reply {
	m.t.Helper()
	return m.post("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {m.refresh}})
}

// started is a machine whose session has the given providers granted.
func started(t *testing.T, s *server, providers string) *machine {
	t.Helper()
	m := newMachine(t, s)
	m.start(map[string]string{"providers": providers})
	_, err := s.Approve(m.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)
	m.redeem()
	return m
}

// request builds a /session/v1 call with the access token and a good proof.
func (m *machine) request(method, path, body string) *http.Request {
	m.t.Helper()
	contentType := ""
	if body != "" {
		contentType = "application/json"
	}
	req := request(m.t, method, m.s.url+path, contentType, body)
	target, _, _ := strings.Cut(m.s.url+path, "?")
	req.Header.Set("Authorization", "DPoP "+m.access)
	req.Header.Set("DPoP", m.proof(m.claims(method, target, m.access)))
	return req
}

func (m *machine) call(method, path, body string) *reply {
	m.t.Helper()
	return m.s.send(m.t, m.request(method, path, body))
}

func (m *machine) session() gen.Session {
	m.t.Helper()
	return read[gen.SessionEnvelope](m.call(http.MethodGet, "/session/v1/session", ""), 200).Data
}

func (m *machine) createAsk(key, body string) *reply {
	m.t.Helper()
	req := m.request(http.MethodPost, "/session/v1/session/asks", body)
	req.Header.Set("Idempotency-Key", key)
	return m.s.send(m.t, req)
}

func (m *machine) ask(body string) gen.Ask {
	m.t.Helper()
	return read[gen.AskEnvelope](m.createAsk(rand.Text(), body), 201).Data
}

func (m *machine) mint(provider string) *reply {
	m.t.Helper()
	return m.call(http.MethodPost, "/session/v1/session/grants/"+provider+":mintToken", "")
}

func with(claims map[string]any, name string, value any) map[string]any {
	c := maps.Clone(claims)
	if value == nil {
		delete(c, name)
	} else {
		c[name] = value
	}
	return c
}

func seeded(seed byte) io.Reader { return mathrand.NewChaCha8([32]byte{seed}) }

func grantOf(t *testing.T, s gen.Session, provider string) gen.Grant {
	t.Helper()
	for _, g := range s.Grants {
		if g.Provider == provider {
			return g
		}
	}
	require.Failf(t, "no grant", "%s has no %s grant", s.Name, provider)
	return gen.Grant{}
}
