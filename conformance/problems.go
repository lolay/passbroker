// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// problems is one case for each slug in specs/session-v1.md "Errors", so the
// list is checked in one place. number-mismatch is a help page and no response's
// type: Lifecycle holds it to the helpUrl.
func (s *suite) problems(t *testing.T) {
	p := s.target.Providers

	// Each gets a session with the first provider granted.
	cases := map[string]struct {
		call   func(t *testing.T, m *machine) *reply
		status int
	}{
		"session-over": {status: 403, call: func(t *testing.T, m *machine) *reply {
			require.Equal(t, http.StatusOK, m.end(t).status)
			return m.mint(t, p[0])
		}},
		"grant-not-active": {status: 403, call: func(t *testing.T, m *machine) *reply {
			return m.mint(t, p[1])
		}},
		"ask-pending": {status: 409, call: func(t *testing.T, m *machine) *reply {
			m.ask(t, gen.AskKindADD, p[1])
			return m.createAsk(t, "second", askBody(gen.AskKindADD, 60, p[2]))
		}},
		"grant-not-revoked": {status: 409, call: func(t *testing.T, m *machine) *reply {
			return m.confirm(t, p[0])
		}},
		"provider-unknown": {status: 422, call: func(t *testing.T, m *machine) *reply {
			return m.createAsk(t, "unknown", askBody(gen.AskKindADD, 60, "gpc"))
		}},
		"grant-too-long": {status: 422, call: func(t *testing.T, m *machine) *reply {
			return m.createAsk(t, "long", askBody(gen.AskKindADD, longest+1, p[1]))
		}},
		"provider-refused": {status: 502, call: func(t *testing.T, m *machine) *reply {
			require.NoError(t, s.target.Person.RefuseMints(t.Context(), p[0]))
			t.Cleanup(func() { s.undo(t, "AllowMints", s.target.Person.AllowMints, p[0]) })
			return m.mint(t, p[0])
		}},
		"cli-too-old": {status: 400, call: func(t *testing.T, m *machine) *reply {
			return m.call(t, http.MethodGet, sessionPath, "", "User-Agent", "passbroker/0.0.1")
		}},
		"dpop-proof-invalid": {status: 401, call: func(t *testing.T, m *machine) *reply {
			thief := s.machine(t)
			thief.access, thief.nonce = m.access, m.nonce
			return thief.call(t, http.MethodGet, sessionPath, "")
		}},
		"idempotency-key-malformed": {status: 400, call: func(t *testing.T, m *machine) *reply {
			return m.call(t, http.MethodPost, asksPath, askBody(gen.AskKindADD, 60, p[1]))
		}},
		"idempotency-key-reused": {status: 422, call: func(t *testing.T, m *machine) *reply {
			require.Equal(t, http.StatusCreated, m.createAsk(t, "key", askBody(gen.AskKindADD, 60, p[1])).status)
			return m.createAsk(t, "key", askBody(gen.AskKindADD, 61, p[1]))
		}},
		"validation-error": {status: 422, call: func(t *testing.T, m *machine) *reply {
			return m.createAsk(t, "invalid", `{"kind":"ADD","providers":[],"surprise":1}`)
		}},
		"org-suspended": {status: 403, call: func(t *testing.T, m *machine) *reply {
			s.cause(t, s.orgRefusals()["a suspended organization"])
			return m.createAsk(t, "suspended", askBody(gen.AskKindADD, 60, p[1]))
		}},
		"org-paused": {status: 403, call: func(t *testing.T, m *machine) *reply {
			s.cause(t, s.orgRefusals()["an organization that paused everything"])
			return m.createAsk(t, "org-paused", askBody(gen.AskKindADD, 60, p[1]))
		}},
		"member-suspended": {status: 403, call: func(t *testing.T, m *machine) *reply {
			s.cause(t, s.orgRefusals()["a suspended member"])
			return m.createAsk(t, "member-suspended", askBody(gen.AskKindADD, 60, p[1]))
		}},
		"provider-paused": {status: 403, call: func(t *testing.T, m *machine) *reply {
			s.pause(t, p[1])
			return m.createAsk(t, "paused", askBody(gen.AskKindADD, 60, p[1]))
		}},
	}
	for slug, c := range cases {
		t.Run(slug, func(t *testing.T) {
			m := s.active(t, p[0])
			got := problem(t, c.call(t, m), c.status, gen.ProblemType(problemBase+slug))
			require.True(t, got.Type.Valid())
		})
	}

	// Operation 1 is an OAuth endpoint, so the slug is the error and the status
	// stays.
	t.Run("attestation-invalid", func(t *testing.T) {
		form := s.machine(t).startForm(t, map[string]string{"attestation": "not-a-token", "attestation_type": "claude"})
		r := s.send(t, s.request(t, http.MethodPost, s.endpoints.DeviceAuthorizationEndpoint,
			"application/x-www-form-urlencoded", form.Encode()))
		e := oauthError(t, r, http.StatusUnprocessableEntity, gen.OAuthErrorErrorAttestationInvalid)
		require.NotNil(t, e.ErrorDescription, "the check that failed")
	})
}
