package fakebroker

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// The control API plays the person for tests and scripts
// (specs/fake-broker.md "Playing the person"). It isn't in the contract. It
// changes state with no credential, so it answers loopback callers only and
// refuses a page of another origin.

// maxAdvanceSeconds is ten years, more than any test steps at once.
const maxAdvanceSeconds = 315_360_000

// advancer is a clock that can be moved, as FakeClock can.
type advancer interface{ Advance(time.Duration) }

// State is every session, ask and grant, for assertions.
type State struct {
	Now      time.Time  `json:"now"`
	Sessions []Snapshot `json:"sessions"`
}

// controlData is a control API answer, shaped as the contract's are.
type controlData struct {
	Meta struct{} `json:"meta"`
	Data any      `json:"data"`
}

func (b *Broker) controlRoutes() map[string]handler {
	routes := map[string]handler{
		"POST /_fake/asks/{ask}":                     b.controlAsk,
		"POST /_fake/sessions/{name}":                b.controlSession,
		"POST /_fake/sessions/{name}/grants/{grant}": b.controlGrant,
		"POST /_fake/refusals":                       b.controlRefuse,
		"DELETE /_fake/refusals":                     b.controlLiftRefusals,
		"POST /_fake/mint-failures":                  b.controlFailMints,
		"DELETE /_fake/mint-failures":                b.controlAllowMints,
		"POST /_fake/clock:advance":                  b.controlAdvance,
		"GET /_fake/state":                           b.controlState,
	}
	for pattern, h := range routes {
		routes[pattern] = loopbackOnly(b.sameOrigin(h))
	}
	return routes
}

// loopbackOnly refuses a caller from another machine, as one can be when the
// broker listens beyond loopback.
func loopbackOnly(next handler) handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			return blankProblem(http.StatusForbidden, "the control API answers loopback callers only")
		}
		return next(w, r)
	}
}

// sameOrigin refuses a change a browser says another origin's page asked for
// (CSRF). The Host check alone doesn't: such a request names this broker.
func (b *Broker) sameOrigin(next handler) handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		if err := b.crossOrigin.Check(r); err != nil {
			return blankProblem(http.StatusForbidden, "a page of another origin can't play the person here")
		}
		return next(w, r)
	}
}

// personStatus is the status for an error of the person's side.
func personStatus(err error) int {
	switch {
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrSettled):
		return http.StatusConflict
	case errors.Is(err, ErrWrongPerson):
		return http.StatusForbidden
	case errors.Is(err, ErrInvalid):
		return http.StatusUnprocessableEntity
	}
	return http.StatusInternalServerError
}

func personProblem(err error) error {
	if status := personStatus(err); status != http.StatusInternalServerError {
		return blankProblem(status, err.Error())
	}
	return err
}

// splitMethod splits `{id}:{method}`, which ServeMux can't route.
func splitMethod(segment string) (id, method string) {
	if i := strings.LastIndexByte(segment, ':'); i >= 0 {
		return segment[:i], segment[i+1:]
	}
	return segment, ""
}

// controlBody reads a control route's JSON object, which has these members and
// no other. A request with no body has none.
func controlBody(w http.ResponseWriter, r *http.Request, names ...string) (map[string]json.RawMessage, error) {
	if r.ContentLength == 0 {
		return map[string]json.RawMessage{}, nil
	}
	members, err := readJSON(w, r)
	if err != nil {
		return nil, err
	}
	if errs := unknownMembers("#", members, names...); len(errs) > 0 {
		return nil, validationProblem(errs...)
	}
	return members, nil
}

// optional sets to from a member that was sent, and says when it isn't a T.
func optional[T any](members map[string]json.RawMessage, name string, to *T, errs *[]gen.ProblemError) {
	raw, sent := members[name]
	if !sent {
		return
	}
	v, ok := decodeAs[T](raw)
	if !ok {
		*errs = append(*errs, fieldError("#/"+name, "has the wrong type"))
		return
	}
	*to = v
}

func (b *Broker) controlAsk(w http.ResponseWriter, r *http.Request) error {
	ref, method := splitMethod(r.PathValue("ask"))
	var answered gen.Ask
	var err error
	switch method {
	case "approve":
		var a Approval
		if a, err = readApproval(w, r); err != nil {
			return err
		}
		answered, err = b.Approve(ref, a)
	case "deny":
		if _, err = controlBody(w, r); err != nil {
			return err
		}
		answered, err = b.Deny(ref)
	default:
		return blankProblem(http.StatusNotFound, "an ask takes :approve or :deny")
	}
	if err != nil {
		return personProblem(err)
	}
	return b.writeData(w, r, http.StatusOK, controlData{Data: answered})
}

