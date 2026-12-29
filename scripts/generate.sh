#!/usr/bin/env bash
# Writes the Go types from the OpenAPI document to the file named, under the
# licence header every source file carries, which oapi-codegen can't add.
set -euo pipefail

out=${1:?usage: scripts/generate.sh <file>}
config=internal/broker/gen/oapi-codegen.yaml
document=openapi/session-v1.yaml

types=$(mktemp)
trap 'rm -f "$types"' EXIT

go tool oapi-codegen -config "$config" -o "$types" "$document"
{
  printf '// Copyright 2026 The passbroker Authors\n// SPDX-License-Identifier: Apache-2.0\n\n'
  cat "$types"
} >"$out"
