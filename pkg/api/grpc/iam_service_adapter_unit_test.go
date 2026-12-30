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

package grpc

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"errors"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/iamtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// MFAServiceAdapter Tests
// =============================================================================

func TestNewMFAServiceAdapter(t *testing.T) {
	t.Parallel()

	t.Run("nil input returns nil", func(t *testing.T) {
		adapter := NewMFAServiceAdapter(nil)
		assert.Nil(t, adapter)
	})

	t.Run("non-MFAService input returns nil", func(t *testing.T) {
		// Pass something that doesn't implement MFAService
		adapter := NewMFAServiceAdapter("not a service")
		assert.Nil(t, adapter)
	})

	t.Run("valid MFAService returns adapter", func(t *testing.T) {
		mockSvc := &adapterMockMFAService{}
		adapter := NewMFAServiceAdapter(mockSvc)
		assert.NotNil(t, adapter)
	})
}

// adapterMockMFAService implements MFAService for adapter testing
type adapterMockMFAService struct {
	beginEnrollmentFunc     func(ctx context.Context, userID uint64, tenantID string, method iam.MFAMethod) (*iam.MFAEnrollResponse, error)
	completeEnrollmentFunc  func(ctx context.Context, enrollmentID, code string) error
	cancelEnrollmentFunc    func(ctx context.Context, enrollmentID string) error
	beginChallengeFunc      func(ctx context.Context, userID uint64, tenantID, sessionToken string) (*iam.MFAChallenge, error)
	verifyChallengeFunc     func(ctx context.Context, challengeID, code string) (*iam.MFAVerifyResponse, error)
	verifyCodeFunc          func(ctx context.Context, userID uint64, tenantID, code string) error
	getMFAStatusFunc        func(ctx context.Context, userID uint64, tenantID string) (*iam.MFAStatus, error)
	disableMFAFunc          func(ctx context.Context, userID uint64, tenantID string) error
	generateBackupCodesFunc func(ctx context.Context, userID uint64, tenantID string) ([]string, error)
	verifyBackupCodeFunc    func(ctx context.Context, userID uint64, tenantID, code string) error
	getBackupCodeStatusFunc func(ctx context.Context, userID uint64, tenantID string) (*iam.BackupCodeStatus, error)
}

func (m *adapterMockMFAService) BeginEnrollment(ctx context.Context, userID uint64, tenantID string, method iam.MFAMethod) (*iam.MFAEnrollResponse, error) {
	if m.beginEnrollmentFunc != nil {
		return m.beginEnrollmentFunc(ctx, userID, tenantID, method)
	}
	return &iam.MFAEnrollResponse{EnrollmentID: "enroll-123"}, nil
}

func (m *adapterMockMFAService) CompleteEnrollment(ctx context.Context, _ uint64, _, enrollmentID, code string) error {
	if m.completeEnrollmentFunc != nil {
		return m.completeEnrollmentFunc(ctx, enrollmentID, code)
	}
	return nil
}

func (m *adapterMockMFAService) CancelEnrollment(ctx context.Context, _ uint64, _, enrollmentID string) error {
	if m.cancelEnrollmentFunc != nil {
		return m.cancelEnrollmentFunc(ctx, enrollmentID)
	}
	return nil
}

func (m *adapterMockMFAService) BeginChallenge(ctx context.Context, userID uint64, tenantID, sessionToken string) (*iam.MFAChallenge, error) {
	if m.beginChallengeFunc != nil {
		return m.beginChallengeFunc(ctx, userID, tenantID, sessionToken)
	}
	return &iam.MFAChallenge{ID: "challenge-123"}, nil
}

func (m *adapterMockMFAService) VerifyChallenge(ctx context.Context, _ uint64, _, challengeID, code string) (*iam.MFAVerifyResponse, error) {
	if m.verifyChallengeFunc != nil {
		return m.verifyChallengeFunc(ctx, challengeID, code)
	}
	return &iam.MFAVerifyResponse{Success: true}, nil
}

func (m *adapterMockMFAService) VerifyCode(ctx context.Context, userID uint64, tenantID, code string) error {
	if m.verifyCodeFunc != nil {
		return m.verifyCodeFunc(ctx, userID, tenantID, code)
	}
	return nil
}

func (m *adapterMockMFAService) GetMFAStatus(ctx context.Context, userID uint64, tenantID string) (*iam.MFAStatus, error) {
	if m.getMFAStatusFunc != nil {
		return m.getMFAStatusFunc(ctx, userID, tenantID)
	}
	return &iam.MFAStatus{Enabled: true}, nil
}

func (m *adapterMockMFAService) DisableMFA(ctx context.Context, userID uint64, tenantID string) error {
	if m.disableMFAFunc != nil {
		return m.disableMFAFunc(ctx, userID, tenantID)
	}
	return nil
}

func (m *adapterMockMFAService) GenerateBackupCodes(ctx context.Context, userID uint64, tenantID string) ([]string, error) {
	if m.generateBackupCodesFunc != nil {
		return m.generateBackupCodesFunc(ctx, userID, tenantID)
	}
	return []string{"code1", "code2"}, nil
}

func (m *adapterMockMFAService) VerifyBackupCode(ctx context.Context, userID uint64, tenantID, code string) error {
	if m.verifyBackupCodeFunc != nil {
		return m.verifyBackupCodeFunc(ctx, userID, tenantID, code)
	}
	return nil
}

func (m *adapterMockMFAService) GetBackupCodeStatus(ctx context.Context, userID uint64, tenantID string) (*iam.BackupCodeStatus, error) {
	if m.getBackupCodeStatusFunc != nil {
		return m.getBackupCodeStatusFunc(ctx, userID, tenantID)
	}
	return &iam.BackupCodeStatus{Remaining: 5}, nil
}

func (m *adapterMockMFAService) IsMFARequired(context.Context, uint64, string) (bool, error) {
	return false, nil
}

func TestMFAServiceAdapter_Delegates(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		svc  *adapterMockMFAService
		run  func(t *testing.T, ctx context.Context, a *MFAServiceAdapter)
	}{
		{"BeginEnrollment", &adapterMockMFAService{
			beginEnrollmentFunc: func(context.Context, uint64, string, iam.MFAMethod) (*iam.MFAEnrollResponse, error) {
				return &iam.MFAEnrollResponse{EnrollmentID: "test-enroll-id", Secret: "test-secret", QRCodeURI: "otpauth://totp/..."}, nil
			},
		}, func(t *testing.T, ctx context.Context, a *MFAServiceAdapter) {
			resp, err := a.BeginEnrollment(ctx, "1001", "tenant1", iam.MFAMethodTOTP)
			require.NoError(t, err)
			assert.Equal(t, "test-enroll-id", resp.EnrollmentID)
		}},
		{"CompleteEnrollment", &adapterMockMFAService{}, func(t *testing.T, ctx context.Context, a *MFAServiceAdapter) {
			assert.NoError(t, a.CompleteEnrollment(ctx, "", "tenant-123", "enroll-123", "123456"))
		}},
		{"CancelEnrollment", &adapterMockMFAService{}, func(t *testing.T, ctx context.Context, a *MFAServiceAdapter) {
			assert.NoError(t, a.CancelEnrollment(ctx, "", "tenant-123", "enroll-123"))
		}},
		{"BeginChallenge", &adapterMockMFAService{
			beginChallengeFunc: func(context.Context, uint64, string, string) (*iam.MFAChallenge, error) {
				return &iam.MFAChallenge{ID: "chal-456", Method: iam.MFAMethodTOTP}, nil
			},
		}, func(t *testing.T, ctx context.Context, a *MFAServiceAdapter) {
			resp, err := a.BeginChallenge(ctx, "1001", "tenant1", "session-token")
			require.NoError(t, err)
			assert.Equal(t, "chal-456", resp.ID)
		}},
		{"VerifyChallenge", &adapterMockMFAService{
			verifyChallengeFunc: func(context.Context, string, string) (*iam.MFAVerifyResponse, error) {
				return &iam.MFAVerifyResponse{Success: true}, nil
			},
		}, func(t *testing.T, ctx context.Context, a *MFAServiceAdapter) {
			resp, err := a.VerifyChallenge(ctx, "", "tenant-123", "chal-456", "123456")
			require.NoError(t, err)
			assert.True(t, resp.Success)
		}},
		{"GetMFAStatus", &adapterMockMFAService{
			getMFAStatusFunc: func(context.Context, uint64, string) (*iam.MFAStatus, error) {
				return &iam.MFAStatus{Enabled: true, Method: iam.MFAMethodTOTP, BackupCodesRemaining: 5}, nil
			},
		}, func(t *testing.T, ctx context.Context, a *MFAServiceAdapter) {
			resp, err := a.GetMFAStatus(ctx, "1001", "tenant1")
			require.NoError(t, err)
			assert.True(t, resp.Enabled)
		}},
		{"DisableMFA", &adapterMockMFAService{}, func(t *testing.T, ctx context.Context, a *MFAServiceAdapter) {
			assert.NoError(t, a.DisableMFA(ctx, "1001", "tenant1"))
		}},
		{"GenerateBackupCodes", &adapterMockMFAService{
			generateBackupCodesFunc: func(context.Context, uint64, string) ([]string, error) {
				return []string{"code1", "code2", "code3"}, nil
			},
		}, func(t *testing.T, ctx context.Context, a *MFAServiceAdapter) {
			codes, err := a.GenerateBackupCodes(ctx, "1001", "tenant1")
			require.NoError(t, err)
			assert.Len(t, codes, 3)
		}},
		{"VerifyBackupCode", &adapterMockMFAService{}, func(t *testing.T, ctx context.Context, a *MFAServiceAdapter) {
			assert.NoError(t, a.VerifyBackupCode(ctx, "1001", "tenant1", "backup-code"))
		}},
		{"GetBackupCodeStatus", &adapterMockMFAService{
			getBackupCodeStatusFunc: func(context.Context, uint64, string) (*iam.BackupCodeStatus, error) {
				return &iam.BackupCodeStatus{Remaining: 8}, nil
			},
		}, func(t *testing.T, ctx context.Context, a *MFAServiceAdapter) {
			status, err := a.GetBackupCodeStatus(ctx, "1001", "tenant1")
			require.NoError(t, err)
			assert.Equal(t, 8, status.Remaining)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t, context.Background(), NewMFAServiceAdapter(tt.svc))
		})
	}
}

