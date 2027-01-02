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
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// AdminStorage defines the interface for admin assignment persistence operations.
// Implementations must provide thread-safe, atomic operations for admin assignment data.
type AdminStorage interface {
	// CreateAssignment stores a new admin assignment.
	// Returns ErrAlreadyExists if an assignment with the same ID exists.
	CreateAssignment(ctx context.Context, assignment *AdminAssignment) error

	// GetAssignment retrieves an admin assignment by ID.
	// Returns ErrAdminAssignmentNotFound if the assignment does not exist.
	// A revocation marker (AdminAssignment.DeletedAt) is returned as stored.
	GetAssignment(ctx context.Context, id string) (*AdminAssignment, error)

	// UpdateAssignment updates an existing admin assignment.
	// Returns ErrAdminAssignmentNotFound if the assignment does not exist.
	UpdateAssignment(ctx context.Context, assignment *AdminAssignment) error

	// DeleteAssignment removes an admin assignment.
	// Returns ErrAdminAssignmentNotFound if the assignment does not exist.
	DeleteAssignment(ctx context.Context, id string) error

	// ListAssignments retrieves admin assignments with pagination and
	// filtering, revocation markers only with IncludeDeleted.
	ListAssignments(ctx context.Context, opts ListAdminAssignmentsOptions) ([]*AdminAssignment, error)

	// GetUserAssignments retrieves all active assignments for a specific user.
	GetUserAssignments(ctx context.Context, userID uint64) ([]*AdminAssignment, error)
}

// ImpersonationStorage defines the interface for impersonation session persistence.
type ImpersonationStorage interface {
	// CreateImpersonationSession stores a new impersonation session.
	CreateImpersonationSession(ctx context.Context, session *ImpersonationSession) error

	// GetImpersonationSession retrieves an impersonation session by ID.
	// Returns ErrImpersonationSessionNotFound if the session does not exist.
	GetImpersonationSession(ctx context.Context, id string) (*ImpersonationSession, error)

	// EndImpersonationSession marks an impersonation session as ended.
	// Returns ErrImpersonationSessionNotFound if the session does not exist.
	EndImpersonationSession(ctx context.Context, id string) error

	// IncrementOperationCount atomically increments the operation count for a session.
	// Returns the new operation count. Returns ErrImpersonationSessionNotFound if the session does not exist.
	IncrementOperationCount(ctx context.Context, id string) (int64, error)

	// ListActiveImpersonations retrieves active impersonation sessions for an admin user.
	ListActiveImpersonations(ctx context.Context, adminUserID uint64) ([]*ImpersonationSession, error)

	// ListImpersonations retrieves impersonation sessions with optional filters.
	// If activeOnly is true, only returns sessions where EndedAt is nil and not expired.
	// If adminUserID is not empty, filters by the admin user.
	ListImpersonations(ctx context.Context, activeOnly bool, adminUserID uint64) ([]*ImpersonationSession, error)

	// DeleteExpiredSessions removes expired impersonation sessions (cleanup).
	DeleteExpiredSessions(ctx context.Context) error
}

// AdminManager manages delegated administration assignments and impersonation.
type AdminManager struct {
	mu                   sync.RWMutex
	adminStorage         AdminStorage
	versioned            VersionedAdminStorage // adminStorage's conditional writes
	impersonationStorage ImpersonationStorage
	auditLogger          AuditLogger // Required to store a grant; other operations run without it
	targetResolver       ImpersonationTargetResolver
}

// AdminManagerOptions contains options for creating an AdminManager.
type AdminManagerOptions struct {
	// AdminStorage must also be a VersionedAdminStorage that has its
	// conditional writes: a store that cannot revoke a grant is refused.
	AdminStorage         AdminStorage
	ImpersonationStorage ImpersonationStorage
	AuditLogger          AuditLogger

	// TargetResolver verifies that an impersonation target exists in the
	// target tenant before a session is minted. *IdentityStore satisfies
	// it. StartImpersonation fails closed when it is absent — a manager
	// without a resolver cannot impersonate at all — so any deployment
	// that serves impersonation must wire one.
	TargetResolver ImpersonationTargetResolver
}

// ImpersonationTargetResolver resolves a user within a tenant. It is the
// identity-store seam StartImpersonation uses to verify the impersonation
// target really is a user of the target tenant before minting a session
// (*IdentityStore implements it via GetUser).
type ImpersonationTargetResolver interface {
	GetUser(ctx context.Context, tenantID string, userID uint64) (*User, error)
}

// NewAdminManager creates a new admin manager with the provided storage backends.
func NewAdminManager(opts AdminManagerOptions) (*AdminManager, error) {
	if opts.AdminStorage == nil {
		return nil, api.NewRequiredFieldError("admin storage")
	}
	if opts.ImpersonationStorage == nil {
		return nil, api.NewRequiredFieldError("impersonation storage")
	}
	// A grant is only ever kept where it can be revoked.
	versioned, ok := opts.AdminStorage.(VersionedAdminStorage)
	if !ok {
		return nil, errNoConditionalAssignmentWrites()
	}
	if err := versioned.ConditionalWrites(); err != nil {
		return nil, err
	}

	return &AdminManager{
		adminStorage:         opts.AdminStorage,
		versioned:            versioned,
		impersonationStorage: opts.ImpersonationStorage,
		auditLogger:          opts.AuditLogger,
		targetResolver:       opts.TargetResolver,
	}, nil
}

// CreateAssignment creates a new admin assignment. A non-system caller may
// grant only within its own tenant: TenantIDs must be non-empty and name
// only that tenant, else the request is refused as forbidden.
func (m *AdminManager) CreateAssignment(ctx context.Context, opts CreateAdminAssignmentOptions) (*AdminAssignment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Validate required fields
	if opts.UserID == 0 {
		return nil, api.NewRequiredFieldError("user_id")
	}
	if opts.AdminRole == "" {
		return nil, api.NewRequiredFieldError("admin_role")
	}
	if !IsValidAdminRole(opts.AdminRole) {
		return nil, api.NewInvalidFormatMessageError("admin_role", string(opts.AdminRole))
	}
	if opts.GrantedBy == "" {
		return nil, api.NewRequiredFieldError("granted_by")
	}
	// A non-system caller grants only within its own tenant.
	callerTenant, system, err := callerAssignmentTenant(ctx)
	if err != nil {
		return nil, err
	}
	if !system {
		if target, ok := tenantIDsWithinTenant(opts.TenantIDs, callerTenant); !ok {
			return nil, crossTenantAssignmentError("iam.admin.assignment.create", callerTenant, target)
		}
	}

	// Generate assignment ID
	assignmentID, err := generateAdminAssignmentID()
	if err != nil {
		return nil, api.NewOperationFailedError("generate assignment ID", err)
	}

	now := time.Now().UTC()

	// Create assignment
	assignment := &AdminAssignment{
		ID:                assignmentID,
		UserID:            opts.UserID,
		AdminRole:         opts.AdminRole,
		TenantIDs:         opts.TenantIDs,
		Permissions:       opts.Permissions,
		DeniedPermissions: opts.DeniedPermissions,
		ResourceScopes:    opts.ResourceScopes,
		ExpiresAt:         opts.ExpiresAt,
		GrantedBy:         opts.GrantedBy,
		GrantedAt:         now,
		Active:            true,
		Metadata:          opts.Metadata,
	}

	// Validate assignment
	if err := assignment.Validate(); err != nil {
		return nil, err
	}

	// The attempt is recorded BEFORE the grant is stored, and resolved
	// once storage confirms what happened (recordAuditedGrant, #3060).
	if m.auditLogger == nil {
		return nil, ErrAdminAuditLoggerRequired
	}
	auditID, err := generateAuditLogID()
	if err != nil {
		return nil, err
	}
	event := &AuditEvent{
		ID:        auditID,
		TenantID:  SystemTenantID, // admin assignments are control-plane records
		Timestamp: now,
		Action:    "admin.assignment.create",
		EventType: AuditEventUserManagement,
		Category:  AuditCategoryAdministration,
		Outcome:   AuditOutcomePending,
		Actor: &AuditActor{
			UserID: opts.GrantedBy,
		},
		Resource: &AuditResource{
			Type: "admin_assignment",
			ID:   assignmentID,
		},
		Details: map[string]interface{}{
			"target_user_id": opts.UserID,
			"admin_role":     string(opts.AdminRole),
			"tenant_ids":     opts.TenantIDs,
		},
	}
	err = m.recordAuditedGrant(ctx, event, "create assignment",
		func(ctx context.Context) error { return m.adminStorage.CreateAssignment(ctx, assignment) },
		func(ctx context.Context) (bool, error) {
			return grantPersisted(func() (*AdminAssignment, error) { return m.adminStorage.GetAssignment(ctx, assignmentID) })
		})
	if err != nil {
		return nil, err
	}
	return assignment, nil
}

