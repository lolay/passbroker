// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package conformance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/conformance"
	"github.com/lolay/passbroker/internal/fakebroker"
)

const (
	org     = "acme"
	account = "alex@example.com"
)

// control is the fake broker's control API: its Person and its Clock.
type control struct{ base string }

var (
	_ conformance.Person = control{}
	_ conformance.Clock  = control{}
)

func (c control) do(ctx context.Context, method, path string, body, into any) error {
	var sent io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		sent = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/_fake/"+path, sent)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, raw)
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(raw, into)
}

// ref is what the control API takes for an ask: its id, or a START's code.
func ref(ask conformance.Ask) string {
	if ask.UserCode != "" {
		return ask.UserCode
	}
	return ask.ID
}

func (c control) Approve(ctx context.Context, ask conformance.Ask, a conformance.Approval) error {
	body := map[string]any{}
	if a.Number != "" {
		body["number"] = a.Number
	}
	if a.Providers != nil {
		body["providers"] = a.Providers
	}
	if a.Added != nil {
		body["added"] = a.Added
	}
	if a.GrantSeconds != 0 {
		body["grantSeconds"] = a.GrantSeconds
	}
	return c.do(ctx, http.MethodPost, "asks/"+ref(ask)+":approve", body, nil)
}

func (c control) Deny(ctx context.Context, ask conformance.Ask) error {
	return c.do(ctx, http.MethodPost, "asks/"+ref(ask)+":deny", nil, nil)
}

func (c control) RevokeSession(ctx context.Context, s conformance.Session) error {
	return c.do(ctx, http.MethodPost, "sessions/"+s.Name+":revoke", nil, nil)
}

func (c control) RevokeSessionAsAdmin(ctx context.Context, s conformance.Session) error {
	return c.do(ctx, http.MethodPost, "sessions/"+s.Name+":revoke", map[string]string{"by": "ADMIN"}, nil)
}

func (c control) RevokeGrant(ctx context.Context, s conformance.Session, provider string) error {
	return c.do(ctx, http.MethodPost, "sessions/"+s.Name+"/grants/"+provider+":revoke", nil, nil)
}

func (c control) refuse(ctx context.Context, r map[string]string) error {
	return c.do(ctx, http.MethodPost, "refusals", r, nil)
}

// lift undoes every refusal: the suite causes one at a time.
func (c control) lift(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "refusals", nil, nil)
}

func (c control) SuspendOrganization(ctx context.Context) error {
	return c.refuse(ctx, map[string]string{"reason": "ORG_SUSPENDED", "organization": org})
}

func (c control) RestoreOrganization(ctx context.Context) error { return c.lift(ctx) }

func (c control) PauseEverything(ctx context.Context) error {
	return c.refuse(ctx, map[string]string{"reason": "ORG_PAUSED", "organization": org})
}

func (c control) ResumeEverything(ctx context.Context) error { return c.lift(ctx) }

func (c control) SuspendMember(ctx context.Context) error {
	return c.refuse(ctx, map[string]string{"reason": "MEMBER_SUSPENDED", "organization": org, "account": account})
}

func (c control) RestoreMember(ctx context.Context) error { return c.lift(ctx) }

func (c control) PauseProvider(ctx context.Context, provider string) error {
	return c.refuse(ctx, map[string]string{"reason": "PAUSED_BY_ORG", "organization": org, "provider": provider})
}

func (c control) ResumeProvider(ctx context.Context, _ string) error { return c.lift(ctx) }

func (c control) RefuseMints(ctx context.Context, provider string) error {
	return c.do(ctx, http.MethodPost, "mint-failures", map[string]string{"provider": provider}, nil)
}

func (c control) AllowMints(ctx context.Context, _ string) error {
	return c.do(ctx, http.MethodDelete, "mint-failures", nil, nil)
}

func (c control) Now(ctx context.Context) (time.Time, error) {
	var state struct {
		Data struct {
			Now time.Time `json:"now"`
		} `json:"data"`
	}
	err := c.do(ctx, http.MethodGet, "state", nil, &state)
	return state.Data.Now, err
}

func (c control) Advance(ctx context.Context, d time.Duration) error {
	return c.do(ctx, http.MethodPost, "clock:advance", map[string]int{"seconds": int(math.Ceil(d.Seconds()))}, nil)
}

// serve runs a fake broker whose clock moves only when told, behind wrap, and
// returns it as a target.
func serve(t *testing.T, opts fakebroker.Options, wrap func(http.Handler) http.Handler) conformance.Target {
	t.Helper()
	opts.Clock = fakebroker.NewFakeClock(time.Now().UTC().Truncate(time.Second))
	broker, err := fakebroker.New(opts)
	require.NoError(t, err)
	var handler http.Handler = broker
	if wrap != nil {
		handler = wrap(broker)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	// The person and the clock go straight to the broker, around anything wrap
	// does to what the suite sees.
	direct := httptest.NewServer(broker)
	t.Cleanup(direct.Close)
	person := control{base: direct.URL}
	return conformance.Target{BaseURL: srv.URL, Person: person, Clock: person, Organization: org, Account: account}
}

func TestFake(t *testing.T) {
	t.Parallel()
	conformance.Run(t, serve(t, fakebroker.Options{}, nil))
}

// A broker may ask for its own nonce in every proof, which the suite sends.
func TestFake_RequiringNonces(t *testing.T) {
	t.Parallel()
	conformance.Run(t, serve(t, fakebroker.Options{RequireNonce: true}, nil))
}

// Without a Clock, as with a broker whose time can't be moved, the suite waits
// for real. This one's timings are short, so no case is left out.
func TestFake_OnTheWallClock(t *testing.T) {
	t.Parallel()
	config := fakebroker.DefaultConfig()
	config.AskSeconds, config.AccessTokenSeconds = 10, 15
	config.PollIntervalSeconds, config.HeartbeatSeconds = 1, 1
	broker, err := fakebroker.New(fakebroker.Options{Config: &config})
	require.NoError(t, err)
	srv := httptest.NewServer(broker)
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	conformance.Run(t, conformance.Target{
		BaseURL: srv.URL, Person: control{base: srv.URL}, Organization: org, Account: account, MaxWait: 30 * time.Second,
	})
}
