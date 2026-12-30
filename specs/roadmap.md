# Roadmap

Status: approved 2026-12-24 (the Owner's review). m1, m2 and
m3 are done. `v0.1.0`, the first release, carries both and went out on 2026-12-26, so
H2 is met. m4 is next. Owner: not needed.

What `lolay/passbroker` builds, in order, and what it hands to the hosted broker.
This is the roadmap, not a run plan: when a milestone is next, it gets its own
implementation plan (tiered steps, PRs) cut from the milestone
below, and the specs it builds on are approved first.

The hosted broker is built in a private repo. This file names only what this repo
hands over and what it waits for (the handoffs `H1` to `H6`), never the private
side's plan. Both repos use the same handoff ids.

## Lanes

```mermaid
flowchart LR
    m1[m1 Design specs] --> m2[m2 Scaffold, s1 to s3]
    m2 --> m3[m3 Contract + fake broker]
    m2 --> m2r[m2 s4 Release pipeline]
    m2r -. every tag .-> R((releases))
    m3 --> m4[m4 Session steps on the fake]
    m4 --> m5[m5 First adapters + doctor]
    m4 --> m6[m6 Plugin + agent guide]
    m5 --> m7[m7 Real broker, GCP end to end]
    m6 --> m7
    m7 --> m8[m8 Launch]
    m1 -. H1 .-> X1((hosted broker))
    m3 -. H2 .-> X2((hosted broker))
    X3((hosted broker on dev)) -. H3 .-> m7
    m5 -. H4 .-> X4((joint GCP test))
```

m5 and m6 run in parallel. Everything up to m6 needs nothing from the hosted
broker: the fake stands in for it.

**The release pipeline runs beside the build** (decided by the Owner 2026-12-24).
m3 starts once m2's s1 to s3 land; m2's s4 (release and publish) goes on in
parallel. Nothing in m3 to m6 builds on it. Every tag goes through it, so the
releases wait for s4, while the code behind them doesn't.

**One first release** (decided by the Owner 2026-12-25). `v0.1.0` carries the root
command, the contract, the fake broker and the conformance suite, and is H2. It is
dispatched once m3 is in and the Owner's three tokens are added.

## The launchable bar

Decided 2026-12-10, in the Owner's words: "there's a launchable bar, that's all, and
not to make too much of launch." Milestones go in priority order. There is one
launchable bar; building never pauses for launch, and launch ships whatever
milestones are done by then. The CLI's bar is a signed release: cosign signatures,
SBOMs, Developer ID notarization and Authenticode ([cli.md](cli.md) Q1), on top of
the working CLI through m7. Releases before it carry checksums only.

## Handoffs

| Id | What | From | To | Artifact |
|---|---|---|---|---|
| H1 | Design specs approved | this repo m1 and the commercial design specs | both repos start building | `specs/cli.md`, `specs/session-v1.md`, `specs/fake-broker.md` approved (their Status lines, 2026-12-24) |
| H2 | Contract and conformance released | this repo m3 | hosted broker's session/v1 work | tag `v0.1.0`: the OpenAPI document, `compat.yaml`, the conformance suite and the fake broker |
| H3 | Hosted broker serves session/v1 on dev | hosted broker | this repo m7 | `https://api.passbroker.dev` passing the conformance suite at `v0.1.0`+, web approve, a Google connection |
| H4 | CLI with the gcp adapter released | this repo m5 | the joint GCP end-to-end test | tag `v0.3.0` |
| H5 | Dogfooding starts | joint test | this repo m8 and the hosted broker's later milestones | the Owner's own agent sessions running on the hosted broker in production |
| H6 | Hosted connector's `approve` tool on dev | hosted broker | this repo m8 (agent guide) | the tool live on `mcp.passbroker.dev` |

**A session/v1 change always starts here**: a PR to this repo, a release tag, then
the hosted broker bumps its pin. The broker never ships a session/v1 behavior the
released conformance suite doesn't test.

## Running it unattended

Runs are planned and driven from outside this repo, and one run can span this repo
and others. A step here that needs a handoff names it (`Needs: H3`) and waits on
that handoff's gate check, while the rest of the run carries on: H3 by running
the conformance suite against `https://api.passbroker.dev`, H6 by the tool appearing in
`mcp.passbroker.dev`'s tool list. A run that needs a session/v1 change makes it here
first, as a PR and a release tag ("Handoffs"), before anything elsewhere builds on
it. `AGENTS.md` carries `Merge deploys: nothing` (the Owner approved it
2026-12-09), so a run merges low-risk PRs here; m2 lands the risk-floor files
(workflows, release scripts, dependencies) early and in their own PRs so later ones
clear the merge gate.

**Optimistic by default** (decided by the Owner 2026-12-24). The run doesn't wait on
the Owner to keep building. What only the Owner can do (merging a risk-floor PR,
dispatching a release, a sign-off, a hand-run check) is batched for the next
sitting; the root tells the Owner what landed and what's waiting, and carries on
with everything that doesn't depend on it. Later work that needs an unmerged PR
stacks on its branch (git.md "Stacked PRs") rather than waiting for the merge. A
sign-off or hand-run check gates the release or handoff it belongs to, never the
next milestone's code. What still parks a step (only that step; the rest goes on):

- **One-way actions:** publishing a release or tag (public the moment it exists),
  a prod deploy, spending money, sending anything to people, and changing
  session/v1 once a tag has shipped it.
- **Risk-floor merges:** workflows, dependencies, release scripts, the OpenAPI
  document and `compat.yaml`, `AGENTS.md`. The Owner merges them; work stacks on
  them meanwhile.
- **What only the Owner has:** the release tokens, signing certificates, their own
  machines with real credentials (m5's Tart check), the joint GCP sign-off (m7) and
  the switch to dogfooding (H5).
- **A handoff another repo waits on:** the commercial repo takes session/v1 only by
  tag, so H2's `v0.1.0` (m3, s4, the tokens and a dispatch) gates the hosted
  broker's session/v1 work there. The tokens are preflight for that reason: added before
  the run, s4 never waits.
- **A major deviation from the approved specs** is the one thing that stops for
  the Owner's feedback: building shows the spec is wrong or silent on a contract,
  the data model, a security boundary or a flow. The root drafts the spec fix and
  asks, and builds on around it. A minor gap (a name, a message, an obvious
  omission) it fixes in the spec in the same PR and reports at the check-in.
- **Not optimism at all:** red CI is fixed, never merged around; a test is never
  skipped or weakened to get green; a failure the root can't attribute and a
  budget overrun go to the Owner, as the standards already say.

brew and scoop installs are checked on macOS and Windows runners in CI, so a
release's check needs no machine of the Owner's.

What only the Owner does, batched into each milestone's check-in rather than
asked for along the way:

| Milestone | The Owner |
|---|---|
| m1 | Approves the specs (H1) |
| m2 | Adds `RELEASE_TAG_PAT`, `HOMEBREW_TAP_TOKEN`, `SCOOP_BUCKET_TOKEN` (preflight, before the run); merges the risk-floor PRs. None of it holds up m3 |
| m3 | Reviews the contract PR (`[study]`, public once tagged); dispatches Release `v0.1.0`, the first (H2) |
| m4 | Dispatches `v0.2.0` |
| m5 | Runs the Tart VM check with real gcloud tokens from the Mac; dispatches `v0.3.0` (H4) |
| m6 | Nothing beyond merges: the plugin check runs in a cloud session against the fake |
| m7 | Signs off the joint GCP test; switches their own sessions over (H5); dispatches `v0.4.0` |
| m8 | Sets up Developer ID and Authenticode signing; dispatches `v1.0.0` |

## Milestones

### ✅ m1 - Design specs

The CLI, the public contract and the fake broker designed and reviewed before code:
[cli.md](cli.md), [session-v1.md](session-v1.md), [fake-broker.md](fake-broker.md)
and this roadmap, with every open question answered. Done 2026-12-24: the Owner
approved them in review (H1, with the commercial design specs).

### ✅ m2 - Scaffold and release pipeline

`brew install lolay/tap/passbroker`, `scoop install lolay/passbroker` and the
GitHub release all deliver a `passbroker` that prints its version and help. Proves
the whole release path; its first run is `v0.1.0`, after m3.

#### ✅ s1 - Repo baseline

`go.mod` (`github.com/lolay/passbroker`), `.go-version`, `cli/cmd/passbroker/main.go`
as the composition root, `cli/internal/cli`, `internal/buildinfo`, `LICENSE` (Apache-2.0),
`README.md` (in place since m1, nowline's shape: the pitch, a quick start, then the
reference and contributing; s4 drops its "Status: design" banner once `v0.1.0`
installs), `AGENTS.md` and `CLAUDE.md` (in place since
m1; s1 checks the `## Docs` map), `SECURITY.md`, `CONTRIBUTING.md`, `.gitignore` (`.scratch/`,
`.triage/`, `dist/`). Squash-merge only. Check:
`go build ./...`.

#### ✅ s2 - Makefile, doctor and CI

Makefile with the standard verbs (`help`, `init`, `doctor`, `build`, `lint`,
`format`, `test`, `ci`, `pre-commit`, `clean`, `gh-runs-*`, `bump`, `release`,
`publish-formula`, `publish-scoop`), `Makefile.md`, `triage.yaml`, `.golangci.yml`
(triage's set with gosec), `govulncheck`, `ci.yml` on pull requests (drafts
included) running `make ci` and `make doctor STRICT=1`. Check: green CI on the PR.

#### ✅ s3 - Root command

cobra root with `--version`/`-v` (`passbroker 0.1.0+abc1234 (12)`), `help`,
`completion`, `man`, `--quiet`, `--no-color`; every m4 command present as a stub
that exits `3` with `not built yet`. Exit-code plumbing and `signal.NotifyContext`
(exit `130`). Golden tests for `--help` and `--version`. Check: `make test`.

#### ✅ s4 - Release and publish

`version.txt` (`0.0.0`), `.changelog/` with its README, `scripts/bump_version.py`,
`scripts/changelog.py`, `.goreleaser.yaml` (six targets, archives with man pages,
checksums), `scripts/publish-formula.sh` + `passbroker.rb.tmpl`,
`scripts/publish-scoop.sh` + `passbroker.json.tmpl` (ghx's, renamed), `release.yml`
and `publish.yml`, `specs/releasing.md`. The Owner adds `RELEASE_TAG_PAT`,
`HOMEBREW_TAP_TOKEN` and `SCOOP_BUCKET_TOKEN` (by hand), then dispatches Release
`level=minor` once m3 is in. Rows for passbroker in the tap's and bucket's READMEs. Runs beside
m3 onward, not before it. Check: `v0.1.0` installs from all three channels and
`passbroker --version` matches.

Done 2026-12-26: `v0.1.0` built all six targets, and the Publish run installed it from
Homebrew on macOS and from Scoop on Windows ([releasing.md](releasing.md)). Left: the
rows for passbroker in the tap's and bucket's READMEs.

### ✅ m3 - Contract and fake broker

The public contract as a file, a fake broker that serves it, and a conformance suite
that proves it. Its tag is the first release, `v0.1.0` (H2).

#### ✅ s1 - The OpenAPI document

`api/contract/session-v1.yaml` (OpenAPI 3.1) from [session-v1.md](session-v1.md): every
operation, schema, enum and problem type; `readOnly` on output fields. Generated
Go types (`oapi-codegen`, types only) under `internal/broker/gen`. CI: Spectral
lint (or `redocly lint`) and `oasdiff breaking` against the last tag. `compat.yaml`
with the contract version and `minimumCli` ([session-v1.md](session-v1.md) "Which
CLI works with which broker"), and CI checking it matches `info.version`. Check: lint
clean; `make generate` leaves no diff.

#### ✅ s2 - Fake broker core

`api/internal/fakebroker` and an `api/fake/cmd/fakebroker` that serves it on loopback: device
authorization and token endpoints with DPoP, sessions, asks, grants, mint, end,
catalog, config (operation 12), SSE events with heartbeat, `304` polling, problems,
strict decoding, an injected `Clock`; the person's side as methods and the refusals
(`refuse=`, `pause=`), for s3 to drive; the docs routes (`openapi.json`, `/docs`, the `/session/v1` index) and both sides of the
version check (`Passbroker-Contract`, `cli-too-old`) from `compat.yaml`. Check:
handler tests per operation.

#### ✅ s3 - Playing the person

The control API, scenarios and the `/approve` HTML page from
[fake-broker.md](fake-broker.md); `api/fake/cmd/fakebroker`'s flags; `make fake-run` ([cli.md](cli.md) "Makefile"). Check: the
full F1 flow by hand with `curl` and a browser, recorded in the PR.

#### ✅ s4 - Conformance suite

`api/conformance/` with the `Person` interface, run against the fake in CI. Check:
every case in session-v1.md "Conformance suite" present and passing; a deliberately
broken fake fails it (one mutation per area, in the test file).

### ⬜ m4 - Session steps on the fake

`status`, `start`, `add`, `extend`, `end` and `try` work end to end against the
fake, with the `fake` provider's token file standing in for a real tool. Tag
`v0.2.0`.

#### ⬜ s1 - Session state and broker client

`cli/internal/session` (state directory, key, `session.json`, manifest, file modes),
`cli/internal/broker` (session/v1 client with DPoP, retries honoring `Retry-After`,
`Idempotency-Key`, problem mapping, the version check both ways, operation 12 read
once and held in memory), `cli/internal/platform` (detection only; attestation is m7).
Before the first of its commands lands (s2), `ci.yml` also runs the tests on macOS
and Windows. Check: unit tests against the fake
([fake-broker.md](fake-broker.md), Q2).

#### ⬜ s2 - start, status and waiting

`start` and `status` with the live area, non-terminal output, `--no-wait`,
`--wait`, `--json`, `--qr-file`, the exit ladder (with `5` for a refusal), `.passbroker.yaml`, org
resolution, and `cli/internal/i18n` with the English bundle and `--locale`. Check: golden tests for F1, F2, F3, F7, F8 and every exit code, each
against a fake scenario (`refuse=` and `pause=` for F8).

#### ⬜ s3 - serve and the watcher

`serve` detached with pid, socket and log; token cache and refresh at `renewAfter`;
the event stream with the poll fallback and fail-closed rule; F6 on revoke. Check:
`no-stream`, `drop-stream` and `revoke-after` scenarios each clear the `fake` token
file within the stated times (fake clock).

#### ⬜ s4 - add, extend, end, token

The rest of the steps, F5, idempotent and offline `end`, `token` over the socket,
`config` (refreshes operation 12, and `serve`'s copy with it).
Check: golden tests; `end` with the fake stopped still restores every manifest
entry.

#### ⬜ s5 - try

`passbroker try` ([cli.md](cli.md) "`try`"): a sample approval that needs no
provider, run alongside any live session without touching it. Check: golden tests
for approved, denied and unanswered.

### ⬜ m5 - First adapters and doctor

The CLI sets up real tools: `gcp` (gcloud token file configuration) first, then `aws`
(`credential_process` profile), each checking for someone else's login first (F4);
`doctor`. `github` moved to m8 (decided 2026-12-25). Against the fake, tools see fake
tokens, which is enough to prove the wiring: gcloud reads the token file, aws runs the
process. Also working behind a self-hosted Agent Proxy ([cli.md](cli.md) "`doctor`"),
tested against a stand-in that refuses hosts and replaces `Authorization`, then against a
real one when there's one to use. Then the fake's real provider sources
([fake-broker.md](fake-broker.md) "Real tokens for chosen providers") and the local
end-to-end run: the fake on the host Mac with `--tls` and
`--provider-source gcp=gcloud:<you>`, a Tart VM running a self-hosted Claude Code
runner with the CLI and plugin, `gcloud storage ls` in the VM as you, a revocation from the
control API clearing the VM's token file. That's the CLI and contract proven for
real before the hosted broker exists. Tag `v0.3.0` is H4. Runs in parallel with m6.

### ⬜ m6 - Plugin and agent guide

The Claude Code plugin (`.claude-plugin/`, the skill, `SessionStart`,
`PostToolUse`, `SessionEnd` hooks), `passbroker help agents` and
`help providers`, man pages `passbroker(1)`, `passbroker.yaml(5)`,
`passbroker-providers(7)`, and the man-page parity test. Check: in a Claude Code session against the fake, an
agent asked to "list my buckets" runs `status`, `start --no-wait`, relays the
link, `status --wait`, and `end` runs when the session ends.

### ⬜ m7 - Real broker, GCP end to end

Needs H3. Default `PASSBROKER_URL` becomes the hosted broker; attestation (Claude
Code session JWT, GitHub Actions OIDC), left out where the token can't be verified, such
as behind a self-hosted Agent Proxy; the cheapest end-to-end test, for real, on a
`lolay/agent-images` session: connect GCP, `gcloud storage ls`, the person named in
Cloud Audit Logs, a revocation from the console clearing the token file; then the Cloud
Run GPU runner with `start gcp --for 2h` and a 2 GB `gcloud storage cp` across a
token refresh. Also proves the event stream or its poll fallback through Claude
Code on the web and Codex cloud, whose proxies may buffer it. Tag `v0.4.0`. Ends when the
Owner switches their own sessions to it: H5, dogfooding.

Open: how long a GitHub Actions session may last (Q3).

### ⬜ m8 - Launch

After H5. Signing per [cli.md](cli.md) Q1 (cosign, SBOM, notarization,
Authenticode), which is required for launch ("The launchable bar"); `.deb`/`.rpm` at `pkg.passbroker.io`, the remaining adapters
in the order the hosted broker adds their providers (`azuremi` and `azd`, then
`databricks`, then `gcemeta` and `kubeexec`, then `githelper` for GitHub), the agent guide naming the
connector's `approve` tool (H6), `v1.0.0`, and session/v1 declared stable (breaking
changes become `v2` from here).

Spanish and French ([cli.md](cli.md) "Language"): the `es` and `fr` bundles and man
pages, reviewed, in the release that lines up with the hosted service opening to everyone,
which may come after `v1.0.0`. The bundles and `--locale` are built in m4 (s2) and the
man-page parity test in m6, with English alone.

### Later

OS keychain storage for the session key on macOS and Windows desktops,
results locations (`put`, `env`, scoped storage credentials, leases), a
`lolay/passbroker-action` for GitHub Actions, the next wave of providers.

## Open questions

- **Q1. Fake broker before CLI commands, or alongside?** (a) Before (m3 then m4,
  Recommended): the contract settles against a working server and H2 reaches the
  hosted broker early. (b) Together in one milestone: one fewer release, but the
  hosted broker waits longer for the conformance suite. Answered: (a), 2026-12-09,
  confirmed in the Owner's roadmap review: the fake comes first so the CLI has
  something real to hit, then the CLI and contract working on it, proven on a
  Tart VM with real tokens from the host (m5).
- **Q2. How much does a run wait on the Owner?** Answered by the Owner
  2026-12-24: optimistic by default ("Running it unattended"). Only a major
  deviation from the specs stops for feedback; one-way actions, risk-floor merges,
  what only the Owner has and cross-repo handoffs park just their step; m2's s4
  runs beside m3 onward.
- **Q3. How long a GitHub Actions session may last.** The contract ends a grant
  with the attestation that started its session ([session-v1.md](session-v1.md)
  "Session credential"), and a GitHub Actions OIDC token lasts minutes, so a job's grant
  would too. (a) Keep the rule. (b) Trust the proof for a bounded time after it
  expires, which needs a security review first. Open: answered in m7.
