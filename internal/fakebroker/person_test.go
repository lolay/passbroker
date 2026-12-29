// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

func TestPush_NumberAndWhoSeesIt(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{Refusals: []fakebroker.Refusal{
		{Reason: gen.RefusalReasonMEMBERSUSPENDED, Account: "sam"},
	}})
	last := func() fakebroker.Snapshot { all := s.Sessions(); return all[len(all)-1] }

	for name, tt := range map[string]struct {
		extra    map[string]string
		pushedTo string
	}{
		"a hint":                  {map[string]string{"login_hint": "ALEX@example.com"}, "acct_alex"},
		"an attestation":          {map[string]string{"attestation": jwt, "attestation_type": "claude"}, "acct_alex"},
		"a stranger":              {map[string]string{"login_hint": "nobody"}, ""},
		"a suspended member":      {map[string]string{"login_hint": "sam"}, ""},
		"not in the organization": {map[string]string{"login_hint": "alex", "organization": "globex"}, ""},
	} {
		m := newMachine(t, s)
		require.Regexp(t, `^[1-9][0-9]$`, m.start(tt.extra).Number, name)
		require.Equal(t, tt.pushedTo, last().PushedTo, name)
		require.Equal(t, tt.extra["attestation"] != "", last().Session.Attested)
	}

	m := newMachine(t, s)
	m.start(map[string]string{"login_hint": "nobody"})
	_, err := s.Approve(m.device.UserCode, fakebroker.Approval{Number: m.device.Number})
	require.ErrorIs(t, err, fakebroker.ErrWrongPerson, "nobody was shown the number")

	m.start(map[string]string{"login_hint": "alex"})
	_, err = s.Approve(m.device.UserCode, fakebroker.Approval{Number: m.device.Number, Account: "sam"})
	require.ErrorIs(t, err, fakebroker.ErrWrongPerson)
	ask, err := s.Approve(m.device.UserCode, fakebroker.Approval{Number: m.device.Number})
	require.NoError(t, err)
	require.Equal(t, gen.AskStateAPPROVED, ask.State)
}

// The broader refusal is the one reported, but it doesn't hide the narrower.
func TestPush_NeverToASuspendedMember(t *testing.T) {
	t.Parallel()
	for reason := range orgRefusals {
		s := newServer(t, fakebroker.Options{Refusals: []fakebroker.Refusal{
			{Reason: reason}, {Reason: gen.RefusalReasonMEMBERSUSPENDED, Account: "sam"},
		}})
		m := newMachine(t, s)
		require.NotEmpty(t, m.start(map[string]string{"login_hint": "sam"}).Number)
		require.Empty(t, s.Sessions()[0].PushedTo, reason)
	}
}

func TestPush_WrongNumberOnAnAddLeavesTheSession(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	ask := m.ask(`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`)
	settled, err := s.Approve(ask.ID.String(), fakebroker.Approval{Number: "00"})
	require.NoError(t, err)
	require.Equal(t, gen.AskStateDENIED, settled.State)
	require.Equal(t, gen.EndReasonNUMBERMISMATCH, *settled.EndReason)
	require.Equal(t, problems+"number-mismatch", *settled.HelpURL)
	require.Equal(t, gen.SessionStateACTIVE, m.session().State)
	require.Len(t, m.session().Grants, 1)
}

func TestApprove_NotConnectedAndNotAllowed(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{NotConnected: []string{"databricks"}, NotAllowed: []string{"aws"}})
	m := newMachine(t, s)
	m.start(map[string]string{"providers": "gcp aws databricks"})
	require.Empty(t, s.Sessions()[0].Session.NotAllowed, "empty before approval")
	_, err := s.Approve(m.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)
	got := m.redeem()
	require.Equal(t, gen.ResultReasonNOTALLOWEDBYORG, *got.Results[1].Reason)
	require.Equal(t, gen.ResultReasonNOTCONNECTED, *got.Results[2].Reason)
	require.Contains(t, *got.Results[2].Next, "/acme/connections, then run passbroker add databricks")
	require.Equal(t, []string{"aws"}, got.Session.NotAllowed)
	require.Equal(t, []string{"gcp", "github", "azure", "fake"}, got.Session.Requestable)
}

