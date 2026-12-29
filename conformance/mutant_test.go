// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package conformance_test

// A suite that passes everything proves nothing, so each area is run against a
// fake broken in one way, which it must fail. The breaking is done here, around
// the broker's handler; the fake has no switch for it.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/conformance"
	"github.com/lolay/passbroker/internal/fakebroker"
)

const (
	mutantVariable = "PASSBROKER_CONFORMANCE_MUTANT"
	// applied is printed once a mutation has changed something, so a suite that
	// fails for another reason isn't taken for one that caught it.
	applied = "the mutation was applied"
)

// mutant is one way to break a broker.
type mutant struct {
	// wrap breaks next, and calls hit when it does.
	wrap func(next http.Handler, hit func()) http.Handler
	// area is the suite's part that must fail, and fails the case in it.
	area, fails string
	// says is in what the failing case reports.
	says string
}

// onRequest changes requests before the broker sees them.
func onRequest(change func(*http.Request) bool) func(http.Handler, func()) http.Handler {
	return func(next http.Handler, hit func()) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if change(r) {
				hit()
			}
			next.ServeHTTP(w, r)
		})
	}
}

// onResponse changes answers after the broker made them. The event stream goes
// through as it is.
func onResponse(change func(*http.Request, *httptest.ResponseRecorder) bool) func(http.Handler, func()) http.Handler {
	return func(next http.Handler, hit func()) http.Handler {
		var mu sync.Mutex // change may keep what it has seen
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/events") {
				next.ServeHTTP(w, r)
				return
			}
			got := httptest.NewRecorder()
			next.ServeHTTP(got, r)
			mu.Lock()
			if change(r, got) {
				hit()
			}
			mu.Unlock()
			maps.Copy(w.Header(), got.Header())
			w.WriteHeader(got.Code)
			_, _ = w.Write(got.Body.Bytes()) // a client that left takes nothing
		})
	}
}

// replace swaps text in every answer that has it.
func replace(from, to string) func(http.Handler, func()) http.Handler {
	return onResponse(func(_ *http.Request, got *httptest.ResponseRecorder) bool {
		body := got.Body.String()
		if !strings.Contains(body, from) {
			return false
		}
		got.Body = bytes.NewBufferString(strings.ReplaceAll(body, from, to))
		return true
	})
}

// drop takes these members out of every JSON answer, however deep.
func drop(names ...string) func(http.Handler, func()) http.Handler {
	return onResponse(func(_ *http.Request, got *httptest.ResponseRecorder) bool {
		var v any
		if json.Unmarshal(got.Body.Bytes(), &v) != nil || !prune(v, names) {
			return false
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return false
		}
		got.Body = bytes.NewBuffer(raw)
		return true
	})
}

// prune removes the named members from v and reports whether it found any.
func prune(v any, names []string) bool {
	found := false
	switch v := v.(type) {
	case map[string]any:
		for _, name := range names {
			if _, ok := v[name]; ok {
				delete(v, name)
				found = true
			}
		}
		for _, child := range v {
			found = prune(child, names) || found
		}
	case []any:
		for _, child := range v {
			found = prune(child, names) || found
		}
	}
	return found
}

// answer replaces an answer.
func answer(got *httptest.ResponseRecorder, status int, contentType string, body []byte) {
	got.Code = status
	got.Header().Set("Content-Type", contentType)
	got.Body = bytes.NewBuffer(body)
}

// body reads a request's body and leaves it to be read again.
func body(r *http.Request) []byte {
	raw, _ := io.ReadAll(r.Body) // a short body fails the broker's own decoding
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return raw
}

func setBody(r *http.Request, raw []byte) {
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
}

