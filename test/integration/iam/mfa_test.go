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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MFAEnrollmentResponse represents the MFA enrollment response.
type MFAEnrollmentResponse struct {
	EnrollmentID    string `json:"enrollment_id"`
	Secret          string `json:"secret"`
	ProvisioningURI string `json:"provisioning_uri"`
	ExpiresAt       string `json:"expires_at"`
}

// MFAStatusResponse represents the MFA status response.
type MFAStatusResponse struct {
	Enabled              bool    `json:"enabled"`
	Method               string  `json:"method,omitempty"`
	EnrolledAt           *string `json:"enrolled_at,omitempty"`
	LastVerified         *string `json:"last_verified,omitempty"`
	BackupCodesRemaining int     `json:"backup_codes_remaining"`
}

// BackupCodeStatusResponse represents backup code status response.
type BackupCodeStatusResponse struct {
	TotalCodes     int     `json:"total_codes"`
	RemainingCodes int     `json:"remaining_codes"`
	GeneratedAt    *string `json:"generated_at,omitempty"`
}

// BackupCodesResponse represents generated backup codes response.
type BackupCodesResponse struct {
	Codes []string `json:"codes"`
}

// setupUserForMFATests creates a test user and returns tenant ID and user ID.
func setupUserForMFATests(t *testing.T, cluster *testCluster) (string, string) {
	tenantID := sharedMFATenantID(t, cluster)

	email := generateUniqueEmail()
	createUserReq := map[string]interface{}{
		"email":    email,
		"username": generateUniqueUsername(),
		"roles":    fixtureRoles(tenantID),
		"name":     "MFA Test User",
	}

	var user struct {
		ID string `json:"id"`
	}
	err := cluster.inTenant(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), createUserReq, &user)
	require.NoError(t, err)

	return tenantID, user.ID
}

// sharedMFATenantID returns the tenant the MFA tests share: every MFA
// assertion is about a user the test creates (or a fixed nonexistent user).
func sharedMFATenantID(t *testing.T, cluster *testCluster) string {
	t.Helper()
	return provisionSharedTenant(t, cluster.httpEndpoint, "mfa", generateUniqueTenantID).id
}

// cleanupMFATests cleans up test resources.
func cleanupMFATests(cluster *testCluster, tenantID string) {
	deleteTenantUnlessShared(cluster, tenantID)
}

// TestMFAStatusNotEnrolled tests getting MFA status for a user without MFA.
func TestMFAStatusNotEnrolled(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates the test's tenant and acts in it by the tenant lift.
	cluster := base.asSystemAdmin()

	tenantID, userID := setupUserForMFATests(t, cluster)
	defer cleanupMFATests(cluster, tenantID)

	// The system principal is refused the tenant's data; the tenant admin reads it.
	admin := base.asTenantAdmin(t, tenantID)

	var status MFAStatusResponse
	err := admin.getJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa", tenantID, userID), &status)
	require.NoError(t, err, "Should get MFA status")

	assert.False(t, status.Enabled, "MFA should not be enabled")
	assert.Empty(t, status.Method, "Method should be empty")
	assert.Nil(t, status.EnrolledAt, "EnrolledAt should be nil")
	assert.Equal(t, 0, status.BackupCodesRemaining, "No backup codes should exist")
}

// TestMFAEnrollmentBegin tests starting MFA enrollment.
func TestMFAEnrollmentBegin(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates the test's tenant and acts in it by the tenant lift.
	cluster := base.asSystemAdmin()

	tenantID := sharedMFATenantID(t, cluster)
	defer cleanupMFATests(cluster, tenantID)

	// An administrator may not enroll another account's MFA: the user, an
	// administrator of the tenant, enrolls its own. Status reads stay with the
	// tenant admin.
	user := enrollPIVUser(t, cluster.asResolver(t, tenantID), tenantID, "mfa-begin-"+generateUniqueUsername(),
		builtInRoleID(t, tenantID, qrdbsdk.RoleNameAdmin))
	self := pivUserView(t, cluster, user)
	userID := user.id

	enrollReq := map[string]interface{}{
		"method": "totp",
	}

	var enrollment MFAEnrollmentResponse
	err := self.postJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa/enroll", tenantID, userID), enrollReq, &enrollment)
	require.NoError(t, err, "Should begin enrollment")

	assert.NotEmpty(t, enrollment.EnrollmentID, "EnrollmentID should not be empty")
	assert.NotEmpty(t, enrollment.Secret, "Secret should not be empty")
	assert.Contains(t, enrollment.ProvisioningURI, "otpauth://totp/", "Should have valid provisioning URI")
	assert.NotEmpty(t, enrollment.ExpiresAt, "ExpiresAt should not be empty")
}

