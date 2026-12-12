package iam

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func TestAuditEvent_Validate(t *testing.T) {
	now := time.Now()

	tests := []struct {
		name    string
		event   *AuditEvent
		wantErr bool
	}{
		{
			name: "valid event",
			event: &AuditEvent{
				ID:        uuid.New().String(),
				TenantID:  "tenant1",
				Timestamp: now,
				EventType: AuditEventAuthentication,
				Category:  AuditCategoryAuthentication,
				Action:    "login",
				Outcome:   AuditOutcomeSuccess,
			},
			wantErr: false,
		},
		{
			name: "missing ID",
			event: &AuditEvent{
				TenantID:  "tenant1",
				Timestamp: now,
				EventType: AuditEventAuthentication,
				Category:  AuditCategoryAuthentication,
				Action:    "login",
				Outcome:   AuditOutcomeSuccess,
			},
			wantErr: true,
		},
		{
			name: "missing tenant ID",
			event: &AuditEvent{
				ID:        uuid.New().String(),
				Timestamp: now,
				EventType: AuditEventAuthentication,
				Category:  AuditCategoryAuthentication,
				Action:    "login",
				Outcome:   AuditOutcomeSuccess,
			},
			wantErr: true,
		},
		{
			name: "missing event type",
			event: &AuditEvent{
				ID:        uuid.New().String(),
				TenantID:  "tenant1",
				Timestamp: now,
				Category:  AuditCategoryAuthentication,
				Action:    "login",
				Outcome:   AuditOutcomeSuccess,
			},
			wantErr: true,
		},
		{
			name: "missing category",
			event: &AuditEvent{
				ID:        uuid.New().String(),
				TenantID:  "tenant1",
				Timestamp: now,
				EventType: AuditEventAuthentication,
				Action:    "login",
				Outcome:   AuditOutcomeSuccess,
			},
			wantErr: true,
		},
		{
			name: "missing action",
			event: &AuditEvent{
				ID:        uuid.New().String(),
				TenantID:  "tenant1",
				Timestamp: now,
				EventType: AuditEventAuthentication,
				Category:  AuditCategoryAuthentication,
				Outcome:   AuditOutcomeSuccess,
			},
			wantErr: true,
		},
		{
			name: "missing outcome",
			event: &AuditEvent{
				ID:        uuid.New().String(),
				TenantID:  "tenant1",
				Timestamp: now,
				EventType: AuditEventAuthentication,
				Category:  AuditCategoryAuthentication,
				Action:    "login",
			},
			wantErr: true,
		},
		{
			name: "missing timestamp",
			event: &AuditEvent{
				ID:        uuid.New().String(),
				TenantID:  "tenant1",
				EventType: AuditEventAuthentication,
				Category:  AuditCategoryAuthentication,
				Action:    "login",
				Outcome:   AuditOutcomeSuccess,
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.event.Validate()
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestAuditFilter_Validate(t *testing.T) {
	now := time.Now()
	later := now.Add(1 * time.Hour)
	earlier := now.Add(-1 * time.Hour)

	tests := []struct {
		name    string
		filter  *AuditFilter
		wantErr bool
	}{
		{
			name: "valid filter",
			filter: &AuditFilter{
				TenantID: "tenant1",
				Limit:    100,
				Offset:   0,
			},
			wantErr: false,
		},
		{
			name: "missing tenant ID",
			filter: &AuditFilter{
				Limit:  100,
				Offset: 0,
			},
			wantErr: true,
		},
		{
			name: "negative limit",
			filter: &AuditFilter{
				TenantID: "tenant1",
				Limit:    -1,
			},
			wantErr: true,
		},
		{
			name: "negative offset",
			filter: &AuditFilter{
				TenantID: "tenant1",
				Offset:   -1,
			},
			wantErr: true,
		},
		{
			name: "end before start",
			filter: &AuditFilter{
				TenantID:  "tenant1",
				StartTime: &later,
				EndTime:   &earlier,
			},
			wantErr: true,
		},
		{
			name: "valid time range",
			filter: &AuditFilter{
				TenantID:  "tenant1",
				StartTime: &earlier,
				EndTime:   &later,
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.filter.Validate()
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestAuditFilter_ApplyDefaults(t *testing.T) {
	tests := []struct {
		name          string
		filter        *AuditFilter
		expectedLimit int
	}{
		{
			name: "zero limit gets default",
			filter: &AuditFilter{
				TenantID: "tenant1",
				Limit:    0,
			},
			expectedLimit: 100,
		},
		{
			name: "custom limit preserved",
			filter: &AuditFilter{
				TenantID: "tenant1",
				Limit:    50,
			},
			expectedLimit: 50,
		},
		{
			name: "limit over max capped",
			filter: &AuditFilter{
				TenantID: "tenant1",
				Limit:    2000,
			},
			expectedLimit: 1000,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.filter.ApplyDefaults()
			assert.Equal(t, tt.expectedLimit, tt.filter.Limit)
		})
	}
}

// Helper function to create time pointers
func timePtr(t time.Time) *time.Time {
	return &t
}

// =============================================================================
// Tests for audit_types.go - AuditPolicy.ApplyDefaults and AuditPolicy.Validate
// =============================================================================

func TestAuditPolicy_ApplyDefaults(t *testing.T) {
	tests := []struct {
		name                    string
		policy                  *AuditPolicy
		expectedRetentionDays   int
		expectedLogAuthEvents   bool
		expectedLogAdminEvents  bool
		expectedLogPolicyChecks bool
	}{
		{
			name:                    "zero retention gets default",
			policy:                  &AuditPolicy{Enabled: true},
			expectedRetentionDays:   90,
			expectedLogAuthEvents:   true,
			expectedLogAdminEvents:  true,
			expectedLogPolicyChecks: true,
		},
		{
			name:                    "custom retention preserved",
			policy:                  &AuditPolicy{Enabled: true, RetentionDays: 30},
			expectedRetentionDays:   30,
			expectedLogAuthEvents:   true,
			expectedLogAdminEvents:  true,
			expectedLogPolicyChecks: true,
		},
		{
			name: "explicit settings preserved",
			policy: &AuditPolicy{
				Enabled:         true,
				RetentionDays:   60,
				LogAuthEvents:   true,
				LogAdminEvents:  false,
				LogPolicyChecks: false,
			},
			expectedRetentionDays:   60,
			expectedLogAuthEvents:   true,
			expectedLogAdminEvents:  false,
			expectedLogPolicyChecks: false,
		},
		{
			name: "one explicit setting preserves all",
			policy: &AuditPolicy{
				Enabled:        true,
				LogAdminEvents: true,
			},
			expectedRetentionDays:   90,
			expectedLogAuthEvents:   false,
			expectedLogAdminEvents:  true,
			expectedLogPolicyChecks: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.policy.ApplyDefaults()
			assert.Equal(t, tt.expectedRetentionDays, tt.policy.RetentionDays)
			assert.Equal(t, tt.expectedLogAuthEvents, tt.policy.LogAuthEvents)
			assert.Equal(t, tt.expectedLogAdminEvents, tt.policy.LogAdminEvents)
			assert.Equal(t, tt.expectedLogPolicyChecks, tt.policy.LogPolicyChecks)
		})
	}
}

func TestAuditPolicy_Validate(t *testing.T) {
	tests := []struct {
		name    string
		policy  *AuditPolicy
		wantErr bool
	}{
		{
			name:    "valid policy",
			policy:  &AuditPolicy{Enabled: true, RetentionDays: 90},
			wantErr: false,
		},
		{
			name:    "negative retention days",
			policy:  &AuditPolicy{Enabled: true, RetentionDays: -1},
			wantErr: true,
		},
		{
			name:    "retention days over 10 years",
			policy:  &AuditPolicy{Enabled: true, RetentionDays: 3651},
			wantErr: true,
		},
		{
			name:    "retention at max boundary",
			policy:  &AuditPolicy{Enabled: true, RetentionDays: 3650},
			wantErr: false,
		},
		{
			name:    "zero retention is valid",
			policy:  &AuditPolicy{Enabled: true, RetentionDays: 0},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.policy.Validate()
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// =============================================================================
// Tests for oidc_app.go - ValidateClientCredentials
// =============================================================================

func TestAppManager_ValidateClientCredentials(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	// Register an app
	opts := RegisterAppOptions{
		Name:         "Test App",
		RedirectURIs: []string{"https://app.example.com/callback"},
	}

	registered, err := manager.RegisterApp(ctx, "tenant-1", opts)
	require.NoError(t, err)

	tests := []struct {
		name         string
		clientID     string
		clientSecret string
		wantValid    bool
		wantErr      bool
	}{
		{
			name:         "valid credentials",
			clientID:     registered.ClientID,
			clientSecret: registered.ClientSecret,
			wantValid:    true,
			wantErr:      false,
		},
		{
			name:         "invalid secret",
			clientID:     registered.ClientID,
			clientSecret: "wrong-secret",
			wantValid:    false,
			wantErr:      true,
		},
		{
			name:         "invalid client ID",
			clientID:     "nonexistent",
			clientSecret: registered.ClientSecret,
			wantValid:    false,
			wantErr:      true,
		},
		{
			name:         "empty credentials",
			clientID:     "",
			clientSecret: "",
			wantValid:    false,
			wantErr:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			valid, err := manager.ValidateClientCredentials(ctx, tt.clientID, tt.clientSecret)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tt.wantValid, valid)
		})
	}
}

// =============================================================================
// Tests for oidc_app.go - validateRedirectURI
// =============================================================================

func TestValidateRedirectURI(t *testing.T) {
	tests := []struct {
		name    string
		uri     string
		wantErr bool
	}{
		{
			name:    "valid https URI",
			uri:     "https://app.example.com/callback",
			wantErr: false,
		},
		{
			name:    "valid http localhost",
			uri:     "http://localhost/callback",
			wantErr: false,
		},
		{
			name:    "valid http 127.0.0.1",
			uri:     "http://127.0.0.1/callback",
			wantErr: false,
		},
		{
			name:    "valid http ::1",
			uri:     "http://[::1]/callback",
			wantErr: false,
		},
		{
			name:    "empty URI",
			uri:     "",
			wantErr: true,
		},
		{
			name:    "no scheme",
			uri:     "app.example.com/callback",
			wantErr: true,
		},
		{
			name:    "http non-localhost",
			uri:     "http://example.com/callback",
			wantErr: true,
		},
		{
			name:    "ftp scheme",
			uri:     "ftp://example.com/callback",
			wantErr: true,
		},
		{
			name:    "invalid URI format",
			uri:     "://invalid",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateRedirectURI(tt.uri)
			if tt.wantErr {
				// Every refusal is the one request-class type, so a
				// transport can answer it as the caller's mistake.
				var uriErr *InvalidRedirectURIError
				require.ErrorAs(t, err, &uriErr)
				assert.Equal(t, tt.uri, uriErr.URI)
				assert.NotEmpty(t, uriErr.Reason)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestValidateRedirectURI_Fragment pins draft-ietf-oauth-v2-1 §2.3: a
// redirect URI must not contain a fragment component, not even an empty one.
func TestValidateRedirectURI_Fragment(t *testing.T) {
	for _, uri := range []string{"https://a.example/cb#x", "https://a.example/cb#"} {
		t.Run(uri, func(t *testing.T) {
			err := validateRedirectURI(uri)
			var uriErr *InvalidRedirectURIError
			require.ErrorAs(t, err, &uriErr)
			assert.Equal(t, uri, uriErr.URI)
			assert.Equal(t, "redirect URI must not contain a fragment", uriErr.Reason)
			var fragErr *RedirectURIFragmentError
			require.ErrorAs(t, err, &fragErr)
			assert.Equal(t, uri, fragErr.URI)
		})
	}

	t.Run("no fragment accepted", func(t *testing.T) {
		assert.NoError(t, validateRedirectURI("https://a.example/cb"))
	})
}

// TestInvalidRedirectURIError_FoundThroughWrapping pins go-quicbaas#1463: the
// refusal keeps its type through any wrapping a caller adds, and the parse
// failure keeps its cause.
func TestInvalidRedirectURIError_FoundThroughWrapping(t *testing.T) {
	t.Run("wrapped refusal", func(t *testing.T) {
		err := validateRedirectURIs([]string{"https://ok.example/cb", "ftp://a.example/cb"})
		wrapped := &IAMContextError{Message: "failed to update app", Cause: err}

		var uriErr *InvalidRedirectURIError
		require.ErrorAs(t, wrapped, &uriErr)
		assert.Equal(t, "ftp://a.example/cb", uriErr.URI)
		assert.Equal(t, "URI scheme must be HTTPS (or HTTP for localhost)", uriErr.Reason)
		assert.Contains(t, wrapped.Error(), uriErr.Reason)
	})

	t.Run("parse failure keeps its cause", func(t *testing.T) {
		err := validateRedirectURI("://invalid")
		var uriErr *InvalidRedirectURIError
		require.ErrorAs(t, err, &uriErr)
		assert.Equal(t, "invalid URI format", uriErr.Reason)
		require.Error(t, uriErr.Unwrap())
	})

	t.Run("empty list", func(t *testing.T) {
		err := validateRedirectURIs(nil)
		var uriErr *InvalidRedirectURIError
		require.ErrorAs(t, err, &uriErr)
		assert.Equal(t, "at least one redirect URI is required", uriErr.Reason)
		assert.Equal(t, "at least one redirect URI is required", err.Error())
		assert.NoError(t, uriErr.Unwrap())
	})
}

// =============================================================================
// Tests for oidc_app.go - UpdateApp with edge cases
// =============================================================================

func TestAppManager_UpdateApp_EdgeCases(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	// Register an app first
	opts := RegisterAppOptions{
		Name:           "Test App",
		RedirectURIs:   []string{"https://app.example.com/callback"},
		ResourcePrefix: "app://",
	}

	registered, err := manager.RegisterApp(ctx, "tenant-1", opts)
	require.NoError(t, err)

	t.Run("update nonexistent app", func(t *testing.T) {
		newName := "Updated"
		_, err := manager.UpdateApp(ctx, "nonexistent", UpdateAppOptions{Name: &newName})
		assert.Error(t, err)
	})

	t.Run("update with empty redirect URIs", func(t *testing.T) {
		emptyURIs := []string{}
		_, err := manager.UpdateApp(ctx, registered.ClientID, UpdateAppOptions{RedirectURIs: &emptyURIs})
		assert.Error(t, err)
	})

	t.Run("update with all optional fields", func(t *testing.T) {
		newName := "Updated App"
		newURIs := []string{"https://new.example.com/callback"}
		newPrefix := "newapp://"
		newGrantTypes := []string{GrantTypeAuthorizationCode, GrantTypeClientCredentials}
		newResponseTypes := []string{ResponseTypeCode}

		updated, err := manager.UpdateApp(ctx, registered.ClientID, UpdateAppOptions{
			Name:           &newName,
			RedirectURIs:   &newURIs,
			ResourcePrefix: &newPrefix,
			GrantTypes:     &newGrantTypes,
			ResponseTypes:  &newResponseTypes,
		})
		require.NoError(t, err)
		assert.Equal(t, newName, updated.Name)
		assert.Equal(t, newURIs, updated.RedirectURIs)
		assert.Equal(t, newPrefix, updated.ResourcePrefix)
		assert.Equal(t, newGrantTypes, updated.GrantTypes)
		assert.Equal(t, newResponseTypes, updated.ResponseTypes)
	})
}

// TestAppManager_UpdateApp_ValidatesRedirectURIs pins draft-ietf-oauth-v2-1
// §2.3 on the update path: a redirect URI that registration refuses is
// refused by an update with the same error, and the app is left unchanged.
func TestAppManager_UpdateApp_ValidatesRedirectURIs(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	originalURIs := []string{"https://app.example.com/callback"}
	registered, err := manager.RegisterApp(ctx, "tenant-1", RegisterAppOptions{
		Name:         "Test App",
		RedirectURIs: originalURIs,
	})
	require.NoError(t, err)

	tests := []struct {
		name string
		uri  string
	}{
		{name: "fragment", uri: "https://app.example.com/callback#frag"},
		{name: "empty fragment", uri: "https://app.example.com/callback#"},
		{name: "bad scheme", uri: "ftp://app.example.com/callback"},
		{name: "http on a public host", uri: "http://app.example.com/callback"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, regErr := manager.RegisterApp(ctx, "tenant-1", RegisterAppOptions{
				Name:         "Refused App",
				RedirectURIs: []string{tt.uri},
			})
			require.Error(t, regErr)

			newName := "Renamed"
			newURIs := []string{"https://app.example.com/other", tt.uri}
			_, err := manager.UpdateApp(ctx, registered.ClientID, UpdateAppOptions{
				Name:         &newName,
				RedirectURIs: &newURIs,
			})
			require.Error(t, err)
			assert.IsType(t, regErr, err)
			assert.Equal(t, regErr.Error(), err.Error())

			stored, getErr := manager.GetApp(ctx, registered.ClientID)
			require.NoError(t, getErr)
			assert.Equal(t, "Test App", stored.Name)
			assert.Equal(t, originalURIs, stored.RedirectURIs)
		})
	}

	t.Run("fragment error is typed", func(t *testing.T) {
		badURIs := []string{"https://app.example.com/callback#frag"}
		_, err := manager.UpdateApp(ctx, registered.ClientID, UpdateAppOptions{RedirectURIs: &badURIs})
		var uriErr *InvalidRedirectURIError
		require.ErrorAs(t, err, &uriErr)
		assert.Equal(t, badURIs[0], uriErr.URI)
		var fragErr *RedirectURIFragmentError
		require.ErrorAs(t, err, &fragErr)
		assert.Equal(t, badURIs[0], fragErr.URI)
	})

	t.Run("valid redirect URIs are stored", func(t *testing.T) {
		newURIs := []string{"https://app.example.com/new", "http://127.0.0.1:8080/cb"}
		updated, err := manager.UpdateApp(ctx, registered.ClientID, UpdateAppOptions{RedirectURIs: &newURIs})
		require.NoError(t, err)
		assert.Equal(t, newURIs, updated.RedirectURIs)
	})
}

// =============================================================================
// Tests for oidc_app.go - DeleteApp with edge cases
// =============================================================================

func TestAppManager_DeleteApp_EdgeCases(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	t.Run("delete nonexistent app", func(t *testing.T) {
		err := manager.DeleteApp(ctx, "nonexistent")
		assert.Error(t, err)
	})

	t.Run("delete twice", func(t *testing.T) {
		// Register an app
		opts := RegisterAppOptions{
			Name:         "Test App",
			RedirectURIs: []string{"https://app.example.com/callback"},
		}

		registered, err := manager.RegisterApp(ctx, "tenant-1", opts)
		require.NoError(t, err)

		// First delete should succeed
		err = manager.DeleteApp(ctx, registered.ClientID)
		require.NoError(t, err)

		// Second delete should fail
		err = manager.DeleteApp(ctx, registered.ClientID)
		assert.Error(t, err)
	})
}

// =============================================================================
// Tests for oidc_app.go - RotateSecret edge cases
// =============================================================================

func TestAppManager_RotateSecret_EdgeCases(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	t.Run("rotate nonexistent app", func(t *testing.T) {
		_, err := manager.RotateSecret(ctx, "nonexistent")
		assert.Error(t, err)
	})

	t.Run("rotate multiple times", func(t *testing.T) {
		// Register an app
		opts := RegisterAppOptions{
			Name:         "Test App",
			RedirectURIs: []string{"https://app.example.com/callback"},
		}

		registered, err := manager.RegisterApp(ctx, "tenant-1", opts)
		require.NoError(t, err)

		// Rotate multiple times and verify each gives a new secret
		secrets := make(map[string]bool)
		secrets[registered.ClientSecret] = true

		for i := 0; i < 3; i++ {
			rotated, err := manager.RotateSecret(ctx, registered.ClientID)
			require.NoError(t, err)
			assert.False(t, secrets[rotated.ClientSecret], "secret should be unique")
			secrets[rotated.ClientSecret] = true
		}
	})
}

// =============================================================================
// Tests for gdpr.go - generateID
// =============================================================================

func TestGenerateID(t *testing.T) {
	t.Run("generates valid hex ID", func(t *testing.T) {
		id, err := generateID()
		require.NoError(t, err)
		assert.NotEmpty(t, id)
		assert.Len(t, id, 32) // 16 bytes = 32 hex chars
	})

	t.Run("generates unique IDs", func(t *testing.T) {
		ids := make(map[string]bool)
		for i := 0; i < 100; i++ {
			id, err := generateID()
			require.NoError(t, err)
			assert.False(t, ids[id], "ID should be unique")
			ids[id] = true
		}
	})
}

// =============================================================================
// Tests for gdpr.go - GrantConsent edge cases
// =============================================================================

func TestGDPRManager_GrantConsent_EdgeCases(t *testing.T) {
	deps := createCoverageTestGDPRDeps()
	manager, err := NewGDPRManager(deps)
	require.NoError(t, err)

	ctx := context.Background()

	t.Run("invalid consent purpose", func(t *testing.T) {
		_, err := manager.GrantConsent(ctx, "tenant-1", 10001, ConsentPurpose("invalid"), "v1", nil, "", "")
		assert.Error(t, err)
	})

	t.Run("update existing consent", func(t *testing.T) {
		// Grant initial consent
		consent1, err := manager.GrantConsent(ctx, "tenant-1", 10001, ConsentPurposeMarketing, "v1", nil, "192.0.2.1", "Mozilla/5.0")
		require.NoError(t, err)

		// Grant consent again with new version (should update)
		consent2, err := manager.GrantConsent(ctx, "tenant-1", 10001, ConsentPurposeMarketing, "v2", nil, "192.0.2.2", "Chrome/100")
		require.NoError(t, err)

		// Should be the same consent record updated
		assert.Equal(t, consent1.ID, consent2.ID)
		assert.Equal(t, "v2", consent2.Version)
	})

	t.Run("consent with expiration", func(t *testing.T) {
		expiresAt := time.Now().Add(24 * time.Hour)
		consent, err := manager.GrantConsent(ctx, "tenant-1", 10002, ConsentPurposeAnalytics, "v1", &expiresAt, "", "")
		require.NoError(t, err)
		assert.NotNil(t, consent.ExpiresAt)
	})
}

// =============================================================================
// Tests for gdpr.go - ProcessDeletion edge cases
// =============================================================================

func TestGDPRManager_ProcessDeletion_EdgeCases(t *testing.T) {
	deps := createCoverageTestGDPRDeps()
	manager, err := NewGDPRManager(deps)
	require.NoError(t, err)

	ctx := context.Background()

	t.Run("process nonexistent deletion", func(t *testing.T) {
		_, err := manager.ProcessDeletion(ctx, "nonexistent")
		assert.Error(t, err)
	})

	t.Run("process deletion not in pending status", func(t *testing.T) {
		// Create a user first
		user := &User{
			ID:       33,
			TenantID: "tenant-1",
			Email:    "delete@example.com",
			Name:     "Delete User",
			Created:  time.Now(),
			Updated:  time.Now(),
		}
		err := deps.UserStorage.CreateUser(ctx, user)
		require.NoError(t, err)

		// Request deletion
		request, err := manager.RequestDeletion(ctx, "tenant-1", user.ID, 30040, "Test", nil, nil, 1)
		require.NoError(t, err)

		// Set grace period to past time so we can process
		pastTime := time.Now().Add(-1 * time.Hour)
		request.GracePeriodEndsAt = &pastTime
		err = deps.DeletionStorage.UpdateDeletionRequest(ctx, request)
		require.NoError(t, err)

		// Process to completion
		summary, err := manager.ProcessDeletion(ctx, request.ID)
		require.NoError(t, err)
		assert.NotNil(t, summary)

		// Try to process again (should fail - not in pending status)
		_, err = manager.ProcessDeletion(ctx, request.ID)
		assert.Error(t, err)
	})

	t.Run("process deletion during grace period", func(t *testing.T) {
		// Create a user
		user := &User{
			ID:       32,
			TenantID: "tenant-1",
			Email:    "grace@example.com",
			Name:     "Grace User",
			Created:  time.Now(),
			Updated:  time.Now(),
		}
		err := deps.UserStorage.CreateUser(ctx, user)
		require.NoError(t, err)

		// Request deletion with 30 day grace period
		request, err := manager.RequestDeletion(ctx, "tenant-1", user.ID, 30040, "Test", nil, nil, 30)
		require.NoError(t, err)

		// Try to process immediately (should fail due to grace period)
		_, err = manager.ProcessDeletion(ctx, request.ID)
		assert.ErrorIs(t, err, ErrGracePeriodActive)
	})
}

// =============================================================================
// Tests for admin.go - DeleteAssignment edge cases
// =============================================================================

func TestAdminManager_DeleteAssignment_CoverageEdgeCases(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	manager, _ := createTestAdminManager(t)

	t.Run("delete empty ID", func(t *testing.T) {
		err := manager.DeleteAssignment(ctx, "")
		assert.Error(t, err)
	})

	t.Run("delete nonexistent assignment", func(t *testing.T) {
		err := manager.DeleteAssignment(ctx, "nonexistent")
		assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)
	})

	t.Run("delete existing assignment", func(t *testing.T) {
		// Create an assignment first
		opts := CreateAdminAssignmentOptions{
			UserID:    1,
			AdminRole: AdminRoleUserAdmin,
			GrantedBy: "admin",
		}
		assignment, err := manager.CreateAssignment(ctx, opts)
		require.NoError(t, err)

		// Delete it
		err = manager.DeleteAssignment(ctx, assignment.ID)
		require.NoError(t, err)

		// Verify it's deleted
		_, err = manager.GetAssignment(ctx, assignment.ID)
		assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)
	})
}

// =============================================================================
// Tests for admin.go - EndImpersonation edge cases
// =============================================================================

func TestAdminManager_EndImpersonation_CoverageEdgeCases(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	manager, _ := createTestAdminManager(t)

	t.Run("end empty session ID", func(t *testing.T) {
		err := manager.EndImpersonation(ctx, "")
		assert.Error(t, err)
	})

	t.Run("end nonexistent session", func(t *testing.T) {
		err := manager.EndImpersonation(ctx, "nonexistent")
		assert.ErrorIs(t, err, ErrImpersonationSessionNotFound)
	})

	t.Run("end already ended session", func(t *testing.T) {
		// Create an assignment with impersonation permission, explicitly
		// scoped to the target tenant — empty TenantIDs no longer matches
		// a tenant-scoped impersonation check (#357).
		assignmentOpts := CreateAdminAssignmentOptions{
			UserID:      30041,
			AdminRole:   AdminRoleSuperAdmin,
			TenantIDs:   []string{"tenant-1"},
			GrantedBy:   "system",
			Permissions: []AdminPermission{PermUserImpersonate},
		}
		_, err := manager.CreateAssignment(ctx, assignmentOpts)
		require.NoError(t, err)

		// Start impersonation
		session, err := manager.StartImpersonation(ctxWithActor(30041), &StartImpersonationOptions{
			TargetUserID: 40005,
			TenantID:     "tenant-1",
			Reason:       "Testing",
			Duration:     time.Hour,
		})
		require.NoError(t, err)

		// End it once
		err = manager.EndImpersonation(ctx, session.ID)
		require.NoError(t, err)

		// Try to end again
		err = manager.EndImpersonation(ctx, session.ID)
		assert.Error(t, err)
	})
}

// =============================================================================
// Helper functions
// =============================================================================

// createCoverageTestGDPRDeps creates test dependencies for GDPRManager (coverage tests)
func createCoverageTestGDPRDeps() GDPRManagerDependencies {
	return GDPRManagerDependencies{
		ConsentStorage:    NewMemoryConsentStorage(),
		DataExportStorage: NewMemoryDataExportStorage(),
		DeletionStorage:   NewMemoryDeletionStorage(),
		UserStorage:       NewMemoryStorage(), // MemoryStorage implements UserStorage
	}
}

func newStoredAuditEvent(tenantID string, ts time.Time, mutate func(*AuditEvent)) *AuditEvent {
	e := &AuditEvent{
		ID:        uuid.New().String(),
		TenantID:  tenantID,
		Timestamp: ts,
		EventType: AuditEventAuthentication,
		Category:  AuditCategoryAuthentication,
		Action:    "login",
		Outcome:   AuditOutcomeSuccess,
	}
	if mutate != nil {
		mutate(e)
	}
	return e
}

func TestMemoryAuditStorage_SaveAndGet(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryAuditStorage()
	e := newStoredAuditEvent("t1", time.Now(), nil)

	require.NoError(t, s.SaveEvent(ctx, e))
	assert.ErrorIs(t, s.SaveEvent(ctx, e), ErrAuditEventExists, "an existing record is never overwritten")
	assert.Error(t, s.SaveEvent(ctx, &AuditEvent{TenantID: "t1"}), "an invalid event is refused")

	got, err := s.GetEvent(ctx, "t1", e.ID)
	require.NoError(t, err)
	assert.Same(t, e, got)

	_, err = s.GetEvent(ctx, "t2", e.ID)
	assert.ErrorIs(t, err, ErrAuditEventNotFound, "another tenant cannot read the event")
	_, err = s.GetEvent(ctx, "t1", "missing")
	assert.ErrorIs(t, err, ErrAuditEventNotFound)
}

func TestMemoryAuditStorage_EvictsOldestPastTenantLimit(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryAuditStorage(WithMaxEventsPerTenant(2))
	now := time.Now()
	first := newStoredAuditEvent("t1", now, nil)
	second := newStoredAuditEvent("t1", now.Add(time.Second), nil)
	third := newStoredAuditEvent("t1", now.Add(2*time.Second), nil)
	for _, e := range []*AuditEvent{first, second, third} {
		require.NoError(t, s.SaveEvent(ctx, e))
	}

	_, err := s.GetEvent(ctx, "t1", first.ID)
	assert.ErrorIs(t, err, ErrAuditEventNotFound)
	events, total, err := s.QueryEvents(ctx, &AuditFilter{TenantID: "t1", Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	assert.Equal(t, []*AuditEvent{third, second}, events, "newest first")
}

func TestMemoryAuditStorage_QueryEventsFiltersAndPages(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryAuditStorage()
	now := time.Now()
	login := newStoredAuditEvent("t1", now.Add(-3*time.Minute), func(e *AuditEvent) {
		e.Actor = &AuditActor{UserID: "u1"}
		e.Resource = &AuditResource{Type: "user", ID: "r1"}
	})
	denied := newStoredAuditEvent("t1", now.Add(-2*time.Minute), func(e *AuditEvent) {
		e.EventType = AuditEventAuthorization
		e.Category = AuditCategoryAuthorization
		e.Outcome = AuditOutcomeDenied
	})
	recent := newStoredAuditEvent("t1", now.Add(-time.Minute), nil)
	other := newStoredAuditEvent("t2", now, nil)
	for _, e := range []*AuditEvent{login, denied, recent, other} {
		require.NoError(t, s.SaveEvent(ctx, e))
	}

	start := now.Add(-150 * time.Second)
	end := now.Add(-90 * time.Second)
	cases := []struct {
		name   string
		filter AuditFilter
		want   []*AuditEvent
	}{
		{"tenant only", AuditFilter{TenantID: "t1", Limit: 10}, []*AuditEvent{recent, denied, login}},
		{"time window", AuditFilter{TenantID: "t1", Limit: 10, StartTime: &start, EndTime: &end}, []*AuditEvent{denied}},
		{"event type", AuditFilter{TenantID: "t1", Limit: 10, EventTypes: []AuditEventType{AuditEventAuthorization}}, []*AuditEvent{denied}},
		{"category", AuditFilter{TenantID: "t1", Limit: 10, Categories: []AuditCategory{AuditCategoryAuthorization}}, []*AuditEvent{denied}},
		{"outcome", AuditFilter{TenantID: "t1", Limit: 10, Outcomes: []AuditOutcome{AuditOutcomeDenied}}, []*AuditEvent{denied}},
		{"actor", AuditFilter{TenantID: "t1", Limit: 10, ActorID: "u1"}, []*AuditEvent{login}},
		{"resource", AuditFilter{TenantID: "t1", Limit: 10, ResourceID: "r1"}, []*AuditEvent{login}},
		{"page", AuditFilter{TenantID: "t1", Limit: 1, Offset: 1}, []*AuditEvent{denied}},
		{"offset past end", AuditFilter{TenantID: "t1", Limit: 10, Offset: 9}, []*AuditEvent{}},
		{"unknown tenant", AuditFilter{TenantID: "t9", Limit: 10}, []*AuditEvent{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := s.QueryEvents(ctx, &tc.filter)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	_, _, err := s.QueryEvents(ctx, &AuditFilter{Limit: 10})
	assert.Error(t, err, "a filter without a tenant is refused")
}

func TestMemoryAuditStorage_DeleteEventsBeforeAndClose(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryAuditStorage()
	now := time.Now()
	old := newStoredAuditEvent("t1", now.Add(-time.Hour), nil)
	fresh := newStoredAuditEvent("t1", now, nil)
	require.NoError(t, s.SaveEvent(ctx, old))
	require.NoError(t, s.SaveEvent(ctx, fresh))

	n, err := s.DeleteEventsBefore(ctx, "t1", now.Add(-time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	_, err = s.GetEvent(ctx, "t1", old.ID)
	assert.ErrorIs(t, err, ErrAuditEventNotFound)
	_, err = s.GetEvent(ctx, "t1", fresh.ID)
	assert.NoError(t, err)

	n, err = s.DeleteEventsBefore(ctx, "t9", now)
	require.NoError(t, err)
	assert.Zero(t, n)

	require.NoError(t, s.Close())
}
