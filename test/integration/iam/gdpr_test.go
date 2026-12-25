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
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gdprDefaultGracePeriodDays is the server's default deletion grace period
// (iam.DefaultGracePeriodDays), which an omitted or zero grace period takes.
const gdprDefaultGracePeriodDays = 30

// gdprMaxGracePeriodDays is the longest grace period a deletion request may
// ask for; a longer one is refused.
const gdprMaxGracePeriodDays = 90

// ConsentRequest represents a request to grant consent.
type ConsentRequest struct {
	Purpose   string     `json:"purpose"`
	Version   string     `json:"version"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	IPAddress string     `json:"ip_address,omitempty"`
	UserAgent string     `json:"user_agent,omitempty"`
}

// ConsentResponse represents a consent record response.
type ConsentResponse struct {
	ID          string     `json:"id"`
	UserID      string     `json:"user_id"`
	TenantID    string     `json:"tenant_id"`
	Purpose     string     `json:"purpose"`
	Status      string     `json:"status"`
	Version     string     `json:"version"`
	GrantedAt   *time.Time `json:"granted_at,omitempty"`
	WithdrawnAt *time.Time `json:"withdrawn_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	IPAddress   string     `json:"ip_address,omitempty"`
	UserAgent   string     `json:"user_agent,omitempty"`
	Created     time.Time  `json:"created"`
	Updated     time.Time  `json:"updated"`
}

// ExportRequest represents a data export request.
type ExportRequest struct {
	Format            string   `json:"format"`
	IncludeCategories []string `json:"include_categories,omitempty"`
	ExcludeCategories []string `json:"exclude_categories,omitempty"`
}

// ExportResponse represents a data export response.
type ExportResponse struct {
	ID                string     `json:"id"`
	UserID            string     `json:"user_id"`
	TenantID          string     `json:"tenant_id"`
	Format            string     `json:"format"`
	Status            string     `json:"status"`
	IncludeCategories []string   `json:"include_categories,omitempty"`
	ExcludeCategories []string   `json:"exclude_categories,omitempty"`
	RequestedAt       time.Time  `json:"requested_at"`
	StartedAt         *time.Time `json:"started_at,omitempty"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	DownloadURL       string     `json:"download_url,omitempty"`
	FileSizeBytes     int64      `json:"file_size_bytes,omitempty"`
	ErrorMessage      string     `json:"error_message,omitempty"`
}

// DeletionRequest represents a data deletion request.
type DeletionRequest struct {
	Reason             string   `json:"reason,omitempty"`
	DeleteCategories   []string `json:"delete_categories,omitempty"`
	PreserveCategories []string `json:"preserve_categories,omitempty"`
	GracePeriodDays    int      `json:"grace_period_days"`
}

// DeletionResponse represents a data deletion response.
type DeletionResponse struct {
	ID                 string           `json:"id"`
	UserID             string           `json:"user_id"`
	TenantID           string           `json:"tenant_id"`
	Reason             string           `json:"reason,omitempty"`
	Status             string           `json:"status"`
	DeleteCategories   []string         `json:"delete_categories,omitempty"`
	PreserveCategories []string         `json:"preserve_categories,omitempty"`
	RequestedBy        string           `json:"requested_by"`
	RequestedAt        time.Time        `json:"requested_at"`
	GracePeriodEndsAt  *time.Time       `json:"grace_period_ends_at,omitempty"`
	StartedAt          *time.Time       `json:"started_at,omitempty"`
	CompletedAt        *time.Time       `json:"completed_at,omitempty"`
	CancelledAt        *time.Time       `json:"cancelled_at,omitempty"`
	CancelledBy        string           `json:"cancelled_by,omitempty"`
	DeletedDataSummary *DeletionSummary `json:"deleted_data_summary,omitempty"`
	ErrorMessage       string           `json:"error_message,omitempty"`
}

// DeletionSummary summarizes what data was deleted.
type DeletionSummary struct {
	ProfileDeleted         bool           `json:"profile_deleted"`
	SessionsDeleted        int            `json:"sessions_deleted"`
	AuditLogsAnonymized    int            `json:"audit_logs_anonymized"`
	ConsentsDeleted        int            `json:"consents_deleted"`
	CredentialsDeleted     int            `json:"credentials_deleted"`
	RoleAssignmentsRemoved int            `json:"role_assignments_removed"`
	TokensRevoked          int            `json:"tokens_revoked"`
	AdditionalData         map[string]int `json:"additional_data,omitempty"`
}

// UserDataExport contains all exportable user data.
type UserDataExport struct {
	ExportMetadata ExportMetadata      `json:"export_metadata"`
	Profile        *UserProfileExport  `json:"profile,omitempty"`
	Sessions       []SessionExport     `json:"sessions,omitempty"`
	Consents       []ConsentExport     `json:"consents,omitempty"`
	Groups         []GroupMemberExport `json:"groups,omitempty"`
	Roles          []RoleAssignExport  `json:"roles,omitempty"`
	AuditLogs      []AuditLogExport    `json:"audit_logs,omitempty"`
	Credentials    []CredentialExport  `json:"credentials,omitempty"`
	MFAInfo        *MFAInfoExport      `json:"mfa_info,omitempty"`
}

// ExportMetadata contains metadata about the export.
type ExportMetadata struct {
	ExportID      string    `json:"export_id"`
	UserID        string    `json:"user_id"`
	TenantID      string    `json:"tenant_id"`
	ExportedAt    time.Time `json:"exported_at"`
	Format        string    `json:"format"`
	Categories    []string  `json:"categories"`
	SchemaVersion string    `json:"schema_version"`
}

// UserProfileExport contains exportable profile data.
type UserProfileExport struct {
	ID         string                 `json:"id"`
	Email      string                 `json:"email"`
	Name       string                 `json:"name"`
	Attributes map[string]interface{} `json:"attributes,omitempty"`
	Created    time.Time              `json:"created"`
	Updated    time.Time              `json:"updated"`
	LastAuth   *time.Time             `json:"last_auth,omitempty"`
}

// SessionExport contains exportable session data.
type SessionExport struct {
	ID         string     `json:"id"`
	StartedAt  time.Time  `json:"started_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastActive time.Time  `json:"last_active"`
	IPAddress  string     `json:"ip_address,omitempty"`
	UserAgent  string     `json:"user_agent,omitempty"`
	AuthMethod string     `json:"auth_method"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
}

// ConsentExport contains exportable consent data.
type ConsentExport struct {
	Purpose     string     `json:"purpose"`
	Status      string     `json:"status"`
	Version     string     `json:"version"`
	GrantedAt   *time.Time `json:"granted_at,omitempty"`
	WithdrawnAt *time.Time `json:"withdrawn_at,omitempty"`
}

// GroupMemberExport contains exportable group membership data.
type GroupMemberExport struct {
	GroupID   string    `json:"group_id"`
	GroupName string    `json:"group_name"`
	JoinedAt  time.Time `json:"joined_at"`
}

// RoleAssignExport contains exportable role assignment data.
type RoleAssignExport struct {
	RoleID     string    `json:"role_id"`
	RoleName   string    `json:"role_name"`
	AssignedAt time.Time `json:"assigned_at"`
}

// AuditLogExport contains exportable audit log data.
type AuditLogExport struct {
	Timestamp time.Time `json:"timestamp"`
	Action    string    `json:"action"`
	Resource  string    `json:"resource"`
	IPAddress string    `json:"ip_address,omitempty"`
	Success   bool      `json:"success"`
}

// CredentialExport contains exportable credential metadata.
type CredentialExport struct {
	ID          string    `json:"id"`
	Type        string    `json:"type"`
	Name        string    `json:"name,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	LastUsedAt  time.Time `json:"last_used_at"`
	Attestation string    `json:"attestation,omitempty"`
	Transports  []string  `json:"transports,omitempty"`
}

