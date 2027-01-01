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

package apimodule

import (
	"context"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/permscope"
)

// freshRegistryEnv marks the child process a test of this file runs itself in.
const freshRegistryEnv = "QUICBAAS_APIMODULE_FRESH_REGISTRY"

// TestNewModule_FreshRegistry_SharedStateManageStaysWithTheSecurityOfficer
// builds the module the way a host does that never calls server.NewServer:
// in a process whose permission registry holds nothing QuicBaaS declared. The
// registry is process-global and other tests in this binary fill it, so the
// test runs itself again in a child process that runs only this test.
//
// The proto option on ClearCache names shared_state:manage. Unless the module
// registers QuicBaaS's own vocabulary first, it meets that permission as
// novel, declares it self-scope and grants it to Admin and Owner, so a tenant
// Admin could flush the cache every tenant shares (#1656).
func TestNewModule_FreshRegistry_SharedStateManageStaysWithTheSecurityOfficer(t *testing.T) {
	if os.Getenv(freshRegistryEnv) == "1" {
		assertFreshModuleKeepsSharedStateWithSO(t)
		return
	}
	cmd := exec.Command(os.Args[0],
		"-test.run=^TestNewModule_FreshRegistry_SharedStateManageStaysWithTheSecurityOfficer$",
		"-test.count=1")
	cmd.Env = append(os.Environ(), freshRegistryEnv+"=1")
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "child process failed:\n%s", out)
}

// TestNewModule_LeavesOtherRoleGrantsUnchanged proves, in a fresh child
// process like the test above, that a host building the module alone keeps
// the Admin and Owner grants it always had: they hold the tenant-scoped
// permissions no built-in role was given, Operator gains none, and only the
// permissions declared withheld from a tenant Admin are left out (#3453).
func TestNewModule_LeavesOtherRoleGrantsUnchanged(t *testing.T) {
	if os.Getenv(freshRegistryEnv) == "1" {
		assertFreshModuleFillsTenantGaps(t)
		return
	}
	cmd := exec.Command(os.Args[0],
		"-test.run=^TestNewModule_LeavesOtherRoleGrantsUnchanged$",
		"-test.count=1")
	cmd.Env = append(os.Environ(), freshRegistryEnv+"=1")
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "child process failed:\n%s", out)
}

// assertFreshModuleFillsTenantGaps is the child's half of the test.
func assertFreshModuleFillsTenantGaps(t *testing.T) {
	require.False(t, qrdbsdk.IsPermissionRegistered(quicbaaspermission.PlacementPlace),
		"the child must start with a registry that has never seen QuicBaaS's permissions")

	_, err := NewModule(func() service.QuicBaaS { return nil }, testLogger(t))
	require.NoError(t, err)

	for _, perm := range []qrdbsdk.Permission{
		quicbaaspermission.PlacementPlace,
		quicbaaspermission.PlacementRead,
		quicbaaspermission.AgentAccountWrite,
	} {
		assert.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleAdmin, perm), "Admin holds %s", perm)
		assert.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.RoleNameOwner, perm), "Owner holds %s", perm)
		assert.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleOperator, perm), "Operator must not receive %s", perm)
	}
	for _, perm := range []qrdbsdk.Permission{
		quicbaaspermission.WorkerImageRead,
		quicbaaspermission.WorkerImageRefresh,
		quicbaaspermission.SharedStateManage,
	} {
		assert.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleAdmin, perm), "Admin must not receive %s", perm)
		assert.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.RoleNameOwner, perm), "Owner must not receive %s as a gap fill", perm)
	}
}

// assertFreshModuleKeepsSharedStateWithSO is the child's half of the test.
func assertFreshModuleKeepsSharedStateWithSO(t *testing.T) {
	perm := quicbaaspermission.SharedStateManage
	require.False(t, qrdbsdk.IsPermissionRegistered(perm),
		"the child must start with a registry that has never seen %s", perm)

	_, err := NewModule(func() service.QuicBaaS { return nil }, testLogger(t))
	require.NoError(t, err)

	require.True(t, qrdbsdk.IsPermissionRegistered(perm))
	assert.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleSO, perm),
		"the Security Officer holds %s", perm)
	assert.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleAdmin, perm),
		"Admin must not receive %s", perm)
	assert.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.RoleNameOwner, perm),
		"Owner must not receive %s as a gap fill", perm)

	resolver, err := permscope.New()
	require.NoError(t, err)
	scope, err := resolver.Scope(context.Background(), perm)
	require.NoError(t, err)
	assert.Equal(t, qrdbsdk.PermissionScopeCross, scope,
		"%s keeps its declared cross-tenant scope, not a derived self scope", perm)

	// Only the Security Officer's placement is recorded: QuicBaaS's other
	// role placements stay the host's (#3453). Operator holds placement:place only
	// through permission.Register, which this host never called.
	assert.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleOperator, quicbaaspermission.PlacementPlace),
		"NewModule alone must not give Operator %s", quicbaaspermission.PlacementPlace)
	assert.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleOperator, quicbaaspermission.PlacementRead),
		"NewModule alone must not give Operator %s", quicbaaspermission.PlacementRead)

	// The rest of QuicBaaS's vocabulary arrives with its declared scope, and
	// the gap fill leaves out what is cross-tenant or named by no transport
	// (TestNewModule_LeavesOtherRoleGrantsUnchanged covers what it fills). The worker-image verbs drive a host-wide refresher:
	// derived as novel they were self-scope and granted to Admin, so a tenant
	// Admin could refresh every tenant's worker images.
	// federation_linking:manage is checked on a request field and named by
	// no annotation, so the derivation never registered it and role
	// validation refused a custom role carrying it.
	for perm, want := range map[qrdbsdk.Permission]qrdbsdk.PermissionScope{
		quicbaaspermission.WorkerImageRead:         qrdbsdk.PermissionScopeCross,
		quicbaaspermission.WorkerImageRefresh:      qrdbsdk.PermissionScopeCross,
		quicbaaspermission.FederationLinkingManage: qrdbsdk.PermissionScopeSelf,
	} {
		require.True(t, qrdbsdk.IsPermissionRegistered(perm), "%s is registered", perm)
		scope, err := resolver.Scope(context.Background(), perm)
		require.NoError(t, err)
		assert.Equal(t, want, scope, "%s keeps its declared scope", perm)
		assert.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleAdmin, perm),
			"a tenant Admin must not receive %s as a gap fill", perm)
		assert.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.RoleNameOwner, perm),
			"Owner must not receive %s as a gap fill", perm)
	}
}
