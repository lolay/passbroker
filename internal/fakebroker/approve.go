// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// The approve page is the web approve flow at its plainest
// (specs/fake-broker.md "Playing the person"): no passkey, and it says so. A GET
// changes nothing; only a button does.

//go:embed approve.html
var approveHTML string

var approveTemplate = template.Must(template.New("approve").Funcs(template.FuncMap{
	"until": func(a gen.Ask) string { return a.ExpiresAt.UTC().Format("15:04:05 UTC") },
}).Parse(approveHTML))

// grantLengths are the ones the page offers, up to the session's maximum.
var grantLengths = []int{900, 1800, 3600, 7200, 14400, 28800, 43200, 86400, longestGrantSeconds}

// approvePage is what the template shows: one ask, or the code form and the asks
// pushed to someone.
type approvePage struct {
	Ask      *askCard
	Error    string
	Requests []pushedAsk
}

type pushedAsk struct {
	ID, Session, Kind, Email string
}

// askCard is one ask, open or settled, as the person answering sees it.
type askCard struct {
	Ask          gen.Ask
	Session      gen.Session
	Account      *Person // who is answering
	Organization string
	Ref          string    // what led here: the ask's code, or its id
	Code         string    // the user code, when it is the viewer's to see
	Accounts     []*Person // those to switch to, while the session is unbound
	Providers    []choice  // asked for
	Addable      []choice
	Declined     []choice // the CLI's own, on a START
	Grants       []option
	Numbers      []string // to pick from, on a push
	ByCode       bool     // Ref is the code
	Open         bool
	SignUp       bool // the sign-up step comes first
	CanAnswer    bool
}

// choice is one provider on the card.
type choice struct {
	ID, Name, Note string
	Disabled       bool
}

type option struct {
	Label string
	Value int
}

func (b *Broker) pageRoutes() map[string]handler {
	return map[string]handler{
		"GET /approve":  b.getApprove,
		"POST /approve": b.sameOrigin(b.postApprove),
	}
}

