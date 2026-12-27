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

package iam

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

const (
	// DefaultGracePeriodDays is the built-in grace period for deletion
	// requests, used when the server configures no other default.
	DefaultGracePeriodDays = 30

	// MaxGracePeriodDays is the longest grace period a deletion request may
	// ask for. RequestDeletion refuses a longer one with a
	// GracePeriodOutOfRangeError under ErrValidation.
	MaxGracePeriodDays = 90

	// DefaultExportDownloadTTL is the default time a download link is valid.
	DefaultExportDownloadTTL = 7 * 24 * time.Hour

	// ExportSchemaVersion is the current export schema version.
	ExportSchemaVersion = "1.0"
)

// GDPRAuditLogger defines a minimal interface for audit logging in GDPR operations.
// This avoids conflicts with other AuditLogger definitions in the package.
type GDPRAuditLogger interface {
	// LogGDPREvent logs a GDPR-related audit event
	LogGDPREvent(ctx context.Context, tenantID, userID, action string, details map[string]interface{}) error
}

// ConsentStorage defines the interface for consent persistence operations.
type ConsentStorage interface {
	// CreateConsent stores a new consent record.
	CreateConsent(ctx context.Context, opts CreateConsentOptions) (*Consent, error)

	// GetConsent retrieves a consent by user, tenant, and purpose.
	GetConsent(ctx context.Context, tenantID string, userID uint64, purpose ConsentPurpose) (*Consent, error)

	// UpdateConsent updates an existing consent record.
	UpdateConsent(ctx context.Context, id string, opts UpdateConsentOptions) (*Consent, error)

	// DeleteConsent removes a consent record.
	DeleteConsent(ctx context.Context, id string) error

	// ListConsents retrieves consents matching the filter.
	ListConsents(ctx context.Context, opts ListConsentsOptions) ([]*Consent, error)

	// GetUserConsents retrieves all consents for a user.
	GetUserConsents(ctx context.Context, tenantID string, userID uint64) ([]*Consent, error)
}

// DataExportStorage defines the interface for data export request persistence.
type DataExportStorage interface {
	// CreateExportRequest creates a new export request.
	CreateExportRequest(ctx context.Context, opts CreateDataExportOptions) (*DataExportRequest, error)

	// GetExportRequest retrieves an export request by ID.
	GetExportRequest(ctx context.Context, id string) (*DataExportRequest, error)

	// UpdateExportRequest updates an existing export request.
	UpdateExportRequest(ctx context.Context, req *DataExportRequest) error

	// ListExportRequests retrieves export requests matching the filter.
	ListExportRequests(ctx context.Context, opts ListExportRequestsOptions) ([]*DataExportRequest, error)
}

// DeletionStorage defines the interface for deletion request persistence.
type DeletionStorage interface {
	// CreateDeletionRequest creates a new deletion request.
	CreateDeletionRequest(ctx context.Context, opts CreateDeletionRequestOptions) (*DataDeletionRequest, error)

	// GetDeletionRequest retrieves a deletion request by ID.
	GetDeletionRequest(ctx context.Context, id string) (*DataDeletionRequest, error)

	// UpdateDeletionRequest updates an existing deletion request.
	UpdateDeletionRequest(ctx context.Context, req *DataDeletionRequest) error

	// UpdateDeletionRequestIf writes req only when cond holds for the stored
	// request and nothing changed that request between the read cond saw and
	// the write. It reports whether it wrote. A missing request is a
	// not-found error.
	UpdateDeletionRequestIf(ctx context.Context, req *DataDeletionRequest, cond func(current *DataDeletionRequest) bool) (bool, error)

	// ListDeletionRequests retrieves deletion requests matching the filter.
	ListDeletionRequests(ctx context.Context, opts ListDeletionRequestsOptions) ([]*DataDeletionRequest, error)
}

// GDPRManagerDependencies contains dependencies for the GDPR manager.
type GDPRManagerDependencies struct {
	// Storage backends
	ConsentStorage    ConsentStorage
	DataExportStorage DataExportStorage
	DeletionStorage   DeletionStorage
	UserStorage       UserStorage

	// WebAuthnCredentials removes the subject's registered authenticators
	// during an erasure. Optional: a deployment without WebAuthn has none to
	// remove, and the erasure proceeds with CredentialsDeleted at zero.
	WebAuthnCredentials WebAuthnCredentialReaper
	SessionStorage      SessionStorage

	// Optional audit logger
	AuditLogger GDPRAuditLogger

	// Optional role storage for complete data export
	RoleStorage RoleStorage
}

// GDPRManager manages GDPR compliance operations including consent, data export, and deletion.
type GDPRManager struct {
	mu sync.RWMutex

	// Dependencies
	deps GDPRManagerDependencies

	// Configuration
	defaultGracePeriod time.Duration
	exportDownloadTTL  time.Duration
}

// GracePeriodOutOfRangeError reports a deletion grace period that lies
// outside 1 to Max days. RequestDeletion returns it wrapped in a QBError
// with Code ErrValidation, so every transport answers it as a bad request.
type GracePeriodOutOfRangeError struct {
	// Days is the grace period that was asked for.
	Days int
	// Max is the longest grace period allowed.
	Max int
}

// Error implements the error interface.
func (e *GracePeriodOutOfRangeError) Error() string {
	return "grace_period_days " + strconv.Itoa(e.Days) + " is out of range: the maximum is " + strconv.Itoa(e.Max)
}

// newGracePeriodOutOfRangeError wraps a GracePeriodOutOfRangeError as a
// validation error for the given operation.
func newGracePeriodOutOfRangeError(op string, days int) *dberrors.QBError {
	return &dberrors.QBError{
		Code: dberrors.ErrValidation,
		Op:   op,
		Err:  &GracePeriodOutOfRangeError{Days: days, Max: MaxGracePeriodDays},
	}
}

// GDPRManagerOption configures a GDPRManager at construction.
type GDPRManagerOption func(*gdprManagerSettings)

// gdprManagerSettings holds the values GDPRManagerOption sets.
type gdprManagerSettings struct {
	defaultGracePeriodDays int
}

// WithDefaultDeletionGracePeriodDays sets the grace period, in days, that a
// deletion request takes when it asks for none (0 or less). A value of 0
// keeps DefaultGracePeriodDays. NewGDPRManager refuses a negative value or
// one above MaxGracePeriodDays.
func WithDefaultDeletionGracePeriodDays(days int) GDPRManagerOption {
	return func(s *gdprManagerSettings) {
		s.defaultGracePeriodDays = days
	}
}