// GetAssignment retrieves an admin assignment by ID. A non-system caller
// sees only assignments scoped wholly to its own tenant; any other ID
// answers ErrAdminAssignmentNotFound.
func (m *AdminManager) GetAssignment(ctx context.Context, id string) (*AdminAssignment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if id == "" {
		return nil, api.NewRequiredFieldError("assignment ID")
	}
	callerTenant, system, err := callerAssignmentTenant(ctx)
	if err != nil {
		return nil, err
	}

	// The first store holding it decides (assignmentStores): a system
	// record outside the caller's tenant hides a tenant copy of its ID, as
	// it does in CheckPermission.
	for _, store := range assignmentStores(ctx, system) {
		assignment, err := m.adminStorage.GetAssignment(store, id)
		if err != nil {
			if dberrors.IsNotFound(err) {
				continue
			}
			return nil, api.NewOperationFailedError("get assignment", err)
		}
		if assignment.DeletedAt != nil {
			return nil, ErrAdminAssignmentNotFound
		}
		if !system && !assignmentWithinTenant(assignment, callerTenant) {
			return nil, ErrAdminAssignmentNotFound
		}
		return assignment, nil
	}
	return nil, ErrAdminAssignmentNotFound
}

// UpdateAssignment updates an existing admin assignment. A non-system
// caller reaches only assignments scoped wholly to its own tenant (others
// answer ErrAdminAssignmentNotFound) and cannot rescope one outside it. A nil
// TenantIDs keeps the stored tenants; an empty one is refused for every caller.
func (m *AdminManager) UpdateAssignment(ctx context.Context, id string, opts UpdateAdminAssignmentOptions) (*AdminAssignment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.updateAssignment(ctx, id, opts, nil)
}

// updateAssignment applies opts to the stored assignment. The caller holds
// m.mu. check, when non-nil, runs on the stored assignment right after it
// is loaded and before anything is changed; its error is returned as is.
func (m *AdminManager) updateAssignment(ctx context.Context, id string, opts UpdateAdminAssignmentOptions, check func(*AdminAssignment) error) (*AdminAssignment, error) {
	if id == "" {
		return nil, api.NewRequiredFieldError("assignment ID")
	}
	callerTenant, system, err := callerAssignmentTenant(ctx)
	if err != nil {
		return nil, err
	}
	audit, err := m.newAssignmentAudit("admin.assignment.update", id)
	if err != nil {
		return nil, err
	}

	for attempt := 1; ; attempt++ {
		// Read the assignment with the version it is decided on.
		assignment, version, store, _, err := m.readAssignmentVersion(ctx, id, system)
		if err == nil {
			err = checkAssignmentUpdate(assignment, opts, callerTenant, system, check)
		}
		if err == nil {
			err = applyAssignmentUpdate(assignment, opts)
		}
		if err != nil {
			return nil, audit.fail(ctx, err)
		}

		// The attempt is recorded BEFORE the change can take effect, as
		// CreateAssignment records a grant: undoing an unrecorded change
		// afterwards could lose to another write of the record.
		if err := audit.begin(ctx, map[string]interface{}{"user_id": assignment.UserID}); err != nil {
			return nil, err
		}

		// Commit only over the version that was checked: a record another
		// writer changed meanwhile is read and checked again.
		_, swapped, err := m.versioned.SwapAssignment(store, assignment, version)
		if err != nil {
			if _, err := m.settleAssignmentWrite(ctx, store, audit, "update assignment", assignment, err); err != nil {
				return nil, MarkReplayUnsafe(err)
			}
			swapped = true
		}
		if swapped {
			if err := audit.succeed(ctx); err != nil {
				return nil, MarkReplayUnsafe(errors.Join(ErrAdminGrantOutcomeUnrecorded, err))
			}
			return assignment, nil
		}
		if attempt >= assignmentUpdateAttempts {
			return nil, audit.fail(ctx, assignmentConflict("iam.admin.assignment.update"))
		}
	}
}

// assignmentAudit is the audit record of one change to a stored assignment:
// begin records the attempt before the change is written, and fail or
// succeed records what became of it. With no audit logger it does nothing.
type assignmentAudit struct {
	m     *AdminManager
	event *AuditEvent
	begun bool
}

func (m *AdminManager) newAssignmentAudit(action, id string) (*assignmentAudit, error) {
	auditID, err := generateAuditLogID()
	if err != nil {
		return nil, err
	}
	return &assignmentAudit{m: m, event: &AuditEvent{
		ID:        auditID,
		TenantID:  SystemTenantID, // admin assignments are control-plane records
		Timestamp: time.Now().UTC(),
		Action:    action,
		EventType: AuditEventUserManagement,
		Category:  AuditCategoryAdministration,
		Outcome:   AuditOutcomePending,
		Resource:  &AuditResource{Type: "admin_assignment", ID: id},
	}}, nil
}

// begin records the attempt, once however often the write is retried. On an
// error nothing may be written.
func (a *assignmentAudit) begin(ctx context.Context, details map[string]interface{}) error {
	if a.begun || a.m.auditLogger == nil {
		return nil
	}
	a.event.Details = details
	if err := a.m.auditLogger.Log(ctx, a.event); err != nil {
		return auditWriteFailed("audit "+a.event.Action, err)
	}
	a.begun = true
	return nil
}

// fail records that a begun attempt changed nothing and returns cause, with
// the audit error when that record could not be written.
func (a *assignmentAudit) fail(ctx context.Context, cause error) error {
	if err := a.resolve(ctx, AuditOutcomeFailure, "the change was not written"); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// succeed records that the attempted change stands.
func (a *assignmentAudit) succeed(ctx context.Context) error {
	return a.resolve(ctx, AuditOutcomeSuccess, "")
}

func (a *assignmentAudit) resolve(ctx context.Context, outcome AuditOutcome, failure string) error {
	if !a.begun {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grantFollowUpTimeout)
	defer cancel()
	return a.m.logAuditResolution(ctx, a.event, outcome, failure)
}

// settleAssignmentWrite decides a conditional write of want that failed with
// cause. It returns the stored version when the record stands as written and
// only the acknowledgement was lost. A write known not to be stored is
// recorded as failed; one that may still land is reported as unconfirmed and
// keeps its pending audit record (as recordAuditedGrant does).
func (m *AdminManager) settleAssignmentWrite(ctx, store context.Context, audit *assignmentAudit, op string, want *AdminAssignment, cause error) ([]byte, error) {
	failed := api.NewOperationFailedError(op, cause)
	if !storeOutcomeUnknown(cause) {
		return nil, audit.fail(ctx, failed)
	}
	store, cancel := context.WithTimeout(context.WithoutCancel(store), grantFollowUpTimeout)
	defer cancel()
	current, version, err := m.versioned.GetAssignmentVersion(store, want.ID)
	if err == nil && sameAssignment(current, want) {
		return version, nil
	}
	return nil, errors.Join(ErrAdminGrantOutcomeUnconfirmed, failed)
}

// sameAssignment reports whether a and b are the same record, their advisory
// LastUsedAt aside.
func sameAssignment(a, b *AdminAssignment) bool {
	x, y := a.clone(), b.clone()
	x.LastUsedAt, y.LastUsedAt = nil, nil
	xs, xErr := json.Marshal(x)
	ys, yErr := json.Marshal(y)
	return xErr == nil && yErr == nil && bytes.Equal(xs, ys)
}

// assignmentUpdateAttempts bounds the reads updateAssignment makes when its
// conditional write keeps losing to concurrent assignment writes.
const assignmentUpdateAttempts = 5

// VersionedAdminStorage is the conditional-write capability of an
// AdminStorage. An assignment update or delete is decided on the record it
// read, so the AdminManager commits it only over that record: NewAdminManager
// refuses a store without this capability.
type VersionedAdminStorage interface {
	// ConditionalWrites reports whether the store, and whatever it keeps
	// its records in, has the conditional writes below; the error names
	// what is missing.
	ConditionalWrites() error

	// GetAssignmentVersion reads an assignment with an opaque version of
	// the stored record. A missing one is a not-found error.
	GetAssignmentVersion(ctx context.Context, id string) (*AdminAssignment, []byte, error)

	// SwapAssignment writes assignment only while the stored record is
	// still version and returns the version it wrote; ok is false when the
	// record changed or is gone.
	SwapAssignment(ctx context.Context, assignment *AdminAssignment, version []byte) (written []byte, ok bool, err error)

	// DeleteAssignmentVersion removes the assignment only while the stored
	// record is still version; it reports false when the record changed or
	// is gone.
	DeleteAssignmentVersion(ctx context.Context, id string, version []byte) (bool, error)
}

// errNoConditionalAssignmentWrites refuses an admin assignment store whose
// grants could not be revoked.
func errNoConditionalAssignmentWrites() error {
	return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.admin.storage",
		Err: &IAMMessageError{Message: "the admin assignment store has no conditional write"}}
}

