package fakebroker

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// The control API plays the person for tests and scripts
// (specs/fake-broker.md "Playing the person"). It isn't in the contract. It
// changes state with no credential, so it answers loopback callers only and
// refuses a page of another origin.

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

// controlBody reads a control route's JSON object into the struct dst points to,
// which has every member the route takes. A request with no body has none.
func (b *Broker) controlBody(w http.ResponseWriter, r *http.Request, dst any) error {
	members := object{}
	if r.ContentLength != 0 {
		var err error
		if members, err = readJSON(w, r); err != nil {
			return err
		}
	}
	errs, err := b.decodeMembers("#", members, dst)
	if err != nil {
		return err
	}
	if len(errs) > 0 {
		return validationProblem(errs...)
	}
	return nil
}

// The control API's bodies. Every member is optional except seconds.
type (
	approvalBody struct {
		GrantSeconds *int     `json:"grantSeconds" validate:"omitnil,min=1" detail:"must be at least 1"`
		Number       string   `json:"number"`
		Account      string   `json:"account"`
		Providers    []string `json:"providers"`
		Added        []string `json:"added"`
	}
	sessionRevokeBody struct {
		By gen.SessionRevokedEventRevokedBy `json:"by"`
	}
	refusalBody struct {
		Reason       gen.RefusalReason `json:"reason"`
		Organization string            `json:"organization"`
		Account      string            `json:"account"`
		Provider     string            `json:"provider"`
	}
	mintFailureBody struct {
		Provider string `json:"provider"`
	}
	advanceBody struct {
		// Ten years at most, more than any test steps at once.
		Seconds int `json:"seconds" validate:"min=1,max=315360000" detail:"must be 1 to 315360000"`
	}
)

func (b *Broker) controlAsk(w http.ResponseWriter, r *http.Request) error {
	ref, method := splitMethod(r.PathValue("ask"))
	var answered gen.Ask
	var err error
	switch method {
	case "approve":
		var a Approval
		if a, err = b.readApproval(w, r); err != nil {
			return err
		}
		answered, err = b.Approve(ref, a)
	case "deny":
		if err = b.controlBody(w, r, &struct{}{}); err != nil {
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

func (b *Broker) readApproval(w http.ResponseWriter, r *http.Request) (Approval, error) {
	var body approvalBody
	if err := b.controlBody(w, r, &body); err != nil {
		return Approval{}, err
	}
	a := Approval{Number: body.Number, Providers: body.Providers, Added: body.Added, Account: body.Account}
	if body.GrantSeconds != nil {
		a.GrantSeconds = *body.GrantSeconds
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
	var body sessionRevokeBody
	if err := b.controlBody(w, r, &body); err != nil {
		return err
	}
	revocation := Revocation{By: body.By}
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
	if err := b.controlBody(w, r, &struct{}{}); err != nil {
		return err
	}
	if err := b.RevokeGrant(name, provider); err != nil {
		return personProblem(err)
	}
	return b.writeSession(w, r, name)
}

func (b *Broker) controlRefuse(w http.ResponseWriter, r *http.Request) error {
	var body refusalBody
	if err := b.controlBody(w, r, &body); err != nil {
		return err
	}
	refusal := Refusal(body)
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
	var body mintFailureBody
	if err := b.controlBody(w, r, &body); err != nil {
		return err
	}
	if err := b.FailMints(body.Provider); err != nil {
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
	var body advanceBody
	if err := b.controlBody(w, r, &body); err != nil {
		return err
	}
	clock.Advance(seconds(body.Seconds))
	return b.writeData(w, r, http.StatusOK, controlData{Data: map[string]time.Time{"now": b.now()}})
}

func (b *Broker) controlState(w http.ResponseWriter, r *http.Request) error {
	sessions := b.Sessions()
	return b.writeData(w, r, http.StatusOK, controlData{Data: State{Now: b.now(), Sessions: sessions}})
}
