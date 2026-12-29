// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker_test

import (
	"bufio"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

// stream is an open event stream.
type stream struct {
	t    *testing.T
	in   *bufio.Reader
	last string // the id of the last event read
}

func (m *machine) watch(lastEventID string) *stream {
	m.t.Helper()
	req := m.request(http.MethodGet, sessionPath+"/events", "")
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(m.t, err)
	m.t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(m.t, http.StatusOK, resp.StatusCode)
	require.Equal(m.t, "text/event-stream", resp.Header.Get("Content-Type"))
	return &stream{t: m.t, in: bufio.NewReader(resp.Body)}
}

// block reads up to the next blank line, or "" at the end of the stream.
func (s *stream) block() string {
	s.t.Helper()
	var b strings.Builder
	for {
		line, err := s.in.ReadString('\n')
		if err == io.EOF && b.Len() == 0 {
			return ""
		}
		require.NoError(s.t, err)
		if line == "\n" {
			return b.String()
		}
		b.WriteString(line)
	}
}

// next reads one event, whose data must be the contract's.
func (s *stream) next() any {
	s.t.Helper()
	lines := strings.Split(strings.TrimSuffix(s.block(), "\n"), "\n")
	require.Len(s.t, lines, 3)
	s.last = strings.TrimPrefix(lines[0], "id: ")
	name, data := strings.TrimPrefix(lines[1], "event: "), strings.TrimPrefix(lines[2], "data: ")
	var event gen.SessionEvent
	require.NoError(s.t, json.Unmarshal([]byte(data), &event))
	kind, err := event.Discriminator()
	require.NoError(s.t, err)
	require.Equal(s.t, name, kind)
	v, err := event.ValueByDiscriminator()
	require.NoError(s.t, err)
	return v
}

func nextAs[T any](s *stream) T {
	s.t.Helper()
	v, ok := s.next().(T)
	require.True(s.t, ok, "got another event")
	return v
}

func TestWatchSession_TellsEverything(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp github")
	events := m.watch("")
	require.Equal(t, m.session(), nextAs[gen.SessionChangedEvent](events).Session, "a snapshot first")

	require.NoError(t, s.RevokeGrant("brave-otter", "gcp"))
	require.Equal(t, gen.GrantStateREVOKED, nextAs[gen.GrantChangedEvent](events).Grant.State)
	require.Equal(t, gen.GrantStateREVOKED, nextAs[gen.SessionChangedEvent](events).Session.Grants[0].State)

	ask := m.ask(`{"kind":"EXTEND","providers":[{"provider":"github","grantSeconds":3600}]}`)
	_, err := s.Approve(ask.ID.String(), fakebroker.Approval{})
	require.NoError(t, err)
	require.Equal(t, epoch.Add(time.Hour), nextAs[gen.GrantChangedEvent](events).Grant.ExpiresAt)
	require.Equal(t, gen.AskStateAPPROVED, nextAs[gen.AskSettledEvent](events).Ask.State)
	nextAs[gen.SessionChangedEvent](events)

	require.NoError(t, s.RevokeSession("brave-otter", fakebroker.Revocation{}))
	revoked := nextAs[gen.SessionRevokedEvent](events)
	require.Equal(t, gen.SessionStateREVOKED, revoked.Session.State)
	require.Equal(t, gen.SessionRevokedEventRevokedByPERSON, *revoked.RevokedBy, "nobody named is the person")
	require.Equal(t, gen.SessionRevokedEventRevokedFromPHONE, *revoked.RevokedFrom)
	require.Nil(t, revoked.Reason)
	require.Empty(t, events.block(), "and the stream closes")
}

func TestWatchSession_AnAdminsRevoke(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	events := m.watch("")
	events.next()
	require.NoError(t, s.RevokeSession("brave-otter", fakebroker.Revocation{
		By: gen.SessionRevokedEventRevokedByADMIN, From: gen.SessionRevokedEventRevokedFromCONSOLE,
	}))
	data := revokedData(t, events)
	require.Equal(t, "ADMIN", data["revokedBy"])
	require.NotContains(t, data, "revokedFrom", "where an admin was isn't the machine's business")
	require.NotContains(t, data, "reason")
	requireNoEmailBesideTheSession(t, data)
}

func TestWatchSession_AnOrganizationsRevoke(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	events := m.watch("")
	events.next()
	require.NoError(t, s.Refuse(fakebroker.Refusal{Reason: gen.RefusalReasonMEMBERSUSPENDED, Account: "alex"}))
	data := revokedData(t, events)
	requireNoEmailBesideTheSession(t, data)
	var revoked gen.SessionRevokedEvent
	raw, err := json.Marshal(data)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &revoked))
	require.Equal(t, gen.SessionRevokeReasonMEMBERSUSPENDED, *revoked.Reason)
	require.Equal(t, problems+"member-suspended", *revoked.HelpURL)
	require.Equal(t, gen.SessionRevokeReasonMEMBERSUSPENDED, *revoked.Session.RevokedReason)
	require.Nil(t, revoked.RevokedBy)
	require.Nil(t, revoked.RevokedFrom)
}

