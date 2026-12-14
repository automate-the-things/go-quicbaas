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

import (
	"testing"
	"time"
)

// TestPolicyDocuments_PutGetAcrossTransports stores a signed policy document
// and reads it back on every transport.
func TestPolicyDocuments_PutGetAcrossTransports(t *testing.T) {
	RunForAllTransports(t, "PolicyDocumentsPutGet", func(t *testing.T, runner *TestRunner) {
		name := UniqueKey("policy-doc")
		runner.RunAndAssert(PolicyPutCommand("intake", name, 1, `{"intake":"open"}`))
		runner.RunAndAssert(PolicyGetCommand("intake", name, `"intake"`, `"open"`))
	})
}

// TestPolicyDocuments_EmbeddedPutGetAcrossInvocations stores a signed policy
// document with the CLI on the embedded transport and reads it back from a
// second CLI process: QUICBAAS_EMBEDDED_DATA_DIR keeps the embedded node's
// store, KMS keys included, between the two invocations.
func TestPolicyDocuments_EmbeddedPutGetAcrossInvocations(t *testing.T) {
	runner := NewTestRunner(t, TransportEmbedded, "embedded")
	env := []string{"QUICBAAS_EMBEDDED_DATA_DIR=" + t.TempDir()}
	name := UniqueKey("policy-doc")

	put := PolicyPutCommand("intake", name, 1, `{"intake":"open"}`)
	put.Env, put.Timeout = env, 90*time.Second
	runner.RunAndAssert(put)

	get := PolicyGetCommand("intake", name, `"intake"`, `"open"`)
	get.Env, get.Timeout = env, 90*time.Second
	runner.RunAndAssert(get)
}