// MFAInfoExport contains exportable MFA information.
type MFAInfoExport struct {
	Enabled     bool       `json:"enabled"`
	Method      string     `json:"method"`
	EnrolledAt  *time.Time `json:"enrolled_at,omitempty"`
	BackupCodes int        `json:"backup_codes_remaining"`
}

// generateGDPRUserID generates a unique user ID for GDPR tests, in the
// decimal uint64 form the API reads a user ID in (since #389).
// assertDeletionRequester asserts that a deletion request records its
// requester as an account id.
func assertDeletionRequester(t *testing.T, result DeletionResponse) {
	t.Helper()
	require.NotEmpty(t, result.RequestedBy, "Deletion should record its requester")
	_, err := strconv.ParseUint(result.RequestedBy, 10, 64)
	assert.NoError(t, err, "Requester should be an account id")
}

// bearerAccountID returns the account ID a quicbaas bearer names in its
// signed uid claim.
func bearerAccountID(t *testing.T, bearer string) string {
	t.Helper()
	parts := strings.Split(bearer, ".")
	require.Len(t, parts, 3, "the bearer is a JWT")
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err, "decode the bearer payload")
	var claims struct {
		UID string `json:"uid"`
	}
	require.NoError(t, json.Unmarshal(payload, &claims), "parse the bearer claims")
	require.NotEmpty(t, claims.UID, "the bearer carries its uid claim")
	id, err := strconv.ParseUint(claims.UID, 10, 64)
	require.NoError(t, err, "the uid claim is a decimal account ID")
	require.NotZero(t, id, "the uid claim names an account")
	return claims.UID
}

func generateGDPRUserID() string {
	return generateUniqueUserID()
}

// ============================================================================
// Consent Management Tests
// ============================================================================

// TestGDPR_GrantConsent_AllPurposes tests granting consent for each valid purpose.
func TestGDPR_GrantConsent_AllPurposes(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	purposes := []string{
		"marketing",
		"analytics",
		"personalization",
		"third_party",
		"data_processing",
		"data_retention",
		"functional",
	}

	for _, purpose := range purposes {
		t.Run(purpose, func(t *testing.T) {
			userID := generateGDPRUserID()

			consent := ConsentRequest{
				Purpose:   purpose,
				Version:   "1.0",
				IPAddress: "192.0.2.100",
				UserAgent: "TestClient/1.0",
			}

			body, err := json.Marshal(consent)
			require.NoError(t, err)

			resp, err := cluster.inTenant(t, tenantID).rawPost(
				cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
				"application/json",
				bytes.NewReader(body),
			)
			require.NoError(t, err)
			defer resp.Body.Close()

			assert.Equal(t, http.StatusCreated, resp.StatusCode, "Expected 201 Created for purpose %s", purpose)

			var result ConsentResponse
			err = json.NewDecoder(resp.Body).Decode(&result)
			require.NoError(t, err)

			assert.NotEmpty(t, result.ID, "Consent ID should not be empty")
			assert.Equal(t, userID, result.UserID, "UserID should match")
			assert.Equal(t, tenantID, result.TenantID, "TenantID should match")
			assert.Equal(t, purpose, result.Purpose, "Purpose should match")
			assert.Equal(t, "granted", result.Status, "Status should be granted")
			assert.Equal(t, "1.0", result.Version, "Version should match")
			assert.Equal(t, "192.0.2.100", result.IPAddress, "IPAddress should match")
			assert.Equal(t, "TestClient/1.0", result.UserAgent, "UserAgent should match")
			assert.NotNil(t, result.GrantedAt, "GrantedAt should be set")
			assert.NotZero(t, result.Created, "Created timestamp should be set")
			assert.NotZero(t, result.Updated, "Updated timestamp should be set")
		})
	}
}

// TestGDPR_GrantConsent_WithExpiry tests granting consent with expiration time.
func TestGDPR_GrantConsent_WithExpiry(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	userID := generateGDPRUserID()
	expiryTime := time.Now().Add(365 * 24 * time.Hour) // 1 year from now

	consent := ConsentRequest{
		Purpose:   "marketing",
		Version:   "1.0",
		ExpiresAt: &expiryTime,
		IPAddress: "10.0.0.1",
	}

	body, err := json.Marshal(consent)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusCreated, resp.StatusCode)

	var result ConsentResponse
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.NotEmpty(t, result.ID)
	assert.Equal(t, "granted", result.Status)
	require.NotNil(t, result.ExpiresAt, "ExpiresAt should be set")

	// Verify expiry is approximately 1 year from now (within 1 minute tolerance)
	expectedExpiry := expiryTime.UTC()
	actualExpiry := result.ExpiresAt.UTC()
	diff := expectedExpiry.Sub(actualExpiry)
	if diff < 0 {
		diff = -diff
	}
	assert.Less(t, diff, time.Minute, "Expiry time should be close to requested time")
}

// TestGDPR_GrantConsent_UpdateExisting tests updating an existing consent with new version.
func TestGDPR_GrantConsent_UpdateExisting(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	userID := generateGDPRUserID()

	// Grant initial consent
	consent1 := ConsentRequest{
		Purpose: "marketing",
		Version: "1.0",
	}

	body, err := json.Marshal(consent1)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	// Update consent with new version
	consent2 := ConsentRequest{
		Purpose: "marketing",
		Version: "2.0",
	}

	body, err = json.Marshal(consent2)
	require.NoError(t, err)

	resp, err = cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode, "Update should return 200 OK")

	var result ConsentResponse
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, "marketing", result.Purpose)
	assert.Equal(t, "2.0", result.Version, "Version should be updated to 2.0")
	assert.Equal(t, "granted", result.Status)

	// Verify only one consent exists (not duplicate)
	resp, err = cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/consents",
	)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "list consents")

	var consents []ConsentResponse
	err = json.NewDecoder(resp.Body).Decode(&consents)
	require.NoError(t, err)

	marketingConsents := 0
	for _, c := range consents {
		if c.Purpose == "marketing" {
			marketingConsents++
			assert.Equal(t, "2.0", c.Version, "Should have latest version")
		}
	}
	assert.Equal(t, 1, marketingConsents, "Should have exactly one marketing consent")
}

// TestGDPR_WithdrawConsent_Success tests successfully withdrawing consent.
func TestGDPR_WithdrawConsent_Success(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	userID := generateGDPRUserID()

	// Grant consent first
	consent := ConsentRequest{
		Purpose: "analytics",
		Version: "1.0",
	}

	body, err := json.Marshal(consent)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	// Withdraw consent
	req, err := http.NewRequest(
		http.MethodDelete,
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent/analytics",
		nil,
	)
	require.NoError(t, err)

	resp, err = cluster.inTenant(t, tenantID).rawDo(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var result ConsentResponse
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, "analytics", result.Purpose)
	assert.Equal(t, "withdrawn", result.Status, "Status should be withdrawn")
	assert.NotNil(t, result.WithdrawnAt, "WithdrawnAt should be set")
}