// TestMFAServiceAdapter_PassesParsedUserID proves the adapter hands the
// manager the numeric id the wire carried, and zero for object verbs that
// name no user.
func TestMFAServiceAdapter_PassesParsedUserID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var got uint64
	mockSvc := &adapterMockMFAService{
		verifyCodeFunc: func(_ context.Context, userID uint64, _, _ string) error {
			got = userID
			return nil
		},
	}
	adapter := NewMFAServiceAdapter(mockSvc)

	require.NoError(t, adapter.VerifyCode(ctx, "1001", "tenant1", "123456"))
	assert.Equal(t, uint64(1001), got)
}

// TestMFAServiceAdapter_RejectsBadUserID proves a non-numeric or zero user id
// is refused with *UserIDError before the manager is reached.
func TestMFAServiceAdapter_RejectsBadUserID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	adapter := NewMFAServiceAdapter(&adapterMockMFAService{})

	calls := map[string]func(userID string) error{
		"BeginEnrollment": func(userID string) error {
			_, err := adapter.BeginEnrollment(ctx, userID, "tenant1", iam.MFAMethodTOTP)
			return err
		},
		"CompleteEnrollment": func(userID string) error {
			return adapter.CompleteEnrollment(ctx, userID, "tenant1", "enroll-1", "123456")
		},
		"CancelEnrollment": func(userID string) error {
			return adapter.CancelEnrollment(ctx, userID, "tenant1", "enroll-1")
		},
		"BeginChallenge": func(userID string) error {
			_, err := adapter.BeginChallenge(ctx, userID, "tenant1", "session")
			return err
		},
		"VerifyChallenge": func(userID string) error {
			_, err := adapter.VerifyChallenge(ctx, userID, "tenant1", "chal-1", "123456")
			return err
		},
		"VerifyCode": func(userID string) error {
			return adapter.VerifyCode(ctx, userID, "tenant1", "123456")
		},
		"GetMFAStatus": func(userID string) error {
			_, err := adapter.GetMFAStatus(ctx, userID, "tenant1")
			return err
		},
		"DisableMFA": func(userID string) error {
			return adapter.DisableMFA(ctx, userID, "tenant1")
		},
		"GenerateBackupCodes": func(userID string) error {
			_, err := adapter.GenerateBackupCodes(ctx, userID, "tenant1")
			return err
		},
		"VerifyBackupCode": func(userID string) error {
			return adapter.VerifyBackupCode(ctx, userID, "tenant1", "backup")
		},
		"GetBackupCodeStatus": func(userID string) error {
			_, err := adapter.GetBackupCodeStatus(ctx, userID, "tenant1")
			return err
		},
	}

	for name, call := range calls {
		for _, bad := range []string{"user-1", "0"} {
			err := call(bad)
			var idErr *UserIDError
			assert.True(t, errors.As(err, &idErr), "%s(%q): got %v, want *UserIDError", name, bad, err)
		}
	}
}

// =============================================================================
// IAMServiceAdapter Tests
// =============================================================================

func TestIAMServiceAdapter_InvalidInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		call    func(ctx context.Context, a *IAMServiceAdapter) (any, error)
		wantErr string
	}{
		{"CreateTenant missing name", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.CreateTenant(ctx, iam.CreateTenantOptions{})
		}, "name cannot be nil"},
		{"UpdateTenant nil", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.UpdateTenant(ctx, nil)
		}, "tenant cannot be nil"},
		{"CreateUser nil", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			user, _, _, err := a.CreateUser(ctx, nil, 0)
			return user, err
		}, "user cannot be nil"},
		{"UpdateUser nil", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.UpdateUser(ctx, nil)
		}, "user cannot be nil"},
		{"CreateRole nil", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.CreateRole(ctx, nil)
		}, "role cannot be nil"},
		{"UpdateRole nil", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.UpdateRole(ctx, nil)
		}, "role cannot be nil"},
		{"RegisterApp nil", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.RegisterApp(ctx, nil)
		}, "application cannot be nil"},
		{"CreatePolicy nil", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.CreatePolicy(ctx, nil)
		}, "policy cannot be nil"},
		{"UpdatePolicy nil", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.UpdatePolicy(ctx, nil)
		}, "policy cannot be nil"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			adapter := NewIAMServiceAdapter(nil, nil, nil, nil, nil, nil)
			result, err := tt.call(context.Background(), adapter)

			require.Error(t, err)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

// --- Merged from iam_adapter_coverage_91_test.go ---

// =============================================================================
// Mock: TenantManager
// =============================================================================

type adapter91MockTenantManager struct {
	createTenantFunc func(ctx context.Context, opts iam.CreateTenantOptions) (*iam.Tenant, error)
	getTenantFunc    func(ctx context.Context, id string) (*iam.Tenant, error)
	updateTenantFunc func(ctx context.Context, id string, opts iam.UpdateTenantOptions) (*iam.Tenant, error)
	deleteTenantFunc func(ctx context.Context, id string) error
	listTenantsFunc  func(ctx context.Context, opts iam.ListOptions) ([]*iam.Tenant, error)
	checkQuotaFunc   func(ctx context.Context, tenantID, resourceType string) error
}

func (m *adapter91MockTenantManager) CreateTenant(ctx context.Context, opts iam.CreateTenantOptions) (*iam.Tenant, error) {
	if m.createTenantFunc != nil {
		return m.createTenantFunc(ctx, opts)
	}
	return &iam.Tenant{ID: opts.ID, Name: opts.Name}, nil
}

func (m *adapter91MockTenantManager) GetTenant(ctx context.Context, id string) (*iam.Tenant, error) {
	if m.getTenantFunc != nil {
		return m.getTenantFunc(ctx, id)
	}
	return &iam.Tenant{ID: id, Name: "test-tenant"}, nil
}

func (m *adapter91MockTenantManager) UpdateTenant(ctx context.Context, id string, opts iam.UpdateTenantOptions) (*iam.Tenant, error) {
	if m.updateTenantFunc != nil {
		return m.updateTenantFunc(ctx, id, opts)
	}
	t := &iam.Tenant{ID: id}
	if opts.Name != nil {
		t.Name = *opts.Name
	}
	return t, nil
}

func (m *adapter91MockTenantManager) DeleteTenant(ctx context.Context, id string) error {
	if m.deleteTenantFunc != nil {
		return m.deleteTenantFunc(ctx, id)
	}
	return nil
}

func (m *adapter91MockTenantManager) ListTenants(ctx context.Context, opts iam.ListOptions) ([]*iam.Tenant, error) {
	if m.listTenantsFunc != nil {
		return m.listTenantsFunc(ctx, opts)
	}
	return []*iam.Tenant{{ID: "t1", Name: "Tenant 1"}}, nil
}

func (m *adapter91MockTenantManager) CheckQuota(ctx context.Context, tenantID, resourceType string) error {
	if m.checkQuotaFunc != nil {
		return m.checkQuotaFunc(ctx, tenantID, resourceType)
	}
	return nil
}

func (m *adapter91MockTenantManager) UpdateEngineQuotas(_ context.Context, _ string, _ qrdbsdk.Quotas) error {
	return nil
}

func (m *adapter91MockTenantManager) UpdateEngineEntitlements(_ context.Context, _ string, _ qrdbsdk.Entitlements) error {
	return nil
}

// =============================================================================
// Mock: AdminStorage
// =============================================================================

type adapter91MockAdminStorage struct {
	createAssignmentFunc   func(ctx context.Context, assignment *iam.AdminAssignment) error
	getAssignmentFunc      func(ctx context.Context, id string) (*iam.AdminAssignment, error)
	updateAssignmentFunc   func(ctx context.Context, assignment *iam.AdminAssignment) error
	deleteAssignmentFunc   func(ctx context.Context, id string) error
	listAssignmentsFunc    func(ctx context.Context, opts iam.ListAdminAssignmentsOptions) ([]*iam.AdminAssignment, error)
	getUserAssignmentsFunc func(ctx context.Context, userID uint64) ([]*iam.AdminAssignment, error)
}

func (m *adapter91MockAdminStorage) CreateAssignment(ctx context.Context, assignment *iam.AdminAssignment) error {
	if m.createAssignmentFunc != nil {
		return m.createAssignmentFunc(ctx, assignment)
	}
	return nil
}

func (m *adapter91MockAdminStorage) GetAssignment(ctx context.Context, id string) (*iam.AdminAssignment, error) {
	if m.getAssignmentFunc != nil {
		return m.getAssignmentFunc(ctx, id)
	}
	return &iam.AdminAssignment{ID: id}, nil
}

func (m *adapter91MockAdminStorage) UpdateAssignment(ctx context.Context, assignment *iam.AdminAssignment) error {
	if m.updateAssignmentFunc != nil {
		return m.updateAssignmentFunc(ctx, assignment)
	}
	return nil
}

func (m *adapter91MockAdminStorage) DeleteAssignment(ctx context.Context, id string) error {
	if m.deleteAssignmentFunc != nil {
		return m.deleteAssignmentFunc(ctx, id)
	}
	return nil
}

func (m *adapter91MockAdminStorage) ListAssignments(ctx context.Context, opts iam.ListAdminAssignmentsOptions) ([]*iam.AdminAssignment, error) {
	if m.listAssignmentsFunc != nil {
		return m.listAssignmentsFunc(ctx, opts)
	}
	return []*iam.AdminAssignment{{ID: "a1"}}, nil
}

func (m *adapter91MockAdminStorage) GetUserAssignments(ctx context.Context, userID uint64) ([]*iam.AdminAssignment, error) {
	if m.getUserAssignmentsFunc != nil {
		return m.getUserAssignmentsFunc(ctx, userID)
	}
	return []*iam.AdminAssignment{{ID: "a1"}}, nil
}

// ConditionalWrites, GetAssignmentVersion, SwapAssignment and
// DeleteAssignmentVersion give the mock the conditional-write capability the
// AdminManager requires of its store. The mock keeps no records, so a version
// always holds.
func (m *adapter91MockAdminStorage) ConditionalWrites() error { return nil }

func (m *adapter91MockAdminStorage) GetAssignmentVersion(ctx context.Context, id string) (*iam.AdminAssignment, []byte, error) {
	a, err := m.GetAssignment(ctx, id)
	return a, []byte(id), err
}

