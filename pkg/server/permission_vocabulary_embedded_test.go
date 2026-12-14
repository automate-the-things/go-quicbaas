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

//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

package server

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
)

// hostDevicePermission is the host vocabulary go-trusted-platform checks for
// device listing (go-quicbaas#2856). Declared with an Operator default grant.
const hostDevicePermission = "device:read"

// startHostVocabularyServer boots an embedded standalone server that declares
// hostDevicePermission through WithPermissions, as a host does, and returns it
// with an embedded transport over its service.
func startHostVocabularyServer(t *testing.T) (*Server, *embedded.Transport) {
	t.Helper()
	saveAndRestoreSeams(t)

	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Server.Embedded = true
	cfg.Server.Mode = config.ServerModeStandalone

	srv, err := NewServer(cfg, WithPermissions(PermissionDeclaration{
		Permission: hostDevicePermission,
		Scope:      PermissionScopeSelf,
		Roles:      []string{qrdbsdk.PermissionRoleOperator},
	}))
	require.NoError(t, err)
	require.NoError(t, srv.Start(), "embedded standalone Start must succeed")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})

	tr, err := embedded.New(srv.Service())
	require.NoError(t, err)
	return srv, tr
}

// builtInRoleID returns the ID of the named built-in role in the system tenant.
func builtInRoleID(t *testing.T, srv *Server, name string) string {
	t.Helper()
	role, err := srv.iamComponents.GetIdentityStore().GetRoleByName(context.Background(), qrdbsdk.SystemTenantID, name)
	require.NoError(t, err)
	return role.ID
}

// checkDevice asks the embedded PEP whether subject (in the system tenant,
// holding roles) may read devices.
func checkDevice(t *testing.T, pep iamsdk.PEPClient, subject string, roles []string) *iamsdk.CheckResponse {
	t.Helper()
	ctx := transport.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
	resp, err := pep.Check(ctx, &iamsdk.CheckRequest{
		Subject:  iamsdk.CheckSubject{ID: subject, TenantID: qrdbsdk.SystemTenantID, Roles: roles},
		Resource: "device",
		Action:   "read",
	})
	require.NoError(t, err, "PEP Check must evaluate, not fail")
	require.NotNil(t, resp)
	return resp
}

// A principal whose role holds a host-declared permission passes the embedded
// PEP Check; one whose role does not is denied. Before WithPermissions both
// were denied: go-qrdb refused device:read as an undeclared permission.
func TestEmbeddedPEPCheck_HostDeclaredPermission(t *testing.T) {
	srv, tr := startHostVocabularyServer(t)
	pep := iamsdk.NewPEPClient(tr)

	allowed := checkDevice(t, pep, "host-operator", []string{builtInRoleID(t, srv, qrdbsdk.PermissionRoleOperator)})
	assert.True(t, allowed.Allowed, "operator holds the declared device:read: %+v", allowed)

	denied := checkDevice(t, pep, "host-user", []string{builtInRoleID(t, srv, qrdbsdk.PermissionRoleUser)})
	assert.False(t, denied.Allowed, "user does not hold device:read: %+v", denied)
	assert.NotEmpty(t, denied.Reason, "a denial carries its reason")

	// The host never declared device:delete, so it stays refused even for
	// the owner role, which holds every registered permission: the state
	// device:read was in before WithPermissions.
	ctx := transport.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
	undeclared, err := pep.Check(ctx, &iamsdk.CheckRequest{
		Subject: iamsdk.CheckSubject{ID: "host-owner", TenantID: qrdbsdk.SystemTenantID,
			Roles: []string{builtInRoleID(t, srv, qrdbsdk.RoleNameOwner)}},
		Resource: "device",
		Action:   "delete",
	})
	require.NoError(t, err)
	assert.False(t, undeclared.Allowed, "an undeclared permission is refused: %+v", undeclared)
}

// AssignRole over the embedded transport succeeds, and the assigned role's
// host-declared permission is visible to PEP Check for that user.
func TestEmbeddedAssignRole_RolePermissionsVisibleToPEPCheck(t *testing.T) {
	srv, tr := startHostVocabularyServer(t)
	store := srv.iamComponents.GetIdentityStore()
	require.NotNil(t, store)

	ctx := transport.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
	user, err := store.CreateUser(ctx, qrdbsdk.SystemTenantID, iam.CreateUserOptions{
		Email:     "device-operator@host.test",
		Username:  "device-operator",
		Name:      "Device Operator",
		Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	userID := strconv.FormatUint(user.ID, 10)
	pep := iamsdk.NewPEPClient(tr)

	// The PEP Check subject carries the user's role IDs, as a caller reads
	// them back from the identity store.
	rolesOf := func() []string {
		t.Helper()
		assigned, getErr := store.GetUserRoles(ctx, qrdbsdk.SystemTenantID, user.ID)
		require.NoError(t, getErr)
		ids := make([]string, 0, len(assigned))
		for _, r := range assigned {
			ids = append(ids, r.ID)
		}
		return ids
	}

	before := checkDevice(t, pep, userID, rolesOf())
	assert.False(t, before.Allowed, "no role yet, so no device:read: %+v", before)

	operatorID := builtInRoleID(t, srv, qrdbsdk.PermissionRoleOperator)
	users := iamsdk.NewUserClient(tr)
	require.NoError(t, users.AssignRole(ctx, qrdbsdk.SystemTenantID, userID, operatorID))

	roles := rolesOf()
	require.Contains(t, roles, operatorID)
	after := checkDevice(t, pep, userID, roles)
	assert.True(t, after.Allowed, "the assigned operator role grants device:read: %+v", after)
}
