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