func (m *adapter91MockAdminStorage) SwapAssignment(ctx context.Context, a *iam.AdminAssignment, version []byte) ([]byte, bool, error) {
	if err := m.UpdateAssignment(ctx, a); err != nil {
		return nil, false, err
	}
	return version, true, nil
}

func (m *adapter91MockAdminStorage) DeleteAssignmentVersion(ctx context.Context, id string, _ []byte) (bool, error) {
	if err := m.DeleteAssignment(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

// =============================================================================
// Mock: ImpersonationStorage
// =============================================================================

type adapter91MockImpersonationStorage struct {
	createFunc        func(ctx context.Context, session *iam.ImpersonationSession) error
	getFunc           func(ctx context.Context, id string) (*iam.ImpersonationSession, error)
	endFunc           func(ctx context.Context, id string) error
	incrementFunc     func(ctx context.Context, id string) (int64, error)
	listActiveFunc    func(ctx context.Context, adminUserID uint64) ([]*iam.ImpersonationSession, error)
	listFunc          func(ctx context.Context, activeOnly bool, adminUserID uint64) ([]*iam.ImpersonationSession, error)
	deleteExpiredFunc func(ctx context.Context) error
}

func (m *adapter91MockImpersonationStorage) CreateImpersonationSession(ctx context.Context, session *iam.ImpersonationSession) error {
	if m.createFunc != nil {
		return m.createFunc(ctx, session)
	}
	return nil
}

func (m *adapter91MockImpersonationStorage) GetImpersonationSession(ctx context.Context, id string) (*iam.ImpersonationSession, error) {
	if m.getFunc != nil {
		return m.getFunc(ctx, id)
	}
	return &iam.ImpersonationSession{ID: id}, nil
}

func (m *adapter91MockImpersonationStorage) EndImpersonationSession(ctx context.Context, id string) error {
	if m.endFunc != nil {
		return m.endFunc(ctx, id)
	}
	return nil
}

func (m *adapter91MockImpersonationStorage) IncrementOperationCount(ctx context.Context, id string) (int64, error) {
	if m.incrementFunc != nil {
		return m.incrementFunc(ctx, id)
	}
	return 1, nil
}

func (m *adapter91MockImpersonationStorage) ListActiveImpersonations(ctx context.Context, adminUserID uint64) ([]*iam.ImpersonationSession, error) {
	if m.listActiveFunc != nil {
		return m.listActiveFunc(ctx, adminUserID)
	}
	return []*iam.ImpersonationSession{}, nil
}

func (m *adapter91MockImpersonationStorage) ListImpersonations(ctx context.Context, activeOnly bool, adminUserID uint64) ([]*iam.ImpersonationSession, error) {
	if m.listFunc != nil {
		return m.listFunc(ctx, activeOnly, adminUserID)
	}
	return []*iam.ImpersonationSession{}, nil
}

func (m *adapter91MockImpersonationStorage) DeleteExpiredSessions(ctx context.Context) error {
	if m.deleteExpiredFunc != nil {
		return m.deleteExpiredFunc(ctx)
	}
	return nil
}

// =============================================================================
// Mock: ConsentStorage
// =============================================================================

type adapter91MockConsentStorage struct {
	createConsentFunc   func(ctx context.Context, opts iam.CreateConsentOptions) (*iam.Consent, error)
	getConsentFunc      func(ctx context.Context, tenantID string, userID uint64, purpose iam.ConsentPurpose) (*iam.Consent, error)
	updateConsentFunc   func(ctx context.Context, id string, opts iam.UpdateConsentOptions) (*iam.Consent, error)
	deleteConsentFunc   func(ctx context.Context, id string) error
	listConsentsFunc    func(ctx context.Context, opts iam.ListConsentsOptions) ([]*iam.Consent, error)
	getUserConsentsFunc func(ctx context.Context, tenantID string, userID uint64) ([]*iam.Consent, error)
}

func (m *adapter91MockConsentStorage) CreateConsent(ctx context.Context, opts iam.CreateConsentOptions) (*iam.Consent, error) {
	if m.createConsentFunc != nil {
		return m.createConsentFunc(ctx, opts)
	}
	return &iam.Consent{ID: "consent-1"}, nil
}

func (m *adapter91MockConsentStorage) GetConsent(ctx context.Context, tenantID string, userID uint64, purpose iam.ConsentPurpose) (*iam.Consent, error) {
	if m.getConsentFunc != nil {
		return m.getConsentFunc(ctx, tenantID, userID, purpose)
	}
	return &iam.Consent{ID: "consent-1", Purpose: purpose}, nil
}

func (m *adapter91MockConsentStorage) UpdateConsent(ctx context.Context, id string, opts iam.UpdateConsentOptions) (*iam.Consent, error) {
	if m.updateConsentFunc != nil {
		return m.updateConsentFunc(ctx, id, opts)
	}
	return &iam.Consent{ID: id}, nil
}

func (m *adapter91MockConsentStorage) DeleteConsent(ctx context.Context, id string) error {
	if m.deleteConsentFunc != nil {
		return m.deleteConsentFunc(ctx, id)
	}
	return nil
}

func (m *adapter91MockConsentStorage) ListConsents(ctx context.Context, opts iam.ListConsentsOptions) ([]*iam.Consent, error) {
	if m.listConsentsFunc != nil {
		return m.listConsentsFunc(ctx, opts)
	}
	return []*iam.Consent{}, nil
}

func (m *adapter91MockConsentStorage) GetUserConsents(ctx context.Context, tenantID string, userID uint64) ([]*iam.Consent, error) {
	if m.getUserConsentsFunc != nil {
		return m.getUserConsentsFunc(ctx, tenantID, userID)
	}
	return []*iam.Consent{}, nil
}

// =============================================================================
// Mock: DataExportStorage
// =============================================================================

type adapter91MockDataExportStorage struct {
	createFunc func(ctx context.Context, opts iam.CreateDataExportOptions) (*iam.DataExportRequest, error)
	getFunc    func(ctx context.Context, id string) (*iam.DataExportRequest, error)
	updateFunc func(ctx context.Context, req *iam.DataExportRequest) error
	listFunc   func(ctx context.Context, opts iam.ListExportRequestsOptions) ([]*iam.DataExportRequest, error)
}

func (m *adapter91MockDataExportStorage) CreateExportRequest(ctx context.Context, opts iam.CreateDataExportOptions) (*iam.DataExportRequest, error) {
	if m.createFunc != nil {
		return m.createFunc(ctx, opts)
	}
	return &iam.DataExportRequest{ID: "exp-1"}, nil
}

func (m *adapter91MockDataExportStorage) GetExportRequest(ctx context.Context, id string) (*iam.DataExportRequest, error) {
	if m.getFunc != nil {
		return m.getFunc(ctx, id)
	}
	// Every record of this suite names tenant-1.
	return &iam.DataExportRequest{ID: id, TenantID: "tenant-1"}, nil
}

func (m *adapter91MockDataExportStorage) UpdateExportRequest(ctx context.Context, req *iam.DataExportRequest) error {
	if m.updateFunc != nil {
		return m.updateFunc(ctx, req)
	}
	return nil
}

func (m *adapter91MockDataExportStorage) ListExportRequests(ctx context.Context, opts iam.ListExportRequestsOptions) ([]*iam.DataExportRequest, error) {
	if m.listFunc != nil {
		return m.listFunc(ctx, opts)
	}
	return []*iam.DataExportRequest{}, nil
}

// =============================================================================
// Mock: DeletionStorage
// =============================================================================

type adapter91MockDeletionStorage struct {
	createFunc func(ctx context.Context, opts iam.CreateDeletionRequestOptions) (*iam.DataDeletionRequest, error)
	getFunc    func(ctx context.Context, id string) (*iam.DataDeletionRequest, error)
	updateFunc func(ctx context.Context, req *iam.DataDeletionRequest) error
	listFunc   func(ctx context.Context, opts iam.ListDeletionRequestsOptions) ([]*iam.DataDeletionRequest, error)
}

func (m *adapter91MockDeletionStorage) CreateDeletionRequest(ctx context.Context, opts iam.CreateDeletionRequestOptions) (*iam.DataDeletionRequest, error) {
	if m.createFunc != nil {
		return m.createFunc(ctx, opts)
	}
	return &iam.DataDeletionRequest{ID: "del-1"}, nil
}

func (m *adapter91MockDeletionStorage) GetDeletionRequest(ctx context.Context, id string) (*iam.DataDeletionRequest, error) {
	if m.getFunc != nil {
		return m.getFunc(ctx, id)
	}
	// Every record of this suite names tenant-1.
	return &iam.DataDeletionRequest{ID: id, TenantID: "tenant-1"}, nil
}

func (m *adapter91MockDeletionStorage) UpdateDeletionRequest(ctx context.Context, req *iam.DataDeletionRequest) error {
	if m.updateFunc != nil {
		return m.updateFunc(ctx, req)
	}
	return nil
}

func (m *adapter91MockDeletionStorage) UpdateDeletionRequestIf(ctx context.Context, req *iam.DataDeletionRequest, cond func(current *iam.DataDeletionRequest) bool) (bool, error) {
	current, err := m.GetDeletionRequest(ctx, req.ID)
	if err != nil {
		return false, err
	}
	if !cond(current) {
		return false, nil
	}
	if m.updateFunc != nil {
		if err := m.updateFunc(ctx, req); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (m *adapter91MockDeletionStorage) ListDeletionRequests(ctx context.Context, opts iam.ListDeletionRequestsOptions) ([]*iam.DataDeletionRequest, error) {
	if m.listFunc != nil {
		return m.listFunc(ctx, opts)
	}
	return []*iam.DataDeletionRequest{}, nil
}

// =============================================================================
// Mock: SessionStorage (for GDPR deps)
// =============================================================================

type adapter91MockSessionStorage struct {
	sessions map[string]*iam.Session
}

func newAdapter91MockSessionStorage() *adapter91MockSessionStorage {
	return &adapter91MockSessionStorage{
		sessions: make(map[string]*iam.Session),
	}
}

func (m *adapter91MockSessionStorage) CreateSession(ctx context.Context, session *iam.Session) error {
	m.sessions[session.ID] = session
	return nil
}

func (m *adapter91MockSessionStorage) GetSession(ctx context.Context, sessionID string) (*iam.Session, error) {
	s, ok := m.sessions[sessionID]
	if !ok {
		return nil, errors.New("session not found")
	}
	return s, nil
}

func (m *adapter91MockSessionStorage) GetSessionsByUser(ctx context.Context, tenantID string, userID uint64) ([]*iam.Session, error) {
	var result []*iam.Session
	for _, s := range m.sessions {
		if s.TenantID == tenantID && s.UserID == userID {
			result = append(result, s)
		}
	}
	return result, nil
}

func (m *adapter91MockSessionStorage) UpdateSession(ctx context.Context, session *iam.Session) error {
	m.sessions[session.ID] = session
	return nil
}

func (m *adapter91MockSessionStorage) DeleteSession(ctx context.Context, sessionID string) error {
	delete(m.sessions, sessionID)
	return nil
}

func (m *adapter91MockSessionStorage) DeleteExpiredSessions(ctx context.Context) (int, error) {
	return 0, nil
}

// =============================================================================
// Helper: Create test IAMServiceAdapter with real IdentityStore and in-memory storage
// =============================================================================

func createTestIAMAdapter91(t *testing.T) *IAMServiceAdapter {
	t.Helper()
	storage := iam.NewMemoryStorage()
	tenantMgr := &adapter91MockTenantManager{}
	identityStore := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: storage,
		RoleStorage: storage,
		Tenants:     tenantMgr,
	})
	policyCache := iam.NewPolicyCache(&iam.CacheConfig{
		TTL:               5 * time.Minute,
		MaxSize:           100,
		BloomFilterSize:   1000,
		BloomFilterHashes: 3,
	})
	policyEngine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage: storage,
		Cache:   policyCache,
	})
	appManager := iam.NewAppManager(storage, tenantMgr)

	adminMgr, err := iam.NewAdminManager(iam.AdminManagerOptions{
		AdminStorage:         &adapter91MockAdminStorage{},
		ImpersonationStorage: &adapter91MockImpersonationStorage{},
		AuditLogger:          iam.NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(1000)),
	})
	require.NoError(t, err)

	gdprMgr, err := iam.NewGDPRManager(iam.GDPRManagerDependencies{
		ConsentStorage:    &adapter91MockConsentStorage{},
		DataExportStorage: &adapter91MockDataExportStorage{},
		DeletionStorage:   &adapter91MockDeletionStorage{},
		UserStorage:       storage,
		SessionStorage:    newAdapter91MockSessionStorage(),
		RoleStorage:       storage,
	})
	require.NoError(t, err)

	adapter := NewIAMServiceAdapter(tenantMgr, identityStore, policyEngine, appManager, adminMgr, gdprMgr)
	adapter.SetInviteStore(iamtest.NewMemoryInviteStore())
	return adapter
}

