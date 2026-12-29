// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// session is one session and everything on it. The broker's mutex guards it,
// except jkt, id and origin, which never change.
type session struct {
	createdAt    time.Time
	endedAt      time.Time
	clearedAt    time.Time
	removedUntil time.Time // the latest expiresAt of a grant the person removed
	revokeAt     time.Time // when a scenario revokes it

	organization *Organization // nil until the session is bound
	person       *Person       // likewise; the approver once approved

	changed     chan struct{} // closed and replaced by wake
	idempotency map[string]idempotentAsk

	name   string
	origin string // the scheme and host it was started through
	jkt    string // the thumbprint of the key it is bound to
	wanted string // the organization the start named
	state  gen.SessionState
	etag   string // of the last session event

	revokedReason gen.SessionRevokeReason // set when an organization action revoked it

	source gen.Source

	grants        []*gen.Grant
	asks          []*ask
	events        []event
	localDeclines []gen.LocalDecline

	maxGrant int
	id       uuid.UUID
	attested bool
	sample   bool
	approved bool
}

// ask is one ask. The person's side of it is in person.go.
type ask struct {
	expiresAt time.Time
	lastPoll  time.Time
	answerAt  time.Time // when a scenario answers it
	session   *session
	pushedTo  *Person  // whose devices show the number, or nil
	choices   []string // the numbers the push offers, one of them number
	// revoked has why each provider of an EXTEND lost its grant while the ask was
	// open. Approving the ask doesn't bring those back.
	revoked   map[string]gen.ResultReason
	userCode  string
	number    string
	endReason gen.EndReason
	kind      gen.AskKind
	state     gen.AskState
	providers []gen.AskProvider
	results   []gen.Result
	pollEvery time.Duration
	// grantSeconds is the length asked for, of whatever the ask doesn't name: a
	// START's default providers, or one the person adds.
	grantSeconds int
	slowDowns    int    // polls a scenario still answers slow_down
	deviceCode   digest // a START's
	id           uuid.UUID
	signingUp    bool
	codeRevoked  bool // the machine gave the device code up
}

// event is one server-sent event. Its id is its place in session.events, from 1.
type event struct {
	name string
	data []byte
}

// idempotentAsk is what an Idempotency-Key made.
type idempotentAsk struct {
	askID   uuid.UUID
	request digest
}

func (s *session) over() bool {
	return s.state != gen.SessionStatePENDING && s.state != gen.SessionStateACTIVE
}

func (s *session) openAsk() *ask {
	// Only the last can be open: a new one waits for the one before to settle.
	if len(s.asks) == 0 || s.asks[len(s.asks)-1].state != gen.AskStatePENDING {
		return nil
	}
	return s.asks[len(s.asks)-1]
}

func (s *session) grant(provider string) *gen.Grant {
	if i := slices.IndexFunc(s.grants, func(g *gen.Grant) bool { return g.Provider == provider }); i >= 0 {
		return s.grants[i]
	}
	return nil
}

// granted reports whether provider has a live grant.
func (s *session) granted(provider string) bool {
	g := s.grant(provider)
	return g != nil && g.State == gen.GrantStateGRANTED
}

// endsAt is when an ACTIVE session ends on its own: its last grant's expiresAt,
// counting revoked and removed grants, so a provider can be added back until then.
func (s *session) endsAt() time.Time {
	ends := s.removedUntil
	for _, g := range s.grants {
		if g.ExpiresAt.After(ends) {
			ends = g.ExpiresAt
		}
	}
	return ends
}