// TestGDPR_WithdrawConsent_NotFound tests withdrawing non-existent consent.
func TestGDPR_WithdrawConsent_NotFound(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	userID := generateGDPRUserID()

	// Attempt to withdraw consent that was never granted
	req, err := http.NewRequest(
		http.MethodDelete,
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent/marketing",
		nil,
	)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawDo(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "Should return 404 for non-existent consent")

	// Verify error message
	bodyBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(bodyBytes), "not found", "Error should indicate consent not found")
}

// TestGDPR_GetConsent_Success tests getting a specific consent by purpose.
func TestGDPR_GetConsent_Success(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	userID := generateGDPRUserID()

	// Grant consent
	consent := ConsentRequest{
		Purpose:   "functional",
		Version:   "3.5",
		IPAddress: "172.16.0.50",
		UserAgent: "Mozilla/5.0",
	}

	body, err := json.Marshal(consent)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	// Get consent by purpose
	resp, err = cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/consent/functional",
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var result ConsentResponse
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.NotEmpty(t, result.ID)
	assert.Equal(t, userID, result.UserID)
	assert.Equal(t, tenantID, result.TenantID)
	assert.Equal(t, "functional", result.Purpose)
	assert.Equal(t, "granted", result.Status)
	assert.Equal(t, "3.5", result.Version)
	assert.Equal(t, "172.16.0.50", result.IPAddress)
	assert.Equal(t, "Mozilla/5.0", result.UserAgent)
}

// TestGDPR_ListConsents_Empty tests listing consents for user with no consents.
func TestGDPR_ListConsents_Empty(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	userID := generateGDPRUserID()

	// List consents for user that has none
	resp, err := cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/consents",
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var consents []ConsentResponse
	err = json.NewDecoder(resp.Body).Decode(&consents)
	require.NoError(t, err)

	assert.Empty(t, consents, "Consents list should be empty")
	assert.Len(t, consents, 0)
}

// TestGDPR_ListConsents_Multiple tests listing multiple consents.
func TestGDPR_ListConsents_Multiple(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	userID := generateGDPRUserID()

	// Grant multiple consents
	purposes := []string{"marketing", "analytics", "functional", "personalization"}
	for _, purpose := range purposes {
		consent := ConsentRequest{
			Purpose: purpose,
			Version: "1.0",
		}

		body, err := json.Marshal(consent)
		require.NoError(t, err)

		resp, err := cluster.inTenant(t, tenantID).rawPost(
			cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
			"application/json",
			bytes.NewReader(body),
		)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusCreated, resp.StatusCode)
	}

	// List all consents
	resp, err := cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/consents",
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var consents []ConsentResponse
	err = json.NewDecoder(resp.Body).Decode(&consents)
	require.NoError(t, err)

	assert.Len(t, consents, len(purposes), "Should return all consents")

	// Verify all purposes are present
	foundPurposes := make(map[string]bool)
	for _, c := range consents {
		foundPurposes[c.Purpose] = true
		assert.Equal(t, "granted", c.Status)
		assert.Equal(t, "1.0", c.Version)
	}

	for _, purpose := range purposes {
		assert.True(t, foundPurposes[purpose], "Purpose %s should be in list", purpose)
	}
}

// ============================================================================
// Data Export Tests
// ============================================================================

// TestGDPR_RequestExport_AllFormats tests that JSON, the only format the
// export generator writes, is accepted and CSV and XML are refused (#1724).
func TestGDPR_RequestExport_AllFormats(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)
	// Reads and writes run as the tenant's admin.
	sys := cluster
	cluster = cluster.asGDPRCaller(t, tenantID)

	for _, format := range []string{"csv", "xml"} {
		t.Run(format+"_refused", func(t *testing.T) {
			// The format is checked after the caller (go-quicbaas#2945): the
			// tenant admin's own export request is refused for its format.
			caller, callerTenant, userID := ownExportCaller(t, sys)
			body, err := json.Marshal(ExportRequest{Format: format})
			require.NoError(t, err)

			resp, err := caller.rawPost(
				caller.httpEndpoint+"/api/v1/tenants/"+callerTenant+"/users/"+userID+"/gdpr/export",
				"application/json",
				bytes.NewReader(body),
			)
			require.NoError(t, err)
			defer resp.Body.Close()

			assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "Export request should be refused for format %s", format)
		})
	}

	// Another account's export request keeps the tenant-admin grant,
	// tenants:delete in the URL tenant (owner ruling 361c): the tenant's own
	// admin holds it and is accepted, and the system admin is refused outside
	// its tenant (go-quicbaas#2945).
	for name, want := range map[string]int{"tenant_admin": http.StatusAccepted, "system_admin": http.StatusForbidden} {
		caller := cluster
		if name == "system_admin" {
			caller = sys
		}
		t.Run("another_account_"+name, func(t *testing.T) {
			otherID := createTestUser(t, sys, tenantID, generateGDPRUserID())
			body, err := json.Marshal(ExportRequest{Format: "json"})
			require.NoError(t, err)

			resp, err := caller.rawPost(
				caller.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+otherID+"/gdpr/export",
				"application/json",
				bytes.NewReader(body),
			)
			require.NoError(t, err)
			defer resp.Body.Close()

			assert.Equal(t, want, resp.StatusCode, "another account's export request as the %s", name)
		})
	}

	for _, format := range []string{"json"} {
		t.Run(format, func(t *testing.T) {
			cluster, tenantID, userID := ownExportCaller(t, sys)

			exportReq := ExportRequest{
				Format: format,
			}

			body, err := json.Marshal(exportReq)
			require.NoError(t, err)

			resp, err := cluster.inTenant(t, tenantID).rawPost(
				cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/export",
				"application/json",
				bytes.NewReader(body),
			)
			require.NoError(t, err)
			defer resp.Body.Close()

			assert.Equal(t, http.StatusAccepted, resp.StatusCode, "Export request should be accepted for format %s", format)

			var result ExportResponse
			err = json.NewDecoder(resp.Body).Decode(&result)
			require.NoError(t, err)

			assert.NotEmpty(t, result.ID, "Export ID should not be empty")
			assert.Equal(t, userID, result.UserID)
			assert.Equal(t, tenantID, result.TenantID)
			assert.Equal(t, format, result.Format)
			assert.Equal(t, "pending", result.Status)
			assert.NotZero(t, result.RequestedAt)
		})
	}
}

// TestGDPR_RequestExport_DuplicatePending tests rejecting duplicate pending export requests.
func TestGDPR_RequestExport_DuplicatePending(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	// The tenant's admin requests its own export (ownExportCaller).
	cluster, tenantID, userID := ownExportCaller(t, cluster)

	// Request first export
	exportReq := ExportRequest{
		Format: "json",
	}

	body, err := json.Marshal(exportReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/export",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusAccepted, resp.StatusCode)

	// Request second export before first completes
	resp, err = cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/export",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	// Should be rejected with 409 Conflict
	assert.Equal(t, http.StatusConflict, resp.StatusCode, "Duplicate pending export should be rejected")

	bodyBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(bodyBytes), "pending", "Error should mention pending export")
}

