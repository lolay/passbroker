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
    man --> build
    snapshot -.-> man
    release -.-> man

    init
    doctor
    format
    clean
    generate
    bump
    release-check
    publish-formula
    publish-scoop
```

Solid arrows are prerequisites, run in order. The dotted arrows are an alias
(`pre-commit`) and goreleaser running `make man` before it builds (`snapshot`,
`release`). The rest stand alone.

## Targets

### Develop

| Target | Description |
|--------|-------------|
| `help` | List targets (the default goal) |
| `init` | `npm ci` when `node_modules/` is missing or stale, then `go mod download`, the tools included; safe to re-run |
| `doctor` | Read-only: `triage` against [`triage.yaml`](./triage.yaml); `MODE=default\|release`, `STRICT=1` |
| `build` | `go build -ldflags "-X ..." -o bin/ ./cli/cmd/... ./api/fake/cmd/...`, stamped with the build version (below) |
| `lint` | `openapi-lint`, `openapi-compat` and `generate-check` (below), then `golangci-lint fmt --diff`, `go mod tidy -diff`, `go vet`, `golangci-lint run`; writes nothing in the tree |
| `format` | `golangci-lint fmt` (gofmt, goimports) and `go mod tidy` |
| `test` | `go test -race -cover ./...` (the race detector needs a C compiler), the [conformance suite](./specs/session-v1.md#conformance-suite) against the fake broker included, which waits on real time for about a minute |
| `vuln` | `govulncheck ./...`; a vulnerability the code calls fails it. Reads <https://vuln.go.dev> |
| `ci` | `build`, `lint`, `test`, `vuln`, `openapi-breaking`: the full pre-push gate |
| `pre-commit` | Alias of `ci` |
| `man` | `build`, then write `man/man1/passbroker.1` from the binary, dated by the commit |
| `clean` | Remove `bin/`, `dist/` and the generated man page |

### Contract

[`api/contract/session-v1.yaml`](./api/contract/session-v1.yaml) is the session/v1 contract;
[`specs/session-v1.md`](./specs/session-v1.md) explains it.

| Target | Description |
|--------|-------------|
| `generate` | Write the Go types (types only, no server or client) to `internal/broker/gen/types.gen.go`, configured by `internal/broker/gen/oapi-codegen.yaml`, under the licence header ([`scripts/generate.sh`](./scripts/generate.sh)). Commit the result |
| `generate-check` | Fail if `generate` would change that file; writes nothing in the tree ([`scripts/check-generated.sh`](./scripts/check-generated.sh)) |
| `openapi-lint` | `redocly lint` with [`redocly.yaml`](./redocly.yaml): the `recommended-strict` rules, warnings failing |
| `openapi-compat` | [`scripts/check-compat.sh`](./scripts/check-compat.sh): [`compat.yaml`](./api/contract/compat.yaml)'s `contract` equals the document's `info.version`, and both values are `MAJOR.MINOR.PATCH` |
| `openapi-breaking` | [`scripts/check-breaking.sh`](./scripts/check-breaking.sh): `oasdiff breaking` against the highest `vMAJOR.MINOR.PATCH` tag that `HEAD` contains and that has the document, at its path now or at the one up to v0.1.0; passes while there is none. Levels in `api/contract/oasdiff-severity.txt`. A shallow clone fails it in CI and warns elsewhere |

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

### Release

[`specs/releasing.md`](./specs/releasing.md) is the release guide.

| Target | Description |
|--------|-------------|
| `bump` | `scripts/bump_version.py`: rewrite `version.txt` and write `CHANGELOG.md` from the `.changelog/` fragments (`LEVEL=patch\|minor\|major`; `DRY_RUN=1` writes nothing) |
| `snapshot` | `goreleaser release --snapshot --clean`: all six archives and `checksums.txt` in `dist/`, publishing nothing |
| `release-check` | `goreleaser check`, then `scripts/changelog.py check` |

`snapshot`, `release-check` and `release` run `goreleaser`;
`GORELEASER="go run github.com/goreleaser/goreleaser/v2@v2.20.7"` runs them
without it installed.

### Danger

These change things outside the working tree, so each refuses to run without its
`CONFIRM_*` variable. The Publish workflow runs all three.

| Target | Confirm | Does |
|--------|---------|------|
| `publish-formula` | `CONFIRM_PUBLISH_FORMULA=1` | Push `Formula/passbroker.rb` to `lolay/homebrew-tap` (`VERSION=x.y.z`; checksums from `dist/`; `HOMEBREW_TAP_TOKEN`) |
| `publish-scoop` | `CONFIRM_PUBLISH_SCOOP=1` | Push `bucket/passbroker.json` to `lolay/scoop-bucket` (`VERSION=x.y.z`; checksums from `dist/`; `SCOOP_BUCKET_TOKEN`) |
| `release` | `CONFIRM_RELEASE=1` | `goreleaser release --clean`: publish the GitHub release for the current tag (`GITHUB_TOKEN`) |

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

## Coverage

`make test` prints coverage per package. It's a review signal, not a gate: the
target is 80%, 90% for libraries and 95% for security-sensitive code. Exempt:

| Package | Why |
|---------|-----|
| `api/contract` | Only embeds the contract's files; no statements |
| `cli/cmd/passbroker` | The entry point. Its tests run the test binary as a process of its own, which coverage doesn't count, so it reads 0% |
| `internal/broker/gen` | Generated by `make generate` |

## The build version

`make build` stamps three values into `internal/buildinfo` with `-ldflags -X`,
in the form `<RELEASE>+<SHA> (<BUILD_CODE>)`:

| Value | Source |
|-------|--------|
| `RELEASE` | `version.txt`, the last released version (`0.0.0` before the first release) |
| `SHA` | `git rev-parse --short HEAD`, plus `.dirty` when `git status --porcelain` reports anything |
| `BUILD_CODE` | `git rev-list --count HEAD`; a shallow clone undercounts |

A build that skips the Makefile (`go build`, `go run`, `go install`) reads `dev`.
`snapshot` and `release` hand goreleaser the same three values.

## `make doctor`

`triage.yaml` checks `git`, `cc`, `go`, `node`, `npm` and `goreleaser`. Install triage with
`brew install lolay/tap/triage`.

## CI map

[`.github/workflows/ci.yml`](./.github/workflows/ci.yml) runs on every pull
request, drafts included, one run per ref (a newer push cancels the run it
supersedes), with read-only `contents` permission.
[`vuln.yml`](./.github/workflows/vuln.yml) runs `make vuln` daily on `main`, and on
demand, since a new advisory can fail code that hasn't changed.
[`release.yml`](./.github/workflows/release.yml) and
[`publish.yml`](./.github/workflows/publish.yml) release and publish
([releasing.md](./specs/releasing.md)).

| Job | Go | Runs |
|-----|----|------|
| `make ci, make doctor` | the pin (`.go-version`) | checks out all history and tags, sets up Node 24, installs goreleaser (install only) and triage, then `make doctor STRICT=1`, `make release-check`, `make ci` and `make snapshot` |
| `build, test (oldest supported Go)` | the floor (`go.mod`) | `go build ./...`, `go test ./...` |