// nextDeadline is when time alone next changes the session, or zero.
func (s *session) nextDeadline() time.Time {
	var next time.Time
	sooner := func(t time.Time) {
		if !t.IsZero() && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	if k := s.openAsk(); k != nil {
		sooner(k.expiresAt)
		sooner(k.answerAt)
	}
	if s.state == gen.SessionStateACTIVE {
		sooner(s.endsAt())
		sooner(s.revokeAt)
		for _, g := range s.grants {
			if g.State == gen.GrantStateGRANTED {
				sooner(g.ExpiresAt)
			}
		}
	}
	return next
}

// catchUp applies everything time did to the session up to now, one deadline at a
// time, so each change has the moment it was due and not the moment it was seen.
func (b *Broker) catchUp(s *session, now time.Time) {
	for {
		due := s.nextDeadline()
		if due.IsZero() || now.Before(due) {
			return
		}
		if k := s.openAsk(); k != nil {
			switch {
			case !k.expiresAt.After(due):
				b.settle(k, gen.AskStateEXPIRED, unanswered(k), "")
				if k.kind == gen.AskKindSTART {
					b.finish(s, gen.SessionStateEXPIRED, due)
				}
			case !k.answerAt.IsZero() && !k.answerAt.After(due):
				b.autoAnswer(k, due)
			}
		}
		if s.state == gen.SessionStateACTIVE {
			for _, g := range s.grants {
				if g.State == gen.GrantStateGRANTED && !g.ExpiresAt.After(due) {
					g.State = gen.GrantStateLAPSED
					b.emitGrant(s, g)
				}
			}
			switch {
			case !s.endsAt().After(due):
				b.finish(s, gen.SessionStateENDED, due)
			case !s.revokeAt.IsZero() && !s.revokeAt.After(due):
				b.revoke(s, due, "", Revocation{
					By: gen.SessionRevokedEventRevokedByPERSON, From: gen.SessionRevokedEventRevokedFromPHONE,
				})
			}
		}
		b.publish(s)
	}
}

// settle ends an open ask.
func (b *Broker) settle(k *ask, state gen.AskState, results []gen.Result, reason gen.EndReason) {
	k.state, k.results, k.endReason = state, results, reason
	b.emit(k.session, string(gen.AskSettledEventTypeAsk), gen.AskSettledEvent{
		Type: gen.AskSettledEventTypeAsk, Ask: k.view(),
	})
}

// finish ends a session at a moment, with whatever was still open on it.
func (b *Broker) finish(s *session, state gen.SessionState, at time.Time) {
	if k := s.openAsk(); k != nil {
		b.settle(k, gen.AskStateCANCELLED, unanswered(k), "")
	}
	for _, g := range s.grants {
		if g.State == gen.GrantStateGRANTED {
			g.State = gen.GrantStateREVOKED
		}
	}
	s.state, s.endedAt = state, at
}

// unanswered is the results of an ask that ended without the person choosing: no
// provider was granted, and the ask's own state or endReason says why.
func unanswered(k *ask) []gen.Result {
	results := make([]gen.Result, 0, len(k.providers))
	for _, p := range k.providers {
		results = append(results, gen.Result{Provider: p.Provider, Result: gen.ResultOutcomeDECLINED})
	}
	return results
}

// emit adds an event and wakes everyone waiting on the session.
func (b *Broker) emit(s *session, name string, payload any) {
	s.events = append(s.events, event{name: name, data: encode(payload)})
	s.wake()
}

// wake makes everyone waiting on the session look at it again. A change that is no
// event but brings the next deadline nearer needs it too.
func (s *session) wake() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// encode is JSON for the broker's own types, which always encode.
func encode(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("fakebroker: encode %T: %v", v, err))
	}
	return data
}

func (b *Broker) emitGrant(s *session, g *gen.Grant) {
	b.emit(s, string(gen.GrantChangedEventTypeGrant), gen.GrantChangedEvent{Type: gen.GrantChangedEventTypeGrant, Grant: *g})
}

// publish sends a session event if the session changed since the last one.
func (b *Broker) publish(s *session) {
	view := b.sessionView(s)
	if tag := entityTag(view); tag != s.etag {
		s.etag = tag
		b.emit(s, string(gen.SessionChangedEventTypeSession), sessionChanged(view))
	}
}

func sessionChanged(view gen.Session) gen.SessionChangedEvent {
	return gen.SessionChangedEvent{Type: gen.SessionChangedEventTypeSession, Session: view}
}

