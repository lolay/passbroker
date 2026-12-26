# Releasing passbroker

Status: built, not yet released (roadmap m2.s4). The workflows, scripts and
goreleaser config are in place and a snapshot builds all six archives. `v0.1.0`, the
first release, also carries the session/v1 contract, the fake broker and the
conformance suite, as source at the tag ([roadmap.md](roadmap.md) H2); it waits for
the three secrets and the first Release dispatch.

Maintainer guide for cutting a release of the `passbroker` CLI on
`lolay/passbroker`. The design is [cli.md](cli.md) "Distribution", and the target
reference is [`Makefile.md`](../Makefile.md).

## Core rule: remote pushes happen last

Everything that can fail locally (compile, the cross-build matrix, the man page,
archives, checksums) must succeed before anything goes live. The remote pushes
then run in a fixed order, each only after the one before it succeeded, so a
failure leaves the smallest possible blast radius:

```mermaid
flowchart TD
    dispatch["Release workflow (release.yml): bump, commit, tag"] --> tag["push tag vX.Y.Z"]
    tag --> rel["publish.yml, release job: goreleaser builds and uploads the GitHub release"]
    rel --> brew["homebrew job: Formula/passbroker.rb to lolay/homebrew-tap"]
    brew --> scoop["scoop job: bucket/passbroker.json to lolay/scoop-bucket"]
    brew --> vbrew["verify-brew job: brew install on macOS"]
    scoop --> vscoop["verify-scoop job: scoop install on Windows"]
```

| Order | What | Where | Run by |
|-------|------|-------|--------|
| 0 | `version.txt` and `CHANGELOG.md` bump, commit `release vX.Y.Z`, tag `vX.Y.Z` | `lolay/passbroker` | `release.yml` (`scripts/bump_version.py`) |
| 1 | Build, archive and checksum every target, then upload the GitHub release | `lolay/passbroker` | `publish.yml` `release` job: `make release` (goreleaser) |
| 2 | Homebrew formula | `lolay/homebrew-tap` | `publish.yml` `homebrew` job: `make publish-formula` (`scripts/publish-formula.sh`) |
| 3 | Scoop manifest | `lolay/scoop-bucket` | `publish.yml` `scoop` job: `make publish-scoop` (`scripts/publish-scoop.sh`) |
| 4 | Install what was published and check `--version` | macOS and Windows runners | `publish.yml` `verify-brew` and `verify-scoop` jobs |

**Why this order.** The formula and the manifest point at
`releases/download/vX.Y.Z/...` URLs and carry the sha256 of each archive, so the
assets must exist first. The `homebrew` and `scoop` jobs render from the
`checksums.txt` on the published release, which
`scripts/fetch-release-checksums.sh` first checks is a published (not draft)
release holding every archive the file lists. They never name an asset that
isn't there. The jobs are chained with `needs:`, so a failed step stops the
ones after it.

## What a release holds

- Six archives, `passbroker_X.Y.Z_<os>_<arch>`, for darwin, linux and windows on
  amd64 and arm64: `.tar.gz`, and `.zip` on Windows. Each holds the binary,
  `man/man1/passbroker.1`, `LICENSE` and `README.md`.
- `checksums.txt`. Nothing is signed yet ([cli.md](cli.md) Q1).
- The man page comes from the binary (`make man`, which goreleaser runs before
  it builds). It is dated by the commit, and every archive entry takes the
  commit's time, so rebuilding one commit with the same Go and goreleaser gives
  the same checksums.
- The Homebrew formula installs the binary and the man pages. Scoop installs the
  binary only; it has no man pages.

## Versioning

