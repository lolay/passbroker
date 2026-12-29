// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/lolay/passbroker/internal/broker/gen"
)

const (
	contractHeader  = "Passbroker-Contract"
	requestIDHeader = "Passbroker-Request-Id"
	nonceHeader     = "DPoP-Nonce"
)

// handler is a route that answers itself, or returns why it can't.
type handler func(http.ResponseWriter, *http.Request) error

// routes registers the contract's seventeen operations by their ids' order in
// specs/session-v1.md "Wire details", then the person's side, which isn't in the
// contract.
func (b *Broker) routes() *http.ServeMux {
	mux := http.NewServeMux()
	routes := map[string]handler{
		"POST /oauth/device_authorization":            b.startSession,
		"POST /oauth/token":                           b.requestToken,
		"POST /oauth/revoke":                          b.revokeDeviceCode,
		"GET /session/v1/session":                     b.getSession,
		"GET /session/v1/session/events":              b.watchSession,
		"POST /session/v1/session/asks":               b.createAsk,
		"GET /session/v1/session/asks/{ask}":          b.getAsk,
		"POST /session/v1/session/asks/{ask}":         b.askMethod,
		"POST /session/v1/session/grants/{grant}":     b.grantMethod,
		"POST /session/v1/session:end":                b.endSession,
		"POST /session/v1/session:confirmCleared":     b.confirmCleared,
		"GET /session/v1/providers":                   b.listProviders,
		"GET /session/v1/config":                      b.getConfig,
		"GET /.well-known/oauth-authorization-server": b.getOAuthMetadata,
		"GET /session/v1":                             b.getIndex,
		"GET /session/v1/openapi.json":                b.getOpenAPIDocument,
		"GET /session/v1/docs":                        b.getDocs,
	}
	maps.Copy(routes, b.controlRoutes())
	maps.Copy(routes, b.pageRoutes())
	for pattern, h := range routes {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := h(w, r); err != nil {
				b.writeError(w, r, err)
			}
		})
	}
	return mux
}

type originKey struct{}

type requestIDKey struct{}

// contextHandler adds the request id to every line logged with a request's
// context.
type contextHandler struct{ slog.Handler }

func (h contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if id, ok := ctx.Value(requestIDKey{}).(string); ok {
		r.AddAttrs(slog.String("request_id", id))
	}
	return h.Handler.Handle(ctx, r)
}

// WithAttrs and WithGroup keep the wrapper, so a logger made from this one adds
// the id too.
func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{h.Handler.WithAttrs(attrs)}
}

func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{h.Handler.WithGroup(name)}
}

// originOf is the scheme and host the client used, which ServeHTTP put there.
func originOf(r *http.Request) string {
	origin, _ := r.Context().Value(originKey{}).(string)
	return origin
}

// ServeHTTP answers every route of the contract, and a problem for any other.
func (b *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set(contractHeader, b.compat.Contract)
	id := b.requestIDs.uuid().String()
	h.Set(requestIDHeader, id)
	r = r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id))
	h.Set("Cache-Control", "no-store") // tokens and codes; a public route sets its own
	h.Set("X-Content-Type-Options", "nosniff")
	defer func() {
		if v := recover(); v != nil {
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v)
			}
			b.writeError(w, r, fmt.Errorf("panic: %v", v))
		}
	}()

	origin, ok := b.origin(r)
	if !ok {
		b.writeError(w, r, blankProblem(http.StatusMisdirectedRequest, "this broker doesn't answer for that host"))
		return
	}
	if err := b.checkCLI(r); err != nil {
		b.writeError(w, r, err)
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), originKey{}, origin))
	b.router.ServeHTTP(w, r)
}

// checkCLI refuses a CLI under the floor, on the contract's own routes.
func (b *Broker) checkCLI(r *http.Request) error {
	oauth := strings.HasPrefix(r.URL.Path, "/oauth/") || strings.HasPrefix(r.URL.Path, "/.well-known/")
	if !oauth && r.URL.Path != "/session/v1" && !strings.HasPrefix(r.URL.Path, "/session/v1/") {
		return nil
	}
	version, tooOld := b.compat.cliTooOld(r.UserAgent())
	switch {
	case !tooOld:
		return nil
	case oauth:
		return b.compat.tooOldOAuth(version)
	}
	return b.compat.tooOldProblem(version)
}

// routerProblems turns an error status sent with no Content-Type or as
// text/plain, which is ServeMux's own 404 and 405, into an about:blank problem.
// Headers already set, such as the 405's Allow, are kept.
func (b *Broker) routerProblems(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&problemWriter{ResponseWriter: w, broker: b, request: r}, r)
	})
}

type problemWriter struct {
	http.ResponseWriter
	broker            *Broker
	request           *http.Request
	started, replaced bool
}

