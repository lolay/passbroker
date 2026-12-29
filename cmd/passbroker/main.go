// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

// Command passbroker lends your logins to an agent session, on your approval.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/lolay/passbroker/internal/buildinfo"
	"github.com/lolay/passbroker/internal/cli"
)

func main() {
	os.Exit(run())
}

// run wires the CLI to the process. It returns rather than exits, so the
// signal handler is released first.
func run() int {
	// Ctrl-C and SIGTERM cancel the context, and the run exits 130.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A second signal gets the default behavior, so a command that isn't
	// watching the context can still be stopped.
	context.AfterFunc(ctx, stop)

	c := cli.New(cli.Streams{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}, buildinfo.String())
	return c.Run(ctx, os.Args[1:])
}
