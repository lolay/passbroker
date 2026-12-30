// Copyright 2026 Lolay, Inc.
// SPDX-License-Identifier: Apache-2.0

package fakebroker_test

import (
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	passbroker "github.com/lolay/passbroker/api/contract"
	"github.com/lolay/passbroker/api/internal/fakebroker"
	"github.com/lolay/passbroker/internal/broker/gen"
)

func TestListProviders(t *testing.T) {
	t.Parallel()
	got := newServer(t, fakebroker.Options{}).get(t, "/session/v1/providers")
	require.Equal(t, "public, max-age=3600", got.header.Get("Cache-Control"))
	var ids []string
	for _, p := range read[gen.ProviderListEnvelope](got, http.StatusOK).Data {
		ids = append(ids, p.ID)
		require.NotEmpty(t, p.Deliveries)
		require.LessOrEqual(t, p.MaxGrantSeconds, 129600)
	}
	require.Equal(t, []string{"gcp", "github", "aws", "azure", "databricks", "fake"}, ids)
}

func TestGetConfig(t *testing.T) {
	t.Parallel()
	got := newServer(t, fakebroker.Options{}).get(t, "/session/v1/config")
	require.Contains(t, got.header.Get("Cache-Control"), "max-age=")
	require.Equal(t, gen.ConfigEnvelope{Data: gen.Config{
		AskSeconds: 300, SignupAskSeconds: 900, PollIntervalSeconds: 5, DefaultGrantSeconds: 1800, MaxGrantSeconds: 129600,
		AccessTokenSeconds: 600, HeartbeatSeconds: 15, StaleSeconds: 45, FallbackPollSeconds: 15, FailClosedSeconds: 120, MaxWaitSeconds: 30,
	}}, read[gen.ConfigEnvelope](got, http.StatusOK))
	require.Contains(t, string(got.body), `"meta":{}`)
}

func TestDocs(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	index := read[gen.IndexEnvelope](s.get(t, "/session/v1"), http.StatusOK).Data
	require.Equal(t, gen.ContractIndex{
		Openapi: s.url + "/session/v1/openapi.json", Docs: s.url + "/session/v1/docs",
		OauthMetadata: s.url + "/.well-known/oauth-authorization-server",
	}, index)
	req := request(t, http.MethodGet, s.url+"/session/v1", "", "")
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	browser := s.send(t, req)
	require.Equal(t, http.StatusSeeOther, browser.status)
	require.Equal(t, "/session/v1/docs", browser.header.Get("Location"))

	doc := s.get(t, "/session/v1/openapi.json")
	require.Equal(t, "application/json", doc.header.Get("Content-Type"))
	var tree struct {
		OpenAPI string `json:"openapi"`
	}
	require.NoError(t, json.Unmarshal(doc.body, &tree))
	require.Equal(t, "3.1.0", tree.OpenAPI)

	page := s.get(t, "/session/v1/docs")
	require.Equal(t, http.StatusOK, page.status)
	require.Contains(t, page.header.Get("Content-Type"), "text/html")
	require.Contains(t, page.header.Get("Content-Security-Policy"), "default-src 'none'")
	ids := regexp.MustCompile(`operationId: (\w+)`).FindAllSubmatch(passbroker.OpenAPIYAML, -1)
	require.Len(t, ids, 17)
	for _, id := range ids {
		require.Contains(t, string(page.body), `<section id="`+string(id[1])+`">`)
	}
}

// Every operation in the document has a route: with no credential each answers as
// itself, never with the router's 404 or 405.
func TestRoutes_CoverTheDocument(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	var tree struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	require.NoError(t, json.Unmarshal(s.get(t, "/session/v1/openapi.json").body, &tree))
	for path, item := range tree.Paths {
		for method := range item {
			if method == "parameters" {
				continue
			}
			target := strings.NewReplacer("{askId}", "x", "{provider}", "gcp").Replace(path)
			got := s.send(t, request(t, strings.ToUpper(method), s.url+target, "", ""))
			require.Contains(t, []int{200, 400, 401}, got.status, "%s %s", method, path)
		}
	}
}

