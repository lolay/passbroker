// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// idempotencyKeyPattern is the header's, a structured-field string or the same
// text bare.
var idempotencyKeyPattern = regexp.MustCompile(`^("[!#-\[\]-~]{1,255}"|[!#-\[\]-~]{1,255})$`)

func (b *Broker) writeData(w http.ResponseWriter, r *http.Request, status int, envelope any) error {
	b.writeJSON(w, r, status, "application/json", envelope)
	return nil
}

// getSession is operation 3. A session that is over still answers, while the
// token lasts, so the poll fallback learns why.
func (b *Broker) getSession(w http.ResponseWriter, r *http.Request) error {
	t, err := b.authenticate(w, r, useRead)
	if err != nil {
		return err
	}
	if _, err := b.enter(t, useRead); err != nil {
		return err
	}
	view := b.sessionView(t.session)
	b.mu.Unlock()

	tag := entityTag(view)
	w.Header().Set("ETag", tag)
	if matchesTag(r.Header.Values("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	return b.writeData(w, r, http.StatusOK, gen.SessionEnvelope{Data: view})
}

// matchesTag compares If-None-Match weakly (RFC 9110 §13.1.2). The broker's tags
// have no comma in them.
func matchesTag(headers []string, tag string) bool {
	for _, header := range headers {
		for candidate := range strings.SplitSeq(header, ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "*" || strings.TrimPrefix(candidate, "W/") == tag {
				return true
			}
		}
	}
	return false
}

// createAsk is operation 5.
func (b *Broker) createAsk(w http.ResponseWriter, r *http.Request) error {
	t, err := b.authenticate(w, r, useAsk)
	if err != nil {
		return err
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || !idempotencyKeyPattern.MatchString(keys[0]) {
		e := newProblem(gen.ProblemTypeIdempotencyKeyMalformed, "")
		header := "Idempotency-Key"
		e.problem.Errors = &[]gen.ProblemError{{Detail: "must be one key of 1 to 255 visible characters", Header: &header}}
		return e
	}
	req, err := b.readCreateAsk(w, r)
	if err != nil {
		return err
	}
	canonical, err := json.Marshal(req)
	if err != nil {
		return err
	}

	now, err := b.enter(t, useAsk)
	if err != nil {
		return err
	}
	defer b.mu.Unlock()
	s, key := t.session, strings.Trim(keys[0], `"`)
	if made, replay := s.idempotency[key]; replay {
		if made.request != digestOf(string(canonical)) {
			return newProblem(gen.ProblemTypeIdempotencyKeyReused, "")
		}
		w.Header().Set("Location", askPath(made.askID))
		w.WriteHeader(http.StatusSeeOther)
		return nil
	}
	asked, err := b.checkAsk(s, req)
	if err != nil {
		return err
	}
	k := &ask{
		id: b.ids.uuid(), session: s, kind: gen.AskKind(req.Kind), state: gen.AskStatePENDING,
		number: b.freeNumber(), pushedTo: s.person, providers: asked, grantSeconds: asked[0].GrantSeconds,
		expiresAt: now.Add(seconds(b.config.AskSeconds)),
	}
	k.choices = b.ids.choices(k.number)
	b.schedule(k, now)
	s.asks = append(s.asks, k)
	s.idempotency[key] = idempotentAsk{askID: k.id, request: digestOf(string(canonical))}
	s.wake() // an open stream must wait for this ask's end now
	w.Header().Set("Location", askPath(k.id))
	return b.writeData(w, r, http.StatusCreated, gen.AskEnvelope{Data: k.view()})
}

func askPath(id uuid.UUID) string { return "/session/v1/session/asks/" + id.String() }

// checkAsk returns what an ask is for, or why it can't be made.
func (b *Broker) checkAsk(s *session, req gen.CreateAskRequest) ([]gen.AskProvider, error) {
	if reason := b.refusal(s.organization, s.person); reason != "" {
		return nil, newProblem(gen.ProblemType(helpURL(string(reason))), "")
	}
	asked := make([]gen.AskProvider, 0, len(req.Providers))
	for _, p := range req.Providers {
		known := b.provider(p.Provider)
		if known == nil {
			return nil, providerProblem(gen.ProblemTypeProviderUnknown, p.Provider, "")
		}
		if longest := min(s.maxGrant, known.MaxGrantSeconds); p.GrantSeconds > longest {
			e := providerProblem(gen.ProblemTypeGrantTooLong, p.Provider, "")
			e.problem.MaxGrantSeconds = &longest
			return nil, e
		}
		asked = append(asked, gen.AskProvider(p))
	}
	if len(asked) == 0 { // EXTEND: everything granted
		for _, g := range s.grants {
			if g.State == gen.GrantStateGRANTED {
				length := min(b.config.DefaultGrantSeconds, s.maxGrant, b.provider(g.Provider).MaxGrantSeconds)
				asked = append(asked, gen.AskProvider{Provider: g.Provider, GrantSeconds: length})
			}
		}
		if len(asked) == 0 {
			return nil, validationProblem(fieldError("#/providers", "is empty, and nothing is granted to extend"))
		}
	}
	if b.allPaused(s.organization, s.person, asked) {
		return nil, newProblem(gen.ProblemTypeProviderPaused, "")
	}
	if req.Kind == gen.CreateAskRequestKindEXTEND {
		for _, p := range asked {
			if !s.granted(p.Provider) && b.unavailable(s.organization, s.person, p.Provider) != gen.ResultReasonPAUSEDBYORG {
				return nil, grantNotActive(s, p.Provider)
			}
		}
	}
	if open := s.openAsk(); open != nil {
		e := newProblem(gen.ProblemTypeAskPending, "")
		e.problem.AskID, e.problem.Number = &open.id, &open.number
		return nil, e
	}
	return asked, nil
}

// grantNotActive says why, when an organization action revoked the grant.
func grantNotActive(s *session, provider string) error {
	e := providerProblem(gen.ProblemTypeGrantNotActive, provider, "")
	if g := s.grant(provider); g != nil {
		e.problem.RevokedReason, e.problem.HelpURL = g.RevokedReason, g.HelpURL
	}
	return e
}

func (s *session) ask(id string) (*ask, error) {
	i := slices.IndexFunc(s.asks, func(k *ask) bool { return strings.EqualFold(k.id.String(), id) })
	if i < 0 {
		return nil, blankProblem(http.StatusNotFound, "no such ask on this session")
	}
	return s.asks[i], nil
}

// getAsk is operation 6.
func (b *Broker) getAsk(w http.ResponseWriter, r *http.Request) error {
	t, err := b.authenticate(w, r, useLive)
	if err != nil {
		return err
	}
	wait, err := b.waitSeconds(r)
	if err != nil {
		return err
	}
	if _, err = b.enter(t, useLive); err != nil {
		return err
	}
	s := t.session
	k, err := s.ask(r.PathValue("ask"))
	if err != nil {
		b.mu.Unlock()
		return err
	}
	view, changed, due := k.view(), s.changed, s.nextDeadline()
	b.mu.Unlock()

	// A settled ask never changes again, and the session may end while this waits.
	giveUp, stop := b.clock.After(wait)
	defer stop()
	for more := wait > 0; more && view.State == gen.AskStatePENDING; {
		more = b.sleep(r, giveUp, changed, due)
		b.lock()
		view, changed, due = k.view(), s.changed, s.nextDeadline()
		b.mu.Unlock()
	}
	return b.writeData(w, r, http.StatusOK, gen.AskEnvelope{Data: view})
}

// sleep waits for the session to change or for time to change it, and is false
// when giveUp fired or the client left.
func (b *Broker) sleep(r *http.Request, giveUp <-chan time.Time, changed <-chan struct{}, due time.Time) bool {
	var deadline <-chan time.Time
	if !due.IsZero() {
		fired, stop := b.clock.After(due.Sub(b.now()))
		defer stop()
		deadline = fired
	}
	select {
	case <-changed:
	case <-deadline:
	case <-giveUp:
		return false
	case <-r.Context().Done():
		return false
	}
	return true
}

func (b *Broker) waitSeconds(r *http.Request) (time.Duration, error) {
	values, sent := r.URL.Query()["waitSeconds"]
	if !sent {
		return 0, nil
	}
	n, err := strconv.Atoi(values[0])
	if err != nil || len(values) > 1 || n < 0 || n > b.config.MaxWaitSeconds {
		name := "waitSeconds"
		return 0, validationProblem(gen.ProblemError{
			Detail: "must be 0 to " + strconv.Itoa(b.config.MaxWaitSeconds), Parameter: &name,
		})
	}
	return seconds(n), nil
}

// splitMethod splits a custom method's segment, `{id}:{method}`, which ServeMux
// can't route, at its last colon. With no colon, id is the segment and ok false.
func splitMethod(segment string) (id, method string, ok bool) {
	return strings.CutLast(segment, ":")
}

// customMethod is the id of a segment that must name method. One with no method
// is the item itself: a 405 with its allow, or a 404 where it has no routes.
func customMethod(w http.ResponseWriter, segment, method, allow string) (string, error) {
	id, got, ok := splitMethod(segment)
	switch {
	case !ok && allow != "":
		w.Header().Set("Allow", allow)
		return "", blankProblem(http.StatusMethodNotAllowed, "")
	case !ok || got != method:
		return "", blankProblem(http.StatusNotFound, "")
	}
	return id, nil
}

// askMethod is operation 7, the one method an ask has.
func (b *Broker) askMethod(w http.ResponseWriter, r *http.Request) error {
	id, err := customMethod(w, r.PathValue("ask"), "cancel", "GET, HEAD")
	if err != nil {
		return err
	}
	t, err := b.authenticate(w, r, useLive)
	if err != nil {
		return err
	}
	if _, err = b.enter(t, useLive); err != nil {
		return err
	}
	defer b.mu.Unlock()
	k, err := t.session.ask(id)
	if err != nil {
		return err
	}
	if k.state == gen.AskStatePENDING {
		b.settle(k, gen.AskStateCANCELLED, unanswered(k), "")
	}
	return b.writeData(w, r, http.StatusOK, gen.AskEnvelope{Data: k.view()})
}

// grantMethod is operation 8, the one method a grant has.
func (b *Broker) grantMethod(w http.ResponseWriter, r *http.Request) error {
	provider, err := customMethod(w, r.PathValue("grant"), "mintToken", "")
	if err != nil {
		return err
	}
	t, err := b.authenticate(w, r, useLive)
	if err != nil {
		return err
	}
	req, err := b.beginMint(t, provider)
	if err != nil {
		return err
	}
	token, err := b.tokens.Mint(r.Context(), req)
	if refused, ok := errors.AsType[*ProviderError](err); ok {
		return providerProblem(gen.ProblemTypeProviderRefused, provider, refused.Detail)
	} else if err != nil {
		return err
	}
	// The source may have taken a while: a revoke in the meantime wins.
	if err := b.checkGrant(t, provider); err != nil {
		return err
	}
	return b.writeData(w, r, http.StatusOK, gen.MintedTokenEnvelope{Data: token})
}

// beginMint counts the mint, if the grant is live and the provider isn't failing.
func (b *Broker) beginMint(t *accessToken, provider string) (MintRequest, error) {
	if b.provider(provider) == nil {
		return MintRequest{}, providerProblem(gen.ProblemTypeProviderUnknown, provider, "")
	}
	if err := b.checkGrant(t, provider); err != nil {
		return MintRequest{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failing[provider] {
		return MintRequest{}, providerProblem(gen.ProblemTypeProviderRefused, provider,
			"FAKE_SESSION_LENGTH_ENDED: the provider wants the person to sign in again")
	}
	b.mints++
	return MintRequest{
		Now: b.now(), Provider: provider, Identity: t.session.person.Email, Session: t.session.name,
		Connection: b.provider(provider).Connection, Count: b.mints,
	}, nil
}

func (b *Broker) checkGrant(t *accessToken, provider string) error {
	if _, err := b.enter(t, useLive); err != nil {
		return err
	}
	defer b.mu.Unlock()
	if !t.session.granted(provider) {
		return grantNotActive(t.session, provider)
	}
	return nil
}

// endSession is operation 9. A session already over answers as it is.
func (b *Broker) endSession(w http.ResponseWriter, r *http.Request) error {
	t, err := b.authenticate(w, r, useEnd)
	if err != nil {
		return err
	}
	now, err := b.enter(t, useEnd)
	if err != nil {
		return err
	}
	defer b.mu.Unlock()
	if !t.session.over() {
		b.finish(t.session, gen.SessionStateENDED, now)
		b.publish(t.session)
	}
	return b.writeData(w, r, http.StatusOK, gen.SessionEnvelope{Data: b.sessionView(t.session)})
}

// confirmCleared is operation 11.
func (b *Broker) confirmCleared(w http.ResponseWriter, r *http.Request) error {
	t, err := b.authenticate(w, r, useConfirm)
	if err != nil {
		return err
	}
	req, err := b.readConfirmCleared(w, r)
	if err != nil {
		return err
	}
	for _, id := range req.Providers {
		if b.provider(id) == nil {
			return providerProblem(gen.ProblemTypeProviderUnknown, id, "")
		}
	}
	now, err := b.enter(t, useConfirm)
	if err != nil {
		return err
	}
	defer b.mu.Unlock()

	s, all := t.session, len(req.Providers) == 0
	var cleared []*gen.Grant
	for _, g := range s.grants {
		if !all && !slices.Contains(req.Providers, g.Provider) {
			continue
		}
		if g.State == gen.GrantStateGRANTED {
			return providerProblem(gen.ProblemTypeGrantNotRevoked, g.Provider, "")
		}
		cleared = append(cleared, g)
	}
	for _, g := range cleared {
		if g.ClearedAt == nil {
			g.ClearedAt = &now
		}
	}
	if all && s.over() && s.clearedAt.IsZero() {
		s.clearedAt = now
	}
	b.publish(s)
	return b.writeData(w, r, http.StatusOK, gen.SessionEnvelope{Data: b.sessionView(s)})
}

// listProviders is operation 10.
func (b *Broker) listProviders(w http.ResponseWriter, r *http.Request) error {
	list := make([]gen.Provider, 0, len(b.providers))
	for i := range b.providers {
		list = append(list, b.providers[i].Provider)
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	return b.writeData(w, r, http.StatusOK, gen.ProviderListEnvelope{Data: list})
}

// getConfig is operation 12.
func (b *Broker) getConfig(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "max-age=300")
	return b.writeData(w, r, http.StatusOK, gen.ConfigEnvelope{Data: b.config})
}
