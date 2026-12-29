// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

const problems = "https://api.passbroker.io/problems/"

var orgRefusals = map[gen.RefusalReason]string{
	gen.RefusalReasonORGSUSPENDED:    "org-suspended",
	gen.RefusalReasonORGPAUSED:       "org-paused",
	gen.RefusalReasonMEMBERSUSPENDED: "member-suspended",
}

// refuse=ORG_SUSPENDED and the rest: a start ends when it binds, never before.
func TestRefusal_StartEndsAtBinding(t *testing.T) {
	t.Parallel()
	for reason, slug := range orgRefusals {
		t.Run(slug, func(t *testing.T) {
			t.Parallel()
			s := newServer(t, fakebroker.Options{Refusals: []fakebroker.Refusal{{Reason: reason}}})
			m := newMachine(t, s)
			m.start(map[string]string{"providers": "gcp", "organization": "acme"})
			require.Nil(t, m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorAuthorizationPending).Organization)

			ask, err := s.EnterCode(m.device.UserCode, "alex")
			require.NoError(t, err)
			require.Equal(t, gen.AskStateDENIED, ask.State)
			require.Equal(t, gen.EndReason(reason), *ask.EndReason)
			require.Equal(t, problems+slug, *ask.HelpURL)
			require.Equal(t, gen.SessionStateDENIED, s.Sessions()[0].Session.State)

			got := m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorAccessDenied)
			require.Equal(t, gen.EndReason(reason), *got.EndReason)
			require.Equal(t, problems+slug, *got.HelpURL)
			require.Equal(t, gen.Organization{Slug: "acme", Name: "Acme"}, *got.Organization)
			require.Equal(t, []gen.Result{{Provider: "gcp", Result: gen.ResultOutcomeDECLINED}}, *got.Results)
		})
	}
}

// Someone outside a refused organization can't learn of it by naming it.
func TestRefusal_OnlyMembersLearnOfIt(t *testing.T) {
	t.Parallel()
	for reason := range orgRefusals {
		s := newServer(t, fakebroker.Options{Refusals: []fakebroker.Refusal{{Reason: reason, Organization: "globex"}}})
		m := newMachine(t, s)
		m.start(map[string]string{"providers": "gcp", "organization": "globex", "login_hint": "alex"})
		_, err := s.EnterCode(m.device.UserCode, "alex")
		require.ErrorIs(t, err, fakebroker.ErrWrongPerson)
		_, err = s.Approve(m.device.UserCode, fakebroker.Approval{Account: "alex"})
		require.ErrorIs(t, err, fakebroker.ErrWrongPerson)
		m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorAuthorizationPending)
		s.clock.Advance(5 * time.Minute)
		got := m.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorExpiredToken)
		require.Nil(t, got.Organization)
		require.Nil(t, got.EndReason)
	}
}

func TestRefusal_AskFailsUpFront(t *testing.T) {
	t.Parallel()
	const add = `{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`

	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	open := m.ask(add)
	require.NoError(t, s.Refuse(fakebroker.Refusal{Reason: gen.RefusalReasonORGSUSPENDED, Organization: "globex"}))
	require.Equal(t, gen.AskStatePENDING, s.Sessions()[0].Asks[1].State)
	require.NoError(t, s.Refuse(fakebroker.Refusal{Reason: gen.RefusalReasonORGSUSPENDED, Organization: "acme"}))
	settled := s.Sessions()[0].Asks[1]
	require.Equal(t, open.ID, settled.ID)
	require.Equal(t, gen.AskStateDENIED, settled.State)
	require.Equal(t, gen.EndReasonORGSUSPENDED, *settled.EndReason)

	m.createAsk("k", add).problem(http.StatusForbidden, gen.ProblemTypeOrgSuspended)
	require.Equal(t, gen.SessionStateACTIVE, m.session().State, "a suspension stops asks, not the session")
	require.Equal(t, http.StatusOK, m.mint("gcp").status)
	s.LiftRefusals()
	require.Equal(t, http.StatusCreated, m.createAsk("k", add).status)
}

