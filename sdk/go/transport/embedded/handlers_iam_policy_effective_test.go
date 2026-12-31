// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package embedded

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// effectivePermsClient builds a policy client over an embedded transport whose
// policy engine authorizes through a countingAuthorizer denying deny.
func effectivePermsClient(t *testing.T, deny string) (iamsdk.PolicyClient, *countingAuthorizer) {
	t.Helper()
	authz := &countingAuthorizer{deny: deny}
	svc := newAuthorizedAdminTestService(t)
	svc.policy = iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:        iam.NewMemoryStorage(),
		RBACAuthorizer: authz,
	})
	return iamsdk.NewPolicyClient(newIAMVerbsTransport(t, svc)), authz
}

func TestEmbeddedPolicyGetEffectivePermissions_DefaultActionsAllowed(t *testing.T) {
	client, authz := effectivePermsClient(t, "doc://2")

	resp, err := client.GetEffectivePermissions(tenantCtx(policyConditionsTenant), policyConditionsTenant,
		&iamsdk.EffectivePermissionsRequest{Subject: iamsdk.Subject{ID: "u1"}, ResourceType: "doc://1"})
	require.NoError(t, err)
	require.Len(t, resp.Permissions, 7)
	for _, p := range resp.Permissions {
		assert.Equal(t, iamsdk.EffectAllow, p.Effect)
		assert.Equal(t, "doc://1", p.ResourcePattern)
	}
	assert.EqualValues(t, 7, authz.calls.Load())
}

func TestEmbeddedPolicyGetEffectivePermissions_ActionPattern(t *testing.T) {
	client, authz := effectivePermsClient(t, "doc://2")

	resp, err := client.GetEffectivePermissions(tenantCtx(policyConditionsTenant), policyConditionsTenant,
		&iamsdk.EffectivePermissionsRequest{Subject: iamsdk.Subject{ID: "u1"}, ResourceType: "doc://1", ActionPattern: "read"})
	require.NoError(t, err)
	require.Len(t, resp.Permissions, 1)
	assert.Equal(t, "read", resp.Permissions[0].Action)
	assert.Equal(t, iamsdk.EffectAllow, resp.Permissions[0].Effect)
	assert.EqualValues(t, 1, authz.calls.Load())
}

func TestEmbeddedPolicyGetEffectivePermissions_DeniedOnlyWithIncludeDenied(t *testing.T) {
	client, _ := effectivePermsClient(t, "doc://2")
	ctx := tenantCtx(policyConditionsTenant)

	resp, err := client.GetEffectivePermissions(ctx, policyConditionsTenant,
		&iamsdk.EffectivePermissionsRequest{Subject: iamsdk.Subject{ID: "u1"}, ResourceType: "doc://2", ActionPattern: "read"})
	require.NoError(t, err)
	assert.Empty(t, resp.Permissions)

	resp, err = client.GetEffectivePermissions(ctx, policyConditionsTenant,
		&iamsdk.EffectivePermissionsRequest{Subject: iamsdk.Subject{ID: "u1"}, ResourceType: "doc://2", ActionPattern: "read",
			IncludeDenied: true})
	require.NoError(t, err)
	require.Len(t, resp.Permissions, 1)
	assert.Equal(t, "read", resp.Permissions[0].Action)
	assert.Equal(t, iamsdk.EffectDeny, resp.Permissions[0].Effect)
}