// readAssignmentVersion reads assignment id with the version it is decided
// on, from the first of the caller's stores that holds it
// (assignmentStores). It returns the store it was read from, where it is
// written, and whether that is the system store. The record may be a
// revocation marker (AdminAssignment.DeletedAt).
func (m *AdminManager) readAssignmentVersion(ctx context.Context, id string, system bool) (*AdminAssignment, []byte, context.Context, bool, error) {
	for i, store := range assignmentStores(ctx, system) {
		assignment, version, err := m.versioned.GetAssignmentVersion(store, id)
		if err != nil {
			if dberrors.IsNotFound(err) {
				continue
			}
			return nil, nil, nil, false, api.NewOperationFailedError("get assignment "+id, err)
		}
		return assignment, version, store, system || i == 0, nil
	}
	return nil, nil, nil, false, ErrAdminAssignmentNotFound
}

// assignmentStores lists the stores an assignment a caller manages is read
// from, the authoritative one first, as CheckPermission weighs them
// (checkAssignments): the system store, then a tenant caller's own. A grant
// the system made for a tenant lives in the system store, so the tenant
// finds, lists, updates and revokes it there; a tenant-store copy of an
// assignment the system store holds never stands for it.
func assignmentStores(ctx context.Context, system bool) []context.Context {
	if system {
		return []context.Context{ctx}
	}
	return []context.Context{tenantctx.WithSystem(ctx), ctx}
}

// removeAssignmentCopies deletes the tenant-store copies of a system-store
// assignment just revoked, in every tenant the record names and in the
// caller's own. The revocation marker already keeps every copy from granting,
// one in a tenant the record named earlier included; this clears the ones
// that can be named. A copy already gone is no error (and costs no write). A
// copy that cannot be removed fails the delete, which can be made again.
func (m *AdminManager) removeAssignmentCopies(ctx context.Context, a *AdminAssignment, callerTenant string, system bool) error {
	tenants := append([]string(nil), a.TenantIDs...)
	if !system {
		tenants = append(tenants, callerTenant)
	}
	seen := map[string]bool{}
	for _, tenant := range tenants {
		if tenant == "" || tenantctx.IsSystem(tenant) || seen[tenant] {
			continue
		}
		seen[tenant] = true
		if err := removeAssignmentCopy(tenantctx.WithTenant(ctx, tenant), m.versioned, a.ID); err != nil {
			return api.NewOperationFailedError("delete assignment copy in tenant "+tenant, err)
		}
	}
	return nil
}

// removeAssignmentCopy deletes the copy of assignment id in store, if one
// is there, by compare-and-delete over the version read; a copy that
// changed meanwhile is read again. A store that does not route by tenant
// answers with the revocation marker itself, which stays.
func removeAssignmentCopy(store context.Context, versioned VersionedAdminStorage, id string) error {
	for attempt := 1; ; attempt++ {
		found, version, err := versioned.GetAssignmentVersion(store, id)
		if err != nil {
			if dberrors.IsNotFound(err) {
				return nil
			}
			return err
		}
		if found.DeletedAt != nil {
			return nil
		}
		deleted, err := versioned.DeleteAssignmentVersion(store, id, version)
		if err != nil || deleted {
			return err
		}
		if attempt >= assignmentUpdateAttempts {
			return assignmentConflict("iam.admin.assignment.delete")
		}
	}
}

// assignmentConflict reports a write that kept losing to concurrent writes
// of the same assignment.
func assignmentConflict(op string) error {
	return &dberrors.QBError{Code: dberrors.ErrConflict, Op: op,
		Err: &IAMMessageError{Message: "the assignment kept changing while the change was written"}}
}

// checkAssignmentUpdate refuses an update of assignment the caller may not
// make: a tenant caller reaches only an assignment wholly in its tenant
// and retargets only within it; check, when set, judges it further.
func checkAssignmentUpdate(assignment *AdminAssignment, opts UpdateAdminAssignmentOptions, callerTenant string, system bool, check func(*AdminAssignment) error) error {
	if assignment.DeletedAt != nil {
		return ErrAdminAssignmentNotFound
	}
	if !system {
		if !assignmentWithinTenant(assignment, callerTenant) {
			return ErrAdminAssignmentNotFound
		}
		if opts.TenantIDs != nil {
			if target, ok := tenantIDsWithinTenant(opts.TenantIDs, callerTenant); !ok {
				return crossTenantAssignmentError("iam.admin.assignment.update", callerTenant, target)
			}
		}
	}
	if check != nil {
		if err := check(assignment); err != nil {
			return err
		}
	}
	// No tenants is the scope of the system tenant: an empty list would turn a
	// tenant assignment into a system one.
	if opts.TenantIDs != nil && len(opts.TenantIDs) == 0 {
		return api.NewInvalidInputError("tenant_ids cannot be empty: an update cannot clear the tenants of an assignment")
	}
	return nil
}

// applyAssignmentUpdate merges opts into assignment in place and validates
// the result.
func applyAssignmentUpdate(assignment *AdminAssignment, opts UpdateAdminAssignmentOptions) error {
	if opts.AdminRole != nil {
		if !IsValidAdminRole(*opts.AdminRole) {
			return api.NewInvalidFormatMessageError("admin_role", string(*opts.AdminRole))
		}
		assignment.AdminRole = *opts.AdminRole
	}
	if opts.TenantIDs != nil {
		assignment.TenantIDs = opts.TenantIDs
	}
	if opts.Permissions != nil {
		assignment.Permissions = opts.Permissions
	}
	if opts.DeniedPermissions != nil {
		assignment.DeniedPermissions = opts.DeniedPermissions
	}
	if opts.ResourceScopes != nil {
		assignment.ResourceScopes = opts.ResourceScopes
	}
	if opts.ExpiresAt != nil {
		assignment.ExpiresAt = opts.ExpiresAt
	}
	if opts.Active != nil {
		assignment.Active = *opts.Active
	}
	if opts.Metadata != nil {
		if assignment.Metadata == nil {
			assignment.Metadata = make(map[string]string)
		}
		for k, v := range opts.Metadata {
			assignment.Metadata[k] = v
		}
	}
	return assignment.Validate()
}

// DeleteAssignment deletes an admin assignment. A non-system caller
// reaches only assignments scoped wholly to its own tenant; any other ID
// answers ErrAdminAssignmentNotFound.
func (m *AdminManager) DeleteAssignment(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deleteAssignment(ctx, id, nil)
}

