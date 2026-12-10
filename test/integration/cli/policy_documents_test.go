//go:build integration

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

package cli

import "testing"

// TestPolicyDocuments_PutGetAcrossTransports stores a signed policy document
// and reads it back on every transport.
func TestPolicyDocuments_PutGetAcrossTransports(t *testing.T) {
	RunForAllTransports(t, "PolicyDocumentsPutGet", func(t *testing.T, runner *TestRunner) {
		name := UniqueKey("policy-doc")
		runner.RunAndAssert(PolicyPutCommand("admission", name, 1, `{"intake":"open"}`))
		runner.RunAndAssert(PolicyGetCommand("admission", name, `"intake"`, `"open"`))
	})
}
