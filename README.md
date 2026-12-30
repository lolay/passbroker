<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./branding/logo-dark.svg" />
    <img src="./branding/logo.svg" alt="Passbroker" width="360" />
  </picture>
</p>

<p align="center">
  Your agent acts as you, approved by you, on any agent.<br />
  Only when you need it, for a specific period of time.
</p>

> **Status: early.** v0.1.0 installs and prints its version and help, and it ships the
> `session/v1` contract with a fake broker to build against. `start` and the other
> session commands on this page aren't built yet: they come with the
> [roadmap](specs/roadmap.md)'s m4.

---

## What is passbroker?

An agent session on a cloud runner (Claude Code, Codex, Cursor, GitHub Actions, a
self-hosted box) needs to act as you at Google Cloud, GitHub, AWS and the rest.
Today that means pasting a long-lived key into an environment variable and hoping.

`passbroker` is an open-source CLI that asks instead. The agent runs one command,
you approve on your phone, and plain `gcloud`, `gh`, `git`, `aws` and `kubectl` on
that machine act as you for a grant you chose: 30 minutes by default, up to 36
hours for a long unattended run. Revoke it from your phone and the machine's hooks
are cleared within a second; a token a tool already read lasts until it expires,
usually within the hour.
Nothing wraps your tools and nothing long-lived is left behind.

```text
$ passbroker start gcp github
passbroker · session brave-otter (claude, lolay/agent-images)

  ▄▄▄▄▄▄▄ ▄ ▄▄ ▄▄▄▄▄▄▄   Approve this session:
  █ ▄▄▄ █ ▀█▄▀█ █ ▄▄▄ █   scan, or open https://app.passbroker.io/a/K7QX9P2M
  █ ███ █ ▄▀ ▀▄ █ ███ █   or enter K7QX-9P2M in the Passbroker app
  █▄▄▄▄▄█ █ ▀ █ █▄▄▄▄▄█

  ⠋ gcp
  ⠋ github
  Expires in 4:48 · Ctrl-C to cancel

Signed in as alex@example.com in acme · session brave-otter (claude, lolay/agent-images)
  ✓ granted     gcp      until 14:32
  ✓ granted     github   until 14:32
2 granted
```

## Why passbroker?

- **It's you, not a shared key.** Calls run with your own access and your name is in the
  provider's audit log, for the time you approved.
- **Built for machines you've never seen.** Ephemeral cloud runners are the normal
  case, not the exception: no keychain, no browser, nobody at the terminal.
- **You approve, the CLI never does.** Every grant is your act, on your phone, and
  the approval screen shows where the session runs and which repo it's in.
- **Native hooks, no wrapper.** After a grant your usual tools just work. No
  `exec`, no shell to source.
- **Fails closed, cleans up always.** Lose contact with the broker and the machine
  loses access. `passbroker end` restores every file it touched, offline too.
- **An open contract.** The CLI speaks [session/v1](specs/session-v1.md), a small
  public REST contract with a conformance suite, so you can read exactly what
  crosses the wire.

## Quick start

Install (from m2):

```bash
brew install lolay/tap/passbroker                     # macOS, Linux, WSL
scoop bucket add lolay https://github.com/lolay/scoop-bucket
scoop install lolay/passbroker                        # Windows
go install github.com/lolay/passbroker/cli/cmd/passbroker@latest
```

Or grab an archive from [GitHub Releases](https://github.com/lolay/passbroker/releases).

Building from source (`go install`, or `make build` in a checkout) needs Go 1.27 or
later; see [`CONTRIBUTING.md`](./CONTRIBUTING.md) for a checkout. The `go install`
path above is for releases after v0.1.0. For v0.1.0 itself:
`go install github.com/lolay/passbroker/cmd/passbroker@v0.1.0`.

See the whole flow with nothing at stake:

```bash
passbroker try           # a sample approval that grants nothing
```

Then for real:

```bash
passbroker start gcp     # approve on your phone
gcloud projects list     # runs as you
passbroker end           # or let the grant run out
```

To teach an agent the steps, add the plugin from this repo's marketplace. In Claude
Code:

```text
/plugin marketplace add lolay/passbroker
/plugin install passbroker@passbroker
```

## How it works

```mermaid
sequenceDiagram
    participant A as Agent (passbroker CLI)
    participant B as Broker
    participant P as You (phone)
    A->>B: start: providers, where it runs
    B-->>A: code, link, QR
    A-->>P: you tap, scan or type the code
    P->>B: approve (Face ID or a passkey)
    B-->>A: grant
    A->>B: fresh short-lived tokens, until the grant ends
    P->>B: revoke, any time
    B-->>A: revoked: hooks cleared
```

The CLI keeps a small background process (`serve`) that renews tokens inside the
grant and watches for a revoke. Your tools read those tokens through their own
standard hooks: a gcloud token file, a git credential helper, an AWS
`credential_process`, a kubeconfig `exec` user.

## Use the CLI

| Command | What it does |
|---|---|
| `passbroker status` | Where the session stands: what's granted, what you could add |
| `passbroker start [provider...]` | Start a session and ask for its first grant |
| `passbroker add <provider...>` | Ask for more providers on the live session |
| `passbroker extend [provider...]` | Ask for more time |
| `passbroker end` | End the session and restore everything it wrote |
| `passbroker token <provider>` | Print a fresh token, for tools without a hook |
| `passbroker doctor` | Check the machine, the broker and every hook |
| `passbroker try` | A sample approval that grants nothing |

Every command takes `--json`, and exit codes are stable for scripts and agents.
The full reference, with every flag, flow and exit code, is [specs/cli.md](specs/cli.md).

## Develop without the hosted service

The repo has a [fake broker](specs/fake-broker.md) that serves session/v1 on your
machine, so the CLI can be built and tested end to end with no account:

```bash
make fake-run                                    # serves http://127.0.0.1:8787
make fake-run FAKE_ARGS="--scenario approve-after=3s"
```

You play the person on its approve page (`http://127.0.0.1:8787/approve`), a script
plays them through its control API (`/_fake/`), or a scenario does it for you. It
approves nobody real and its tokens are useless. The [conformance
suite](specs/session-v1.md#conformance-suite) ([`api/conformance/`](api/conformance)) runs
against any broker, given a `Person` that plays yours, and is how a broker proves it
speaks session/v1. `make test` runs it against the fake.

## Status

Design. The CLI, the contract and the fake broker are specified and approved. The
contract is written, [api/contract/session-v1.yaml](api/contract/session-v1.yaml), and the fake
broker serves every operation in it, with a person you can play, and passes the
conformance suite.
The build is at m2 (scaffold and release pipeline) and m3 (contract and fake
broker); then come the commands on the fake (m4), the first adapters (m5), the agent
plugin (m6), the real broker with Google Cloud end to end (m7) and launch (m8). It
ships as `0.x` until then; `v1.0.0` declares session/v1 stable. See
[specs/roadmap.md](specs/roadmap.md).

## Contributing

Issues and pull requests are welcome: [CONTRIBUTING.md](CONTRIBUTING.md) has the
setup, build and test commands. The design lives in [`specs/`](specs): read
[cli.md](specs/cli.md), [session-v1.md](specs/session-v1.md) and
[fake-broker.md](specs/fake-broker.md) before proposing a change. A change to
session/v1 always starts here, as a pull request. [SECURITY.md](SECURITY.md) says
how to report a security issue privately; please don't open a public issue for
one.

## License

Apache 2.0. See [LICENSE](LICENSE).
