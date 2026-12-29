// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// asks is operations 5 to 7: one open ask, its idempotency key, the long poll
// and cancel.
func (s *suite) asks(t *testing.T) {
	p := s.target.Providers

	t.Run("one open ask", func(t *testing.T) {
		m := s.active(t, p[0])
		open := m.ask(t, gen.AskKindADD, p[1])
		got := problem(t, m.createAsk(t, "second", askBody(gen.AskKindADD, 60, p[2])), http.StatusConflict, gen.ProblemTypeAskPending)
		require.NotNil(t, got.AskID)
		require.Equal(t, open.ID, *got.AskID)
		require.Equal(t, open.Number, *got.Number)

		s.deny(t, byID(open))
		settled := m.getAsk(t, open)
		require.Equal(t, gen.AskStateDENIED, settled.State)
		require.Equal(t, []string{p[1] + " DECLINED REMOVED_BY_PERSON"}, outcomes(settled.Results))
		require.Equal(t, gen.AskStatePENDING, m.ask(t, gen.AskKindADD, p[2]).State)
	})

	t.Run("an idempotency key", func(t *testing.T) {
		m := s.active(t, p[0])
		body := askBody(gen.AskKindADD, 60, p[1])
		first := m.createAsk(t, "one", body)
		made := read[gen.AskEnvelope](t, first, http.StatusCreated).Data
		require.Equal(t, asksPath+"/"+made.ID.String(), first.header.Get("Location"))

		replay := m.createAsk(t, "one", body)
		require.Equal(t, http.StatusSeeOther, replay.status)
		require.Equal(t, first.header.Get("Location"), replay.header.Get("Location"))
		problem(t, m.createAsk(t, "one", askBody(gen.AskKindADD, 90, p[1])), http.StatusUnprocessableEntity, gen.ProblemTypeIdempotencyKeyReused)
		problem(t, m.call(t, http.MethodPost, asksPath, body), http.StatusBadRequest, gen.ProblemTypeIdempotencyKeyMalformed)
	})

	t.Run("cancel", func(t *testing.T) {
		m := s.active(t, p[0])
		open := m.ask(t, gen.AskKindADD, p[1])
		for range 2 { // a settled ask stays as it is
			r := m.call(t, http.MethodPost, asksPath+"/"+open.ID.String()+":cancel", "")
			require.Equal(t, gen.AskStateCANCELLED, read[gen.AskEnvelope](t, r, http.StatusOK).Data.State)
		}
		require.Equal(t, gen.AskStatePENDING, m.ask(t, gen.AskKindADD, p[1]).State)
		problem(t, m.call(t, http.MethodGet, asksPath+"/"+uuid.NewString(), ""), http.StatusNotFound, gen.ProblemTypeAboutBlank)
	})

	t.Run("the long poll", func(t *testing.T) {
		m := s.active(t, p[0])
		open := m.ask(t, gen.AskKindADD, p[1])
		poll := asksPath + "/" + open.ID.String() + "?waitSeconds="

		// Unanswered, it gives up after the wait and says so.
		require.Equal(t, gen.AskStatePENDING, s.longPoll(t, m, poll+"1", func() {}, time.Second).State)
		// Answered, it says so at once, long before the wait ends.
		settled := s.longPoll(t, m, poll+itoa(s.config.MaxWaitSeconds), func() { s.approve(t, byID(open), Approval{}) }, 0)
		require.Equal(t, gen.AskStateAPPROVED, settled.State)

		tooLong := poll + itoa(s.config.MaxWaitSeconds+1)
		problem(t, m.call(t, http.MethodGet, tooLong, ""), http.StatusUnprocessableEntity, gen.ProblemTypeValidationError)
	})

	t.Run("an ask expires", func(t *testing.T) {
		life := time.Duration(s.config.AskSeconds+1) * time.Second
		s.needs(t, life)
		m := s.active(t, p[0])
		open := m.ask(t, gen.AskKindADD, p[1])
		s.wait(t, life)
		settled := m.getAsk(t, open)
		require.Equal(t, gen.AskStateEXPIRED, settled.State)
		require.Equal(t, []string{p[1] + " DECLINED"}, outcomes(settled.Results))
		require.Equal(t, gen.SessionStateACTIVE, m.getSession(t).State)
	})
}

