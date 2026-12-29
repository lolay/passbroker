// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"crypto/rand"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// longest is 36 hours, which no grant passes (specs/session-v1.md "Grant
// length").
const longest = 129600

func itoa(n int) string { return strconv.Itoa(n) }

// strictDecoding is that operations 5 and 11 take what they document and no more.
func (s *suite) strictDecoding(t *testing.T) {
	p := s.target.Providers
	m := s.active(t, p[0])
	ask := `{"kind":"ADD","providers":[{"provider":"` + p[1] + `","grantSeconds":60}]}`

	invalid := func(t *testing.T, r *reply, pointer string) {
		t.Helper()
		got := problem(t, r, http.StatusUnprocessableEntity, gen.ProblemTypeValidationError)
		require.NotNil(t, got.Errors)
		var pointers []string
		for _, e := range *got.Errors {
			if e.Pointer != nil {
				pointers = append(pointers, *e.Pointer)
			}
		}
		require.Contains(t, pointers, pointer)
	}

	for name, tt := range map[string]struct{ body, pointer string }{
		"an unknown member":          {`{"surprise":1,` + ask[1:], "#/surprise"},
		"an unknown one in the list": {`{"kind":"ADD","providers":[{"provider":"` + p[1] + `","grantSeconds":60,"surprise":1}]}`, "#/providers/0/surprise"},
		"an output member":           {`{"state":"APPROVED",` + ask[1:], "#/state"},
		"a name in another case":     {`{"Kind":"ADD","kind":"ADD",` + ask[len(`{"kind":"ADD",`):], "#/Kind"},
		"a wrong type":               {`{"kind":"ADD","providers":"` + p[1] + `"}`, "#/providers"},
		"an ADD of nothing":          {`{"kind":"ADD","providers":[]}`, "#/providers"},
	} {
		t.Run(name, func(t *testing.T) {
			invalid(t, m.createAsk(t, rand.Text(), tt.body), tt.pointer)
		})
	}
	t.Run("confirmCleared", func(t *testing.T) {
		invalid(t, m.call(t, http.MethodPost, sessionPath+":confirmCleared", `{"providers":[],"surprise":1}`), "#/surprise")
	})
	t.Run("not JSON", func(t *testing.T) {
		problem(t, m.createAsk(t, "not-json", `{`), http.StatusBadRequest, gen.ProblemTypeAboutBlank)
	})
	t.Run("a member twice", func(t *testing.T) {
		problem(t, m.createAsk(t, "twice", `{"kind":"ADD",`+ask[1:]), http.StatusBadRequest, gen.ProblemTypeAboutBlank)
	})
	t.Run("not application/json", func(t *testing.T) {
		r := m.call(t, http.MethodPost, asksPath, ask, "Idempotency-Key", "text", "Content-Type", "text/plain")
		problem(t, r, http.StatusUnsupportedMediaType, gen.ProblemTypeAboutBlank)
	})
	// Nothing above opened an ask.
	require.Equal(t, gen.AskStatePENDING, m.ask(t, gen.AskKindADD, p[1]).State)
}

// grantLength is "Grant length": 36 hours at most, a session's own maximum, and
// no smaller one for a LOCAL session.
func (s *suite) grantLength(t *testing.T) {
	p := s.target.Providers
	// tooLong is an ADD past a maximum, which names it.
	tooLong := func(t *testing.T, m *machine, provider string, maximum int) {
		t.Helper()
		r := m.createAsk(t, "long-"+provider, askBody(gen.AskKindADD, maximum+1, provider))
		got := problem(t, r, http.StatusUnprocessableEntity, gen.ProblemTypeGrantTooLong)
		require.NotNil(t, got.MaxGrantSeconds)
		require.Equal(t, maximum, *got.MaxGrantSeconds)
		require.Equal(t, provider, *got.Provider)
	}
	// maximumFor is the longest ADD of a provider in a session: its own maximum,
	// or the provider's when that is lower.
	catalog := read[gen.ProviderListEnvelope](t, s.get(t, "/session/v1/providers"), http.StatusOK).Data
	maximumFor := func(provider string, session int) int {
		for _, c := range catalog {
			if c.ID == provider {
				return min(session, c.MaxGrantSeconds)
			}
		}
		return session
	}
	// asMuchAsAllowed starts with the longest grant there is and returns the
	// session's maximum.
	asMuchAsAllowed := func(t *testing.T, platform gen.Platform) (*machine, int) {
		t.Helper()
		m := s.started(t, map[string]string{
			"providers": p[0], "grant_seconds": itoa(s.config.MaxGrantSeconds), "source": source(platform),
		})
		s.approve(t, m.code(), Approval{})
		m.redeem(t)
		session := m.getSession(t)
		require.NotNil(t, session.MaxGrantSeconds)
		maximum := *session.MaxGrantSeconds
		require.LessOrEqual(t, maximum, s.config.MaxGrantSeconds)
		require.LessOrEqual(t, maximum, longest)
		lasts := grantOf(t, session, p[0]).ExpiresAt.Sub(s.now(t))
		require.LessOrEqual(t, lasts, time.Duration(maximum)*time.Second+time.Minute)
		return m, maximum
	}

	t.Run("a start past 36 hours", func(t *testing.T) {
		r := s.send(t, s.request(t, http.MethodPost, s.endpoints.DeviceAuthorizationEndpoint,
			"application/x-www-form-urlencoded",
			s.machine(t).startForm(t, map[string]string{"grant_seconds": itoa(longest + 1)}).Encode()))
		oauthError(t, r, http.StatusBadRequest, gen.OAuthErrorErrorInvalidRequest)
	})

	var agent int
	t.Run("an add past the session's maximum", func(t *testing.T) {
		m, maximum := asMuchAsAllowed(t, gen.PlatformCLAUDE)
		agent = maximum
		tooLong(t, m, p[1], maximumFor(p[1], maximum))
	})

	t.Run("a LOCAL session", func(t *testing.T) {
		m, maximum := asMuchAsAllowed(t, gen.PlatformLOCAL)
		if agent != 0 { // unless -run left the agent's out
			require.Equal(t, agent, maximum)
		}
		tooLong(t, m, p[1], maximumFor(p[1], maximum))
	})

	t.Run("an add past a provider's maximum", func(t *testing.T) {
		m, maximum := asMuchAsAllowed(t, gen.PlatformCLAUDE)
		i := slices.IndexFunc(catalog, func(c gen.Provider) bool { return c.MaxGrantSeconds < maximum })
		if i < 0 {
			t.Skip("no provider in the catalog has a lower maximum than the session")
		}
		tooLong(t, m, catalog[i].ID, catalog[i].MaxGrantSeconds)
	})
}