// deleteAssignment revokes the stored assignment by putting a revocation
// marker in its place. The caller holds m.mu. check, when non-nil, runs on
// the stored assignment right after it is loaded and before it is revoked;
// its error is returned as is.
//
// The marker decides from the moment it is written: no check honours a copy
// of the assignment in any tenant's store, whatever happens next. In the
// system store it is kept for good, because a tenant the assignment named
// earlier may still hold a copy. A delete whose audit outcome or copy
// cleanup failed leaves the marker pending, and deleting the assignment
// again finishes it.
func (m *AdminManager) deleteAssignment(ctx context.Context, id string, check func(*AdminAssignment) error) error {
	if id == "" {
		return api.NewRequiredFieldError("assignment ID")
	}
	callerTenant, system, err := callerAssignmentTenant(ctx)
	if err != nil {
		return err
	}
	audit, err := m.newAssignmentAudit("admin.assignment.delete", id)
	if err != nil {
		return err
	}

	for attempt := 1; ; attempt++ {
		assignment, version, store, inSystem, err := m.readAssignmentVersion(ctx, id, system)
		if err == nil {
			err = checkAssignmentDelete(assignment, callerTenant, system, check)
		}
		if err != nil {
			return audit.fail(ctx, err)
		}

		// Recorded before the revocation, so it never happens unrecorded.
		if err := audit.begin(ctx, map[string]interface{}{
			"user_id":    assignment.UserID,
			"admin_role": string(assignment.AdminRole),
		}); err != nil {
			return err
		}

		// Revoke only the version that was checked: a record another
		// writer changed meanwhile (moved to another tenant, say) is read
		// and checked again.
		marker := revocationMarker(assignment)
		written, swapped, err := m.versioned.SwapAssignment(store, marker, version)
		if err != nil {
			if written, err = m.settleAssignmentWrite(ctx, store, audit, "delete assignment", marker, err); err != nil {
				return err
			}
			swapped = true
		}
		if swapped {
			err := audit.succeed(ctx)
			if inSystem {
				err = errors.Join(err, m.removeAssignmentCopies(ctx, marker, callerTenant, system))
			}
			if err != nil {
				return err
			}
			m.finishDelete(store, marker, written, inSystem)
			return nil
		}
		if attempt >= assignmentUpdateAttempts {
			return audit.fail(ctx, assignmentConflict("iam.admin.assignment.delete"))
		}
	}
}

// checkAssignmentDelete refuses a delete of assignment the caller may not
// make: a tenant caller reaches only an assignment wholly in its tenant, and
// a finished revocation is a missing assignment; check, when set, judges it
// further.
func checkAssignmentDelete(assignment *AdminAssignment, callerTenant string, system bool, check func(*AdminAssignment) error) error {
	if assignment.DeletedAt != nil && !assignment.DeletePending {
		return ErrAdminAssignmentNotFound
	}
	if !system && !assignmentWithinTenant(assignment, callerTenant) {
		return ErrAdminAssignmentNotFound
	}
	if check != nil {
		return check(assignment)
	}
	return nil
}

// revocationMarker is the record that replaces a when it is deleted: who
// held what role where, and nothing that grants. A pending marker is
// repeated as it is.
func revocationMarker(a *AdminAssignment) *AdminAssignment {
	deletedAt := a.DeletedAt
	if deletedAt == nil {
		now := time.Now().UTC()
		deletedAt = &now
	}
	return &AdminAssignment{
		ID:            a.ID,
		UserID:        a.UserID,
		AdminRole:     a.AdminRole,
		TenantIDs:     a.TenantIDs,
		GrantedBy:     a.GrantedBy,
		GrantedAt:     a.GrantedAt,
		DeletedAt:     deletedAt,
		DeletePending: true,
	}
}

// finishDelete settles the marker of a completed delete: the system store
// keeps it, no longer pending; a tenant's own store, whose assignments have
// no copy elsewhere, drops it. A failed write is not an error: the
// assignment is revoked and recorded, and a marker left pending only lets
// the delete be made again.
func (m *AdminManager) finishDelete(store context.Context, marker *AdminAssignment, version []byte, inSystem bool) {
	if !inSystem {
		_, _ = m.versioned.DeleteAssignmentVersion(store, marker.ID, version)
		return
	}
	settled := *marker
	settled.DeletePending = false
	_, _, _ = m.versioned.SwapAssignment(store, &settled, version)
}

// ListAssignments retrieves admin assignments with filtering.
func (m *AdminManager) ListAssignments(ctx context.Context, opts ListAdminAssignmentsOptions) ([]*AdminAssignment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	caller, unconfined, err := adminCallerScope(ctx, "iam.admin.ListAssignments")
	if err != nil {
		return nil, err
	}
	if !unconfined {
		// A tenant caller lists its own tenant only: a filter naming another
		// tenant is refused, and an empty filter names the caller's tenant.
		if _, err := tenantctx.Target(ctx, "iam.admin.ListAssignments", opts.TenantID); err != nil {
			return nil, err
		}
		opts.TenantID = caller
	}

	// A tenant caller's assignments live in the system store (a grant the
	// system made for it) and in its own (assignmentStores). The first
	// record of an ID is the authoritative one, so every store is read
	// unfiltered, markers and inactive records included, and the filters
	// judge that record alone: a stale tenant copy never stands in for a
	// system record they drop. The storage's tenant filter matches an
	// assignment that names the caller's tenant among others; only those
	// wholly inside it are a tenant caller's. The merged list is paged here.
	now := time.Now().UTC()
	seen := map[string]bool{}
	var visible []*AdminAssignment
	for _, store := range assignmentStores(ctx, unconfined) {
		assignments, err := m.adminStorage.ListAssignments(store, ListAdminAssignmentsOptions{IncludeDeleted: true})
		if err != nil {
			return nil, api.NewOperationFailedError("list assignments", err)
		}
		for _, a := range assignments {
			if a == nil || seen[a.ID] {
				continue
			}
			seen[a.ID] = true
			if a.DeletedAt == nil && assignmentMatchesList(a, opts, now) && (unconfined || assignmentWithinTenant(a, caller)) {
				visible = append(visible, a)
			}
		}
	}
	return pageAssignments(visible, opts.Offset, opts.Limit), nil
}

// pageAssignments pages a list with the admin storages' semantics: a
// negative offset counts as 0, an offset at or past the end gives an empty
// list, and a limit of 0 or less means no limit.
func pageAssignments(list []*AdminAssignment, offset, limit int) []*AdminAssignment {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(list) {
		return []*AdminAssignment{}
	}
	end := len(list)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return list[offset:end]
}

// ListAssignmentsForCaller lists admin assignments bound to the caller's
// tenant. A system-tenant caller lists as ListAssignments does; any other
// caller lists only assignments scoped wholly to its own tenant, and a
// TenantID filter naming another tenant is refused. For such a caller,
// Limit and Offset page the tenant-filtered list, so a page is never short
// because assignments outside the tenant were dropped from it.
func (m *AdminManager) ListAssignmentsForCaller(ctx context.Context, opts ListAdminAssignmentsOptions) ([]*AdminAssignment, error) {
	callerTenant, system, err := callerAssignmentTenant(ctx)
	if err != nil {
		return nil, err
	}
	if system {
		return m.ListAssignments(ctx, opts)
	}

	if opts.TenantID == "" {
		opts.TenantID = callerTenant
	} else if opts.TenantID != callerTenant {
		return nil, crossTenantAssignmentError("iam.admin.assignment.list", callerTenant, opts.TenantID)
	}

	all := opts
	all.Limit = 0
	all.Offset = 0
	assignments, err := m.ListAssignments(ctx, all)
	if err != nil {
		return nil, err
	}

	within := make([]*AdminAssignment, 0, len(assignments))
	for _, a := range assignments {
		if assignmentWithinTenant(a, callerTenant) {
			within = append(within, a)
		}
	}
	return pageAssignments(within, opts.Offset, opts.Limit), nil
}

// callerAssignmentTenant resolves the caller's tenant from the request
// context and reports whether it is the system tenant. An unbound tenant
// fails closed with the tenantctx forbidden error.
func callerAssignmentTenant(ctx context.Context) (tenant string, system bool, err error) {
	tenant, err = tenantctx.FromContext(ctx, "iam.admin.assignment")
	if err != nil {
		return "", false, err
	}
	return tenant, tenantctx.IsSystem(tenant), nil
}

// assignmentWithinTenant reports whether an assignment is scoped wholly to
// tenantID: it names at least one tenant and every entry is tenantID. An
// empty TenantIDs is system-tenant scope, never within a customer tenant.
func assignmentWithinTenant(a *AdminAssignment, tenantID string) bool {
	if a == nil {
		return false
	}
	_, ok := tenantIDsWithinTenant(a.TenantIDs, tenantID)
	return ok
}

// tenantIDsWithinTenant reports whether tenantIDs is non-empty and names
// only tenantID. When it is not, it returns the first offending entry, or
// the system tenant for an empty set.
func tenantIDsWithinTenant(tenantIDs []string, tenantID string) (string, bool) {
	if len(tenantIDs) == 0 {
		return tenantctx.SystemTenantID, false
	}
	for _, t := range tenantIDs {
		if t != tenantID {
			return t, false
		}
	}
	return "", true
}

