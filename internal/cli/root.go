package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
)

const flagNoColor = "no-color"

// newRoot builds the command tree. fang adds --version, -v and the hidden man
// command when it runs the tree.
func newRoot(in io.Reader, out, errOut io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:   "passbroker",
		Short: "Lend your logins to an agent session, on your approval",
		// One line: the man page takes a newline for a paragraph break, and
		// help wraps it to the terminal.
		Long: "passbroker lends an agent session your logins at Google Cloud, GitHub, AWS and other providers, " +
			"for a short grant that you approve and can revoke.",
	}
	// The completion command takes its writer from the root when it's built,
	// so the streams are set first.
	root.SetIn(in)
	root.SetOut(out)
	root.SetErr(errOut)
	root.SetVersionTemplate("{{.Name}} {{.Version}}\n")

	flags := root.PersistentFlags()
	flags.Bool("quiet", false, "Only errors and the final summary line")
	flags.Bool(flagNoColor, false, "No color, the same as setting NO_COLOR")

	root.AddCommand(stubCommands()...)
	addHelp(root)
	addCompletion(root)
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
			// Having run, help now has flags, which would mark it "[--flags]"
			// in the root's list and nowhere else; drop them so that "help" and
			// "--help" print the same page.
			if topic == cmd.Root() {
				cmd.ResetFlags()
			}
			return topic.Help()
		}
	}
}

// addCompletion adds cobra's completion command for the four shells
// specs/cli.md names; finding it there, fang doesn't add its nushell one. It's
// made runnable so that an unknown shell is a usage error rather than a page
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
