# Contributing to passbroker

Thanks for your interest in improving passbroker. This guide covers setup, the
build and test loop, and what we expect of a pull request.

## Ground rules

- Open an issue before a large change so we can agree on the approach.
- Security issues do **not** go in public issues; see [`SECURITY.md`](./SECURITY.md).
- By contributing, you agree that your contributions are licensed under the
  project's [Apache 2.0 license](./LICENSE).

## Setup

You need Git, make, a C compiler (the tests run with the race detector, which
needs cgo), Go and Node. For Go, the version in [`.go-version`](./.go-version) is
the one we build and test with, and the `go` line in [`go.mod`](./go.mod) is the
oldest that builds passbroker. Node (22.13 or later, with npm 10 or later) runs
one build tool, the OpenAPI linter pinned in [`package.json`](./package.json). The
Go linter, the code generator and the vulnerability scanner come with the module,
and `make` fetches the rest. The release targets also need
[goreleaser](https://goreleaser.com) and Python 3.

```sh
git clone https://github.com/lolay/passbroker.git
cd passbroker
make init      # download Go modules and npm packages, the tools included
make doctor    # check your environment (needs triage and goreleaser)
```

`make doctor` runs [`triage`](https://github.com/lolay/triage)
(`brew install lolay/tap/triage`) against [`triage.yaml`](./triage.yaml) and says
what is missing and how to install it.

## Build and test

The [`Makefile`](./Makefile) is the source of truth: humans, agents and CI run
the same targets. `make help` lists them and [`Makefile.md`](./Makefile.md) is the
reference.

```sh
make build     # compile bin/passbroker and bin/fakebroker
make test      # go test -race -cover ./...
make format    # apply gofmt and goimports, tidy go.mod
make generate  # rewrite the Go types after changing api/contract/session-v1.yaml
make ci        # everything CI runs: run it before you push
make fake-run  # serve the fake broker on 127.0.0.1:8787
```

CI runs `make ci`, `make doctor STRICT=1` and `make release-check` on every pull
request, and builds and tests on the oldest supported Go.

## Layout

| Folder | Holds |
|--------|-------|
| `api/contract/` | session/v1: the OpenAPI document and `compat.yaml` |
| `api/fake/` | the fake broker's command; its package is `internal/fakebroker` |
| `api/conformance/` | the suite a broker proves itself with |
| `cli/` | the `passbroker` command |
| `internal/` | code the CLI and the API share: the fake broker, the generated types and the build version |

## Design first

The specs in [`specs/`](./specs) describe the product as built plus what's next:
[`cli.md`](./specs/cli.md), [`session-v1.md`](./specs/session-v1.md),
[`fake-broker.md`](./specs/fake-broker.md) and
[`roadmap.md`](./specs/roadmap.md). A pull request that changes behavior changes
the spec with it, or says in its description why it doesn't. A change to
session/v1 always starts here, in
[`api/contract/session-v1.yaml`](./api/contract/session-v1.yaml) and its spec together.

## Making changes

- Match the surrounding code, keep functions small, and wrap errors with context
  (`fmt.Errorf("...: %w", err)`).
- A new Go file starts with the two-line licence header the others have.
- New behavior needs tests, beside the code as `_test.go` files.
- The files in `cli/internal/cli/testdata/` hold the CLI's output. After a change that
  is meant to alter it, rewrite them with `go test ./cli/internal/cli -update` and read
  the diff.
- Tests never touch the network or your real home directory.
- Keep it cross-platform: build paths with `filepath`.
- A user-visible change adds a changelog fragment in
  [`.changelog/`](./.changelog/README.md); don't edit `CHANGELOG.md`.

## Commits and pull requests

- Imperative mood, 72 characters or fewer in the subject, no trailing period.
- If an AI tool helped, add an `Assisted-by:` trailer naming it.
- Branch off `main`, one feature or fix per pull request, and say how you tested
  it.
- Pull requests are **squash-merged**, with the title and description as the
  commit message on `main`.
- Agent contributors: see [`AGENTS.md`](./AGENTS.md).

Maintainers cut releases with the Release workflow: see
[`specs/releasing.md`](./specs/releasing.md).