// forgetsTheKey answers a session read with another key as it answered the
// owner's: a broker that doesn't check the binding.
func forgetsTheKey() func(http.Handler, func()) http.Handler {
	seen := map[string][]byte{}
	return onResponse(func(r *http.Request, got *httptest.ResponseRecorder) bool {
		token := r.Header.Get("Authorization")
		if r.Method != http.MethodGet || r.URL.Path != "/session/v1/session" {
			return false
		}
		if got.Code == http.StatusOK {
			seen[token] = bytes.Clone(got.Body.Bytes())
			return false
		}
		old, ok := seen[token]
		if !ok || !strings.Contains(got.Body.String(), "dpop-proof-invalid") {
			return false
		}
		answer(got, http.StatusOK, "application/json", old)
		return true
	})
}

// mintsAfterRevoke goes on handing out the token it minted before the grant was
// revoked.
func mintsAfterRevoke() func(http.Handler, func()) http.Handler {
	seen := map[string][]byte{}
	return onResponse(func(r *http.Request, got *httptest.ResponseRecorder) bool {
		if !strings.HasSuffix(r.URL.Path, ":mintToken") {
			return false
		}
		key := r.Header.Get("Authorization") + r.URL.Path
		if got.Code == http.StatusOK {
			seen[key] = bytes.Clone(got.Body.Bytes())
			return false
		}
		old, ok := seen[key]
		if !ok || !strings.Contains(got.Body.String(), "grant-not-active") {
			return false
		}
		answer(got, http.StatusOK, "application/json", old)
		return true
	})
}

// endsOnce calls a second end an error.
func endsOnce() func(http.Handler, func()) http.Handler {
	ended := map[string]bool{}
	return onResponse(func(r *http.Request, got *httptest.ResponseRecorder) bool {
		if !strings.HasSuffix(r.URL.Path, "/session:end") || got.Code != http.StatusOK {
			return false
		}
		token := r.Header.Get("Authorization")
		if !ended[token] {
			ended[token] = true
			return false
		}
		id := got.Header().Get("Passbroker-Request-Id")
		answer(got, http.StatusForbidden, "application/problem+json", []byte(
			`{"type":"https://api.passbroker.io/problems/session-over","title":"over","status":403,"instance":"urn:uuid:`+id+`"}`))
		return true
	})
}

// takesASecondAsk makes up an ask where one is already open.
func takesASecondAsk() func(http.Handler, func()) http.Handler {
	return onResponse(func(_ *http.Request, got *httptest.ResponseRecorder) bool {
		if !strings.Contains(got.Body.String(), "problems/ask-pending") {
			return false
		}
		answer(got, http.StatusCreated, "application/json", []byte(
			`{"data":{"id":"6f9619ff-8b86-4d01-b42d-00c04fc964ff","kind":"ADD","state":"PENDING","number":"42",`+
				`"providers":[],"results":[],"expiresAt":"2030-01-01T00:00:00Z"},"meta":{}}`))
		return true
	})
}

// noHeartbeat keeps the event stream's comments back.
func noHeartbeat(next http.Handler, hit func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/events") {
			w = &silent{ResponseWriter: w, hit: hit}
		}
		next.ServeHTTP(w, r)
	})
}

type silent struct {
	http.ResponseWriter
	hit func()
}

func (s *silent) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte(":")) {
		s.hit()
		return len(p), nil
	}
	return s.ResponseWriter.Write(p)
}

// Unwrap lets a flush reach the writer underneath.
func (s *silent) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// rewritesEvents swaps text in the event stream.
func rewritesEvents(from, to string) func(http.Handler, func()) http.Handler {
	return func(next http.Handler, hit func()) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/events") {
				w = &rewritten{ResponseWriter: w, hit: hit, from: []byte(from), to: []byte(to)}
			}
			next.ServeHTTP(w, r)
		})
	}
}

type rewritten struct {
	http.ResponseWriter
	hit      func()
	from, to []byte
}

