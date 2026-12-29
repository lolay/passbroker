// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
)

const (
	clientID    = "passbroker-cli"
	deviceGrant = "urn:ietf:params:oauth:grant-type:device_code"

	sessionPath = "/session/v1/session"
	asksPath    = sessionPath + "/asks"

	// problemBase is where problem types live.
	problemBase = "https://api.passbroker.io/problems/"

	// timeout is the longest the suite waits for any answer, which is past the
	// longest long poll.
	timeout = time.Minute
)

// suite is one run against a target.
type suite struct {
	contract  *contract
	target    Target
	endpoints gen.OAuthMetadata
	config    gen.Config
}

func newSuite(t *testing.T, target Target) *suite {
	t.Helper()
	require.NotEmpty(t, target.BaseURL, "Target.BaseURL")
	require.NotNil(t, target.Person, "Target.Person")
	require.NotEmpty(t, target.Organization, "Target.Organization")
	require.NotEmpty(t, target.Account, "Target.Account")
	target.BaseURL = strings.TrimSuffix(target.BaseURL, "/")
	if target.Providers == [3]string{} {
		target.Providers = [3]string{"gcp", "github", "azure"}
	}
	if target.MaxWait == 0 {
		target.MaxWait = time.Minute
	}
	if target.HTTPClient == nil {
		target.HTTPClient = http.DefaultClient
	}
	s := &suite{target: target, contract: loadContract(t, target.BaseURL)}
	s.endpoints = read[gen.OAuthMetadata](t, s.get(t, "/.well-known/oauth-authorization-server"), http.StatusOK)
	s.config = read[gen.ConfigEnvelope](t, s.get(t, "/session/v1/config"), http.StatusOK).Data
	return s
}

// --- Time -----------------------------------------------------------------------

func (s *suite) now(t *testing.T) time.Time {
	t.Helper()
	if s.target.Clock == nil {
		return time.Now()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), timeout)
	defer cancel()
	now, err := s.target.Clock.Now(ctx)
	require.NoError(t, err, "Clock.Now")
	return now
}

// needs skips a case that would wait longer than the target allows.
func (s *suite) needs(t *testing.T, d time.Duration) {
	t.Helper()
	if s.target.Clock == nil && d > s.target.MaxWait {
		t.Skipf("waits %s: give the Target a Clock, or a MaxWait that long", d)
	}
}

// wait lets d pass for the broker.
func (s *suite) wait(t *testing.T, d time.Duration) {
	t.Helper()
	s.needs(t, d)
	if s.target.Clock != nil {
		require.NoError(t, s.target.Clock.Advance(t.Context(), d), "Clock.Advance")
		return
	}
	select {
	case <-time.After(d):
	case <-t.Context().Done():
		require.NoError(t, t.Context().Err())
	}
}

// --- HTTP -----------------------------------------------------------------------

// reply is a response, read to the end and checked against the contract.
type reply struct {
	header http.Header
	body   []byte
	status int
}