// TestGDPR_GetExportStatus_Transitions tests export status transitions.
func TestGDPR_GetExportStatus_Transitions(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	// The tenant's admin requests its own export (ownExportCaller).
	cluster, tenantID, userID := ownExportCaller(t, cluster)

	// Request export
	exportReq := ExportRequest{
		Format: "json",
	}

	body, err := json.Marshal(exportReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/export",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	var result ExportResponse
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	exportID := result.ID
	assert.Equal(t, "pending", result.Status)

	// Poll for status changes with timeout
	validStatuses := map[string]bool{
		"pending":    true,
		"processing": true,
		"completed":  true,
		"failed":     true,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	lastStatus := "pending"

	for {
		resp, err = cluster.inTenant(t, tenantID).rawGet(
			cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/export/" + exportID,
		)
		require.NoError(t, err)

		var statusResult ExportResponse
		err = json.NewDecoder(resp.Body).Decode(&statusResult)
		resp.Body.Close()
		require.NoError(t, err)

		assert.True(t, validStatuses[statusResult.Status], "Status %s should be valid", statusResult.Status)
		assert.Equal(t, exportID, statusResult.ID)

		lastStatus = statusResult.Status

		// If completed or failed, we are done
		if lastStatus == "completed" || lastStatus == "failed" {
			break
		}

		if !pause(ctx, 250*time.Millisecond) {
			break
		}
	}

	// Verify we reached a terminal state
	assert.True(t, lastStatus == "completed" || lastStatus == "failed",
		"Export should reach terminal state, got %s", lastStatus)
}

// TestGDPR_GenerateExport_AllCategories tests generating export with all data categories.
func TestGDPR_GenerateExport_AllCategories(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	// The tenant's admin requests its own export (ownExportCaller); the
	// consents below are its account's data.
	cluster, tenantID, userID := ownExportCaller(t, cluster)

	// Grant some consents
	for _, purpose := range []string{"marketing", "analytics"} {
		consent := ConsentRequest{Purpose: purpose, Version: "1.0"}
		body, err := json.Marshal(consent)
		require.NoError(t, err)

		resp, err := cluster.inTenant(t, tenantID).rawPost(
			cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
			"application/json",
			bytes.NewReader(body),
		)
		require.NoError(t, err)
		resp.Body.Close()
	}

	// Request export with all categories (empty include = all)
	exportReq := ExportRequest{
		Format: "json",
	}

	body, err := json.Marshal(exportReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/export",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Equal(t, http.StatusAccepted, resp.StatusCode)

	var exportResult ExportResponse
	err = json.NewDecoder(resp.Body).Decode(&exportResult)
	require.NoError(t, err)

	// Wait for export to complete
	exportData := waitForExportCompletion(t, cluster, tenantID, userID, exportResult.ID, 60*time.Second)

	// Verify all categories are included
	require.NotNil(t, exportData, "Export data should not be nil")
	assert.NotEmpty(t, exportData.ExportMetadata.ExportID)
	assert.Equal(t, userID, exportData.ExportMetadata.UserID)
	assert.Equal(t, tenantID, exportData.ExportMetadata.TenantID)

	// Should include profile
	assert.NotNil(t, exportData.Profile, "Profile should be included")

	// Should include consents we created
	assert.GreaterOrEqual(t, len(exportData.Consents), 2, "Should have at least 2 consents")
}

// TestGDPR_GenerateExport_SelectiveCategories tests export with category filters.
func TestGDPR_GenerateExport_SelectiveCategories(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	// The tenant's admin requests its own export (ownExportCaller).
	sys := cluster
	cluster, tenantID, userID := ownExportCaller(t, cluster)

	// Grant consent
	consent := ConsentRequest{Purpose: "marketing", Version: "1.0"}
	body, err := json.Marshal(consent)
	require.NoError(t, err)
	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	resp.Body.Close()

	t.Run("IncludeOnly", func(t *testing.T) {
		exportReq := ExportRequest{
			Format:            "json",
			IncludeCategories: []string{"profile", "consents"},
		}

		body, err := json.Marshal(exportReq)
		require.NoError(t, err)

		resp, err := cluster.inTenant(t, tenantID).rawPost(
			cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/export",
			"application/json",
			bytes.NewReader(body),
		)
		require.NoError(t, err)
		defer resp.Body.Close()

		require.Equal(t, http.StatusAccepted, resp.StatusCode)

		var result ExportResponse
		err = json.NewDecoder(resp.Body).Decode(&result)
		require.NoError(t, err)

		assert.Equal(t, []string{"profile", "consents"}, result.IncludeCategories)
	})

	t.Run("ExcludeCategories", func(t *testing.T) {
		exportReq := ExportRequest{
			Format:            "json",
			ExcludeCategories: []string{"sessions", "audit_logs"},
		}

		body, err := json.Marshal(exportReq)
		require.NoError(t, err)

		// Another tenant's admin, so that IncludeOnly's pending export is
		// not a duplicate: each admin exports only its own account.
		cluster2, tenantID2, userID2 := ownExportCaller(t, sys)

		resp, err := cluster2.rawPost(
			cluster2.httpEndpoint+"/api/v1/tenants/"+tenantID2+"/users/"+userID2+"/gdpr/export",
			"application/json",
			bytes.NewReader(body),
		)
		require.NoError(t, err)
		defer resp.Body.Close()

		require.Equal(t, http.StatusAccepted, resp.StatusCode)

		var result ExportResponse
		err = json.NewDecoder(resp.Body).Decode(&result)
		require.NoError(t, err)

		assert.Equal(t, []string{"sessions", "audit_logs"}, result.ExcludeCategories)
	})
}

// ============================================================================
// Data Deletion Tests
// ============================================================================

// TestGDPR_RequestDeletion_Success tests requesting data deletion.
func TestGDPR_RequestDeletion_Success(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)

	userID := generateGDPRUserID()
	userID = createTestUser(t, cluster, tenantID, userID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	deletionReq := DeletionRequest{
		Reason:          "User requested account deletion",
		GracePeriodDays: 7,
	}

	body, err := json.Marshal(deletionReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusAccepted, resp.StatusCode)

	var result DeletionResponse
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.NotEmpty(t, result.ID)
	assert.Equal(t, userID, result.UserID)
	assert.Equal(t, tenantID, result.TenantID)
	assert.Equal(t, "pending", result.Status)
	assert.Equal(t, "User requested account deletion", result.Reason)
	require.NotNil(t, result.GracePeriodEndsAt, "Grace period end should be set")

	// Verify grace period is approximately 7 days from now
	expectedEnd := time.Now().Add(7 * 24 * time.Hour)
	diff := result.GracePeriodEndsAt.Sub(expectedEnd)
	if diff < 0 {
		diff = -diff
	}
	assert.Less(t, diff, 5*time.Minute, "Grace period should be approximately 7 days")
}

// TestGDPR_RequestDeletion_CustomGracePeriod tests deletion with custom grace period.
func TestGDPR_RequestDeletion_CustomGracePeriod(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)
	// Reads and writes run as the tenant's admin.
	sys := cluster
	cluster = cluster.asGDPRCaller(t, tenantID)

	testCases := []struct {
		name            string
		gracePeriodDays int
		wantDays        int
	}{
		{"ZeroDays_DefaultGrace", 0, gdprDefaultGracePeriodDays},
		{"NegativeDays_DefaultGrace", -1, gdprDefaultGracePeriodDays},
		{"OneDay", 1, 1},
		{"FourteenDays", 14, 14},
		{"ThirtyDays", 30, 30},
		{"NinetyDays", gdprMaxGracePeriodDays, gdprMaxGracePeriodDays},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			userID := generateGDPRUserID()
			userID = createTestUser(t, sys, tenantID, userID)

			deletionReq := DeletionRequest{
				Reason:          "Custom grace period test",
				GracePeriodDays: tc.gracePeriodDays,
			}

			body, err := json.Marshal(deletionReq)
			require.NoError(t, err)

			resp, err := cluster.inTenant(t, tenantID).rawPost(
				cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion",
				"application/json",
				bytes.NewReader(body),
			)
			require.NoError(t, err)
			defer resp.Body.Close()

			require.Equal(t, http.StatusAccepted, resp.StatusCode)

			var result DeletionResponse
			err = json.NewDecoder(resp.Body).Decode(&result)
			require.NoError(t, err)

			// A grace period of zero or less takes the default window; no
			// request is erased at once.
			assert.Equal(t, "pending", result.Status)
			assertDeletionRequester(t, result)
			wantDays := tc.wantDays
			require.NotNil(t, result.GracePeriodEndsAt)
			expectedEnd := time.Now().Add(time.Duration(wantDays) * 24 * time.Hour)
			diff := result.GracePeriodEndsAt.Sub(expectedEnd)
			if diff < 0 {
				diff = -diff
			}
			assert.Less(t, diff, 5*time.Minute, "Grace period should match requested days")
		})
	}

	// A grace period above the maximum is refused and records nothing.
	for _, days := range []int{gdprMaxGracePeriodDays + 1, 106752} {
		t.Run("AboveMaximum_"+strconv.Itoa(days), func(t *testing.T) {
			userID := generateGDPRUserID()
			userID = createTestUser(t, sys, tenantID, userID)

			body, err := json.Marshal(DeletionRequest{
				Reason:          "Custom grace period test",
				GracePeriodDays: days,
			})
			require.NoError(t, err)

			resp, err := cluster.inTenant(t, tenantID).rawPost(
				cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion",
				"application/json",
				bytes.NewReader(body),
			)
			require.NoError(t, err)
			defer resp.Body.Close()

			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

			// The user is untouched, and a valid request is still accepted.
			body, err = json.Marshal(DeletionRequest{Reason: "Custom grace period test", GracePeriodDays: 1})
			require.NoError(t, err)
			retry, err := cluster.inTenant(t, tenantID).rawPost(
				cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion",
				"application/json",
				bytes.NewReader(body),
			)
			require.NoError(t, err)
			defer retry.Body.Close()
			assert.Equal(t, http.StatusAccepted, retry.StatusCode)
		})
	}
}

