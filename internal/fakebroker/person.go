// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// The person's side: what they, or their organization's admin, do on a phone or
// in a console. None of it is in the contract. A control API or an in-process test
// calls these methods; Refuse and LiftRefusals are in refusals.go.

// Errors the person's side returns, wrapped with what was wrong.
var (
	// ErrNotFound is an ask, session or grant that doesn't exist.
	ErrNotFound = errors.New("not found")
	// ErrSettled is an ask that is already answered, or a session already over.
	ErrSettled = errors.New("already settled")
	// ErrWrongPerson is someone who can't answer this ask: not a member of the
	// organization the start named, or not the person the session is bound to.
	ErrWrongPerson = errors.New("not this person's to answer")
	// ErrInvalid is an action that makes no sense.
	ErrInvalid = errors.New("invalid")
)

// Approval is how a person approves an ask.
type Approval struct {
	// Account is who approves, by email, username or account id. Empty is whoever
	// the ask belongs to: the person it is bound to or was pushed to, else the
	// first of the broker's people.
	Account string
	// Number is the one picked on a push; a wrong one denies the ask. Empty is a
	// person who used a START's code, or picked right.
	Number string
	// Providers are the ones left ticked. Nil is all of them; empty is none.
	Providers []string
	// Added are providers the person added.
	Added []string
	// GrantSeconds is the length the person chose for all of them. Zero leaves
	// what was asked.
	GrantSeconds int
}

// Revocation is who revokes a session, and from where. The zero value is the
// session's own person, from a phone.
type Revocation struct {
	// By is the session's own person, or an Owner or Admin of the organization who
	// isn't that person. Empty is the person.
	By gen.SessionRevokedEventRevokedBy
	// From is the client used, empty being a phone. The event says it only for the
	// person.
	From gen.SessionRevokedEventRevokedFrom
}

// Snapshot is a session with its asks, as they go on the wire, and what only the
// approval screen shows.
type Snapshot struct {
	Session gen.Session `json:"session"`
	// PushedTo is the account whose devices show the open ask's number, if any.
	PushedTo      string             `json:"pushedTo,omitempty"`
	Asks          []gen.Ask          `json:"asks"`
	LocalDeclines []gen.LocalDecline `json:"localDeclines,omitempty"`
}

// Sessions returns every session, oldest first. It holds no device code or token.
func (b *Broker) Sessions() []Snapshot {
	b.lock()
	defer b.mu.Unlock()
	all := make([]Snapshot, 0, len(b.sessions))
	for _, s := range b.sessions {
		snap := Snapshot{Session: b.sessionView(s), LocalDeclines: slices.Clone(s.localDeclines)}
		for _, k := range s.asks {
			snap.Asks = append(snap.Asks, k.view())
		}
		if k := s.openAsk(); k != nil && k.pushedTo != nil {
			snap.PushedTo = k.pushedTo.AccountID
		}
		all = append(all, snap)
	}
	return all
}

// EnterCode is a person entering a START's code, which binds the session to them
// and their organization. A start that can't succeed there ends at once. ref is
// the user code, or the ask's id.
func (b *Broker) EnterCode(ref, account string) (gen.Ask, error) {
	now := b.lock()
	defer b.mu.Unlock()
	k, err := b.pending(ref)
	if err != nil {
		return gen.Ask{}, err
	}
	if k.kind != gen.AskKindSTART {
		return gen.Ask{}, fmt.Errorf("%w: only a START has a code", ErrInvalid)
	}
	p, o, err := b.answerer(k, account)
	if err != nil {
		return gen.Ask{}, err
	}
	b.bind(k, p, o, now)
	b.publish(k.session)
	return k.view(), nil
}

// StartSignUp is someone with no account entering a START's code: the ask gets the
// time a sign-up takes, once.
func (b *Broker) StartSignUp(ref string) (gen.Ask, error) {
	now := b.lock()
	defer b.mu.Unlock()
	k, err := b.pending(ref)
	if err != nil {
		return gen.Ask{}, err
	}
	if k.kind != gen.AskKindSTART || k.session.person != nil {
		return gen.Ask{}, fmt.Errorf("%w: only an unbound START can lead to a sign-up", ErrInvalid)
	}
	if !k.signingUp {
		k.signingUp = true
		if until := now.Add(seconds(b.config.SignupAskSeconds)); until.After(k.expiresAt) {
			k.expiresAt = until
		}
	}
	return k.view(), nil
}

