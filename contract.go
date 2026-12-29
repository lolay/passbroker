// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

// Package passbroker holds the public contract's files, for a broker that serves
// them: the OpenAPI document and which CLI works with which broker
// (specs/session-v1.md). The files are embedded here because a Go file can only
// embed what sits beside or below it, and compat.yaml is at the module root.
package passbroker

import _ "embed"

// OpenAPIYAML is openapi/session-v1.yaml, the session/v1 contract.
//
//go:embed openapi/session-v1.yaml
var OpenAPIYAML []byte

// CompatYAML is compat.yaml: the contract version this release implements and the
// oldest CLI a broker built from it accepts.
//
//go:embed compat.yaml
var CompatYAML []byte
