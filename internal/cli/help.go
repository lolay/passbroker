// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// cobra's template functions are global, so this one is added once.
var addFlagUsages = sync.OnceFunc(func() { cobra.AddTemplateFunc("flagUsages", flagUsages) })

// listFlagsPlainly makes root, and every command under it, list its flags by
// name alone. pflag writes "[=true|false]" after each boolean one, which buries
// the names.
func listFlagsPlainly(root *cobra.Command) {
	addFlagUsages()
	root.SetUsageTemplate(strings.NewReplacer(
		".LocalFlags.FlagUsages", "(flagUsages .LocalFlags)",
		".InheritedFlags.FlagUsages", "(flagUsages .InheritedFlags)",
	).Replace(root.UsageTemplate()))
}

// flagUsages is pflag's own list of flags, with each boolean one shown as a
// kind pflag adds nothing to. The columns stay pflag's.
func flagUsages(flags *pflag.FlagSet) string {
	shown := pflag.NewFlagSet("", pflag.ContinueOnError)
	flags.VisitAll(func(f *pflag.Flag) {
		plain := *f
		if plain.Value.Type() == "bool" {
			plain.Value = shownAsBool{plain.Value}
		}
		shown.AddFlag(&plain)
	})
	return shown.FlagUsages()
}

// shownAsBool is a boolean flag's value, for listing only.
type shownAsBool struct{ pflag.Value }

func (shownAsBool) Type() string { return "boolfunc" }
