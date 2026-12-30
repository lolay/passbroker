#!/usr/bin/env bash
# Fails when the committed Go types aren't what `make generate` writes from the
# OpenAPI document. Writes nothing in the tree.
set -euo pipefail

committed=internal/broker/gen/types.gen.go

fresh=$(mktemp)
trap 'rm -f "$fresh"' EXIT

scripts/generate.sh "$fresh"
if ! diff -u "$committed" "$fresh"; then
  echo "check-generated: $committed is stale; run: make generate" >&2
  exit 1
fi