// Approve answers an ask, entering a START's code first if nobody has. It returns
// the ask as it settled, which can be DENIED: a wrong number, a refusal, or
// nothing left to grant.
func (b *Broker) Approve(ref string, a Approval) (gen.Ask, error) {
	now := b.lock()
	defer b.mu.Unlock()
	k, err := b.pending(ref)
	if err != nil {
		return gen.Ask{}, err
	}
	return b.approve(k, a, now)
}

// approve is Approve on an open ask.
func (b *Broker) approve(k *ask, a Approval, now time.Time) (gen.Ask, error) {
	s := k.session
	defer b.publish(s)

	if a.Number != "" {
		if k.pushedTo == nil || (a.Account != "" && b.person(a.Account) != k.pushedTo) {
			return gen.Ask{}, fmt.Errorf("%w: the ask was not pushed to them", ErrWrongPerson)
		}
		if a.Number != k.number {
			b.deny(k, unanswered(k), gen.EndReasonNUMBERMISMATCH, now)
			return k.view(), nil
		}
		a.Account = k.pushedTo.AccountID
	}
	p, o, err := b.answerer(k, a.Account)
	if err != nil {
		return gen.Ask{}, err
	}
	// An approval that can't be is checked before it binds anyone. One that will be
	// refused, or a sample's, has nothing to check.
	asked := k.askedIn(o)
	if !s.sample && b.refusal(o, p) == "" && !b.allPaused(o, p, asked) {
		if err := b.checkApproval(s, p, o, asked, a); err != nil {
			return gen.Ask{}, err
		}
	}
	b.bind(k, p, o, now)
	if k.state != gen.AskStatePENDING { // refused
		return k.view(), nil
	}
	if s.sample {
		s.approved, s.maxGrant = true, b.maxGrant(s.organization)
		b.settle(k, gen.AskStateAPPROVED, nil, "")
		b.finish(s, gen.SessionStateENDED, now)
		return k.view(), nil
	}
	b.answer(k, a, now)
	return k.view(), nil
}

// answer settles a bound ask with what the person left ticked and added.
func (b *Broker) answer(k *ask, a Approval, now time.Time) {
	s := k.session
	longest := b.maxGrant(s.organization)
	until := func(provider string, asked int) time.Time {
		if a.GrantSeconds > 0 {
			asked = a.GrantSeconds
		}
		return now.Add(seconds(min(asked, longest, b.provider(provider).MaxGrantSeconds)))
	}

	results := make([]gen.Result, 0, len(k.providers)+len(a.Added))
	granted := false
	for _, p := range k.providers {
		reason := b.unavailable(s.organization, s.person, p.Provider)
		if reason == "" {
			reason = k.revoked[p.Provider]
		}
		if reason == "" && a.Providers != nil && !slices.Contains(a.Providers, p.Provider) {
			reason = gen.ResultReasonREMOVEDBYPERSON
		}
		if reason != "" {
			results = append(results, declined(s, p.Provider, reason))
			continue
		}
		expires := b.grantProvider(s, p.Provider, gen.GrantOriginASKED, until(p.Provider, p.GrantSeconds))
		results = append(results, gen.Result{Provider: p.Provider, Result: gen.ResultOutcomeGRANTED, ExpiresAt: &expires})
		granted = true
	}
	for _, provider := range a.Added {
		expires := b.grantProvider(s, provider, gen.GrantOriginADDEDBYPERSON, until(provider, k.grantSeconds))
		results = append(results, gen.Result{Provider: provider, Result: gen.ResultOutcomeADDED, ExpiresAt: &expires})
		granted = true
	}

	if !granted {
		b.deny(k, results, "", now)
		return
	}
	if k.kind == gen.AskKindSTART {
		s.state, s.approved, s.maxGrant = gen.SessionStateACTIVE, true, longest
		if after := b.script.revokeAfter; after > 0 {
			s.revokeAt = now.Add(after)
		}
	}
	b.settle(k, gen.AskStateAPPROVED, results, "")
}

