package cli_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/cli"
)

func TestRun_Help(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		golden string
		args   []string
	}{
		{"--help", "help.golden", []string{"--help"}},
		{"-h", "help.golden", []string{"-h"}},
		{"help", "help.golden", []string{"help"}},
		{"no arguments", "help.golden", []string{}},
		// cobra would read the test binary's own os.Args for nil.
		{"nil arguments", "help.golden", nil},
		{"a command's --help", "help_start.golden", []string{"start", "--help"}},
		{"help for a command", "help_start.golden", []string{"help", "start"}},
		{"help --no-color", "help.golden", []string{"help", "--no-color"}},
		{"completion without a shell", "help_completion.golden", []string{"completion"}},
	}
	for _, tt := range tests {
		// Not parallel: several write the same golden file under -update.
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, tt.args...)

			assert.Equal(t, 0, got.code)
			assert.Empty(t, got.stderr)
			assertGolden(t, tt.golden, got.stdout)
		})
	}
}

// Not parallel: it stamps the build version.
func TestRun_Version(t *testing.T) {
	stamp(t, "0.1.0", "abc1234", "12")

	for _, arg := range []string{"--version", "-v"} {
		t.Run(arg, func(t *testing.T) {
			got := run(t, arg)

			assert.Equal(t, 0, got.code)
			assert.Empty(t, got.stderr)
			assertGolden(t, "version.golden", got.stdout)
		})
	}
}

func TestRun_NotBuiltYet(t *testing.T) {
	t.Parallel()

	// The command lines specs/cli.md gives, with flags the stubs don't declare.
	for _, line := range []string{
		"status",
		"status --wait --json",
		"start",
		"start gcp github --for 30m --no-wait",
		"--quiet --no-color start gcp",
		"--account alex start gcp",
		"add aws --for 2h",
		"extend --for 1h",
		"end --json",
		"token gcp --for-hook git",
		"config --refresh",
		"serve",
	} {
		t.Run(line, func(t *testing.T) {
			t.Parallel()

			got := run(t, strings.Fields(line)...)

			assert.Equal(t, 3, got.code)
			assert.Empty(t, got.stdout)
			assertGolden(t, "not_built.golden", got.stderr)
		})
	}
}

func TestRun_UsageError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		line string
		want string
	}{
		{"--nope", "unknown flag: --nope\nrun passbroker --help for usage\n"},
		{"statuz", "unknown command \"statuz\" for \"passbroker\"\n\nDid you mean this?\n\tstatus\nrun passbroker --help for usage\n"},
		{"--quiet=maybe status", "invalid argument \"maybe\" for \"--quiet\" flag: must be true or false\nrun passbroker status --help for usage\n"},
		{"help nope", "unknown help topic \"nope\"; run passbroker help\n"},
		{"help start nope", "unknown help topic \"start nope\"; run passbroker help\n"},
		{"man extra", "unknown command \"extra\" for \"passbroker man\"\nrun passbroker man --help for usage\n"},
		{"completion tcsh", "unknown command \"tcsh\" for \"passbroker completion\"\nrun passbroker completion --help for usage\n"},
		{"completion nushell", "unknown command \"nushell\" for \"passbroker completion\"\nrun passbroker completion --help for usage\n"},
		{"completion bash --nope", "unknown flag: --nope\nrun passbroker completion bash --help for usage\n"},
	}
	for _, tt := range tests {
		t.Run(tt.line, func(t *testing.T) {
			t.Parallel()

			got := run(t, strings.Fields(tt.line)...)

			assert.Equal(t, 3, got.code)
			assert.Empty(t, got.stdout)
			assert.Equal(t, tt.want, got.stderr)
		})
	}
}

func TestRun_Interrupted(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out, errOut bytes.Buffer
	c := cli.New(cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errOut})

	code := c.Run(ctx, []string{"status"})

	assert.Equal(t, 130, code)
	assert.Empty(t, out.String())
}

// Not parallel: it forces color through the environment.
func TestRun_NoColor(t *testing.T) {
	t.Setenv("CLICOLOR_FORCE", "1")

	colored := run(t, "--help")
	require.Equal(t, 0, colored.code)
	require.Contains(t, colored.stdout, "\x1b[", "forced color should reach the help")

	t.Run("--no-color", func(t *testing.T) {
		for _, args := range [][]string{{"--no-color", "--help"}, {"--help", "--no-color"}, {"start", "-h", "--no-color"}} {
			got := run(t, args...)

			assert.Equal(t, 0, got.code, args)
			assert.Contains(t, got.stdout, "--quiet", args)
			assert.NotContains(t, got.stdout, "\x1b", args)
		}
	})
	t.Run("NO_COLOR", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")

		got := run(t, "--help")

		assert.Equal(t, 0, got.code)
		assert.Contains(t, got.stdout, "--quiet")
		assert.NotContains(t, got.stdout, "\x1b")
	})
	t.Run("--no-color=false", func(t *testing.T) {
		got := run(t, "--no-color=false", "--help")

		assert.Contains(t, got.stdout, "\x1b[")
	})
}

func TestRun_Completion(t *testing.T) {
	t.Parallel()

	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			got := run(t, "completion", shell)

			assert.Equal(t, 0, got.code)
			assert.Empty(t, got.stderr)
			assert.Contains(t, got.stdout, "passbroker")
			// The script is data: stripping color must not change it.
			assert.Equal(t, got.stdout, run(t, "--no-color", "completion", shell).stdout)
		})
	}
}

// Not parallel: fang's man command writes to os.Stdout, which this swaps.
func TestRun_Man(t *testing.T) {
	var got result
	page := captureStdout(t, func() { got = run(t, "man") })

	assert.Equal(t, 0, got.code)
	assert.Empty(t, got.stderr)
	// The heading carries today's date, so there is no golden file.
	assert.True(t, strings.HasPrefix(page, ".TH PASSBROKER 1 "), "page starts %.40q", page)
	for _, command := range []string{"status", "start", "add", "extend", "end", "token", "config"} {
		assert.Contains(t, page, `\fB`+command+`\fP`)
	}
	assert.NotContains(t, page, `\fBserve\fP`, "serve is hidden")
}

// captureStdout returns what fn writes to os.Stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	orig := os.Stdout
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = orig })

	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	os.Stdout = orig
	require.NoError(t, w.Close())
	return <-done
}