// snapshot is the session as it is, for a stream's first event.
func (b *Broker) snapshot(s *session) event {
	return event{name: string(gen.SessionChangedEventTypeSession), data: encode(sessionChanged(b.sessionView(s)))}
}

// entityTag is a strong ETag over the session as it goes on the wire.
func entityTag(view gen.Session) string {
	sum := sha256.Sum256(encode(view))
	return `"` + base64.RawURLEncoding.EncodeToString(sum[:16]) + `"`
}

// --- What goes on the wire ----------------------------------------------------

func (b *Broker) sessionView(s *session) gen.Session {
	v := gen.Session{
		ID: s.id, Name: s.name, State: s.state, Source: s.source,
		Attested: s.attested, Sample: s.sample, CreatedAt: s.createdAt,
		EndedAt: optionalTime(s.endedAt), ClearedAt: optionalTime(s.clearedAt),
		Grants: make([]gen.Grant, 0, len(s.grants)), Requestable: []gen.ProviderID{}, NotAllowed: []gen.ProviderID{},
		WebURL: s.origin + "/sessions/" + s.name,
	}
	for _, g := range s.grants {
		v.Grants = append(v.Grants, grantView(*g))
	}
	if s.organization != nil {
		v.Organization = s.organization.view()
		v.WebURL = s.origin + "/" + s.organization.Slug + "/sessions/" + s.name
	}
	if s.revokedReason != "" {
		reason, help := s.revokedReason, helpURL(string(s.revokedReason))
		v.RevokedReason, v.HelpURL = &reason, &help
	}
	if s.approved {
		v.Approver = &gen.Approver{
			AccountID: s.person.AccountID, Email: s.person.Email, DisplayName: s.person.DisplayName,
		}
		v.MaxGrantSeconds = new(s.maxGrant)
		for i := range b.providers {
			if id := b.providers[i].ID; b.unavailable(s.organization, s.person, id) == "" {
				v.Requestable = append(v.Requestable, id)
			}
			if id := b.providers[i].ID; slices.Contains(b.notAllowed, id) {
				v.NotAllowed = append(v.NotAllowed, id)
			}
		}
	}
	return v
}

func (o *Organization) view() *gen.Organization {
	return &gen.Organization{Slug: o.Slug, Name: o.Name}
}

func (k *ask) view() gen.Ask {
	v := gen.Ask{
		ID: k.id, Kind: k.kind, State: k.state, Number: k.number, ExpiresAt: k.expiresAt,
		Providers: append([]gen.AskProvider{}, k.providers...),
		Results:   make([]gen.Result, 0, len(k.results)),
	}
	for _, r := range k.results {
		v.Results = append(v.Results, resultView(r))
	}
	if k.kind == gen.AskKindSTART {
		uri, complete := k.verificationURIs()
		v.UserCode, v.VerificationURI, v.VerificationURIComplete = new(k.userCode), &uri, &complete
	}
	if k.endReason != "" {
		help := helpURL(string(k.endReason))
		v.EndReason, v.HelpURL = new(k.endReason), &help
	}
	return v
}

// A view goes to callers of Sessions and the person's side, so it shares no
// pointer with what the broker keeps.
func grantView(g gen.Grant) gen.Grant {
	g.ClearedAt, g.HelpURL, g.RevokedReason = copyOf(g.ClearedAt), copyOf(g.HelpURL), copyOf(g.RevokedReason)
	return g
}

func resultView(r gen.Result) gen.Result {
	r.ExpiresAt, r.HelpURL, r.Next, r.Reason = copyOf(r.ExpiresAt), copyOf(r.HelpURL), copyOf(r.Next), copyOf(r.Reason)
	return r
}

// copyOf is a pointer to a copy of what p points to, or nil.
func copyOf[T any](p *T) *T {
	if p == nil {
		return nil
	}
	return new(*p)
}

func (k *ask) verificationURIs() (uri, complete string) {
	uri = k.session.origin + "/approve"
	return uri, uri + "?code=" + k.userCode
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