func (w *problemWriter) WriteHeader(status int) {
	contentType := w.Header().Get("Content-Type")
	if w.started || status < http.StatusBadRequest || (contentType != "" && !strings.HasPrefix(contentType, "text/plain")) {
		w.started = true
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.started, w.replaced = true, true
	w.broker.writeError(w.ResponseWriter, w.request, blankProblem(status, ""))
}

func (w *problemWriter) Write(b []byte) (int, error) {
	if w.replaced {
		return len(b), nil // drop the router's text
	}
	w.started = true
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach Flush and the deadlines.
func (w *problemWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// --- DPoP-bound access tokens ---------------------------------------------------

// use says what a call does with its session, which decides when it may.
type use int

const (
	// useLive acts on the session, which must be ACTIVE.
	useLive use = iota
	// useAsk is useLive for a new ask (operation 5): a session an organization
	// revoked, and still refuses, is answered with that refusal.
	useAsk
	// useRead only reads the session, over or not (operation 3).
	useRead
	// useEnd says the machine is done, so it takes an expired token and a session
	// that is over (operation 9).
	useEnd
	// useConfirm says the machine let go. It takes a session that is over, and an
	// expired token only once that session is REVOKED (operation 11).
	useConfirm
)

// authenticate checks a call's access token and the DPoP proof that goes with it.
// The key is compared before anything about the token or session is told.
func (b *Broker) authenticate(w http.ResponseWriter, r *http.Request, u use) (*accessToken, error) {
	b.offerNonce(w)
	value, err := bearer(r)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	t := b.accessTokens[digestOf(value)]
	b.mu.Unlock()
	if t == nil {
		return nil, unauthorized(gen.ProblemTypeAboutBlank, "invalid_token", "the access token is not one this broker issued")
	}
	jkt, err := b.proofs.verify(r, originOf(r), value)
	if refused, ok := errors.AsType[*proofError](err); ok {
		if refused.useNonce {
			return nil, unauthorized(gen.ProblemTypeAboutBlank, "use_dpop_nonce", refused.reason)
		}
		return nil, unauthorized(gen.ProblemTypeDPoPProofInvalid, "invalid_dpop_proof", refused.reason)
	} else if err != nil {
		return nil, err
	}
	if jkt != t.session.jkt {
		return nil, unauthorized(gen.ProblemTypeDPoPProofInvalid, "invalid_dpop_proof",
			"the proof's key is not the one the session is bound to")
	}
	if _, err := b.enter(t, u); err != nil {
		return nil, err
	}
	b.mu.Unlock()
	return t, nil
}

// enter locks the broker for a call on t's session, which it checks is still fit
// for that use. With no error the caller unlocks b.mu.
func (b *Broker) enter(t *accessToken, u use) (now time.Time, err error) {
	now = b.lock()
	s := t.session
	takesExpired := u == useEnd || (u == useConfirm && s.state == gen.SessionStateREVOKED)
	switch {
	case s.sample:
		err = sessionOver(s)
	case !takesExpired && !now.Before(t.expiresAt):
		err = unauthorized(gen.ProblemTypeAboutBlank, "invalid_token", "the access token has expired")
	case u == useAsk && s.state == gen.SessionStateREVOKED && s.revokedReason != "" &&
		b.refusal(s.organization, s.person) != "":
		err = newProblem(gen.ProblemType(helpURL(string(b.refusal(s.organization, s.person)))), "")
	case (u == useLive || u == useAsk) && s.over():
		err = sessionOver(s)
	}
	if err != nil {
		b.mu.Unlock()
	}
	return now, err
}

// sessionOver says why, when an organization action ended the session.
func sessionOver(s *session) error {
	e := newProblem(gen.ProblemTypeSessionOver, s.name+" is "+string(s.state))
	if s.revokedReason != "" {
		reason, help := gen.RefusalReason(s.revokedReason), helpURL(string(s.revokedReason))
		e.problem.RevokedReason, e.problem.HelpURL = &reason, &help
	}
	return e
}

// bearer is the token of `Authorization: DPoP <token>`. A bound token sent as
// Bearer is refused (RFC 9449 §7.2).
func bearer(r *http.Request) (string, error) {
	values := r.Header.Values("Authorization")
	if len(values) == 0 {
		return "", unauthorized(gen.ProblemTypeAboutBlank, "", "the Authorization header is missing")
	}
	scheme, token, _ := strings.Cut(values[0], " ")
	if len(values) > 1 || !strings.EqualFold(scheme, "DPoP") || token == "" {
		return "", unauthorized(gen.ProblemTypeAboutBlank, "invalid_token", "the Authorization header must be DPoP and one token")
	}
	return token, nil
}

// offerNonce puts the current nonce on a response to a call that carries a proof,
// so the client has it before the one it holds goes stale (RFC 9449 §8.2).
func (b *Broker) offerNonce(w http.ResponseWriter) {
	if nonce := b.proofs.nonce(b.now()); nonce != "" {
		w.Header().Set(nonceHeader, nonce)
	}
}