// checkApproval refuses an approval no screen would let p send in o, for an ask of
// these providers. The session may not be bound yet.
func (b *Broker) checkApproval(s *session, p *Person, o *Organization, providers []gen.AskProvider, a Approval) error {
	asked := func(id string) bool {
		return slices.ContainsFunc(providers, func(p gen.AskProvider) bool { return p.Provider == id })
	}
	for _, id := range a.Providers {
		if !asked(id) {
			return fmt.Errorf("%w: %q was not asked for", ErrInvalid, id)
		}
	}
	for i, id := range a.Added {
		switch {
		case b.provider(id) == nil:
			return fmt.Errorf("%w: no provider %q", ErrInvalid, id)
		case asked(id) || slices.Contains(a.Added[:i], id) || s.granted(id):
			return fmt.Errorf("%w: %q is already in the ask or granted", ErrInvalid, id)
		case b.unavailable(o, p, id) != "":
			return fmt.Errorf("%w: %q can't be added: %s", ErrInvalid, id, b.unavailable(o, p, id))
		}
	}
	if longest := b.maxGrant(o); a.GrantSeconds < 0 || a.GrantSeconds > longest {
		return fmt.Errorf("%w: a grant is 1 to %d seconds", ErrInvalid, longest)
	}
	return nil
}

// grantProvider gives a provider until expires, and returns until when it lasts.
// A live grant is extended, never shortened; a revoked or lapsed one is replaced.
func (b *Broker) grantProvider(s *session, provider string, origin gen.GrantOrigin, expires time.Time) time.Time {
	g := s.grant(provider)
	if g != nil && g.State == gen.GrantStateGRANTED {
		if expires.After(g.ExpiresAt) {
			g.ExpiresAt = expires
		}
		b.emitGrant(s, g)
		return g.ExpiresAt
	}
	fresh := gen.Grant{
		Provider: provider, State: gen.GrantStateGRANTED, Origin: origin, Identity: s.person.Email,
		ConnectionKind: b.provider(provider).Connection, ExpiresAt: expires,
	}
	if g != nil {
		*g = fresh
	} else {
		s.grants = append(s.grants, &fresh)
	}
	return expires
}

// Deny is the person denying an ask.
func (b *Broker) Deny(ref string) (gen.Ask, error) {
	now := b.lock()
	defer b.mu.Unlock()
	k, err := b.pending(ref)
	if err != nil {
		return gen.Ask{}, err
	}
	b.denyByPerson(k, now)
	return k.view(), nil
}

// denyByPerson is Deny on an open ask.
func (b *Broker) denyByPerson(k *ask, now time.Time) {
	results := make([]gen.Result, 0, len(k.providers))
	for _, p := range k.providers {
		results = append(results, declined(k.session, p.Provider, gen.ResultReasonREMOVEDBYPERSON))
	}
	b.deny(k, results, "", now)
	b.publish(k.session)
}

// deny settles an ask DENIED, and with a START its session.
func (b *Broker) deny(k *ask, results []gen.Result, reason gen.EndReason, now time.Time) {
	b.settle(k, gen.AskStateDENIED, results, reason)
	if k.kind == gen.AskKindSTART {
		b.finish(k.session, gen.SessionStateDENIED, now)
	}
}

// RevokeSession is a session's person, or an admin, revoking it, by name.
func (b *Broker) RevokeSession(name string, r Revocation) error {
	if r.By == "" {
		r.By = gen.SessionRevokedEventRevokedByPERSON
	}
	if r.From == "" {
		r.From = gen.SessionRevokedEventRevokedFromPHONE
	}
	if !r.By.Valid() {
		return fmt.Errorf("%w: no revoker %q", ErrInvalid, r.By)
	}
	if !r.From.Valid() {
		return fmt.Errorf("%w: no client %q", ErrInvalid, r.From)
	}
	now := b.lock()
	defer b.mu.Unlock()
	s, err := b.active(name)
	if err != nil {
		return err
	}
	b.revoke(s, now, "", r)
	return nil
}

// RevokeGrant is the person revoking one provider. The session stays ACTIVE.
func (b *Broker) RevokeGrant(name, provider string) error {
	b.lock()
	defer b.mu.Unlock()
	s, err := b.active(name)
	if err != nil {
		return err
	}
	if !s.granted(provider) {
		return fmt.Errorf("%w: %s has no live %q grant", ErrNotFound, name, provider)
	}
	b.revokeGrant(s, s.grant(provider), "")
	b.publish(s)
	return nil
}