// TestEmbeddedPolicyGetEffectivePermissions_FilterParity checks the embedded
// transport normalizes the optional filters as REST does: an omitted
// ResourceType evaluates "*", a plain type "<type>://*", and an omitted or
// "*" ActionPattern the engine's default action set.
func TestEmbeddedPolicyGetEffectivePermissions_FilterParity(t *testing.T) {
	for _, tc := range []struct {
		name, resourceType, actionPattern, wantPattern string
		wantPerms                                      int
	}{
		{name: "omitted resource type", wantPattern: "*", wantPerms: 7},
		{name: "plain resource type", resourceType: "documents", wantPattern: "documents://*", wantPerms: 7},
		{name: "wildcard action", resourceType: "doc://1", actionPattern: "*", wantPattern: "doc://1", wantPerms: 7},
		{name: "one action", resourceType: "documents", actionPattern: "read", wantPattern: "documents://*", wantPerms: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, authz := effectivePermsClient(t, "doc://2")
			resp, err := client.GetEffectivePermissions(tenantCtx(policyConditionsTenant), policyConditionsTenant,
				&iamsdk.EffectivePermissionsRequest{Subject: iamsdk.Subject{ID: "u1"},
					ResourceType: tc.resourceType, ActionPattern: tc.actionPattern})
			require.NoError(t, err)
			require.Len(t, resp.Permissions, tc.wantPerms)
			for _, p := range resp.Permissions {
				assert.Equal(t, iamsdk.EffectAllow, p.Effect)
				assert.Equal(t, tc.wantPattern, p.ResourcePattern)
			}
			assert.EqualValues(t, tc.wantPerms, authz.calls.Load())
			if tc.actionPattern == "*" {
				// A wildcard evaluates the default set, as an omitted pattern does.
				dflt, err := client.GetEffectivePermissions(tenantCtx(policyConditionsTenant), policyConditionsTenant,
					&iamsdk.EffectivePermissionsRequest{Subject: iamsdk.Subject{ID: "u1"}, ResourceType: tc.resourceType})
				require.NoError(t, err)
				assert.ElementsMatch(t, actionsOf(dflt.Permissions), actionsOf(resp.Permissions))
			}
		})
	}
}

// TestEffectiveFilterNormalization pins the shared normalization both the
// REST and embedded adapters apply.
func TestEffectiveFilterNormalization(t *testing.T) {
	assert.Equal(t, "*", iamsdk.EffectiveResourcePattern(""))
	assert.Equal(t, "documents://*", iamsdk.EffectiveResourcePattern("documents"))
	assert.Equal(t, "doc://1", iamsdk.EffectiveResourcePattern("doc://1"))
	assert.Equal(t, "doc*", iamsdk.EffectiveResourcePattern("doc*"))
	assert.Nil(t, iamsdk.EffectiveActions(""))
	assert.Nil(t, iamsdk.EffectiveActions("*"))
	assert.Equal(t, []string{"read"}, iamsdk.EffectiveActions("read"))
}

func actionsOf(perms []iamsdk.EffectivePermission) []string {
	out := make([]string, 0, len(perms))
	for _, p := range perms {
		out = append(out, p.Action)
	}
	return out
}

func TestEmbeddedPolicyGetEffectivePermissions_CrossTenantRefused(t *testing.T) {
	client, authz := effectivePermsClient(t, "doc://2")

	_, err := client.GetEffectivePermissions(tenantCtx("other"), policyConditionsTenant,
		&iamsdk.EffectivePermissionsRequest{Subject: iamsdk.Subject{ID: "u1"}, ResourceType: "doc://1"})
	require.Error(t, err)
	assert.EqualValues(t, 0, authz.calls.Load())
}

func TestEmbeddedPolicyGetEffectivePermissions_NotConfigured(t *testing.T) {
	client := iamsdk.NewPolicyClient(newIAMVerbsTransport(t, &mockQuicBaaS{}))

	_, err := client.GetEffectivePermissions(tenantCtx(policyConditionsTenant), policyConditionsTenant,
		&iamsdk.EffectivePermissionsRequest{Subject: iamsdk.Subject{ID: "u1"}, ResourceType: "doc://1"})
	require.Error(t, err)
	assert.ErrorContains(t, err, "IAM.Policy")
}

func TestEmbeddedPolicyGetEffectivePermissions_DispatchKeyRegistered(t *testing.T) {
	_, ok := iamUnaryHandlers["quicbaas.IAM.Policy/GetEffectivePermissions"]
	assert.True(t, ok)
}
