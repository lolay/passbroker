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

// What a scenario does without being told (specs/fake-broker.md "Playing the
// person"). The zero script is `manual`: it waits for the page or the control
// API.

// answering is how a script answers asks by itself.
type answering int

const (
	answerNever answering = iota
	answerAsAsked
	answerPartly
	answerDeny
)

// partialAdds is the provider the `partial` scenario adds.
const partialAdds = "azure"

// scriptedSlowDowns is how many polls `slow-down` answers slow_down.
const scriptedSlowDowns = 2

// script is the scenarios the broker plays, put together.
type script struct {
	refusals    []Refusal
	failMints   []string
	answering   answering
	after       time.Duration // before an answer
	revokeAfter time.Duration // after approval
	dropStream  time.Duration // after a stream opens
	slowDown    bool
	noStream    bool
	noAccount   bool
}

// scenario is one name --scenario takes.
type scenario struct {
	apply func(*script, string) error
	// group is what only one scenario may say; empty ones add up.
	group string
	value bool // takes `=value`
}

// duration is a scenario's value, at least shortest.
func duration(text string, shortest time.Duration) (time.Duration, error) {
	d, err := time.ParseDuration(text)
	if err != nil || d < shortest {
		return 0, fmt.Errorf("%q is not a duration of at least %s", text, shortest)
	}
	return d, nil
}

func scenarios() map[string]scenario {
	answer := func(how answering) scenario {
		return scenario{group: "answer", apply: func(s *script, _ string) error {
			s.answering = how
			return nil
		}}
	}
	flag := func(group string, set func(*script)) scenario {
		return scenario{group: group, apply: func(s *script, _ string) error {
			set(s)
			return nil
		}}
	}
	return map[string]scenario{
		"manual":  answer(answerNever),
		"expire":  answer(answerNever),
		"partial": answer(answerPartly),
		"deny":    answer(answerDeny),
		"approve-after": {group: "answer", value: true, apply: func(s *script, v string) (err error) {
			s.answering = answerAsAsked
			s.after, err = duration(v, 0)
			return err
		}},
		"slow-down":  flag("slow-down", func(s *script) { s.slowDown = true }),
		"no-account": flag("no-account", func(s *script) { s.noAccount = true }),
		"no-stream":  flag("stream", func(s *script) { s.noStream = true }),
		"drop-stream": {group: "stream", value: true, apply: func(s *script, v string) (err error) {
			s.dropStream, err = duration(v, time.Millisecond)
			return err
		}},
		"revoke-after": {group: "revoke-after", value: true, apply: func(s *script, v string) (err error) {
			s.revokeAfter, err = duration(v, time.Millisecond)
			return err
		}},
		"refuse": {value: true, apply: func(s *script, v string) error {
			reason := gen.RefusalReason(v)
			if !reason.Valid() || reason == gen.RefusalReasonPAUSEDBYORG {
				return fmt.Errorf("%q is not ORG_SUSPENDED, ORG_PAUSED or MEMBER_SUSPENDED", v)
			}
			s.refusals = append(s.refusals, Refusal{Reason: reason})
			return nil
		}},
		"pause": {value: true, apply: func(s *script, v string) error {
			s.refusals = append(s.refusals, Refusal{Reason: gen.RefusalReasonPAUSEDBYORG, Provider: v})
			return nil
		}},
		"fail-mint": {value: true, apply: func(s *script, v string) error {
			s.failMints = append(s.failMints, v)
			return nil
		}},
	}
}

// readScenarios puts Options.Scenarios together, or says which contradict.
func readScenarios(texts []string) (script, error) {
	var s script
	known, taken := scenarios(), map[string]string{}
	for _, text := range texts {
		name, value, valued := strings.Cut(text, "=")
		sc, ok := known[name]
		switch {
		case !ok:
			return s, fmt.Errorf("no scenario %q", name)
		case sc.value != valued || (valued && value == ""):
			return s, fmt.Errorf("scenario %q: %s", text, map[bool]string{true: "needs =value", false: "takes no value"}[sc.value])
		case sc.group != "" && taken[sc.group] != "":
			return s, fmt.Errorf("scenarios %q and %q contradict each other", taken[sc.group], text)
		}
		taken[sc.group] = text
		if err := sc.apply(&s, value); err != nil {
			return s, fmt.Errorf("scenario %q: %w", text, err)
		}
	}
	return s, nil
}

// play sets up what the script does from the start, on a broker nobody has
// called yet.
func (b *Broker) play() error {
	for _, r := range b.script.refusals {
		if err := b.Refuse(r); err != nil {
			return err
		}
	}
	for _, provider := range b.script.failMints {
		if err := b.FailMints(provider); err != nil {
			return err
		}
	}
	return nil
}

// --- Called with the broker locked --------------------------------------------

// schedule sets what the script does with a new ask.
func (b *Broker) schedule(k *ask, now time.Time) {
	if b.script.answering != answerNever {
		k.answerAt = now.Add(b.script.after)
	}
	if b.script.slowDown && k.kind == gen.AskKindSTART {
		k.slowDowns = scriptedSlowDowns
	}
}

// autoAnswer answers an open ask as the script says, at the moment that was due.
// An ask nobody can answer, such as a START naming an organization none of the
// people belong to, stays open until it expires.
func (b *Broker) autoAnswer(k *ask, at time.Time) {
	k.answerAt = time.Time{} // once
	if b.script.answering == answerDeny {
		b.denyByPerson(k, at)
		return
	}
	p := b.likelyAnswerer(k)
	if p == nil {
		return
	}
	a := Approval{Account: p.AccountID}
	if b.script.answering == answerPartly && !k.session.sample {
		b.approvePartly(k, p, &a)
	}
	if _, err := b.approve(k, a, at); err != nil {
		b.logger.Warn("a scenario could not approve an ask", "ask", k.id, "err", err)
	}
}

// approvePartly leaves the first provider ticked and adds one more, when it can
// be added.
func (b *Broker) approvePartly(k *ask, p *Person, a *Approval) {
	s := k.session
	o := s.organization
	if o == nil {
		o = b.organizationFor(p, s.wanted)
	}
	asked := k.askedIn(o)
	if len(asked) == 0 {
		return
	}
	a.Providers = []string{asked[0].Provider}
	named := slices.ContainsFunc(asked, func(x gen.AskProvider) bool { return x.Provider == partialAdds })
	if b.provider(partialAdds) != nil && !named && !s.granted(partialAdds) && b.unavailable(o, p, partialAdds) == "" {
		a.Added = []string{partialAdds}
	}
}

// likelyAnswerer is who would answer an ask when nobody is named: the person it
// is bound to or was pushed to, else the first who belongs to the organization it
// names. It is nil when nobody does.
func (b *Broker) likelyAnswerer(k *ask) *Person {
	switch {
	case k.session.person != nil:
		return k.session.person
	case k.pushedTo != nil:
		return k.pushedTo
	}
	for i := range b.people {
		if b.organizationFor(&b.people[i], k.session.wanted) != nil {
			return &b.people[i]
		}
	}
	return nil
}
