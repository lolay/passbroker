# passbroker agent rules

The open-source half of Passbroker: the `passbroker` CLI, its Claude Code plugin and
the public `session/v1` contract, with a fake broker for building and testing
without the hosted service. Apache-2.0. The hosted broker, console and apps are
private and live elsewhere; nothing private goes in this repo, and this repo never
pushes to or triggers another, except Publish updating `lolay/homebrew-tap` and
`lolay/scoop-bucket`.

## Primary use case

Ephemeral cloud runners and self-hosted agent sessions (Claude Code cloud and
self-hosted environments, Codex cloud, Cursor and Copilot agents, GitHub Actions).
Optimize for that machine: it has never seen Passbroker, it will be destroyed
without `passbroker end`, it has no keychain, browser or person at its terminal, and
the agent sees a command's output only when it exits. A developer's own host, a
persistent VM and a person running the CLI by hand outside any agent are supported,
never at that machine's expense. When a design choice trades one for the other, the
ephemeral agent session wins.

## One account, one org

About 80% of people will have one account and one org. Design for that first: the
CLI never asks for an account or org it can work out, `--account`, `--org` and their
env vars are optional, and output leaves out an account or org that is the only one.
Several accounts and orgs stay fully supported, never at the single case's expense.
A command, flag or contract field that adds a choice says how it behaves when there
is only one option.

## Docs

`README.md` -> `specs/`.

Specs are living. They describe the product as it is built plus what is planned
next, and they never freeze after a design phase. Change the spec in the same PR as
the code that changes the behavior; when building shows the spec was wrong or
silent, fix the spec in that PR instead of letting the code become the only truth. A
PR that changes behavior without touching a spec says why in its description, and
review treats spec drift as a finding. Replace superseded text rather than appending
to it (git keeps the history), record answered questions under the spec's decisions,
and keep each spec's Status line and the roadmap's milestone markers saying what is
built versus planned.

| When you | Update |
|---|---|
| Add, rename or remove a command, flag or env var | `specs/cli.md`, `README.md` |
| Change a session/v1 operation, field, enum or problem type | `specs/session-v1.md`, `api/contract/session-v1.yaml`, `api/conformance/` |
| Change the fake broker's flags, scenarios or control API | `specs/fake-broker.md` |
| Finish, add or reorder a milestone | `specs/roadmap.md` |

## Runs

Merge deploys: nothing

A run's root may merge what the merge gate clears: merging to `main` deploys nothing; releases are dispatched by the Owner. Added with the Owner's approval, 2026-12-09.
