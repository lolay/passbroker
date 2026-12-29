// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

const flagNoColor = "no-color"

// newRoot builds the command tree. cobra adds --version and -v to a root that
// has a Version.
func newRoot(streams Streams, version string) *cobra.Command {
	root := &cobra.Command{
		Use:   "passbroker",
		Short: "Lend your logins to an agent session, on your approval",
		// Wrapped here, as cobra prints it as it is.
		Long: "passbroker lends an agent session your logins at Google Cloud, GitHub, AWS and\n" +
			"other providers, for a short grant that you approve and can revoke.",
		Version: version,
		// Run prints the error itself, as plain lines.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	// The completion command takes its writer from the root when it's built,
	// so the streams are set first.
	root.SetIn(streams.In)
	root.SetOut(streams.Out)
	root.SetErr(streams.Err)
	root.SetVersionTemplate("{{.Name}} {{.Version}}\n")

	flags := root.PersistentFlags()
	flags.Bool("quiet", false, "Only errors and the final summary line")
	flags.Bool(flagNoColor, false, "No color, the same as setting NO_COLOR")

	root.AddCommand(stubCommands()...)
	root.AddCommand(manCommand())
	addHelp(root)
	addCompletion(root)
	listFlagsPlainly(root)
	return root
}

// markStarted returns the hook that records that a command began to run.
func markStarted(started *bool) func(*cobra.Command, []string) {
	return func(*cobra.Command, []string) { *started = true }
}

// addHelp makes an unknown help topic a usage error, where cobra's own help
// command prints the usage and exits 0.
func addHelp(root *cobra.Command) {
	root.InitDefaultHelpCmd()
	for _, help := range root.Commands() {
		if help.Name() != "help" {
			continue
		}
		help.Run = nil
		help.RunE = func(cmd *cobra.Command, args []string) error {
			topic, rest, err := cmd.Root().Find(args)
			if err != nil || len(rest) > 0 {
				return &exitError{
					code: exitUsage,
					err: fmt.Errorf("unknown help topic %q; run %s help",
						strings.Join(args, " "), cmd.Root().Name()),
				}
			}
			// cobra adds these when a command runs, and help lists them.
			topic.InitDefaultHelpFlag()
			topic.InitDefaultVersionFlag()
			return topic.Help()
		}
	}
}

// addCompletion adds cobra's completion command for the four shells
// specs/cli.md names. It's made runnable so that an unknown shell is a usage error rather than a page
// of help and exit 0.
func addCompletion(root *cobra.Command) {
	root.InitDefaultCompletionCmd()
	for _, completion := range root.Commands() {
		if completion.Name() != "completion" {
			continue
		}
		completion.RunE = func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		}
	}
}
