// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

func TestRun_ServesUntilStopped(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ listen, shell, prefix string }{
		"fish":       {"127.0.0.1:0", "/opt/homebrew/bin/fish", "set -x PASSBROKER_URL "},
		"bash":       {"127.0.0.1:0", "/bin/bash", "export PASSBROKER_URL="},
		"no shell":   {"127.0.0.1:0", "", "export PASSBROKER_URL="},
		"by a name":  {"localhost:0", "/bin/sh", "export PASSBROKER_URL="},
		"not a fish": {"127.0.0.1:0", "/fish/zsh", "export PASSBROKER_URL="},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			out, stdout := io.Pipe()
			var stderr bytes.Buffer
			exited := make(chan int, 1)
			go func() {
				exited <- run(ctx, []string{"--listen", tt.listen}, tt.shell, stdout, &stderr)
				_ = stdout.Close()
			}()

			lines := bufio.NewScanner(out)
			require.True(t, lines.Scan())
			require.True(t, lines.Scan())
			base, found := strings.CutPrefix(lines.Text(), tt.prefix)
			require.True(t, found, lines.Text())

			address := strings.TrimPrefix(base, "http://")
			resolved, err := net.ResolveTCPAddr("tcp", address) // as listening on a name does
			require.NoError(t, err)
			_, port, err := net.SplitHostPort(address)
			require.NoError(t, err)
			for _, host := range []string{address, resolved.String(), "localhost:" + port} {
				require.Equal(t, http.StatusOK, getConfig(t, resolved.String(), host), host)
			}
			require.Equal(t, http.StatusMisdirectedRequest, getConfig(t, resolved.String(), "example.com:"+port))

			stop()
			require.Equal(t, 0, <-exited)
			require.Empty(t, stderr.String())
		})
	}
}

// getConfig reads the config from address under a Host, and returns the status.
func getConfig(t *testing.T, address, host string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+address+"/session/v1/config", http.NoBody)
	require.NoError(t, err)
	req.Host = host
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	if resp.StatusCode == http.StatusOK {
		var config gen.ConfigEnvelope
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&config))
		require.Equal(t, 300, config.Data.AskSeconds)
	}
	return resp.StatusCode
}

// What a 500 doesn't tell the client goes to stderr, a recovered panic included.
func TestOptions_LogsWhyARequestFailed(t *testing.T) {
	t.Parallel()
	var stderr bytes.Buffer
	opts := options([]string{"http://127.0.0.1:8787"}, &stderr)
	opts.Random = iotest.ErrReader(errors.New("no entropy")) // the broker panics on it
	broker, err := fakebroker.New(opts)
	require.NoError(t, err)

	form := url.Values{
		"client_id": {"passbroker-cli"}, "session_name": {"brave-otter"}, "dpop_jkt": {strings.Repeat("k", 43)},
		"source": {`{"platform":"CLAUDE","repository":"","ref":"","commit":"","host":"vm","os":"linux","arch":"amd64","cliVersion":"0.3.1"}`},
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:8787/oauth/device_authorization", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	broker.ServeHTTP(rec, req)
	require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body)
	require.NotContains(t, rec.Body.String(), "entropy")
	require.Contains(t, stderr.String(), "no entropy")
	require.Contains(t, stderr.String(), `route="POST /oauth/device_authorization"`)
	require.NotContains(t, stderr.String(), form.Get("dpop_jkt"))
}

func TestRun_Usage(t *testing.T) {
	t.Parallel()
	for want, lines := range map[int][][]string{
		0: {{"--help"}},
		exitUsage: {
			{"--listen", "0.0.0.0:0"}, {"--listen", "example.com:0"}, {"--listen", "127.0.0.1"},
			{"--no-such-flag"}, {"extra"}, {"--provider-source", "gcp=gcloud:you@example.com"},
			{"--tls", "--listen", "127.0.0.1"}, {"--tls-name", "fake.test"}, {"--dir", "x"},
			{"--token-ttl", "0s"}, {"--max-grant", "37h"}, {"--max-grant", "1500ms"}, {"--ask-ttl", "0s"},
			{"--config", "nope=1"}, {"--config", "askSeconds=soon"}, {"--config", "askSeconds"},
			{"--ask-ttl", "20s", "--config", "askSeconds=30"},
			{"--listen", "127.0.0.1:0", "--scenario", "sometimes"},
			{"--listen", "127.0.0.1:0", "--not-connected", "gpc"},
			{"--listen", "127.0.0.1:0", "--minimum-cli", "1"},
		},
		exitFailed: {{"--listen", "127.0.0.1:99999"}},
	} {
		for _, args := range lines {
			var stderr bytes.Buffer
			require.Equal(t, want, run(t.Context(), args, "/bin/bash", io.Discard, &stderr), "%q", args)
			require.NotEmpty(t, stderr.String())
		}
	}
}

