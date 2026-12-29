// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

func scripted(t *testing.T, scenarios ...string) *server {
	t.Helper()
	return newServer(t, fakebroker.Options{Scenarios: scenarios})
}

// outcomes are each provider's result, with its reason.
func outcomes(results []gen.Result) []string {
	all := make([]string, 0, len(results))
	for _, r := range results {
		text := r.Provider + " " + string(r.Result)
		if r.Reason != nil {
			text += " " + string(*r.Reason)
		}
		all = append(all, text)
	}
	return all
}

// begin starts a machine's session and returns it.
func begin(t *testing.T, s *server, extra map[string]string) *machine {
	t.Helper()
	m := newMachine(t, s)
	m.start(extra)
	return m
}

func TestScenario_Contradictions(t *testing.T) {
	t.Parallel()
	for name, scenarios := range map[string][]string{
		"unknown":                {"sometimes"},
		"a value missing":        {"approve-after"},
		"an empty value":         {"refuse="},
		"a value not taken":      {"partial=2"},
		"not a duration":         {"approve-after=soon"},
		"a negative delay":       {"approve-after=-1s"},
		"a stream cut at once":   {"drop-stream=0s"},
		"a revoke at once":       {"revoke-after=0s"},
		"two answers":            {"deny", "approve-after=1s"},
		"manual and an answer":   {"manual", "partial"},
		"two streams":            {"no-stream", "drop-stream=30s"},
		"twice":                  {"revoke-after=1s", "revoke-after=2s"},
		"not a refusal":          {"refuse=ORG_GONE"},
		"a pause without a name": {"refuse=PAUSED_BY_ORG"},
		"pause of no provider":   {"pause=gpc"},
		"mint of no provider":    {"fail-mint=gpc"},
	} {
		_, err := fakebroker.New(fakebroker.Options{Scenarios: scenarios})
		require.Error(t, err, name)
	}
}

// Without being told, the fake approves nothing: an ask waits until it expires.
func TestScenario_ManualAndExpireWait(t *testing.T) {
	t.Parallel()
	for _, scenarios := range [][]string{nil, {"manual"}, {"expire"}} {
		s := scripted(t, scenarios...)
		m := begin(t, s, nil)
		s.clock.Advance(299 * time.Second)
		m.poll().oauthError(400, gen.OAuthErrorErrorAuthorizationPending)
		s.clock.Advance(time.Second)
		m.poll().oauthError(400, gen.OAuthErrorErrorExpiredToken)
	}
}

func TestScenario_ApproveAfter(t *testing.T) {
	t.Parallel()
	s := scripted(t, "approve-after=3s")
	m := begin(t, s, map[string]string{"providers": "gcp"})
	s.clock.Advance(2 * time.Second)
	m.poll().oauthError(400, gen.OAuthErrorErrorAuthorizationPending)
	s.clock.Advance(5 * time.Second)
	got := m.redeem()
	require.Equal(t, []string{"gcp GRANTED"}, outcomes(got.Results))
	require.Equal(t, "alex@example.com", got.Session.Approver.Email)
	require.Equal(t, epoch.Add(3*time.Second+30*time.Minute), *got.Results[0].ExpiresAt, "from when it was due")

	ask := m.ask(`{"kind":"ADD","providers":[{"provider":"github","grantSeconds":60}]}`)
	require.Equal(t, gen.AskStatePENDING, ask.State)
	s.clock.Advance(3 * time.Second)
	require.True(t, grantOf(t, m.session(), "github").State == gen.GrantStateGRANTED)
}

// Whoever answers belongs to the organization the start names.
func TestScenario_ApproveAfter_Answerer(t *testing.T) {
	t.Parallel()
	s := scripted(t, "approve-after=0s")
	for name, tt := range map[string]struct {
		extra    map[string]string
		approver string
	}{
		"nobody named":   {nil, "alex@example.com"},
		"the other org":  {map[string]string{"organization": "globex"}, "sam@example.com"},
		"a hint":         {map[string]string{"login_hint": "sam"}, "sam@example.com"},
		"a long grant":   {map[string]string{"grant_seconds": "129600"}, "alex@example.com"},
		"a stranger too": {map[string]string{"login_hint": "nobody"}, "alex@example.com"},
	} {
		got := begin(t, s, tt.extra).redeem()
		require.Equal(t, tt.approver, got.Session.Approver.Email, name)
	}

	nobody := begin(t, s, map[string]string{"organization": "initech"})
	nobody.poll().oauthError(400, gen.OAuthErrorErrorAuthorizationPending)
	s.clock.Advance(5 * time.Minute)
	nobody.poll().oauthError(400, gen.OAuthErrorErrorExpiredToken)
}

func TestScenario_Partial(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		providers string
		want      []string
		opts      fakebroker.Options
	}{
		"the first, and azure": {providers: "gcp github aws", want: []string{
			"gcp GRANTED", "github DECLINED REMOVED_BY_PERSON", "aws DECLINED REMOVED_BY_PERSON", "azure ADDED",
		}},
		"the organization's defaults": {want: []string{"gcp GRANTED", "github DECLINED REMOVED_BY_PERSON", "azure ADDED"}},
		"azure asked for":             {providers: "gcp azure", want: []string{"gcp GRANTED", "azure DECLINED REMOVED_BY_PERSON"}},
		"azure not allowed": {
			opts:      fakebroker.Options{NotAllowed: []string{"azure"}},
			providers: "gcp", want: []string{"gcp GRANTED"},
		},
	} {
		opts := tt.opts
		opts.Scenarios = []string{"partial"}
		s := newServer(t, opts)
		extra := map[string]string{}
		if tt.providers != "" {
			extra["providers"] = tt.providers
		}
		require.Equal(t, tt.want, outcomes(begin(t, s, extra).redeem().Results), name)
	}
}

