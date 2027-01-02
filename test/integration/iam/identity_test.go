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
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// setupTenantForTests creates a test tenant and returns its ID. Creating a
// tenant is a system-tenant route (tenants:create), so the create is sent as
// the fixture system admin whichever view of the cluster the caller passes.
func setupTenantForTests(t *testing.T, cluster *testCluster) string {
	tenantID := generateUniqueTenantID()
	createReq := map[string]interface{}{
		"id":   tenantID,
		"name": "Test Tenant for Identity",
	}
	var tenant iam.Tenant
	require.NoError(t, cluster.asSystemAdmin().postJSON("/api/v1/tenants", createReq, &tenant))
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
		// A user update is tenant data: the tenant's own admin makes it.
		err = admin.putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, userID), updateReq, &updated)
		require.NoError(t, err)

		assert.Equal(t, userID, updated.ID)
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
	// The test creates its own tenant and works inside it, so every call is
	// the fixture system admin's: the tenant create, update and delete are
	// system-tenant routes, and the in-tenant calls act in the URL's tenant
	// through the tenant lift (pkg/api/rest/tenant_target.go).
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "identity")
	defer deleteTenantUnlessShared(cluster, tenantID)

	email := generateUniqueEmail()

	// Create first user
	createReq := map[string]interface{}{
		"email":    email,
		"username": generateUniqueUsername(),
		"roles":    fixtureRoles(tenantID),
		"name":     "User 1",
	}
	var user1 iam.User
	err := cluster.inTenant(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), createReq, &user1)
	require.NoError(t, err)

	// Attempt to create second user with same email
	createReq2 := map[string]interface{}{
		"email":    email,
		"username": generateUniqueUsername(),
		"roles":    fixtureRoles(tenantID),
		"name":     "User 2",
	}
	var user2 iam.User
	err = cluster.inTenant(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), createReq2, &user2)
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
	// The fixture system admin creates and deletes the tenant (system-tenant
	// routes); the tenant's admin (inTenant) works inside it, and the
	// tenant's security officer (asRoleCreator) writes its roles: role
	// writes belong to the built-in security officer role.
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "identity")
	defer deleteTenantUnlessShared(cluster, tenantID)

	// Create user
	userReq := map[string]interface{}{
		"email":    generateUniqueEmail(),
		"username": generateUniqueUsername(),
		"roles":    fixtureRoles(tenantID),
		"name":     "Test User",
	}
	var user iam.User
	require.NoError(t, cluster.inTenant(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), userReq, &user))

	// Create role
	roleReq := map[string]interface{}{
		"id":          "developer",
		"name":        "Developer",
		"permissions": []string{"kv:get", "kv:put"},
	}
	var role iam.Role
	require.NoError(t, cluster.asRoleCreator(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/roles", tenantID), roleReq, &role))

	// Assign role to user
	t.Run("AssignRole", func(t *testing.T) {
		assignReq := map[string]interface{}{
			"roles": []string{"developer"},
		}
		var updated iam.User
		err := cluster.inTenant(t, tenantID).putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, user.ID), assignReq, &updated)
		require.NoError(t, err)

		assert.Contains(t, updated.Roles, "developer")
	})

	// Revoke role
	t.Run("RevokeRole", func(t *testing.T) {
		assignReq := map[string]interface{}{
			"roles": []string{},
		}
		var updated iam.User
		err := cluster.inTenant(t, tenantID).putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, user.ID), assignReq, &updated)
		require.NoError(t, err)

		assert.Empty(t, updated.Roles)
	})
}