func TestUnknownRoutes(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	for _, path := range []string{"/", "/session/v2", "/session/v1/", "/session/v1/session/grants", "/_fake/nothing"} {
		s.get(t, path).problem(http.StatusNotFound, gen.ProblemTypeAboutBlank)
	}
	got := s.get(t, "/oauth/token")
	got.problem(http.StatusMethodNotAllowed, gen.ProblemTypeAboutBlank)
	require.Equal(t, "POST", got.header.Get("Allow"))
}

func TestVersions(t *testing.T) {
	t.Parallel()
	file, err := os.ReadFile("../../contract/compat.yaml")
	require.NoError(t, err)
	contract := regexp.MustCompile(`(?m)^contract: (\S+)$`).FindSubmatch(file)
	minimum := regexp.MustCompile(`(?m)^minimumCli: (\S+)$`).FindSubmatch(file)
	shipped := newServer(t, fakebroker.Options{})
	require.Equal(t, string(contract[1]), shipped.get(t, "/session/v1/config").header.Get("Passbroker-Contract"))

	ask := func(s *server, method, path, agent string) *reply {
		req := request(t, method, s.url+path, "", "")
		req.Header.Set("User-Agent", agent)
		return s.send(t, req)
	}
	require.Equal(t, 200, ask(shipped, http.MethodGet, "/session/v1/config", "passbroker/"+string(minimum[1])).status)
	require.Equal(t, 400, ask(shipped, http.MethodGet, "/session/v1/config", "passbroker/0.0.1").status)

	s := newServer(t, fakebroker.Options{Contract: "1.4.0", MinimumCLI: "0.3.0"})
	for _, agent := range []string{
		"passbroker/0.3.0 session-v1/1.4.0", "passbroker/0.10.0", "passbroker/1.0.0-rc.1", "passbroker/0.3.0+abc1234",
		"passbroker/dev session-v1/1.4.0", "passbroker/", "passbroker/0", "passbroker/0.0", "passbroker/v0.1.0", "curl/8.0", "other passbroker/0.1.0", "",
	} {
		got := ask(s, http.MethodGet, "/session/v1/config", agent)
		require.Equal(t, http.StatusOK, got.status, agent)
		require.Equal(t, "1.4.0", got.header.Get("Passbroker-Contract"))
	}
	for _, agent := range []string{"passbroker/0.2.4 session-v1/1.0.0", "passbroker/0.3.0-rc.1", "passbroker/0.2.99+x"} {
		// Before anything else: the credential, the method and the path included.
		for _, route := range []struct{ method, path string }{
			{http.MethodGet, "/session/v1/config"},
			{http.MethodGet, sessionPath},
			{http.MethodDelete, "/session/v1/nothing"},
			{http.MethodGet, "/session/v1"},
		} {
			p := ask(s, route.method, route.path, agent).problem(http.StatusBadRequest, gen.ProblemTypeCLITooOld)
			require.Equal(t, "0.3.0", *p.MinimumCli)
			require.Contains(t, *p.Detail, "upgrade")
		}
		for _, route := range []struct{ method, path string }{
			{http.MethodPost, "/oauth/device_authorization"},
			{http.MethodPost, "/oauth/token"},
			{http.MethodPost, "/oauth/revoke"},
			{http.MethodGet, "/.well-known/oauth-authorization-server"},
		} {
			e := ask(s, route.method, route.path, agent).oauthError(http.StatusBadRequest, gen.OAuthErrorErrorCliTooOld)
			require.Equal(t, "0.3.0", *e.MinimumCli)
		}
	}
}

// A body past the limit closes the connection, so the rest of it isn't read.
func TestBodies_ALongOneClosesTheConnection(t *testing.T) {
	t.Parallel()
	s := newServer(t, fakebroker.Options{})
	req := request(t, http.MethodPost, s.url+"/oauth/device_authorization",
		"application/x-www-form-urlencoded", "a="+strings.Repeat("a", 65<<10))
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.True(t, resp.Close)
}
