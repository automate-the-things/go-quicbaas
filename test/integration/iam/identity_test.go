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

//go:build integration
// +build integration

package iam_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/test/integration/dataplane"
)

// setupTenantForTests provisions a test tenant with its admin and returns its
// ID. The system admin provisions it, whichever view of the cluster the caller
// passes, and it is deleted when t ends (asTenantAdmin).
func setupTenantForTests(t *testing.T, cluster *testCluster) string {
	t.Helper()
	tenantID := generateUniqueTenantID()
	cluster.asTenantAdmin(t, tenantID)
	return tenantID
}

// sharedTenantForTests is setupTenantForTests on the package's shared tenant
// named name (shared_tenant_test.go): the first test that asks creates it
// with setupTenantForTests, the rest reuse it. A test takes it only when
// every assertion it makes is about objects it names uniquely or a delta
// from a baseline it reads first.
func sharedTenantForTests(t *testing.T, cluster *testCluster, name string) string {
	t.Helper()
	return provisionSharedTenant(t, cluster.httpEndpoint, name, generateUniqueTenantID).id
}

// TestUserCRUD tests complete user lifecycle.
func TestUserCRUD(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates and deletes the tenant.
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "identity")
	defer deleteTenantUnlessShared(cluster, tenantID)

	// The system principal is refused the tenant's users, so every call
	// inside the tenant, the user create included, acts as the tenant's admin.
	admin := base.asTenantAdmin(t, tenantID)

	email := generateUniqueEmail()

	// The shared tenant also holds its bootstrap administrator, which may
	// list before the test's user, so every later step acts on the ID the
	// create returned and finds that user in a listing by ID.
	var createdID uint64
	findCreated := func(t *testing.T, users []iam.User) iam.User {
		t.Helper()
		require.NotZero(t, createdID, "the Create step must record the user's ID")
		for _, u := range users {
			if u.ID == createdID {
				return u
			}
		}
		require.Failf(t, "created user not listed", "user %d not in the tenant's users", createdID)
		return iam.User{}
	}

	// Create user
	t.Run("Create", func(t *testing.T) {
		createReq := map[string]interface{}{
			"email":    email,
			"username": "testuser",
			"roles":    fixtureRoles(tenantID),
			"name":     "Test User",
			"attributes": map[string]interface{}{
				"department": "engineering",
				"level":      "senior",
			},
		}

		var user iam.User
		err := admin.postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), createReq, &user)
		require.NoError(t, err, "Failed to create user")

		assert.Equal(t, email, user.Email)
		assert.Equal(t, "Test User", user.Name)
		assert.Equal(t, tenantID, user.TenantID)
		assert.NotEmpty(t, user.ID)
		assert.NotZero(t, user.Created)
		assert.Equal(t, "engineering", user.Attributes["department"])
		createdID = user.ID
	})

	// Get user
	t.Run("Get", func(t *testing.T) {
		var resp struct {
			Users  []iam.User `json:"users"`
			Cursor string     `json:"cursor"`
		}
		err := admin.getJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), &resp)
		require.NoError(t, err)
		require.NotEmpty(t, resp.Users)

		user := findCreated(t, resp.Users)
		assert.Equal(t, email, user.Email)
		assert.Equal(t, tenantID, user.TenantID)
	})

	// Update user
	t.Run("Update", func(t *testing.T) {
		var resp struct {
			Users []iam.User `json:"users"`
		}
		err := admin.getJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), &resp)
		require.NoError(t, err)
		require.NotEmpty(t, resp.Users)

		userID := findCreated(t, resp.Users).ID
		updateReq := map[string]interface{}{
			"name": "Updated User Name",
			"attributes": map[string]interface{}{
				"department": "platform",
				"level":      "staff",
			},
		}

		var updated iam.User
		err = admin.putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, userID), updateReq, &updated)
		require.NoError(t, err)

		assert.Equal(t, "Updated User Name", updated.Name)
		assert.Equal(t, "platform", updated.Attributes["department"])
	})

	// Delete user
	t.Run("Delete", func(t *testing.T) {
		var resp struct {
			Users []iam.User `json:"users"`
		}
		err := admin.getJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), &resp)
		require.NoError(t, err)
		require.NotEmpty(t, resp.Users)

		userID := findCreated(t, resp.Users).ID
		err = admin.deleteJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, userID))
		require.NoError(t, err)

		// Verify deletion - use expectNotFound which handles eventual consistency
		err = admin.getJSONExpectNotFound(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, userID))
		assert.NoError(t, err, "Deleted user should not be found")
	})
}

