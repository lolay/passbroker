// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"bufio"
	"encoding/json"
	"mime"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// streamWait is the longest the suite waits for the stream to say something it
// has a reason to.
const streamWait = 10 * time.Second

// block is one event or comment, as its lines.
type block []string

// stream is an open event stream.
type stream struct {
	s      *suite
	blocks chan block // closed when the stream is
	last   string     // the id of the last event read
}

// watch opens the event stream, resuming after lastEventID when there is one.
func (m *machine) watch(t *testing.T, lastEventID string) *stream {
	t.Helper()
	open := func() *http.Response {
		req := m.authorized(t, http.MethodGet, sessionPath+"/events", "")
		if lastEventID != "" {
			req.Header.Set("Last-Event-ID", lastEventID)
		}
		resp, err := m.s.client().Do(req)
		require.NoError(t, err)
		m.keepNonce(resp.Header)
		return resp
	}
	resp := open()
	if strings.Contains(resp.Header.Get("WWW-Authenticate"), "use_dpop_nonce") {
		require.NoError(t, resp.Body.Close())
		resp = open()
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode)
	m.s.checkHeaders(t, resp.Header)
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "text/event-stream", mediaType)

	blocks, done := make(chan block), make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		lines := bufio.NewScanner(resp.Body)
		defer close(blocks)
		var b block
		for lines.Scan() {
			if line := lines.Text(); line != "" {
				b = append(b, line)
				continue
			}
			if len(b) == 0 {
				continue
			}
			select {
			case blocks <- b:
				b = nil
			case <-done:
				return
			}
		}
	}()
	return &stream{s: m.s, blocks: blocks}
}

// read is the next block, and false once the stream has closed.
func (e *stream) read(t *testing.T) (block, bool) {
	t.Helper()
	select {
	case b, open := <-e.blocks:
		return b, open
	case <-time.After(streamWait):
		require.Fail(t, "the event stream said nothing")
		return nil, false
	}
}

// next is the next event's name and data, passing over comments. The data must be
// the contract's.
func (e *stream) next(t *testing.T) (name string, data []byte) {
	t.Helper()
	for {
		b, open := e.read(t)
		require.True(t, open, "the event stream closed")
		for _, line := range b {
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "id":
				e.last = value
			case "event":
				name = value
			case "data":
				data = []byte(value)
			}
		}
		if name == "" && data == nil {
			continue
		}
		matches(t, e.s.contract.events, data, "the "+name+" event")
		var kind struct {
			Type string `json:"type"`
		}
		require.NoError(t, json.Unmarshal(data, &kind))
		require.Equal(t, name, kind.Type, "the event's name and its data's type")
		return name, data
	}
}

// event is the next event, which must be this one.
func event[T any](t *testing.T, e *stream, name string) T {
	t.Helper()
	got, data := e.next(t)
	require.Equal(t, name, got, "%s", data)
	var v T
	require.NoError(t, json.Unmarshal(data, &v))
	return v
}

// until is the next event of a name, passing over others.
func until[T any](t *testing.T, e *stream, name string) T {
	t.Helper()
	for {
		got, data := e.next(t)
		if got != name {
			continue
		}
		var v T
		require.NoError(t, json.Unmarshal(data, &v))
		return v
	}
}

func (e *stream) snapshot(t *testing.T) gen.Session {
	t.Helper()
	return event[gen.SessionChangedEvent](t, e, "session").Session
}