// TestMFAEnrollmentCancel tests canceling MFA enrollment.
func TestMFAEnrollmentCancel(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates the test's tenant and acts in it by the tenant lift.
	cluster := base.asSystemAdmin()

	tenantID := sharedMFATenantID(t, cluster)
	defer cleanupMFATests(cluster, tenantID)

	// An administrator may not enroll another account's MFA: the user, an
	// administrator of the tenant, enrolls its own. Status reads stay with the
	// tenant admin.
	user := enrollPIVUser(t, cluster.asResolver(t, tenantID), tenantID, "mfa-cancel-"+generateUniqueUsername(),
		builtInRoleID(t, tenantID, qrdbsdk.RoleNameAdmin))
	self := pivUserView(t, cluster, user)
	userID := user.id

	// Start enrollment
	enrollReq := map[string]interface{}{
		"method": "totp",
	}

	var enrollment MFAEnrollmentResponse
	err := self.postJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa/enroll", tenantID, userID), enrollReq, &enrollment)
	require.NoError(t, err)

	// The system principal is refused the tenant's data; the tenant admin
	// reads the status.
	admin := base.asTenantAdmin(t, tenantID)

	// Cancel enrollment, as the user itself
	err = self.deleteJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa/enroll/%s", tenantID, userID, enrollment.EnrollmentID))
	require.NoError(t, err, "Should cancel enrollment")

	// Verify still not enrolled
	var status MFAStatusResponse
	err = admin.getJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa", tenantID, userID), &status)
	require.NoError(t, err)
	assert.False(t, status.Enabled, "MFA should not be enabled after cancel")
}

// TestMFABackupCodesBeforeEnrollment tests backup code operations before enrollment.
func TestMFABackupCodesBeforeEnrollment(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates the test's tenant and acts in it by the tenant lift.
	cluster := base.asSystemAdmin()

	tenantID, userID := setupUserForMFATests(t, cluster)
	defer cleanupMFATests(cluster, tenantID)

	// The system principal is refused the tenant's data; the tenant admin reads it.
	admin := base.asTenantAdmin(t, tenantID)

	// Get backup code status - should return zeros
	var status BackupCodeStatusResponse
	err := admin.getJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa/backup-codes", tenantID, userID), &status)
	require.NoError(t, err)

	assert.Equal(t, 0, status.TotalCodes, "No backup codes should exist")
	assert.Equal(t, 0, status.RemainingCodes, "No remaining codes")
}

// TestMFADisableNotEnrolled tests that disabling MFA for a user who is not
// enrolled is a no-op that succeeds.
func TestMFADisableNotEnrolled(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates the test's tenant and acts in it by the tenant lift.
	cluster := base.asSystemAdmin()

	tenantID, userID := setupUserForMFATests(t, cluster)
	defer cleanupMFATests(cluster, tenantID)

	// The system principal is refused the tenant's data; the tenant admin acts on it.
	admin := base.asTenantAdmin(t, tenantID)

	err := admin.deleteJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa", tenantID, userID))
	require.NoError(t, err, "Disabling MFA that is not enrolled should succeed")

	var status MFAStatusResponse
	err = admin.getJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa", tenantID, userID), &status)
	require.NoError(t, err, "Should get MFA status")
	assert.False(t, status.Enabled, "MFA should not be enabled")
	assert.Empty(t, status.Method, "Method should be empty")
}

// TestMFAInvalidMethod tests that enrollment with an unknown method is refused.
func TestMFAInvalidMethod(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates the test's tenant and acts in it by the tenant lift.
	cluster := base.asSystemAdmin()

	tenantID := sharedMFATenantID(t, cluster)
	defer cleanupMFATests(cluster, tenantID)

	// An administrator may not enroll another account's MFA: the user, an
	// administrator of the tenant, enrolls its own.
	user := enrollPIVUser(t, cluster.asResolver(t, tenantID), tenantID, "mfa-invalid-"+generateUniqueUsername(),
		builtInRoleID(t, tenantID, qrdbsdk.RoleNameAdmin))
	self := pivUserView(t, cluster, user)
	userID := user.id

	enrollReq := map[string]interface{}{
		"method": "invalid-method",
	}

	var enrollment MFAEnrollmentResponse
	err := self.postJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa/enroll", tenantID, userID), enrollReq, &enrollment)
	require.Error(t, err, "An unknown MFA method should be refused")

	// The message tells this refusal from a 403 for a missing permission.
	assert.Contains(t, err.Error(), "HTTP 403")
	assert.Contains(t, err.Error(), "only TOTP method is currently supported")
	assert.Empty(t, enrollment.EnrollmentID, "No enrollment should be created")
}

