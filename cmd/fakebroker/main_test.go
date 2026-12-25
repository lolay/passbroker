package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"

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
	require.Contains(t, stderr.String(), "path=/oauth/device_authorization")
	require.NotContains(t, stderr.String(), form.Get("dpop_jkt"))
}

func TestRun_Usage(t *testing.T) {
	t.Parallel()
	for want, lines := range map[int][][]string{
		0:          {{"--help"}},
		exitUsage:  {{"--listen", "0.0.0.0:0"}, {"--listen", "example.com:0"}, {"--listen", "127.0.0.1"}, {"--no-such-flag"}, {"extra"}},
		exitFailed: {{"--listen", "127.0.0.1:99999"}},
	} {
		for _, args := range lines {
			var stderr bytes.Buffer
			require.Equal(t, want, run(t.Context(), args, "/bin/bash", io.Discard, &stderr), "%q", args)
			require.NotEmpty(t, stderr.String())
		}
	}
}