// TestGDPR_CancelDeletion_DuringGracePeriod tests cancelling deletion during grace period.
func TestGDPR_CancelDeletion_DuringGracePeriod(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)

	userID := generateGDPRUserID()
	userID = createTestUser(t, cluster, tenantID, userID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	// Request deletion with long grace period
	deletionReq := DeletionRequest{
		Reason:          "Will be cancelled",
		GracePeriodDays: 30,
	}

	body, err := json.Marshal(deletionReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	var result DeletionResponse
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	deletionID := result.ID
	require.Equal(t, "pending", result.Status)

	// Cancel deletion during grace period
	req, err := http.NewRequest(
		http.MethodDelete,
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion/"+deletionID,
		nil,
	)
	require.NoError(t, err)

	resp, err = cluster.inTenant(t, tenantID).rawDo(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var cancelResult DeletionResponse
	err = json.NewDecoder(resp.Body).Decode(&cancelResult)
	require.NoError(t, err)

	assert.Equal(t, deletionID, cancelResult.ID)
	assert.Equal(t, "cancelled", cancelResult.Status)
	assert.NotNil(t, cancelResult.CancelledAt, "CancelledAt should be set")
}

// TestGDPR_CancelDeletion_RecordsCallerAndRefusesSecondCancel tests that a deletion request is
// not processed on submission, that cancelling it records the authenticated
// caller, and that a request no longer pending cannot be cancelled again.
func TestGDPR_CancelDeletion_RecordsCallerAndRefusesSecondCancel(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)

	userID := generateGDPRUserID()
	userID = createTestUser(t, cluster, tenantID, userID)
	// cluster is now the tenant's admin: its bearer's account is the caller
	// the cancellation must record. The request itself is submitted by
	// another account of the tenant (inTenant).
	cluster = cluster.asGDPRCaller(t, tenantID)
	adminBearer, err := cluster.bearer(context.Background())
	require.NoError(t, err, "tenant admin bearer")
	adminID := bearerAccountID(t, adminBearer)
	require.NotEqual(t, userID, adminID, "the tenant admin is not the target user")

	// Request deletion with a zero grace period (takes the default window)
	deletionReq := DeletionRequest{
		Reason:          "Immediate deletion",
		GracePeriodDays: 0,
	}

	body, err := json.Marshal(deletionReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusAccepted, resp.StatusCode)

	var result DeletionResponse
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	deletionID := result.ID
	require.NotEmpty(t, deletionID)
	require.Equal(t, "pending", result.Status)
	assertDeletionRequester(t, result)
	require.NotEqual(t, result.RequestedBy, adminID,
		"another account of the tenant submits the request, not the tenant admin")

	// Nothing processes the request on submission: for a short while it
	// stays pending, with no processing timestamps.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	deletionURL := cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/deletion/" + deletionID
	for {
		resp, err = cluster.inTenant(t, tenantID).rawGet(deletionURL)
		require.NoError(t, err)

		var statusResult DeletionResponse
		err = json.NewDecoder(resp.Body).Decode(&statusResult)
		resp.Body.Close()
		require.NoError(t, err)

		require.Equal(t, "pending", statusResult.Status, "Deletion should not be processed on submission")
		require.Nil(t, statusResult.StartedAt)
		require.Nil(t, statusResult.CompletedAt)

		if !pause(ctx, 250*time.Millisecond) {
			break
		}
	}

	// Cancel it, naming another canceller in the query: the record names
	// the authenticated caller instead. The DELETE runs as the tenant's
	// admin, the caller of cluster.bearer.
	req, err := http.NewRequest(http.MethodDelete, deletionURL+"?cancelled_by="+userID, nil)
	require.NoError(t, err)

	resp, err = cluster.rawDo(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var cancelResult DeletionResponse
	err = json.NewDecoder(resp.Body).Decode(&cancelResult)
	require.NoError(t, err)

	assert.Equal(t, deletionID, cancelResult.ID)
	assert.Equal(t, "cancelled", cancelResult.Status)
	assert.NotNil(t, cancelResult.CancelledAt)
	assert.Equal(t, adminID, cancelResult.CancelledBy, "Cancellation should record the tenant admin who sent the DELETE")
	assert.NotEqual(t, userID, cancelResult.CancelledBy,
		"Cancellation should not record the canceller named in the query")

	// The stored request records the same canceller.
	resp, err = cluster.rawGet(deletionURL)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var storedResult DeletionResponse
	err = json.NewDecoder(resp.Body).Decode(&storedResult)
	require.NoError(t, err)
	assert.Equal(t, "cancelled", storedResult.Status)
	assert.Equal(t, adminID, storedResult.CancelledBy, "The stored request should record the tenant admin as canceller")

	// The request is no longer pending, so the tenant's admin cannot cancel
	// it again.
	req, err = http.NewRequest(http.MethodDelete, deletionURL, nil)
	require.NoError(t, err)

	resp, err = cluster.rawDo(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusConflict, resp.StatusCode, "Should not be able to cancel a request that is no longer pending")
}

// TestGDPR_RequestDeletion_StaysPendingDuringGracePeriod files a deletion
// request with a zero grace period: the request takes the default window and
// stays pending, so the user and their consent stay in place.
func TestGDPR_RequestDeletion_StaysPendingDuringGracePeriod(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)

	userID := generateGDPRUserID()
	userID = createTestUser(t, cluster, tenantID, userID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	// Create some data for the user
	consent := ConsentRequest{Purpose: "marketing", Version: "1.0"}
	body, err := json.Marshal(consent)
	require.NoError(t, err)
	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	// A deletion request with a zero grace period takes the default window,
	// so it stays pending and the user's data stays in place. Processing
	// after the window is covered by the pkg/iam ProcessDeletion tests. The
	// body names another requester; the record names the authenticated
	// caller instead.
	body, err = json.Marshal(map[string]any{
		"reason":            "Complete deletion test",
		"grace_period_days": 0,
		"requested_by":      userID,
	})
	require.NoError(t, err)

	resp, err = cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusAccepted, resp.StatusCode)

	var result DeletionResponse
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, "pending", result.Status, "Deletion should wait out its grace period")
	require.NotNil(t, result.GracePeriodEndsAt, "Deletion should carry a grace window")
	expectedEnd := time.Now().Add(gdprDefaultGracePeriodDays * 24 * time.Hour)
	assert.WithinDuration(t, expectedEnd, *result.GracePeriodEndsAt, 5*time.Minute)
	assertDeletionRequester(t, result)
	assert.NotEqual(t, userID, result.RequestedBy,
		"Deletion should not record the requester named in the body")

	// The request is still pending when read back
	resp, err = cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/deletion/" + result.ID,
	)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var statusResult DeletionResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&statusResult))
	assert.Equal(t, "pending", statusResult.Status)
	assert.Nil(t, statusResult.StartedAt)
	assert.Nil(t, statusResult.CompletedAt)
	assert.Equal(t, result.RequestedBy, statusResult.RequestedBy)

	// The user still exists while the request is in its grace period
	resp, err = cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID,
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode, "User should exist during the grace period")

	// So does the data recorded for the user
	resp, err = cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/consent/marketing",
	)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "Consent should remain during the grace period")

	var consentResult ConsentResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&consentResult))
	assert.Equal(t, "marketing", consentResult.Purpose)
	assert.Equal(t, "granted", consentResult.Status)
}

