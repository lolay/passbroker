# Makefile Reference

The [`Makefile`](./Makefile) is the single source of truth for building, linting
and testing passbroker. Humans, agents and CI run the same targets, so a green
`make ci` locally means the same checks CI runs. `make help` prints the target
list; this file is the reference.

## Target overview

```mermaid
graph LR
    ci --> build
    ci --> lint
    ci --> test
    ci --> vuln
    ci --> openapi-breaking
    lint --> openapi-lint
    lint --> openapi-compat
    lint --> generate-check
    fake-run --> build
    pre-commit -.-> ci

    init
    doctor
    format
    clean
    generate
    bump
    publish-formula
    publish-scoop
    release
```

Solid arrows are prerequisites, run in order. The dotted arrow is an alias. The
rest stand alone.

## Targets

### Develop

| Target | Description |
|--------|-------------|
| `help` | List targets (the default goal) |
| `init` | `npm ci` when `node_modules/` is missing or stale, then `go mod download`, the tools included; safe to re-run |
| `doctor` | Read-only: `triage` against [`triage.yaml`](./triage.yaml); `MODE=default\|release`, `STRICT=1` |
| `build` | `go build -ldflags "-X ..." -o bin/ ./cmd/...`, stamped with the build version (below) |
| `lint` | `openapi-lint`, `openapi-compat` and `generate-check` (below), then `golangci-lint fmt --diff`, `go mod tidy -diff`, `go vet`, `golangci-lint run`; writes nothing in the tree |
| `format` | `golangci-lint fmt` (gofmt, goimports) and `go mod tidy` |
| `test` | `go test -race -cover ./...` (the race detector needs a C compiler), the [conformance suite](./specs/session-v1.md#conformance-suite) against the fake broker included, which waits on real time for about a minute |
| `vuln` | `govulncheck ./...`; a vulnerability the code calls fails it. Reads <https://vuln.go.dev> |
| `ci` | `build`, `lint`, `test`, `vuln`, `openapi-breaking`: the full pre-push gate |
| `pre-commit` | Alias of `ci` |
| `clean` | Remove `bin/` and `dist/` |

### Contract

[`openapi/session-v1.yaml`](./openapi/session-v1.yaml) is the session/v1 contract;
[`specs/session-v1.md`](./specs/session-v1.md) explains it.

| Target | Description |
|--------|-------------|
| `generate` | Write the Go types (types only, no server or client) to `internal/broker/gen/types.gen.go`, configured by `internal/broker/gen/oapi-codegen.yaml`. Commit the result |
| `generate-check` | Fail if `generate` would change that file; writes nothing in the tree ([`scripts/check-generated.sh`](./scripts/check-generated.sh)) |
| `openapi-lint` | `redocly lint` with [`redocly.yaml`](./redocly.yaml): the `recommended-strict` rules, warnings failing |
| `openapi-compat` | [`scripts/check-compat.sh`](./scripts/check-compat.sh): [`compat.yaml`](./compat.yaml)'s `contract` equals the document's `info.version`, and both values are `MAJOR.MINOR.PATCH` |
| `openapi-breaking` | [`scripts/check-breaking.sh`](./scripts/check-breaking.sh): `oasdiff breaking` against the highest `vMAJOR.MINOR.PATCH` tag that `HEAD` contains and that has the document; passes while there is none. Levels in `openapi/oasdiff-severity.txt`. A shallow clone fails it in CI and warns elsewhere |

### Fake broker

| Target | Description |
|--------|-------------|
| `fake-run` | `build`, then serve [the fake broker](./specs/fake-broker.md) on `127.0.0.1:8787` until Ctrl-C. `FAKE_ARGS` passes its flags through, such as `FAKE_ARGS="--scenario approve-after=3s"` or `FAKE_ARGS="--listen 0.0.0.0:8787 --tls"`; `bin/fakebroker --help` lists them |

### GitHub

| Target | Description |
|--------|-------------|
| `gh-runs-list` | List in-flight Actions runs (`status != completed`) |
| `gh-runs-watch` | Watch in-flight runs until each completes |
| `gh-runs-status` | Last completed run per workflow: `success` is a green check, `skipped` and `neutral` a dim dash, anything else a red cross |

`GH_LIMIT` (default 50) caps how many recent runs are fetched. They need `gh`,
signed in; a `gh` failure in `gh-runs-list` or `gh-runs-status` prints a warning
and exits 0.

### Release and Danger

These are placeholders until the release scripts land (roadmap m2.s4): each fails
with `lands with m2.s4`. The Danger targets will change things outside the working
tree, so each already refuses to run without its `CONFIRM_*` variable.

| Target | Confirm | Will |
|--------|---------|------|
| `bump` | | Bump the version (`LEVEL=patch\|minor\|major`) |
| `publish-formula` | `CONFIRM_PUBLISH_FORMULA=1` | Push the formula to `lolay/homebrew-tap` |
| `publish-scoop` | `CONFIRM_PUBLISH_SCOOP=1` | Push the manifest to `lolay/scoop-bucket` |
| `release` | `CONFIRM_RELEASE=1` | Publish the GitHub release for the current tag |

## Tools

`golangci-lint`, `govulncheck` and `oapi-codegen` are `tool` dependencies in
[`go.mod`](./go.mod), run with `go tool <name>`, so their versions are pinned
there. The first run compiles them, which takes a few minutes. Update one with
`go get -tool <package>@<version>`. Lint rules are in
[`.golangci.yml`](./.golangci.yml).

`oasdiff` is run with `go run <package>@<version>`, so it shares no dependency
with the module; its version is `OASDIFF` in the [`Makefile`](./Makefile).

Redocly (`@redocly/cli`), the OpenAPI linter, is the one npm package: pinned
exactly in [`package.json`](./package.json) with its lockfile, installed by
`npm ci` when a target needs it, and run with its telemetry and update notice off.
It needs Node 22.13 or later and npm 10 or later.

## Go versions

| Version | Where | Meaning |
|---------|-------|---------|
| Pin | [`.go-version`](./.go-version) | What we build, test and release with |
| Floor | the `go` line in [`go.mod`](./go.mod), and `version:` in [`triage.yaml`](./triage.yaml) | The oldest Go that builds passbroker; change both together |

`make doctor` fails below the floor and warns below the pin; `STRICT=1` makes the
warning fail.

## The build version

`make build` stamps three values into `internal/buildinfo` with `-ldflags -X`,
in the form `<RELEASE>+<SHA> (<BUILD_CODE>)`:

| Value | Source |
|-------|--------|
| `RELEASE` | `version.txt`, the last released version; it arrives with m2.s4, and until then the binary reads `dev` |
| `SHA` | `git rev-parse --short HEAD`, plus `.dirty` when `git status --porcelain` reports anything |
| `BUILD_CODE` | `git rev-list --count HEAD`; a shallow clone undercounts |

A build that skips the Makefile (`go build`, `go run`, `go install`) reads `dev`.

## `make doctor`

`triage.yaml` checks `git`, `go`, `node`, `npm` and `goreleaser`. Install triage with
`brew install lolay/tap/triage`.

## CI map

[`.github/workflows/ci.yml`](./.github/workflows/ci.yml) runs on every pull
request, drafts included, one run per ref (a newer push cancels the run it
supersedes), with read-only `contents` permission.

| Job | Go | Runs |
|-----|----|------|
| `make ci, make doctor` | the pin (`.go-version`) | checks out all history and tags, sets up Node 24, installs goreleaser (install only) and triage, then `make doctor STRICT=1` and `make ci` |
| `build, test (oldest supported Go)` | the floor (`go.mod`) | `go build ./...`, `go test ./...` |
