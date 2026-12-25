#!/usr/bin/env bash
# Fails when the committed Go types aren't what `make generate` writes from the
# OpenAPI document. Writes nothing in the tree.
set -euo pipefail

config=internal/broker/gen/oapi-codegen.yaml
document=openapi/session-v1.yaml
committed=internal/broker/gen/types.gen.go

fresh=$(mktemp)
trap 'rm -f "$fresh"' EXIT

go tool oapi-codegen -config "$config" -o "$fresh" "$document"
if ! diff -u "$committed" "$fresh"; then
  echo "check-generated: $committed is stale; run: make generate" >&2
  exit 1
fi