func (s *suite) request(t *testing.T, method, target, contentType, body string) *http.Request {
	t.Helper()
	if !strings.Contains(target, "://") {
		target = s.target.BaseURL + target
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	require.NoError(t, err)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return req
}

// client doesn't follow redirects, which some answers are.
func (s *suite) client() *http.Client {
	c := *s.target.HTTPClient
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

// send makes a call. Every answer carries the contract's headers and, where the
// document has a schema for it, matches it.
func (s *suite) send(t *testing.T, req *http.Request) *reply {
	t.Helper()
	resp, err := s.client().Do(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	r := &reply{status: resp.StatusCode, header: resp.Header, body: body}
	s.checkHeaders(t, resp.Header)
	s.contract.check(t, req, r)
	return r
}

func (s *suite) checkHeaders(t *testing.T, h http.Header) {
	t.Helper()
	require.Regexp(t, `^\d+\.\d+\.\d+$`, h.Get("Passbroker-Contract"), "Passbroker-Contract")
	require.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`,
		h.Get("Passbroker-Request-Id"), "Passbroker-Request-Id")
}

func (s *suite) get(t *testing.T, path string) *reply {
	t.Helper()
	return s.send(t, s.request(t, http.MethodGet, path, "", ""))
}

// read decodes a body of a status as a T.
func read[T any](t *testing.T, r *reply, status int) T {
	t.Helper()
	require.Equal(t, status, r.status, "%s", r.body)
	var v T
	require.NoError(t, json.Unmarshal(r.body, &v), "%s", r.body)
	return v
}

// problem is an RFC 9457 answer of this type.
func problem(t *testing.T, r *reply, status int, kind gen.ProblemType) gen.Problem {
	t.Helper()
	p := read[gen.Problem](t, r, status)
	require.Equal(t, "application/problem+json", r.header.Get("Content-Type"))
	require.Equal(t, kind, p.Type, "%s", r.body)
	require.Equal(t, status, p.Status)
	require.NotEmpty(t, p.Title)
	require.Equal(t, "urn:uuid:"+r.header.Get("Passbroker-Request-Id"), p.Instance)
	return p
}

// oauthError is an RFC 6749 answer with this code.
func oauthError(t *testing.T, r *reply, status int, code gen.OAuthErrorError) gen.OAuthError {
	t.Helper()
	e := read[gen.OAuthError](t, r, status)
	require.Equal(t, code, e.Error, "%s", r.body)
	return e
}

// --- A machine ------------------------------------------------------------------

// machine is one the CLI runs on: a key, and what the broker gave it.
type machine struct {
	s        *suite
	key      *ecdsa.PrivateKey
	nonce    string // the broker's last DPoP-Nonce
	access   string
	refresh  string
	start    gen.DeviceAuthorizationResponse
	session  gen.Session // as the token response had it
	interval time.Duration
	polled   bool
}

func (s *suite) machine(t *testing.T) *machine {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return &machine{s: s, key: key}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// point is the key's public half, uncompressed.
func (m *machine) point(t *testing.T) []byte {
	t.Helper()
	point, err := m.key.PublicKey.Bytes()
	require.NoError(t, err)
	return point
}

// thumbprint is the key's, as RFC 7638 computes it.
func (m *machine) thumbprint(t *testing.T) string {
	t.Helper()
	point := m.point(t)
	sum := sha256.Sum256([]byte(`{"crv":"P-256","kty":"EC","x":"` + b64(point[1:33]) + `","y":"` + b64(point[33:]) + `"}`))
	return b64(sum[:])
}

// claims are a good proof's, for one call.
func (m *machine) claims(t *testing.T, method, target, token string) map[string]any {
	t.Helper()
	return m.claimsAt(m.s.now(t), method, target, token)
}

func (m *machine) claimsAt(now time.Time, method, target, token string) map[string]any {
	htu, _, _ := strings.Cut(target, "?")
	c := map[string]any{"jti": rand.Text(), "htm": method, "htu": htu, "iat": now.Unix()}
	if token != "" {
		sum := sha256.Sum256([]byte(token))
		c["ath"] = b64(sum[:])
	}
	if m.nonce != "" {
		c["nonce"] = m.nonce
	}
	return c
}

// sign is a DPoP proof with these claims.
func (m *machine) sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	proof, err := signed(m.key, m.point(t), claims)
	require.NoError(t, err)
	return proof
}

// signed is a proof by key, whose public half is point.
func signed(key *ecdsa.PrivateKey, point []byte, claims map[string]any) (string, error) {
	header, err := json.Marshal(map[string]any{
		"typ": "dpop+jwt", "alg": "ES256",
		"jwk": map[string]string{"kty": "EC", "crv": "P-256", "x": b64(point[1:33]), "y": b64(point[33:])},
	})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := b64(header) + "." + b64(payload)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	raw := make([]byte, 64)
	r.FillBytes(raw[:32])
	s.FillBytes(raw[32:])
	return input + "." + b64(raw), nil
}

// wantsNonce reports whether the broker asked for its nonce in the proof
// (RFC 9449 §8 and §9).
func wantsNonce(r *reply) bool {
	if strings.Contains(r.header.Get("WWW-Authenticate"), "use_dpop_nonce") {
		return true
	}
	var e struct {
		Error string `json:"error"`
	}
	return r.status == http.StatusBadRequest && json.Unmarshal(r.body, &e) == nil && e.Error == "use_dpop_nonce"
}

// proven makes a call with a proof, and once more when the broker asks for its
// nonce.
func (m *machine) proven(t *testing.T, build func() *http.Request) *reply {
	t.Helper()
	r := m.s.send(t, build())
	m.keepNonce(r.header)
	if wantsNonce(r) {
		r = m.s.send(t, build())
		m.keepNonce(r.header)
	}
	return r
}

func (m *machine) keepNonce(h http.Header) {
	if nonce := h.Get("DPoP-Nonce"); nonce != "" {
		m.nonce = nonce
	}
}

// post sends an OAuth form to an endpoint with this machine's proof.
func (m *machine) post(t *testing.T, endpoint string, form url.Values) *reply {
	t.Helper()
	return m.proven(t, func() *http.Request {
		req := m.s.request(t, http.MethodPost, endpoint, "application/x-www-form-urlencoded", form.Encode())
		req.Header.Set("DPoP", m.sign(t, m.claims(t, http.MethodPost, endpoint, "")))
		return req
	})
}

// authorized is a call with the access token and a good proof.
func (m *machine) authorized(t *testing.T, method, path, body string) *http.Request {
	t.Helper()
	contentType := ""
	if body != "" {
		contentType = "application/json"
	}
	req := m.s.request(t, method, path, contentType, body)
	req.Header.Set("Authorization", "DPoP "+m.access)
	req.Header.Set("DPoP", m.sign(t, m.claims(t, method, m.s.target.BaseURL+path, m.access)))
	return req
}

// call is a /session/v1 call, with any extra headers.
func (m *machine) call(t *testing.T, method, path, body string, headers ...string) *reply {
	t.Helper()
	return m.proven(t, func() *http.Request {
		req := m.authorized(t, method, path, body)
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		return req
	})
}

// --- The steps ------------------------------------------------------------------

// source is what the CLI detected, for a platform.
func source(platform gen.Platform) string {
	return `{"platform":"` + string(platform) + `","repository":"lolay/passbroker","ref":"main","commit":"",` +
		`"host":"conformance","os":"linux","arch":"amd64","cliVersion":"999.0.0"}`
}

// startForm is a START for the first two providers in the person's organization,
// with these parameters changed; an empty one is left out.
func (m *machine) startForm(t *testing.T, params map[string]string) url.Values {
	t.Helper()
	p := m.s.target.Providers
	form := url.Values{
		"client_id": {clientID}, "scope": {"session"}, "dpop_jkt": {m.thumbprint(t)},
		"session_name": {"conformance-" + strings.ToLower(rand.Text()[:8])},
		"source":       {source(gen.PlatformCLAUDE)}, "providers": {p[0] + " " + p[1]},
		"organization": {m.s.target.Organization},
	}
	for name, value := range params {
		if value == "" {
			form.Del(name)
			continue
		}
		form.Set(name, value)
	}
	return form
}

// begin asks for a session.
func (m *machine) begin(t *testing.T, params map[string]string) gen.DeviceAuthorizationResponse {
	t.Helper()
	// Not a proven call: operation 1 takes no proof.
	r := m.s.send(t, m.s.request(t, http.MethodPost, m.s.endpoints.DeviceAuthorizationEndpoint,
		"application/x-www-form-urlencoded", m.startForm(t, params).Encode()))
	m.start = read[gen.DeviceAuthorizationResponse](t, r, http.StatusOK)
	m.interval, m.polled = time.Duration(m.start.Interval)*time.Second, false
	return m.start
}

// started is a machine with a START open.
func (s *suite) started(t *testing.T, params map[string]string) *machine {
	t.Helper()
	m := s.machine(t)
	m.begin(t, params)
	return m
}

func (m *machine) pollForm() url.Values {
	return url.Values{"grant_type": {deviceGrant}, "device_code": {m.start.DeviceCode}, "client_id": {clientID}}
}

// poll polls the START once, after waiting the interval from the poll before.
func (m *machine) poll(t *testing.T) *reply {
	t.Helper()
	if m.polled {
		m.s.wait(t, m.interval)
	}
	m.polled = true
	return m.post(t, m.s.endpoints.TokenEndpoint, m.pollForm())
}

// redeem polls an approved START and keeps its tokens. The session ends with the
// test.
func (m *machine) redeem(t *testing.T) gen.PollTokenResponse {
	t.Helper()
	got := read[gen.PollTokenResponse](t, m.poll(t), http.StatusOK)
	require.Equal(t, gen.PollTokenResponseTokenTypeDPoP, got.TokenType)
	m.access, m.session = got.AccessToken, got.Session
	if got.RefreshToken != nil {
		m.refresh = *got.RefreshToken
		t.Cleanup(m.leave)
	}
	return got
}

// leave ends the session, so a run leaves nothing open. It checks nothing: a case
// may have ended it already.
func (m *machine) leave() {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	target := m.s.target.BaseURL + sessionPath + ":end"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, http.NoBody)
	if err != nil {
		return
	}
	now := time.Now()
	if m.s.target.Clock != nil {
		if now, err = m.s.target.Clock.Now(ctx); err != nil {
			return
		}
	}
	point, err := m.key.PublicKey.Bytes()
	if err != nil {
		return
	}
	proof, err := signed(m.key, point, m.claimsAt(now, http.MethodPost, target, m.access))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "DPoP "+m.access)
	req.Header.Set("DPoP", proof)
	if resp, err := m.s.client().Do(req); err == nil {
		_ = resp.Body.Close()
	}
}

func (s *suite) approve(t *testing.T, ask Ask, a Approval) {
	t.Helper()
	require.NoError(t, s.target.Person.Approve(t.Context(), ask, a), "Person.Approve")
}

func (s *suite) deny(t *testing.T, ask Ask) {
	t.Helper()
	require.NoError(t, s.target.Person.Deny(t.Context(), ask), "Person.Deny")
}

// code names the machine's START to the person.
func (m *machine) code() Ask { return Ask{UserCode: m.start.UserCode} }

// named names the machine's session to the person.
func (m *machine) named() Session { return Session{ID: m.session.ID.String(), Name: m.session.Name} }

// active is a machine whose session has the first two providers granted, or those
// named.
func (s *suite) active(t *testing.T, providers ...string) *machine {
	t.Helper()
	params := map[string]string{}
	if len(providers) > 0 {
		params["providers"] = strings.Join(providers, " ")
	}
	m := s.started(t, params)
	s.approve(t, m.code(), Approval{})
	m.redeem(t)
	return m
}

func (s *suite) revokeSession(t *testing.T, m *machine) {
	t.Helper()
	require.NoError(t, s.target.Person.RevokeSession(t.Context(), m.named()), "Person.RevokeSession")
}

func (s *suite) revokeSessionAsAdmin(t *testing.T, m *machine) {
	t.Helper()
	require.NoError(t, s.target.Person.RevokeSessionAsAdmin(t.Context(), m.named()), "Person.RevokeSessionAsAdmin")
}

func (s *suite) revokeGrant(t *testing.T, m *machine, provider string) {
	t.Helper()
	require.NoError(t, s.target.Person.RevokeGrant(t.Context(), m.named(), provider), "Person.RevokeGrant")
}

func (m *machine) getSession(t *testing.T) gen.Session {
	t.Helper()
	return read[gen.SessionEnvelope](t, m.call(t, http.MethodGet, sessionPath, ""), http.StatusOK).Data
}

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

// askBody is operation 5's body, each provider for seconds.
func askBody(kind gen.AskKind, seconds int, providers ...string) string {
	items := make([]gen.NewAskProvider, 0, len(providers))
	for _, p := range providers {
		items = append(items, gen.NewAskProvider{Provider: p, GrantSeconds: seconds})
	}
	raw, err := json.Marshal(gen.CreateAskRequest{Kind: gen.CreateAskRequestKind(kind), Providers: items})
	if err != nil { // the generated type always encodes
		panic(err)
	}
	return string(raw)
}

func (m *machine) createAsk(t *testing.T, key, body string) *reply {
	t.Helper()
	return m.call(t, http.MethodPost, asksPath, body, "Idempotency-Key", key)
}

// ask makes an ask for half an hour of each provider.
func (m *machine) ask(t *testing.T, kind gen.AskKind, providers ...string) gen.Ask {
	t.Helper()
	r := m.createAsk(t, rand.Text(), askBody(kind, 1800, providers...))
	return read[gen.AskEnvelope](t, r, http.StatusCreated).Data
}

func (m *machine) getAsk(t *testing.T, ask gen.Ask) gen.Ask {
	t.Helper()
	r := m.call(t, http.MethodGet, asksPath+"/"+ask.ID.String(), "")
	return read[gen.AskEnvelope](t, r, http.StatusOK).Data
}

func byID(ask gen.Ask) Ask { return Ask{ID: ask.ID.String()} }

func (m *machine) mint(t *testing.T, provider string) *reply {
	t.Helper()
	return m.call(t, http.MethodPost, sessionPath+"/grants/"+provider+":mintToken", "")
}

func (m *machine) end(t *testing.T) *reply {
	t.Helper()
	return m.call(t, http.MethodPost, sessionPath+":end", "")
}

func (m *machine) confirm(t *testing.T, providers ...string) *reply {
	t.Helper()
	raw, err := json.Marshal(gen.ConfirmClearedRequest{Providers: append([]string{}, providers...)})
	require.NoError(t, err)
	return m.call(t, http.MethodPost, sessionPath+":confirmCleared", string(raw))
}

func (m *machine) renew(t *testing.T) *reply {
	t.Helper()
	return m.post(t, m.s.endpoints.TokenEndpoint,
		url.Values{"grant_type": {"refresh_token"}, "refresh_token": {m.refresh}})
}

// outcomes are each provider's result, with its reason.
func outcomes(results []gen.Result) []string {
	all := make([]string, 0, len(results))
	for _, r := range results {
		text := r.Provider + " " + string(r.Result)
		if r.Reason != nil {
			text += " " + string(*r.Reason)
		}
		all = append(all, text)
	}
	return all
}