func TestApprove_Invalid(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{NotConnected: []string{"databricks"}})
	m := started(t, s, "gcp")
	ask := m.ask(`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`)
	for name, a := range map[string]fakebroker.Approval{
		"ticks one not asked for": {Providers: []string{"github"}},
		"adds an unknown one":     {Added: []string{"gpc"}},
		"adds one asked for":      {Added: []string{"aws"}},
		"adds one granted":        {Added: []string{"gcp"}},
		"adds one twice":          {Added: []string{"github", "github"}},
		"adds one not connected":  {Added: []string{"databricks"}},
		"longer than the maximum": {GrantSeconds: 129601},
		"shorter than nothing":    {GrantSeconds: -1},
		"by nobody":               {Account: "nobody"},
	} {
		_, err := s.Approve(ask.ID.String(), a)
		require.ErrorIs(t, err, fakebroker.ErrInvalid, name)
	}
	_, err := s.Approve(ask.ID.String(), fakebroker.Approval{Account: "sam"})
	require.ErrorIs(t, err, fakebroker.ErrWrongPerson)
	_, err = s.Approve("nothing", fakebroker.Approval{})
	require.ErrorIs(t, err, fakebroker.ErrNotFound)
	_, err = s.Deny("nothing")
	require.ErrorIs(t, err, fakebroker.ErrNotFound)
	_, err = s.EnterCode(ask.ID.String(), "")
	require.ErrorIs(t, err, fakebroker.ErrInvalid)
	_, err = s.StartSignUp(ask.ID.String())
	require.ErrorIs(t, err, fakebroker.ErrInvalid)
	require.ErrorIs(t, s.RevokeSession("nothing", fakebroker.Revocation{From: gen.SessionRevokedEventRevokedFromPHONE}), fakebroker.ErrNotFound)
	require.ErrorIs(t, s.RevokeSession("brave-otter", fakebroker.Revocation{From: "FAX"}), fakebroker.ErrInvalid)
	require.ErrorIs(t, s.RevokeSession("brave-otter", fakebroker.Revocation{By: "OWNER"}), fakebroker.ErrInvalid)
	require.ErrorIs(t, s.RevokeGrant("nothing", "gcp"), fakebroker.ErrNotFound)
	require.ErrorIs(t, s.RemoveGrant("brave-otter", "gcp"), fakebroker.ErrInvalid)
	require.ErrorIs(t, s.RemoveGrant("brave-otter", "aws"), fakebroker.ErrNotFound)
	require.Equal(t, gen.AskStatePENDING, s.Sessions()[0].Asks[1].State)
}

// An approval nobody could send leaves the start as it was, for anyone to answer.
func TestApprove_InvalidBindsNobody(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	m.start(nil)
	before := s.Sessions()
	for name, a := range map[string]fakebroker.Approval{
		"ticks one not asked for": {Account: "sam", Providers: []string{"github"}}, // globex asks for gcp alone
		"adds an unknown one":     {Account: "sam", Added: []string{"gpc"}},
		"adds a default":          {Account: "sam", Added: []string{"gcp"}},
		"longer than the maximum": {Account: "sam", GrantSeconds: 129601},
	} {
		_, err := s.Approve(m.device.UserCode, a)
		require.ErrorIs(t, err, fakebroker.ErrInvalid, name)
		require.Equal(t, before, s.Sessions(), name)
	}
	_, err := s.Approve(m.device.UserCode, fakebroker.Approval{Account: "alex", Providers: []string{"github"}})
	require.NoError(t, err)
	require.Equal(t, "acme", m.redeem().Session.Organization.Slug)
}

// The person, or their organization, revokes a grant while an extension of it waits.
func TestApprove_ExtendAfterARevoke(t *testing.T) {
	t.Parallel()
	removed, paused, help := gen.ResultReasonREMOVEDBYPERSON, gen.ResultReasonPAUSEDBYORG, problems+"provider-paused"
	for name, tt := range map[string]struct {
		revoke func(*server) error
		want   gen.Result
	}{
		"by the person": {
			func(s *server) error { return s.RevokeGrant("brave-otter", "gcp") },
			gen.Result{Provider: "gcp", Result: gen.ResultOutcomeDECLINED, Reason: &removed},
		},
		"and cleared off the session": {
			func(s *server) error {
				if err := s.RevokeGrant("brave-otter", "gcp"); err != nil {
					return err
				}
				return s.RemoveGrant("brave-otter", "gcp")
			},
			gen.Result{Provider: "gcp", Result: gen.ResultOutcomeDECLINED, Reason: &removed},
		},
		"by a pause that was lifted since": {
			func(s *server) error {
				defer s.LiftRefusals()
				return s.Refuse(fakebroker.Refusal{Reason: gen.RefusalReasonPAUSEDBYORG, Provider: "gcp"})
			},
			gen.Result{Provider: "gcp", Result: gen.ResultOutcomeDECLINED, Reason: &paused, HelpURL: &help},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newServer(t, fakebroker.Options{})
			m := started(t, s, "gcp github")
			ask := m.ask(`{"kind":"EXTEND","providers":[]}`)
			require.NoError(t, tt.revoke(s))
			s.clock.Advance(time.Minute)
			settled, err := s.Approve(ask.ID.String(), fakebroker.Approval{})
			require.NoError(t, err)
			require.Equal(t, gen.AskStateAPPROVED, settled.State)
			until := epoch.Add(31 * time.Minute)
			require.Equal(t, []gen.Result{tt.want, {Provider: "github", Result: gen.ResultOutcomeGRANTED, ExpiresAt: &until}}, settled.Results)
			m.mint("gcp").problem(http.StatusForbidden, gen.ProblemTypeGrantNotActive)
			require.Equal(t, http.StatusOK, m.mint("github").status)
		})
	}

	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	ask := m.ask(`{"kind":"EXTEND","providers":[]}`)
	require.NoError(t, s.RevokeGrant("brave-otter", "gcp"))
	settled, err := s.Approve(ask.ID.String(), fakebroker.Approval{})
	require.NoError(t, err)
	require.Equal(t, gen.AskStateDENIED, settled.State, "nothing was left to extend")
}

