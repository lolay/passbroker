# Stretch A: scaffold, release pipeline, contract and fake broker

Status: draft, 2026-12-11. Next: the Owner's review and the walk of the open questions. Owner: needed, approval.
Run branch: `run/stretch-a`
Root: none yet
Handle: dipper
Budget: about $40 for the run (API-equivalent). Spent: none.
Optimize: unattended (proposed, Q1)

## Goal

Stretch A of the hosted broker's roadmap, this repo's half: close m1 (H1 recorded),
then [roadmap.md](roadmap.md) m2 (scaffold and release pipeline) and m3 (contract and
fake broker), stacked, every PR merge-ready. It ends at the S2 sitting, held with the
private repo's run, where the Owner merges the stack, dispatches Release `v0.1.0`, then
`v0.2.0` once the contract PR is in (H2). The private repo's half runs on its own root
and never messages this one.

Not in this run: the installs from all three channels and `v0.2.0` itself (the Owner
dispatches both at S2; their checks run in CI after), m4.

## End state

Known: yes
Where this goes: roadmap m4 to m8; next, m4 (session steps on the fake) as Stretch B,
on the `v0.2.0` tag the hosted broker also pins (H2).
Reuse goals: m4's CLI steps use m3's generated types and client against the fake;
m5's real-token sources plug into the fake's provider interface; the hosted broker
runs `conformance/` against itself.
Built for it now (under ~10% extra): `internal/i18n`'s English bundle is m4's, not
here; the fake's `Clock` and provider source as interfaces m5 extends; every m4 command
as a stub that exits `3` (m2.s3).
Deferred, with trigger: signing (cosign, SBOM, notarization, Authenticode) until m8,
the launchable bar; `.deb` and `.rpm` until m8.

## Shape

