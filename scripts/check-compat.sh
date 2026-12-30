#!/usr/bin/env bash
# Checks compat.yaml against the OpenAPI document: `contract` equals info.version,
# and both of compat.yaml's values are MAJOR.MINOR.PATCH.
# Usage: scripts/check-compat.sh [compat.yaml] [openapi.yaml]
set -euo pipefail

compat=${1:-api/contract/compat.yaml}
document=${2:-api/contract/session-v1.yaml}
semver='^[0-9]+\.[0-9]+\.[0-9]+$'

fail() {
  echo "check-compat: $*" >&2
  exit 1
}

# The value of a top-level `key:` in compat.yaml.
compat_value() {
  awk -v key="$1:" '$1 == key { print $2 }' "$compat"
}

contract=$(compat_value contract)
minimum_cli=$(compat_value minimumCli)
# `version:` directly under the top-level `info:` block, quotes removed.
version=$(awk '
  /^[^ #]/ { in_info = ($0 == "info:") }
  in_info && /^  version:/ { gsub(/["\047]/, "", $2); print $2 }
' "$document")

[[ $contract =~ $semver ]] || fail "$compat: contract is '$contract', not MAJOR.MINOR.PATCH"
[[ $minimum_cli =~ $semver ]] || fail "$compat: minimumCli is '$minimum_cli', not MAJOR.MINOR.PATCH"
[[ $contract == "$version" ]] ||
  fail "$compat says contract $contract, but info.version in $document is '$version'"