// running starts the binary and returns its first lines, and stops it when the
// test ends.
func running(t *testing.T, lines int, args ...string) []string {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	out, stdout := io.Pipe()
	var stderr bytes.Buffer
	exited := make(chan int, 1)
	go func() {
		exited <- run(ctx, args, "/bin/bash", stdout, &stderr)
		_ = stdout.Close()
	}()
	t.Cleanup(func() {
		stop()
		require.Equal(t, 0, <-exited, stderr.String())
	})
	scanner := bufio.NewScanner(out)
	got := make([]string, 0, lines)
	for range lines {
		require.True(t, scanner.Scan(), stderr.String())
		got = append(got, scanner.Text())
	}
	return got
}

func TestRun_TLS(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "certs")
	lines := running(t, 4, "--listen", "127.0.0.1:0", "--tls", "--tls-name", "Fake.Test", "--dir", dir)
	base, found := strings.CutPrefix(lines[1], "export PASSBROKER_URL=")
	require.True(t, found, lines[1])
	require.True(t, strings.HasPrefix(base, "https://127.0.0.1:"), base)
	require.Equal(t, "export PASSBROKER_CA_FILE="+filepath.Join(dir, caFile), lines[2])
	u, err := url.Parse(base)
	require.NoError(t, err)
	require.Contains(t, lines[3], "https://fake.test:"+u.Port())

	ca, err := os.ReadFile(filepath.Join(dir, caFile))
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(ca))
	// Every name leads to the one listener, so the certificate's names are what is checked.
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, u.Host)
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	for _, host := range []string{u.Host, "localhost:" + u.Port(), "fake.test:" + u.Port()} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+host+"/session/v1", http.NoBody)
		require.NoError(t, err)
		resp, err := client.Do(req)
		require.NoError(t, err, host)
		var index gen.IndexEnvelope
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&index))
		require.NoError(t, resp.Body.Close())
		require.Equal(t, "https://"+host+"/session/v1/docs", index.Data.Docs)
	}
}

func TestDescribe_EveryAddress(t *testing.T) {
	t.Parallel()
	interfaces := func() ([]net.Addr, error) {
		return []net.Addr{
			&net.IPNet{IP: net.ParseIP("127.0.0.1")}, &net.IPNet{IP: net.ParseIP("192.168.64.1")},
			&net.IPNet{IP: net.ParseIP("fe80::1")}, &net.IPNet{IP: net.ParseIP("2001:db8::1")},
			&net.UnixAddr{Name: "not an address"},
		}, nil
	}
	for _, host := range []string{"", "0.0.0.0", "::"} {
		names, err := certificateNames(host, "::", []string{"mac.local", "LOCALHOST"}, interfaces)
		require.NoError(t, err)
		require.Equal(t, []string{"localhost", "127.0.0.1", "192.168.64.1", "2001:db8::1", "mac.local"}, names, host)
	}
	_, err := certificateNames("0.0.0.0", "::", nil, func() ([]net.Addr, error) { return nil, errors.New("no") })
	require.Error(t, err)
}