Creates:
- `go.mod`, `go.sum`, `.go-version`: the module `github.com/lolay/passbroker`
- `cmd/passbroker/main.go`: the composition root
- `internal/cli/`, `internal/buildinfo/`: the root command and version string
- `LICENSE`, `SECURITY.md`, `CONTRIBUTING.md`, `.gitignore`: repo baseline
- `Makefile`, `Makefile.md`, `triage.yaml`, `.golangci.yml`: standard verbs, doctor, lint set
- `.github/workflows/ci.yml`, `release.yml`, `publish.yml`: CI on drafts too, release, publish
- `version.txt`, `.changelog/README.md`, `scripts/bump_version.py`, `scripts/changelog.py`: versioning
- `.goreleaser.yaml`, `scripts/publish-formula.sh`, `passbroker.rb.tmpl`, `scripts/publish-scoop.sh`, `passbroker.json.tmpl`: six targets, tap and bucket (ghx's, renamed)
- `specs/releasing.md`: how a release is cut here
- `internal/cli/testdata/` golden files for `--help` and `--version`
- `openapi/session-v1.yaml`: the public contract as a file
- `internal/broker/gen/`: generated types (`oapi-codegen`, types only)
- `.spectral.yaml` (guess; or redocly's config): contract lint
- `internal/fakebroker/`: the fake broker
- `cmd/fakebroker/main.go`: its binary
- `conformance/`: the suite and its `Person` interface
Modifies:
- `README.md`, `AGENTS.md`, `specs/session-v1.md`, `specs/cli.md`, `specs/fake-broker.md`, `specs/roadmap.md`

## Execution

Recommended: personal-plan-orchestrate, Opus high (rule 2): 7 PRs in two stacks on
one base, hours of unattended work before S2. 8 executable steps (1 deep, 6 exec, 1
fast), all Linux, no head.

Runner-up: none. Seven PRs, four of them stacked, is more than one session's context.

## PRs

| # | PR | Branch | Base | Steps | Tier, risk | State | Driver |
|---|---|---|---|---|---|---|---|
| 1 | - | `feature/m1-h1-approved` | `main` | m1.s2 | `[skim]` | - | |
| 2 | - | `feature/m2-baseline-ci` | `main` | m2.s1, m2.s2 | `[check]` | - | |
| 3 | - | `feature/m2-root-command` | `feature/m2-baseline-ci` | m2.s3 | `[check]` | - | |
| 4 | - | `feature/m2-release` | `feature/m2-baseline-ci` | m2.s4 | `[check]` | - | |
| 5 | - | `feature/m3-openapi` | `feature/m2-baseline-ci` | m3.s1 | `[study]` | - | |
| 6 | - | `feature/m3-fake-core` | `feature/m3-openapi` | m3.s2 | `[check]` `[security]` | - | |
| 7 | - | `feature/m3-person-conformance` | `feature/m3-fake-core` | m3.s3, m3.s4 | `[check]` | - | |

Native stacks: 2, 5, 6, 7 (four layers, the limit) and 2, 3 and 2, 4 beside it.

Merge forecast (`lolay/passbroker`: `Merge deploys: nothing`, `Merge prose rules: none`):

- PR 1: root: `[skim]`, specs only. Undo: revert the squash.
- PR 2: Owner at S2: CI floor (`.github/workflows/ci.yml`), dependencies floor (`go.mod`), agent rules if `AGENTS.md`'s map changes. Undo: revert the squash.
- PR 3: Owner at S2: dependencies floor (`go.mod`: cobra, fang). Undo: revert the squash.
- PR 4: Owner at S2: release floor (`release.yml`, `publish.yml`, `.goreleaser.yaml`, `version.txt`). Undo: revert the squash; a published `v0.1.0` stays published.
- PR 5: Owner at S2: `[study]`, schema floor (`openapi/`). Once tagged it is public and consumed (H2). Undo: revert before `v0.2.0`; after it, a new tag.
- PR 6: Owner at S2: `[security]` (DPoP and the device grant), dependencies floor (`go.mod`). Undo: revert the squash.
- PR 7: root, once PR 6 has merged and PR 7 has restacked, if it adds no module: `[check]`, no floor path. Undo: revert the squash.
- **Owner-held bases cost no stretch.** Everything after PR 2 sits on it, and PR 7 on PR 6, but nothing later in this run needs merged code: m4 is Stretch B, after S2 merges the stack and cuts `v0.2.0`.

2 of 7 PRs forecast to merge by the root.

## Decision log

None yet.

## Deviations

None yet.

## Check-in queue

None yet.

## Steps

### ⬜ m1 - Design specs closed (H1 recorded)

#### ⬜ s1 - Sitting S1: Preflight
Trigger: the run's start.
Unblocks: nothing in this run is held; m2.s4's release check waits for S2 anyway.

Items:

- the walk of this file's open questions;
- the root's privileged calls allowed in the root's permission mode (`gh pr merge` behind the merge gate, `create_session`, `archive_session`, scheduled wakes);
- by hand (on the private repo's S1 page): `RELEASE_TAG_PAT`, `HOMEBREW_TAP_TOKEN`, `SCOOP_BUCKET_TOKEN` on this repo's `release` environment, needed by S2's dispatch.

#### ⬜ s2 - [fast] Record H1 in the specs

PR 1. Set the Status line of `session-v1.md`, `cli.md`, `fake-broker.md` and
`roadmap.md` to `approved 2026-12-11` (H1's gate check); record Q2's answer under
session-v1.md's decisions; mark roadmap m1 `✅`. Fix the drift lolay/passbroker#1
listed: session-v1.md's "Nine operations" (there are 11) and the Connect appendix's
missing mapping for them; session-v1.md calling `openapi/session-v1.yaml` the source
of truth before it exists (say it is from m3); cli.md's `--no-qr`, `--verbose` and
`--for-hook` added to the Commands synopsis and global flags; cli.md's "if session-v1
Q1 is REST". Check: relative links resolve.

### ⬜ m2 - Scaffold and release pipeline

Roadmap m2: `brew`, `scoop` and the GitHub release can each deliver a `passbroker` that
prints its version and help, once the Owner dispatches `v0.1.0` at S2.

#### ⬜ s1 - [exec] Repo baseline

PR 2. Roadmap m2.s1 as written: `go.mod` (`github.com/lolay/passbroker`, Go per
`.go-version`), `cmd/passbroker/main.go` as the composition root,
`internal/{cli,buildinfo}`, `LICENSE` (Apache-2.0), `README.md` (one screen, install
lines), `SECURITY.md`, `CONTRIBUTING.md`, `.gitignore` (`.scratch/`, `.triage/`, `dist/`);
check the `AGENTS.md` docs map. Check: `go build ./...`.

#### ⬜ s2 - [exec] Makefile, doctor and CI

PR 2. Roadmap m2.s2 as written. golangci-lint, govulncheck and oapi-codegen as `go
tool` entries in `go.mod`, so the doctor checks only Go, git and goreleaser. `ci.yml` on
pull requests, drafts included, running `make ci` and `make doctor STRICT=1`. Check:
CI green on the PR.

#### ⬜ s3 - [exec] Root command

PR 3. Roadmap m2.s3 as written: cobra and fang root, `--version` in the
`passbroker 0.1.0+abc1234 (12)` form, `help`, `completion`, `man`, `--quiet`,
`--no-color`, every m4 command a stub exiting `3` with `not built yet`, exit-code
plumbing and `signal.NotifyContext` (`130`). Check: `make test` with golden tests for
`--help` and `--version`.

#### ⬜ s4 - [exec] Release and publish

PR 4. Roadmap m2.s4 as written, ported from ghx with names changed. The tap's and
bucket's README rows are PRs in those repos: `add_repo` them with push; if refused,
they become S2 by-hand items with the exact rows. Check: `goreleaser check`;
`goreleaser release --snapshot --clean` builds all six targets with man pages and
checksums; `actionlint`. `v0.1.0` from all three channels is S2's live check.

### ⬜ m3 - Contract and fake broker

Roadmap m3: the contract as a file, a fake broker that serves it, a conformance suite
that proves it. Tag `v0.2.0` (H2) is the Owner's at S2.

#### ⬜ s1 - [exec] The OpenAPI document

PR 5. Roadmap m3.s1 as written, from session-v1.md as approved at H1: every operation,
schema, enum and problem type, the refusal reasons as a closed enum, `readOnly` on
outputs; generated types under `internal/broker/gen`; Spectral (or redocly) lint and
`oasdiff breaking` in CI, the latter a no-op until a tag exists. Every place the YAML
had to choose what session-v1.md doesn't say goes into session-v1.md in the same PR.
Check: lint clean; `make generate` leaves no diff.
Checkpoint: s2 to s4 build on these types.

#### ⬜ s2 - [deep] Fake broker core

PR 6. Roadmap m3.s2 as written: device authorization and token endpoints with DPoP
(RFC 9449 proofs, `jti` replay, `ath`, nonce), sessions, asks, grants, mint, end,
catalog, SSE with heartbeat, `304` polling, problems, strict decoding, an injected
`Clock`; the refusal scenarios (`refuse=`, `pause=`). Check: handler tests per
operation; DPoP rejection tests (wrong key, replayed `jti`, stale `iat`).
Why deep: DPoP and the device grant are the security model the conformance suite will
hold the hosted broker to; a quiet mistake here becomes the reference.

#### ⬜ s3 - [exec] Playing the person

PR 7. Roadmap m3.s3 as written: the control API, scenarios and the `/approve` page from
fake-broker.md, `cmd/fakebroker`, `make fake-run`. Real-token sources stay out (m5).
Check: the full F1 flow by `curl` and a headless browser, recorded in the PR.

#### ⬜ s4 - [exec] Conformance suite

PR 7. Roadmap m3.s4 as written: `conformance/` with the `Person` interface, run against
the fake in CI. Check: every case in session-v1.md "Conformance suite" present and
passing; one mutation per area in the test file, each failing the suite.

#### ⬜ s5 - Sitting S2: Close
Trigger: every other step is done.
Unblocks: nothing in this run; it ends the run and opens Stretch B (m4).

Items:

- the walk (one sitting with the private repo's run);
- merge PR 2, then PRs 3 and 4; review PR 5 (`[study]`) and merge it, then PR 6; the root restacks and merges PR 7;
- dispatch Release `level=minor` (`v0.1.0`) and watch the brew, scoop and release checks;
- dispatch `v0.2.0` once PRs 5 to 7 are in (H2); the private repo's Renovate PR is H2's gate.

## Open questions

Walked one per turn before approval, interleaved with the private repo's plan (Q1 is
the same question there).

- **Q1. Run this plan under `Optimize: unattended`?** (a) Yes (Recommended): the run is
  hours of agent work between S1 and S2, and the PRs above are shaped for it. (b) No:
  check-ins at each milestone boundary.
- **Q2. Confirm the five `decided here` contract calls from lolay/passbroker#1?** `serve`
  polls a pending START for `start` and `status --wait`, and Ctrl-C cancels it by
  revoking the device code (RFC 7009); `number` is set whenever a hint is sent, so it
  can't reveal an account; a session stays `ACTIVE` until its last grant's `expiresAt`,
  so a revoked provider can be added back; the CLI polls past `expires_in` and follows
  the broker's extension during sign-up; `login_hint` also takes an account id. (a)
  Confirm all (Recommended): each closes a hole the review found, and they become public
  and consumed at `v0.2.0`, so this is the cheap moment. (b) Name the ones to reopen;
  each becomes a step in m1 before PR 5 starts.