[Semantic Versioning](https://semver.org/), tagged `vMAJOR.MINOR.PATCH`, with no
pre-release suffixes: every tag is a stable release.

- **`version.txt` holds the last released version**, not the next planned one.
  Only the Release workflow rewrites it, at tag time, when the maintainer picks
  `patch`, `minor` or `major`. It reads `0.0.0` before any release, so the first
  one is a `minor`: `0.1.0`.
- **Every build reads `<release>+<sha> (<buildCode>)`**, for example
  `passbroker 0.1.0+abc1234 (42)`: the release, the short HEAD sha (`.dirty`
  appended when the tree has uncommitted changes), then the commit count
  (`git rev-list --count HEAD`). `make build` stamps it; a plain `go build` or
  `go install` prints `passbroker dev`. See "The build version" in
  [`Makefile.md`](../Makefile.md).
- **The release build and a local build of one commit print the same string.**
  goreleaser stamps the `RELEASE`, `SHA` and `BUILD_CODE` the Makefile
  computes, so the checkout that builds must have full history: a shallow clone
  undercounts the build code.
- **Build metadata stays out of identities.** The archive names, the tag, the
  formula and the manifest carry the plain `X.Y.Z`; the `+sha` appears only in
  `passbroker --version` and in snapshot archive names.
- **The changelog is assembled from [`.changelog/`](../.changelog/README.md)
  fragments.** The release step writes them into `CHANGELOG.md` under
  `## [vX.Y.Z] - date` and deletes them. The first release creates the file.

| Level | When |
|-------|------|
| `patch` | Bug fixes only |
| `minor` | A backward-compatible feature |
| `major` | A breaking change to the CLI, flags or config. On `0.x`, a breaking change may be a minor; say so in the changelog |

## Pre-flight

On `main`, before dispatching the Release workflow:

1. **CI is green on the commit you are releasing**, and `make ci` passes locally.
2. **The fragments describe what ships:** `python3 scripts/changelog.py preview`.
3. **The release config is valid:** `make release-check`. For a full dry run,
   `make snapshot` builds the six archives and `checksums.txt` into `dist/`
   without publishing, and `DRY_RUN=1 scripts/publish-formula.sh <release>+<sha> dist`
   and `DRY_RUN=1 scripts/publish-scoop.sh <release>+<sha> dist` print the
   rendered formula and manifest without cloning or pushing, with the
   snapshot's version string from the archive names in `dist/`.
4. **The level is right:** `make bump LEVEL=<level> DRY_RUN=1` prints the new
   version and writes nothing.
5. **The secrets exist** ("Required secrets") and, for a first release, the
   checklist below is done.
6. **Dispatch from `main`**, or for a hotfix from a release line branch
   ("Hotfixes").

## Cutting a release

Go to **Actions, Release, Run workflow**, keep the branch `main`, pick the
`level` and click **Run workflow**.
[`release.yml`](../.github/workflows/release.yml) then:

1. Checks out the branch with full history, holding no write token.
2. Refuses unless the branch is `main`, `release/vX` or `release/vX.Y`.
3. Runs `scripts/bump_version.py <level>`, which rewrites `version.txt` and
   writes the changelog section.
4. Refuses if the tag `vX.Y.Z` already exists.
5. Commits `release vX.Y.Z`, tags `vX.Y.Z` and pushes both together with
   `RELEASE_TAG_PAT`, the only step that reads it.

The tag push starts [`publish.yml`](../.github/workflows/publish.yml). A push
made with `GITHUB_TOKEN` would not start another workflow, which is why
`release.yml` pushes with `RELEASE_TAG_PAT`.

Watch it with `make gh-runs-watch`, and check `make gh-runs-status` afterwards.

Both workflows start only from a manual dispatch or a pushed version tag, which
take write access: nothing a fork or a pull request does reaches them.

### Re-running a failed publish

`publish.yml` runs once per tag and never cancels a run halfway. When a job
fails:

- **Re-run failed jobs** from the run's page re-runs only the job that failed
  and those after it. This is the usual fix for a flaky push or install check.
- **Actions, Publish, Run workflow** with the `tag` input (`vX.Y.Z`, an existing
  tag) re-runs every job. It is safe: the `release` job skips goreleaser when
  the GitHub release is already complete, and the publish scripts commit nothing
  when the file is already at that version.
- **A release left half uploaded** (the `release` job died after some assets):
  goreleaser uploads into a draft and publishes it only when every asset is up,
  so nothing public is half done. Dispatch Publish with the tag, which makes a
  new release, then delete the leftover draft from the Releases page, **keeping
  the tag**.
- **The tag check fails** (`version.txt` doesn't hold the tag's version): the
  tag was cut from a commit whose `version.txt` disagrees with it. Don't move
  a published tag; fix forward with a new release.
- **A verify job fails** after the pushes: the release is already public. Read
  why, then re-run the job if the runner was at fault, or fix forward.

Never re-run the Release workflow to repair a publish: it would bump again.

### Hotfixes

To patch an old line, branch `release/vX` (a major line: patch or minor bumps
within `X.*`) or `release/vX.Y` (a minor line: patch bumps within `X.Y.*`) from
the tag, land the fix there, and dispatch Release with **Use workflow from** set
to that branch. The bump refuses a level that would leave the line.

A hotfix older than the newest tag gets its GitHub release and nothing else:
it isn't marked latest, and the tap and the bucket, which hold one version each,
stay on the newest one (`publish.yml` skips both jobs and their checks).

## Emergency local path

Use this only when the workflows can't run. The remote-mutating targets sit
under `##@ Danger` and refuse without their `CONFIRM_*` variable. There is no
`tag` target: tags normally come from the Release workflow.

The tag push is what starts `publish.yml`, so to publish from your machine,
disable that workflow first, or the two race for the same release.

```bash
# 0. Only to publish from this machine (step 2): keep the tag push from publishing.
gh workflow disable publish.yml --repo lolay/passbroker

# 1. Bump, commit and tag by hand, from a clean main with full history:
make bump LEVEL=patch            # rewrites version.txt and CHANGELOG.md
git add CHANGELOG.md             # untracked before the first release
git commit -am "release vX.Y.Z"
git tag -a vX.Y.Z -m vX.Y.Z      # pushing the branch and the tag is outward-facing: confirm first
git push --atomic origin HEAD vX.Y.Z   # starts publish.yml unless disabled; stop here if it should publish

# 2. Publish from the pushed tag locally, in the same order (step 0 done):
git checkout vX.Y.Z
CONFIRM_RELEASE=1 make release
CONFIRM_PUBLISH_FORMULA=1 make publish-formula VERSION=X.Y.Z
CONFIRM_PUBLISH_SCOOP=1 make publish-scoop VERSION=X.Y.Z
gh workflow enable publish.yml --repo lolay/passbroker
```

`make release` needs `GITHUB_TOKEN` in the environment, `publish-formula` needs
`HOMEBREW_TAP_TOKEN` and `publish-scoop` needs `SCOOP_BUCKET_TOKEN`. The last
two read the checksums from `dist/`, which `make release` fills. For a hotfix
older than the newest release, pass `MAKE_LATEST=false` to `make release` and
skip the two publish targets. A machine
without goreleaser passes
`GORELEASER="go run github.com/goreleaser/goreleaser/v2@v2.20.7"`.

## Required secrets

Three secrets of the `release` environment on `lolay/passbroker` (Settings,
Environments), which only `main` and `v*.*.*` tags may enter, so a workflow on
any other branch can't read them. A job that uses one names the environment. A
hotfix dispatched from a `release/*` branch needs that branch allowed there
first. The GitHub release upload uses the run's own `github.token`, which needs
no secret. A secret is read only through `secrets.<NAME>`, into the one step that
uses it, and never written to a file or a clone URL.

| Secret | Used by | Scope it needs |
|--------|---------|----------------|
| `RELEASE_TAG_PAT` | `release.yml` push step, so the tag starts `publish.yml` | Fine-grained PAT on `lolay/passbroker`: Contents read and write. It must be able to push the release commit to `main` (and to a `release/*` branch) and the tag, so if a branch ruleset or protection requires pull requests, the token's owner needs bypass for it |
| `HOMEBREW_TAP_TOKEN` | `publish.yml` `homebrew` job, `scripts/publish-formula.sh` | Fine-grained PAT on `lolay/homebrew-tap` only: Contents read and write |
| `SCOOP_BUCKET_TOKEN` | `publish.yml` `scoop` job, `scripts/publish-scoop.sh` | Fine-grained PAT on `lolay/scoop-bucket` only: Contents read and write |

Give each token the one repository it needs and nothing else, and set an
expiry. The token reaches `git` as an `http.extraheader` through its
environment, so it is in no command line, clone URL or `.git/config`, and its
base64 form is masked in the Actions log, since Actions masks only the raw
secret. The publish scripts commit as `passbroker-release-bot`. To rotate a
token, replace the secret's value and re-run a failed publish.

## First-release checklist

Do these once, before or with the first Release dispatch:

- [ ] Create the three secrets above.
- [ ] Add `passbroker` to the README of `lolay/homebrew-tap` and of
      `lolay/scoop-bucket`. The first release creates `Formula/passbroker.rb`
      and `bucket/passbroker.json` itself.
- [ ] Confirm `lolay/scoop-bucket` carries the `scoop-bucket` GitHub topic, so
      scoop.sh indexes it.
- [ ] Run `make release-check`, and `make snapshot` with the `DRY_RUN=1` publish
      scripts, as in the pre-flight.
- [ ] Dispatch Release from `main` with `level=minor` and watch every Publish job
      go green.
- [ ] Remove the "Status: design" banner from the README.

## Post-release verification

The verify jobs cover `brew install`, `scoop install` and `--version`. Beyond
them:

1. The GitHub release holds six archives and `checksums.txt`.
2. `Formula/passbroker.rb` on `lolay/homebrew-tap` and `bucket/passbroker.json`
   on `lolay/scoop-bucket` name `X.Y.Z`.
3. `version.txt` on `main` holds `X.Y.Z`, `CHANGELOG.md` has a `## [vX.Y.Z]`
   section and `.changelog/` holds only its README.

## Distribution channels

| Channel | Status |
|---------|--------|
| Homebrew tap `lolay/tap/passbroker` | Primary (macOS, Linux and WSL) |
| Scoop bucket `lolay/scoop-bucket` | Primary (native Windows) |
| GitHub Releases | Primary (all six targets) |
| `go install github.com/lolay/passbroker/cmd/passbroker@latest` | Works, but prints `passbroker dev`, and installs no man page |