func TestParseFlags(t *testing.T) {
	t.Parallel()
	s, err := parseFlags([]string{
		"--scenario", "approve-after=1s", "--scenario", "pause=github", "--not-connected", "databricks,aws",
		"--not-allowed", "azure", "--token-ttl", "30s", "--max-grant", "12h", "--ask-ttl", "20s",
		"--config", "heartbeatSeconds=1", "--config", "failClosedSeconds=999999", "--contract", "1.4.0",
		"--minimum-cli", "0.3.0", "--fake-clock", "--reject-attestation",
	}, io.Discard)
	require.NoError(t, err)
	require.Equal(t, defaultListen, s.listen)
	require.True(t, s.fakeClock)
	require.Equal(t, []string{"approve-after=1s", "pause=github"}, s.broker.Scenarios)
	require.Equal(t, []string{"databricks", "aws"}, s.broker.NotConnected)
	require.Equal(t, []string{"azure"}, s.broker.NotAllowed)
	require.Equal(t, 30*time.Second, s.broker.TokenTTL)
	require.True(t, s.broker.RejectAttestation)
	require.Equal(t, "1.4.0", s.broker.Contract)
	require.Equal(t, "0.3.0", s.broker.MinimumCLI)
	want := fakebroker.DefaultConfig()
	want.MaxGrantSeconds, want.AskSeconds, want.HeartbeatSeconds, want.FailClosedSeconds = 43200, 20, 1, 999999
	require.Equal(t, want, *s.broker.Config)
}

// --fake-clock stands still until the control API moves it.
func TestRun_FakeClock(t *testing.T) {
	t.Parallel()
	lines := running(t, 2, "--listen", "127.0.0.1:0", "--fake-clock")
	base := strings.TrimPrefix(lines[1], "export PASSBROKER_URL=")
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/_fake/clock:advance", strings.NewReader(`{"seconds":60}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestExportLine_QuotesWhatAShellWouldSplit(t *testing.T) {
	t.Parallel()
	require.Equal(t, `export PASSBROKER_CA_FILE='/Users/a b/'\''c/fake-ca.pem'`,
		exportLine("/bin/zsh", "PASSBROKER_CA_FILE", "/Users/a b/'c/fake-ca.pem"))
	require.Equal(t, "set -x PASSBROKER_URL https://[::1]:8787", exportLine("fish", "PASSBROKER_URL", "https://[::1]:8787"))
}

// Trusting the CA of a running fake survives a start that fails.
func TestRun_AFailedStartWritesNoCA(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	running(t, 4, "--listen", "127.0.0.1:0", "--tls", "--dir", dir)
	before, err := os.ReadFile(filepath.Join(dir, caFile))
	require.NoError(t, err)

	fresh := filepath.Join(t.TempDir(), "fresh")
	for _, into := range []string{dir, fresh} {
		var stderr bytes.Buffer
		args := []string{"--listen", "127.0.0.1:0", "--tls", "--dir", into, "--scenario", "sometimes"}
		require.Equal(t, exitUsage, run(t.Context(), args, "/bin/bash", io.Discard, &stderr), stderr.String())
	}
	after, err := os.ReadFile(filepath.Join(dir, caFile))
	require.NoError(t, err)
	require.Equal(t, string(before), string(after))
	require.NoDirExists(t, fresh)
}

// A CA that can't be written stops the start.
func TestRun_CAThatCantBeWritten(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	var stderr bytes.Buffer
	args := []string{"--listen", "127.0.0.1:0", "--tls", "--dir", file}
	require.Equal(t, exitFailed, run(t.Context(), args, "/bin/bash", io.Discard, &stderr))
	require.Contains(t, stderr.String(), file)
}

// Strict clients, such as Python 3.13, refuse a leaf that doesn't name its
// issuer's key.
func TestCertificate_NamesItsAuthorityKey(t *testing.T) {
	t.Parallel()
	server, _, err := certificate([]string{"localhost"}, time.Now())
	require.NoError(t, err)
	require.Len(t, server.Certificate, 2)
	leaf, err := x509.ParseCertificate(server.Certificate[0])
	require.NoError(t, err)
	ca, err := x509.ParseCertificate(server.Certificate[1])
	require.NoError(t, err)
	require.NotEmpty(t, ca.SubjectKeyId)
	require.Equal(t, ca.SubjectKeyId, leaf.AuthorityKeyId)
}

func TestRun_SaysAFlagErrorOnce(t *testing.T) {
	t.Parallel()
	for wrong, args := range map[string][]string{
		"no-such-flag":      {"--no-such-flag"},
		"not field=seconds": {"--config", "askSeconds"},
	} {
		var stderr bytes.Buffer
		require.Equal(t, exitUsage, run(t.Context(), args, "/bin/bash", io.Discard, &stderr))
		require.Equal(t, 1, strings.Count(stderr.String(), wrong), stderr.String())
	}
}
