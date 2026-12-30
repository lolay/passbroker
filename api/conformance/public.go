// Copyright 2026 Lolay, Inc.
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	passbroker "github.com/lolay/passbroker/api/contract"
	"github.com/lolay/passbroker/internal/broker/gen"
)

// public is what takes no credential: the catalog, the config, the contract's
// own docs and the OAuth metadata.
func (s *suite) public(t *testing.T) {
	t.Run("catalog", func(t *testing.T) {
		r := s.get(t, "/session/v1/providers")
		require.Contains(t, r.header.Get("Cache-Control"), "max-age=")
		var ids []string
		for _, p := range read[gen.ProviderListEnvelope](t, r, http.StatusOK).Data {
			ids = append(ids, p.ID)
			require.LessOrEqual(t, p.MaxGrantSeconds, 129600, p.ID)
		}
		require.Subset(t, ids, s.target.Providers[:])
	})

	t.Run("config", func(t *testing.T) {
		r := s.get(t, "/session/v1/config")
		require.Contains(t, r.header.Get("Cache-Control"), "max-age=")
		c := read[gen.ConfigEnvelope](t, r, http.StatusOK).Data
		for name, v := range map[string]int{
			"askSeconds": c.AskSeconds, "signupAskSeconds": c.SignupAskSeconds, "pollIntervalSeconds": c.PollIntervalSeconds,
			"defaultGrantSeconds": c.DefaultGrantSeconds, "maxGrantSeconds": c.MaxGrantSeconds,
			"accessTokenSeconds": c.AccessTokenSeconds, "heartbeatSeconds": c.HeartbeatSeconds, "staleSeconds": c.StaleSeconds,
			"fallbackPollSeconds": c.FallbackPollSeconds, "failClosedSeconds": c.FailClosedSeconds, "maxWaitSeconds": c.MaxWaitSeconds,
		} {
			require.Positive(t, v, name)
		}
		require.LessOrEqual(t, c.MaxGrantSeconds, 129600)
	})

	t.Run("docs", func(t *testing.T) {
		index := read[gen.IndexEnvelope](t, s.get(t, "/session/v1"), http.StatusOK).Data
		require.Equal(t, s.target.BaseURL+"/session/v1/openapi.json", index.Openapi)
		require.Equal(t, s.target.BaseURL+"/session/v1/docs", index.Docs)
		require.Equal(t, s.target.BaseURL+"/.well-known/oauth-authorization-server", index.OauthMetadata)

		browser := s.request(t, http.MethodGet, "/session/v1", "", "")
		browser.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
		r := s.send(t, browser)
		require.Equal(t, http.StatusSeeOther, r.status)
		require.True(t, strings.HasSuffix(r.header.Get("Location"), "/session/v1/docs"), r.header.Get("Location"))

		document := s.get(t, "/session/v1/openapi.json")
		var tree struct {
			OpenAPI string `json:"openapi"`
		}
		require.Equal(t, http.StatusOK, document.status)
		require.NoError(t, json.Unmarshal(document.body, &tree))
		require.True(t, strings.HasPrefix(tree.OpenAPI, "3.1"), tree.OpenAPI)

		page := s.get(t, "/session/v1/docs")
		require.Equal(t, http.StatusOK, page.status)
		require.Contains(t, page.header.Get("Content-Type"), "text/html")
	})

	t.Run("OAuth metadata", func(t *testing.T) {
		m := s.endpoints
		require.Equal(t, s.target.BaseURL, m.Issuer)
		require.Equal(t, s.target.BaseURL+"/oauth/device_authorization", m.DeviceAuthorizationEndpoint)
		require.Equal(t, s.target.BaseURL+"/oauth/token", m.TokenEndpoint)
		require.Equal(t, s.target.BaseURL+"/oauth/revoke", m.RevocationEndpoint)
		require.Subset(t, m.GrantTypesSupported, []string{deviceGrant, "refresh_token"})
		require.Equal(t, []string{"none"}, m.ResponseTypesSupported)
		require.Equal(t, []string{"none"}, m.TokenEndpointAuthMethodsSupported)
	})
}

// suiteContract is the contract version this suite was built from.
func suiteContract(t *testing.T) string {
	t.Helper()
	var compat struct {
		Contract string `yaml:"contract"`
	}
	require.NoError(t, yaml.Unmarshal(passbroker.CompatYAML, &compat))
	return compat.Contract
}

// versions is "Which CLI works with which broker": the broker refuses an older
// CLI, and says its own version on every answer, a failed one included.
func (s *suite) versions(t *testing.T) {
	const oldest, newest = "passbroker/0.0.1 session-v1/1.0.0", "passbroker/999.0.0 session-v1/1.0.0"
	from := func(t *testing.T, method, target, agent string) *reply {
		t.Helper()
		req := s.request(t, method, target, "application/x-www-form-urlencoded", "")
		req.Header.Set("User-Agent", agent)
		return s.send(t, req)
	}

	// The suite tests what each minor up to its own added, so a broker that passes
	// says at least that one: a CLI names a lower one under a failed call's error.
	t.Run("the broker declares the contract this suite tests", func(t *testing.T) {
		theirs, ours := "v"+s.get(t, "/session/v1/config").header.Get("Passbroker-Contract"), "v"+suiteContract(t)
		require.Equal(t, semver.Major(ours), semver.Major(theirs))
		require.GreaterOrEqual(t, semver.Compare(semver.MajorMinor(theirs), semver.MajorMinor(ours)), 0,
			"the broker says %s, and this suite tests %s", theirs, ours)
	})

	// The answer a CLI gets from a broker too old to have what it asks for. Like
	// every answer, it has to carry Passbroker-Contract.
	t.Run("an operation it doesn't have is a 404 with its version", func(t *testing.T) {
		m := s.active(t)
		r := m.call(t, http.MethodGet, sessionPath+"/no-such-operation", "")
		require.Equal(t, http.StatusNotFound, r.status, "%s", r.body)
	})

	t.Run("an older CLI is refused", func(t *testing.T) {
		p := problem(t, from(t, http.MethodGet, "/session/v1/config", oldest), http.StatusBadRequest, gen.ProblemTypeCLITooOld)
		require.NotNil(t, p.MinimumCli)
		require.True(t, semver.IsValid("v"+*p.MinimumCli), *p.MinimumCli)
		for _, endpoint := range []string{s.endpoints.DeviceAuthorizationEndpoint, s.endpoints.TokenEndpoint, s.endpoints.RevocationEndpoint} {
			e := oauthError(t, from(t, http.MethodPost, endpoint, oldest), http.StatusBadRequest, gen.OAuthErrorErrorCliTooOld)
			require.Equal(t, p.MinimumCli, e.MinimumCli)
		}
	})

	t.Run("a new one, a dev build and another client are not", func(t *testing.T) {
		for _, agent := range []string{newest, "passbroker/dev session-v1/1.0.0", "curl/8.0"} {
			r := from(t, http.MethodGet, "/session/v1/config", agent)
			require.Equal(t, http.StatusOK, r.status, "%s: %s", agent, strconv.Quote(string(r.body)))
		}
	})
}
