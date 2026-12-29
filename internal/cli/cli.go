// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

// Package cli is the passbroker command line: the root command, its global
// flags and exit codes, and a stub for each session command that isn't built
// yet (specs/cli.md).
//
// Nothing here may ask the terminal a question, such as for its colors: an
// agent's pty often never answers, and the command would stall on it.
package cli

import (
	"context"
	"io"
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
	version string
}

// New returns a CLI that reads and writes streams and reports version, the
// build version of the binary it runs in.
func New(streams Streams, version string) *CLI {
	return &CLI{streams: streams, version: version}
}

// Run runs args, the command line without the program name, and returns the
// process exit code. Cancelling ctx interrupts the command, which then exits
// 130.
func (c *CLI) Run(ctx context.Context, args []string) int {
	// cobra reads os.Args when it's given nil.
	if args == nil {
		args = []string{}
	}
	root := newRoot(c.streams, c.version)
	root.SetArgs(args)

	// cobra reaches this hook only once the line has parsed and its arguments
	// are valid, so an error before it is a usage error.
	started := false
	root.PersistentPreRun = markStarted(&started)

	err := root.ExecuteContext(ctx)
	if err != nil {
		printError(c.streams.Err, root, args, started, err)
	}
	return exitCode(ctx, err, started)
}