// countingFilterUserStorage answers ListUsers like the qrdb adapter's
// filtered path (every call scans the whole tenant; Limit 0 is all
// matches) and counts the calls.
type countingFilterUserStorage struct {
	*iam.MemoryStorage
	users []*iam.User
	calls int
}

func (s *countingFilterUserStorage) ListUsers(_ context.Context, tenantID string, opts iam.ListOptions) ([]*iam.User, error) {
	s.calls++
	role, _ := opts.Filter["role"].(string)
	var matches []*iam.User
	for _, u := range s.users {
		if u.TenantID != tenantID {
			continue
		}
		for _, r := range u.Roles {
			if role == "" || r == role {
				matches = append(matches, u)
				break
			}
		}
	}
	start := min(max(opts.Offset, 0), len(matches))
	end := len(matches)
	if opts.Limit > 0 {
		end = min(start+opts.Limit, len(matches))
	}
	return matches[start:end], nil
}

func TestIAMServiceAdapter_FilteredUserCount_OneTraversal(t *testing.T) {
	const matching = 1200
	store := &countingFilterUserStorage{MemoryStorage: iam.NewMemoryStorage()}
	for i := 1; i <= matching; i++ {
		store.users = append(store.users, &iam.User{ID: uint64(i), TenantID: "tenant-1", Roles: []string{"editor"}})
	}
	// Users of another role do not count.
	for i := matching + 1; i <= matching+50; i++ {
		store.users = append(store.users, &iam.User{ID: uint64(i), TenantID: "tenant-1", Roles: []string{"viewer"}})
	}
	a := &IAMServiceAdapter{identityStore: iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: store, RoleStorage: store})}
	filter := map[string]string{"role": "editor"}

	cases := []struct {
		name          string
		limit, offset int
		wantFirst     uint64
		wantLen       int
	}{
		{"first page", 50, 0, 1, 50},
		{"middle page", 100, 1000, 1001, 100},
		{"short last page", 100, 1150, 1151, 50},
		{"no limit is the rest", 0, 1190, 1191, 10},
		{"offset past the end", 50, 5000, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store.calls = 0
			users, total, err := a.ListUsers(context.Background(), "tenant-1", tc.limit, tc.offset, filter)
			require.NoError(t, err)
			assert.Equal(t, matching, total)
			require.Len(t, users, tc.wantLen)
			if tc.wantLen > 0 {
				assert.Equal(t, tc.wantFirst, users[0].ID)
				assert.Equal(t, tc.wantFirst+uint64(tc.wantLen)-1, users[len(users)-1].ID)
			}
			assert.LessOrEqual(t, store.calls, 2, "a filtered listing and its count scan the tenant at most twice")
		})
	}
}

// TestIAMServiceAdapter_ListUsers_MemoryStoreFilters pins that a listing over
// the plain memory store honours the email and role filters the adapter
// trusts the store to apply.
func TestIAMServiceAdapter_ListUsers_MemoryStoreFilters(t *testing.T) {
	ctx := context.Background()
	store := iam.NewMemoryStorage()
	for _, u := range []*iam.User{
		{ID: 1, TenantID: "tenant-1", Email: "ed1@example.com", Roles: []string{"editor"}},
		{ID: 2, TenantID: "tenant-1", Email: "vi@example.com", Roles: []string{"viewer"}},
		{ID: 3, TenantID: "tenant-1", Email: "ed2@example.com", Roles: []string{"editor"}},
	} {
		require.NoError(t, store.CreateUser(ctx, u))
	}
	a := &IAMServiceAdapter{identityStore: iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: store, RoleStorage: store})}

	users, total, err := a.ListUsers(ctx, "tenant-1", 0, 0, map[string]string{"email": "vi@example.com"})
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	require.Len(t, users, 1)
	assert.Equal(t, uint64(2), users[0].ID)

	users, total, err = a.ListUsers(ctx, "tenant-1", 0, 0, map[string]string{"role": "editor"})
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	require.Len(t, users, 2)
	assert.Equal(t, uint64(1), users[0].ID)
	assert.Equal(t, uint64(3), users[1].ID)
}

// =============================================================================
// Tenant Operations
// =============================================================================

func TestAdapter91_TenantMethods(t *testing.T) {
	t.Parallel()
	errManager := errors.New("tenant manager failed")
	failing := NewIAMServiceAdapter(&adapter91MockTenantManager{
		createTenantFunc: func(context.Context, iam.CreateTenantOptions) (*iam.Tenant, error) { return nil, errManager },
		getTenantFunc:    func(context.Context, string) (*iam.Tenant, error) { return nil, errManager },
		updateTenantFunc: func(context.Context, string, iam.UpdateTenantOptions) (*iam.Tenant, error) {
			return nil, errManager
		},
		deleteTenantFunc: func(context.Context, string) error { return errManager },
		listTenantsFunc:  func(context.Context, iam.ListOptions) ([]*iam.Tenant, error) { return nil, errManager },
	}, nil, nil, nil, nil, nil)

	tests := []struct {
		name    string
		failing bool
		run     func(t *testing.T, ctx context.Context, a *IAMServiceAdapter)
	}{
		{"CreateTenant success", false, func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.CreateTenant(ctx, iam.CreateTenantOptions{ID: "test-tenant-1", Name: "Test Tenant"})
			require.NoError(t, err)
			assert.Equal(t, "test-tenant-1", result.ID)
		}},
		{"CreateTenant error", true, func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.CreateTenant(ctx, iam.CreateTenantOptions{ID: "x", Name: "X"})
			assert.ErrorIs(t, err, errManager)
			assert.Nil(t, result)
		}},
		{"GetTenant success", false, func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.GetTenant(ctx, "tenant-1")
			require.NoError(t, err)
			assert.Equal(t, "tenant-1", result.ID)
		}},
		{"GetTenant error", true, func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.GetTenant(ctx, "nonexistent")
			assert.ErrorIs(t, err, errManager)
			assert.Nil(t, result)
		}},
		{"UpdateTenant success", false, func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.UpdateTenant(ctx, &iam.Tenant{ID: "tenant-1", Name: "Updated Tenant"})
			require.NoError(t, err)
			assert.Equal(t, "Updated Tenant", result.Name)
		}},
		{"UpdateTenant error", true, func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.UpdateTenant(ctx, &iam.Tenant{ID: "t1", Name: "X"})
			assert.ErrorIs(t, err, errManager)
			assert.Nil(t, result)
		}},
		{"DeleteTenant success", false, func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			assert.NoError(t, a.DeleteTenant(ctx, "tenant-1"))
		}},
		{"DeleteTenant error", true, func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			assert.ErrorIs(t, a.DeleteTenant(ctx, "tenant-1"), errManager)
		}},
		{"ListTenants success", false, func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			tenants, total, err := a.ListTenants(ctx, 10, 0)
			require.NoError(t, err)
			assert.NotNil(t, tenants)
			assert.Equal(t, len(tenants), total)
		}},
		{"ListTenants error", true, func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			tenants, total, err := a.ListTenants(ctx, 10, 0)
			assert.ErrorIs(t, err, errManager)
			assert.Nil(t, tenants)
			assert.Equal(t, 0, total)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			adapter := failing
			if !tt.failing {
				adapter = createTestIAMAdapter91(t)
			}
			tt.run(t, context.Background(), adapter)
		})
	}
}

// =============================================================================
// User Operations
// =============================================================================

