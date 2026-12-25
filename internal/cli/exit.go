package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"charm.land/fang/v2"
	"github.com/spf13/cobra"
)

// The exit codes used so far (specs/cli.md "Exit codes").
const (
	exitOK          = 0
	exitFailed      = 1
	exitUsage       = 3
	exitInterrupted = 130
)

// exitError is an error that names the code the process exits with.
type exitError struct {
	err  error
	code int
}

func (e *exitError) Error() string { return e.err.Error() }

func (e *exitError) Unwrap() error { return e.err }

// exitCode maps the result of a run to the process's exit code. started says
// whether a command began to run: before that, the only errors are cobra's,
// about the command line.
func exitCode(ctx context.Context, err error, started bool) int {
	if err == nil {
		return exitOK
	}
	if ctx.Err() != nil {
		return exitInterrupted
	}
	if coded, ok := errors.AsType[*exitError](err); ok {
		return coded.code
	}
	if !started {
		return exitUsage
	}
	return exitFailed
}

// errorPrinter returns fang's error handler. It writes the error as plain
// lines, which an agent reads as they are, in place of fang's styled block,
// and names the help to read after a usage error.
func errorPrinter(root *cobra.Command, args []string, started *bool) fang.ErrorHandler {
	return func(w io.Writer, _ fang.Styles, err error) {
		// The person interrupted; there is nothing to tell them.
		if errors.Is(err, context.Canceled) {
			return
		}
		// A failed write to stderr has nowhere else to be reported.
		_, _ = fmt.Fprintln(w, strings.TrimRight(err.Error(), "\n"))
		if *started {
			return
		}
		// Find returns the deepest command it matched, even with an error.
		cmd, _, _ := root.Find(args)
		if cmd == nil {
			cmd = root
		}
		_, _ = fmt.Fprintf(w, "run %s --help for usage\n", cmd.CommandPath())
	}
}