// crossTenantAssignmentError is the forbidden error for a non-system caller
// that names a tenant other than its own in an assignment operation.
func crossTenantAssignmentError(op, caller, target string) error {
	return &dberrors.QBError{
		Code: dberrors.ErrForbidden,
		Op:   "iam.admin",
		Err: &tenantctx.CrossTenantError{
			Operation:    op,
			CallerTenant: caller,
			TargetTenant: target,
		},
	}
}

// CheckPermission checks if an admin user has the required permission.
func (m *AdminManager) CheckPermission(ctx context.Context, req *AdminCheckRequest) (*AdminCheckResponse, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if req == nil {
		return nil, api.NewRequiredFieldError("check request")
	}
	if req.UserID == 0 {
		return nil, api.NewRequiredFieldError("user_id")
	}
	if req.Permission == "" {
		return nil, api.NewRequiredFieldError("permission")
	}

	// The caller and the tenant the check is for are settled once, before
	// any store is read: an unbound caller is refused (a trusted system
	// caller binds tenantctx.WithSystem), and a tenant caller checks only
	// in its own tenant, which an omitted TenantID names. So another
	// tenant's store is never read for it, and an empty target never
	// matches every assignment for it.
	caller, system, err := callerAssignmentTenant(ctx)
	if err != nil {
		return nil, err
	}
	if !system {
		if req.TenantID != "" && req.TenantID != caller {
			return nil, crossTenantAssignmentError("iam.admin.check", caller, req.TenantID)
		}
		scoped := *req
		scoped.TenantID = caller
		req = &scoped
	}

	// Get user's active assignments, from every store one may live in
	// (checkAssignments): the caller's binding decides what the answer
	// discloses, never which records decide it.
	assignments, sources, err := m.checkAssignments(ctx, req)
	if err != nil {
		return nil, api.NewOperationFailedError("get user assignments", err)
	}

	now := time.Now().UTC()

	// Track if any assignments were skipped due to expiration
	hasExpiredAssignments := false

	// A tenant caller is answered from its own tenant's assignments alone
	// (assignmentWithinTenant, as grantedCheckResponse does): an assignment
	// that also reaches another tenant still decides the check, but the
	// answer neither notes it as expired nor names it as the denial.
	confinedTo := ""
	if !system {
		confinedTo = caller
	}

	// First pass: collect the applicable assignments (active, unexpired,
	// tenant- and resource-matching) and deny if ANY of them denies the
	// permission. Storage returns assignments in no fixed order, so a
	// denial must be found before any grant is honoured; otherwise the
	// decision would depend on which assignment happened to be visited
	// first.
	applicable := make([]*AdminAssignment, 0, len(assignments))
	denied, deniedVisibly := false, false
	for _, assignment := range assignments {
		// Check tenant scope on a tenant-scoped request
		// (assignmentMatchesTenant, the single statement of the rule): an
		// assignment lists the tenants it applies to explicitly; one with
		// EMPTY TenantIDs is scoped to the system tenant alone (the
		// firstboot super_admin's shape — see AdminAssignment.TenantIDs),
		// so it matches an unscoped check or a system-tenant target and
		// NOTHING else. Empty must never mean "every tenant": that read
		// let the platform operator pass tenant-scoped checks —
		// impersonation included — for any tenant on the platform (#357),
		// and this path never reaches the qrdb authorizer, so its scope
		// model cannot catch it. There is deliberately no all-tenants
		// sentinel; reach into a tenant requires naming that tenant in
		// the grant.
		// The tenant filter runs first, so nothing below, the expiry note
		// included, reflects an assignment the request does not reach.
		if !assignmentMatchesTenant(assignment, req.TenantID) {
			continue
		}
		disclosable := confinedTo == "" || assignmentWithinTenant(assignment, confinedTo)

		// Skip inactive assignments
		if !assignment.Active {
			continue
		}

		// Check expiration
		if assignment.ExpiresAt != nil && now.After(*assignment.ExpiresAt) {
			if disclosable {
				hasExpiredAssignments = true
			}
			continue
		}

		// Check resource scope if specified
		if req.ResourceType != "" && len(assignment.ResourceScopes) > 0 {
			resourceMatch := false
			for _, scope := range assignment.ResourceScopes {
				if scope.ResourceType == req.ResourceType {
					// Check if resource ID matches pattern
					// Pattern might be in format "type:pattern" - strip the type prefix if present
					pattern := scope.ResourcePattern
					resourceID := req.ResourceID
					typePrefix := req.ResourceType + ":"
					if strings.HasPrefix(pattern, typePrefix) {
						pattern = strings.TrimPrefix(pattern, typePrefix)
					}
					// Also strip type prefix from resourceID for consistent matching
					if strings.HasPrefix(resourceID, typePrefix) {
						resourceID = strings.TrimPrefix(resourceID, typePrefix)
					}
					if matchResourcePattern(pattern, resourceID) {
						resourceMatch = true
						break
					}
				}
			}
			if !resourceMatch {
				continue
			}
		}

		// Check if permission is explicitly denied. Every record is
		// visited before the answer is given (#3738): the decision is
		// taken across all of them, and its explanation from the
		// disclosable ones alone, so neither storage order nor a hidden
		// record changes what the caller is told.
		if permissionDenied(assignment.DeniedPermissions, req.Permission) {
			denied = true
			if disclosable {
				deniedVisibly = true
			}
			continue
		}
		applicable = append(applicable, assignment)
	}

	if denied {
		reason := fmt.Sprintf("permission %s not granted", req.Permission)
		switch {
		case deniedVisibly:
			reason = fmt.Sprintf("permission %s is explicitly denied", req.Permission)
		case hasExpiredAssignments:
			reason = fmt.Sprintf("permission %s not granted (some assignments expired)", req.Permission)
		}
		return &AdminCheckResponse{
			Allowed: false,
			Reason:  reason,
		}, nil
	}

	// Second pass: no applicable assignment denies; grant if one grants.
	// The answer is explained from a grant the caller may see whenever one
	// exists, so a hidden grant never stands in for a visible one.
	var granting *AdminAssignment
	for _, assignment := range applicable {
		if !assignmentGrants(assignment, req.Permission) {
			continue
		}
		if confinedTo == "" || assignmentWithinTenant(assignment, confinedTo) {
			granting = assignment
			break
		}
		if granting == nil {
			granting = assignment
		}
	}
	if granting != nil {
		granting.LastUsedAt = &now
		m.recordAssignmentUse(sources[granting.ID], granting.ID, now)

		return grantedCheckResponse(ctx, granting, req.Permission), nil
	}

	// No assignment grants the permission - include expiration info if applicable
	reason := fmt.Sprintf("permission %s not granted", req.Permission)
	if hasExpiredAssignments {
		reason = fmt.Sprintf("permission %s not granted (some assignments expired)", req.Permission)
	}
	return &AdminCheckResponse{
		Allowed: false,
		Reason:  reason,
	}, nil
}

// impersonationResourceType is the resource type an impersonation is checked
// against: the target is a user, named by its ID.
const impersonationResourceType = "user"

// recordAssignmentUse sets an assignment's LastUsedAt in store, as a
// conditional write over the record as it stands now: only the timestamp
// changes, so a revocation or denial written since the check read the
// record is never undone, and a write that loses to another is skipped. The
// timestamp is advisory: a failed write does not fail the check it records.
func (m *AdminManager) recordAssignmentUse(store context.Context, id string, at time.Time) {
	current, version, err := m.versioned.GetAssignmentVersion(store, id)
	if err != nil || current.DeletedAt != nil {
		return
	}
	current.LastUsedAt = &at
	_, _, _ = m.versioned.SwapAssignment(store, current, version)
}