// TestGDPR_RequestDeletion_PartialCategoriesStayPending files a deletion of one category
// with a zero grace period: the request takes the default window, records the
// category asked for, and stays pending, so the user and their consents stay
// in place. Processing after the window is covered by the pkg/iam
// ProcessDeletion tests.
func TestGDPR_RequestDeletion_PartialCategoriesStayPending(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)

	userID := generateGDPRUserID()
	userID = createTestUser(t, cluster, tenantID, userID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	// Create consent data
	consent := ConsentRequest{Purpose: "analytics", Version: "1.0"}
	body, err := json.Marshal(consent)
	require.NoError(t, err)
	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	// Request deletion of only the sessions category
	deletionReq := DeletionRequest{
		Reason:           "Partial deletion - sessions only",
		DeleteCategories: []string{"sessions"},
		GracePeriodDays:  0,
	}
	result := requestPendingDeletion(t, cluster, tenantID, userID, deletionReq)
	assert.Equal(t, []string{"sessions"}, result.DeleteCategories)

	// The user's profile and consents stay in place during the grace period
	resp, err = cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID,
	)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode, "User profile should exist during the grace period")

	resp, err = cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/consents",
	)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var consents []ConsentResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&consents))
	assert.NotEmpty(t, consents, "Consents should exist during the grace period")
}

// TestGDPR_RequestDeletion_PreserveCategoriesStayPending files a deletion that preserves
// two categories with a zero grace period: the request takes the default
// window, records the preserved categories, and stays pending, so the user's
// consents stay in place. Processing after the window is covered by the
// pkg/iam ProcessDeletion tests.
func TestGDPR_RequestDeletion_PreserveCategoriesStayPending(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	defer cleanupTestTenant(t, cluster, tenantID)

	userID := generateGDPRUserID()
	userID = createTestUser(t, cluster, tenantID, userID)
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	// Create consent data
	consent := ConsentRequest{Purpose: "data_processing", Version: "1.0"}
	body, err := json.Marshal(consent)
	require.NoError(t, err)
	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	// Request deletion but preserve audit_logs and consents
	deletionReq := DeletionRequest{
		Reason:             "Deletion with preserved audit logs",
		PreserveCategories: []string{"audit_logs", "consents"},
		GracePeriodDays:    0,
	}
	result := requestPendingDeletion(t, cluster, tenantID, userID, deletionReq)
	assert.Equal(t, []string{"audit_logs", "consents"}, result.PreserveCategories)

	resp, err = cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/consents",
	)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var consents []ConsentResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&consents))
	assert.NotEmpty(t, consents, "Consents should exist during the grace period")
}

// requestPendingDeletion files req for the user and checks that the request
// is accepted with the default grace window, names the authenticated caller,
// and reads back as pending with no start or completion time.
func requestPendingDeletion(t *testing.T, cluster *testCluster, tenantID, userID string, req DeletionRequest) DeletionResponse {
	t.Helper()

	body, err := json.Marshal(req)
	require.NoError(t, err)
	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusAccepted, resp.StatusCode)

	var result DeletionResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
	assert.Equal(t, "pending", result.Status, "Deletion should wait out its grace period")
	require.NotNil(t, result.GracePeriodEndsAt, "Deletion should carry a grace window")
	expectedEnd := time.Now().Add(gdprDefaultGracePeriodDays * 24 * time.Hour)
	assert.WithinDuration(t, expectedEnd, *result.GracePeriodEndsAt, 5*time.Minute)
	assertDeletionRequester(t, result)

	statusResp, err := cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/deletion/" + result.ID,
	)
	require.NoError(t, err)
	defer statusResp.Body.Close()
	require.Equal(t, http.StatusOK, statusResp.StatusCode)

	var status DeletionResponse
	require.NoError(t, json.NewDecoder(statusResp.Body).Decode(&status))
	assert.Equal(t, "pending", status.Status)
	assert.Nil(t, status.StartedAt)
	assert.Nil(t, status.CompletedAt)
	return result
}

// ============================================================================
// Legacy Test Compatibility (Original Tests)
// ============================================================================

