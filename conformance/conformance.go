// Package conformance checks that a broker speaks session/v1
// (specs/session-v1.md "Conformance suite"). It runs black box over HTTP against
// a base URL. What a person does isn't in the contract, so the broker's tests
// supply a Person:
//
//	func TestConformance(t *testing.T) {
//		conformance.Run(t, conformance.Target{
//			BaseURL: url, Person: myPerson{}, Organization: "acme", Account: "alex@example.com",
//		})
//	}
//
// The suite changes what its person and organization can do, and undoes it. Run
// it against an organization nothing else is using, and don't run it twice at
// once: its cases run one after another for the same reason.
package conformance

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// Ask names one ask as the machine that made it knows it: a START by its user
// code, an ADD or EXTEND by its id.
type Ask struct {
	ID       string
	UserCode string
}

// Session names one session.
type Session struct {
	ID   string
	Name string
}

// Approval is how the person approves an ask.
type Approval struct {
	// Number is the one picked on a push. Empty is a person who used the code, or
	// picked right. A wrong one denies the ask.
	Number string
	// Providers are the ones left ticked. Nil is all of them; empty is none.
	Providers []string
	// Added are providers the person adds.
	Added []string
	// GrantSeconds is the length the person picks. Zero leaves what was asked.
	GrantSeconds int
}

// Person plays the person the suite's sessions belong to, and their
// organization's admin: what a phone and a console do, through whatever the
// broker under test has for it. Each method returns once the broker has taken
// the action. An error fails the case.
type Person interface {
	// Approve answers an ask as the person, entering a START's code first. An ask
	// that ends DENIED because of it, by a wrong number or a refusal, is not an
	// error.
	Approve(ctx context.Context, ask Ask, approval Approval) error
	// Deny denies an ask.
	Deny(ctx context.Context, ask Ask) error
	// RevokeSession revokes a session, as the person would from a phone.
	RevokeSession(ctx context.Context, session Session) error
	// RevokeSessionAsAdmin revokes a session as an Owner or Admin of the
	// organization who isn't the person would.
	RevokeSessionAsAdmin(ctx context.Context, session Session) error
	// RevokeGrant revokes one provider of a session.
	RevokeGrant(ctx context.Context, session Session, provider string) error

	// SuspendOrganization suspends the organization; RestoreOrganization undoes it.
	SuspendOrganization(ctx context.Context) error
	RestoreOrganization(ctx context.Context) error
	// PauseEverything pauses every provider in the organization.
	PauseEverything(ctx context.Context) error
	ResumeEverything(ctx context.Context) error
	// SuspendMember suspends the person's membership in the organization.
	SuspendMember(ctx context.Context) error
	RestoreMember(ctx context.Context) error
	// PauseProvider pauses one provider in the organization.
	PauseProvider(ctx context.Context, provider string) error
	ResumeProvider(ctx context.Context, provider string) error

	// RefuseMints makes a provider refuse every token while its grants stand, as
	// when its own session length runs out. AllowMints undoes it.
	RefuseMints(ctx context.Context, provider string) error
	AllowMints(ctx context.Context, provider string) error
}

// Clock is a broker's time, for a target whose time can be moved. The suite signs
// its proofs with it, and moves it instead of waiting.
type Clock interface {
	Now(ctx context.Context) (time.Time, error)
	Advance(ctx context.Context, d time.Duration) error
}

// Target is the broker under test.
type Target struct {
	// Person plays the person and their organization's admin.
	Person Person
	// Clock moves the broker's time. Nil uses the wall clock, and a case that
	// would wait longer than MaxWait is skipped.
	Clock Clock
	// HTTPClient calls the broker, http.DefaultClient when nil. Set it to trust a
	// self-signed certificate.
	HTTPClient *http.Client

	// BaseURL is the broker's, such as http://127.0.0.1:8787.
	BaseURL string
	// Organization is the slug of the organization the person belongs to.
	Organization string
	// Account is a login_hint that names the person, such as their email.
	Account string
	// Providers are three the person has connected and the organization allows.
	// The suite asks for the first two and has the person add the third. Zero is
	// gcp, github and azure.
	Providers [3]string

	// MaxWait is the longest real wait with no Clock, a minute when zero. The
	// cases for an ask's and an access token's expiry need 5 and 10 minutes with
	// a broker's usual config.
	MaxWait time.Duration
}

// area is one of the suite's parts.
type area struct {
	run  func(*testing.T)
	name string
}

// Run checks the target against the contract, each part of it as a subtest.
func Run(t *testing.T, target Target) {
	t.Helper()
	s := newSuite(t, target)
	for _, a := range []area{
		{name: "Public", run: s.public},
		{name: "Versions", run: s.versions},
		{name: "Lifecycle", run: s.lifecycle},
		{name: "DeviceCode", run: s.deviceCode},
		{name: "DPoP", run: s.dpop},
		{name: "Asks", run: s.asks},
		{name: "Mint", run: s.mint},
		{name: "End", run: s.end},
		{name: "ConfirmCleared", run: s.confirmCleared},
		{name: "Events", run: s.events},
		{name: "Polling", run: s.polling},
		{name: "StrictDecoding", run: s.strictDecoding},
		{name: "GrantLength", run: s.grantLength},
		{name: "Refusals", run: s.refusals},
		{name: "Problems", run: s.problems},
	} {
		t.Run(a.name, a.run)
	}
}
