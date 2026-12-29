// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lolay/passbroker/internal/broker/gen"
)

var (
	sessionNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,46}[a-z0-9])?$`)
	thumbprintPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
)

// getOAuthMetadata is RFC 8414's document.
func (b *Broker) getOAuthMetadata(w http.ResponseWriter, r *http.Request) error {
	origin := originOf(r)
	b.writeJSON(w, r, http.StatusOK, "application/json", gen.OAuthMetadata{
		Issuer:                      origin,
		DeviceAuthorizationEndpoint: origin + "/oauth/device_authorization",
		TokenEndpoint:               origin + "/oauth/token",
		RevocationEndpoint:          origin + "/oauth/revoke",
		GrantTypesSupported: []string{
			string(gen.DeviceCodeTokenRequestGrantTypeDeviceCodeGrant),
			string(gen.RefreshTokenRequestGrantTypeRefreshTokenGrant),
		},
		ResponseTypesSupported:            []string{"none"},
		TokenEndpointAuthMethodsSupported: []string{"none"},
		DpopSigningAlgValuesSupported:     &[]string{proofAlg},
	})
	return nil
}

// start is a checked device authorization request.
type start struct {
	source                        gen.Source
	name, jkt, organization, hint string
	localDeclines                 []gen.LocalDecline
	providers                     []string
	grantSeconds                  int
	sample, attested              bool
}

// startSession is operation 1. Everything it can refuse is in the request itself:
// nothing about an organization or an account named there reaches the answer.
func (b *Broker) startSession(w http.ResponseWriter, r *http.Request) error {
	f, err := readForm(w, r)
	if err != nil {
		return err
	}
	req, err := b.checkStart(f)
	if err != nil {
		return err
	}
	b.writeJSON(w, r, http.StatusOK, "application/json", b.open(req, originOf(r)))
	return nil
}

// open makes the session and its START ask.
func (b *Broker) open(req start, origin string) gen.DeviceAuthorizationResponse {
	code := b.ids.secret()
	now := b.lock()
	defer b.mu.Unlock()
	s := &session{
		id: b.ids.uuid(), name: b.freeName(req.name), state: gen.SessionStatePENDING,
		source: req.source, attested: req.attested, sample: req.sample, createdAt: now,
		origin: origin, jkt: req.jkt, wanted: req.organization, localDeclines: req.localDeclines,
		changed: make(chan struct{}), idempotency: map[string]idempotentAsk{},
	}
	k := &ask{
		id: b.ids.uuid(), session: s, kind: gen.AskKindSTART, state: gen.AskStatePENDING,
		userCode: b.freeUserCode(), deviceCode: digestOf(code), grantSeconds: req.grantSeconds,
		expiresAt: now.Add(seconds(b.config.AskSeconds)), pollEvery: seconds(b.config.PollIntervalSeconds),
	}
	for _, id := range req.providers {
		k.providers = append(k.providers, gen.AskProvider{Provider: id, GrantSeconds: req.grantSeconds})
	}
	if req.hint != "" || req.attested {
		k.number = b.freeNumber()
		if k.pushedTo = b.pushTarget(req); k.pushedTo != nil {
			k.choices = b.ids.choices(k.number)
		}
	}
	b.schedule(k, now)
	s.asks = []*ask{k}
	b.sessions = append(b.sessions, s)
	b.deviceCodes[k.deviceCode] = k
	uri, complete := k.verificationURIs()
	return gen.DeviceAuthorizationResponse{
		DeviceCode: code, UserCode: k.userCode, VerificationURI: uri, VerificationURIComplete: complete,
		ExpiresIn: b.config.AskSeconds, Interval: b.config.PollIntervalSeconds,
		Number: k.number, SessionID: s.id, SessionName: s.name,
	}
}

func (b *Broker) checkStart(f form) (start, error) {
	req := start{name: f["session_name"], jkt: f["dpop_jkt"], organization: f["organization"], hint: f["login_hint"]}
	if err := f.clientID(true); err != nil {
		return req, err
	}
	if scope := f["scope"]; scope != "" && !gen.DeviceAuthorizationRequestScope(scope).Valid() {
		return req, oauthProblem(gen.OAuthErrorErrorInvalidScope, "the only scope is session")
	}
	if !sessionNamePattern.MatchString(req.name) {
		return req, invalidRequest("session_name must be 1 to 48 lower-case letters, digits and inner hyphens")
	}
	if !thumbprintPattern.MatchString(req.jkt) {
		return req, invalidRequest("dpop_jkt must be a JWK SHA-256 thumbprint")
	}
	var err error
	if req.source, err = readSource(f["source"]); err != nil {
		return req, err
	}
	if req.localDeclines, err = b.readLocalDeclines(f["local_declines"]); err != nil {
		return req, err
	}
	switch f["sample"] {
	case "true":
		req.sample = true
	case "", "false":
	default:
		return req, invalidRequest("sample must be true or false")
	}

	for id := range strings.FieldsSeq(f["providers"]) {
		if b.provider(id) == nil {
			return req, invalidRequest("providers names one this broker doesn't know")
		}
		if !slices.Contains(req.providers, id) {
			req.providers = append(req.providers, id)
		}
	}
	if req.sample && len(req.providers) > 0 {
		return req, invalidRequest("a sample asks for no providers")
	}

	longest := min(b.config.MaxGrantSeconds, longestGrantSeconds)
	req.grantSeconds = min(b.config.DefaultGrantSeconds, longest)
	if text := f["grant_seconds"]; text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 || n > longest {
			return req, invalidRequest("grant_seconds must be 1 to " + strconv.Itoa(longest))
		}
		req.grantSeconds = n
	}
	return req, b.checkAttestation(f, &req)
}

// checkAttestation takes an attestation as given once it looks like a JWT. The
// fake has no platform's keys, so it believes none of the claims either.
func (b *Broker) checkAttestation(f form, req *start) error {
	token, kind := f["attestation"], f["attestation_type"]
	switch {
	case token == "" && kind == "":
		return nil
	case token == "" || !gen.DeviceAuthorizationRequestAttestationType(kind).Valid():
		return invalidRequest("attestation and a known attestation_type go together")
	}
	failed := ""
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		failed = "the attestation is not a signed JWT"
	} else {
		_, headerOK := decodePart(parts[0])
		_, payloadOK := decodePart(parts[1])
		if _, err := strictBase64.DecodeString(parts[2]); err != nil || !headerOK || !payloadOK || parts[2] == "" {
			failed = "the attestation is not a signed JWT"
		}
	}
	if b.rejectAttestation {
		failed = "the attestation's signature could not be verified"
	}
	if failed != "" {
		e := oauthProblem(gen.OAuthErrorErrorAttestationInvalid, failed)
		e.status = http.StatusUnprocessableEntity
		return e
	}
	req.attested = true
	return nil
}

// pushTarget is whose devices a hinted or attested start is pushed to: nobody, for
// a stranger, someone outside the organization it names, or a suspended member,
// whatever else refuses there. An attestation with no hint stands for the first
// person.
func (b *Broker) pushTarget(req start) *Person {
	p := &b.people[0]
	if req.hint != "" {
		p = b.person(req.hint)
	}
	if p == nil {
		return nil
	}
	o := b.organizationFor(p, req.organization)
	if o == nil || b.refuses(gen.EndReasonMEMBERSUSPENDED, o, p) {
		return nil
	}
	return p
}

// freeName is the proposed name, or that with a number when a session has it.
func (b *Broker) freeName(proposed string) string {
	taken := func(name string) bool {
		return slices.ContainsFunc(b.sessions, func(s *session) bool { return s.name == name })
	}
	name := proposed
	for n := 2; taken(name); n++ {
		suffix := "-" + strconv.Itoa(n)
		name = strings.TrimRight(proposed[:min(len(proposed), 48-len(suffix))], "-") + suffix
	}
	return name
}

func (b *Broker) freeUserCode() string {
	for {
		code := b.ids.userCode()
		if !slices.ContainsFunc(b.sessions, func(s *session) bool { return s.asks[0].userCode == code }) {
			return code
		}
	}
}

// freeNumber is one no open ask has, whoever it belongs to.
func (b *Broker) freeNumber() string {
	taken := map[string]bool{}
	for _, s := range b.sessions {
		if k := s.openAsk(); k != nil {
			taken[k.number] = true
		}
	}
	return b.ids.number(taken)
}

// proven checks an OAuth call's DPoP proof and returns its key's thumbprint.
func (b *Broker) proven(w http.ResponseWriter, r *http.Request) (string, error) {
	b.offerNonce(w)
	jkt, err := b.proofs.verify(r, originOf(r), "")
	if err != nil {
		return "", oauthProofError(err)
	}
	return jkt, nil
}

// wrongKey is a good proof by a key other than the one a code or token is bound
// to.
func wrongKey() error {
	return oauthProblem(gen.OAuthErrorErrorInvalidDpopProof, "the proof's key is not the one the session is bound to")
}

// requestToken is operation 2.
func (b *Broker) requestToken(w http.ResponseWriter, r *http.Request) error {
	f, err := readForm(w, r)
	if err != nil {
		return err
	}
	var answer func(form, string) (any, error)
	switch f["grant_type"] {
	case "":
		return invalidRequest("grant_type is missing")
	case string(gen.DeviceCodeTokenRequestGrantTypeDeviceCodeGrant):
		if err = f.clientID(true); err != nil {
			return err
		}
		if f["device_code"] == "" {
			return invalidRequest("device_code is missing")
		}
		answer = b.poll
	case string(gen.RefreshTokenRequestGrantTypeRefreshTokenGrant):
		if err = f.clientID(false); err != nil {
			return err
		}
		if f["refresh_token"] == "" {
			return invalidRequest("refresh_token is missing")
		}
		answer = b.refresh
	default:
		return oauthProblem(gen.OAuthErrorErrorUnsupportedGrantType, "grant_type must be the device code or refresh_token")
	}
	jkt, err := b.proven(w, r)
	if err != nil {
		return err
	}
	resp, err := answer(f, jkt)
	if err != nil {
		return err
	}
	b.writeJSON(w, r, http.StatusOK, "application/json", resp)
	return nil
}

// poll answers a waiting start (RFC 8628 §3.5).
func (b *Broker) poll(f form, jkt string) (any, error) {
	now := b.lock()
	defer b.mu.Unlock()
	code := digestOf(f["device_code"])
	k := b.deviceCodes[code]
	if k == nil {
		return nil, oauthProblem(gen.OAuthErrorErrorInvalidGrant, "the device code is unknown or was already used")
	}
	s := k.session
	if s.jkt != jkt {
		return nil, wrongKey()
	}
	switch k.state {
	case gen.AskStatePENDING:
		return nil, k.pollPending(now)
	case gen.AskStateDENIED:
		return nil, k.accessDenied()
	case gen.AskStateAPPROVED:
	default: // expired or cancelled
		return nil, oauthProblem(gen.OAuthErrorErrorExpiredToken, "the ask is over; start again")
	}
	// It ended before the machine heard of it. A sample is over once approved, so
	// there only a revoked code says so.
	if k.codeRevoked || (s.over() && !s.sample) {
		return nil, oauthProblem(gen.OAuthErrorErrorExpiredToken, "the session is over; start again")
	}

	delete(b.deviceCodes, code) // a code works once
	resp := gen.PollTokenResponse{
		AccessToken: b.issueAccess(s, now), TokenType: gen.PollTokenResponseTokenTypeDPoP,
		ExpiresIn: b.config.AccessTokenSeconds, Session: b.sessionView(s), Results: k.view().Results,
	}
	if !s.sample {
		refresh := b.ids.secret()
		b.refreshTokens[digestOf(refresh)] = s
		resp.RefreshToken = &refresh
	}
	return resp, nil
}

// pollPending is authorization_pending, or slow_down for a client that doesn't
// wait, or while a scenario says so. The interval is held a tenth short, so a late answer to one poll doesn't
// make the next early.
func (k *ask) pollPending(now time.Time) error {
	early := !k.lastPoll.IsZero() && now.Sub(k.lastPoll) < k.pollEvery*9/10
	k.lastPoll = now
	if k.slowDowns > 0 {
		k.slowDowns--
		early = true
	}
	if early {
		k.pollEvery += 5 * time.Second // RFC 8628 §3.5
		return oauthProblem(gen.OAuthErrorErrorSlowDown, "wait 5 more seconds between polls")
	}
	e := oauthProblem(gen.OAuthErrorErrorAuthorizationPending, "")
	if k.signingUp {
		left := int(math.Ceil(k.expiresAt.Sub(now).Seconds()))
		e.body.ExpiresIn = &left
	}
	return e
}

// accessDenied carries the results and, for a refusal or a wrong number, why. The
// organization is named only when it is the one refusing: bind has then checked
// that whoever entered the code belongs to it.
func (k *ask) accessDenied() error {
	v := k.view()
	e := oauthProblem(gen.OAuthErrorErrorAccessDenied, "")
	e.body.Results, e.body.EndReason, e.body.HelpURL = &v.Results, v.EndReason, v.HelpURL
	switch k.endReason {
	case gen.EndReasonORGSUSPENDED, gen.EndReasonORGPAUSED, gen.EndReasonMEMBERSUSPENDED:
		e.body.Organization = k.session.organization.view()
	}
	return e
}

func (b *Broker) issueAccess(s *session, now time.Time) string {
	token := b.ids.secret()
	b.accessTokens[digestOf(token)] = &accessToken{
		session: s, expiresAt: now.Add(seconds(b.config.AccessTokenSeconds)),
	}
	return token
}

// refresh gives a live session a new access token. The refresh token stays good:
// it works only with the machine's key, and a lost answer must not cost the
// machine its session.
func (b *Broker) refresh(f form, jkt string) (any, error) {
	now := b.lock()
	defer b.mu.Unlock()
	s := b.refreshTokens[digestOf(f["refresh_token"])]
	if s == nil {
		return nil, oauthProblem(gen.OAuthErrorErrorInvalidGrant, "the refresh token is unknown")
	}
	if s.jkt != jkt {
		return nil, wrongKey()
	}
	if s.over() {
		e := oauthProblem(gen.OAuthErrorErrorInvalidGrant, "the session is over")
		if s.revokedReason != "" {
			reason, help := gen.EndReason(s.revokedReason), helpURL(string(s.revokedReason))
			e.body.EndReason, e.body.HelpURL = &reason, &help
		}
		return nil, e
	}
	return gen.TokenResponse{
		AccessToken: b.issueAccess(s, now), TokenType: gen.TokenResponseTokenTypeDPoP,
		ExpiresIn: b.config.AccessTokenSeconds,
	}, nil
}

// revokeDeviceCode is operation 7 for a START (RFC 7009). A code that is unknown,
// used or already over has nothing left to revoke, which is a success.
func (b *Broker) revokeDeviceCode(w http.ResponseWriter, r *http.Request) error {
	f, err := readForm(w, r)
	if err != nil {
		return err
	}
	if err = f.clientID(false); err != nil {
		return err
	}
	if f["token"] == "" {
		return invalidRequest("token is missing")
	}
	jkt, err := b.proven(w, r)
	if err != nil {
		return err
	}
	now := b.lock()
	defer b.mu.Unlock()
	if k := b.deviceCodes[digestOf(f["token"])]; k != nil {
		if k.session.jkt != jkt {
			return wrongKey()
		}
		k.codeRevoked = true
		// Also when it was approved a moment ago: nobody holds that session's
		// credential, so it ends rather than stay open.
		if s := k.session; !s.over() {
			b.finish(s, gen.SessionStateENDED, now)
			b.publish(s)
		}
	}
	w.WriteHeader(http.StatusOK)
	return nil
}
