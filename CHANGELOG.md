# Changelog

All notable changes to this project are recorded here.
Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [v0.1.0] - 2026-12-26

### Added

- The `passbroker` command line: `--version`, `--help`, `help`, `completion` and
  a man page. `status`, `start`, `add`, `extend`, `end`, `try`, `token`, `config`
  and `serve` are placeholders that exit `3` with `not built yet`.
- The `session/v1` contract (`openapi/session-v1.yaml`, `compat.yaml`), a fake
  broker that serves it (`cmd/fakebroker`) and the conformance suite
  (`conformance/`), for building and testing a broker or a client. All three ship
  as source at the release tag.