// TestGDPR_GrantConsent tests granting user consent (legacy compatibility).
func TestGDPR_GrantConsent(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	userID := createTestUser(t, cluster, tenantID, generateGDPRUserID())
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	consent := ConsentRequest{
		Purpose:   "marketing",
		Version:   "1.0",
		IPAddress: "192.0.2.1",
		UserAgent: "Test/1.0",
	}

	body, err := json.Marshal(consent)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	// Handler returns 201 Created for new consent, 200 OK for existing
	assert.True(t, resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated,
		"expected 200 or 201, got %d", resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.NotEmpty(t, result["id"])
	assert.Equal(t, "marketing", result["purpose"])
	assert.Equal(t, "granted", result["status"])
}

// TestGDPR_WithdrawConsent tests withdrawing user consent (legacy compatibility).
func TestGDPR_WithdrawConsent(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	userID := createTestUser(t, cluster, tenantID, generateGDPRUserID())
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	// First grant consent
	consent := ConsentRequest{
		Purpose: "marketing",
		Version: "1.0",
	}

	body, err := json.Marshal(consent)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	resp.Body.Close()
	// Handler returns 201 Created for new consent, 200 OK for existing
	require.True(t, resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated,
		"expected 200 or 201, got %d", resp.StatusCode)

	// Withdraw consent
	req, err := http.NewRequest(
		http.MethodDelete,
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent/marketing",
		nil,
	)
	require.NoError(t, err)

	resp, err = cluster.inTenant(t, tenantID).rawDo(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, "withdrawn", result["status"])
}

// TestGDPR_ListConsents tests listing user consents (legacy compatibility).
func TestGDPR_ListConsents(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	userID := createTestUser(t, cluster, tenantID, generateGDPRUserID())
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	// Grant multiple consents
	purposes := []string{"marketing", "analytics", "functional"}
	for _, purpose := range purposes {
		consent := ConsentRequest{
			Purpose: purpose,
			Version: "1.0",
		}

		body, err := json.Marshal(consent)
		require.NoError(t, err)

		resp, err := cluster.inTenant(t, tenantID).rawPost(
			cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
			"application/json",
			bytes.NewReader(body),
		)
		require.NoError(t, err)
		resp.Body.Close()
	}

	// List consents
	resp, err := cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/consents",
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var consents []map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&consents)
	require.NoError(t, err)

	assert.Len(t, consents, 3)
}

