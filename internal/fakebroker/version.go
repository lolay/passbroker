// Copyright 2026 Lolay, Inc.
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"fmt"
	"strings"

	"github.com/goccy/go-yaml"
	"golang.org/x/mod/semver"

	"github.com/lolay/passbroker/api/contract"
	"github.com/lolay/passbroker/internal/broker/gen"
)

// compat is compat.yaml: which CLI works with a broker built from this release.
type compat struct {
	Contract   string `yaml:"contract"`
	MinimumCLI string `yaml:"minimumCli"`
}

// loadCompat reads the embedded compat.yaml, with either value overridden.
func loadCompat(contractVersion, minimumCLI string) (compat, error) {
	var c compat
	if err := yaml.Unmarshal(contract.CompatYAML, &c); err != nil {
		return c, fmt.Errorf("read compat.yaml: %w", err)
	}
	if contractVersion != "" {
		c.Contract = contractVersion
	}
	if minimumCLI != "" {
		c.MinimumCLI = minimumCLI
	}
	for name, v := range map[string]string{"contract": c.Contract, "minimumCli": c.MinimumCLI} {
		if !semver.IsValid("v"+v) || semver.Canonical("v"+v) != "v"+v {
			return c, fmt.Errorf("%s %q is not MAJOR.MINOR.PATCH", name, v)
		}
	}
	return c, nil
}

// cliTooOld returns the CLI's version when userAgent names a passbroker older
// than the floor. A version that isn't SemVer, such as an unreleased build's
// `dev` or the shorthand `0.3`, isn't older than anything (specs/session-v1.md
// "Which CLI works with which broker").
func (c compat) cliTooOld(userAgent string) (version string, tooOld bool) {
	product, _, _ := strings.Cut(userAgent, " ")
	version, ok := strings.CutPrefix(product, "passbroker/")
	if !ok || !isSemVer(version) {
		return "", false
	}
	return version, semver.Compare("v"+version, "v"+c.MinimumCLI) < 0
}

// isSemVer reports whether version is MAJOR.MINOR.PATCH, with or without a
// pre-release and a build. The semver package also takes `v1` and `v1.2`, which
// Canonical fills in.
func isSemVer(version string) bool {
	v := "v" + version
	return semver.Canonical(v)+semver.Build(v) == v
}

func (c compat) tooOldDetail(version string) string {
	return fmt.Sprintf("passbroker %s is too old for this broker (%s or later); upgrade: brew upgrade passbroker", version, c.MinimumCLI)
}

func (c compat) tooOldProblem(version string) error {
	e := newProblem(gen.ProblemTypeCLITooOld, c.tooOldDetail(version))
	e.problem.MinimumCli = &c.MinimumCLI
	return e
}

func (c compat) tooOldOAuth(version string) error {
	e := oauthProblem(gen.OAuthErrorErrorCliTooOld, c.tooOldDetail(version))
	e.body.MinimumCli = &c.MinimumCLI
	return e
}