// NewGDPRManager creates a new GDPR compliance manager.
func NewGDPRManager(deps GDPRManagerDependencies, opts ...GDPRManagerOption) (*GDPRManager, error) {
	if deps.ConsentStorage == nil {
		return nil, api.NewRequiredFieldError("consent storage")
	}
	if deps.DataExportStorage == nil {
		return nil, api.NewRequiredFieldError("data export storage")
	}
	if deps.DeletionStorage == nil {
		return nil, api.NewRequiredFieldError("deletion storage")
	}
	if deps.UserStorage == nil {
		return nil, api.NewRequiredFieldError("user storage")
	}

	settings := gdprManagerSettings{}
	for _, opt := range opts {
		if opt != nil {
			opt(&settings)
		}
	}
	defaultDays := DefaultGracePeriodDays
	if settings.defaultGracePeriodDays != 0 {
		if settings.defaultGracePeriodDays < 0 || settings.defaultGracePeriodDays > MaxGracePeriodDays {
			return nil, newGracePeriodOutOfRangeError("iam.gdpr.new_manager", settings.defaultGracePeriodDays)
		}
		defaultDays = settings.defaultGracePeriodDays
	}

	return &GDPRManager{
		deps:               deps,
		defaultGracePeriod: time.Duration(defaultDays) * 24 * time.Hour,
		exportDownloadTTL:  DefaultExportDownloadTTL,
	}, nil
}

// defaultGracePeriodDays is the configured default grace period in days.
func (m *GDPRManager) defaultGracePeriodDays() int {
	return int(m.defaultGracePeriod / (24 * time.Hour))
}

// ==================== Consent Management ====================

// GrantConsent records user consent for a specific purpose.
// If consent already exists for the given purpose, it will be updated with the new version.
func (m *GDPRManager) GrantConsent(ctx context.Context, tenantID string, userID uint64, purpose ConsentPurpose, version string, expiresAt *time.Time, ipAddress, userAgent string) (*Consent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !IsValidConsentPurpose(purpose) {
		return nil, NewIAMError(ErrConsentInvalid, "iam.gdpr.grant_consent", "invalid consent purpose", nil)
	}

	// Check if consent already exists - if so, update it
	existing, err := m.deps.ConsentStorage.GetConsent(ctx, tenantID, userID, purpose)
	if err == nil && existing != nil {
		// Update existing consent with new version
		updateOpts := UpdateConsentOptions{
			Status:    ConsentStatusGranted,
			Version:   version,
			ExpiresAt: expiresAt,
			IPAddress: ipAddress,
			UserAgent: userAgent,
		}
		consent, updateErr := m.deps.ConsentStorage.UpdateConsent(ctx, existing.ID, updateOpts)
		if updateErr != nil {
			return nil, api.NewOperationFailedError("update consent", updateErr)
		}

		// Audit log (optional)
		if m.deps.AuditLogger != nil {
			_ = m.deps.AuditLogger.LogGDPREvent(ctx, tenantID, strconv.FormatUint(userID, 10), "consent.updated", map[string]interface{}{
				"purpose":    string(purpose),
				"version":    version,
				"consent_id": consent.ID,
			})
		}
		return consent, nil
	}

	// Create new consent
	opts := CreateConsentOptions{
		UserID:    userID,
		TenantID:  tenantID,
		Purpose:   purpose,
		Status:    ConsentStatusGranted,
		Version:   version,
		ExpiresAt: expiresAt,
		IPAddress: ipAddress,
		UserAgent: userAgent,
	}

	consent, err := m.deps.ConsentStorage.CreateConsent(ctx, opts)
	if err != nil {
		return nil, api.NewOperationFailedError("create consent", err)
	}

	// Audit log (optional)
	if m.deps.AuditLogger != nil {
		_ = m.deps.AuditLogger.LogGDPREvent(ctx, tenantID, strconv.FormatUint(userID, 10), "consent.granted", map[string]interface{}{
			"purpose":    string(purpose),
			"version":    version,
			"consent_id": consent.ID,
		})
	}

	return consent, nil
}

// WithdrawConsent withdraws previously granted consent.
func (m *GDPRManager) WithdrawConsent(ctx context.Context, tenantID string, userID uint64, purpose ConsentPurpose, ipAddress, userAgent string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	consent, err := m.deps.ConsentStorage.GetConsent(ctx, tenantID, userID, purpose)
	if err != nil {
		return err
	}

	updateOpts := UpdateConsentOptions{
		Status:    ConsentStatusWithdrawn,
		IPAddress: ipAddress,
		UserAgent: userAgent,
	}

	_, err = m.deps.ConsentStorage.UpdateConsent(ctx, consent.ID, updateOpts)
	if err != nil {
		return api.NewOperationFailedError("withdraw consent", err)
	}

	// Audit log (optional)
	if m.deps.AuditLogger != nil {
		_ = m.deps.AuditLogger.LogGDPREvent(ctx, tenantID, strconv.FormatUint(userID, 10), "consent.withdrawn", map[string]interface{}{
			"purpose":    string(purpose),
			"consent_id": consent.ID,
		})
	}

	return nil
}

// GetConsent retrieves a specific consent record.
func (m *GDPRManager) GetConsent(ctx context.Context, tenantID string, userID uint64, purpose ConsentPurpose) (*Consent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.deps.ConsentStorage.GetConsent(ctx, tenantID, userID, purpose)
}

// ListUserConsents retrieves all consents for a user.
func (m *GDPRManager) ListUserConsents(ctx context.Context, tenantID string, userID uint64) ([]*Consent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.deps.ConsentStorage.GetUserConsents(ctx, tenantID, userID)
}

// ==================== Data Export ====================