// TestGDPR_RequestDataExport tests requesting a data export (legacy compatibility).
func TestGDPR_RequestDataExport(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	// The tenant's admin requests its own export (ownExportCaller).
	cluster, tenantID, userID := ownExportCaller(t, cluster)

	exportReq := ExportRequest{
		Format: "json",
	}

	body, err := json.Marshal(exportReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/export",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusAccepted, resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.NotEmpty(t, result["id"])
	assert.Equal(t, "pending", result["status"])
	assert.Equal(t, "json", result["format"])
}

// TestGDPR_GetExportStatus tests getting the status of a data export (legacy compatibility).
func TestGDPR_GetExportStatus(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	// The tenant's admin requests its own export (ownExportCaller).
	cluster, tenantID, userID := ownExportCaller(t, cluster)

	// Request export
	exportReq := ExportRequest{
		Format: "json",
	}

	body, err := json.Marshal(exportReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/export",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	require.Equal(t, http.StatusAccepted, resp.StatusCode, "export request should be accepted: %v", result)
	exportID, ok := result["id"].(string)
	require.True(t, ok, "export response should carry a string id: %v", result)

	// Get export status
	resp, err = cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/export/" + exportID,
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, exportID, result["id"])
}

// TestGDPR_RequestDataDeletion tests requesting data deletion (legacy compatibility).
func TestGDPR_RequestDataDeletion(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	// Use a tenant of its own to avoid conflicts with other GDPR tests that
	// may leave deletion state in the shared tenant
	tenantID := generateUniqueTenantID()
	createTestTenant(t, cluster, tenantID)
	defer cleanupTestTenant(t, cluster, tenantID)
	userID := createTestUser(t, cluster, tenantID, generateGDPRUserID())
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	deletionReq := DeletionRequest{
		Reason:          "User requested account deletion",
		GracePeriodDays: 7,
	}

	body, err := json.Marshal(deletionReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusAccepted, resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.NotEmpty(t, result["id"])
	assert.Equal(t, "pending", result["status"])
	assert.NotEmpty(t, result["grace_period_ends_at"])
}

// TestGDPR_CancelDeletion tests cancelling a deletion request (legacy compatibility).
func TestGDPR_CancelDeletion(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	userID := createTestUser(t, cluster, tenantID, generateGDPRUserID())
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	// Request deletion
	deletionReq := DeletionRequest{
		Reason:          "User requested account deletion",
		GracePeriodDays: 7,
	}

	body, err := json.Marshal(deletionReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	deletionID, ok := result["id"].(string)
	require.True(t, ok, "deletion response should carry a string id: %v", result)

	// Cancel deletion
	req, err := http.NewRequest(
		http.MethodDelete,
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion/"+deletionID,
		nil,
	)
	require.NoError(t, err)

	resp, err = cluster.inTenant(t, tenantID).rawDo(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, "cancelled", result["status"])
}

// TestGDPR_SelectiveExport tests requesting a selective data export (legacy compatibility).
func TestGDPR_SelectiveExport(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	// The tenant's admin requests its own export (ownExportCaller).
	cluster, tenantID, userID := ownExportCaller(t, cluster)

	// Request export with specific categories
	exportReq := ExportRequest{
		Format:            "json",
		IncludeCategories: []string{"profile", "consents"},
		ExcludeCategories: []string{"sessions"},
	}

	body, err := json.Marshal(exportReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/export",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusAccepted, resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.NotEmpty(t, result["id"])
}

// TestGDPR_PartialDeletion tests requesting partial data deletion (legacy compatibility).
func TestGDPR_PartialDeletion(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	userID := createTestUser(t, cluster, tenantID, generateGDPRUserID())
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	// Request partial deletion - delete sessions but preserve profile
	deletionReq := DeletionRequest{
		Reason:             "User requested session cleanup",
		DeleteCategories:   []string{"sessions"},
		PreserveCategories: []string{"profile"},
		GracePeriodDays:    0, // takes the default window
	}

	body, err := json.Marshal(deletionReq)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/deletion",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusAccepted, resp.StatusCode)

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.NotEmpty(t, result["id"])
}

// TestGDPR_ConsentHistory tests viewing consent history (legacy compatibility).
func TestGDPR_ConsentHistory(t *testing.T) {
	cluster := setupGDPRCluster(t)
	defer cluster.Close()

	tenantID := sharedGDPRTenantID(t, cluster)
	userID := createTestUser(t, cluster, tenantID, generateGDPRUserID())
	// Reads and writes run as the tenant's admin.
	cluster = cluster.asGDPRCaller(t, tenantID)

	// Grant consent
	consent := ConsentRequest{
		Purpose: "marketing",
		Version: "1.0",
	}

	body, err := json.Marshal(consent)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	resp.Body.Close()

	// Update consent version
	consent.Version = "2.0"
	body, err = json.Marshal(consent)
	require.NoError(t, err)

	resp, err = cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/gdpr/consent",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	resp.Body.Close()

	// Get consent - should show latest version
	resp, err = cluster.inTenant(t, tenantID).rawGet(
		cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/consent/marketing",
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	var result map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, "2.0", result["version"])
}

// TestGDPR_ExportFormats tests that only JSON exports are accepted (#1724).
func TestGDPR_ExportFormats(t *testing.T) {
	sys := setupGDPRCluster(t)
	defer sys.Close()

	formats := []string{"json", "csv", "xml"}

	for _, format := range formats {
		// The format is checked after the caller (go-quicbaas#2945), so every
		// format is the tenant admin's own export (ownExportCaller): a CSV or
		// XML request is then refused for its format alone.
		caller, callerTenant, userID := ownExportCaller(t, sys)

		exportReq := ExportRequest{
			Format: format,
		}

		body, err := json.Marshal(exportReq)
		require.NoError(t, err)

		resp, err := caller.rawPost(
			caller.httpEndpoint+"/api/v1/tenants/"+callerTenant+"/users/"+userID+"/gdpr/export",
			"application/json",
			bytes.NewReader(body),
		)
		require.NoError(t, err)
		defer resp.Body.Close()

		if format != "json" {
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "format %s", format)
			continue
		}
		assert.Equal(t, http.StatusAccepted, resp.StatusCode)

		var result map[string]interface{}
		err = json.NewDecoder(resp.Body).Decode(&result)
		require.NoError(t, err)

		assert.Equal(t, format, result["format"])
	}
}

// ============================================================================
// Helper Functions
// ============================================================================

// setupGDPRCluster returns the fixture system admin's view of a test
// cluster. Every call the GDPR tests make is the system admin's: the tenant
// create and delete as system-tenant calls, the user create and the GDPR
// calls in the tenant the URL names, through the tenant lift
// (pkg/api/rest/tenant_target.go) when that is not the admin's own tenant.
// Most tests create their own tenant; the legacy ones use the cluster's
// default tenant. The base cluster is closed when t ends; closing the view
// is a no-op.
func setupGDPRCluster(t *testing.T) *testCluster {
	t.Helper()
	base := setupTestCluster(t)
	t.Cleanup(base.Close)
	return base.asSystemAdmin()
}

// createTestTenant creates a test tenant for GDPR tests.
func createTestTenant(t *testing.T, cluster *testCluster, tenantID string) {
	t.Helper()

	tenant := map[string]interface{}{
		"id":   tenantID,
		"name": "GDPR Test Tenant " + tenantID,
	}

	body, err := json.Marshal(tenant)
	require.NoError(t, err)

	resp, err := cluster.rawPost(
		helpers.TenantWriteEndpoint(context.Background(), cluster.httpEndpoint)+"/api/v1/tenants",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	// Accept 201 Created or 409 Conflict (if already exists)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusConflict {
		bodyBytes, _ := io.ReadAll(resp.Body)
		t.Fatalf("Failed to create tenant: %d - %s", resp.StatusCode, string(bodyBytes))
	}
}

// sharedGDPRTenantID returns the package's shared GDPR tenant
// (shared_tenant_test.go), created with createTestTenant on first use and
// deleted after m.Run. Every GDPR assertion is about a user the test names
// uniquely (generateGDPRUserID / createTestUser), so the GDPR tests share it.
func sharedGDPRTenantID(t *testing.T, cluster *testCluster) string {
	t.Helper()
	return provisionSharedTenant(t, cluster.httpEndpoint, "gdpr", generateUniqueTenantID).id
}

// ownExportCaller returns the asGDPRCaller view of a fresh tenant, that
// tenant and the account ID of its admin, the caller the view's export
// requests run as. The system admin is refused a tenant's export requests
// (go-quicbaas#2945), so the export tests run as the tenant's own admin and
// export its own account, which needs only the route's users:read; another
// account's export keeps the tenant-admin grant, tenants:delete in the URL
// tenant (owner ruling 361c, TestGDPR_RequestExport_AllFormats). The
// tenant is the test's own so that no other test's pending export makes its
// request a duplicate; asTenantAdmin provisions it and deletes it when t
// ends.
func ownExportCaller(t *testing.T, cluster *testCluster) (*testCluster, string, string) {
	t.Helper()
	tenantID := generateUniqueTenantID()
	view := cluster.asGDPRCaller(t, tenantID)
	return view, tenantID, cluster.tenantAdminAccountID(t, tenantID)
}

// cleanupTestTenant removes a test tenant.
func cleanupTestTenant(t *testing.T, cluster *testCluster, tenantID string) {
	t.Helper()
	if isSharedTenant(tenantID) {
		// TestMain deletes the shared tenant after m.Run.
		return
	}

	req, err := http.NewRequest(
		http.MethodDelete,
		helpers.TenantWriteEndpoint(context.Background(), cluster.httpEndpoint)+"/api/v1/tenants/"+tenantID,
		nil,
	)
	if err != nil {
		return
	}

	resp, err := cluster.rawDo(req)
	if err != nil {
		return
	}
	resp.Body.Close()
}

// createTestUser creates a test user for GDPR tests.
func createTestUser(t *testing.T, cluster *testCluster, tenantID, name string) string {
	t.Helper()

	// The request carries no id: the store mints the user ID (a decimal
	// uint64) and ignores one sent here, so the caller must use the ID
	// returned in the response.
	user := map[string]interface{}{
		"email":    name + "@test.local",
		"username": "gdpr-" + name,
		"name":     "GDPR Test User " + name,
		// A create must name at least one role (#75).
		"roles": fixtureRoles(tenantID),
	}

	body, err := json.Marshal(user)
	require.NoError(t, err)

	resp, err := cluster.inTenant(t, tenantID).rawPost(
		cluster.httpEndpoint+"/api/v1/tenants/"+tenantID+"/users",
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, resp.StatusCode, "create user %s: %s", name, string(bodyBytes))

	var created map[string]interface{}
	require.NoError(t, json.Unmarshal(bodyBytes, &created), "create user response should parse: %s", string(bodyBytes))
	id, ok := created["id"].(string)
	require.True(t, ok, "create user response should carry a string id: %s", string(bodyBytes))
	_, err = strconv.ParseUint(id, 10, 64)
	require.NoError(t, err, "user id %q should be a decimal uint64", id)
	return id
}

// waitForExportCompletion waits for an export to complete and returns the data.
func waitForExportCompletion(t *testing.T, cluster *testCluster, tenantID, userID, exportID string, timeout time.Duration) *UserDataExport {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	for {
		resp, err := cluster.inTenant(t, tenantID).rawGet(
			cluster.httpEndpoint + "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr/export/" + exportID,
		)
		require.NoError(t, err)

		var status ExportResponse
		err = json.NewDecoder(resp.Body).Decode(&status)
		resp.Body.Close()
		require.NoError(t, err)

		if status.Status == "completed" {
			// Download the export data
			if status.DownloadURL != "" {
				// DownloadURL is a relative path, construct full URL
				fullURL := cluster.httpEndpoint + status.DownloadURL
				dataResp, err := cluster.inTenant(t, tenantID).rawGet(fullURL)
				if err != nil {
					t.Fatalf("Failed to download export data: %v", err)
				}
				defer dataResp.Body.Close()

				if dataResp.StatusCode != http.StatusOK {
					body, _ := io.ReadAll(dataResp.Body)
					t.Fatalf("Download returned status %d: %s", dataResp.StatusCode, string(body))
				}

				var exportData UserDataExport
				if err := json.NewDecoder(dataResp.Body).Decode(&exportData); err != nil {
					t.Fatalf("Failed to decode export data: %v", err)
				}
				return &exportData
			}
			// Return minimal export data if download URL not available
			return &UserDataExport{
				ExportMetadata: ExportMetadata{
					ExportID: exportID,
					UserID:   userID,
					TenantID: tenantID,
				},
			}
		}

		if status.Status == "failed" {
			t.Fatalf("Export failed: %s", status.ErrorMessage)
		}

		if !pause(ctx, 250*time.Millisecond) {
			break
		}
	}

	t.Fatalf("Export did not complete within timeout")
	return nil
}