func (b *Broker) renderApprove(w http.ResponseWriter, r *http.Request, status int, page approvePage) error {
	var html bytes.Buffer
	if err := approveTemplate.Execute(&html, page); err != nil {
		return fmt.Errorf("render the approve page: %w", err)
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy",
		"default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	w.WriteHeader(status)
	b.writeBody(w, r, html.Bytes())
	return nil
}

// getApprove shows the ask of ?code= or ?ask=, or else the code form.
func (b *Broker) getApprove(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	ref := q.Get("code")
	if id := q.Get("ask"); id != "" {
		ref = id
	}
	if ref == "" {
		return b.renderApprove(w, r, http.StatusOK, approvePage{Requests: b.pushedAsks()})
	}
	return b.showAsk(w, r, http.StatusOK, ref, q.Get("account"), "")
}

// showAsk renders one ask, with why the last button did nothing.
func (b *Broker) showAsk(w http.ResponseWriter, r *http.Request, status int, ref, account, problem string) error {
	card, warning, err := b.askCard(ref, account)
	if err != nil {
		return b.renderApprove(w, r, personStatus(err), approvePage{
			Error: "No ask for that code. It may be mistyped.", Requests: b.pushedAsks(),
		})
	}
	if problem == "" {
		problem = warning
	}
	return b.renderApprove(w, r, status, approvePage{Ask: card, Error: problem})
}

// postApprove is a button: approve, deny, or go through the sign-up.
func (b *Broker) postApprove(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := r.ParseForm(); err != nil {
		return blankProblem(http.StatusBadRequest, "the form could not be read")
	}
	f := r.PostForm
	ref, account := f.Get("ask"), f.Get("account")

	var answered gen.Ask
	var err error
	switch f.Get("action") {
	case "signup":
		if answered, err = b.StartSignUp(ref); err == nil {
			// Back by what they came with, so an id never turns into the code.
			back := url.Values{"ask": {answered.ID.String()}}
			if code := *answered.UserCode; normalizeUserCode(ref) == code {
				back = url.Values{"code": {code}}
			}
			if account != "" {
				back.Set("account", account) // still who they picked
			}
			return seeOther(w, back)
		}
	case "deny":
		answered, err = b.Deny(ref)
	case "approve":
		a := Approval{
			Account: account, Number: f.Get("number"), Added: f["add"],
			Providers: append([]string{}, f["provider"]...), // none ticked is none, not all
		}
		if length := f.Get("grant"); length != "" {
			if a.GrantSeconds, err = strconv.Atoi(length); err != nil || a.GrantSeconds < 1 {
				return b.showAsk(w, r, http.StatusUnprocessableEntity, ref, account, "Pick a grant length.")
			}
		}
		if a.Number == "" && b.needsNumber(ref) {
			return b.showAsk(w, r, http.StatusUnprocessableEntity, ref, account, "Pick the number the terminal shows.")
		}
		answered, err = b.Approve(ref, a)
	default:
		return blankProblem(http.StatusUnprocessableEntity, "action must be approve, deny or signup")
	}
	if err != nil {
		return b.showAsk(w, r, personStatus(err), ref, account, err.Error())
	}
	return seeOther(w, url.Values{"ask": {answered.ID.String()}})
}

// seeOther sends the browser to the page, so a reload doesn't post again.
func seeOther(w http.ResponseWriter, query url.Values) error {
	w.Header().Set("Location", "/approve?"+query.Encode())
	w.WriteHeader(http.StatusSeeOther)
	return nil
}

// needsNumber reports whether approving by ref takes the number: the ask was
// pushed, and ref isn't its code, which only the machine that started it shows.
func (b *Broker) needsNumber(ref string) bool {
	b.lock()
	defer b.mu.Unlock()
	k, err := b.pending(ref)
	return err == nil && k.pushedTo != nil && !k.byCode(ref)
}

// byCode reports whether ref is the ask's user code, typed any way it can be.
func (k *ask) byCode(ref string) bool {
	return k.kind == gen.AskKindSTART && normalizeUserCode(ref) == k.userCode
}

// pushedAsks are the open asks someone's devices show: every ADD and EXTEND, and
// a hinted START.
func (b *Broker) pushedAsks() []pushedAsk {
	b.lock()
	defer b.mu.Unlock()
	var pushed []pushedAsk
	for _, s := range b.sessions {
		if k := s.openAsk(); k != nil && k.pushedTo != nil {
			pushed = append(pushed, pushedAsk{
				ID: k.id.String(), Session: s.name, Kind: string(k.kind), Email: k.pushedTo.Email,
			})
		}
	}
	return pushed
}

// askCard is the ask of ref as account would see it, with a warning when that
// person can't answer it.
func (b *Broker) askCard(ref, account string) (*askCard, string, error) {
	b.lock()
	defer b.mu.Unlock()
	k, err := b.findAsk(ref)
	if err != nil {
		return nil, "", err
	}
	s := k.session
	card := &askCard{
		Ask: k.view(), Session: b.sessionView(s), Ref: ref, ByCode: k.byCode(ref), Open: k.state == gen.AskStatePENDING,
		Account: s.person,
	}
	// A pushed START reached without its code doesn't show it: the code would
	// stand in for the number.
	if k.pushedTo == nil || card.ByCode {
		card.Code = k.userCode
	}
	if s.organization != nil {
		card.Organization = s.organization.Name
	}
	if !card.Open {
		return card, "", nil
	}
	if s.person == nil {
		card.Account = b.person(account)
		if card.Account == nil {
			card.Account = b.likelyAnswerer(k)
		}
		if card.Account == nil {
			return card, "Nobody here belongs to the organization " + strconv.Quote(s.wanted) + ".", nil
		}
		for i := range b.people {
			card.Accounts = append(card.Accounts, &b.people[i])
		}
	}
	card.SignUp = b.script.noAccount && card.ByCode && s.person == nil &&
		k.kind == gen.AskKindSTART && !k.signingUp
	o := s.organization
	if o == nil {
		if o = b.organizationFor(card.Account, s.wanted); o == nil {
			return card, card.Account.Email + " is not a member of " + strconv.Quote(s.wanted) + ". Switch account.", nil
		}
		card.Organization = o.Name
	}
	card.CanAnswer = true
	b.fillCard(card, k, o)
	return card, "", nil
}

// fillCard adds what can be ticked: the providers, the grant and the number.
func (b *Broker) fillCard(card *askCard, k *ask, o *Organization) {
	s := k.session
	asked := k.askedIn(o)
	for _, a := range asked {
		c := choice{ID: a.Provider, Name: b.provider(a.Provider).DisplayName, Note: "for " + length(a.GrantSeconds)}
		reason := b.unavailable(o, card.Account, a.Provider)
		if reason == "" {
			reason = k.revoked[a.Provider]
		}
		if reason != "" {
			c.Disabled, c.Note = true, string(reason)
		}
		card.Providers = append(card.Providers, c)
	}
	// Before a sample's early return: a pushed sample takes its number too.
	if !card.ByCode && k.pushedTo != nil {
		card.Account, card.Accounts = k.pushedTo, nil
		card.Numbers = k.choices
	}
	if s.sample {
		return
	}
	for _, p := range b.providers {
		named := slices.ContainsFunc(asked, func(a gen.AskProvider) bool { return a.Provider == p.ID })
		if !named && !s.granted(p.ID) && b.unavailable(o, card.Account, p.ID) == "" {
			card.Addable = append(card.Addable, choice{ID: p.ID, Name: p.DisplayName})
		}
	}
	for _, d := range s.localDeclines {
		if k.kind == gen.AskKindSTART {
			card.Declined = append(card.Declined, choice{
				ID: d.Provider, Name: b.provider(d.Provider).DisplayName, Note: string(d.Reason), Disabled: true,
			})
		}
	}
	longest := b.maxGrant(o)
	for _, n := range grantLengths {
		if n < longest {
			card.Grants = append(card.Grants, option{Value: n, Label: length(n)})
		}
	}
	card.Grants = append(card.Grants, option{Value: longest, Label: length(longest) + " (the maximum)"})
}

// length is seconds as a person reads them.
func length(n int) string {
	switch {
	case n%3600 == 0:
		return strconv.Itoa(n/3600) + "h"
	case n%60 == 0:
		return strconv.Itoa(n/60) + "m"
	}
	return strconv.Itoa(n) + "s"
}
