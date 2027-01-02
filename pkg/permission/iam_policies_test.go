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

package permission

import (
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// iamPolicies is the family of a tenant's IAM policies.
var iamPolicies = []qrdbsdk.Permission{
	IAMPoliciesCreate, IAMPoliciesRead, IAMPoliciesList,
	IAMPoliciesUpdate, IAMPoliciesDelete, IAMPoliciesTest,
}

// TestIAMPolicies_AreNotThePolicyDocumentPermissions pins the split between a
// tenant's IAM policies and its signed policy documents: no iam_policies
// string is one of the policy document strings, the two families are
// different resources (so no resource wildcard covers both), and a role that
// holds only policies:read is refused every iam_policies permission.
func TestIAMPolicies_AreNotThePolicyDocumentPermissions(t *testing.T) {
	documents := []qrdbsdk.Permission{PolicyDocumentsRead, PolicyDocumentsWrite}
	for _, p := range iamPolicies {
		assert.Equalf(t, "iam_policies", qrdbsdk.PermissionResource(p), "%s resource", p)
		for _, d := range documents {
			assert.NotEqualf(t, d, p, "%s is the policy document permission %s", p, d)
			assert.NotEqualf(t, qrdbsdk.PermissionResource(d), qrdbsdk.PermissionResource(p),
				"%s and %s share a resource", p, d)
		}
	}

	Register()
	const docReader = "test-policy-documents-reader"
	qrdbsdk.RegisterPermissionRoleGrant(docReader, PolicyDocumentsRead)

	require.True(t, qrdbsdk.HasPermissionRoleGrant(docReader, PolicyDocumentsRead),
		"the role must hold policies:read")
	for _, p := range iamPolicies {
		assert.Falsef(t, qrdbsdk.HasPermissionRoleGrant(docReader, p),
			"a role holding only policies:read is granted %s", p)
	}
}