// TestRoleCRUD tests complete role lifecycle.
func TestRoleCRUD(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The fixture system admin creates and deletes the tenant (system-tenant
	// routes); the tenant's admin (inTenant) works inside it, and the
	// tenant's security officer (asRoleCreator) writes its roles: role
	// writes belong to the built-in security officer role.
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "identity")
	defer deleteTenantUnlessShared(cluster, tenantID)

	roleID := "test-role"
	rolesPath := fmt.Sprintf("/api/v1/tenants/%s/roles", tenantID)

	// The tenant's admin holds roles:read, list, assign and unassign, not
	// roles:create, update or delete: its role writes are refused over the
	// real route chain.
	adminBearer, err := cluster.inTenant(t, tenantID).bearer(context.Background())
	require.NoError(t, err, "tenant admin bearer for %s", tenantID)

	t.Run("Create refused for the tenant admin", func(t *testing.T) {
		refusedID := "test-role-refused"
		createReq := map[string]interface{}{
			"id":          refusedID,
			"name":        "Refused Role",
			"description": "A role the tenant admin may not create",
			"permissions": []string{"kv:get"},
		}
		status, body := doBearerRequest(t, cluster, http.MethodPost, rolesPath, adminBearer, createReq)
		require.Equal(t, http.StatusForbidden, status, "tenant admin role create: %s", body)

		err := cluster.inTenant(t, tenantID).getJSONExpectNotFound(rolesPath + "/" + refusedID)
		assert.NoError(t, err, "a refused role create must not leave a role")
	})

	// Create role
	t.Run("Create", func(t *testing.T) {
		createReq := map[string]interface{}{
			"id":          roleID,
			"name":        "Test Role",
			"description": "A test role",
			"permissions": []string{"kv:get", "kv:put", "kv:delete"},
		}

		var role iam.Role
		err := cluster.asRoleCreator(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/roles", tenantID), createReq, &role)
		require.NoError(t, err)

		assert.Equal(t, roleID, role.ID)
		assert.Equal(t, "Test Role", role.Name)
		assert.Equal(t, tenantID, role.TenantID)
		assert.Len(t, role.Permissions, 3)
		assert.Contains(t, role.Permissions, "kv:get")
	})

	// Get role
	t.Run("Get", func(t *testing.T) {
		var role iam.Role
		err := cluster.inTenant(t, tenantID).getJSON(fmt.Sprintf("/api/v1/tenants/%s/roles/%s", tenantID, roleID), &role)
		require.NoError(t, err)

		assert.Equal(t, roleID, role.ID)
		assert.Equal(t, "Test Role", role.Name)
	})

	t.Run("Writes refused for the tenant admin", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"name":        "Refused Role Name",
			"permissions": []string{"kv:get", "kv:put", "kv:delete"},
		}
		status, body := doBearerRequest(t, cluster, http.MethodPut, rolesPath+"/"+roleID, adminBearer, updateReq)
		require.Equal(t, http.StatusForbidden, status, "tenant admin role update: %s", body)

		status, body = doBearerRequest(t, cluster, http.MethodDelete, rolesPath+"/"+roleID, adminBearer, nil)
		require.Equal(t, http.StatusForbidden, status, "tenant admin role delete: %s", body)

		var role iam.Role
		require.NoError(t, cluster.inTenant(t, tenantID).getJSON(rolesPath+"/"+roleID, &role))
		assert.Equal(t, "Test Role", role.Name, "a refused write must leave the role unchanged")
	})

	// Update role
	t.Run("Update", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"name":        "Updated Role Name",
			"permissions": []string{"kv:get", "kv:put", "kv:delete", "kv:*"},
		}

		var updated iam.Role
		err := cluster.asRoleCreator(t, tenantID).putJSON(fmt.Sprintf("/api/v1/tenants/%s/roles/%s", tenantID, roleID), updateReq, &updated)
		require.NoError(t, err)

		assert.Equal(t, "Updated Role Name", updated.Name)
		assert.Len(t, updated.Permissions, 4)
		assert.Contains(t, updated.Permissions, "kv:*")
	})

	// Delete role
	t.Run("Delete", func(t *testing.T) {
		err := cluster.asRoleCreator(t, tenantID).deleteJSON(fmt.Sprintf("/api/v1/tenants/%s/roles/%s", tenantID, roleID))
		require.NoError(t, err)

		// Verify deletion - use expectNotFound which handles eventual consistency
		err = cluster.inTenant(t, tenantID).getJSONExpectNotFound(fmt.Sprintf("/api/v1/tenants/%s/roles/%s", tenantID, roleID))
		assert.NoError(t, err, "Deleted role should not be found")
	})
}

// TestRoleAssignmentRevocation tests role assignment to users and revocation.
func TestRoleAssignmentRevocation(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The fixture system admin creates and deletes the tenant (system-tenant
	// routes); the tenant's admin (inTenant) works inside it, and the
	// tenant's security officer (asRoleCreator) writes its roles: role
	// writes belong to the built-in security officer role.
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "identity")
	defer deleteTenantUnlessShared(cluster, tenantID)

	// Create user
	userReq := map[string]interface{}{
		"email":    generateUniqueEmail(),
		"username": generateUniqueUsername(),
		"roles":    fixtureRoles(tenantID),
		"name":     "Test User",
	}
	var user iam.User
	require.NoError(t, cluster.inTenant(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), userReq, &user))

	// Create multiple roles
	// "admin" is a reserved system role name, so the custom role is "kv-admin".
	roles := []string{"viewer", "editor", "kv-admin"}
	// Each broker role ID maps to a qrdb-registered colon permission — the
	// qrdb PDP rejects unregistered permission strings at role creation.
	rolePerms := map[string]string{
		"viewer":   "kv:get",
		"editor":   "kv:put",
		"kv-admin": "kv:*",
	}
	for _, roleID := range roles {
		roleReq := map[string]interface{}{
			"id":          roleID,
			"name":        roleID,
			"permissions": []string{rolePerms[roleID]},
		}
		var role iam.Role
		require.NoError(t, cluster.asRoleCreator(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/roles", tenantID), roleReq, &role))
	}

	// Assign all roles
	t.Run("AssignMultipleRoles", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"roles": roles,
		}
		var updated iam.User
		err := cluster.inTenant(t, tenantID).putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, user.ID), updateReq, &updated)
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
		err := cluster.inTenant(t, tenantID).putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, user.ID), updateReq, &updated)
		require.NoError(t, err)

		assert.Len(t, updated.Roles, 2)
		assert.NotContains(t, updated.Roles, "kv-admin")
	})

	// Revoke all roles
	t.Run("RevokeAllRoles", func(t *testing.T) {
		updateReq := map[string]interface{}{
			"roles": []string{},
		}
		var updated iam.User
		err := cluster.inTenant(t, tenantID).putJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%d", tenantID, user.ID), updateReq, &updated)
		require.NoError(t, err)

		assert.Empty(t, updated.Roles)
	})
}
