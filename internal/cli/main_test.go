package cli_test

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lolay/passbroker/internal/buildinfo"
	"github.com/lolay/passbroker/internal/cli"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// TestMain takes the terminal and the environment out of what the tests see,
// so the golden files hold on any machine: fang wraps at a fixed width rather
// than the terminal's, and nothing forces or forbids color.
func TestMain(m *testing.M) {
	// fang's own test override, read once on the first render.
	if err := os.Setenv("__FANG_TEST_WIDTH", "100"); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "setting the help width:", err)
		os.Exit(1)
	}
	for _, key := range []string{"NO_COLOR", "CLICOLOR", "CLICOLOR_FORCE", "TTY_FORCE"} {
		if err := os.Unsetenv(key); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "clearing "+key+":", err)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

// result is what one run of the CLI left behind.
type result struct {
	stdout string
	stderr string
	code   int
}

// run runs the CLI on args with empty standard input and buffers for output.
func run(t *testing.T, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	c := cli.New(cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errOut})
	code := c.Run(t.Context(), args)
	return result{stdout: out.String(), stderr: errOut.String(), code: code}
}

// assertGolden compares got with testdata/<name>, or writes it there under
// -update. A checkout that converted the line endings still matches.
func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		require.NoError(t, os.MkdirAll("testdata", 0o750))
		require.NoError(t, os.WriteFile(path, []byte(got), 0o600))
		return
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, strings.ReplaceAll(string(want), "\r\n", "\n"), got)
}

// stamp sets the buildinfo variables as -ldflags -X would, for one test. The
// calling test can't run in parallel.
func stamp(t *testing.T, version, sha, buildCode string) {
	t.Helper()
	saved := [3]string{buildinfo.Version, buildinfo.Sha, buildinfo.BuildCode}
	t.Cleanup(func() {
		buildinfo.Version, buildinfo.Sha, buildinfo.BuildCode = saved[0], saved[1], saved[2]
	})
	buildinfo.Version, buildinfo.Sha, buildinfo.BuildCode = version, sha, buildCode
}
