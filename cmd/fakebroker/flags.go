// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/lolay/passbroker/internal/broker/gen"
	"github.com/lolay/passbroker/internal/fakebroker"
)

// longestGrant is what nothing raises a grant past (specs/session-v1.md "Grant
// length").
const longestGrant = 36 * time.Hour

// settings are what the command line asked for.
type settings struct {
	listen    string
	dir       string
	tlsNames  []string
	broker    fakebroker.Options
	tls       bool
	fakeClock bool
}

// list is a flag that can be repeated, or take several values with commas.
func list(to *[]string) func(string) error {
	return func(v string) error {
		*to = append(*to, strings.Split(v, ",")...)
		return nil
	}
}

// parseFlags reads the command line. It writes the usage to stderr itself, and
// returns flag.ErrHelp for --help.
func parseFlags(args []string, stderr io.Writer) (settings, error) {
	var s settings
	var maxGrant, askTTL time.Duration
	overrides := map[string]int{}

	flags := flag.NewFlagSet("fakebroker", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&s.listen, "listen", defaultListen, "`address` to serve on; loopback unless --tls")
	flags.BoolVar(&s.tls, "tls", false, "serve HTTPS with a certificate written to --dir/"+caFile)
	flags.Func("tls-name", "another `name` or address the certificate names (repeatable)", list(&s.tlsNames))
	flags.StringVar(&s.dir, "dir", "", "`directory` for "+caFile+" (default: passbroker-fake in the user cache directory)")
	flags.Func("scenario", "`name`[=value] to play, such as approve-after=3s (repeatable; default manual)",
		func(v string) error { // not split on commas: each is one scenario
			s.broker.Scenarios = append(s.broker.Scenarios, v)
			return nil
		})
	flags.Func("not-connected", "`providers` the person hasn't connected", list(&s.broker.NotConnected))
	flags.Func("not-allowed", "`providers` no organization allows", list(&s.broker.NotAllowed))
	flags.DurationVar(&s.broker.TokenTTL, "token-ttl", 2*time.Minute, "how long a provider's useless token lasts")
	flags.DurationVar(&maxGrant, "max-grant", 0, "a lower maximum grant for every session, at most 36h")
	flags.DurationVar(&askTTL, "ask-ttl", 0, "how long an ask lives (config askSeconds)")
	flags.Func("config", "`field=seconds` of operation 12's config (repeatable)", func(v string) error {
		field, value, ok := strings.Cut(v, "=")
		n, err := strconv.Atoi(value)
		if !ok || err != nil {
			return errors.New("not field=seconds")
		}
		overrides[field] = n
		return nil
	})
	flags.StringVar(&s.broker.MinimumCLI, "minimum-cli", "", "the oldest CLI `version` accepted (default: compat.yaml's)")
	flags.StringVar(&s.broker.Contract, "contract", "", "the contract `version` to answer with (default: compat.yaml's)")
	flags.BoolVar(&s.fakeClock, "fake-clock", false, "time stands still until POST /_fake/clock:advance moves it")
	flags.BoolVar(&s.broker.RejectAttestation, "reject-attestation", false, "fail every attestation")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return s, err
	} else if err != nil {
		return s, printedError{err}
	}
	if _, _, err := net.SplitHostPort(s.listen); err != nil {
		return s, fmt.Errorf("--listen is not host:port: %w", err)
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })

	switch {
	case flags.NArg() > 0:
		return s, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	case !s.tls && !loopback(s.listen):
		return s, errors.New("--listen takes a loopback address, such as " + defaultListen + ", unless --tls is set")
	case !s.tls && (set["tls-name"] || set["dir"]):
		return s, errors.New("--tls-name and --dir go with --tls")
	case s.broker.TokenTTL <= 0:
		return s, errors.New("--token-ttl must be more than 0")
	case set["max-grant"] && (!wholeSeconds(maxGrant) || maxGrant > longestGrant):
		return s, errors.New("--max-grant must be whole seconds, from 1s to 36h")
	case set["ask-ttl"] && !wholeSeconds(askTTL):
		return s, errors.New("--ask-ttl must be whole seconds, at least 1s")
	}
	for field, named := range map[string]struct {
		flag  string
		value time.Duration
	}{"maxGrantSeconds": {"max-grant", maxGrant}, "askSeconds": {"ask-ttl", askTTL}} {
		if !set[named.flag] {
			continue
		}
		if _, twice := overrides[field]; twice {
			return s, fmt.Errorf("--%s and --config %s set the same value", named.flag, field)
		}
		overrides[field] = int(named.value / time.Second)
	}
	var err error
	s.broker.Config, err = config(overrides)
	return s, err
}

func wholeSeconds(d time.Duration) bool { return d >= time.Second && d%time.Second == 0 }

// config is the default config with these fields set, by their JSON names. Their
// values aren't checked: a test sends one out of range on purpose.
func config(overrides map[string]int) (*gen.Config, error) {
	raw, err := json.Marshal(fakebroker.DefaultConfig())
	if err != nil {
		return nil, fmt.Errorf("write the default config: %w", err)
	}
	fields := map[string]int{}
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("read the default config: %w", err)
	}
	for field, n := range overrides {
		if _, ok := fields[field]; !ok {
			return nil, fmt.Errorf("--config: no field %q", field)
		}
		fields[field] = n
	}
	if raw, err = json.Marshal(fields); err != nil {
		return nil, fmt.Errorf("write the config: %w", err)
	}
	var c gen.Config
	if err = json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("read the config: %w", err)
	}
	return &c, nil
}
