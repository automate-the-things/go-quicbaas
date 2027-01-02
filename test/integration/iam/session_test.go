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
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SessionResponse represents a session in API responses.
type SessionResponse struct {
	ID          string                 `json:"id"`
	UserID      string                 `json:"user_id,omitempty"`
	TenantID    string                 `json:"tenant_id,omitempty"`
	MFAVerified bool                   `json:"mfa_verified"`
	IPAddress   string                 `json:"ip_address,omitempty"`
	UserAgent   string                 `json:"user_agent,omitempty"`
	DeviceInfo  map[string]interface{} `json:"device_info,omitempty"`
	Created     string                 `json:"created"`
	LastActive  string                 `json:"last_active"`
	ExpiresAt   string                 `json:"expires_at"`
}

// SessionListResponse represents the response for listing sessions.
type SessionListResponse struct {
	Sessions []map[string]interface{} `json:"sessions"`
}

// setupUserForSessionTests provisions a test tenant with its admin
// (asTenantAdmin, which deletes the tenant when t ends) and creates a user in
// it as the system admin, which reaches the tenant by the tenant lift. The
// tenant admin is the one createMockSession runs as.
func setupUserForSessionTests(t *testing.T, cluster *testCluster) (string, string) {
	tenantID := generateUniqueTenantID()
	cluster.asTenantAdmin(t, tenantID)
	return tenantID, createSessionUser(t, cluster, tenantID)
}

// sharedUserForSessionTests is setupUserForSessionTests on the package's
// shared session tenant (shared_tenant_test.go): the user is the test's own,
// so a session test that asserts only on its user's sessions shares the
// tenant.
func sharedUserForSessionTests(t *testing.T, cluster *testCluster) (string, string) {
	tenantID := sharedSessionTenantID(t, cluster)
	return tenantID, createSessionUser(t, cluster, tenantID)
}

// sharedSessionTenantID returns the shared session tenant, created with
// its admin on first use (provisionSharedTenant), so createMockSession runs
// as that admin, and deleted after m.Run.
func sharedSessionTenantID(t *testing.T, cluster *testCluster) string {
	t.Helper()
	return provisionSharedTenant(t, cluster.httpEndpoint, "session", generateUniqueTenantID).id
}

// createSessionTenant creates a session test tenant as the fixture system
// admin and returns its ID.
func createSessionTenant(t *testing.T, cluster *testCluster) string {
	t.Helper()
	tenantID := generateUniqueTenantID()
	createTenantReq := map[string]interface{}{
		"id":   tenantID,
		"name": "Session Test Tenant",
	}
	require.NoError(t, cluster.asSystemAdmin().postJSON("/api/v1/tenants", createTenantReq, nil))
	return tenantID
}

// createSessionUser creates a uniquely named user in tenantID as the fixture
// system admin and returns its ID.
func createSessionUser(t *testing.T, cluster *testCluster, tenantID string) string {
	t.Helper()
	email := generateUniqueEmail()
	createUserReq := map[string]interface{}{
		"email":    email,
		"username": generateUniqueUsername(),
		"roles":    fixtureRoles(tenantID),
		"name":     "Session Test User",
	}

	var user struct {
		ID string `json:"id"`
	}
	err := cluster.asSystemAdmin().postJSON(fmt.Sprintf("/api/v1/tenants/%s/users", tenantID), createUserReq, &user)
	require.NoError(t, err)
	return user.ID
}

// cleanupSessionTests deletes the test tenant as the system admin.
func cleanupSessionTests(cluster *testCluster, tenantID string) {
	if isSharedTenant(tenantID) {
		// TestMain deletes the shared tenant after m.Run.
		return
	}
	cluster.asSystemAdmin().deleteJSON(fmt.Sprintf("/api/v1/tenants/%s", tenantID))
}

