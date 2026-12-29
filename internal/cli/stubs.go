// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"

	"github.com/spf13/cobra"
)

var errNotBuilt = errors.New("not built yet")

// stubCommands returns the session commands roadmap m4 builds. Each takes any
// arguments and flags, its own not being declared yet, and exits 3.
func stubCommands() []*cobra.Command {
	serve := stubCommand("serve", "Keep the live session fresh: started by start, stopped by end")
	serve.Hidden = true
	return []*cobra.Command{
		stubCommand("status", "Where the session stands: what's granted, what you could add"),
		stubCommand("start [provider...]", "Start a session and ask for its first grant"),
		stubCommand("add <provider...>", "Ask for more providers on the live session"),
		stubCommand("extend [provider...]", "Ask for more time"),
		stubCommand("end", "End the session and restore everything it wrote"),
		stubCommand("try", "Check passbroker works here, with a sample approval that grants nothing"),
		stubCommand("token <provider>", "Print a fresh token, for tools without a hook"),
		stubCommand("config", "Show the broker's config as this machine holds it"),
		serve,
	}
}

func stubCommand(use, short string) *cobra.Command {
	return &cobra.Command{
		Use:                use,
		Short:              short,
		Args:               cobra.ArbitraryArgs,
		FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlags: true},
		RunE: func(*cobra.Command, []string) error {
			return &exitError{code: exitUsage, err: errNotBuilt}
		},
	}
}
