// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// Refusal is something an organization's admin did that makes asks fail
// (specs/session-v1.md "Refusals").
type Refusal struct {
	Reason gen.RefusalReason
	// Organization is a slug. Empty means every organization.
	Organization string
	// Account names one member for MEMBER_SUSPENDED, by email, username or
	// account id. Empty means every member.
	Account string
	// Provider is the one PAUSED_BY_ORG pauses.
	Provider string
}

// problemBase is where problem types live, and so each reason's help page.
const problemBase = "https://api.passbroker.io/problems/"

// helpURL is the public help page for an EndReason or a RefusalReason.
func helpURL(reason string) string {
	if reason == string(gen.RefusalReasonPAUSEDBYORG) {
		return string(gen.ProblemTypeProviderPaused)
	}
	return problemBase + strings.ReplaceAll(strings.ToLower(reason), "_", "-")
}

func (w *world) validateRefusal(r Refusal) error {
	switch {
	case !r.Reason.Valid():
		return fmt.Errorf("%w: no refusal reason %q", ErrInvalid, r.Reason)
	case r.Organization != "" && w.organization(r.Organization) == nil:
		return fmt.Errorf("%w: no organization %q", ErrInvalid, r.Organization)
	case r.Account != "" && w.person(r.Account) == nil:
		return fmt.Errorf("%w: no account %q", ErrInvalid, r.Account)
	case r.Account != "" && r.Reason != gen.RefusalReasonMEMBERSUSPENDED:
		return fmt.Errorf("%w: only %s names an account", ErrInvalid, gen.RefusalReasonMEMBERSUSPENDED)
	case (r.Provider != "") != (r.Reason == gen.RefusalReasonPAUSEDBYORG):
		return fmt.Errorf("%w: %s names a provider, and nothing else does", ErrInvalid, gen.RefusalReasonPAUSEDBYORG)
	case r.Provider != "" && w.provider(r.Provider) == nil:
		return fmt.Errorf("%w: no provider %q", ErrInvalid, r.Provider)
	}
	return nil
}

// covers reports whether r applies to p in o.
func (w *world) covers(r Refusal, o *Organization, p *Person) bool {
	return (r.Organization == "" || r.Organization == o.Slug) &&
		(r.Account == "" || w.person(r.Account) == p)
}

// refusal is why no ask by p in o can succeed, or "". When several apply it is
// the broadest.
func (b *Broker) refusal(o *Organization, p *Person) gen.EndReason {
	for _, reason := range []gen.EndReason{
		gen.EndReasonORGSUSPENDED, gen.EndReasonORGPAUSED, gen.EndReasonMEMBERSUSPENDED,
	} {
		if b.refuses(reason, o, p) {
			return reason
		}
	}
	return ""
}

// refuses reports whether asks by p in o are refused for this reason, among
// others or alone.
func (b *Broker) refuses(reason gen.EndReason, o *Organization, p *Person) bool {
	return slices.ContainsFunc(b.refusals, func(r Refusal) bool {
		return string(r.Reason) == string(reason) && b.covers(r, o, p)
	})
}

// unavailable is why p can't be granted a provider in o, or "".
func (b *Broker) unavailable(o *Organization, p *Person, provider string) gen.ResultReason {
	switch {
	case slices.ContainsFunc(b.refusals, func(r Refusal) bool {
		return r.Provider == provider && b.covers(r, o, p)
	}):
		return gen.ResultReasonPAUSEDBYORG
	case slices.Contains(b.notAllowed, provider):
		return gen.ResultReasonNOTALLOWEDBYORG
	case slices.Contains(b.notConnected, provider):
		return gen.ResultReasonNOTCONNECTED
	}
	return ""
}

// allPaused reports whether every provider asked for is paused, and there is one.
func (b *Broker) allPaused(o *Organization, p *Person, asked []gen.AskProvider) bool {
	return len(asked) > 0 && !slices.ContainsFunc(asked, func(a gen.AskProvider) bool {
		return b.unavailable(o, p, a.Provider) != gen.ResultReasonPAUSEDBYORG
	})
}

// refuse ends an open ask on a bound session if it can't succeed any more.
func (b *Broker) refuse(k *ask, now time.Time) {
	s := k.session
	if reason := b.refusal(s.organization, s.person); reason != "" {
		b.deny(k, unanswered(k), reason, now)
		return
	}
	if b.allPaused(s.organization, s.person, k.providers) {
		results := make([]gen.Result, 0, len(k.providers))
		for _, p := range k.providers {
			results = append(results, declined(s, p.Provider, gen.ResultReasonPAUSEDBYORG))
		}
		b.deny(k, results, "", now)
	}
}