func TestEnterCode_BindsToOnePerson(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	m.start(map[string]string{"local_declines": `[{"provider":"aws","reason":"SIGNED_IN_AS_ANOTHER"}]`})
	_, err := s.EnterCode(m.device.UserCode, "sam")
	require.NoError(t, err)
	snap := s.Sessions()[0]
	require.Equal(t, "globex", snap.Session.Organization.Slug)
	require.Nil(t, snap.Session.Approver, "not approved yet")
	require.Equal(t, []gen.AskProvider{{Provider: "gcp", GrantSeconds: 1800}}, snap.Asks[0].Providers, "globex's default")
	require.Equal(t, "aws", snap.LocalDeclines[0].Provider)
	_, err = s.Approve(m.device.UserCode, fakebroker.Approval{Account: "alex"})
	require.ErrorIs(t, err, fakebroker.ErrWrongPerson)
	_, err = s.Approve(m.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)
	require.Equal(t, "sam@example.com", m.redeem().Session.Approver.Email)
}

func TestNew_Invalid(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string]fakebroker.Options{
		"contract":            {Contract: "1.0"},
		"minimum CLI":         {MinimumCLI: "new"},
		"nobody":              {People: []fakebroker.Person{}},
		"a person of nowhere": {People: []fakebroker.Person{{Email: "a@example.com"}}},
		"an unknown org":      {People: []fakebroker.Person{{Email: "a@example.com", Organizations: []string{"x"}}}},
		"an unknown provider": {NotAllowed: []string{"gpc"}},
		"an unknown default":  {Organizations: []fakebroker.Organization{{Slug: "acme", DefaultProviders: []string{"gpc"}}, {Slug: "globex"}}},
	} {
		_, err := fakebroker.New(opts)
		require.Error(t, err, name)
	}
}

func TestSeededRandom_GivesTheSameIDs(t *testing.T) {
	t.Parallel()
	first := newMachine(t, newServer(t, fakebroker.Options{Random: seeded(1)}))
	second := newMachine(t, newServer(t, fakebroker.Options{Random: seeded(1)}))
	a, b := first.start(nil), second.start(nil)
	require.Equal(t, a.DeviceCode, b.DeviceCode)
	require.Equal(t, a.UserCode, b.UserCode)
	require.Equal(t, a.SessionID, b.SessionID)

	// However often one of them polls, what comes later is the same too.
	for range 3 {
		first.poll()
	}
	require.Equal(t, http.StatusOK, first.s.get(t, "/session/v1/config").status)
	require.Equal(t, first.start(nil), withURL(second.start(nil), second.s.url, first.s.url))
}

// withURL is a start's answer as a broker at another address gives it.
func withURL(got gen.DeviceAuthorizationResponse, from, to string) gen.DeviceAuthorizationResponse {
	got.VerificationURI = strings.Replace(got.VerificationURI, from, to, 1)
	got.VerificationURIComplete = strings.Replace(got.VerificationURIComplete, from, to, 1)
	return got
}

// The broker shares no slice or pointer with its caller, in or out.
func TestBroker_SharesNothingWithItsCaller(t *testing.T) {
	t.Parallel()
	providers := fakebroker.DefaultProviders()
	organizations := fakebroker.DefaultOrganizations()
	people := fakebroker.DefaultPeople()
	s := newServer(t, fakebroker.Options{Providers: providers, Organizations: organizations, People: people})

	providers[0].ID, providers[0].Deliveries[0] = "changed", "changed"
	organizations[0].DefaultProviders[0] = "changed"
	people[0].Organizations[0] = "changed"

	m := newMachine(t, s)
	m.start(map[string]string{"local_declines": `[{"provider":"aws","reason":"SIGNED_IN_AS_ANOTHER"}]`})
	_, err := s.Approve(m.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)
	before := s.Sessions()
	require.Equal(t, "gcp", before[0].Session.Grants[0].Provider)

	got := s.Sessions()[0]
	got.LocalDeclines[0].Provider = "changed"
	*got.Session.MaxGrantSeconds = 1
	*got.Asks[0].UserCode = "changed"
	*got.Asks[0].Results[0].ExpiresAt = epoch
	require.Equal(t, before, s.Sessions())
}
