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
    pre-commit -.-> ci
    man --> build
    snapshot -.-> man
    release -.-> man

    init
    doctor
    format
    clean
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
| `init` | `go mod download`, the tools included; safe to re-run |
| `doctor` | Read-only: `triage` against [`triage.yaml`](./triage.yaml); `MODE=default\|release`, `STRICT=1` |
| `build` | `go build -ldflags "-X ..." -o bin/ ./cmd/...`, stamped with the build version (below) |
| `lint` | `golangci-lint fmt --diff`, `go mod tidy -diff`, `go vet`, `golangci-lint run`; writes nothing |
| `format` | `golangci-lint fmt` (gofmt, goimports) and `go mod tidy` |
| `test` | `go test -race -cover ./...` (the race detector needs a C compiler) |
| `vuln` | `govulncheck ./...`; a vulnerability the code calls fails it. Reads <https://vuln.go.dev> |
| `ci` | `build`, `lint`, `test`, `vuln`: the full pre-push gate |
| `pre-commit` | Alias of `ci` |
| `man` | `build`, then write `man/man1/passbroker.1` from the binary, dated by the commit |
| `clean` | Remove `bin/`, `dist/` and the generated man page |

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
there and nothing else needs installing. The first run compiles them, which takes
a few minutes. Update one with `go get -tool <package>@<version>`. No target runs
`oapi-codegen` yet. Lint rules are in [`.golangci.yml`](./.golangci.yml).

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
| `RELEASE` | `version.txt`, the last released version (`0.0.0` before the first release) |
| `SHA` | `git rev-parse --short HEAD`, plus `.dirty` when `git status --porcelain` reports anything |
| `BUILD_CODE` | `git rev-list --count HEAD`; a shallow clone undercounts |

A build that skips the Makefile (`go build`, `go run`, `go install`) reads `dev`.
`snapshot` and `release` hand goreleaser the same three values.

## `make doctor`

`triage.yaml` checks `git`, `go` and `goreleaser`. Install triage with
`brew install lolay/tap/triage`.

## CI map

[`.github/workflows/ci.yml`](./.github/workflows/ci.yml) runs on every pull
request, drafts included, one run per ref (a newer push cancels the run it
supersedes), with read-only `contents` permission.
[`release.yml`](./.github/workflows/release.yml) and
[`publish.yml`](./.github/workflows/publish.yml) release and publish
([releasing.md](./specs/releasing.md)).

| Job | Go | Runs |
|-----|----|------|
| `make ci, make doctor` | the pin (`.go-version`) | installs goreleaser (install only) and triage, then `make doctor STRICT=1`, `make release-check` and `make ci` |
| `build, test (oldest supported Go)` | the floor (`go.mod`) | `go build ./...`, `go test ./...` |