func TestAdapter91_UserMethods(t *testing.T) {
	t.Parallel()

	createUser := func(t *testing.T, ctx context.Context, a *IAMServiceAdapter, email, name string) *iam.User {
		t.Helper()
		created, _, _, err := a.CreateUser(ctx, &iam.User{TenantID: "tenant-1", Email: email, Name: name}, 0)
		require.NoError(t, err)
		return created
	}

	tests := []struct {
		name string
		run  func(t *testing.T, ctx context.Context, a *IAMServiceAdapter)
	}{
		{"CreateUser success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result := createUser(t, ctx, a, "alice@example.com", "Alice")
			assert.Equal(t, "alice@example.com", result.Email)
		}},
		{"CreateUser email without at", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			_, _, _, err := a.CreateUser(ctx, &iam.User{TenantID: "tenant-1", Email: "localuser", Name: "Local"}, 0)
			// IdentityStore validates email format - should error
			assert.Error(t, err)
		}},
		{"CreateUser with roles", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			// Pre-create the role so the create-time reference resolves.
			_, err := a.identityStore.CreateRole(ctx, "tenant-1", iam.CreateRoleOptions{ID: "admin", Name: "Admin"})
			require.NoError(t, err)

			user := &iam.User{TenantID: "tenant-1", Email: "bob@example.com", Name: "Bob", Roles: []string{"admin"}}
			result, _, _, err := a.CreateUser(ctx, user, 0)
			require.NoError(t, err)
			require.NotNil(t, result)
			assert.Equal(t, []string{"admin"}, result.Roles)
		}},
		{"CreateUser unknown role fails without partial user", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			user := &iam.User{TenantID: "tenant-1", Email: "bob2@example.com", Name: "Bob Two", Roles: []string{"does-not-exist"}}
			result, _, _, err := a.CreateUser(ctx, user, 0)
			// Role references are validated BEFORE the user record is created, so a
			// bad role fails fast and atomically: no result and no partial user that
			// would make a retry collide with already_exists.
			require.Error(t, err)
			assert.Nil(t, result)

			_, getErr := a.GetUser(ctx, "tenant-1", "bob2@example.com")
			assert.Error(t, getErr, "no partial user must remain after a failed create")
		}},
		{"GetUser by ID", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := createUser(t, ctx, a, "charlie@example.com", "Charlie")
			result, err := a.GetUser(ctx, "tenant-1", strconv.FormatUint(created.ID, 10))
			require.NoError(t, err)
			assert.Equal(t, created.ID, result.ID)
		}},
		{"GetUser by email", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			createUser(t, ctx, a, "diana@example.com", "Diana")
			result, err := a.GetUser(ctx, "tenant-1", "diana@example.com")
			require.NoError(t, err)
			assert.Equal(t, "diana@example.com", result.Email)
		}},
		{"GetUser by email wrong tenant", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			createUser(t, ctx, a, "eve@example.com", "Eve")
			result, err := a.GetUser(ctx, "wrong-tenant", "eve@example.com")
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"GetUser not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.GetUser(ctx, "tenant-1", "nonexistent-id")
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"UpdateUser with roles", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			role, err := a.CreateRole(ctx, &iam.Role{TenantID: "tenant-1", Name: "viewer", Permissions: []string{"read"}})
			require.NoError(t, err)

			created := createUser(t, ctx, a, "grace@example.com", "Grace")
			created.Roles = []string{role.ID}
			result, err := a.UpdateUser(ctx, created)
			require.NoError(t, err)
			assert.NotNil(t, result)

			stored, err := a.GetUser(ctx, "tenant-1", strconv.FormatUint(created.ID, 10))
			require.NoError(t, err)
			assert.Contains(t, stored.Roles, role.ID)
		}},
		{"UpdateUser unknown role", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := createUser(t, ctx, a, "heidi@example.com", "Heidi")
			created.Roles = []string{"no-such-role"}
			result, err := a.UpdateUser(ctx, created)
			require.Error(t, err)
			assert.Nil(t, result)

			stored, err := a.GetUser(ctx, "tenant-1", strconv.FormatUint(created.ID, 10))
			require.NoError(t, err)
			assert.NotContains(t, stored.Roles, "no-such-role")
		}},
		{"DeleteUser by ID", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := createUser(t, ctx, a, "ivan@example.com", "Ivan")
			assert.NoError(t, a.DeleteUser(ctx, "tenant-1", strconv.FormatUint(created.ID, 10)))
		}},
		{"DeleteUser by email", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			createUser(t, ctx, a, "jane@example.com", "Jane")
			assert.NoError(t, a.DeleteUser(ctx, "tenant-1", "jane@example.com"))
		}},
		{"DeleteUser not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			assert.Error(t, a.DeleteUser(ctx, "tenant-1", "nonexistent"))
		}},
		{"ListUsers success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			createUser(t, ctx, a, "kate@example.com", "Kate")
			users, total, err := a.ListUsers(ctx, "tenant-1", 10, 0, nil)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, len(users), 1)
			assert.Equal(t, len(users), total)
		}},
		{"ListUsers with filters", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			filters := map[string]string{"email": "test@example.com", "role": "admin", "group": "devs"}
			users, total, err := a.ListUsers(ctx, "tenant-1", 10, 0, filters)
			require.NoError(t, err)
			assert.NotNil(t, users)
			assert.Equal(t, len(users), total)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t, context.Background(), createTestIAMAdapter91(t))
		})
	}
}

// =============================================================================
// Role Operations
// =============================================================================

func TestAdapter91_RoleMethods(t *testing.T) {
	t.Parallel()

	createRole := func(t *testing.T, ctx context.Context, a *IAMServiceAdapter, name string) *iam.Role {
		t.Helper()
		created, err := a.CreateRole(ctx, &iam.Role{TenantID: "tenant-1", Name: name})
		require.NoError(t, err)
		return created
	}
	createUser := func(t *testing.T, ctx context.Context, a *IAMServiceAdapter, email string) *iam.User {
		t.Helper()
		created, _, _, err := a.CreateUser(ctx, &iam.User{TenantID: "tenant-1", Email: email, Name: "Role Holder"}, 0)
		require.NoError(t, err)
		return created
	}

	tests := []struct {
		name string
		run  func(t *testing.T, ctx context.Context, a *IAMServiceAdapter)
	}{
		{"CreateRole success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.CreateRole(ctx, &iam.Role{TenantID: "tenant-1", Name: "admin", Permissions: []string{"read", "write"}})
			require.NoError(t, err)
			assert.Equal(t, "admin", result.Name)
		}},
		{"CreateRole duplicate", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			role := &iam.Role{ID: "dup-role", TenantID: "tenant-1", Name: "duplicate"}
			_, err := a.CreateRole(ctx, role)
			require.NoError(t, err)
			_, err = a.CreateRole(ctx, role)
			assert.Error(t, err)
		}},
		{"GetRole success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := createRole(t, ctx, a, "viewer")
			result, err := a.GetRole(ctx, "tenant-1", created.ID)
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"GetRole not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.GetRole(ctx, "tenant-1", "nonexistent-role")
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"GetRoleByName success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := createRole(t, ctx, a, "auditor")
			result, err := a.GetRoleByName(ctx, "tenant-1", "auditor")
			require.NoError(t, err)
			require.NotNil(t, result)
			assert.Equal(t, created.ID, result.ID)
		}},
		{"GetRoleByName not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.GetRoleByName(ctx, "tenant-1", "nonexistent-role")
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"UpdateRole success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := createRole(t, ctx, a, "editor")
			created.Name = "senior-editor"
			result, err := a.UpdateRole(ctx, created)
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"UpdateRole not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.UpdateRole(ctx, &iam.Role{TenantID: "tenant-1", ID: "nonexistent", Name: "X"})
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"DeleteRole success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := createRole(t, ctx, a, "delete-me")
			assert.NoError(t, a.DeleteRole(ctx, "tenant-1", created.ID))
		}},
		{"DeleteRole not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			assert.Error(t, a.DeleteRole(ctx, "tenant-1", "nonexistent-role"))
		}},
		{"ListRoles success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			roles, total, err := a.ListRoles(ctx, "tenant-1", 10, 0)
			require.NoError(t, err)
			assert.NotNil(t, roles)
			assert.Equal(t, len(roles), total)
		}},
		{"AssignRole success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			user := createUser(t, ctx, a, "assign@example.com")
			role := createRole(t, ctx, a, "assignable")
			assert.NoError(t, a.AssignRole(ctx, "tenant-1", user.ID, role.ID))
		}},
		{"AssignRole unknown user and role", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			assert.Error(t, a.AssignRole(ctx, "tenant-1", 999999, "nonexistent-role"))
		}},
		{"RevokeRole success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			user := createUser(t, ctx, a, "revoke@example.com")
			role := createRole(t, ctx, a, "revocable")
			require.NoError(t, a.AssignRole(ctx, "tenant-1", user.ID, role.ID))
			assert.NoError(t, a.RevokeRole(ctx, "tenant-1", user.ID, role.ID))
		}},
		{"RevokeRole unknown user and role", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			assert.Error(t, a.RevokeRole(ctx, "tenant-1", 999999, "nonexistent-role"))
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t, context.Background(), createTestIAMAdapter91(t))
		})
	}
}

// adapter91ReconcilingRoleStorage is a role storage that also honours
// iam.BuiltInRoleReconciler. The in-memory storage the other adapter tests use
// deliberately does not, because built-in definitions belong to qrdb; this
// double stands in for a qrdb-backed storage so the adapter's delegation can
// be exercised on its success path.
type adapter91ReconcilingRoleStorage struct {
	*iam.MemoryStorage

	report *iam.RoleReconcileReport
	err    error
}

func (s *adapter91ReconcilingRoleStorage) ReconcileBuiltInRoles(_ context.Context, tenantID string) (*iam.RoleReconcileReport, error) {
	if s.err != nil {
		return nil, s.err
	}
	report := s.report
	if report == nil {
		report = &iam.RoleReconcileReport{TenantID: tenantID}
	}
	return report, nil
}

func newAdapter91ReconcilingAdapter(t *testing.T, storage *adapter91ReconcilingRoleStorage) *IAMServiceAdapter {
	t.Helper()

	tenantMgr := &adapter91MockTenantManager{}
	identityStore := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: storage.MemoryStorage,
		RoleStorage: storage,
		Tenants:     tenantMgr,
	})

	return NewIAMServiceAdapter(tenantMgr, identityStore, nil, nil, nil, nil)
}

