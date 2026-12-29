// Package fakebroker is a broker that speaks session/v1 from memory, so the CLI
// can be built and tested with no hosted service, account or phone
// (specs/fake-broker.md). It grants access to nobody real: whoever holds a *Broker
// plays the person.
package fakebroker

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/go-playground/validator/v10"

	"github.com/lolay/passbroker/internal/broker/gen"
)

const defaultTokenTTL = 2 * time.Minute

// Options are the broker's collaborators and what it plays. The zero value is a
// broker with today's config, the default people and useless tokens.
type Options struct {
	// Clock is the time, SystemClock when nil.
	Clock Clock
	// Random makes every id, code and token, crypto/rand's when nil. A seeded
	// reader makes them the same on each run. Request ids never come from it:
	// they would make the rest depend on how often a client polled.
	Random io.Reader
	// Tokens mints provider tokens. Nil mints useless ones that last TokenTTL.
	Tokens TokenSource
	// Logger gets what the broker can't tell a client. Nil logs nothing.
	Logger *slog.Logger
	// Config is operation 12's answer, DefaultConfig when nil. The broker follows
	// it too, except that no grant passes 36 hours.
	Config *gen.Config

	// Contract and MinimumCLI override compat.yaml.
	Contract   string
	MinimumCLI string

	// Origins are the addresses clients reach the broker by, such as
	// http://127.0.0.1:8787. A request for any other host is refused, which is
	// what makes a proof's htu mean this broker. Empty takes the request's own
	// host, for httptest, where the port isn't known yet.
	Origins []string

	Providers     []Provider     // DefaultProviders when nil
	Organizations []Organization // DefaultOrganizations when nil
	People        []Person       // DefaultPeople when nil; the first answers by default

	// NotConnected and NotAllowed are providers the person hasn't connected, and
	// that no organization allows.
	NotConnected []string
	NotAllowed   []string
	// Refusals hold from the start, as Refuse makes them.
	Refusals []Refusal

	// Scenarios are how the broker answers and misbehaves without being told,
	// each written as the binary's --scenario takes it (specs/fake-broker.md).
	// None is `manual`.
	Scenarios []string

	// TokenTTL is how long a useless provider token lasts, 2 minutes when zero.
	TokenTTL time.Duration

	// RequireNonce asks for the server's nonce in every DPoP proof (RFC 9449 §8).
	RequireNonce bool
	// RejectAttestation fails every attestation.
	RejectAttestation bool
}

// digest is the SHA-256 of a secret. The broker keeps no code or token itself.
type digest = [sha256.Size]byte

func digestOf(secret string) digest { return sha256.Sum256([]byte(secret)) }

// accessToken is a session's access token. Its fields never change.
type accessToken struct {
	expiresAt time.Time
	session   *session
}

// Broker is the fake broker: an http.Handler with every session/v1 route, and the
// person's side as methods.
type Broker struct {
	clock  Clock
	tokens TokenSource
	logger *slog.Logger
	proofs *proofVerifier
	ids    *ids
	// requestIDs is apart from ids, so a request more or less changes no later id.
	requestIDs *ids
	router     http.Handler // the routes, behind routerProblems
	docs       docs
	compat     compat
	origins    []string
	script     script
	// crossOrigin keeps a web page from playing the person.
	crossOrigin *http.CrossOriginProtection
	bodies      *validator.Validate

	// What follows is guarded by mu.
	deviceCodes   map[digest]*ask // removed once redeemed
	accessTokens  map[digest]*accessToken
	refreshTokens map[digest]*session
	failing       map[string]bool // providers that refuse to mint
	sessions      []*session      // oldest first
	refusals      []Refusal

	world
	mints             int
	mu                sync.Mutex
	rejectAttestation bool
}

// New returns a broker that plays opts, or an error when they contradict each
// other.
func New(opts Options) (*Broker, error) {
	versions, err := loadCompat(opts.Contract, opts.MinimumCLI)
	if err != nil {
		return nil, err
	}
	pages, err := loadDocs()
	if err != nil {
		return nil, err
	}
	played, err := readScenarios(opts.Scenarios)
	if err != nil {
		return nil, err
	}
	bodies, err := newBodyValidator()
	if err != nil {
		return nil, fmt.Errorf("register the body validations: %w", err)
	}
	b := &Broker{
		bodies: bodies, script: played, crossOrigin: http.NewCrossOriginProtection(),
		clock: opts.Clock, tokens: opts.Tokens, logger: opts.Logger,
		ids: &ids{random: opts.Random}, requestIDs: &ids{random: rand.Reader}, docs: pages, compat: versions,
		deviceCodes: map[digest]*ask{}, accessTokens: map[digest]*accessToken{},
		refreshTokens: map[digest]*session{}, failing: map[string]bool{},
		rejectAttestation: opts.RejectAttestation,
		providers:         opts.Providers, organizations: opts.Organizations, people: opts.People,
		notConnected: opts.NotConnected, notAllowed: opts.NotAllowed, config: DefaultConfig(),
	}
	if b.clock == nil {
		b.clock = SystemClock{}
	}
	if b.ids.random == nil {
		b.ids.random = rand.Reader
	}
	if b.logger == nil {
		b.logger = slog.New(slog.DiscardHandler)
	}
	b.logger = slog.New(contextHandler{b.logger.Handler()})
	if b.tokens == nil {
		ttl := opts.TokenTTL
		if ttl == 0 {
			ttl = defaultTokenTTL
		}
		b.tokens = fakeTokens{ttl: ttl}
	}
	if opts.Config != nil {
		b.config = *opts.Config
	}
	if b.providers == nil {
		b.providers = DefaultProviders()
	}
	if b.organizations == nil {
		b.organizations = DefaultOrganizations()
	}
	if b.people == nil {
		b.people = DefaultPeople()
	}
	b.world = b.clone() // before it is checked, so what is checked is what stays
	if err := b.validate(); err != nil {
		return nil, err
	}
	for _, r := range opts.Refusals {
		if err := b.Refuse(r); err != nil {
			return nil, err
		}
	}
	for _, origin := range opts.Origins {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" {
			return nil, fmt.Errorf("origin %q is not scheme://host[:port]", origin)
		}
		b.origins = append(b.origins, canonicalOrigin(u.Scheme, u.Host))
	}
	b.proofs = &proofVerifier{now: b.now, seen: map[digest]time.Time{}}
	if opts.RequireNonce {
		b.proofs.nonceSecret = b.ids.bytes(32)
	}
	b.router = b.routerProblems(b.routes())
	if err := b.play(); err != nil {
		return nil, err
	}
	return b, nil
}

// now is the clock's time as the contract writes it: UTC, to the microsecond.
func (b *Broker) now() time.Time { return b.clock.Now().UTC().Truncate(time.Microsecond) }

// lock takes the broker and brings every session up to the present, so whoever
// holds it never sees a grant or an ask past its end. The caller unlocks b.mu.
func (b *Broker) lock() time.Time {
	b.mu.Lock()
	now := b.now()
	for _, s := range b.sessions {
		b.catchUp(s, now)
	}
	return now
}

// origin is the address the client reached this broker by, or false for one it
// doesn't answer as.
func (b *Broker) origin(r *http.Request) (string, bool) {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if len(b.origins) == 0 {
		return canonicalOrigin(scheme, r.Host), r.Host != ""
	}
	i := slices.IndexFunc(b.origins, func(origin string) bool {
		u, err := url.Parse(origin)
		return err == nil && canonicalOrigin(u.Scheme, r.Host) == origin
	})
	if i < 0 {
		return "", false
	}
	return b.origins[i], true
}
