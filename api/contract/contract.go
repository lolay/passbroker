// Copyright 2026 Lolay, Inc.
// SPDX-License-Identifier: Apache-2.0

// Package contract holds the public contract's files, for a broker that serves
// them: the OpenAPI document and which CLI works with which broker
// (specs/session-v1.md).
package contract

import _ "embed"

// OpenAPIYAML is session-v1.yaml, the session/v1 contract.
//
//go:embed session-v1.yaml
var OpenAPIYAML []byte

// CompatYAML is compat.yaml: the contract version this release implements and the
// oldest CLI a broker built from it accepts.
//
//go:embed compat.yaml
var CompatYAML []byte