func TestAdapter91_ReconcileBuiltInRoles_Success(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	storage := &adapter91ReconcilingRoleStorage{
		MemoryStorage: iam.NewMemoryStorage(),
		report: &iam.RoleReconcileReport{
			TenantID: "tenant-1",
			Roles: []iam.RoleReconcileResult{
				{RoleID: "r-admin", Name: "admin", Added: []string{"roles:create"}},
			},
		},
	}
	adapter := newAdapter91ReconcilingAdapter(t, storage)

	report, err := adapter.ReconcileBuiltInRoles(ctx, "tenant-1")

	require.NoError(t, err)
	require.NotNil(t, report)
	assert.Equal(t, "tenant-1", report.TenantID)
	assert.True(t, iam.RoleReconcileChanged(report))
	require.Len(t, report.Roles, 1)
	assert.Equal(t, "admin", report.Roles[0].Name)
}

// TestAdapter91_ReconcileBuiltInRoles_Unsupported is the error path a storage
// that cannot reach qrdb's built-in definitions must take: refuse, rather than
// reconcile a tenant against a set this package invented.
func TestAdapter91_ReconcileBuiltInRoles_Unsupported(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	adapter := createTestIAMAdapter91(t)

	report, err := adapter.ReconcileBuiltInRoles(ctx, "tenant-1")

	require.Error(t, err)
	assert.Nil(t, report)
	assert.ErrorIs(t, err, iam.ErrRoleReconcileUnsupported)
}

// TestAdapter91_ReconcileBuiltInRoles_EmptyTenantID guards the data-plane rule
// that no tenant is assumed: an empty tenant is rejected, never defaulted.
func TestAdapter91_ReconcileBuiltInRoles_EmptyTenantID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	adapter := newAdapter91ReconcilingAdapter(t, &adapter91ReconcilingRoleStorage{
		MemoryStorage: iam.NewMemoryStorage(),
	})

	report, err := adapter.ReconcileBuiltInRoles(ctx, "")

	require.Error(t, err)
	assert.Nil(t, report)
}

// =============================================================================
// Application Operations
// =============================================================================

func TestAdapter91_AppMethods(t *testing.T) {
	t.Parallel()

	registerApp := func(t *testing.T, ctx context.Context, a *IAMServiceAdapter, name string) *iam.Application {
		t.Helper()
		created, err := a.RegisterApp(ctx, &iam.Application{
			TenantID: "tenant-1", Name: name,
			RedirectURIs: []string{"http://localhost/callback"},
			GrantTypes:   []string{"authorization_code"}, ResponseTypes: []string{"code"},
		})
		require.NoError(t, err)
		return created
	}

	tests := []struct {
		name string
		run  func(t *testing.T, ctx context.Context, a *IAMServiceAdapter)
	}{
		{"RegisterApp success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result := registerApp(t, ctx, a, "TestApp")
			assert.Equal(t, "TestApp", result.Name)
			assert.NotEmpty(t, result.ClientID)
		}},
		{"RegisterApp missing name", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.RegisterApp(ctx, &iam.Application{TenantID: "tenant-1", Name: ""})
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"GetApp success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := registerApp(t, ctx, a, "GetTestApp")
			result, err := a.GetApp(ctx, "tenant-1", created.ClientID)
			require.NoError(t, err)
			assert.Equal(t, created.ClientID, result.ClientID)
		}},
		{"GetApp not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.GetApp(ctx, "tenant-1", "nonexistent-app")
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"UpdateApp success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := registerApp(t, ctx, a, "UpdateableApp")
			name := "Updated App"
			result, err := a.UpdateApp(ctx, created.TenantID, created.ClientID, iam.UpdateAppOptions{Name: &name})
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"UpdateApp not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			name := "X"
			result, err := a.UpdateApp(ctx, "tenant-1", "nonexistent", iam.UpdateAppOptions{Name: &name})
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"DeleteApp success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := registerApp(t, ctx, a, "DeleteableApp")
			assert.NoError(t, a.DeleteApp(ctx, "tenant-1", created.ClientID))
		}},
		{"DeleteApp not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			assert.Error(t, a.DeleteApp(ctx, "tenant-1", "nonexistent-app"))
		}},
		{"ListApps success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			apps, total, err := a.ListApps(ctx, "tenant-1", 10, 0)
			require.NoError(t, err)
			assert.NotNil(t, apps)
			assert.Equal(t, len(apps), total)
		}},
		{"RotateAppSecret success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := registerApp(t, ctx, a, "RotateApp")
			result, err := a.RotateAppSecret(ctx, "tenant-1", created.ClientID)
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"RotateAppSecret not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.RotateAppSecret(ctx, "tenant-1", "nonexistent-app")
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t, context.Background(), createTestIAMAdapter91(t))
		})
	}
}

// =============================================================================
// Policy Operations
// =============================================================================

func makeTestPolicy91(name, tenantID string) *iam.Policy {
	return &iam.Policy{
		APIVersion: "iam.quicbaas.io/v1",
		Kind:       "Policy",
		Metadata: iam.PolicyMetadata{
			Name:   name,
			Tenant: tenantID,
		},
		Spec: iam.PolicySpec{
			Subjects: iam.SubjectSelector{
				Users: []string{"*"},
			},
			Rules: []iam.Rule{{
				Name:      "allow-read",
				Effect:    iam.EffectAllow,
				Actions:   []string{"read"},
				Resources: []string{"/*"},
			}},
		},
	}
}

func TestAdapter91_PolicyMethods(t *testing.T) {
	t.Parallel()

	createPolicy := func(t *testing.T, ctx context.Context, a *IAMServiceAdapter, name string) *iam.Policy {
		t.Helper()
		policy := makeTestPolicy91(name, "tenant-1")
		_, err := a.CreatePolicy(ctx, policy)
		require.NoError(t, err)
		return policy
	}

	tests := []struct {
		name string
		run  func(t *testing.T, ctx context.Context, a *IAMServiceAdapter)
	}{
		{"CreatePolicy success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.CreatePolicy(ctx, makeTestPolicy91("test-policy", "tenant-1"))
			require.NoError(t, err)
			assert.Equal(t, "test-policy", result.Metadata.Name)
		}},
		{"CreatePolicy missing required fields", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.CreatePolicy(ctx, &iam.Policy{Metadata: iam.PolicyMetadata{Tenant: "tenant-1"}})
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"GetPolicy success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			createPolicy(t, ctx, a, "get-test-policy")
			result, err := a.GetPolicy(ctx, "tenant-1", "get-test-policy")
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"GetPolicy not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.GetPolicy(ctx, "tenant-1", "nonexistent-policy")
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"UpdatePolicy success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			policy := createPolicy(t, ctx, a, "update-test-policy")
			policy.Spec.Rules[0].Effect = iam.EffectDeny
			result, err := a.UpdatePolicy(ctx, policy)
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"UpdatePolicy not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.UpdatePolicy(ctx, &iam.Policy{Metadata: iam.PolicyMetadata{Name: "nonexistent", Tenant: "tenant-1"}})
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"DeletePolicy success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			createPolicy(t, ctx, a, "delete-test-policy")
			assert.NoError(t, a.DeletePolicy(ctx, "tenant-1", "delete-test-policy"))
		}},
		{"DeletePolicy not found", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			assert.Error(t, a.DeletePolicy(ctx, "tenant-1", "nonexistent-policy"))
		}},
		{"ListPolicies success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			policies, total, err := a.ListPolicies(ctx, "tenant-1", 10, 0)
			require.NoError(t, err)
			assert.NotNil(t, policies)
			assert.Equal(t, len(policies), total)
		}},
		{"ValidatePolicy valid YAML", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			yamlSpec := []byte(`
subjects:
  users: ["*"]
rules:
  - name: allow-read
    effect: allow
    actions: ["read"]
    resources: ["/*"]
`)
			valid, issues, err := a.ValidatePolicy(ctx, "tenant-1", "test-validate", yamlSpec)
			require.NoError(t, err)
			assert.True(t, valid)
			assert.Empty(t, issues)
		}},
		{"ValidatePolicy invalid YAML", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			valid, issues, err := a.ValidatePolicy(ctx, "tenant-1", "", []byte(`{{{{invalid yaml`))
			require.NoError(t, err)
			assert.False(t, valid)
			assert.NotEmpty(t, issues)
		}},
		{"TestPolicy success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			req := &iam.CheckRequest{
				Subject:  iam.Subject{TenantID: "tenant-1", ID: "user-1"},
				Resource: "/test/data",
				Action:   "read",
			}
			result, err := a.TestPolicy(ctx, "tenant-1", req)
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"TestPolicy nil request", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.TestPolicy(ctx, "tenant-1", nil)
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t, context.Background(), createTestIAMAdapter91(t))
		})
	}
}

// =============================================================================
// Delegated Administration Operations
// =============================================================================

func TestAdapter91_NilManager(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		call    func(ctx context.Context, a *IAMServiceAdapter) (any, error)
		wantErr string
	}{
		{"CreateAdminAssignment", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.CreateAdminAssignment(ctx, iam.CreateAdminAssignmentOptions{})
		}, "admin manager"},
		{"GetAdminAssignment", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.GetAdminAssignment(ctx, "assignment-1")
		}, ""},
		{"UpdateAdminAssignment", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.UpdateAdminAssignment(ctx, "a1", iam.UpdateAdminAssignmentOptions{})
		}, ""},
		{"DeleteAdminAssignment", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return nil, a.DeleteAdminAssignment(ctx, "a1")
		}, ""},
		{"ListAdminAssignments", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.ListAdminAssignments(ctx, iam.ListAdminAssignmentsOptions{})
		}, ""},
		{"CheckAdminPermission", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.CheckAdminPermission(ctx, &iam.AdminCheckRequest{})
		}, ""},
		{"StartImpersonation", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.StartImpersonation(ctx, &iam.StartImpersonationOptions{})
		}, ""},
		{"EndImpersonation", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return nil, a.EndImpersonation(ctx, "session-1")
		}, ""},
		{"GetActiveImpersonations", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.GetActiveImpersonations(ctx, 30021)
		}, ""},
		{"GrantConsent", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.GrantConsent(ctx, "t1", 30001, iam.ConsentPurposeMarketing, "1.0", nil, "127.0.0.1", "agent")
		}, ""},
		{"WithdrawConsent", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return nil, a.WithdrawConsent(ctx, "t1", 30001, iam.ConsentPurposeMarketing, "127.0.0.1", "agent")
		}, ""},
		{"GetConsent", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.GetConsent(ctx, "t1", 30001, iam.ConsentPurposeMarketing)
		}, ""},
		{"ListUserConsents", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.ListUserConsents(ctx, "t1", 30001)
		}, ""},
		{"RequestExport", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.RequestExport(ctx, "t1", 30001, 30021, iam.DataExportFormatJSON, nil, nil)
		}, ""},
		{"GetExportStatus", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.GetExportStatus(ctx, "export-1")
		}, ""},
		{"GenerateExport", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.GenerateExport(ctx, "export-1")
		}, ""},
		{"RequestDeletion", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.RequestDeletion(ctx, "t1", 30001, 30021, "reason", nil, nil, 30)
		}, ""},
		{"CancelDeletion", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return nil, a.CancelDeletion(ctx, "del-1", "admin-1")
		}, ""},
		{"ProcessDeletion", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.ProcessDeletion(ctx, "del-1")
		}, ""},
		{"GetDeletionStatus", func(ctx context.Context, a *IAMServiceAdapter) (any, error) {
			return a.GetDeletionStatus(ctx, "del-1")
		}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			adapter := NewIAMServiceAdapter(nil, nil, nil, nil, nil, nil)
			result, err := tt.call(context.Background(), adapter)

			require.Error(t, err)
			assert.Nil(t, result)
			if tt.wantErr != "" {
				assert.Contains(t, err.Error(), tt.wantErr)
			}
		})
	}
}

