// Package cli is the passbroker command line. No command is built yet.
package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/lolay/passbroker/internal/buildinfo"
)

// exitNotBuilt is exit code 3, usage or config error, which a command that isn't
// built yet returns (specs/cli.md "Exit codes").
const exitNotBuilt = 3

// Streams are the CLI's standard streams: Out carries data, Err the lines meant
// for people (specs/cli.md "Output").
type Streams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

// CLI runs one passbroker command line.
type CLI struct {
	streams Streams
}

// New returns a CLI that reads and writes streams.
func New(streams Streams) *CLI {
	return &CLI{streams: streams}
}

// Run runs args, the command line without the program name, and returns the
// process exit code.
func (c *CLI) Run(_ context.Context, _ []string) int {
	// A failed write to stderr has nowhere else to be reported.
	_, _ = fmt.Fprintf(c.streams.Err, "passbroker %s: not built yet\n", buildinfo.String())
	return exitNotBuilt
}