func TestRefusal_PauseAndSuspendRevoke(t *testing.T) {
	t.Parallel()
	for _, reason := range []gen.RefusalReason{gen.RefusalReasonORGPAUSED, gen.RefusalReasonMEMBERSUSPENDED} {
		t.Run(string(reason), func(t *testing.T) {
			t.Parallel()
			help := problems + orgRefusals[reason]
			s := newServer(t, fakebroker.Options{})
			m := started(t, s, "gcp github")
			require.NoError(t, s.RevokeGrant("brave-otter", "github"))
			m.ask(`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`)
			require.NoError(t, s.Refuse(fakebroker.Refusal{Reason: reason}))

			got := m.session()
			require.Equal(t, gen.SessionStateREVOKED, got.State)
			require.Equal(t, gen.SessionRevokeReason(reason), *got.RevokedReason)
			require.Equal(t, help, *got.HelpURL)
			require.Equal(t, reason, *grantOf(t, got, "gcp").RevokedReason)
			require.Equal(t, help, *grantOf(t, got, "gcp").HelpURL)
			require.Nil(t, grantOf(t, got, "github").RevokedReason, "the person had revoked that one")
			require.Equal(t, gen.EndReason(reason), *s.Sessions()[0].Asks[1].EndReason)

			over := m.mint("gcp").problem(http.StatusForbidden, gen.ProblemTypeSessionOver)
			require.Equal(t, reason, *over.RevokedReason)
			require.Equal(t, help, *over.HelpURL)

			s.clock.Advance(10 * time.Minute)
			gone := m.renew().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorInvalidGrant)
			require.Equal(t, gen.EndReason(reason), *gone.EndReason)
			require.Equal(t, help, *gone.HelpURL)
			require.Nil(t, gone.Organization)

			s.LiftRefusals()
			require.Equal(t, gen.SessionStateREVOKED, s.Sessions()[0].Session.State, "what it revoked stays revoked")
		})
	}
}

// pause=github.
func TestPause_OneProvider(t *testing.T) {
	t.Parallel()
	pause := fakebroker.Refusal{Reason: gen.RefusalReasonPAUSEDBYORG, Provider: "github"}
	paused, help := gen.ResultReasonPAUSEDBYORG, problems+"provider-paused"
	declined := gen.Result{Provider: "github", Result: gen.ResultOutcomeDECLINED, Reason: &paused, HelpURL: &help}
	s := newServer(t, fakebroker.Options{Refusals: []fakebroker.Refusal{pause}})

	alone := newMachine(t, s)
	alone.start(map[string]string{"providers": "github"})
	_, err := s.EnterCode(alone.device.UserCode, "")
	require.NoError(t, err)
	got := alone.poll().oauthError(http.StatusBadRequest, gen.OAuthErrorErrorAccessDenied)
	require.Equal(t, []gen.Result{declined}, *got.Results)
	require.Nil(t, got.EndReason, "it is the provider that was refused, not the ask")
	require.Nil(t, got.Organization)

	mixed := newMachine(t, s)
	mixed.start(map[string]string{"providers": "gcp github"})
	_, err = s.Approve(mixed.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)
	first := mixed.redeem()
	require.Equal(t, declined, first.Results[1])
	require.NotContains(t, first.Session.Requestable, "github")

	for _, kind := range []string{"ADD", "EXTEND"} {
		mixed.createAsk("k", `{"kind":"`+kind+`","providers":[{"provider":"github","grantSeconds":60}]}`).
			problem(http.StatusForbidden, gen.ProblemTypeProviderPaused)
	}
	ask := mixed.ask(`{"kind":"ADD","providers":[{"provider":"github","grantSeconds":60},{"provider":"aws","grantSeconds":60}]}`)
	settled, err := s.Approve(ask.ID.String(), fakebroker.Approval{})
	require.NoError(t, err)
	require.Equal(t, declined, settled.Results[0])
	require.Equal(t, gen.ResultOutcomeGRANTED, settled.Results[1].Result)

	// Pausing one that is granted revokes that grant and no more.
	require.NoError(t, s.Refuse(fakebroker.Refusal{Reason: gen.RefusalReasonPAUSEDBYORG, Provider: "gcp"}))
	now := mixed.session()
	require.Equal(t, gen.SessionStateACTIVE, now.State)
	require.Equal(t, gen.RefusalReasonPAUSEDBYORG, *grantOf(t, now, "gcp").RevokedReason)
	require.Equal(t, help, *grantOf(t, now, "gcp").HelpURL)
	refused := mixed.mint("gcp").problem(http.StatusForbidden, gen.ProblemTypeGrantNotActive)
	require.Equal(t, gen.RefusalReasonPAUSEDBYORG, *refused.RevokedReason)
	require.Equal(t, help, *refused.HelpURL)
	s.LiftRefusals()
	require.Contains(t, mixed.session().Requestable, "github")
}

