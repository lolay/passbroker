package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/broker/gen"
)

func TestRun_ServesUntilStopped(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	out, stdout := io.Pipe()
	var stderr bytes.Buffer
	exited := make(chan int, 1)
	go func() {
		exited <- run(ctx, []string{"--listen", "127.0.0.1:0"}, stdout, &stderr)
		_ = stdout.Close()
	}()

	lines := bufio.NewScanner(out)
	require.True(t, lines.Scan())
	require.True(t, lines.Scan())
	base, found := strings.CutPrefix(lines.Text(), "set -x PASSBROKER_URL ")
	require.True(t, found)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/session/v1/config", http.NoBody)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	var config gen.ConfigEnvelope
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&config))
	require.NoError(t, resp.Body.Close())
	require.Equal(t, 300, config.Data.AskSeconds)

	stop()
	require.Equal(t, 0, <-exited)
	require.Empty(t, stderr.String())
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
			require.Equal(t, want, run(t.Context(), args, io.Discard, &stderr), "%q", args)
			require.NotEmpty(t, stderr.String())
		}
	}
}