// revokedData reads the next event, a revoked one, as its members.
func revokedData(t *testing.T, s *stream) map[string]any {
	t.Helper()
	_, data, found := strings.Cut(s.block(), "event: revoked\ndata: ")
	require.True(t, found, "got another event")
	var members map[string]any
	require.NoError(t, json.Unmarshal([]byte(data), &members))
	return members
}

// requireNoEmailBesideTheSession holds a revoked event to carrying nobody's email
// but the one its session has: the session's own person's.
func requireNoEmailBesideTheSession(t *testing.T, data map[string]any) {
	t.Helper()
	require.Contains(t, data, "session")
	rest := maps.Clone(data)
	delete(rest, "session")
	outside, err := json.Marshal(rest)
	require.NoError(t, err)
	require.NotContains(t, string(outside), "@")
	session, err := json.Marshal(data["session"])
	require.NoError(t, err)
	for _, email := range emails.FindAllString(string(session), -1) {
		require.Equal(t, "alex@example.com", email, "only the session's own person")
	}
}

var emails = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`)

func TestWatchSession_HeartbeatsAndTime(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := newMachine(t, s)
	m.start(map[string]string{"providers": "gcp", "grant_seconds": "40"})
	_, err := s.Approve(m.device.UserCode, fakebroker.Approval{})
	require.NoError(t, err)
	m.redeem()
	events := m.watch("")
	events.next()
	for range 2 {
		require.NoError(t, s.clock.WaitForTimers(t.Context(), 2)) // the heartbeat, and the grant's end
		s.clock.Advance(15 * time.Second)
		require.Equal(t, ": heartbeat\n", events.block())
	}
	require.NoError(t, s.clock.WaitForTimers(t.Context(), 2))
	s.clock.Advance(10 * time.Second) // nobody else looks at the session
	require.Equal(t, gen.GrantStateLAPSED, nextAs[gen.GrantChangedEvent](events).Grant.State)
	ended := nextAs[gen.SessionChangedEvent](events).Session
	require.Equal(t, gen.SessionStateENDED, ended.State)
	require.Equal(t, epoch.Add(40*time.Second), *ended.EndedAt)
	require.Empty(t, events.block())
}

// A stream opened before an ask says when the ask runs out, not at its next
// heartbeat.
func TestWatchSession_AnAskThatExpires(t *testing.T) {
	t.Parallel()
	config := fakebroker.DefaultConfig()
	config.HeartbeatSeconds = 3600
	s := newServer(t, fakebroker.Options{Config: &config})
	m := started(t, s, "gcp")
	events := m.watch("")
	events.next()
	require.NoError(t, s.clock.WaitForTimers(t.Context(), 2)) // the heartbeat, and the grant's end
	ask := m.ask(`{"kind":"ADD","providers":[{"provider":"aws","grantSeconds":60}]}`)
	s.clock.Advance(5 * time.Minute) // nobody else looks at the session
	settled := nextAs[gen.AskSettledEvent](events).Ask
	require.Equal(t, ask.ID, settled.ID)
	require.Equal(t, gen.AskStateEXPIRED, settled.State)
}

func TestWatchSession_Resumes(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp github aws")
	first := m.watch("")
	first.next()
	require.NoError(t, s.RevokeGrant("brave-otter", "gcp"))

	resumed := m.watch(first.last)
	require.Equal(t, "gcp", nextAs[gen.GrantChangedEvent](resumed).Grant.Provider, "what it missed, with no snapshot")
	nextAs[gen.SessionChangedEvent](resumed)

	for _, id := range []string{"999", "0", "-1", "what"} {
		again := m.watch(id)
		require.Equal(t, gen.GrantStateREVOKED, nextAs[gen.SessionChangedEvent](again).Session.Grants[0].State, "a snapshot")
	}
	require.NoError(t, s.RevokeGrant("brave-otter", "github"))
	require.Equal(t, "github", nextAs[gen.GrantChangedEvent](resumed).Grant.Provider)
}

// The CLI ends its own session while watching it.
func TestWatchSession_End(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	m := started(t, s, "gcp")
	events := m.watch("")
	events.next()
	require.Equal(t, http.StatusOK, m.call(http.MethodPost, sessionPath+":end", "").status)
	require.Equal(t, gen.SessionStateENDED, nextAs[gen.SessionChangedEvent](events).Session.State)
	require.Empty(t, events.block())
}