// longPoll asks for an ask with a wait, does meanwhile, and returns the answer.
// With a Clock and a step, time is moved until the answer comes.
func (s *suite) longPoll(t *testing.T, m *machine, path string, meanwhile func(), step time.Duration) gen.Ask {
	t.Helper()
	req := m.authorized(t, http.MethodGet, path, "")
	type answer struct {
		err   error
		reply reply
	}
	answered := make(chan answer, 1)
	go func() {
		resp, err := s.client().Do(req)
		if err != nil {
			answered <- answer{err: err}
			return
		}
		body, err := io.ReadAll(resp.Body)
		answered <- answer{
			reply: reply{status: resp.StatusCode, header: resp.Header, body: body},
			err:   errors.Join(err, resp.Body.Close()),
		}
	}()
	meanwhile()

	var tick <-chan time.Time
	if s.target.Clock != nil && step > 0 {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		tick = ticker.C
	}
	limit := time.After(streamWait)
	for {
		select {
		case got := <-answered:
			require.NoError(t, got.err)
			m.keepNonce(got.reply.header)
			s.checkHeaders(t, got.reply.header)
			s.contract.check(t, req, &got.reply)
			return read[gen.AskEnvelope](t, &got.reply, http.StatusOK).Data
		case <-tick:
			s.wait(t, step)
		case <-limit:
			require.Fail(t, "the long poll didn't answer")
		}
	}
}

// mint is operation 8, inside a grant and after it.
func (s *suite) mint(t *testing.T) {
	p := s.target.Providers

	t.Run("a live grant", func(t *testing.T) {
		m := s.active(t)
		for _, provider := range p[:2] {
			read[gen.MintedTokenEnvelope](t, m.mint(t, provider), http.StatusOK)
		}
		got := problem(t, m.mint(t, p[2]), http.StatusForbidden, gen.ProblemTypeGrantNotActive)
		require.Equal(t, p[2], *got.Provider)
		problem(t, m.mint(t, "gpc"), http.StatusUnprocessableEntity, gen.ProblemTypeProviderUnknown)
	})

	t.Run("after a grant is revoked", func(t *testing.T) {
		m := s.active(t)
		require.Equal(t, http.StatusOK, m.mint(t, p[0]).status)
		s.revokeGrant(t, m, p[0])
		got := problem(t, m.mint(t, p[0]), http.StatusForbidden, gen.ProblemTypeGrantNotActive)
		require.Nil(t, got.RevokedReason)
		require.Equal(t, http.StatusOK, m.mint(t, p[1]).status)
	})

	t.Run("after the session is revoked", func(t *testing.T) {
		m := s.active(t)
		require.Equal(t, http.StatusOK, m.mint(t, p[0]).status)
		s.revokeSession(t, m)
		got := problem(t, m.mint(t, p[0]), http.StatusForbidden, gen.ProblemTypeSessionOver)
		require.Nil(t, got.RevokedReason)
	})

	t.Run("the provider refuses", func(t *testing.T) {
		m := s.active(t)
		require.NoError(t, s.target.Person.RefuseMints(t.Context(), p[0]))
		t.Cleanup(func() { s.undo(t, "AllowMints", s.target.Person.AllowMints, p[0]) })
		got := problem(t, m.mint(t, p[0]), http.StatusBadGateway, gen.ProblemTypeProviderRefused)
		require.Equal(t, p[0], *got.Provider)
		require.NotEmpty(t, got.Detail, "the provider's own error")
		require.Equal(t, gen.GrantStateGRANTED, grantOf(t, m.getSession(t), p[0]).State)
		s.undo(t, "AllowMints", s.target.Person.AllowMints, p[0])
		require.Equal(t, http.StatusOK, m.mint(t, p[0]).status)
	})
}