// declined is one provider's result when it wasn't granted for a reason.
func declined(s *session, provider string, reason gen.ResultReason) gen.Result {
	r := gen.Result{Provider: provider, Result: gen.ResultOutcomeDECLINED, Reason: &reason}
	switch reason {
	case gen.ResultReasonPAUSEDBYORG:
		help := helpURL(string(reason))
		r.HelpURL = &help
	case gen.ResultReasonNOTCONNECTED:
		_, host, _ := strings.Cut(s.origin, "://")
		next := fmt.Sprintf("connect at %s/%s/connections, then run passbroker add %s", host, s.organization.Slug, provider)
		r.Next = &next
	}
	return r
}

// Refuse makes asks fail as r says from now on. An organization's pause or a
// suspended member also revokes the sessions it covers, and a paused provider its
// grants, with the reason. An open ask that can't succeed any more ends at once.
func (b *Broker) Refuse(r Refusal) error {
	if err := b.validateRefusal(r); err != nil {
		return err
	}
	now := b.lock()
	defer b.mu.Unlock()
	b.refusals = append(b.refusals, r)
	for _, s := range b.sessions {
		if s.over() || s.organization == nil || !b.covers(r, s.organization, s.person) {
			continue
		}
		if k := s.openAsk(); k != nil {
			b.refuse(k, now)
		}
		if s.state == gen.SessionStateACTIVE {
			switch r.Reason {
			case gen.RefusalReasonORGPAUSED, gen.RefusalReasonMEMBERSUSPENDED:
				b.revoke(s, now, gen.SessionRevokeReason(r.Reason), Revocation{})
			case gen.RefusalReasonPAUSEDBYORG:
				if s.granted(r.Provider) {
					b.revokeGrant(s, s.grant(r.Provider), r.Reason)
				}
			}
		}
		b.publish(s)
	}
	return nil
}

// LiftRefusals undoes every refusal. What one revoked stays revoked.
func (b *Broker) LiftRefusals() {
	b.lock()
	defer b.mu.Unlock()
	b.refusals = nil
	for _, s := range b.sessions {
		b.publish(s) // a paused provider can be asked for again
	}
}

// revoke ends an ACTIVE session with a revoked event. An organization action
// gives a reason and a zero r; a person or an admin gives r and no reason.
func (b *Broker) revoke(s *session, at time.Time, reason gen.SessionRevokeReason, r Revocation) {
	for _, g := range s.grants {
		if g.State == gen.GrantStateGRANTED {
			markRevoked(g, gen.RefusalReason(reason))
		}
	}
	s.revokedReason = reason
	b.finish(s, gen.SessionStateREVOKED, at)

	view := b.sessionView(s)
	s.etag = entityTag(view) // this event carries the session, so publish has nothing to add
	e := gen.SessionRevokedEvent{
		Type: gen.SessionRevokedEventTypeRevoked, Session: view,
		Reason: view.RevokedReason, HelpURL: view.HelpURL,
	}
	if r.By != "" {
		e.RevokedBy = &r.By
	}
	if r.By == gen.SessionRevokedEventRevokedByPERSON {
		e.RevokedFrom = &r.From
	}
	b.emit(s, string(gen.SessionRevokedEventTypeRevoked), e)
}

// revokeGrant revokes one live grant and leaves the session as it is. An open
// EXTEND of it can't undo that.
func (b *Broker) revokeGrant(s *session, g *gen.Grant, reason gen.RefusalReason) {
	markRevoked(g, reason)
	if k := s.openAsk(); k != nil && k.kind == gen.AskKindEXTEND {
		if k.revoked == nil {
			k.revoked = map[string]gen.ResultReason{}
		}
		k.revoked[g.Provider] = gen.ResultReasonREMOVEDBYPERSON
		if reason == gen.RefusalReasonPAUSEDBYORG {
			k.revoked[g.Provider] = gen.ResultReasonPAUSEDBYORG
		}
	}
	b.emitGrant(s, g)
}

// markRevoked sets a grant REVOKED, with the reason when an organization did it.
func markRevoked(g *gen.Grant, reason gen.RefusalReason) {
	g.State = gen.GrantStateREVOKED
	if reason != "" {
		help := helpURL(string(reason))
		g.RevokedReason, g.HelpURL = &reason, &help
	}
}
