// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

// Package conformance checks that a broker speaks session/v1
// (specs/session-v1.md "Conformance suite"). It runs black box over HTTP against
// a base URL. What a person does isn't in the contract, so the broker's tests
// supply a Person:
//
//	func TestConformance(t *testing.T) {
//		conformance.Run(t, conformance.Target{
//			BaseURL: url, Person: myPerson{}, Organization: "acme", Account: "alex@example.com",
//		})
//	}
//
// The suite changes what its person and organization can do, and undoes it. Run
// it against an organization nothing else is using, and don't run it twice at
// once: its cases run one after another for the same reason.
package conformance