// end is operation 9, which works however often and however late it is called.
func (s *suite) end(t *testing.T) {
	p := s.target.Providers
	ended := func(t *testing.T, r *reply, state gen.SessionState) gen.Session {
		t.Helper()
		got := read[gen.SessionEnvelope](t, r, http.StatusOK).Data
		require.Equal(t, state, got.State)
		return got
	}

	t.Run("twice", func(t *testing.T) {
		m := s.active(t)
		first := ended(t, m.end(t), gen.SessionStateENDED)
		for _, provider := range p[:2] {
			require.Equal(t, gen.GrantStateREVOKED, grantOf(t, first, provider).State)
		}
		require.Equal(t, first.EndedAt, ended(t, m.end(t), gen.SessionStateENDED).EndedAt)
		require.Equal(t, gen.SessionStateENDED, m.getSession(t).State)
		problem(t, m.mint(t, p[0]), http.StatusForbidden, gen.ProblemTypeSessionOver)
		oauthError(t, m.renew(t), http.StatusBadRequest, gen.OAuthErrorErrorInvalidGrant)
	})

	t.Run("after a revoke", func(t *testing.T) {
		m := s.active(t)
		s.revokeSession(t, m)
		ended(t, m.end(t), gen.SessionStateREVOKED)
	})

	t.Run("with an expired access token", func(t *testing.T) {
		life := time.Duration(s.config.AccessTokenSeconds+1) * time.Second
		s.needs(t, life)
		m := s.active(t)
		s.wait(t, life)
		problem(t, m.call(t, http.MethodGet, sessionPath, ""), http.StatusUnauthorized, gen.ProblemTypeAboutBlank)
		ended(t, m.end(t), gen.SessionStateENDED)
	})
}

// confirmCleared is operation 11: the machine saying it let go.
func (s *suite) confirmCleared(t *testing.T) {
	p := s.target.Providers

	t.Run("nothing to confirm yet", func(t *testing.T) {
		m := s.active(t)
		for _, providers := range [][]string{{p[0]}, {}} {
			got := problem(t, m.confirm(t, providers...), http.StatusConflict, gen.ProblemTypeGrantNotRevoked)
			require.NotNil(t, got.Provider)
		}
		require.Nil(t, grantOf(t, m.getSession(t), p[0]).ClearedAt)
	})

	t.Run("after a grant is revoked", func(t *testing.T) {
		m := s.active(t)
		s.revokeGrant(t, m, p[0])
		first := read[gen.SessionEnvelope](t, m.confirm(t, p[0]), http.StatusOK).Data
		require.NotNil(t, grantOf(t, first, p[0]).ClearedAt)
		require.Nil(t, grantOf(t, first, p[1]).ClearedAt)
		require.Nil(t, first.ClearedAt)
		s.wait(t, time.Second)
		again := read[gen.SessionEnvelope](t, m.confirm(t, p[0]), http.StatusOK).Data
		require.Equal(t, grantOf(t, first, p[0]).ClearedAt, grantOf(t, again, p[0]).ClearedAt)
	})

	t.Run("after the session is revoked", func(t *testing.T) {
		m := s.active(t)
		s.revokeSession(t, m)
		got := read[gen.SessionEnvelope](t, m.confirm(t), http.StatusOK).Data
		require.NotNil(t, got.ClearedAt)
		for _, provider := range p[:2] {
			require.NotNil(t, grantOf(t, got, provider).ClearedAt)
		}
		problem(t, m.confirm(t, "gpc"), http.StatusUnprocessableEntity, gen.ProblemTypeProviderUnknown)
	})
}
