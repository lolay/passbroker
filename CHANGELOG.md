# Changelog

All notable changes to this project are recorded here.
Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [v0.2.0] - 2026-12-30

### Changed

- Building from source (`go install`, `go run` or `make build`) needs Go 1.27 or later.
  The released binaries need no Go.
- The fake broker answers `400` to a member repeated anywhere in a request body, as it
  already did at the top level, and its log names a request's id and route, not its
  path.
- `go install` and `go run` take new paths:
  `github.com/lolay/passbroker/cli/cmd/passbroker` and
  `github.com/lolay/passbroker/api/fake/cmd/fakebroker`. Homebrew, Scoop and the
  release archives don't change.
- Go importers: the conformance suite is `github.com/lolay/passbroker/api/conformance`,
  and the contract's files are `github.com/lolay/passbroker/api/contract`, package
  `contract`, in place of the module's root package.

## [v0.1.0] - 2026-12-26

### Added

- The `passbroker` command line: `--version`, `--help`, `help`, `completion` and
  a man page. `status`, `start`, `add`, `extend`, `end`, `try`, `token`, `config`
  and `serve` are placeholders that exit `3` with `not built yet`.
- The `session/v1` contract (`openapi/session-v1.yaml`, `compat.yaml`), a fake
  broker that serves it (`cmd/fakebroker`) and the conformance suite
  (`conformance/`), for building and testing a broker or a client. All three ship
  as source at the release tag.