func TestScenario_Deny(t *testing.T) {
	t.Parallel()
	e := begin(t, scripted(t, "deny"), map[string]string{"providers": "gcp"}).poll().
		oauthError(400, gen.OAuthErrorErrorAccessDenied)
	require.Equal(t, []string{"gcp DECLINED REMOVED_BY_PERSON"}, outcomes(*e.Results))
}

// A sample is approved, denied or expired like any other, and grants nothing.
func TestScenario_Sample(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"approve-after=0s", "partial"} {
		got := begin(t, scripted(t, scenario), map[string]string{"sample": "true"}).redeem()
		require.Equal(t, gen.SessionStateENDED, got.Session.State, scenario)
		require.Empty(t, got.Session.Grants, scenario)
		require.Empty(t, got.Results, scenario)
	}
	begin(t, scripted(t, "deny"), map[string]string{"sample": "true"}).poll().oauthError(400, gen.OAuthErrorErrorAccessDenied)
}

func TestScenario_SlowDown(t *testing.T) {
	t.Parallel()
	s := scripted(t, "slow-down", "approve-after=1m")
	m := begin(t, s, nil)
	for _, interval := range []time.Duration{5, 10} {
		m.poll().oauthError(400, gen.OAuthErrorErrorSlowDown)
		s.clock.Advance((interval + 5) * time.Second)
	}
	m.poll().oauthError(400, gen.OAuthErrorErrorAuthorizationPending)
	s.clock.Advance(time.Minute)
	m.redeem()
}

// The events route answers nothing at all, so a client has to poll.
func TestScenario_NoStream(t *testing.T) {
	t.Parallel()
	s := scripted(t, "no-stream", "approve-after=0s")
	m := begin(t, s, nil)
	m.redeem()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	resp, err := http.DefaultClient.Do(m.request(http.MethodGet, sessionPath+"/events", "").WithContext(ctx))
	if err == nil {
		require.NoError(t, resp.Body.Close())
	}
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, gen.SessionStateACTIVE, m.session().State, "polling still works")

	m.access = "unknown"
	m.call(http.MethodGet, sessionPath+"/events", "").problem(http.StatusUnauthorized, gen.ProblemTypeAboutBlank)
}

func TestScenario_DropStream(t *testing.T) {
	t.Parallel()
	s := scripted(t, "drop-stream=30s", "approve-after=0s")
	m := begin(t, s, nil)
	m.redeem()
	events := m.watch("")
	nextAs[gen.SessionChangedEvent](events)
	require.NoError(t, s.clock.WaitForTimers(t.Context(), 1))
	s.clock.Advance(30 * time.Second)
	_, err := io.ReadAll(events.in)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF, "the connection is cut, not closed")

	again := m.watch(events.last) // and the client can resume
	require.NoError(t, s.RevokeGrant("brave-otter", "gcp"))
	nextAs[gen.GrantChangedEvent](again)
}

func TestScenario_RevokeAfter(t *testing.T) {
	t.Parallel()
	s := scripted(t, "revoke-after=60s", "approve-after=0s")
	m := begin(t, s, nil)
	m.redeem()
	events := m.watch("")
	nextAs[gen.SessionChangedEvent](events)
	s.clock.Advance(59 * time.Second)
	require.Equal(t, gen.SessionStateACTIVE, m.session().State)
	s.clock.Advance(time.Second)
	require.Equal(t, gen.SessionStateREVOKED, m.session().State)

	// Heartbeats may come first.
	var block string
	for block = events.block(); strings.HasPrefix(block, ":"); block = events.block() {
		require.NotEmpty(t, block)
	}
	require.Contains(t, block, "event: revoked\n")
	require.Contains(t, block, `"revokedFrom":"PHONE"`)
}

func TestScenario_Refusals(t *testing.T) {
	t.Parallel()
	for reason := range orgRefusals {
		s := scripted(t, "refuse="+string(reason), "approve-after=0s")
		e := begin(t, s, nil).poll().oauthError(400, gen.OAuthErrorErrorAccessDenied)
		require.Equal(t, gen.EndReason(reason), *e.EndReason)
	}

	s := scripted(t, "pause=github", "pause=aws", "fail-mint=gcp", "approve-after=0s")
	m := begin(t, s, map[string]string{"providers": "gcp github aws"})
	require.Equal(t, []string{
		"gcp GRANTED", "github DECLINED PAUSED_BY_ORG", "aws DECLINED PAUSED_BY_ORG",
	}, outcomes(m.redeem().Results))
	require.Contains(t, *m.mint("gcp").problem(http.StatusBadGateway, gen.ProblemTypeProviderRefused).Detail, "FAKE")
	m.createAsk("key", `{"kind":"ADD","providers":[{"provider":"github","grantSeconds":60}]}`).
		problem(http.StatusForbidden, gen.ProblemTypeProviderPaused)
}