// TestUserEmailUniqueness verifies email uniqueness within a tenant.
func TestUserEmailUniqueness(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates and deletes the tenant; its users and roles are
	// its own admin's to create and change.
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "identity")
	defer deleteTenantUnlessShared(cluster, tenantID)
	admin := base.asTenantAdmin(t, tenantID)

	email := generateUniqueEmail()

	// Create first user
	createReq := map[string]interface{}{
		"email":    email,
		"username": generateUniqueUsername(),
		"roles":    fixtureRoles(tenantID),
		"name":     "User 1",
	}
	var user1 iam.User
	err := admin.postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), createReq, &user1)
	require.NoError(t, err)

	// Attempt to create second user with same email
	createReq2 := map[string]interface{}{
		"email":    email,
		"username": generateUniqueUsername(),
		"roles":    fixtureRoles(tenantID),
		"name":     "User 2",
	}
	var user2 iam.User
	err = admin.postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), createReq2, &user2)
	assert.ErrorContains(t, err, "HTTP 409", "Duplicate email should be rejected")
}

// TestCLIUserCreateWithoutRoleRefused proves that a user create naming no role
// is refused over every CLI transport with the same consequence named, and
// that nothing was written: the same address is still free for a create that
// names a role.
func TestCLIUserCreateWithoutRoleRefused(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	// Provision once in the parent; each protocol reuses the cached tenant
	// admin session and acts in the tenant as that tenant's own admin.
	iamCLITenantAdmin(t, tenantID)

	for _, proto := range getAllProtocolConfigs() {
		t.Run(proto.name, func(t *testing.T) {
			cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)
			email := fmt.Sprintf("roleless-%s-%d@test.local", proto.name, time.Now().UnixNano())
			name := fmt.Sprintf("Roleless User %s", proto.name)

			stderr, err := cli.runExpectError("iam", "user", "create", email,
				"--tenant", tenantID,
				"--name", name)
			require.Error(t, err, "a create naming no role must be refused via %s", proto.name)
			assert.Contains(t, stderr, "at least one role is required")
			assert.Contains(t, stderr, "an account with no role is permitted nothing")

			listOutput, err := cli.run("iam", "user", "list", "--tenant", tenantID)
			require.NoError(t, err, "user list via %s should succeed", proto.name)
			assert.NotContains(t, listOutput, email, "the refused create must write no user")

			_, err = cli.run("iam", "user", "create", email,
				"--tenant", tenantID,
				"--name", name,
				"--role", fixtureRoleID(tenantID))
			require.NoError(t, err, "the same user naming a role should be created via %s", proto.name)
		})
	}
}

// TestUserRoleAssignment tests assigning and revoking roles.
func TestUserRoleAssignment(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates and deletes the tenant; its users and roles are
	// its own admin's to create and change.
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "identity")
	defer deleteTenantUnlessShared(cluster, tenantID)
	admin := base.asTenantAdmin(t, tenantID)

	// Create user
	userReq := map[string]interface{}{
		"email":    generateUniqueEmail(),
		"username": generateUniqueUsername(),
		"roles":    fixtureRoles(tenantID),
		"name":     "Test User",
	}
	var user iam.User
	require.NoError(t, admin.postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), userReq, &user))

	// Create role
	roleReq := map[string]interface{}{
		"id":          "developer",
		"name":        "Developer",
		"permissions": []string{dataplane.RolePermissionRead, dataplane.RolePermissionWrite},
	}
	var role iam.Role
	require.NoError(t, admin.postJSON(fmt.Sprintf("/api/v1/tenants/%s/roles", tenantID), roleReq, &role))

	// Assign role to user
	t.Run("AssignRole", func(t *testing.T) {
		assignReq := map[string]interface{}{
			"roles": []string{"developer"},
		}
		var updated iam.User
		err := admin.putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, user.ID), assignReq, &updated)
		require.NoError(t, err)

		assert.Contains(t, updated.Roles, "developer")
	})

	// Revoke role
	t.Run("RevokeRole", func(t *testing.T) {
		assignReq := map[string]interface{}{
			"roles": []string{},
		}
		var updated iam.User
		err := admin.putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, user.ID), assignReq, &updated)
		require.NoError(t, err)

		assert.Empty(t, updated.Roles)
	})
}

