// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

//go:build integration

// Package statebackend proves the OpenTofu http state backend served at
// /api/v1/state/{name} end to end: the stock tofu binary stores, reads,
// locks, unlocks and deletes state on a running cluster over REST, and the
// endpoint refuses a caller without a client certificate and keeps each
// tenant's state to that tenant (#3548).
package statebackend

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
)

// tofuBinary is the OpenTofu CLI the tests drive. The integration image
// installs the pinned release (test/integration/Dockerfile).
const tofuBinary = "tofu"

// TestMain fails the package at once when tofu is missing, rather than
// failing every test on the same cause.
func TestMain(m *testing.M) {
	if _, err := exec.LookPath(tofuBinary); err != nil {
		fmt.Fprintf(os.Stderr, "state-backend integration tests need the %s binary on PATH: %v\n", tofuBinary, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