// RequestExport creates a new data export request and starts background processing.
// The export will be processed asynchronously and its status can be checked via GetExportStatus.
func (m *GDPRManager) RequestExport(ctx context.Context, tenantID string, userID, requestedBy uint64, format DataExportFormat, includeCategories, excludeCategories []string) (*DataExportRequest, error) {
	// The export generator writes JSON only; an empty format means JSON.
	if format == "" {
		format = DataExportFormatJSON
	}
	if format != DataExportFormatJSON {
		return nil, &dberrors.QBError{
			Code: ErrDataExportInvalid.Code,
			Op:   "iam.gdpr.request_export",
			Err:  &UnsupportedDataExportFormatError{Format: format},
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Check for existing pending or processing export
	existing, err := m.deps.DataExportStorage.ListExportRequests(ctx, ListExportRequestsOptions{
		UserID:   userID,
		TenantID: tenantID,
		Status:   DataExportStatusPending,
		Limit:    1,
	})
	if err != nil {
		return nil, api.NewOperationFailedError("check existing exports", err)
	}
	if len(existing) > 0 {
		return nil, ErrDataExportPending
	}

	// Also check for processing exports
	processing, err := m.deps.DataExportStorage.ListExportRequests(ctx, ListExportRequestsOptions{
		UserID:   userID,
		TenantID: tenantID,
		Status:   DataExportStatusProcessing,
		Limit:    1,
	})
	if err != nil {
		return nil, api.NewOperationFailedError("check processing exports", err)
	}
	if len(processing) > 0 {
		return nil, ErrDataExportPending
	}

	// Validate categories
	for _, cat := range includeCategories {
		if !IsValidDataCategory(cat) {
			return nil, NewIAMError(ErrDataExportInvalid, "iam.gdpr.request_export", fmt.Sprintf("invalid category: %s", cat), nil)
		}
	}
	for _, cat := range excludeCategories {
		if !IsValidDataCategory(cat) {
			return nil, NewIAMError(ErrDataExportInvalid, "iam.gdpr.request_export", fmt.Sprintf("invalid category: %s", cat), nil)
		}
	}

	opts := CreateDataExportOptions{
		UserID:            userID,
		TenantID:          tenantID,
		RequestedBy:       requestedBy,
		Format:            format,
		IncludeCategories: includeCategories,
		ExcludeCategories: excludeCategories,
	}

	request, err := m.deps.DataExportStorage.CreateExportRequest(ctx, opts)
	if err != nil {
		return nil, api.NewOperationFailedError("create export request", err)
	}

	// Audit log (optional)
	if m.deps.AuditLogger != nil {
		_ = m.deps.AuditLogger.LogGDPREvent(ctx, tenantID, strconv.FormatUint(requestedBy, 10), "data_export.requested", map[string]interface{}{
			"export_id":          request.ID,
			"subject_user_id":    strconv.FormatUint(userID, 10),
			"format":             string(format),
			"include_categories": includeCategories,
			"exclude_categories": excludeCategories,
		})
	}

	// Start background processing of the export. It must outlive the request.
	go m.processExportAsync(request.ID) // #nosec G118 -- the work must outlive the caller; a request-scoped context would cancel it.

	return request, nil
}

// processExportAsync processes an export request in the background.
// This is called automatically by RequestExport and runs in a separate goroutine.
func (m *GDPRManager) processExportAsync(exportID string) {
	// Recover from any panic to prevent crashing the server
	defer func() {
		if r := recover(); r != nil {
			// Log panic but don't crash - mark export as failed
			m.markExportFailed(exportID, fmt.Sprintf("panic during export processing: %v", r))
		}
	}()

	// Use a background context with a reasonable timeout since the original request context may be cancelled
	// The timeout is needed because the underlying storage (Raft) requires a deadline on the context
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Small delay to ensure the request is fully committed and lock is released
	delayTimer := time.NewTimer(50 * time.Millisecond)
	select {
	case <-delayTimer.C:
	case <-ctx.Done():
		delayTimer.Stop()
		return
	}

	// GenerateExport records a failure to collect the data itself. A failed
	// status write is the one error it cannot record, and it leaves the
	// request pending or processing, where nothing picks it up again.
	if _, err := m.GenerateExport(ctx, exportID); err != nil {
		m.markExportFailed(exportID, err.Error())
	}
}

// markExportFailed marks an export as failed with an error message.
// It is used by async processing after a panic or an unrecorded error. A
// request that already reached a final status keeps it, and its message.
func (m *GDPRManager) markExportFailed(exportID, errMsg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	m.mu.Lock()
	defer m.mu.Unlock()

	request, err := m.deps.DataExportStorage.GetExportRequest(ctx, exportID)
	if err != nil {
		return
	}
	if request.Status != DataExportStatusPending && request.Status != DataExportStatusProcessing {
		return
	}

	now := time.Now()
	request.Status = DataExportStatusFailed
	request.ErrorMessage = errMsg
	request.CompletedAt = &now
	_ = m.deps.DataExportStorage.UpdateExportRequest(ctx, request)
}

// GetExportStatus retrieves the status of an export request. A record of
// another tenant is not found.
func (m *GDPRManager) GetExportStatus(ctx context.Context, exportID string) (*DataExportRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.exportInCallerTenant(ctx, "iam.export.status", exportID)
}

// GenerateExport generates a user data export.
// This method is typically called automatically by RequestExport in the background,
// but can also be called directly for synchronous processing or to re-fetch completed exports.
func (m *GDPRManager) GenerateExport(ctx context.Context, exportID string) (*UserDataExport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	request, err := m.deps.DataExportStorage.GetExportRequest(ctx, exportID)
	if err != nil {
		return nil, api.NewOperationFailedError("get export request", err)
	}

	// For completed exports, just regenerate and return the data without status updates
	if request.Status == DataExportStatusCompleted {
		return m.collectUserData(ctx, request)
	}

	// Failed exports cannot be regenerated
	if request.Status == DataExportStatusFailed {
		return nil, api.NewOperationFailedError("export request", &ExportFailedError{Message: request.ErrorMessage})
	}

	// Update status to processing
	now := time.Now()
	request.Status = DataExportStatusProcessing
	request.StartedAt = &now
	if err := m.deps.DataExportStorage.UpdateExportRequest(ctx, request); err != nil {
		return nil, api.NewOperationFailedError("update export status", err)
	}

	// Generate export
	export, err := m.collectUserData(ctx, request)
	if err != nil {
		// Mark as failed
		request.Status = DataExportStatusFailed
		request.ErrorMessage = err.Error()
		completedAt := time.Now()
		request.CompletedAt = &completedAt
		_ = m.deps.DataExportStorage.UpdateExportRequest(ctx, request)
		return nil, api.NewOperationFailedError("collect user data", err)
	}

	// Update status to completed
	completedAt := time.Now()
	expiresAt := completedAt.Add(m.exportDownloadTTL)
	request.Status = DataExportStatusCompleted
	request.CompletedAt = &completedAt
	request.ExpiresAt = &expiresAt
	request.DownloadURL = fmt.Sprintf("/api/v1/tenants/%s/users/%d/gdpr/export/%s/download",
		request.TenantID, request.UserID, exportID)

	if err := m.deps.DataExportStorage.UpdateExportRequest(ctx, request); err != nil {
		return nil, api.NewOperationFailedError("update export completion", err)
	}

	// Audit log (optional)
	if m.deps.AuditLogger != nil {
		_ = m.deps.AuditLogger.LogGDPREvent(ctx, request.TenantID, strconv.FormatUint(request.RequestedBy, 10), "data_export.completed", map[string]interface{}{
			"export_id":       exportID,
			"subject_user_id": strconv.FormatUint(request.UserID, 10),
		})
	}

	return export, nil
}

// collectUserData gathers all user data for export.
func (m *GDPRManager) collectUserData(ctx context.Context, request *DataExportRequest) (*UserDataExport, error) {
	export := &UserDataExport{
		ExportMetadata: ExportMetadata{
			ExportID:      request.ID,
			UserID:        request.UserID,
			TenantID:      request.TenantID,
			ExportedAt:    time.Now(),
			Format:        request.Format,
			Categories:    m.determineCategories(request),
			SchemaVersion: ExportSchemaVersion,
		},
	}

	// Get user profile
	if m.shouldIncludeCategory("profile", request) {
		user, err := m.deps.UserStorage.GetUser(ctx, request.TenantID, request.UserID)
		if err != nil {
			return nil, api.NewOperationFailedError("get user", err)
		}

		export.Profile = &UserProfileExport{
			ID:         user.ID,
			Email:      user.Email,
			Name:       user.Name,
			Attributes: user.Attributes,
			Created:    user.Created,
			Updated:    user.Updated,
			LastAuth:   user.LastAuth,
		}
	}

	// Get sessions
	if m.shouldIncludeCategory("sessions", request) && m.deps.SessionStorage != nil {
		sessions, err := m.deps.SessionStorage.GetSessionsByUser(ctx, request.TenantID, request.UserID)
		if err != nil {
			return nil, api.NewOperationFailedError("list user sessions", err)
		}
		if len(sessions) > 0 {
			export.Sessions = make([]*SessionExport, 0, len(sessions))
			for _, session := range sessions {
				export.Sessions = append(export.Sessions, &SessionExport{
					ID:         session.ID,
					StartedAt:  session.Created,
					ExpiresAt:  session.Expires,
					LastActive: session.LastActivity,
					IPAddress:  session.IPAddress,
					UserAgent:  session.UserAgent,
					AuthMethod: session.AuthMethod,
				})
			}
		}
	}

	// Get consents
	if m.shouldIncludeCategory("consents", request) {
		consents, err := m.deps.ConsentStorage.GetUserConsents(ctx, request.TenantID, request.UserID)
		if err != nil {
			return nil, api.NewOperationFailedError("list user consents", err)
		}
		if len(consents) > 0 {
			export.Consents = make([]*ConsentExport, 0, len(consents))
			for _, consent := range consents {
				export.Consents = append(export.Consents, &ConsentExport{
					Purpose:     consent.Purpose,
					Status:      consent.Status,
					Version:     consent.Version,
					GrantedAt:   consent.GrantedAt,
					WithdrawnAt: consent.WithdrawnAt,
				})
			}
		}
	}

	// NOTE: WebAuthn credential export was removed in Phase 5 of the
	// identity refactor. Credentials are now owned by go-xkms and
	// surfaced through xkms's CredentialStore. A future iteration will
	// add a credential-export hook against the xkms SDK; until then the
	// "credentials" export category is a no-op.

	return export, nil
}

// shouldIncludeCategory determines if a category should be included in the export.
func (m *GDPRManager) shouldIncludeCategory(category string, request *DataExportRequest) bool {
	// Check exclude list first
	for _, exc := range request.ExcludeCategories {
		if exc == category {
			return false
		}
	}

	// If include list is empty, include all (except excluded)
	if len(request.IncludeCategories) == 0 {
		return true
	}

	// Check include list
	for _, inc := range request.IncludeCategories {
		if inc == category {
			return true
		}
	}

	return false
}

// determineCategories determines which categories are included in the export.
func (m *GDPRManager) determineCategories(request *DataExportRequest) []string {
	if len(request.IncludeCategories) > 0 {
		// Filter out excluded categories
		categories := make([]string, 0, len(request.IncludeCategories))
		for _, cat := range request.IncludeCategories {
			excluded := false
			for _, exc := range request.ExcludeCategories {
				if cat == exc {
					excluded = true
					break
				}
			}
			if !excluded {
				categories = append(categories, cat)
			}
		}
		return categories
	}

	// All categories except excluded
	categories := make([]string, 0, len(DataCategories))
	for _, cat := range DataCategories {
		excluded := false
		for _, exc := range request.ExcludeCategories {
			if cat == exc {
				excluded = true
				break
			}
		}
		if !excluded {
			categories = append(categories, cat)
		}
	}
	return categories
}

// ==================== Data Deletion ====================

// RequestDeletion creates a pending data deletion request with a grace
// period. A gracePeriodDays of 0 or less takes the manager's default grace
// period (DefaultGracePeriodDays unless configured otherwise). A value above
// MaxGracePeriodDays is refused with a GracePeriodOutOfRangeError under
// ErrValidation. The request is never processed here: ProcessDeletion
// refuses it until its grace period has ended.
func (m *GDPRManager) RequestDeletion(ctx context.Context, tenantID string, userID, requestedBy uint64, reason string, deleteCategories, preserveCategories []string, gracePeriodDays int) (*DataDeletionRequest, error) {
	// The manager decides the grant itself, before anything is read or
	// written, so no caller can file an erasure of another account without
	// it, whatever transport or in-process path reaches here.
	grant, err := deletionGrant(ctx, tenantID, userID, requestedBy)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Check for existing pending deletion
	existing, err := m.deps.DeletionStorage.ListDeletionRequests(ctx, ListDeletionRequestsOptions{
		UserID:   userID,
		TenantID: tenantID,
		Status:   DeletionStatusPending,
		Limit:    1,
	})
	if err != nil {
		return nil, api.NewOperationFailedError("check existing deletions", err)
	}
	if len(existing) > 0 {
		return nil, ErrDeletionPending
	}

	// Validate categories
	for _, cat := range deleteCategories {
		if !IsValidDataCategory(cat) {
			return nil, NewIAMError(ErrDeletionInvalid, "iam.gdpr.request_deletion", fmt.Sprintf("invalid delete category: %s", cat), nil)
		}
	}
	for _, cat := range preserveCategories {
		if !IsValidDataCategory(cat) {
			return nil, NewIAMError(ErrDeletionInvalid, "iam.gdpr.request_deletion", fmt.Sprintf("invalid preserve category: %s", cat), nil)
		}
	}
	if err := checkErasableDeleteCategories(deleteCategories); err != nil {
		return nil, err
	}
	// Refuse a selection that cannot be carried out as asked. Caught here so
	// the caller learns at request time, not when the erasure runs.
	if err := m.validateDeletionCategories(deleteCategories, preserveCategories); err != nil {
		return nil, err
	}

	// Every transport passes the caller's value through; the manager alone
	// decides the default and the bound.
	if gracePeriodDays > MaxGracePeriodDays {
		return nil, newGracePeriodOutOfRangeError("iam.gdpr.request_deletion", gracePeriodDays)
	}
	if gracePeriodDays <= 0 {
		gracePeriodDays = m.defaultGracePeriodDays()
	}

	opts := CreateDeletionRequestOptions{
		UserID:             userID,
		TenantID:           tenantID,
		RequestedBy:        requestedBy,
		Reason:             reason,
		DeleteCategories:   deleteCategories,
		PreserveCategories: preserveCategories,
		GracePeriodDays:    gracePeriodDays,
	}
	// The grant decided above is stored with the request; the deletion
	// worker refuses a request without it.
	opts.Authorization = &DeletionAuthorization{
		SubjectUserID: userID,
		TenantID:      tenantID,
		RequestedBy:   requestedBy,
		Grant:         grant,
		RecordedAt:    time.Now(),
	}

	request, err := m.deps.DeletionStorage.CreateDeletionRequest(ctx, opts)
	if err != nil {
		return nil, api.NewOperationFailedError("create deletion request", err)
	}

	// Audit log (optional)
	if m.deps.AuditLogger != nil {
		_ = m.deps.AuditLogger.LogGDPREvent(ctx, tenantID, strconv.FormatUint(requestedBy, 10), "data_deletion.requested", map[string]interface{}{
			"deletion_id":         request.ID,
			"subject_user_id":     strconv.FormatUint(userID, 10),
			"grace_period_days":   gracePeriodDays,
			"delete_categories":   deleteCategories,
			"preserve_categories": preserveCategories,
		})
	}

	return request, nil
}

// CancelDeletion cancels a pending deletion request during grace period. A
// record of another tenant is not found.
func (m *GDPRManager) CancelDeletion(ctx context.Context, deletionID, cancelledBy string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	request, err := m.deletionInCallerTenant(ctx, "iam.deletion.cancel", deletionID)
	if err != nil {
		return api.NewOperationFailedError("get deletion request", err)
	}

	if request.Status != DeletionStatusPending {
		return ErrDeletionInProgress
	}

	now := time.Now()
	request.Status = DeletionStatusCancelled
	request.CancelledAt = &now
	request.CancelledBy = cancelledBy

	written, err := m.deps.DeletionStorage.UpdateDeletionRequestIf(ctx, request, func(c *DataDeletionRequest) bool {
		return c.Status == DeletionStatusPending
	})
	if err != nil {
		return api.NewOperationFailedError("cancel deletion", err)
	}
	if !written {
		return ErrDeletionInProgress
	}

	// Audit log (optional)
	if m.deps.AuditLogger != nil {
		_ = m.deps.AuditLogger.LogGDPREvent(ctx, request.TenantID, cancelledBy, "data_deletion.cancelled", map[string]interface{}{
			"deletion_id":     deletionID,
			"subject_user_id": strconv.FormatUint(request.UserID, 10),
		})
	}

	return nil
}

// ProcessDeletion executes a deletion request after grace period. A request
// without a stored authorization record matching it is refused with
// ErrDeletionNotAuthorized, marked failed and never erased.
func (m *GDPRManager) ProcessDeletion(ctx context.Context, deletionID string) (*DeletionSummary, error) {
	return m.processDeletion(ctx, deletionID, time.Now(), false)
}

// abandonedDeletionAfter is how long a request may stay processing before it
// counts as abandoned by the server that claimed it. One sweep pass is
// bounded well below it, so the sweep claims such a request again and
// re-runs the erasure. A server slower than this may still be erasing when
// another reclaims the request; the two runs overlap safely only because
// every erasure step treats an already-deleted record (not found) as done,
// so a resumed or doubled run converges on the same result. A step that
// does not tolerate not-found must not be added to the erasure.
const abandonedDeletionAfter = time.Hour

// processDeletion claims and runs a deletion at now. With reclaim false it
// claims a pending request whose grace period is over; with reclaim true it
// claims a request abandoned in processing and resumes its erasure. Before
// any other check it requires the request's stored authorization record
// (deletionAuthorized); a request is never authorized from its RequestedBy
// alone. A failed read returns before any write.
func (m *GDPRManager) processDeletion(ctx context.Context, deletionID string, now time.Time, reclaim bool) (*DeletionSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	request, err := m.deps.DeletionStorage.GetDeletionRequest(ctx, deletionID)
	if err != nil {
		return nil, api.NewOperationFailedError("get deletion request", err)
	}

	claimable := func(c *DataDeletionRequest) bool {
		return c.Status == DeletionStatusPending
	}
	if reclaim {
		claimable = func(c *DataDeletionRequest) bool {
			return c.Status == DeletionStatusProcessing && c.StartedAt != nil && now.Sub(*c.StartedAt) > abandonedDeletionAfter
		}
	}

	// Refuse a request without a stored authorization record before any
	// other check passes it on. The failed status lands only while the
	// request is still claimable, so a cancel or another claim wins.
	if !deletionAuthorized(request) {
		request.Status = DeletionStatusFailed
		request.ErrorMessage = "deletion request has no stored authorization record"
		completedAt := time.Now()
		request.CompletedAt = &completedAt
		_, _ = m.deps.DeletionStorage.UpdateDeletionRequestIf(ctx, request, claimable)
		if m.deps.AuditLogger != nil {
			_ = m.deps.AuditLogger.LogGDPREvent(ctx, request.TenantID, strconv.FormatUint(request.RequestedBy, 10), "data_deletion.refused", map[string]interface{}{
				"deletion_id":     deletionID,
				"subject_user_id": strconv.FormatUint(request.UserID, 10),
				"reason":          "no stored authorization record",
			})
		}
		return nil, ErrDeletionNotAuthorized
	}

	if reclaim {
		if !claimable(request) {
			return nil, api.NewInvalidInputError("deletion request is not an abandoned processing request")
		}
	} else {
		if request.Status != DeletionStatusPending {
			return nil, api.NewInvalidInputError("deletion request is not in pending status")
		}

		// Check grace period
		if request.GracePeriodEndsAt != nil && now.Before(*request.GracePeriodEndsAt) {
			return nil, ErrGracePeriodActive
		}
	}

	// Claim the request: the write lands only while the stored request is
	// still claimable, still authorized and still the revision checked
	// above, so a cancel, another server's claim or a correction of the
	// request that came first wins.
	validated := copyDataDeletionRequest(request)
	claimedAt := now
	request.Status = DeletionStatusProcessing
	request.StartedAt = &claimedAt
	claimed, err := m.deps.DeletionStorage.UpdateDeletionRequestIf(ctx, request, func(c *DataDeletionRequest) bool {
		return claimable(c) && deletionAuthorized(c) && sameDeletionRevision(c, validated)
	})
	if err != nil {
		return nil, api.NewOperationFailedError("update deletion status", err)
	}
	if !claimed {
		if reclaim {
			return nil, api.NewInvalidInputError("deletion request is not an abandoned processing request")
		}
		return nil, api.NewInvalidInputError("deletion request is not in pending status")
	}
	// The final status is written only over this server's own claim.
	stillClaimed := func(c *DataDeletionRequest) bool {
		return c.Status == DeletionStatusProcessing && c.StartedAt != nil && c.StartedAt.Equal(claimedAt)
	}

	// Execute deletion
	summary, err := m.deleteUserData(ctx, request, reclaim)
	if err != nil {
		// Mark as failed
		request.Status = DeletionStatusFailed
		request.ErrorMessage = err.Error()
		completedAt := time.Now()
		request.CompletedAt = &completedAt
		_, _ = m.deps.DeletionStorage.UpdateDeletionRequestIf(ctx, request, stillClaimed)
		return nil, api.NewOperationFailedError("delete user data", err)
	}

	// Update status to completed
	completedAt := time.Now()
	request.Status = DeletionStatusCompleted
	request.CompletedAt = &completedAt
	request.DeletedDataSummary = summary

	written, err := m.deps.DeletionStorage.UpdateDeletionRequestIf(ctx, request, stillClaimed)
	if err != nil {
		return nil, api.NewOperationFailedError("update deletion completion", err)
	}
	if !written {
		return nil, api.NewOperationFailedError("update deletion completion", ErrDeletionInProgress)
	}

	// Audit log (optional)
	if m.deps.AuditLogger != nil {
		_ = m.deps.AuditLogger.LogGDPREvent(ctx, request.TenantID, strconv.FormatUint(request.RequestedBy, 10), "data_deletion.completed", map[string]interface{}{
			"deletion_id":     deletionID,
			"subject_user_id": strconv.FormatUint(request.UserID, 10),
			"summary":         summary,
		})
	}

	return summary, nil
}

// deletionAuthorized reports whether request carries a stored authorization
// record that matches it: same subject, tenant and requester, and the grant
// that requester needs (self for the subject, tenants:delete for anyone
// else). RequestedBy alone never authorizes a request.
func deletionAuthorized(request *DataDeletionRequest) bool {
	a := request.Authorization
	if a == nil {
		return false
	}
	if a.SubjectUserID != request.UserID || a.TenantID != request.TenantID || a.RequestedBy != request.RequestedBy {
		return false
	}
	switch a.Grant {
	case DeletionGrantSelf:
		return request.RequestedBy == request.UserID
	case DeletionGrantTenantsDelete:
		return true
	default:
		return false
	}
}

// deletionGrantResource and deletionGrantAction name the grant an erasure of
// an account other than the caller's own takes.
const (
	deletionGrantResource = "tenants"
	deletionGrantAction   = "delete"
)

// DeletionGrantError reports that an erasure request was refused because the
// caller does not hold tenants:delete for it, or the grant could not be
// decided (no decider bound in the request's context).
type DeletionGrantError struct {
	TenantID      string
	SubjectUserID uint64
	Cause         error
}

func (e *DeletionGrantError) Error() string {
	return "erasing account " + strconv.FormatUint(e.SubjectUserID, 10) + " in tenant " + e.TenantID +
		" requires " + DeletionGrantTenantsDelete
}

func (e *DeletionGrantError) Unwrap() error { return e.Cause }

// deletionGrant decides the grant an erasure request is filed under. A
// request is the subject's own only when the caller asks for its own
// account in its own tenant: an authenticated caller of another tenant
// naming the same account ID is not the subject. Anything else takes
// tenants:delete, decided with the decider the transport bound in ctx; with
// none bound the request is refused.
func deletionGrant(ctx context.Context, tenantID string, userID, requestedBy uint64) (string, error) {
	if requestedBy == userID && !callerOfOtherTenant(ctx, tenantID) {
		return DeletionGrantSelf, nil
	}
	if err := RequireCallerGrant(ctx, deletionGrantResource, deletionGrantAction); err != nil {
		return "", &dberrors.QBError{
			Code: dberrors.ErrForbidden,
			Op:   "iam.gdpr.request_deletion",
			Err:  &DeletionGrantError{TenantID: tenantID, SubjectUserID: userID, Cause: err},
		}
	}
	return DeletionGrantTenantsDelete, nil
}

// callerOfOtherTenant reports whether ctx carries an authenticated identity
// bound to a tenant other than tenantID.
func callerOfOtherTenant(ctx context.Context, tenantID string) bool {
	identity := qrdbsdk.IdentityFromContext(ctx)
	return identity != nil && identity.TenantID != "" && identity.TenantID != tenantID
}

// sameDeletionRevision reports whether the stored request still carries the
// fields the deletion worker validated: the subject, tenant, requester,
// status, deadline, claim time, categories and authorization record. Times
// are compared with Equal, since a store may decode them from JSON.
func sameDeletionRevision(current, validated *DataDeletionRequest) bool {
	if current.UserID != validated.UserID || current.TenantID != validated.TenantID ||
		current.RequestedBy != validated.RequestedBy || current.Status != validated.Status {
		return false
	}
	if !sameTimePtr(current.GracePeriodEndsAt, validated.GracePeriodEndsAt) ||
		!sameTimePtr(current.StartedAt, validated.StartedAt) {
		return false
	}
	if !slices.Equal(current.DeleteCategories, validated.DeleteCategories) ||
		!slices.Equal(current.PreserveCategories, validated.PreserveCategories) {
		return false
	}
	a, b := current.Authorization, validated.Authorization
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.SubjectUserID == b.SubjectUserID && a.TenantID == b.TenantID &&
		a.RequestedBy == b.RequestedBy && a.Grant == b.Grant && a.RecordedAt.Equal(b.RecordedAt)
}

// sameTimePtr reports whether both times are unset or both are set to the
// same instant.
func sameTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// ExpiredDeletionReport counts the outcome of one ProcessExpiredDeletions
// pass. Processed is the number of requests erased and marked completed;
// Failed is the number of expired requests the pass could not finish. A
// request still pending after a failure is retried by the next pass; one the
// erasure marked failed is not re-run. A request abandoned in processing
// (its final status write failed or its server stopped) is reclaimed by a
// later pass and counted here like a pending one.
type ExpiredDeletionReport struct {
	Processed int
	Failed    int
	// FailedTenants is the number of tenants whose requests could not be
	// listed this pass; the next pass retries them.
	FailedTenants int
}

// deletionTenantLister is implemented by a deletion storage that lists one
// tenant at a time, so the sweep can go past a tenant it cannot reach.
type deletionTenantLister interface {
	DeletionTenants(ctx context.Context) ([]string, error)
}

// ProcessExpiredDeletions processes every pending deletion request, across
// all tenants, whose grace window has ended at now. A request that is
// cancelled or still inside its window when it is reached is skipped. Any
// other failure is counted, audited as data_deletion.failed when an audit
// logger is configured, and the pass continues with the next request. A
// listing error is returned before any request is processed; a cancelled
// context ends the pass with the counts so far. A request processing for
// longer than abandonedDeletionAfter is reclaimed and its erasure re-run.
// A request without a stored authorization record is refused, marked
// failed and counted as failed; nothing of its subject is erased.
func (m *GDPRManager) ProcessExpiredDeletions(ctx context.Context, now time.Time) (ExpiredDeletionReport, error) {
	var report ExpiredDeletionReport

	// ProcessDeletion takes m.mu for each request, so the listing runs
	// without it.
	if lister, ok := m.deps.DeletionStorage.(deletionTenantLister); ok {
		tenantIDs, err := lister.DeletionTenants(ctx)
		if err != nil {
			return report, api.NewOperationFailedError("list pending deletion requests", err)
		}
		// Each tenant is listed on its own: a tenant that cannot be reached
		// (a sealed barrier tenant) is counted and the pass goes on.
		for _, tid := range tenantIDs {
			pending, processing, err := m.listSweepDeletions(ctx, tid)
			if err != nil {
				report.FailedTenants++
				continue
			}
			if err := m.processListedDeletions(ctx, now, pending, processing, &report); err != nil {
				return report, err
			}
		}
		return report, nil
	}

	pending, processing, err := m.listSweepDeletions(ctx, "")
	if err != nil {
		return report, err
	}
	err = m.processListedDeletions(ctx, now, pending, processing, &report)
	return report, err
}

// listSweepDeletions lists the pending and processing requests of tenantID,
// or of every tenant when tenantID is empty.
func (m *GDPRManager) listSweepDeletions(ctx context.Context, tenantID string) (pending, processing []*DataDeletionRequest, err error) {
	pending, err = m.deps.DeletionStorage.ListDeletionRequests(ctx, ListDeletionRequestsOptions{
		TenantID: tenantID,
		Status:   DeletionStatusPending,
	})
	if err != nil {
		return nil, nil, api.NewOperationFailedError("list pending deletion requests", err)
	}
	processing, err = m.deps.DeletionStorage.ListDeletionRequests(ctx, ListDeletionRequestsOptions{
		TenantID: tenantID,
		Status:   DeletionStatusProcessing,
	})
	if err != nil {
		return nil, nil, api.NewOperationFailedError("list processing deletion requests", err)
	}
	return pending, processing, nil
}

// processListedDeletions runs the expired pending requests and reclaims the
// abandoned processing ones, adding each outcome to report.
func (m *GDPRManager) processListedDeletions(ctx context.Context, now time.Time, pending, processing []*DataDeletionRequest, report *ExpiredDeletionReport) error {
	for _, request := range pending {
		if request.Status != DeletionStatusPending || request.GracePeriodEndsAt == nil || now.Before(*request.GracePeriodEndsAt) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := m.ProcessDeletion(ctx, request.ID)
		m.countDeletionOutcome(ctx, request, err, report)
	}

	for _, request := range processing {
		if request.Status != DeletionStatusProcessing || request.StartedAt == nil || !request.StartedAt.Before(now.Add(-abandonedDeletionAfter)) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := m.processDeletion(ctx, request.ID, now, true)
		m.countDeletionOutcome(ctx, request, err, report)
	}
	return nil
}

// countDeletionOutcome adds one processed request to report: a success is
// Processed; a request now inside its grace window, cancelled or completed
// elsewhere is skipped; any other failure is Failed and audited.
func (m *GDPRManager) countDeletionOutcome(ctx context.Context, request *DataDeletionRequest, err error, report *ExpiredDeletionReport) {
	if err == nil {
		report.Processed++
		return
	}
	if IsGracePeriodActive(err) || m.deletionNoLongerPending(ctx, request.ID) {
		return
	}
	report.Failed++
	if m.deps.AuditLogger != nil {
		_ = m.deps.AuditLogger.LogGDPREvent(ctx, request.TenantID, strconv.FormatUint(request.RequestedBy, 10), "data_deletion.failed", map[string]interface{}{
			"deletion_id":     request.ID,
			"subject_user_id": strconv.FormatUint(request.UserID, 10),
		})
	}
}

// deletionNoLongerPending reports whether another caller cancelled or
// completed the request after the pass listed it, so that ProcessDeletion
// refused it as not pending: ProcessExpiredDeletions skips such a request
// rather than counting it as a failure.
func (m *GDPRManager) deletionNoLongerPending(ctx context.Context, deletionID string) bool {
	current, err := m.deps.DeletionStorage.GetDeletionRequest(ctx, deletionID)
	if err != nil {
		return false
	}
	return current.Status == DeletionStatusCancelled || current.Status == DeletionStatusCompleted
}

// GetDeletionStatus retrieves the status of a deletion request. A record of
// another tenant is not found.
func (m *GDPRManager) GetDeletionStatus(ctx context.Context, deletionID string) (*DataDeletionRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.deletionInCallerTenant(ctx, "iam.deletion.status", deletionID)
}

// deletionCategorySelector reports, for a deletion request's category lists,
// whether a given category is in scope for deletion. Preserve wins over
// delete, and an empty delete list means "everything not preserved".
//
// It is a package-level helper rather than a closure so the conflict check
// below and the erasure itself decide scope with the SAME code. A validation
// that models scope differently from the execution it guards is a validation
// that eventually stops guarding it.
func deletionCategorySelector(deleteCategories, preserveCategories []string) func(string) bool {
	return func(category string) bool {
		for _, preserve := range preserveCategories {
			if preserve == category {
				return false
			}
		}
		if len(deleteCategories) == 0 {
			return true
		}
		for _, del := range deleteCategories {
			if del == category {
				return true
			}
		}
		return false
	}
}

// validateDeletionCategories rejects a category selection that cannot be
// carried out as asked: erasing the profile while EXPLICITLY preserving the
// subject's WebAuthn credentials.
//
// WHY THAT PARTICULAR PAIR IS A CONFLICT. The credential store is keyed by
// (tenant, email). Deleting the profile removes the only address that names
// those credentials, and the admin list/delete verbs resolve a user id to an
// email — so once the profile is gone, nothing in the product can name the
// credential that was kept, let alone remove it. What survives is not a
// preserved credential; it is an unreachable one, and it will refuse the
// address to whoever is issued it next (go-quicbaas#273).
//
// Deleting them anyway is not the answer either: PreserveCategories is a legal
// instruction, and a preserve that the system quietly overrides is worse than
// no preserve at all. Neither half can be honoured without breaking the other,
// so the request is refused with an explanation instead of silently picking a
// side.
//
// AN OMISSION IS NOT A PRESERVE. A request that deletes ["profile", "sessions"]
// has not asked to retain credentials — it has not mentioned them. Deleting the
// identity carries its authenticators with it, the way it carries the broker
// profile, so credentials are in scope whenever the profile is (see
// deletionCredentialsInScope). Only an explicit PreserveCategories entry states
// an intent this can contradict, and only that is refused.
//
// IT IS A METHOD, NOT A PURE FUNCTION, because the conflict only exists where
// there is a credential store to strand something in. On a deployment without
// WebAuthn the same pair of categories is a preserve of nothing, and refusing
// it would invent a hard failure for a request that is perfectly coherent
// there.
func (m *GDPRManager) validateDeletionCategories(deleteCategories, preserveCategories []string) error {
	if m.deps.WebAuthnCredentials == nil {
		return nil
	}
	shouldDelete := deletionCategorySelector(deleteCategories, preserveCategories)
	if !shouldDelete("profile") {
		return nil
	}
	for _, preserve := range preserveCategories {
		if preserve == "credentials" {
			return NewIAMError(ErrDeletionInvalid, "iam.gdpr.validate_categories",
				"conflicting categories: deleting \"profile\" while preserving \"credentials\" would leave the "+
					"subject's WebAuthn credentials stored under an email address that no longer resolves to a "+
					"user, where no surface can list or remove them and they would block that address from "+
					"registering again; either drop \"credentials\" from the preserve list, or preserve "+
					"\"profile\" alongside it",
				nil)
		}
	}
	return nil
}

// deletionCredentialsInScope reports whether an erasure must remove the
// subject's WebAuthn credentials.
//
// Credentials go when they are selected, and also when the profile goes: an
// authenticator cannot outlive the identity it authenticates, and leaving one
// behind strands it beyond any surface's reach. The case where that coupling
// would override an explicit preserve never reaches here —
// validateDeletionCategories refuses it as a conflicting request.
func deletionCredentialsInScope(shouldDelete func(string) bool) bool {
	return shouldDelete("credentials") || shouldDelete("profile")
}

// unerasableDeleteCategories are valid data categories that deleteUserData
// has no erasure for: roles, MFA enrolments and audit logs. Naming one as a
// delete category would let the request reach Completed having erased
// nothing it asked for, so it is refused. A preserve list may still name
// them: preserving what is never erased is harmless.
var unerasableDeleteCategories = map[string]bool{
	"roles":      true,
	"mfa":        true,
	"audit_logs": true,
}

// checkErasableDeleteCategories refuses an explicit delete category the
// worker cannot erase. An empty list (erase everything) is accepted.
func checkErasableDeleteCategories(deleteCategories []string) error {
	for _, cat := range deleteCategories {
		if unerasableDeleteCategories[cat] {
			return NewIAMError(ErrDeletionInvalid, "iam.gdpr.request_deletion",
				fmt.Sprintf("deletion of category %q is not supported", cat), nil)
		}
	}
	return nil
}

// deleteUserData performs the actual data deletion.
func (m *GDPRManager) deleteUserData(ctx context.Context, request *DataDeletionRequest, resumed bool) (*DeletionSummary, error) {
	summary := &DeletionSummary{
		AdditionalData: make(map[string]int),
	}

	// Re-check the category conflict here, not only at request time: a request
	// persisted before this validation existed would otherwise reach the
	// erasure and orphan a credential.
	//
	// This marks the request failed, and a failed request is TERMINAL — cancel
	// accepts only pending rows and process rejects non-pending ones — so the
	// remedy is to file a new deletion request with categories that agree, not
	// to amend this one. That is still the better end: a request the operator
	// must re-file is recoverable, and the orphaned credential is not.
	//
	// A stored request naming a category this worker cannot erase fails the
	// same way, instead of completing having erased nothing it asked for.
	if err := checkErasableDeleteCategories(request.DeleteCategories); err != nil {
		return nil, err
	}
	if err := m.validateDeletionCategories(request.DeleteCategories, request.PreserveCategories); err != nil {
		return nil, err
	}

	// Determine what to delete (everything except preserved)
	shouldDelete := deletionCategorySelector(request.DeleteCategories, request.PreserveCategories)

	// Claim the account before any sweep, as IdentityStore.DeleteUser does:
	// a deleting account refuses new credentials, so a passkey registered
	// while the sweeps below run cannot outlive the erasure. Re-marking is a
	// no-op; on a resumed erasure a profile already gone was claimed and
	// deleted by the earlier pass.
	if shouldDelete("profile") {
		if err := m.deps.UserStorage.MarkUserDeleting(ctx, request.TenantID, request.UserID); err != nil && (!resumed || !dberrors.IsNotFound(err)) {
			return nil, api.NewOperationFailedError("mark user deleting", err)
		}
	}

	// Delete sessions
	if shouldDelete("sessions") && m.deps.SessionStorage != nil {
		// A session that cannot be listed or removed fails the erasure: the
		// request is completed only once its data is gone, and the summary
		// counts confirmed removals only. On a resumed erasure a session that
		// is already gone was removed by the earlier pass.
		sessions, err := m.deps.SessionStorage.GetSessionsByUser(ctx, request.TenantID, request.UserID)
		if err != nil {
			return nil, api.NewOperationFailedError("list user sessions", err)
		}
		for _, session := range sessions {
			if err := m.deps.SessionStorage.DeleteSession(ctx, session.ID); err != nil {
				if resumed && dberrors.IsNotFound(err) {
					continue
				}
				return nil, api.NewOperationFailedError("delete session", err)
			}
			summary.SessionsDeleted++
		}
	}

	// Delete WebAuthn credentials. This is the xkms-backed deletion hook the
	// note here used to be waiting for.
	//
	// It runs BEFORE the profile is deleted and fails the erasure closed,
	// because the credential store is keyed by (tenant, email): once the
	// profile is gone the address is gone with it, and the credential can no
	// longer be named — let alone by an erasure that has already reported
	// success. A stored credential is personal data (a public key bound to
	// this person's authenticator, with its model and transports), so leaving
	// it behind fails the request it claims to have completed, and it would
	// go on to block whoever is issued that address next, which is
	// go-quicbaas#273 with a legal obligation attached.
	//
	// An explicit preserve of "credentials" alongside a profile deletion never
	// reaches here — validateDeletionCategories refuses that request, at
	// request time and again above — so this coupling can never override a
	// stated intent to retain.
	if deletionCredentialsInScope(shouldDelete) && m.deps.WebAuthnCredentials != nil {
		user, err := m.deps.UserStorage.GetUser(ctx, request.TenantID, request.UserID)
		// A resumed erasure whose profile is already gone has erased the
		// credentials too: they go before the profile.
		alreadyErased := resumed && dberrors.IsNotFound(err)
		if err != nil && !alreadyErased {
			return nil, api.NewOperationFailedError("resolve user for credential erasure", err)
		}
		if !alreadyErased && user != nil && user.Email != "" {
			deleted, dErr := m.deps.WebAuthnCredentials.DeleteCredentials(ctx, request.TenantID, user.Email)
			if dErr != nil {
				return nil, api.NewOperationFailedError("delete webauthn credentials", dErr)
			}
			summary.CredentialsDeleted = deleted
		}
	}

	// Delete consents
	if shouldDelete("consents") {
		// As with sessions: a consent record left behind fails the erasure.
		consents, err := m.deps.ConsentStorage.GetUserConsents(ctx, request.TenantID, request.UserID)
		if err != nil {
			return nil, api.NewOperationFailedError("list user consents", err)
		}
		for _, consent := range consents {
			if err := m.deps.ConsentStorage.DeleteConsent(ctx, consent.ID); err != nil {
				if resumed && dberrors.IsNotFound(err) {
					continue
				}
				return nil, api.NewOperationFailedError("delete consent", err)
			}
			summary.ConsentsDeleted++
		}
	}

	// Anonymize audit logs (don't delete for compliance)
	if shouldDelete("audit_logs") && m.deps.AuditLogger != nil {
		// Note: Actual anonymization would be implemented in the audit logger
		// For now, we just mark it in the summary
		summary.AuditLogsAnonymized = 0 // Would be populated by actual anonymization
	}

	// Delete user profile (last step)
	if shouldDelete("profile") {
		if err := m.deps.UserStorage.DeleteUser(ctx, request.TenantID, request.UserID); err != nil && (!resumed || !dberrors.IsNotFound(err)) {
			return nil, api.NewOperationFailedError("delete user profile", err)
		}
		summary.ProfileDeleted = true
	}

	return summary, nil
}

// generateID generates a cryptographically secure random ID.
func generateID() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

// ExportFailedError indicates a data export request has failed.
type ExportFailedError struct {
	Message string
}

// Error implements the error interface.
func (e *ExportFailedError) Error() string {
	return "export request failed: " + e.Message
}