// TestRoleCRUD tests complete role lifecycle.
func TestRoleCRUD(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates and deletes the tenant; the roles are the
	// tenant's own admin's: roles:* counts only in the caller's own tenant.
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "identity")
	defer deleteTenantUnlessShared(cluster, tenantID)
	admin := base.asTenantAdmin(t, tenantID)

	roleID := "test-role"

	// The system admin is refused a role in another tenant
	t.Run("SystemAdminRefused", func(t *testing.T) {
		refusedID := "system-admin-role"
		createReq := map[string]interface{}{
			"id":          refusedID,
			"name":        "System Admin Role",
			"permissions": []string{dataplane.RolePermissionRead},
		}

		err := cluster.postJSON(fmt.Sprintf("/api/v1/tenants/%s/roles", tenantID), createReq, nil)
		require.Error(t, err, "the system admin must not create a role in another tenant")
		assert.Contains(t, err.Error(), "403")

		err = admin.getJSONExpectNotFound(fmt.Sprintf("/api/v1/tenants/%s/roles/%s", tenantID, refusedID))
		assert.NoError(t, err, "A refused role must not be stored")
	})

	// Create role
	t.Run("Create", func(t *testing.T) {
		createReq := map[string]interface{}{
			"id":          roleID,
			"name":        "Test Role",
			"description": "A test role",
			"permissions": []string{dataplane.RolePermissionRead, dataplane.RolePermissionWrite, dataplane.RolePermissionDelete},
		}

		var role iam.Role
		err := admin.postJSON(fmt.Sprintf("/api/v1/tenants/%s/roles", tenantID), createReq, &role)
		require.NoError(t, err)

		assert.Equal(t, roleID, role.ID)
		assert.Equal(t, "Test Role", role.Name)
		assert.Equal(t, tenantID, role.TenantID)
		assert.Len(t, role.Permissions, 3)
		assert.Contains(t, role.Permissions, dataplane.RolePermissionRead)
	})

	// Get role
	t.Run("Get", func(t *testing.T) {
		var role iam.Role
		err := admin.getJSON(fmt.Sprintf("/api/v1/tenants/%s/roles/%s", tenantID, roleID), &role)
		require.NoError(t, err)

		assert.Equal(t, roleID, role.ID)
		assert.Equal(t, "Test Role", role.Name)
	})

	// Update role
	t.Run("Update", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"name": "Updated Role Name",
			"permissions": []string{
				dataplane.RolePermissionRead,
				dataplane.RolePermissionWrite,
				dataplane.RolePermissionDelete,
				dataplane.RolePermissionWildcard,
			},
		}

		var updated iam.Role
		err := admin.putJSON(fmt.Sprintf("/api/v1/tenants/%s/roles/%s", tenantID, roleID), updateReq, &updated)
		require.NoError(t, err)

		assert.Equal(t, "Updated Role Name", updated.Name)
		assert.Len(t, updated.Permissions, 4)
		assert.Contains(t, updated.Permissions, dataplane.RolePermissionWildcard)
	})

	// Delete role
	t.Run("Delete", func(t *testing.T) {
		err := admin.deleteJSON(fmt.Sprintf("/api/v1/tenants/%s/roles/%s", tenantID, roleID))
		require.NoError(t, err)

		// Verify deletion - use expectNotFound which handles eventual consistency
		err = admin.getJSONExpectNotFound(fmt.Sprintf("/api/v1/tenants/%s/roles/%s", tenantID, roleID))
		assert.NoError(t, err, "Deleted role should not be found")
	})
}

// TestRoleAssignmentRevocation tests role assignment to users and revocation.
func TestRoleAssignmentRevocation(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates and deletes the tenant; its users and roles are
	// its own admin's to create and change.
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "identity")
	defer deleteTenantUnlessShared(cluster, tenantID)
	admin := base.asTenantAdmin(t, tenantID)

	// Create user
	userReq := map[string]interface{}{
		"email":    generateUniqueEmail(),
		"username": generateUniqueUsername(),
		"roles":    fixtureRoles(tenantID),
		"name":     "Test User",
	}
	var user iam.User
	require.NoError(t, admin.postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), userReq, &user))

	// Create multiple roles
	// "admin" is a reserved system role name, so the custom role is "secrets-admin".
	roles := []string{"viewer", "editor", "secrets-admin"}
	// Each broker role ID maps to a qrdb-registered colon permission — the
	// qrdb PDP rejects unregistered permission strings at role creation, and
	// one the tenant's admin does not hold.
	rolePerms := map[string]string{
		"viewer":        dataplane.RolePermissionRead,
		"editor":        dataplane.RolePermissionWrite,
		"secrets-admin": dataplane.RolePermissionWildcard,
	}
	for _, roleID := range roles {
		roleReq := map[string]interface{}{
			"id":          roleID,
			"name":        roleID,
			"permissions": []string{rolePerms[roleID]},
		}
		var role iam.Role
		require.NoError(t, admin.postJSON(fmt.Sprintf("/api/v1/tenants/%s/roles", tenantID), roleReq, &role))
	}

	// Assign all roles
	t.Run("AssignMultipleRoles", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"roles": roles,
		}
		var updated iam.User
		err := admin.putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, user.ID), updateReq, &updated)
		require.NoError(t, err)

		assert.Len(t, updated.Roles, 3)
		for _, roleID := range roles {
			assert.Contains(t, updated.Roles, roleID)
		}
	})

	// Revoke one role
	t.Run("RevokeOneRole", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"roles": []string{"viewer", "editor"},
		}
		var updated iam.User
		err := admin.putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, user.ID), updateReq, &updated)
		require.NoError(t, err)

		assert.Len(t, updated.Roles, 2)
		assert.NotContains(t, updated.Roles, "secrets-admin")
	})

	// Revoke all roles
	t.Run("RevokeAllRoles", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"roles": []string{},
		}
		var updated iam.User
		err := admin.putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, user.ID), updateReq, &updated)
		require.NoError(t, err)

		assert.Empty(t, updated.Roles)
	})
}
