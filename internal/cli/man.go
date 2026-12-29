// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"strings"

	mango "github.com/muesli/mango-cobra"
	"github.com/muesli/roff"
	"github.com/spf13/cobra"
)

// manCommand writes the man page of the whole command tree, which `make man`
// and the release archives package.
func manCommand() *cobra.Command {
	return &cobra.Command{
		Use:                   "man",
		Short:                 "Generates manpages",
		Hidden:                true,
		Args:                  cobra.NoArgs,
		DisableFlagsInUseLine: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root := cmd.Root()
			// The page takes a newline for a paragraph break, and the
			// description's are there to wrap the help.
			root.Long = strings.ReplaceAll(root.Long, "\n", " ")
			page, err := mango.NewManPage(1, root)
			if err != nil {
				return fmt.Errorf("generate the man page: %w", err)
			}
			if _, err := io.WriteString(cmd.OutOrStdout(), page.Build(roff.NewDocument())); err != nil {
				return fmt.Errorf("write the man page: %w", err)
			}
			return nil
		},
	}
}