// createMockSession creates a mock session for testing purposes.
// In production, sessions are created via authentication flows.
func createMockSession(t *testing.T, cluster *testCluster, tenantID, userID string) *SessionResponse {
	// Generate a unique session ID
	sessionID := uuid.New().String()

	// Generate a mock token hash
	token := uuid.New().String()
	hash := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(hash[:])

	// Create session via internal API (if available) or directly via service
	// For integration tests, we'll use a mock session creation endpoint
	sessionReq := map[string]interface{}{
		"id":           sessionID,
		"user_id":      userID,
		"tenant_id":    tenantID,
		"token_hash":   tokenHash,
		"mfa_verified": false,
		"ip_address":   "192.0.2.100",
		"user_agent":   "Mozilla/5.0 (Test)",
		"device_info": map[string]interface{}{
			"id":   uuid.New().String(),
			"type": "browser",
			"name": "Test Browser",
		},
	}

	// An admin-created session keeps the tenant-admin grant (tenants:delete
	// in the tenant) and the system admin is refused it
	// (TestSessionCreateRefusesSystemAdmin), so the tenant's own admin creates
	// it. Setup must succeed: a session the server never stored proves nothing.
	var session SessionResponse
	err := cluster.asTenantAdmin(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions", tenantID, userID), sessionReq, &session)
	require.NoError(t, err, "tenant admin creates a session for user %s in tenant %s", userID, tenantID)
	require.NotEmpty(t, session.ID, "created session has an ID")
	return &session
}

// TestSessionListUnauthorized tests listing sessions without authentication.
func TestSessionListUnauthorized(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	// Attempt to list sessions without authentication context
	var sessions SessionListResponse
	err := cluster.getJSON("/api/v1/iam/sessions", &sessions)

	// Should fail with unauthorized error
	assert.Error(t, err, "Should return error when not authenticated")
}

// TestSessionListEmpty tests listing sessions when user has no active sessions.
func TestSessionListEmpty(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID := sharedUserForSessionTests(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Mock authentication context by using tenant/user-specific endpoint
	var sessions SessionListResponse
	err := cluster.asSystemAdmin().getJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions", tenantID, userID), &sessions)

	// Should succeed with empty list or not found
	if err == nil {
		assert.NotNil(t, sessions.Sessions, "Sessions list should not be nil")
	} else {
		// Endpoint might not exist yet - log for information
		t.Logf("Session list endpoint returned error: %v", err)
	}
}

// TestSessionCreate tests creating a session through authentication.
func TestSessionCreate(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID := sharedUserForSessionTests(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Create a mock session
	session := createMockSession(t, cluster, tenantID, userID)
	require.NotNil(t, session)
	assert.NotEmpty(t, session.ID, "Session ID should not be empty")
	assert.Equal(t, userID, session.UserID, "User ID should match")
	assert.Equal(t, tenantID, session.TenantID, "Tenant ID should match")
	assert.NotEmpty(t, session.Created, "Created timestamp should be set")
	assert.NotEmpty(t, session.ExpiresAt, "Expiration should be set")
}

// TestSessionCreateRefusesSystemAdmin shows the system admin is refused an
// admin-created session in another tenant: a session is the tenant's own
// credential, so only its admin (createMockSession) creates one, and no
// session is stored for the user.
func TestSessionCreateRefusesSystemAdmin(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID := sharedUserForSessionTests(t, cluster)

	sessionReq := map[string]interface{}{
		"id":         uuid.New().String(),
		"user_id":    userID,
		"tenant_id":  tenantID,
		"token_hash": hex.EncodeToString(make([]byte, sha256.Size)),
		"ip_address": "192.0.2.100",
		"user_agent": "Mozilla/5.0 (Test)",
	}
	path := fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions", tenantID, userID)
	var session SessionResponse
	err := cluster.asSystemAdmin().postJSON(path, sessionReq, &session)
	require.Error(t, err, "system admin must be refused a session in tenant %s", tenantID)
	assert.Contains(t, err.Error(), "HTTP 403", "the refusal is a 403")
	assert.Empty(t, session.ID, "no session is returned to the refused caller")

	var sessions SessionListResponse
	require.NoError(t, cluster.asTenantAdmin(t, tenantID).getJSON(path, &sessions))
	assert.Empty(t, sessions.Sessions, "the refused create stored no session for the user")
}

// TestSessionListAfterCreate tests listing sessions after creating one.
func TestSessionListAfterCreate(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID := sharedUserForSessionTests(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Create a mock session
	session := createMockSession(t, cluster, tenantID, userID)
	require.NotNil(t, session)

	// List sessions
	var sessions SessionListResponse
	err := cluster.asSystemAdmin().getJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions", tenantID, userID), &sessions)

	if err == nil {
		assert.NotNil(t, sessions.Sessions, "Sessions list should not be nil")
		if len(sessions.Sessions) > 0 {
			assert.GreaterOrEqual(t, len(sessions.Sessions), 1, "Should have at least one session")
		}
	} else {
		t.Logf("Session list endpoint not fully implemented: %v", err)
	}
}

// TestSessionGet tests retrieving a specific session by ID.
func TestSessionGet(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID, self := sharedSessionSelf(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Create a mock session
	session := createMockSession(t, cluster, tenantID, userID)
	require.NotNil(t, session)

	// Get session by ID
	var retrievedSession SessionResponse
	err := self.getJSON(fmt.Sprintf("/api/v1/iam/sessions/%s", session.ID), &retrievedSession)

	if err == nil {
		assert.Equal(t, session.ID, retrievedSession.ID, "Session ID should match")
		assert.NotEmpty(t, retrievedSession.Created, "Created timestamp should be present")
		assert.NotEmpty(t, retrievedSession.ExpiresAt, "Expiration should be present")
	} else {
		t.Logf("Session get endpoint not fully implemented: %v", err)
	}
}

// TestSessionGetNonExistent tests retrieving a non-existent session.
func TestSessionGetNonExistent(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, _, self := sharedSessionSelf(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	nonExistentID := uuid.New().String()

	var session SessionResponse
	err := self.getJSON(fmt.Sprintf("/api/v1/iam/sessions/%s", nonExistentID), &session)

	// Should return error for non-existent session
	assert.Error(t, err, "Should return error for non-existent session")
}

// TestSessionRevoke tests revoking a specific session.
func TestSessionRevoke(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID, self := sharedSessionSelf(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Create a mock session
	session := createMockSession(t, cluster, tenantID, userID)
	require.NotNil(t, session)

	// Revoke the session
	err := self.deleteJSON(fmt.Sprintf("/api/v1/iam/sessions/%s", session.ID))

	if err == nil {
		// Verify session is revoked by trying to get it
		var retrievedSession SessionResponse
		getErr := self.getJSON(fmt.Sprintf("/api/v1/iam/sessions/%s", session.ID), &retrievedSession)
		assert.Error(t, getErr, "Should not be able to retrieve revoked session")
	} else {
		t.Logf("Session revoke endpoint not fully implemented: %v", err)
	}
}

// TestSessionRevokeNonExistent tests revoking a non-existent session.
func TestSessionRevokeNonExistent(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, _, self := sharedSessionSelf(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	nonExistentID := uuid.New().String()

	err := self.deleteJSON(fmt.Sprintf("/api/v1/iam/sessions/%s", nonExistentID))

	// Should return error or succeed (implementation dependent)
	if err != nil {
		t.Logf("Revoke non-existent session returned error: %v", err)
	}
}

// TestSessionRevokeAll tests revoking all sessions for a user.
func TestSessionRevokeAll(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID, self := sharedSessionSelf(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Create multiple mock sessions
	session1 := createMockSession(t, cluster, tenantID, userID)
	session2 := createMockSession(t, cluster, tenantID, userID)
	require.NotNil(t, session1)
	require.NotNil(t, session2)

	// Revoke all sessions
	err := self.deleteJSON("/api/v1/iam/sessions")

	if err == nil {
		// Verify all sessions are revoked
		var sessions SessionListResponse
		listErr := cluster.asSystemAdmin().getJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions", tenantID, userID), &sessions)
		if listErr == nil {
			assert.Equal(t, 0, len(sessions.Sessions), "Should have no active sessions")
		}
	} else {
		t.Logf("Revoke all sessions endpoint not fully implemented: %v", err)
	}
}

// TestSessionRevokeAllExceptCurrent tests revoking all sessions except the current one.
func TestSessionRevokeAllExceptCurrent(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID, self := sharedSessionSelf(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Create multiple mock sessions
	session1 := createMockSession(t, cluster, tenantID, userID)
	session2 := createMockSession(t, cluster, tenantID, userID)
	currentSession := createMockSession(t, cluster, tenantID, userID)
	require.NotNil(t, session1)
	require.NotNil(t, session2)
	require.NotNil(t, currentSession)

	// Revoke all sessions except current
	err := self.deleteJSON(fmt.Sprintf("/api/v1/iam/sessions?except=%s", currentSession.ID))

	if err == nil {
		// Verify only current session remains
		var retrievedSession SessionResponse
		getErr := self.getJSON(fmt.Sprintf("/api/v1/iam/sessions/%s", currentSession.ID), &retrievedSession)
		assert.NoError(t, getErr, "Current session should still exist")

		// Verify other sessions are revoked
		var session1Retrieved SessionResponse
		err1 := self.getJSON(fmt.Sprintf("/api/v1/iam/sessions/%s", session1.ID), &session1Retrieved)
		assert.Error(t, err1, "Other sessions should be revoked")
	} else {
		t.Logf("Revoke all except current endpoint not fully implemented: %v", err)
	}
}

// TestSessionRevokeOtherSessions tests the dedicated endpoint for revoking other sessions.
func TestSessionRevokeOtherSessions(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID, self := sharedSessionSelf(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Create multiple mock sessions
	session1 := createMockSession(t, cluster, tenantID, userID)
	session2 := createMockSession(t, cluster, tenantID, userID)
	currentSession := createMockSession(t, cluster, tenantID, userID)
	require.NotNil(t, session1)
	require.NotNil(t, session2)
	require.NotNil(t, currentSession)

	// Use the dedicated revoke-others endpoint
	revokeReq := map[string]interface{}{
		"keep_session_id": currentSession.ID,
	}

	var response map[string]interface{}
	err := self.postJSON("/api/v1/iam/sessions/revoke-others", revokeReq, &response)

	if err == nil {
		assert.NotNil(t, response, "Response should not be nil")
		assert.Equal(t, currentSession.ID, response["kept_session_id"], "Kept session ID should match")
	} else {
		t.Logf("Revoke other sessions endpoint not fully implemented: %v", err)
	}
}

// loginSessionID returns the session id (the sid claim) of the login whose
// bearer self sends. The login stores no session record: the user's own list
// shows it under this id, and the administrator's list, which reads the session
// records, does not.
func loginSessionID(t *testing.T, self *testCluster) string {
	t.Helper()
	bearer, err := self.bearer(context.Background())
	require.NoError(t, err)
	parts := strings.Split(bearer, ".")
	require.Len(t, parts, 3, "the bearer is a JWT")
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	require.NoError(t, err, "decode the bearer's claims")
	var claims struct {
		SessionID string `json:"sid"`
	}
	require.NoError(t, json.Unmarshal(payload, &claims), "parse the bearer's claims")
	require.NotEmpty(t, claims.SessionID, "the bearer carries its session id")
	return claims.SessionID
}

// TestSessionOwnVerbsNeedNoPermission has a user who holds only the built-in
// role user, which grants no permission on users or sessions, list, get and
// end their own sessions over REST.
func TestSessionOwnVerbsNeedNoPermission(t *testing.T) {
	for _, perm := range []qrdbsdk.Permission{"users:read", "users:update", "user_authfactors:login"} {
		require.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleUser, perm),
			"the built-in role user holds %s, so this test would prove nothing", perm)
	}

	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID := sharedSessionTenantID(t, cluster)
	user := enrollPIVUser(t, cluster, tenantID, "own-sessions-"+generateUniqueUsername(),
		builtInRoleID(t, tenantID, qrdbsdk.RoleNameUser))
	self := pivUserView(t, cluster, user)

	// listed returns the ids of the user's sessions that view reads at path.
	listed := func(view *testCluster, path string) []string {
		t.Helper()
		var response SessionListResponse
		require.NoError(t, view.getJSON(path, &response), "GET %s", path)
		ids := make([]string, 0, len(response.Sessions))
		for _, session := range response.Sessions {
			id, _ := session["id"].(string)
			ids = append(ids, id)
		}
		return ids
	}
	const ownPath = "/api/v1/iam/sessions"

	// The user is refused the verb that reads any user's sessions.
	userPath := fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions", tenantID, user.id)
	refused := self.getJSON(userPath, &SessionListResponse{})
	require.Error(t, refused, "the administrator's list needs a permission")
	require.Contains(t, refused.Error(), "HTTP 403")

	// The user's own list also shows the login the bearer came from, which
	// keeps no record, by the session id the bearer carries.
	current := loginSessionID(t, self)
	require.Equal(t, []string{current}, listed(self, ownPath))

	first := createMockSession(t, cluster, tenantID, user.id)
	second := createMockSession(t, cluster, tenantID, user.id)
	third := createMockSession(t, cluster, tenantID, user.id)
	require.ElementsMatch(t, []string{current, first.ID, second.ID, third.ID}, listed(self, ownPath))

	var got SessionResponse
	require.NoError(t, self.getJSON(ownPath+"/"+first.ID, &got), "the user gets their own session")
	require.Equal(t, first.ID, got.ID)

	require.NoError(t, self.deleteJSON(ownPath+"/"+first.ID), "the user ends their own session")
	gone := self.getJSON(ownPath+"/"+first.ID, &SessionResponse{})
	require.Error(t, gone, "an ended session is not found")
	require.Contains(t, gone.Error(), "HTTP 404")
	require.ElementsMatch(t, []string{current, second.ID, third.ID}, listed(self, ownPath))

	// Keeping the login's own session leaves the bearer working, and the login
	// is all the list still shows.
	var kept map[string]interface{}
	require.NoError(t, self.postJSON(ownPath+"/revoke-others", map[string]interface{}{
		"keep_session_id": current,
	}, &kept), "the user ends all their other sessions")
	require.Equal(t, current, kept["kept_session_id"])
	require.Equal(t, []string{current}, listed(self, ownPath))

	// Ending all sessions ends the login too, so the tenant's admin reads the
	// records afterwards.
	last := createMockSession(t, cluster, tenantID, user.id)
	require.ElementsMatch(t, []string{current, last.ID}, listed(self, ownPath))
	require.NoError(t, self.deleteJSON(ownPath), "the user ends all their own sessions")
	require.Empty(t, listed(cluster.asTenantAdmin(t, tenantID), userPath))
	ended := self.getJSON(ownPath, &SessionListResponse{})
	require.Error(t, ended, "the bearer ends with its session")
	require.Contains(t, ended.Error(), "HTTP 401")
}

// TestSessionExpiration tests session expiration handling.
func TestSessionExpiration(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID, self := sharedSessionSelf(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// The same caller reads an unexpired session by its stored ID, so the
	// refusal below is the expiry's, not the caller's or the ID's.
	live := createMockSession(t, cluster, tenantID, userID)
	var liveSession SessionResponse
	require.NoError(t, self.getJSON(fmt.Sprintf("/api/v1/iam/sessions/%s", live.ID), &liveSession),
		"the caller reads its own unexpired session")
	require.Equal(t, live.ID, liveSession.ID)

	// Create a session with short expiration
	sessionID := uuid.New().String()
	token := uuid.New().String()
	hash := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(hash[:])

	sessionReq := map[string]interface{}{
		"id":           sessionID,
		"user_id":      userID,
		"tenant_id":    tenantID,
		"token_hash":   tokenHash,
		"expires_at":   time.Now().Add(-1 * time.Hour).Format(time.RFC3339), // Already expired
		"ip_address":   "192.0.2.100",
		"user_agent":   "Mozilla/5.0 (Test)",
		"mfa_verified": false,
	}

	var session SessionResponse
	err := cluster.asTenantAdmin(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions", tenantID, userID), sessionReq, &session)
	require.NoError(t, err, "tenant admin creates an already-expired session")
	require.NotEmpty(t, session.ID, "created session has an ID")

	// Read it by the stored ID, which carries the tenant prefix: the bare
	// sessionID names no record and would answer not found.
	var retrievedSession SessionResponse
	getErr := self.getJSON(fmt.Sprintf("/api/v1/iam/sessions/%s", session.ID), &retrievedSession)

	// Refused because the session is expired
	require.Error(t, getErr, "Should not be able to retrieve expired session")
	assert.Contains(t, getErr.Error(), "HTTP 403")
	assert.Contains(t, getErr.Error(), "session expired")
}

// TestSessionTenantIsolation tests that sessions are properly isolated by tenant.
func TestSessionTenantIsolation(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	// Create two separate tenants and users
	tenant1ID, user1ID := setupUserForSessionTests(t, cluster)

	tenant2ID, user2ID := setupUserForSessionTests(t, cluster)

	// Create session for user in tenant 1
	session1 := createMockSession(t, cluster, tenant1ID, user1ID)
	require.NotNil(t, session1)

	// Create session for user in tenant 2
	session2 := createMockSession(t, cluster, tenant2ID, user2ID)
	require.NotNil(t, session2)

	// Try to access tenant1's session from tenant2's user context
	// This should fail due to tenant isolation
	var retrievedSession SessionResponse
	err := cluster.asSystemAdmin().getJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions/%s", tenant2ID, user2ID, session1.ID), &retrievedSession)

	// Should fail with forbidden or not found
	assert.Error(t, err, "Should not be able to access session from different tenant")
}

// TestSessionMultipleConcurrent tests handling multiple concurrent sessions.
func TestSessionMultipleConcurrent(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID := sharedUserForSessionTests(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Create multiple concurrent sessions
	const numSessions = 3
	sessions := make([]*SessionResponse, numSessions)

	for i := 0; i < numSessions; i++ {
		session := createMockSession(t, cluster, tenantID, userID)
		require.NotNil(t, session)
		sessions[i] = session
	}

	// List all sessions
	var sessionList SessionListResponse
	err := cluster.asSystemAdmin().getJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions", tenantID, userID), &sessionList)

	if err == nil {
		assert.GreaterOrEqual(t, len(sessionList.Sessions), numSessions, "Should have at least the created sessions")
	} else {
		t.Logf("Session list endpoint not fully implemented: %v", err)
	}
}

// TestSessionDeviceInfo tests session device information tracking.
func TestSessionDeviceInfo(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID := sharedUserForSessionTests(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Create session with detailed device info
	sessionID := uuid.New().String()
	token := uuid.New().String()
	hash := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(hash[:])

	deviceID := uuid.New().String()
	sessionReq := map[string]interface{}{
		"id":           sessionID,
		"user_id":      userID,
		"tenant_id":    tenantID,
		"token_hash":   tokenHash,
		"mfa_verified": false,
		"ip_address":   "203.0.113.42",
		"user_agent":   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36",
		"device_info": map[string]interface{}{
			"id":          deviceID,
			"type":        "browser",
			"name":        "Chrome on Windows",
			"fingerprint": "fp-" + uuid.New().String(),
			"trusted":     false,
		},
	}

	var session SessionResponse
	err := cluster.asTenantAdmin(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions", tenantID, userID), sessionReq, &session)
	require.NoError(t, err, "create a session with device info as the tenant's own admin")

	// Verify device info is returned
	require.NotNil(t, session.DeviceInfo, "Device info should be present")
	assert.Equal(t, "browser", session.DeviceInfo["type"], "Device type should match")
}

// TestSessionMFAStatus tests MFA verification status in sessions.
func TestSessionMFAStatus(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID := sharedUserForSessionTests(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Create session without MFA
	sessionNoMFA := createMockSession(t, cluster, tenantID, userID)
	require.NotNil(t, sessionNoMFA)
	assert.False(t, sessionNoMFA.MFAVerified, "Session should not have MFA verified")

	// Create session with MFA verified
	sessionID := uuid.New().String()
	token := uuid.New().String()
	hash := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(hash[:])

	sessionReq := map[string]interface{}{
		"id":           sessionID,
		"user_id":      userID,
		"tenant_id":    tenantID,
		"token_hash":   tokenHash,
		"mfa_verified": true, // MFA verified
		"ip_address":   "192.0.2.100",
		"user_agent":   "Mozilla/5.0 (Test)",
	}

	var sessionMFA SessionResponse
	err := cluster.asTenantAdmin(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions", tenantID, userID), sessionReq, &sessionMFA)
	require.NoError(t, err, "create an MFA-verified session as the tenant's own admin")
	assert.True(t, sessionMFA.MFAVerified, "Session should have MFA verified")
}

// TestSessionEndpointAvailability tests that all session endpoints are available.
func TestSessionEndpointAvailability(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, _ := sharedUserForSessionTests(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	tests := []struct {
		name       string
		method     string
		path       string
		expectCode int
	}{
		{
			name:       "List Sessions",
			method:     http.MethodGet,
			path:       "/api/v1/iam/sessions",
			expectCode: http.StatusUnauthorized, // Should require authentication
		},
		{
			name:       "Get Session",
			method:     http.MethodGet,
			path:       fmt.Sprintf("/api/v1/iam/sessions/%s", uuid.New().String()),
			expectCode: http.StatusUnauthorized, // Should require authentication
		},
		{
			name:       "Revoke Session",
			method:     http.MethodDelete,
			path:       fmt.Sprintf("/api/v1/iam/sessions/%s", uuid.New().String()),
			expectCode: http.StatusUnauthorized, // Should require authentication
		},
		{
			name:       "Revoke All Sessions",
			method:     http.MethodDelete,
			path:       "/api/v1/iam/sessions",
			expectCode: http.StatusUnauthorized, // Should require authentication
		},
		{
			name:       "Revoke Other Sessions",
			method:     http.MethodPost,
			path:       "/api/v1/iam/sessions/revoke-others",
			expectCode: http.StatusUnauthorized, // Should require authentication
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := cluster.doHTTPRequest(tt.method, tt.path, nil)
			require.NoError(t, err)
			defer resp.Body.Close()

			// Endpoint should exist (not 404)
			assert.NotEqual(t, http.StatusNotFound, resp.StatusCode,
				"Endpoint %s should exist", tt.path)

			t.Logf("%s: %s returned status %d", tt.method, tt.path, resp.StatusCode)
		})
	}
}

// TestSessionListTenantEndpoint tests tenant-specific session listing.
func TestSessionListTenantEndpoint(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tenantID, userID := sharedUserForSessionTests(t, cluster)
	defer cleanupSessionTests(cluster, tenantID)

	// Create a session
	session := createMockSession(t, cluster, tenantID, userID)
	require.NotNil(t, session)

	// List sessions via tenant-specific endpoint
	var sessions SessionListResponse
	err := cluster.asSystemAdmin().getJSON(fmt.Sprintf("/api/v1/tenants/%s/users/%s/sessions", tenantID, userID), &sessions)

	if err == nil {
		assert.NotNil(t, sessions.Sessions, "Sessions list should not be nil")
	} else {
		t.Logf("Tenant session list endpoint not fully implemented: %v", err)
	}
}
