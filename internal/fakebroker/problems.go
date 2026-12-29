// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// apiError is an RFC 9457 problem a handler returns. Instance is filled in when
// it is written.
type apiError struct {
	challenge string // WWW-Authenticate, on a 401
	problem   gen.Problem
}

func (e *apiError) Error() string { return e.problem.Title }

// oauthError is an RFC 6749 error a handler returns.
type oauthError struct {
	body   gen.OAuthError
	status int
}

func (e *oauthError) Error() string { return string(e.body.Error) }

// problemKinds has each type's status and title.
var problemKinds = map[gen.ProblemType]struct {
	title  string
	status int
}{
	gen.ProblemTypeSessionOver:             {"The session is over", http.StatusForbidden},
	gen.ProblemTypeGrantNotActive:          {"The grant is not active", http.StatusForbidden},
	gen.ProblemTypeAskPending:              {"Another ask is open", http.StatusConflict},
	gen.ProblemTypeGrantNotRevoked:         {"The grant is not revoked", http.StatusConflict},
	gen.ProblemTypeProviderUnknown:         {"No such provider", http.StatusUnprocessableEntity},
	gen.ProblemTypeGrantTooLong:            {"The grant is too long", http.StatusUnprocessableEntity},
	gen.ProblemTypeProviderRefused:         {"The provider refused a token", http.StatusBadGateway},
	gen.ProblemTypeCLITooOld:               {"This passbroker is too old for this broker", http.StatusBadRequest},
	gen.ProblemTypeDPoPProofInvalid:        {"The DPoP proof is not valid", http.StatusUnauthorized},
	gen.ProblemTypeIdempotencyKeyMalformed: {"The Idempotency-Key is missing or malformed", http.StatusBadRequest},
	gen.ProblemTypeIdempotencyKeyReused:    {"The Idempotency-Key was used for another request", http.StatusUnprocessableEntity},
	gen.ProblemTypeValidationError:         {"The request is not valid", http.StatusUnprocessableEntity},
	gen.ProblemTypeOrgSuspended:            {"The organization is suspended", http.StatusForbidden},
	gen.ProblemTypeOrgPaused:               {"The organization has paused all access", http.StatusForbidden},
	gen.ProblemTypeMemberSuspended:         {"The approver's membership is suspended", http.StatusForbidden},
	gen.ProblemTypeProviderPaused:          {"The organization paused every provider asked for", http.StatusForbidden},
}

func newProblem(kind gen.ProblemType, detail string) *apiError {
	k := problemKinds[kind]
	p := gen.Problem{Type: kind, Title: k.title, Status: k.status}
	if detail != "" {
		p.Detail = &detail
	}
	return &apiError{problem: p}
}

// providerProblem is a problem about one provider.
func providerProblem(kind gen.ProblemType, provider, detail string) *apiError {
	e := newProblem(kind, detail)
	e.problem.Provider = &provider
	return e
}

// blankProblem is an about:blank problem, which means its status and no more.
func blankProblem(status int, detail string) *apiError {
	p := gen.Problem{Type: gen.ProblemTypeAboutBlank, Title: http.StatusText(status), Status: status}
	if detail != "" {
		p.Detail = &detail
	}
	return &apiError{problem: p}
}

func validationProblem(errs ...gen.ProblemError) *apiError {
	e := newProblem(gen.ProblemTypeValidationError, "")
	e.problem.Errors = &errs
	return e
}

// unauthorized is a 401 with a DPoP challenge (RFC 9449 §7.1). code is empty when
// the request carried no token at all.
func unauthorized(kind gen.ProblemType, code, detail string) *apiError {
	e := blankProblem(http.StatusUnauthorized, detail)
	if kind != gen.ProblemTypeAboutBlank {
		e = newProblem(kind, detail)
	}
	e.challenge = "DPoP "
	if code != "" {
		e.challenge += `error="` + code + `", `
	}
	e.challenge += `algs="` + proofAlg + `"`
	return e
}

func oauthProblem(code gen.OAuthErrorError, description string) *oauthError {
	e := &oauthError{status: http.StatusBadRequest, body: gen.OAuthError{Error: code}}
	if description != "" {
		e.body.ErrorDescription = &description
	}
	return e
}

func invalidRequest(description string) *oauthError {
	return oauthProblem(gen.OAuthErrorErrorInvalidRequest, description)
}

// oauthProofError is a refused proof on an OAuth endpoint (RFC 9449 §5 and §8).
func oauthProofError(err error) error {
	refused, ok := errors.AsType[*proofError](err)
	switch {
	case !ok:
		return err
	case refused.useNonce:
		return oauthProblem(gen.OAuthErrorErrorUseDpopNonce, refused.reason)
	}
	return oauthProblem(gen.OAuthErrorErrorInvalidDpopProof, refused.reason)
}

// writeError answers with err: a problem or an OAuth error as it is, anything
// else as a 500 that says nothing about the cause.
func (b *Broker) writeError(w http.ResponseWriter, r *http.Request, err error) {
	if e, ok := errors.AsType[*oauthError](err); ok {
		b.writeJSON(w, r, e.status, "application/json", e.body)
		return
	}
	e, ok := errors.AsType[*apiError](err)
	if !ok {
		// The route's pattern, not the path: a path can hold a user code.
		b.logger.ErrorContext(r.Context(), "request failed", "route", r.Pattern, "err", err)
		e = blankProblem(http.StatusInternalServerError, "")
	}
	if e.challenge != "" {
		w.Header().Set("WWW-Authenticate", e.challenge)
	}
	p := e.problem
	p.Instance = "urn:uuid:" + w.Header().Get(requestIDHeader)
	b.writeJSON(w, r, p.Status, "application/problem+json", p)
}

func (b *Broker) writeJSON(w http.ResponseWriter, r *http.Request, status int, contentType string, v any) {
	body, err := json.Marshal(v)
	if err != nil { // the broker's own types always encode
		b.logger.ErrorContext(r.Context(), "encode response", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	b.writeBody(w, r, body)
}

// writeBody writes a body and logs a client that left, which nobody else can use.
func (b *Broker) writeBody(w http.ResponseWriter, r *http.Request, body []byte) {
	if _, err := w.Write(body); err != nil {
		b.logger.DebugContext(r.Context(), "write response", "err", err)
	}
}
