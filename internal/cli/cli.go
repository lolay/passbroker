// Package cli is the passbroker command line: the root command, its global
// flags and exit codes, and a stub for each session command that isn't built
// yet (specs/cli.md).
package cli

import (
	"context"
	"io"
	"os"

	"charm.land/fang/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/pflag"

	"github.com/lolay/passbroker/internal/buildinfo"
)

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
// process exit code. Cancelling ctx interrupts the command, which then exits
// 130.
//
// The man command, which fang adds, writes to os.Stdout rather than
// Streams.Out.
func (c *CLI) Run(ctx context.Context, args []string) int {
	// cobra reads os.Args when it's given nil.
	if args == nil {
		args = []string{}
	}
	out, errOut := c.streams.Out, c.streams.Err
	if os.Getenv("NO_COLOR") != "" || noColorFlag(args) {
		out, errOut = plainWriter(out), plainWriter(errOut)
	}

	root := newRoot(c.streams.In, out, errOut)
	root.SetArgs(args)

	// cobra reaches this hook only once the line has parsed and its arguments
	// are valid, so an error before it is a usage error.
	started := false
	root.PersistentPreRun = markStarted(&started)

	err := fang.Execute(ctx, root,
		fang.WithVersion(buildinfo.String()),
		fang.WithErrorHandler(errorPrinter(root, args, &started)),
	)
	return exitCode(ctx, err, started)
}

// noColorFlag reports whether args ask for --no-color. It reads them ahead of
// cobra because the writers have to be chosen before fang renders --help,
// which runs no command hook.
func noColorFlag(args []string) bool {
	flags := pflag.NewFlagSet("", pflag.ContinueOnError)
	flags.ParseErrorsAllowlist.UnknownFlags = true
	flags.SetOutput(io.Discard)
	noColor := flags.Bool(flagNoColor, false, "")
	// Declared so that -h doesn't stop the parse.
	flags.BoolP("help", "h", false, "")
	// cobra parses the line again and reports what's wrong with it.
	_ = flags.Parse(args)
	return *noColor
}

// plainWriter returns a writer that drops every ANSI escape sequence before
// writing to w. NO_COLOR alone isn't enough: fang's own detection keeps bold
// and resets, and CLICOLOR_FORCE overrides it.
func plainWriter(w io.Writer) io.Writer {
	return &colorprofile.Writer{Forward: w, Profile: colorprofile.NoTTY}
}
