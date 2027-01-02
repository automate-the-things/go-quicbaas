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
	"path/filepath"
	"testing"
	"time"
)

// TestPolicyDocuments_ClusterSoftwareKMSRefusesPut pins that the integration
// cluster, whose KMS backend is software (keys on each node alone), refuses
// to sign a policy document on every transport: a peer could not verify it.
// The signed round trip runs against a standalone node below.
func TestPolicyDocuments_ClusterSoftwareKMSRefusesPut(t *testing.T) {
	RunForAllTransports(t, "PolicyDocumentsClusterRefusal", func(t *testing.T, runner *TestRunner) {
		name := UniqueKey("policy-doc")
		put := PolicyPutCommand("intake", name, 1, `{"intake":"open"}`)
		put.ExpectSuccess, put.ExpectOutput = false, nil
		put.ExpectError = []string{"unavailable"}
		runner.RunAndAssert(put)
	})
}

// TestPolicyDocuments_EmbeddedPutGetAcrossInvocations stores a signed policy
// document with the CLI on the embedded transport and reads it back from a
// second CLI process: QUICBAAS_EMBEDDED_DATA_DIR keeps the embedded node's
// store, KMS keys included, between the two invocations.
func TestPolicyDocuments_EmbeddedPutGetAcrossInvocations(t *testing.T) {
	runner := newBarrierEmbeddedRunner(t)
	// A directory the CLI makes itself, mode 0700: t.TempDir() can be open to
	// group and others, which the CLI refuses.
	env := []string{"QUICBAAS_EMBEDDED_DATA_DIR=" + filepath.Join(t.TempDir(), "store")}
	name := UniqueKey("policy-doc")

	put := PolicyPutCommand("intake", name, 1, `{"intake":"open"}`)
	put.Env, put.Timeout = env, 90*time.Second
	runner.RunAndAssert(put)

	get := PolicyGetCommand("intake", name, `"intake"`, `"open"`)
	get.Env, get.Timeout = env, 90*time.Second
	runner.RunAndAssert(get)
}