// checkAssignments returns the user's assignments a permission check
// weighs, each with the context naming the store it was read from (#3738).
// A tenant-routed AdminStorage keeps an assignment in the store of the
// tenant that created it: a shared one the system created lives in the
// system store, a tenant's own in that tenant's store. The check reads the
// system store, the store of the tenant the check names and the store bound
// to ctx, so neither a shared grant nor a shared denial drops out of the
// decision because of the caller's binding. An assignment found in more
// than one (a store that is not tenant-routed) is counted once.
func (m *AdminManager) checkAssignments(ctx context.Context, req *AdminCheckRequest) ([]*AdminAssignment, map[string]context.Context, error) {
	stores := []context.Context{tenantctx.WithSystem(ctx)}
	seenTenant := map[string]bool{tenantctx.SystemTenantID: true}
	addTenant := func(tenant string) {
		if tenant == "" || tenantctx.IsSystem(tenant) || seenTenant[tenant] {
			return
		}
		seenTenant[tenant] = true
		stores = append(stores, tenantctx.WithTenant(ctx, tenant))
	}
	addTenant(req.TenantID)

	var out []*AdminAssignment
	sources := make(map[string]context.Context)
	for i, store := range stores {
		assignments, err := m.adminStorage.GetUserAssignments(store, req.UserID)
		if err != nil {
			return nil, nil, err
		}
		for _, assignment := range assignments {
			if assignment == nil {
				continue
			}
			if _, dup := sources[assignment.ID]; dup {
				continue
			}
			if i > 0 {
				// The system store's record of a shared assignment is the
				// one that counts: when it is held there but was not read
				// as active (revoked), no other store's copy grants it.
				held, err := m.systemHoldsAssignment(stores[0], assignment.ID)
				if err != nil {
					return nil, nil, err
				}
				if held {
					continue
				}
			}
			sources[assignment.ID] = store
			out = append(out, assignment)
		}
	}
	return out, sources, nil
}

// systemHoldsAssignment reports whether the system store, read through
// sys, holds an assignment with id in any state.
func (m *AdminManager) systemHoldsAssignment(sys context.Context, id string) (bool, error) {
	if _, err := m.adminStorage.GetAssignment(sys, id); err != nil {
		if dberrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// assignmentGrants reports whether assignment's role or explicit
// permissions carry permission.
func assignmentGrants(assignment *AdminAssignment, permission AdminPermission) bool {
	for _, perm := range GetDefaultPermissions(assignment.AdminRole) {
		if perm == permission {
			return true
		}
	}
	for _, perm := range assignment.Permissions {
		if perm == permission {
			return true
		}
	}
	return false
}

// grantedCheckResponse answers a check that assignment grants. A caller of
// a tenant other than the system tenant is told only that permission is
// granted unless assignment is wholly in its tenant: the id and role of an
// assignment shared with, or belonging to, another tenant are not
// disclosed. A system caller, or an internal call with no tenant bound,
// gets the granting assignment.
func grantedCheckResponse(ctx context.Context, assignment *AdminAssignment, permission AdminPermission) *AdminCheckResponse {
	if caller, err := tenantctx.FromContext(ctx, assignmentScopeOp); err == nil &&
		!tenantctx.IsSystem(caller) && !assignmentWithinTenant(assignment, caller) {
		return &AdminCheckResponse{
			Allowed: true,
			Reason:  fmt.Sprintf("permission %s granted", permission),
		}
	}
	return &AdminCheckResponse{
		Allowed:      true,
		AssignmentID: assignment.ID,
		AdminRole:    assignment.AdminRole,
		Reason:       fmt.Sprintf("granted by assignment %s", assignment.ID),
	}
}

// StartImpersonation starts an impersonation session. The acting admin is
// the AUTHENTICATED principal bound into ctx by the transport auth
// middleware (auth.SubjectFromContext) — never a caller-supplied value.
// This is the single authoritative choke point: the request shapes on
// every transport (REST/gRPC/MCP/Unix/QUIC/embedded) no longer carry an
// actor id, and this method would refuse a caller-named actor even if one
// slipped through, because it never reads one. Authorizing on a
// request-supplied admin_user_id let any caller obtain a session as any
// privileged user and falsified the audit trail in the same request
// (go-quicbaas#383); resolving the actor here fixes both, for all
// transports at once.
//
// It is gated on
// PermUserImpersonate checked IN THE TARGET TENANT (opts.TenantID), and
// CheckPermission's tenant rule makes that an explicit-grant requirement:
// an assignment matches a tenant-scoped check only by naming the tenant in
// TenantIDs (empty means system-tenant scope, never all tenants — #357).
// A system-tenant principal — the firstboot super_admin included — is
// therefore denied impersonation of any tenant's users by default; the
// one retained break-glass path is an assignment explicitly scoped to
// that tenant (an auditable grant: the assignment records GrantedBy, and
// the session itself is audit-logged below).
//
// The target must really be a user of the target tenant: after the
// permission check, the configured ImpersonationTargetResolver (the
// identity store) must resolve TargetUserID within opts.TenantID, or no
// session is minted (ErrImpersonationTargetNotFound). A manager with no
// resolver wired fails CLOSED (ErrImpersonationTargetResolverRequired)
// rather than minting sessions for unverified principals. The minted
// session's authority is additionally bounded by ITS TenantID — every
// consumer acts as TargetUserID strictly within session.TenantID.
func (m *AdminManager) StartImpersonation(ctx context.Context, opts *StartImpersonationOptions) (*ImpersonationSession, error) {
	// Validate options before checking permission (no lock needed yet)
	if opts == nil {
		return nil, api.NewRequiredFieldError("start impersonation options")
	}
	if opts.TargetUserID == 0 {
		return nil, api.NewRequiredFieldError("target_user_id")
	}
	if opts.TenantID == "" {
		return nil, api.NewRequiredFieldError("tenant_id")
	}
	if opts.Reason == "" {
		return nil, api.NewRequiredFieldError("reason")
	}

	// The acting admin is the authenticated caller, resolved from the
	// verified identity the auth middleware bound into ctx — the same
	// source the REST/gRPC hardened surfaces already trust for every other
	// authorization decision. No authenticated principal means no actor to
	// authorize, so fail closed rather than mint a session for an
	// anonymous caller.
	// The actor is the caller's account, named by the verified uid claim,
	// because admin assignments are keyed by user id and subject.ID is only
	// the name the caller logged in with.
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated || subject.UserID == 0 {
		return nil, ErrImpersonationActorRequired
	}
	actorUserID := subject.UserID
	actorUsername := subject.Username

	// Check permission BEFORE acquiring the write lock to avoid deadlock
	// (CheckPermission acquires RLock internally). The decision is made
	// about the AUTHENTICATED caller, not about whoever a request claimed
	// to be. The target is the resource, so an assignment limited to some
	// users allows only those.
	checkResp, err := m.CheckPermission(ctx, &AdminCheckRequest{
		UserID:       actorUserID,
		Permission:   PermUserImpersonate,
		TenantID:     opts.TenantID,
		ResourceType: impersonationResourceType,
		ResourceID:   strconv.FormatUint(opts.TargetUserID, 10),
	})
	if err != nil {
		return nil, api.NewOperationFailedError("check permission", err)
	}
	if !checkResp.Allowed {
		return nil, ErrImpersonationNotAllowed
	}

	// Verify the target exists in the target tenant before minting
	// anything. Fail closed when no resolver is wired: a session for an
	// unverified principal must never come into existence. Only a genuine
	// not-found becomes ErrImpersonationTargetNotFound — any other
	// resolver failure (sealed store, invalid input, cancellation) is a
	// lookup that could not be performed, and masking it as "not found"
	// would hide operational faults from the caller.
	if m.targetResolver == nil {
		return nil, ErrImpersonationTargetResolverRequired
	}
	target, err := m.targetResolver.GetUser(ctx, opts.TenantID, opts.TargetUserID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrImpersonationTargetNotFound
		}
		return nil, api.NewOperationFailedError("resolve impersonation target", err)
	}
	// The lookup succeeding is not enough (#3738): the user it returns must
	// be the one requested, of the requested tenant, as an assignment's
	// grantee must be (checkAssignmentUserInTenant). A resolver that answers
	// nil, another user or another tenant's user has not verified the target.
	if target == nil || target.ID != opts.TargetUserID || target.TenantID != opts.TenantID {
		return nil, ErrImpersonationTargetNotFound
	}

	// Now acquire the write lock for session creation
	m.mu.Lock()
	defer m.mu.Unlock()

	// Generate session ID
	sessionID, err := generateImpersonationSessionID()
	if err != nil {
		return nil, api.NewOperationFailedError("generate session ID", err)
	}

	auditID, err := generateAuditLogID()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()

	// Default duration is 1 hour
	duration := opts.Duration
	if duration == 0 {
		duration = time.Hour
	}

	// Create impersonation session. The acting admin is the authenticated
	// caller resolved above, never a request-supplied value.
	session := &ImpersonationSession{
		ID:             sessionID,
		AdminUserID:    actorUserID,
		AdminUsername:  actorUsername,
		TargetUserID:   opts.TargetUserID,
		TargetUsername: opts.TargetUsername,
		TenantID:       opts.TenantID,
		Reason:         opts.Reason,
		StartedAt:      now,
		ExpiresAt:      now.Add(duration),
		OperationCount: 0,
		AuditLogID:     auditID,
	}

	// The attempt is recorded BEFORE the session is stored, and resolved
	// once storage confirms what happened (recordAuditedGrant, #3060).
	event := &AuditEvent{
		ID:                     session.AuditLogID,
		TenantID:               opts.TenantID,
		Timestamp:              now,
		Action:                 "admin.impersonation.start",
		EventType:              AuditEventSessionEvent,
		Category:               AuditCategorySecurity,
		Outcome:                AuditOutcomePending,
		ImpersonationSessionID: sessionID,
		CorrelationID:          sessionID, // Use session ID as correlation for all related events
		Actor: &AuditActor{
			UserID:   strconv.FormatUint(actorUserID, 10),
			Username: actorUsername,
		},
		Resource: &AuditResource{
			Type: "impersonation_session",
			ID:   sessionID,
		},
		Details: map[string]interface{}{
			"target_user_id":  strconv.FormatUint(opts.TargetUserID, 10),
			"target_username": opts.TargetUsername,
			"reason":          opts.Reason,
			"duration":        duration.String(),
			"expires_at":      session.ExpiresAt.Format(time.RFC3339),
		},
	}
	err = m.recordAuditedGrant(ctx, event, "create impersonation session",
		func(ctx context.Context) error {
			return m.impersonationStorage.CreateImpersonationSession(ctx, session)
		},
		func(ctx context.Context) (bool, error) {
			return grantPersisted(func() (*ImpersonationSession, error) {
				return m.impersonationStorage.GetImpersonationSession(ctx, sessionID)
			})
		})
	if err != nil {
		return nil, err
	}
	return session, nil
}

// EndImpersonation ends an impersonation session.
func (m *AdminManager) EndImpersonation(ctx context.Context, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if sessionID == "" {
		return api.NewRequiredFieldError("session ID")
	}
	caller, unconfined, err := adminCallerScope(ctx, "iam.admin.EndImpersonation")
	if err != nil {
		return err
	}

	// Get session for audit logging
	session, err := m.impersonationStorage.GetImpersonationSession(ctx, sessionID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return ErrImpersonationSessionNotFound
		}
		return api.NewOperationFailedError("get impersonation session", err)
	}
	if session, err = visibleSession(session, caller, unconfined); err != nil {
		return err
	}

	// Check if session is already ended
	if session.EndedAt != nil {
		return api.NewInvalidInputError("impersonation session already ended")
	}

	auditID, err := generateAuditLogID()
	if err != nil {
		return err
	}

	// End session
	if err := m.impersonationStorage.EndImpersonationSession(ctx, sessionID); err != nil {
		if dberrors.IsNotFound(err) {
			return ErrImpersonationSessionNotFound
		}
		return api.NewOperationFailedError("end impersonation session", err)
	}

	// Calculate session duration
	endTime := time.Now().UTC()
	duration := endTime.Sub(session.StartedAt)

	// Audit log - impersonation session end with full summary. Ending a
	// session only narrows access, so there is nothing to undo; the caller
	// still learns the record was not written.
	if err := m.logAuditEvent(ctx, &AuditEvent{
		ID:                     auditID,
		TenantID:               session.TenantID,
		Timestamp:              endTime,
		Action:                 "admin.impersonation.end",
		EventType:              AuditEventSessionEvent,
		Category:               AuditCategorySecurity,
		Outcome:                AuditOutcomeSuccess,
		ImpersonationSessionID: sessionID,
		CorrelationID:          sessionID, // Link to start event and all operations
		Actor: &AuditActor{
			UserID:   strconv.FormatUint(session.AdminUserID, 10),
			Username: session.AdminUsername,
		},
		Resource: &AuditResource{
			Type: "impersonation_session",
			ID:   sessionID,
		},
		Details: map[string]interface{}{
			"target_user_id":   strconv.FormatUint(session.TargetUserID, 10),
			"target_username":  session.TargetUsername,
			"reason":           session.Reason,
			"started_at":       session.StartedAt.Format(time.RFC3339),
			"ended_at":         endTime.Format(time.RFC3339),
			"duration_seconds": int64(duration.Seconds()),
			"duration_human":   duration.String(),
			"operation_count":  session.OperationCount,
		},
	}); err != nil {
		return api.NewOperationFailedError("audit admin.impersonation.end", err)
	}

	return nil
}

