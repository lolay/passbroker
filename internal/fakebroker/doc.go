// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

// Package fakebroker is a broker that speaks session/v1 from memory, so the CLI
// can be built and tested with no hosted service, account or phone
// (specs/fake-broker.md). It grants access to nobody real: whoever holds a *Broker
// plays the person.
package fakebroker
