// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runsAsCLI, set in the environment, makes the test binary be passbroker, so a
// test can run the command as a process of its own.
const runsAsCLI = "PASSBROKER_TEST_RUN_AS_CLI"

func TestMain(m *testing.M) {
	if os.Getenv(runsAsCLI) != "" {
		os.Exit(run())
	}
	os.Exit(m.Run())
}

// An agent's pty often has nothing behind it that answers a terminal query, so
// passbroker must not ask one: it would wait, and leave the unanswered question
// in the output.
func TestRun_TerminalThatNeverAnswers(t *testing.T) {
	t.Parallel()

	// A terminal library gives up on an unanswered query after 2 s or more; a run
	// without one takes a fraction of this even on a loaded machine.
	const stalled = 1500 * time.Millisecond

	tests := []struct {
		name string
		want string
		args []string
		code int
	}{
		{name: "--help", args: []string{"--help"}, want: "passbroker [command]"},
		// An unstamped build, as the test binary is.
		{name: "--version", args: []string{"--version"}, want: "passbroker dev\n"},
		{name: "a command's --help", args: []string{"start", "--help"}, want: "passbroker start"},
		{name: "a bad command", args: []string{"statuz"}, code: 3, want: `unknown command "statuz"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], tt.args...)
			// A terminal that claims color and queries, and nothing else that
			// would keep a library from asking it. A race build otherwise sleeps
			// a second as it exits.
			cmd.Env = []string{runsAsCLI + "=1", "TERM=xterm-256color", "HOME=" + t.TempDir(), "GORACE=atexit_sleep_ms=0"}

			started := time.Now()
			terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
			require.NoError(t, err)
			t.Cleanup(func() { _ = terminal.Close() })

			// The other end only reads. The copy ends, with an error on Linux,
			// once the command has closed the terminal.
			var out bytes.Buffer
			_, _ = io.Copy(&out, terminal)
			err = cmd.Wait()
			took := time.Since(started)

			if tt.code == 0 {
				require.NoError(t, err, "%q", out.String())
			}
			assert.Equal(t, tt.code, cmd.ProcessState.ExitCode())
			assert.Less(t, took, stalled, "the command waited on the terminal")
			assert.NotContains(t, out.String(), "\x1b", "an escape sequence, such as a query for the terminal's colors")
			assert.Contains(t, strings.ReplaceAll(out.String(), "\r\n", "\n"), tt.want)
		})
	}
}

// What the linker stamps, as `make build` and a release do, is what --version
// says.
func TestBuild_ReportsTheStampedVersion(t *testing.T) {
	t.Parallel()

	const pkg = "github.com/lolay/passbroker/internal/buildinfo."
	binary := filepath.Join(t.TempDir(), "passbroker")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary,
		"-ldflags", "-X "+pkg+"Version=9.8.7 -X "+pkg+"Sha=abc1234 -X "+pkg+"BuildCode=42", ".")
	out, err := build.CombinedOutput()
	require.NoError(t, err, "%s", out)

	version, err := exec.CommandContext(t.Context(), binary, "--version").Output()
	require.NoError(t, err)
	assert.Equal(t, "passbroker 9.8.7+abc1234 (42)\n", string(version))
}