func readApproval(w http.ResponseWriter, r *http.Request) (Approval, error) {
	var a Approval
	members, err := controlBody(w, r, "number", "providers", "grantSeconds", "added", "account")
	if err != nil {
		return a, err
	}
	var errs []gen.ProblemError
	optional(members, "number", &a.Number, &errs)
	optional(members, "providers", &a.Providers, &errs)
	optional(members, "added", &a.Added, &errs)
	optional(members, "account", &a.Account, &errs)
	optional(members, "grantSeconds", &a.GrantSeconds, &errs)
	if _, sent := members["grantSeconds"]; sent && a.GrantSeconds < 1 {
		errs = append(errs, fieldError("#/grantSeconds", "must be at least 1"))
	}
	if len(errs) > 0 {
		return a, validationProblem(errs...)
	}
	return a, nil
}

// writeSession answers with a session as it is now.
func (b *Broker) writeSession(w http.ResponseWriter, r *http.Request, name string) error {
	for _, s := range b.Sessions() {
		if s.Session.Name == name {
			return b.writeData(w, r, http.StatusOK, controlData{Data: s.Session})
		}
	}
	return personProblem(ErrNotFound)
}

func (b *Broker) controlSession(w http.ResponseWriter, r *http.Request) error {
	name, method := splitMethod(r.PathValue("name"))
	if method != "revoke" {
		return blankProblem(http.StatusNotFound, "a session takes :revoke")
	}
	members, err := controlBody(w, r, "by")
	if err != nil {
		return err
	}
	var revocation Revocation
	var errs []gen.ProblemError
	optional(members, "by", &revocation.By, &errs)
	if len(errs) > 0 {
		return validationProblem(errs...)
	}
	if err := b.RevokeSession(name, revocation); err != nil {
		return personProblem(err)
	}
	return b.writeSession(w, r, name)
}

func (b *Broker) controlGrant(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("name")
	provider, method := splitMethod(r.PathValue("grant"))
	if method != "revoke" {
		return blankProblem(http.StatusNotFound, "a grant takes :revoke")
	}
	if _, err := controlBody(w, r); err != nil {
		return err
	}
	if err := b.RevokeGrant(name, provider); err != nil {
		return personProblem(err)
	}
	return b.writeSession(w, r, name)
}

func (b *Broker) controlRefuse(w http.ResponseWriter, r *http.Request) error {
	members, err := controlBody(w, r, "reason", "organization", "account", "provider")
	if err != nil {
		return err
	}
	var refusal Refusal
	var errs []gen.ProblemError
	optional(members, "reason", &refusal.Reason, &errs)
	optional(members, "organization", &refusal.Organization, &errs)
	optional(members, "account", &refusal.Account, &errs)
	optional(members, "provider", &refusal.Provider, &errs)
	if len(errs) > 0 {
		return validationProblem(errs...)
	}
	if err := b.Refuse(refusal); err != nil {
		return personProblem(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (b *Broker) controlLiftRefusals(w http.ResponseWriter, _ *http.Request) error {
	b.LiftRefusals()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (b *Broker) controlFailMints(w http.ResponseWriter, r *http.Request) error {
	members, err := controlBody(w, r, "provider")
	if err != nil {
		return err
	}
	var provider string
	var errs []gen.ProblemError
	optional(members, "provider", &provider, &errs)
	if len(errs) > 0 {
		return validationProblem(errs...)
	}
	if err := b.FailMints(provider); err != nil {
		return personProblem(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (b *Broker) controlAllowMints(w http.ResponseWriter, _ *http.Request) error {
	b.AllowMints()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (b *Broker) controlAdvance(w http.ResponseWriter, r *http.Request) error {
	clock, ok := b.clock.(advancer)
	if !ok {
		return blankProblem(http.StatusNotFound, "the clock only moves with --fake-clock")
	}
	members, err := controlBody(w, r, "seconds")
	if err != nil {
		return err
	}
	n, ok := decodeAs[int](members["seconds"])
	if !ok || n < 1 || n > maxAdvanceSeconds {
		return validationProblem(fieldError("#/seconds", "must be 1 to "+strconv.Itoa(maxAdvanceSeconds)))
	}
	clock.Advance(seconds(n))
	return b.writeData(w, r, http.StatusOK, controlData{Data: map[string]time.Time{"now": b.now()}})
}

func (b *Broker) controlState(w http.ResponseWriter, r *http.Request) error {
	sessions := b.Sessions()
	return b.writeData(w, r, http.StatusOK, controlData{Data: State{Now: b.now(), Sessions: sessions}})
}