func (w *rewritten) Write(p []byte) (int, error) {
	if !bytes.Contains(p, w.from) {
		return w.ResponseWriter.Write(p)
	}
	w.hit()
	if _, err := w.ResponseWriter.Write(bytes.ReplaceAll(p, w.from, w.to)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Unwrap lets a flush reach the writer underneath.
func (w *rewritten) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// ignoresSurprises takes an unknown member out before the broker can refuse it.
func ignoresSurprises(r *http.Request) bool {
	raw := body(r)
	if !bytes.Contains(raw, []byte(`"surprise":1`)) {
		return false
	}
	setBody(r, []byte(strings.NewReplacer(`"surprise":1,`, "", `,"surprise":1`, "").Replace(string(raw))))
	return true
}

// shortensQuietly takes a grant past 36 hours as 36 hours, where it should be
// refused.
func shortensQuietly(r *http.Request) bool {
	const longest = 129600
	changed := false
	switch {
	case r.URL.Path == "/oauth/device_authorization":
		form, err := url.ParseQuery(string(body(r)))
		if err != nil {
			return false
		}
		if n, err := strconv.Atoi(form.Get("grant_seconds")); err == nil && n > longest {
			form.Set("grant_seconds", strconv.Itoa(longest))
			changed = true
		}
		setBody(r, []byte(form.Encode()))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/asks"):
		raw := string(body(r))
		for _, past := range []string{"129601", "43201"} {
			if strings.Contains(raw, `"grantSeconds":`+past) {
				raw, changed = strings.ReplaceAll(raw, `"grantSeconds":`+past, `"grantSeconds":1800`), true
			}
		}
		setBody(r, []byte(raw))
	}
	return changed
}

// unnumbered answers a read with no proof without its request id, which fails the
// suite inside its call, in a case that shares that call with others.
func unnumbered() func(http.Handler, func()) http.Handler {
	return onResponse(func(r *http.Request, got *httptest.ResponseRecorder) bool {
		if r.URL.Path != "/session/v1/session" || r.Header.Get("DPoP") != "" ||
			!strings.HasPrefix(r.Header.Get("Authorization"), "DPoP ") {
			return false
		}
		got.Header().Del("Passbroker-Request-Id")
		return true
	})
}

// mutants are one for each area of the suite, one for its schema check, one for
// where a failure is reported, one for an admin's revoke and one for the version
// on a 404.
func mutants() map[string]mutant {
	return map[string]mutant{
		"a browser isn't sent to the docs": {area: "Public", fails: "docs", wrap: onRequest(func(r *http.Request) bool {
			if r.URL.Path != "/session/v1" || r.Header.Get("Accept") == "" {
				return false
			}
			r.Header.Del("Accept")
			return true
		})},
		"no CLI is too old": {area: "Versions", fails: "an_older_CLI_is_refused", wrap: onRequest(func(r *http.Request) bool {
			if r.Header.Get("User-Agent") != "passbroker/0.0.1 session-v1/1.0.0" {
				return false
			}
			r.Header.Set("User-Agent", "passbroker/999.0.0")
			return true
		})},
		"a missing operation says no version": {
			area: "Versions", fails: "an_operation_it_doesn't_have_is_a_404_with_its_version",
			says: "Passbroker-Contract",
			wrap: onResponse(func(r *http.Request, got *httptest.ResponseRecorder) bool {
				if !strings.HasSuffix(r.URL.Path, "/no-such-operation") {
					return false
				}
				got.Header().Del("Passbroker-Contract")
				return true
			}),
		},
		"asks never expire": {
			area: "Lifecycle", fails: "PENDING_to_EXPIRED",
			wrap: replace(`"error":"expired_token"`, `"error":"authorization_pending"`),
		},
		"never says slow_down": {
			area: "DeviceCode", fails: "pending,_then_slow_down_when_polled_early",
			wrap: replace(`"error":"slow_down"`, `"error":"authorization_pending"`),
		},
		"the key isn't checked":        {area: "DPoP", fails: "a_token_replayed_with_another_key", wrap: forgetsTheKey()},
		"an answer with no request id": {area: "DPoP", fails: "proofs_it_can't_take/none", wrap: unnumbered()},
		"a second open ask":            {area: "Asks", fails: "one_open_ask", wrap: takesASecondAsk()},
		"mints after a revoke":         {area: "Mint", fails: "after_a_grant_is_revoked", wrap: mintsAfterRevoke()},
		"end isn't idempotent":         {area: "End", fails: "twice", wrap: endsOnce()},
		"a confirmation isn't kept":    {area: "ConfirmCleared", fails: "after_a_grant_is_revoked", wrap: drop("clearedAt")},
		"no heartbeat":                 {area: "Events", fails: "a_heartbeat", wrap: noHeartbeat},
		"an admin's email reaches the machine": {
			area: "Events", fails: "revoked_by_an_admin", says: "an email address beside the session",
			wrap: rewritesEvents(`"revokedBy":"ADMIN"`, `"revokedBy":"ADMIN","revokedByEmail":"admin@example.com"`),
		},
		"an unknown member is dropped": {area: "StrictDecoding", fails: "an_unknown_member", wrap: onRequest(ignoresSurprises)},
		"a long grant is cut short":    {area: "GrantLength", fails: "a_start_past_36_hours", wrap: onRequest(shortensQuietly)},
		"no ETag match": {area: "Polling", wrap: onRequest(func(r *http.Request) bool {
			if r.Header.Get("If-None-Match") == "" {
				return false
			}
			r.Header.Del("If-None-Match")
			return true
		})},
		"refusals give no reason": {
			area: "Refusals", fails: "a_suspended_organization/a_START_ends_when_it_binds",
			wrap: drop("end_reason", "endReason", "revokedReason"),
		},
		"the wrong problem type": {
			area: "Problems", fails: "idempotency-key-malformed",
			wrap: replace("problems/idempotency-key-malformed", "problems/validation-error"),
		},
		"a value the document doesn't have": {
			area: "Lifecycle", fails: "PENDING_to_ACTIVE", says: "does not match the OpenAPI document",
			wrap: replace(`"connectionKind":"OAUTH"`, `"connectionKind":"PASSWORD"`),
		},
	}
}

// TestMutant runs the suite against one broken fake. TestMutants starts it in a
// process of its own, since here the suite has to fail.
func TestMutant(t *testing.T) {
	m, ok := mutants()[os.Getenv(mutantVariable)]
	if !ok {
		return
	}
	var once sync.Once
	hit := func() { once.Do(func() { fmt.Println(applied) }) }
	conformance.Run(t, serve(t, fakebroker.Options{}, func(next http.Handler) http.Handler { return m.wrap(next, hit) }))
}

func TestMutants(t *testing.T) {
	t.Parallel()
	for name, m := range mutants() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// TestFake shows each of these passes unbroken.
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMutant$/^"+m.area+"$", "-test.timeout=5m")
			cmd.Env = append(os.Environ(), mutantVariable+"="+name)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, "the suite passed a broken broker:\n%s", out)
			want := "--- FAIL: TestMutant/" + m.area
			if m.fails != "" {
				want += "/" + m.fails
			}
			require.Contains(t, string(out), want+" ", "%s", out)
			require.Contains(t, string(out), applied, "%s", out)
			require.Contains(t, string(out), m.says, "%s", out)
			require.NotContains(t, string(out), "panic:", "%s", out)
			// A case fails as itself, and the others still run.
			require.NotContains(t, string(out), "FailNow on a parent test", "%s", out)
		})
	}
}

// The plumbing the mutants sit in changes nothing by itself, or every mutant
// would be caught for the wrong reason.
func TestMutantPlumbing(t *testing.T) {
	t.Parallel()
	untouched := onResponse(func(*http.Request, *httptest.ResponseRecorder) bool { return false })
	conformance.Run(t, serve(t, fakebroker.Options{}, func(next http.Handler) http.Handler {
		return untouched(next, func() {})
	}))
}
