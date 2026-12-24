#!/usr/bin/env bash
# Fails when the OpenAPI document breaks the last release: `oasdiff breaking`
# against the highest vMAJOR.MINOR.PATCH tag that HEAD contains and that has the
# document. With no such tag there is nothing to compare, and it passes.
#
# openapi/oasdiff-severity.txt (oasdiff takes no comments in it) sets the levels
# to specs/session-v1.md "Versioning and compatibility": clients ignore unknown
# enum values, so a new value or union member is a warning; servers keep every
# member a released CLI sends, so dropping a request member is an error, and a CLI
# reads optional response members, so dropping one of those is an error too.
# Usage: scripts/check-breaking.sh <oasdiff command...>
set -euo pipefail

document=openapi/session-v1.yaml
levels=openapi/oasdiff-severity.txt

# A shallow clone can hide the tags, which would pass without checking anything.
if [[ $(git rev-parse --is-shallow-repository) == true ]]; then
  echo "check-breaking: shallow clone; run: git fetch --unshallow --tags" >&2
  [[ -z ${CI:-} ]] || exit 1
fi

tags=$(git tag --merged HEAD --list 'v*' --sort=-v:refname)
base=
while IFS= read -r tag; do
  [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || continue
  if git cat-file -e "$tag:$document" 2>/dev/null; then
    base=$tag
    break
  fi
done <<<"$tags"

if [[ -z $base ]]; then
  echo "check-breaking: no release tag has $document yet; nothing to compare"
  exit 0
fi

echo "check-breaking: $document against $base"
"$@" breaking --fail-on ERR --fetch=false --severity-levels "$levels" "$base:$document" "$document"