// TestMFAStatusNonExistentUser tests getting MFA status for a user that cannot
// exist: user ids are decimal numbers, so the id is refused as malformed.
func TestMFAStatusNonExistentUser(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates the test's tenant and acts in it by the tenant lift.
	cluster := base.asSystemAdmin()

	tenantID := sharedMFATenantID(t, cluster)
	defer cleanupMFATests(cluster, tenantID)

	// The system principal is refused the tenant's data; the tenant admin reads it.
	admin := base.asTenantAdmin(t, tenantID)

	var status MFAStatusResponse
	err := admin.getJSON(fmt.Sprintf("/api/v1/tenants/%s/users/nonexistent-user/mfa", tenantID), &status)
	require.Error(t, err, "A malformed user id should be refused")
	assert.Contains(t, err.Error(), "HTTP 400")
	assert.Contains(t, err.Error(), "invalid user id")
}

// TestMFAEnrollmentMultipleAttempts tests that a second enrollment replaces the
// first one, which is then no longer pending.
func TestMFAEnrollmentMultipleAttempts(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates the test's tenant and acts in it by the tenant lift.
	cluster := base.asSystemAdmin()

	tenantID := sharedMFATenantID(t, cluster)
	defer cleanupMFATests(cluster, tenantID)

	// An administrator may not enroll another account's MFA: the user, an
	// administrator of the tenant, enrolls its own. Status reads stay with the
	// tenant admin.
	user := enrollPIVUser(t, cluster.asResolver(t, tenantID), tenantID, "mfa-multi-"+generateUniqueUsername(),
		builtInRoleID(t, tenantID, qrdbsdk.RoleNameAdmin))
	self := pivUserView(t, cluster, user)
	userID := user.id

	enrollReq := map[string]interface{}{
		"method": "totp",
	}

	// Start first enrollment
	var enrollment1 MFAEnrollmentResponse
	err := self.postJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa/enroll", tenantID, userID), enrollReq, &enrollment1)
	require.NoError(t, err)

	// The second enrollment replaces the first
	var enrollment2 MFAEnrollmentResponse
	err = self.postJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa/enroll", tenantID, userID), enrollReq, &enrollment2)
	require.NoError(t, err, "Should begin a second enrollment")

	assert.NotEmpty(t, enrollment2.EnrollmentID, "EnrollmentID should not be empty")
	assert.NotEqual(t, enrollment1.EnrollmentID, enrollment2.EnrollmentID, "The second enrollment should have its own ID")
	assert.NotEmpty(t, enrollment2.Secret, "Secret should not be empty")
	// Compared as a bool so that a failure prints no secret.
	assert.False(t, enrollment1.Secret == enrollment2.Secret, "The second enrollment should have its own secret")

	// The system principal is refused the tenant's data; the tenant admin acts on it.
	admin := base.asTenantAdmin(t, tenantID)

	// The replaced enrollment is gone
	err = admin.deleteJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa/enroll/%s", tenantID, userID, enrollment1.EnrollmentID))
	require.Error(t, err, "The replaced enrollment should not be pending")
	assert.Contains(t, err.Error(), "HTTP 404")
	assert.Contains(t, err.Error(), "MFA enrollment not found")

	// The second enrollment is the pending one
	err = admin.deleteJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa/enroll/%s", tenantID, userID, enrollment2.EnrollmentID))
	require.NoError(t, err, "Should cancel the second enrollment")
}

// TestMFAEndpointPaths tests that all MFA endpoint paths are valid.
func TestMFAEndpointPaths(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	// The system admin creates the test's tenant and acts in it by the tenant lift.
	cluster := base.asSystemAdmin()

	tenantID, userID := setupUserForMFATests(t, cluster)
	defer cleanupMFATests(cluster, tenantID)
	// The system principal is refused the tenant's data; the tenant admin reads it.
	admin := base.asTenantAdmin(t, tenantID)

	tests := []struct {
		name       string
		method     string
		path       string
		body       interface{}
		expectCode int
	}{
		{
			name:       "GET MFA Status",
			method:     "GET",
			path:       fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa", tenantID, userID),
			expectCode: 200,
		},
		{
			name:       "GET Backup Code Status",
			method:     "GET",
			path:       fmt.Sprintf("/api/v1/tenants/%s/users/%s/mfa/backup-codes", tenantID, userID),
			expectCode: 200,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := admin.doHTTPRequest(tt.method, tt.path, tt.body)
			require.NoError(t, err)
			defer resp.Body.Close()

			assert.Equal(t, tt.expectCode, resp.StatusCode,
				"Expected status %d for %s, got %d", tt.expectCode, tt.path, resp.StatusCode)
		})
	}
}
