// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// events is operation 4's stream.
func (s *suite) events(t *testing.T) {
	p := s.target.Providers

	t.Run("a snapshot first", func(t *testing.T) {
		m := s.active(t)
		current := m.getSession(t)
		require.Equal(t, current, m.watch(t, "").snapshot(t))
	})

	t.Run("a heartbeat", func(t *testing.T) {
		every := time.Duration(s.config.HeartbeatSeconds) * time.Second
		s.needs(t, every+streamWait)
		m := s.active(t)
		e := m.watch(t, "")
		e.snapshot(t)
		// With a Clock, time is moved until the comment comes: the broker may not
		// be waiting yet when it is first moved.
		var tick <-chan time.Time
		limit := time.After(every + streamWait)
		if s.target.Clock != nil {
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()
			tick, limit = ticker.C, time.After(streamWait)
		}
		for {
			select {
			case b, open := <-e.blocks:
				require.True(t, open, "the stream closed")
				if strings.HasPrefix(b[0], ":") {
					return
				}
			case <-tick:
				s.wait(t, every)
			case <-limit:
				require.Fail(t, "no heartbeat")
			}
		}
	})

	t.Run("a grant, an ask and their session", func(t *testing.T) {
		m := s.active(t)
		e := m.watch(t, "")
		e.snapshot(t)
		s.revokeGrant(t, m, p[0])
		require.Equal(t, gen.GrantStateREVOKED, event[gen.GrantChangedEvent](t, e, "grant").Grant.State)
		require.Equal(t, gen.GrantStateREVOKED, grantOf(t, until[gen.SessionChangedEvent](t, e, "session").Session, p[0]).State)
		open := m.ask(t, gen.AskKindADD, p[2])
		s.approve(t, byID(open), Approval{})
		require.Equal(t, gen.AskStateAPPROVED, until[gen.AskSettledEvent](t, e, "ask").Ask.State)
	})

	t.Run("revoked", func(t *testing.T) {
		m := s.active(t)
		e := m.watch(t, "")
		before := event[map[string]any](t, e, "session")["session"]
		s.revokeSession(t, m)
		got := revoked(t, e, before)
		require.Equal(t, gen.SessionStateREVOKED, got.Session.State)
		require.Nil(t, got.Reason)
		require.NotNil(t, got.RevokedBy)
		require.Equal(t, gen.SessionRevokedEventRevokedByPERSON, *got.RevokedBy)
		require.NotNil(t, got.RevokedFrom)
		b, open := e.read(t)
		require.False(t, open, "the stream closes: %v", b)
	})

	t.Run("revoked by an admin", func(t *testing.T) {
		m := s.active(t)
		e := m.watch(t, "")
		before := event[map[string]any](t, e, "session")["session"]
		s.revokeSessionAsAdmin(t, m)
		got := revoked(t, e, before)
		require.Equal(t, gen.SessionStateREVOKED, got.Session.State)
		require.Nil(t, got.Reason)
		require.NotNil(t, got.RevokedBy)
		require.Equal(t, gen.SessionRevokedEventRevokedByADMIN, *got.RevokedBy)
		require.Nil(t, got.RevokedFrom, "where an admin was isn't the machine's business")
		b, open := e.read(t)
		require.False(t, open, "the stream closes: %v", b)
	})

	t.Run("resumed from the last event seen", func(t *testing.T) {
		m := s.active(t)
		e := m.watch(t, "")
		e.snapshot(t)
		s.revokeGrant(t, m, p[0])
		until[gen.GrantChangedEvent](t, e, "grant")
		seen := e.last
		s.revokeGrant(t, m, p[1])

		again := m.watch(t, seen)
		require.Equal(t, gen.SessionStateACTIVE, event[gen.SessionChangedEvent](t, again, "session").Session.State)
		require.Equal(t, p[1], event[gen.GrantChangedEvent](t, again, "grant").Grant.Provider, "what came after, not a snapshot")
	})
}

// revoked is the next revoked event. It carries no email address beside its
// session, and none in it that the session, as before, didn't have already.
func revoked(t *testing.T, e *stream, before any) gen.SessionRevokedEvent {
	t.Helper()
	members := until[map[string]any](t, e, "revoked")
	raw, err := json.Marshal(members)
	require.NoError(t, err)
	var got gen.SessionRevokedEvent
	require.NoError(t, json.Unmarshal(raw, &got))

	session := members["session"]
	delete(members, "session")
	require.Empty(t, emailsIn(t, members), "an email address beside the session: %s", raw)
	require.Subset(t, emailsIn(t, before), emailsIn(t, session), "somebody else's email address: %s", raw)
	return got
}

var emailAddress = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`)

// emailsIn is every email address anywhere in v's JSON.
func emailsIn(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return emailAddress.FindAllString(string(raw), -1)
}

// polling is the fallback when the stream can't be had: operation 3 with the
// last ETag.
func (s *suite) polling(t *testing.T) {
	m := s.active(t)
	first := m.call(t, http.MethodGet, sessionPath, "")
	tag := first.header.Get("ETag")
	require.NotEmpty(t, tag)

	same := m.call(t, http.MethodGet, sessionPath, "", "If-None-Match", tag)
	require.Equal(t, http.StatusNotModified, same.status, "%s", same.body)
	require.Empty(t, same.body)

	s.revokeGrant(t, m, s.target.Providers[0])
	changed := m.call(t, http.MethodGet, sessionPath, "", "If-None-Match", tag)
	require.Equal(t, http.StatusOK, changed.status)
	require.NotEqual(t, tag, changed.header.Get("ETag"))
}
