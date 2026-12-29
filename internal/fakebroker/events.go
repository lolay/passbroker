// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// watchSession is operation 4. The stream starts with the session as it is, or
// right after the event a returning client last saw, and closes once it has said
// that the session is over.
func (b *Broker) watchSession(w http.ResponseWriter, r *http.Request) error {
	t, err := b.authenticate(w, r, useLive)
	if err != nil {
		return err
	}
	if _, err := b.enter(t, useLive); err != nil {
		return err
	}
	s := t.session
	sent, resumed := lastEventID(r, len(s.events))
	snapshot := b.snapshot(s)
	b.mu.Unlock()
	if b.script.noStream { // not a byte, so the client falls back to polling
		<-r.Context().Done()
		panic(http.ErrAbortHandler)
	}
	var cutAt time.Time // when a scenario drops the connection
	if after := b.script.dropStream; after > 0 {
		cutAt = b.now().Add(after)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return nil
	}
	out := &eventWriter{w: w, flush: http.NewResponseController(w).Flush}
	if !resumed {
		out.event(sent, snapshot)
	}
	out.done()

	beat := max(time.Second, seconds(b.config.HeartbeatSeconds)) // whatever a test makes the config say
	heartbeat, stop := b.clock.After(beat)
	defer func() { stop() }()
	for out.err == nil {
		if !cutAt.IsZero() && !b.now().Before(cutAt) {
			panic(http.ErrAbortHandler)
		}
		b.lock()
		unsent := slices.Clone(s.events[sent:])
		over, changed, due := s.over(), s.changed, s.nextDeadline()
		b.mu.Unlock()
		for _, e := range unsent {
			sent++
			out.event(sent, e)
		}
		out.done()
		if over {
			return nil
		}
		if !cutAt.IsZero() && (due.IsZero() || cutAt.Before(due)) {
			due = cutAt
		}
		if b.sleep(r, heartbeat, changed, due) {
			continue
		}
		if r.Context().Err() != nil {
			return nil
		}
		out.printf(": heartbeat\n\n")
		out.done()
		stop()
		heartbeat, stop = b.clock.After(beat)
	}
	return nil // the client is gone, and the response has begun
}

// lastEventID is where a returning client left off, or the latest of n events and
// false for a new client or an id this session never sent.
func lastEventID(r *http.Request, n int) (int, bool) {
	id, err := strconv.Atoi(r.Header.Get("Last-Event-ID"))
	if err != nil || id < 1 || id > n {
		return n, false
	}
	return id, true
}

// eventWriter writes server-sent events and keeps the first error.
type eventWriter struct {
	w     http.ResponseWriter
	flush func() error
	err   error
}

func (o *eventWriter) printf(format string, args ...any) {
	if o.err == nil {
		//nolint:gosec // G705: an event stream of the broker's own JSON, never HTML
		_, o.err = fmt.Fprintf(o.w, format, args...)
	}
}

// event writes one event. Its data is JSON, which has no line break in it.
func (o *eventWriter) event(id int, e event) {
	o.printf("id: %d\nevent: %s\ndata: %s\n\n", id, e.name, e.data)
}

func (o *eventWriter) done() {
	if o.err == nil {
		o.err = o.flush()
	}
}