// RemoveGrant is the person clearing a revoked or lapsed grant off a session.
func (b *Broker) RemoveGrant(name, provider string) error {
	b.lock()
	defer b.mu.Unlock()
	s, err := b.active(name)
	if err != nil {
		return err
	}
	g := s.grant(provider)
	if g == nil {
		return fmt.Errorf("%w: %s has no %q grant", ErrNotFound, name, provider)
	}
	if g.State == gen.GrantStateGRANTED {
		return fmt.Errorf("%w: revoke %q first", ErrInvalid, provider)
	}
	if g.ExpiresAt.After(s.removedUntil) {
		s.removedUntil = g.ExpiresAt
	}
	s.grants = slices.DeleteFunc(s.grants, func(other *gen.Grant) bool { return other == g })
	b.publish(s)
	return nil
}

// FailMints makes a provider refuse every token from now on, as one does when its
// own session length runs out. The grants stay.
func (b *Broker) FailMints(provider string) error {
	if b.provider(provider) == nil {
		return fmt.Errorf("%w: no provider %q", ErrInvalid, provider)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failing[provider] = true
	return nil
}

// AllowMints undoes every FailMints.
func (b *Broker) AllowMints() {
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.failing)
}

// --- Helpers, called with the broker locked -----------------------------------

// findAsk finds an ask, open or settled, by its id or a START's user code.
func (b *Broker) findAsk(ref string) (*ask, error) {
	id, err := uuid.Parse(ref)
	code := normalizeUserCode(ref)
	for _, s := range b.sessions {
		for _, k := range s.asks {
			if (err == nil && k.id == id) || (k.kind == gen.AskKindSTART && k.userCode == code) {
				return k, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: no ask %q", ErrNotFound, ref)
}

// pending is findAsk for one that can still be answered.
func (b *Broker) pending(ref string) (*ask, error) {
	k, err := b.findAsk(ref)
	if err == nil && k.state != gen.AskStatePENDING {
		return nil, fmt.Errorf("%w: the ask is %s", ErrSettled, k.state)
	}
	return k, err
}

func (b *Broker) active(name string) (*session, error) {
	i := slices.IndexFunc(b.sessions, func(s *session) bool { return s.name == name })
	if i < 0 {
		return nil, fmt.Errorf("%w: no session %q", ErrNotFound, name)
	}
	if s := b.sessions[i]; s.state != gen.SessionStateACTIVE {
		return nil, fmt.Errorf("%w: %s is %s", ErrSettled, name, s.state)
	}
	return b.sessions[i], nil
}

// answerer is who answers an ask as account, and the organization it is for. It
// changes nothing.
func (b *Broker) answerer(k *ask, account string) (*Person, *Organization, error) {
	s := k.session
	p := &b.people[0]
	switch {
	case account != "":
		if p = b.person(account); p == nil {
			return nil, nil, fmt.Errorf("%w: no account %q", ErrInvalid, account)
		}
	case s.person != nil:
		p = s.person
	case k.pushedTo != nil:
		p = k.pushedTo
	}
	if s.person != nil {
		if s.person != p {
			return nil, nil, fmt.Errorf("%w: the session belongs to someone else", ErrWrongPerson)
		}
		return p, s.organization, nil
	}
	o := b.organizationFor(p, s.wanted)
	if o == nil {
		// The ask stays open, so the machine that started it learns nothing about
		// the organization it named, not even that this person isn't in it.
		return nil, nil, fmt.Errorf("%w: %s is not a member of %q", ErrWrongPerson, p.Email, s.wanted)
	}
	return p, o, nil
}

// askedIn is what an ask is for in o: the providers it named, or for a START that
// named none, o's defaults.
func (k *ask) askedIn(o *Organization) []gen.AskProvider {
	if len(k.providers) > 0 || k.session.sample {
		return k.providers
	}
	asked := make([]gen.AskProvider, 0, len(o.DefaultProviders))
	for _, id := range o.DefaultProviders {
		asked = append(asked, gen.AskProvider{Provider: id, GrantSeconds: k.grantSeconds})
	}
	return asked
}

// bind ties an unbound START's session to p in o, and refuses it there if it can't
// succeed. A bound session stays as it is.
func (b *Broker) bind(k *ask, p *Person, o *Organization, now time.Time) {
	s := k.session
	if s.person != nil {
		return
	}
	s.person, s.organization, k.providers = p, o, k.askedIn(o)
	b.refuse(k, now)
}

func seconds(n int) time.Duration { return time.Duration(n) * time.Second }