// RecordImpersonatedOperation records an operation performed during an impersonation session.
// This increments the operation count and optionally logs the operation to the audit log.
func (m *AdminManager) RecordImpersonatedOperation(ctx context.Context, sessionID string, operation string, resource *AuditResource, outcome AuditOutcome, details map[string]interface{}) error {
	if sessionID == "" {
		return api.NewRequiredFieldError("session ID")
	}
	if operation == "" {
		return api.NewRequiredFieldError("operation")
	}
	caller, unconfined, err := adminCallerScope(ctx, "iam.admin.RecordImpersonatedOperation")
	if err != nil {
		return err
	}

	// Get session to validate and get details. A session in another
	// tenant is not found: a caller cannot count operations or write
	// audit records against another tenant's session (#2745).
	session, err := m.impersonationStorage.GetImpersonationSession(ctx, sessionID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return ErrImpersonationSessionNotFound
		}
		return api.NewOperationFailedError("get impersonation session", err)
	}
	if session, err = visibleSession(session, caller, unconfined); err != nil {
		return err
	}

	// Check if session is still active
	if session.EndedAt != nil {
		return api.NewInvalidInputError("impersonation session has ended")
	}

	// Check if session has expired
	if time.Now().UTC().After(session.ExpiresAt) {
		return ErrImpersonationSessionExpired
	}

	auditID, err := generateAuditLogID()
	if err != nil {
		return err
	}

	// Increment operation count
	newCount, err := m.impersonationStorage.IncrementOperationCount(ctx, sessionID)
	if err != nil {
		return api.NewOperationFailedError("increment operation count", err)
	}

	// Build audit details
	auditDetails := map[string]interface{}{
		"impersonated_user_id":  strconv.FormatUint(session.TargetUserID, 10),
		"impersonated_username": session.TargetUsername,
		"operation_number":      newCount,
	}
	for k, v := range details {
		auditDetails[k] = v
	}

	// Audit log the operation; the caller learns when it was not written.
	if err := m.logAuditEvent(ctx, &AuditEvent{
		ID:                     auditID,
		TenantID:               session.TenantID,
		Timestamp:              time.Now().UTC(),
		Action:                 operation,
		EventType:              AuditEventAuthorization,
		Category:               AuditCategorySecurity,
		Outcome:                outcome,
		ImpersonationSessionID: sessionID,
		CorrelationID:          sessionID,
		Actor: &AuditActor{
			UserID:                strconv.FormatUint(session.TargetUserID, 10), // Acting as the impersonated user
			Username:              session.TargetUsername,
			ImpersonatingUserID:   strconv.FormatUint(session.AdminUserID, 10),
			ImpersonatingUsername: session.AdminUsername,
		},
		Resource: resource,
		Details:  auditDetails,
	}); err != nil {
		return api.NewOperationFailedError("audit "+operation, err)
	}

	return nil
}

// GetActiveImpersonations retrieves active impersonation sessions for an admin user.
func (m *AdminManager) GetActiveImpersonations(ctx context.Context, adminUserID uint64) ([]*ImpersonationSession, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if adminUserID == 0 {
		return nil, api.NewRequiredFieldError("admin_user_id")
	}
	caller, unconfined, err := adminCallerScope(ctx, "iam.admin.GetActiveImpersonations")
	if err != nil {
		return nil, err
	}

	sessions, err := m.impersonationStorage.ListActiveImpersonations(ctx, adminUserID)
	if err != nil {
		return nil, api.NewOperationFailedError("list active impersonations", err)
	}

	return sessionsInTenant(sessions, caller, unconfined), nil
}