func TestPause_EndsAnOpenAskItDooms(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	m.ask(`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`)
	require.NoError(t, s.Refuse(fakebroker.Refusal{Reason: gen.RefusalReasonPAUSEDBYORG, Provider: "aws"}))
	ask := s.Sessions()[0].Asks[1]
	require.Equal(t, gen.AskStateDENIED, ask.State)
	require.Equal(t, gen.ResultReasonPAUSEDBYORG, *ask.Results[0].Reason)
	require.Nil(t, ask.EndReason)
}

func TestRefuse_Invalid(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]fakebroker.Refusal{
		"no reason":               {},
		"unknown organization":    {Reason: gen.RefusalReasonORGPAUSED, Organization: "x"},
		"unknown account":         {Reason: gen.RefusalReasonMEMBERSUSPENDED, Account: "x"},
		"account of a pause":      {Reason: gen.RefusalReasonORGPAUSED, Account: "alex"},
		"pause of nothing":        {Reason: gen.RefusalReasonPAUSEDBYORG},
		"suspend of a provider":   {Reason: gen.RefusalReasonORGPAUSED, Provider: "gcp"},
		"pause of an unknown one": {Reason: gen.RefusalReasonPAUSEDBYORG, Provider: "gpc"},
	} {
		_, err := fakebroker.New(fakebroker.Options{Refusals: []fakebroker.Refusal{r}})
		require.ErrorIs(t, err, fakebroker.ErrInvalid, name)
	}
}

// An org pause or a member suspend revokes the session, and a new ask on it is
// still told the refusal, not only that the session is over.
func TestRefusal_AskOnARevokedSessionNamesTheRefusal(t *testing.T) {
	t.Parallel()
	const add = `{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`

	for _, reason := range []gen.RefusalReason{gen.RefusalReasonORGPAUSED, gen.RefusalReasonMEMBERSUSPENDED} {
		t.Run(orgRefusals[reason], func(t *testing.T) {
			t.Parallel()
			s := newServer(t, fakebroker.Options{})
			m := started(t, s, "gcp")
			require.NoError(t, s.Refuse(fakebroker.Refusal{Reason: reason}))

			m.createAsk("k1", add).problem(http.StatusForbidden, gen.ProblemType(problems+orgRefusals[reason]))
			m.mint("gcp").problem(http.StatusForbidden, gen.ProblemType(problems+"session-over"))

			// Lifted, the session is still revoked.
			s.LiftRefusals()
			m.createAsk("k2", add).problem(http.StatusForbidden, gen.ProblemType(problems+"session-over"))
		})
	}
}

// A session the person revoked stays session-over, whatever the organization
// refuses afterwards.
func TestRefusal_PersonRevokedSessionStaysSessionOver(t *testing.T) {
	t.Parallel()
	const add = `{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`

	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	require.NoError(t, s.RevokeSession(s.Sessions()[0].Session.Name, fakebroker.Revocation{From: gen.SessionRevokedEventRevokedFromPHONE}))
	require.NoError(t, s.Refuse(fakebroker.Refusal{Reason: gen.RefusalReasonORGPAUSED}))

	m.createAsk("k1", add).problem(http.StatusForbidden, gen.ProblemType(problems+"session-over"))
}
