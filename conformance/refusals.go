package conformance

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// refusal is one of an organization's reasons to refuse everything.
type refusal struct {
	cause, undo func(context.Context) error
	reason      gen.EndReason
	problem     gen.ProblemType
	revokes     bool
}

func (s *suite) orgRefusals() map[string]refusal {
	p := s.target.Person
	return map[string]refusal{
		"a suspended organization": {
			cause: p.SuspendOrganization, undo: p.RestoreOrganization,
			reason: gen.EndReasonORGSUSPENDED, problem: gen.ProblemTypeOrgSuspended,
		},
		"an organization that paused everything": {
			cause: p.PauseEverything, undo: p.ResumeEverything,
			reason: gen.EndReasonORGPAUSED, problem: gen.ProblemTypeOrgPaused, revokes: true,
		},
		"a suspended member": {
			cause: p.SuspendMember, undo: p.RestoreMember,
			reason: gen.EndReasonMEMBERSUSPENDED, problem: gen.ProblemTypeMemberSuspended, revokes: true,
		},
	}
}

// undo takes back what a case did to the person or their organization. It runs
// after a failed case too, so it can't use the test's own context.
func (s *suite) undo(t *testing.T, name string, undo func(context.Context, string) error, provider string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	require.NoError(t, undo(ctx, provider), "Person.%s", name)
}

// cause does something to the organization, and undoes it when the case ends.
func (s *suite) cause(t *testing.T, r refusal) {
	t.Helper()
	require.NoError(t, r.cause(t.Context()))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		require.NoError(t, r.undo(ctx))
	})
}

// refusals is "Refusals": each ends a START where it binds, fails an ask up
// front, and where it takes access away says why on every path the CLI reads.
func (s *suite) refusals(t *testing.T) {
	for name, r := range s.orgRefusals() {
		t.Run(name, func(t *testing.T) { s.orgRefusal(t, r) })
	}
	t.Run("a paused provider", s.pausedProvider)
}

func (s *suite) orgRefusal(t *testing.T, r refusal) {
	p := s.target.Providers
	help := string(r.problem)
	live := s.active(t, p[0])
	events := live.watch(t, "")
	events.snapshot(t)
	s.cause(t, r)

	t.Run("a START ends when it binds", func(t *testing.T) {
		m := s.started(t, nil)
		// The answer to the machine is the same as ever until someone enters the code.
		oauthError(t, m.poll(t), http.StatusBadRequest, gen.OAuthErrorErrorAuthorizationPending)
		s.approve(t, m.code(), Approval{})
		e := oauthError(t, m.poll(t), http.StatusBadRequest, gen.OAuthErrorErrorAccessDenied)
		require.NotNil(t, e.EndReason)
		require.Equal(t, r.reason, *e.EndReason)
		require.Equal(t, help, *e.HelpURL)
		require.NotNil(t, e.Organization)
		require.Equal(t, s.target.Organization, e.Organization.Slug)
		require.Equal(t, []string{p[0] + " DECLINED", p[1] + " DECLINED"}, outcomes(*e.Results))
	})

	t.Run("an ask fails up front", func(t *testing.T) {
		got := live.createAsk(t, "refused", askBody(gen.AskKindADD, 60, p[1]))
		require.Equal(t, http.StatusForbidden, got.status, "%s", got.body)
		if !r.revokes {
			problem(t, got, http.StatusForbidden, r.problem)
			return
		}
		// A session the refusal revoked may say so either way: the refusal's own
		// problem, or session-over with why.
		body := read[gen.Problem](t, got, http.StatusForbidden)
		if body.Type == r.problem {
			return
		}
		over := problem(t, got, http.StatusForbidden, gen.ProblemTypeSessionOver)
		require.NotNil(t, over.RevokedReason)
		require.Equal(t, string(r.reason), string(*over.RevokedReason))
		require.Equal(t, help, *over.HelpURL)
	})

	if !r.revokes {
		t.Run("the session stays", func(t *testing.T) {
			require.Equal(t, gen.SessionStateACTIVE, live.getSession(t).State)
			require.Equal(t, http.StatusOK, live.mint(t, p[0]).status)
		})
		return
	}

	t.Run("revoked says why", func(t *testing.T) {
		e := until[gen.SessionRevokedEvent](t, events, "revoked")
		require.NotNil(t, e.Reason)
		require.Equal(t, string(r.reason), string(*e.Reason))
		require.Equal(t, help, *e.HelpURL)
		require.Nil(t, e.RevokedBy)
		require.Nil(t, e.RevokedFrom)
	})

	t.Run("so does everything else", func(t *testing.T) {
		session := live.getSession(t)
		require.Equal(t, gen.SessionStateREVOKED, session.State)
		require.NotNil(t, session.RevokedReason)
		require.Equal(t, string(r.reason), string(*session.RevokedReason))
		require.Equal(t, help, *session.HelpURL)
		g := grantOf(t, session, p[0])
		require.NotNil(t, g.RevokedReason)
		require.Equal(t, string(r.reason), string(*g.RevokedReason))
		require.Equal(t, help, *g.HelpURL)

		over := problem(t, live.mint(t, p[0]), http.StatusForbidden, gen.ProblemTypeSessionOver)
		require.NotNil(t, over.RevokedReason)
		require.Equal(t, help, *over.HelpURL)
		e := oauthError(t, live.renew(t), http.StatusBadRequest, gen.OAuthErrorErrorInvalidGrant)
		require.NotNil(t, e.EndReason)
		require.Equal(t, r.reason, *e.EndReason)
		require.Equal(t, help, *e.HelpURL)
		require.Nil(t, e.Organization)
	})
}

