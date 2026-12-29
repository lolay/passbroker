// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// short is a grant that ends within a case.
const short = 2 * time.Second

// lifecycle is every transition of the diagram in specs/session-v1.md "Model".
// Those an organization causes are in refusals.
func (s *suite) lifecycle(t *testing.T) {
	p := s.target.Providers

	t.Run("PENDING to ACTIVE", func(t *testing.T) {
		m := s.started(t, nil)
		oauthError(t, m.poll(t), http.StatusBadRequest, gen.OAuthErrorErrorAuthorizationPending)
		s.approve(t, m.code(), Approval{})
		got := m.redeem(t)
		require.Equal(t, []string{p[0] + " GRANTED", p[1] + " GRANTED"}, outcomes(got.Results))
		require.NotNil(t, got.RefreshToken)

		session := m.getSession(t)
		require.Equal(t, gen.SessionStateACTIVE, session.State)
		require.Equal(t, m.start.SessionName, session.Name)
		require.Equal(t, m.start.SessionID, session.ID)
		require.NotNil(t, session.Approver)
		require.NotNil(t, session.Organization)
		require.Equal(t, s.target.Organization, session.Organization.Slug)
		require.Subset(t, session.Requestable, p[:])
		for _, provider := range p[:2] {
			g := grantOf(t, session, provider)
			require.Equal(t, gen.GrantStateGRANTED, g.State)
			require.Equal(t, gen.GrantOriginASKED, g.Origin)
			require.WithinDuration(t, s.now(t).Add(time.Duration(s.config.DefaultGrantSeconds)*time.Second), g.ExpiresAt, time.Minute)
		}
	})

	t.Run("the person unticks one and adds one", func(t *testing.T) {
		m := s.started(t, nil)
		s.approve(t, m.code(), Approval{Providers: []string{p[0]}, Added: []string{p[2]}})
		got := m.redeem(t)
		require.Equal(t, []string{p[0] + " GRANTED", p[1] + " DECLINED REMOVED_BY_PERSON", p[2] + " ADDED"}, outcomes(got.Results))
		require.Equal(t, gen.GrantOriginADDEDBYPERSON, grantOf(t, got.Session, p[2]).Origin)
	})

	denied := func(t *testing.T, m *machine) gen.OAuthError {
		t.Helper()
		e := oauthError(t, m.poll(t), http.StatusBadRequest, gen.OAuthErrorErrorAccessDenied)
		require.NotNil(t, e.Results)
		require.Nil(t, e.Organization)
		return e
	}
	removed := []string{p[0] + " DECLINED REMOVED_BY_PERSON", p[1] + " DECLINED REMOVED_BY_PERSON"}

	t.Run("PENDING to DENIED by a deny", func(t *testing.T) {
		m := s.started(t, nil)
		s.deny(t, m.code())
		e := denied(t, m)
		require.Equal(t, removed, outcomes(*e.Results))
		require.Nil(t, e.EndReason)
	})

	t.Run("PENDING to DENIED with nothing approved", func(t *testing.T) {
		m := s.started(t, nil)
		s.approve(t, m.code(), Approval{Providers: []string{}})
		require.Equal(t, removed, outcomes(*denied(t, m).Results))
	})

	t.Run("PENDING to DENIED by a wrong number", func(t *testing.T) {
		m := s.started(t, map[string]string{"login_hint": s.target.Account})
		require.Regexp(t, `^[1-9][0-9]$`, m.start.Number)
		wrong := "10"
		if m.start.Number == wrong {
			wrong = "11"
		}
		s.approve(t, m.code(), Approval{Number: wrong})
		e := denied(t, m)
		require.NotNil(t, e.EndReason)
		require.Equal(t, gen.EndReasonNUMBERMISMATCH, *e.EndReason)
		require.Equal(t, problemBase+"number-mismatch", *e.HelpURL)
	})

	t.Run("the right number", func(t *testing.T) {
		m := s.started(t, map[string]string{"login_hint": s.target.Account})
		s.approve(t, m.code(), Approval{Number: m.start.Number})
		require.Equal(t, gen.SessionStateACTIVE, m.redeem(t).Session.State)
	})

	t.Run("PENDING to ENDED by a sample", func(t *testing.T) {
		m := s.started(t, map[string]string{"sample": "true", "providers": ""})
		s.approve(t, m.code(), Approval{})
		got := m.redeem(t)
		require.Equal(t, gen.SessionStateENDED, got.Session.State)
		require.True(t, got.Session.Sample)
		require.Empty(t, got.Session.Grants)
		require.Empty(t, got.Results)
		require.Nil(t, got.RefreshToken)
		problem(t, m.call(t, http.MethodGet, sessionPath, ""), http.StatusForbidden, gen.ProblemTypeSessionOver)
	})

	t.Run("PENDING to ENDED by the CLI cancelling", func(t *testing.T) {
		m := s.started(t, nil)
		form := url.Values{"token": {m.start.DeviceCode}, "token_type_hint": {"device_code"}, "client_id": {clientID}}
		for range 2 { // a code already revoked is a success too
			require.Equal(t, http.StatusOK, m.post(t, s.endpoints.RevocationEndpoint, form).status)
		}
		oauthError(t, m.poll(t), http.StatusBadRequest, gen.OAuthErrorErrorExpiredToken)
	})

	t.Run("PENDING to EXPIRED", func(t *testing.T) {
		life := time.Duration(s.config.AskSeconds+1) * time.Second
		s.needs(t, life)
		m := s.started(t, nil)
		s.wait(t, life)
		oauthError(t, m.poll(t), http.StatusBadRequest, gen.OAuthErrorErrorExpiredToken)
	})

	t.Run("ACTIVE to ACTIVE by add and extend", func(t *testing.T) {
		m := s.active(t, p[0])
		add := m.ask(t, gen.AskKindADD, p[1])
		require.Equal(t, gen.AskStatePENDING, add.State)
		require.Regexp(t, `^[1-9][0-9]$`, add.Number)
		require.Nil(t, add.UserCode)
		s.approve(t, byID(add), Approval{})
		settled := m.getAsk(t, add)
		require.Equal(t, gen.AskStateAPPROVED, settled.State)
		require.Equal(t, []string{p[1] + " GRANTED"}, outcomes(settled.Results))

		before := grantOf(t, m.getSession(t), p[0]).ExpiresAt
		r := m.createAsk(t, "extend", askBody(gen.AskKindEXTEND, 7200, p[0]))
		extend := read[gen.AskEnvelope](t, r, http.StatusCreated).Data
		s.approve(t, byID(extend), Approval{})
		session := m.getSession(t)
		require.Equal(t, gen.SessionStateACTIVE, session.State)
		require.True(t, grantOf(t, session, p[0]).ExpiresAt.After(before))
		require.Equal(t, gen.GrantStateGRANTED, grantOf(t, session, p[1]).State)
	})

	t.Run("a revoked grant leaves the session ACTIVE", func(t *testing.T) {
		m := s.active(t, p[0])
		s.revokeGrant(t, m, p[0])
		session := m.getSession(t)
		require.Equal(t, gen.SessionStateACTIVE, session.State)
		require.Equal(t, gen.GrantStateREVOKED, grantOf(t, session, p[0]).State)
		require.Nil(t, grantOf(t, session, p[0]).RevokedReason)

		back := m.ask(t, gen.AskKindADD, p[0])
		s.approve(t, byID(back), Approval{})
		require.Equal(t, gen.GrantStateGRANTED, grantOf(t, m.getSession(t), p[0]).State)
	})

	t.Run("ACTIVE to ENDED with the last grant", func(t *testing.T) {
		m := s.started(t, map[string]string{"providers": p[0], "grant_seconds": "2"})
		s.approve(t, m.code(), Approval{})
		m.redeem(t)
		s.wait(t, short+time.Second)
		session := m.getSession(t)
		require.Equal(t, gen.SessionStateENDED, session.State)
		require.Equal(t, gen.GrantStateLAPSED, grantOf(t, session, p[0]).State)
		require.NotNil(t, session.EndedAt)
		oauthError(t, m.renew(t), http.StatusBadRequest, gen.OAuthErrorErrorInvalidGrant)
	})

	t.Run("ACTIVE to REVOKED by the person", func(t *testing.T) {
		m := s.active(t)
		s.revokeSession(t, m)
		session := m.getSession(t)
		require.Equal(t, gen.SessionStateREVOKED, session.State)
		require.Nil(t, session.RevokedReason)
		require.Equal(t, gen.GrantStateREVOKED, grantOf(t, session, p[0]).State)
		e := oauthError(t, m.renew(t), http.StatusBadRequest, gen.OAuthErrorErrorInvalidGrant)
		require.Nil(t, e.EndReason)
		require.Equal(t, gen.SessionStateREVOKED, m.getSession(t).State, "over is over")
	})
}