// ListImpersonations retrieves impersonation sessions with optional filters.
func (m *AdminManager) ListImpersonations(ctx context.Context, activeOnly bool, adminUserID uint64) ([]*ImpersonationSession, error) {
	caller, unconfined, err := adminCallerScope(ctx, "iam.admin.ListImpersonations")
	if err != nil {
		return nil, err
	}
	sessions, err := m.impersonationStorage.ListImpersonations(ctx, activeOnly, adminUserID)
	if err != nil {
		return nil, api.NewOperationFailedError("list impersonations", err)
	}

	return sessionsInTenant(sessions, caller, unconfined), nil
}

// GetImpersonationSession retrieves an impersonation session by ID.
func (m *AdminManager) GetImpersonationSession(ctx context.Context, sessionID string) (*ImpersonationSession, error) {
	caller, unconfined, err := adminCallerScope(ctx, "iam.admin.GetImpersonationSession")
	if err != nil {
		return nil, err
	}
	session, err := m.impersonationStorage.GetImpersonationSession(ctx, sessionID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrImpersonationSessionNotFound
		}
		return nil, api.NewOperationFailedError("get impersonation session", err)
	}

	return visibleSession(session, caller, unconfined)
}

// Helper functions

// generateAdminAssignmentID generates a cryptographically secure random assignment ID.
func generateAdminAssignmentID() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return "adm_" + hex.EncodeToString(bytes), nil
}

// generateImpersonationSessionID generates a cryptographically secure random session ID.
func generateImpersonationSessionID() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return "imp_" + hex.EncodeToString(bytes), nil
}

// matchResourcePattern checks if a resource ID matches a resource pattern.
// Supports wildcard patterns like "user:*" or "group:engineering-*".
func matchResourcePattern(pattern, resourceID string) bool {
	// Exact match
	if pattern == resourceID {
		return true
	}

	// Wildcard match
	if strings.HasSuffix(pattern, "*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(resourceID, prefix)
	}

	// Prefix wildcard
	if strings.HasPrefix(pattern, "*") {
		suffix := strings.TrimPrefix(pattern, "*")
		return strings.HasSuffix(resourceID, suffix)
	}

	return false
}

// logAuditEvent logs an audit event if an audit logger is configured and
// returns the logger's error, so a caller can undo a change it cannot record.
func (m *AdminManager) logAuditEvent(ctx context.Context, event *AuditEvent) error {
	if m.auditLogger == nil {
		return nil
	}
	return m.auditLogger.Log(ctx, event)
}

// grantFollowUpTimeout bounds the reads and writes that follow a grant's
// store. They run on a context detached from the caller's cancellation, so a
// deadline that aborted the store cannot also abort the record of what the
// store did.
const grantFollowUpTimeout = 10 * time.Second

// recordAuditedGrant stores an admin assignment or an impersonation session
// under the audit-record-before-grant rule (#3060, docs/SPEC.md row
// audit-record-before-grant):
//
//  1. With no audit logger nothing is stored: ErrAdminAuditLoggerRequired.
//  2. A record of the attempt, outcome pending, is written first. If it
//     cannot be written nothing is stored, so no grant is ever usable
//     without a record of who made it.
//  3. The grant is stored.
//  4. A store error is not taken as proof the grant is absent: a write
//     whose acknowledgement was lost may have committed, so persisted asks
//     storage for the grant by its ID. After a store error of unknown
//     outcome (storeOutcomeUnknown) a not-found answer is not proof either,
//     since the write may still commit after the read: the pending record
//     is left unresolved.
//  5. A second record resolves the pending one with the confirmed outcome:
//     success when the grant is persisted, failure when it is confirmed
//     absent. When neither can be confirmed nothing more is written: the
//     pending record stands, an indeterminate outcome rather than a false
//     one, and the caller gets ErrAdminGrantOutcomeUnconfirmed. That error
//     and ErrAdminGrantOutcomeUnrecorded are marked replay-unsafe
//     (MarkReplayUnsafe), because a retry could make a second grant.
//
// If the process stops between the steps, the trail holds a pending record
// and never a success for a grant that does not exist. It returns nil when
// the grant is persisted and its success is recorded.
func (m *AdminManager) recordAuditedGrant(
	ctx context.Context,
	pending *AuditEvent,
	storeOp string,
	store func(context.Context) error,
	persisted func(context.Context) (bool, error),
) error {
	if m.auditLogger == nil {
		return ErrAdminAuditLoggerRequired
	}
	pending.Outcome = AuditOutcomePending
	if err := m.auditLogger.Log(ctx, pending); err != nil {
		return auditWriteFailed("audit "+pending.Action, err)
	}

	storeErr := store(ctx)

	followCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grantFollowUpTimeout)
	defer cancel()

	if storeErr != nil {
		failed := api.NewOperationFailedError(storeOp, storeErr)
		found, lookupErr := persisted(followCtx)
		if lookupErr != nil || (!found && storeOutcomeUnknown(storeErr)) {
			return MarkReplayUnsafe(errors.Join(ErrAdminGrantOutcomeUnconfirmed, failed))
		}
		if !found {
			// The store's error text stays with the caller's error, out
			// of a record a tenant may query.
			if auditErr := m.logAuditResolution(followCtx, pending, AuditOutcomeFailure,
				"store failed after the attempt was recorded"); auditErr != nil {
				return errors.Join(failed, auditErr)
			}
			return failed
		}
		// The write committed though its acknowledgement was lost: the
		// grant exists and is usable, so it is reported and recorded as
		// the success it is.
	}

	if err := m.logAuditResolution(followCtx, pending, AuditOutcomeSuccess, ""); err != nil {
		return MarkReplayUnsafe(errors.Join(ErrAdminGrantOutcomeUnrecorded, err))
	}
	return nil
}

// grantPersisted reports whether get finds the grant: a not-found answer is
// a confirmed absence, any other error leaves the question open.
func grantPersisted[T any](get func() (T, error)) (bool, error) {
	if _, err := get(); err != nil {
		if dberrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// storeOutcomeUnknown reports whether a store error leaves it open that the
// write may still commit. An error is taken as proof that nothing was stored
// only when the storage layer marks it ErrNotStored, or when its class
// refuses the request before any write (invalid input, validation,
// authorization, cross-tenant access, an existing record). Every other
// error, a timeout, a cancellation or an unmarked one, leaves the outcome
// open, so a not-found answer is only the state at the moment of the read,
// not a confirmed absence.
func storeOutcomeUnknown(err error) bool {
	if errors.Is(err, qrdbservice.ErrNotStored) {
		return false
	}
	if errors.Is(err, qrdbservice.ErrOutcomeUnknown) {
		return true
	}
	var qbErr *dberrors.QBError
	if errors.As(err, &qbErr) {
		switch qbErr.Code {
		case dberrors.ErrInvalidInput, dberrors.ErrValidation, dberrors.ErrUnauthorized,
			dberrors.ErrForbidden, dberrors.ErrNotAllowed, dberrors.ErrCrossTenantAccess,
			dberrors.ErrAlreadyExists:
			return false
		default:
			return true
		}
	}
	return true
}

// logAuditResolution writes the record that resolves a pending one: the same
// action and resource, a fresh event ID, the confirmed outcome, and the
// pending record's ID in Details["resolves_event_id"]. A failure carries a
// fixed reason, never the store's error text.
func (m *AdminManager) logAuditResolution(ctx context.Context, pending *AuditEvent, outcome AuditOutcome, failure string) error {
	id, err := generateAuditLogID()
	if err != nil {
		return err
	}
	resolved := *pending
	resolved.ID = id
	resolved.Timestamp = time.Now().UTC()
	resolved.Outcome = outcome
	resolved.Details = make(map[string]interface{}, len(pending.Details)+2)
	for k, v := range pending.Details {
		resolved.Details[k] = v
	}
	resolved.Details["resolves_event_id"] = pending.ID
	if failure != "" {
		resolved.Details["failure"] = failure
	}
	if err := m.auditLogger.Log(ctx, &resolved); err != nil {
		return auditWriteFailed("audit "+pending.Action+" "+string(outcome), err)
	}
	return nil
}

// auditWriteFailed reports an audit write the logger refused. It is an
// internal error whatever class the cause has, so no transport shows the
// audit store's text to the caller; the cause stays reachable by Unwrap.
func auditWriteFailed(operation string, cause error) error {
	return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.admin.audit",
		Err: &api.OperationFailedError{Operation: operation, Cause: cause}}
}