// pause pauses a provider until the case ends.
func (s *suite) pause(t *testing.T, provider string) {
	t.Helper()
	require.NoError(t, s.target.Person.PauseProvider(t.Context(), provider), "Person.PauseProvider")
	t.Cleanup(func() { s.undo(t, "ResumeProvider", s.target.Person.ResumeProvider, provider) })
}

func (s *suite) pausedProvider(t *testing.T) {
	p := s.target.Providers
	help := string(gen.ProblemTypeProviderPaused)

	t.Run("a mixed ask declines it", func(t *testing.T) {
		live := s.active(t, p[0])
		s.pause(t, p[1])
		declined := func(t *testing.T, results []gen.Result) {
			t.Helper()
			require.Equal(t, []string{p[0] + " GRANTED", p[1] + " DECLINED PAUSED_BY_ORG"}, outcomes(results))
			require.Equal(t, help, *results[1].HelpURL)
		}
		m := s.started(t, nil)
		s.approve(t, m.code(), Approval{})
		got := m.redeem(t)
		declined(t, got.Results)
		require.NotContains(t, got.Session.Requestable, p[1])

		open := live.ask(t, gen.AskKindADD, p[0], p[1])
		s.approve(t, byID(open), Approval{})
		declined(t, live.getAsk(t, open).Results)
	})

	t.Run("an ask for it alone fails", func(t *testing.T) {
		live := s.active(t, p[0])
		s.pause(t, p[1])
		for _, kind := range []gen.AskKind{gen.AskKindADD, gen.AskKindEXTEND} {
			r := live.createAsk(t, string(kind), askBody(kind, 60, p[1]))
			problem(t, r, http.StatusForbidden, gen.ProblemTypeProviderPaused)
		}
		// A START is refused when it binds.
		m := s.started(t, map[string]string{"providers": p[1]})
		s.approve(t, m.code(), Approval{})
		e := oauthError(t, m.poll(t), http.StatusBadRequest, gen.OAuthErrorErrorAccessDenied)
		require.Equal(t, []string{p[1] + " DECLINED PAUSED_BY_ORG"}, outcomes(*e.Results))
		require.Nil(t, e.EndReason)
	})

	t.Run("its grant is revoked, with why", func(t *testing.T) {
		m := s.active(t)
		events := m.watch(t, "")
		events.snapshot(t)
		s.pause(t, p[1])
		g := until[gen.GrantChangedEvent](t, events, "grant").Grant
		require.Equal(t, p[1], g.Provider)
		require.Equal(t, gen.GrantStateREVOKED, g.State)
		require.NotNil(t, g.RevokedReason)
		require.Equal(t, gen.RefusalReasonPAUSEDBYORG, *g.RevokedReason)

		session := m.getSession(t)
		require.Equal(t, gen.SessionStateACTIVE, session.State)
		require.Equal(t, help, *grantOf(t, session, p[1]).HelpURL)
		got := problem(t, m.mint(t, p[1]), http.StatusForbidden, gen.ProblemTypeGrantNotActive)
		require.NotNil(t, got.RevokedReason)
		require.Equal(t, gen.RefusalReasonPAUSEDBYORG, *got.RevokedReason)
		require.Equal(t, help, *got.HelpURL)
		require.Equal(t, http.StatusOK, m.mint(t, p[0]).status)
	})
}
