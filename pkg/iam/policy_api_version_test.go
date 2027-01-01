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

package iam

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// policyDocumentNamed returns a full policy document under apiVersion.
func policyDocumentNamed(apiVersion string) []byte {
	return []byte("apiVersion: " + apiVersion + `
kind: Policy
metadata:
  name: p1
spec:
  rules:
    - name: r1
      effect: allow
      actions: ["read"]
      resources: ["doc/*"]
`)
}

func TestParsePolicyYAML_RefusesAnotherAPIVersion(t *testing.T) {
	for _, apiVersion := range []string{
		"iam.quicbaas.io/v1",
		"abac.quicbaas.io/v1",
		"v1",
		PolicyYAMLAPIVersion + "beta1",
		PolicyYAMLABACAPIVersion + "beta1",
	} {
		t.Run(apiVersion, func(t *testing.T) {
			policy, err := ParsePolicyYAML(policyDocumentNamed(apiVersion), PolicyMetadata{Tenant: "t1"})
			require.Error(t, err)
			assert.Nil(t, policy)

			var versionErr *PolicyAPIVersionError
			require.True(t, errors.As(err, &versionErr), "error = %v", err)
			assert.Equal(t, apiVersion, versionErr.APIVersion)
			assert.True(t, errors.Is(err, ErrPolicyInvalid), "error = %v", err)
			assert.Contains(t, err.Error(), PolicyYAMLAPIVersion, "the error must state the names it accepts")
			assert.Contains(t, err.Error(), PolicyYAMLABACAPIVersion, "the error must state the names it accepts")
		})
	}
}

// A document with another name and no kind is refused for its name, not for
// a key the bare spec does not define.
func TestParsePolicyYAML_RefusesAnotherAPIVersionWithoutKind(t *testing.T) {
	_, err := ParsePolicyYAML([]byte("apiVersion: iam.quicbaas.io/v1\nrules: []\n"), PolicyMetadata{})
	var versionErr *PolicyAPIVersionError
	require.True(t, errors.As(err, &versionErr), "error = %v", err)
}

func TestParsePolicyYAML_AcceptsTheAPIVersion(t *testing.T) {
	want, err := ParsePolicyYAML(policyDocumentNamed(PolicyYAMLAPIVersion), PolicyMetadata{Tenant: "t1"})
	require.NoError(t, err)
	assert.Equal(t, PolicyYAMLAPIVersion, want.APIVersion)

	// The abac name is kept, and nothing else in the policy differs.
	got, err := ParsePolicyYAML(policyDocumentNamed(PolicyYAMLABACAPIVersion), PolicyMetadata{Tenant: "t1"})
	require.NoError(t, err)
	assert.Equal(t, PolicyYAMLABACAPIVersion, got.APIVersion)
	want.APIVersion = PolicyYAMLABACAPIVersion
	assert.Equal(t, want, got)
}

func TestParsePolicyYAML_GivesTheAPIVersionToABareSpec(t *testing.T) {
	policy, err := ParsePolicyYAML([]byte("rules: []\n"), PolicyMetadata{Tenant: "t1"})
	require.NoError(t, err)
	assert.Equal(t, PolicyYAMLAPIVersion, policy.APIVersion)
}

func TestCheckPolicyAPIVersion(t *testing.T) {
	assert.Equal(t, "iam.quicbaas.automatethethings.com/v1", PolicyYAMLAPIVersion)
	assert.Equal(t, "abac.quicbaas.automatethethings.com/v1", PolicyYAMLABACAPIVersion)
	assert.NoError(t, CheckPolicyAPIVersion(PolicyYAMLAPIVersion))
	assert.NoError(t, CheckPolicyAPIVersion(PolicyYAMLABACAPIVersion))
	assert.NoError(t, CheckPolicyAPIVersion(""), "a document without a name is given it")
	assert.Error(t, CheckPolicyAPIVersion("iam.quicbaas.io/v1"))
	assert.Error(t, CheckPolicyAPIVersion("abac.quicbaas.io/v1"))
}

// A batch import with a full policy is a submitted document: one under
// another name is refused and not stored, whatever the options.
func TestBatchProcessor_ProcessPolicies_ChecksTheAPIVersion(t *testing.T) {
	item := func(apiVersion string) PolicyImportItem {
		policy, err := ParsePolicyYAML(policyDocumentNamed(PolicyYAMLAPIVersion), PolicyMetadata{Tenant: "t1"})
		require.NoError(t, err)
		policy.APIVersion = apiVersion
		return PolicyImportItem{Policy: policy}
	}
	run := func(apiVersion string, opts BatchOptions) (*BatchOperation, error) {
		tenantMgr := newMockTenantManager()
		bp := NewIAMBatchProcessor(newMockBatchStorage(), tenantMgr)
		op := bp.createOperation("t1", BatchOperationTypePolicies, 1, opts)
		bp.processPolicies(context.Background(), op, []PolicyImportItem{item(apiVersion)}, opts)
		stored, err := tenantMgr.GetPolicy(context.Background(), "t1", "p1")
		if err == nil {
			assert.Equal(t, apiVersion, stored.APIVersion, "a policy keeps the name it was submitted with")
		}
		return op, err
	}

	for _, apiVersion := range []string{PolicyYAMLAPIVersion, PolicyYAMLABACAPIVersion} {
		t.Run(apiVersion, func(t *testing.T) {
			op, err := run(apiVersion, BatchOptions{})
			require.NoError(t, err, "the policy was not stored")
			assert.Equal(t, BatchStatusCompleted, op.Status)
		})
	}
	for _, apiVersion := range []string{"iam.quicbaas.io/v1", "abac.quicbaas.io/v1", "v1"} {
		for name, opts := range map[string]BatchOptions{
			"import":            {},
			"continue on error": {ContinueOnError: true},
			"validate only":     {ValidateOnly: true},
			"dry run":           {DryRun: true},
		} {
			t.Run(apiVersion+" "+name, func(t *testing.T) {
				op, err := run(apiVersion, opts)
				assert.Error(t, err, "a refused policy was stored")
				assert.Equal(t, BatchStatusFailed, op.Status)
				require.Len(t, op.Errors, 1)
				var versionErr *PolicyAPIVersionError
				require.True(t, errors.As(op.Errors[0].Error, &versionErr), "error = %v", op.Errors[0].Error)
				assert.Equal(t, apiVersion, versionErr.APIVersion)
			})
		}
	}
}