func TestAdapter91_AdminMethods(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		run  func(t *testing.T, ctx context.Context, a *IAMServiceAdapter)
	}{
		{"CreateAdminAssignment success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.CreateAdminAssignment(ctx, iam.CreateAdminAssignmentOptions{
				UserID: 30021, AdminRole: iam.AdminRoleTenantAdmin, GrantedBy: "super-admin",
			})
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"GetAdminAssignment success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.GetAdminAssignment(ctx, "assignment-1")
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"UpdateAdminAssignment validation error", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			role := iam.AdminRoleReadOnly
			result, err := a.UpdateAdminAssignment(ctx, "assignment-1", iam.UpdateAdminAssignmentOptions{AdminRole: &role})
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"DeleteAdminAssignment success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			assert.NoError(t, a.DeleteAdminAssignment(ctx, "assignment-1"))
		}},
		{"ListAdminAssignments success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.ListAdminAssignments(ctx, iam.ListAdminAssignmentsOptions{})
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"CheckAdminPermission success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.CheckAdminPermission(ctx, &iam.AdminCheckRequest{
				UserID: 30021, Permission: iam.AdminPermission("manage_users"),
			})
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"StartImpersonation validation error", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.StartImpersonation(ctx, &iam.StartImpersonationOptions{
				TargetUserID: 1, TenantID: "tenant-1", Reason: "support ticket",
			})
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"EndImpersonation success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			// The default session names no tenant, so only a system caller
			// may end it (#2745).
			assert.NoError(t, a.EndImpersonation(tenantctx.WithSystem(ctx), "session-1"))
		}},
		{"GetActiveImpersonations success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.GetActiveImpersonations(ctx, 30021)
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// The adapter passes the caller's context through; the gRPC auth
			// interceptor binds the tenant, so bind the system tenant here.
			tt.run(t, tenantctx.WithSystem(context.Background()), createTestIAMAdapter91(t))
		})
	}
}

func TestAdapter91_GDPRMethods(t *testing.T) {
	t.Parallel()

	grantConsent := func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
		t.Helper()
		expires := time.Now().Add(365 * 24 * time.Hour)
		result, err := a.GrantConsent(ctx, "tenant-1", 10001,
			iam.ConsentPurposeMarketing, "1.0", &expires, "127.0.0.1", "TestAgent")
		require.NoError(t, err)
		require.NotNil(t, result)
	}
	requestDeletion := func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) *iam.DataDeletionRequest {
		t.Helper()
		// 30021 erases another account, which takes tenants:delete.
		granted := iam.WithCallerGrantDecider(ctx, func(context.Context, string, string) error { return nil })
		result, err := a.RequestDeletion(granted, "tenant-1", 10001, 30021, "GDPR request", nil, nil, 30)
		require.NoError(t, err)
		require.NotNil(t, result)
		return result
	}

	tests := []struct {
		name string
		run  func(t *testing.T, ctx context.Context, a *IAMServiceAdapter)
	}{
		{"GrantConsent success", grantConsent},
		{"WithdrawConsent success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			grantConsent(t, ctx, a)
			assert.NoError(t, a.WithdrawConsent(ctx, "tenant-1", 10001, iam.ConsentPurposeMarketing, "127.0.0.1", "TestAgent"))
		}},
		{"GetConsent success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			grantConsent(t, ctx, a)
			result, err := a.GetConsent(ctx, "tenant-1", 10001, iam.ConsentPurposeMarketing)
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"ListUserConsents success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.ListUserConsents(ctx, "tenant-1", 10001)
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"RequestExport success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.RequestExport(ctx, "tenant-1", 10001, 30021, iam.DataExportFormatJSON, nil, nil)
			require.NoError(t, err)
			assert.NotNil(t, result)
		}},
		{"GetExportStatus success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created, err := a.RequestExport(ctx, "tenant-1", 10001, 30021, iam.DataExportFormatJSON, nil, nil)
			require.NoError(t, err)
			result, err := a.GetExportStatus(ctx, created.ID)
			require.NoError(t, err)
			assert.Equal(t, created.ID, result.ID)
		}},
		{"GenerateExport unknown export", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.GenerateExport(ctx, "export-1")
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"RequestDeletion success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			requestDeletion(t, ctx, a)
		}},
		{"CancelDeletion unknown deletion", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			assert.Error(t, a.CancelDeletion(ctx, "deletion-1", "admin-1"))
		}},
		{"ProcessDeletion unknown deletion", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			result, err := a.ProcessDeletion(ctx, "deletion-1")
			assert.Error(t, err)
			assert.Nil(t, result)
		}},
		{"GetDeletionStatus success", func(t *testing.T, ctx context.Context, a *IAMServiceAdapter) {
			created := requestDeletion(t, ctx, a)
			result, err := a.GetDeletionStatus(ctx, created.ID)
			require.NoError(t, err)
			assert.Equal(t, created.ID, result.ID)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t, tenantctx.WithTenant(context.Background(), "tenant-1"), createTestIAMAdapter91(t))
		})
	}
}

// =============================================================================
// Helper
// =============================================================================

func strPtr(s string) *string {
	return &s
}

// --- Merged from session_adapter_coverage_test.go ---

// mockSessionStorage implements iam.SessionStorage for testing
type mockSessionStorage struct {
	sessions map[string]*iam.Session
	errGet   error
	errList  error
	errDel   error
}

func newMockSessionStorage() *mockSessionStorage {
	return &mockSessionStorage{
		sessions: make(map[string]*iam.Session),
	}
}

func (m *mockSessionStorage) CreateSession(ctx context.Context, session *iam.Session) error {
	m.sessions[session.ID] = session
	return nil
}

func (m *mockSessionStorage) GetSession(ctx context.Context, sessionID string) (*iam.Session, error) {
	if m.errGet != nil {
		return nil, m.errGet
	}
	s, ok := m.sessions[sessionID]
	if !ok {
		return nil, errors.New("session not found")
	}
	return s, nil
}

func (m *mockSessionStorage) GetSessionsByUser(ctx context.Context, tenantID string, userID uint64) ([]*iam.Session, error) {
	if m.errList != nil {
		return nil, m.errList
	}
	var result []*iam.Session
	for _, s := range m.sessions {
		if s.TenantID == tenantID && (userID == 0 || s.UserID == userID) {
			result = append(result, s)
		}
	}
	return result, nil
}

func (m *mockSessionStorage) UpdateSession(ctx context.Context, session *iam.Session) error {
	m.sessions[session.ID] = session
	return nil
}

func (m *mockSessionStorage) DeleteSession(ctx context.Context, sessionID string) error {
	if m.errDel != nil {
		return m.errDel
	}
	delete(m.sessions, sessionID)
	return nil
}

func (m *mockSessionStorage) DeleteExpiredSessions(ctx context.Context) (int, error) {
	return 0, nil
}

// =============================================================================
// SessionServiceAdapter Tests with Mock SessionStorage
// =============================================================================

func TestSessionServiceAdapter_ListSessions_Success(t *testing.T) {
	storage := newMockSessionStorage()
	storage.sessions["s1"] = &iam.Session{ID: "s1", UserID: 30001, TenantID: "t1", Created: time.Now(), Expires: time.Now().Add(time.Hour)}
	storage.sessions["s2"] = &iam.Session{ID: "s2", UserID: 30001, TenantID: "t1", Created: time.Now(), Expires: time.Now().Add(time.Hour)}
	storage.sessions["s3"] = &iam.Session{ID: "s3", UserID: 30002, TenantID: "t1", Created: time.Now(), Expires: time.Now().Add(time.Hour)}

	adapter := NewSessionServiceAdapter(storage)
	sessions, total, err := adapter.ListSessions(context.Background(), "t1", 30001, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	assert.Len(t, sessions, 2)
}

func TestSessionServiceAdapter_ListSessions_WithPagination(t *testing.T) {
	storage := newMockSessionStorage()
	for i := 0; i < 5; i++ {
		id := "s" + string(rune('a'+i))
		storage.sessions[id] = &iam.Session{ID: id, UserID: 30001, TenantID: "t1", Created: time.Now(), Expires: time.Now().Add(time.Hour)}
	}

	adapter := NewSessionServiceAdapter(storage)

	// With limit
	sessions, total, err := adapter.ListSessions(context.Background(), "t1", 30001, 2, 0)
	require.NoError(t, err)
	assert.Equal(t, 5, total)
	assert.Len(t, sessions, 2)

	// With offset past end
	sessions, total, err = adapter.ListSessions(context.Background(), "t1", 30001, 0, 100)
	require.NoError(t, err)
	assert.Equal(t, 5, total)
	assert.Empty(t, sessions)
}

func TestSessionServiceAdapter_ListSessions_StorageError(t *testing.T) {
	storage := newMockSessionStorage()
	storage.errList = errors.New("storage failure")
	adapter := NewSessionServiceAdapter(storage)

	_, _, err := adapter.ListSessions(context.Background(), "t1", 30001, 0, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "storage failure")
}

func TestSessionServiceAdapter_GetSession_Success(t *testing.T) {
	storage := newMockSessionStorage()
	storage.sessions["s1"] = &iam.Session{ID: "s1", UserID: 30001, TenantID: "t1"}

	adapter := NewSessionServiceAdapter(storage)
	sess, err := adapter.GetSession(context.Background(), "s1")
	require.NoError(t, err)
	assert.Equal(t, "s1", sess.ID)
}

func TestSessionServiceAdapter_GetSession_NotFound(t *testing.T) {
	storage := newMockSessionStorage()
	adapter := NewSessionServiceAdapter(storage)

	_, err := adapter.GetSession(context.Background(), "nonexistent")
	require.Error(t, err)
}

func TestSessionServiceAdapter_RevokeSession_Success(t *testing.T) {
	storage := newMockSessionStorage()
	storage.sessions["s1"] = &iam.Session{ID: "s1", UserID: 30001, TenantID: "t1"}

	adapter := NewSessionServiceAdapter(storage)
	err := adapter.RevokeSession(context.Background(), "s1")
	require.NoError(t, err)

	_, exists := storage.sessions["s1"]
	assert.False(t, exists)
}

func TestSessionServiceAdapter_RevokeAllSessions_Success(t *testing.T) {
	storage := newMockSessionStorage()
	storage.sessions["s1"] = &iam.Session{ID: "s1", UserID: 30001, TenantID: "t1"}
	storage.sessions["s2"] = &iam.Session{ID: "s2", UserID: 30001, TenantID: "t1"}
	storage.sessions["s3"] = &iam.Session{ID: "s3", UserID: 30002, TenantID: "t1"}

	adapter := NewSessionServiceAdapter(storage)
	count, err := adapter.RevokeAllSessions(context.Background(), "t1", 30001)
	require.NoError(t, err)
	assert.Equal(t, 2, count)
}

func TestSessionServiceAdapter_RevokeAllSessions_StorageError(t *testing.T) {
	storage := newMockSessionStorage()
	storage.errList = errors.New("storage failure")

	adapter := NewSessionServiceAdapter(storage)
	_, err := adapter.RevokeAllSessions(context.Background(), "t1", 30001)
	require.Error(t, err)
}

func TestSessionServiceAdapter_RevokeOtherSessions_Success(t *testing.T) {
	storage := newMockSessionStorage()
	storage.sessions["keep"] = &iam.Session{ID: "keep", UserID: 30001, TenantID: "t1"}
	storage.sessions["other1"] = &iam.Session{ID: "other1", UserID: 30001, TenantID: "t1"}
	storage.sessions["other2"] = &iam.Session{ID: "other2", UserID: 30001, TenantID: "t1"}

	adapter := NewSessionServiceAdapter(storage)
	count, err := adapter.RevokeOtherSessions(context.Background(), "t1", "keep")
	require.NoError(t, err)
	assert.Equal(t, 2, count)

	// Verify kept session still exists
	_, err = storage.GetSession(context.Background(), "keep")
	require.NoError(t, err)
}

func TestSessionServiceAdapter_RevokeOtherSessions_KeepNotFound(t *testing.T) {
	storage := newMockSessionStorage()

	adapter := NewSessionServiceAdapter(storage)
	_, err := adapter.RevokeOtherSessions(context.Background(), "t1", "nonexistent")
	require.Error(t, err)
}

func TestSessionServiceAdapter_RevokeOtherSessions_ListError(t *testing.T) {
	storage := newMockSessionStorage()
	storage.sessions["keep"] = &iam.Session{ID: "keep", UserID: 30001, TenantID: "t1"}
	storage.errList = errors.New("list failure")

	adapter := NewSessionServiceAdapter(storage)
	_, err := adapter.RevokeOtherSessions(context.Background(), "t1", "keep")
	require.Error(t, err)
}

// TestIAMServiceAdapter_ListPagesContinue walks the user and role lists page
// by page the way the SDK does (iamPagination: another page while
// offset+returned < total). On BASE the walk stopped after the first page
// because total equalled the page length.
// orderedListStorage lists policies and apps in name order. MemoryStorage
// lists them in map order, which changes between calls, so a page walk over
// it can repeat or skip items whatever total the adapter reports.
type orderedListStorage struct{ *iam.MemoryStorage }

func orderedPage[T any](items []T, opts iam.ListOptions, less func(a, b T) bool) []T {
	sort.Slice(items, func(i, j int) bool { return less(items[i], items[j]) })
	if opts.Offset >= len(items) {
		return []T{}
	}
	end := len(items)
	if opts.Limit > 0 && opts.Offset+opts.Limit < end {
		end = opts.Offset + opts.Limit
	}
	return items[opts.Offset:end]
}

func (s orderedListStorage) ListPolicies(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.Policy, error) {
	all, err := s.MemoryStorage.ListPolicies(ctx, tenantID, iam.ListOptions{})
	if err != nil {
		return nil, err
	}
	return orderedPage(all, opts, func(a, b *iam.Policy) bool { return a.Metadata.Name < b.Metadata.Name }), nil
}

func (s orderedListStorage) ListApps(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.Application, error) {
	all, err := s.MemoryStorage.ListApps(ctx, tenantID, iam.ListOptions{})
	if err != nil {
		return nil, err
	}
	return orderedPage(all, opts, func(a, b *iam.Application) bool { return a.Name < b.Name }), nil
}

// createOrderedListAdapter is createTestIAMAdapter91 with its policy engine
// and app manager backed by orderedListStorage.
func createOrderedListAdapter(t *testing.T) *IAMServiceAdapter {
	t.Helper()
	a := createTestIAMAdapter91(t)
	storage := orderedListStorage{iam.NewMemoryStorage()}
	a.policyEngine = iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage: storage,
		Cache: iam.NewPolicyCache(&iam.CacheConfig{
			TTL:               5 * time.Minute,
			MaxSize:           100,
			BloomFilterSize:   1000,
			BloomFilterHashes: 3,
		}),
	})
	a.appManager = iam.NewAppManager(storage, &adapter91MockTenantManager{})
	return a
}

func TestIAMServiceAdapter_ListPagesContinue(t *testing.T) {
	const limit = 2

	t.Run("users", func(t *testing.T) {
		a := createTestIAMAdapter91(t)
		ctx := context.Background()
		for i := 0; i < 5; i++ {
			_, _, _, err := a.CreateUser(ctx, &iam.User{
				TenantID: "tenant-1", Email: fmt.Sprintf("page%d@example.com", i), Name: "Pager",
			}, 0)
			require.NoError(t, err)
		}
		all, _, err := a.ListUsers(ctx, "tenant-1", 0, 0, nil)
		require.NoError(t, err)
		var want []string
		for _, u := range all {
			want = append(want, fmt.Sprint(u.ID))
		}
		require.GreaterOrEqual(t, len(want), 5)

		var got []string
		offset := 0
		for i := 0; ; i++ {
			require.Less(t, i, 10, "the walk must end")
			page, total, err := a.ListUsers(ctx, "tenant-1", limit, offset, nil)
			require.NoError(t, err)
			for _, u := range page {
				got = append(got, fmt.Sprint(u.ID))
			}
			if total <= offset+len(page) {
				break
			}
			offset += len(page)
		}
		require.Equal(t, want, got)
	})

	t.Run("roles", func(t *testing.T) {
		a := createTestIAMAdapter91(t)
		ctx := context.Background()
		for i := 0; i < 5; i++ {
			_, err := a.CreateRole(ctx, &iam.Role{TenantID: "tenant-1", Name: fmt.Sprintf("pager-%d", i)})
			require.NoError(t, err)
		}
		all, _, err := a.ListRoles(ctx, "tenant-1", 0, 0)
		require.NoError(t, err)
		var want []string
		for _, r := range all {
			want = append(want, fmt.Sprint(r.ID))
		}
		require.GreaterOrEqual(t, len(want), 5)

		var got []string
		offset := 0
		for i := 0; ; i++ {
			require.Less(t, i, 10, "the walk must end")
			page, total, err := a.ListRoles(ctx, "tenant-1", limit, offset)
			require.NoError(t, err)
			for _, r := range page {
				got = append(got, fmt.Sprint(r.ID))
			}
			if total <= offset+len(page) {
				break
			}
			offset += len(page)
		}
		require.Equal(t, want, got)
	})

	t.Run("apps", func(t *testing.T) {
		a := createOrderedListAdapter(t)
		ctx := context.Background()
		want := map[string]bool{}
		for i := 0; i < 5; i++ {
			name := fmt.Sprintf("pager-app-%d", i)
			_, err := a.RegisterApp(ctx, &iam.Application{
				TenantID: "tenant-1", Name: name,
				RedirectURIs: []string{"http://localhost/callback"},
				GrantTypes:   []string{"authorization_code"}, ResponseTypes: []string{"code"},
			})
			require.NoError(t, err)
			want[name] = true
		}

		got := map[string]bool{}
		offset, pages := 0, 0
		for i := 0; ; i++ {
			require.Less(t, i, 10, "the walk must end")
			page, total, err := a.ListApps(ctx, "tenant-1", limit, offset)
			require.NoError(t, err)
			pages++
			for _, app := range page {
				got[app.Name] = true
			}
			if total <= offset+len(page) {
				break
			}
			offset += len(page)
		}
		require.Equal(t, want, got)
		require.Equal(t, 3, pages)
	})

	t.Run("policies", func(t *testing.T) {
		a := createOrderedListAdapter(t)
		ctx := context.Background()
		want := map[string]bool{}
		for i := 0; i < 5; i++ {
			name := fmt.Sprintf("pager-policy-%d", i)
			_, err := a.CreatePolicy(ctx, makeTestPolicy91(name, "tenant-1"))
			require.NoError(t, err)
			want[name] = true
		}

		got := map[string]bool{}
		offset, pages := 0, 0
		for i := 0; ; i++ {
			require.Less(t, i, 10, "the walk must end")
			page, total, err := a.ListPolicies(ctx, "tenant-1", limit, offset)
			require.NoError(t, err)
			pages++
			for _, p := range page {
				got[p.Metadata.Name] = true
			}
			if total <= offset+len(page) {
				break
			}
			offset += len(page)
		}
		require.Equal(t, want, got)
		require.Equal(t, 3, pages)
	})
}
