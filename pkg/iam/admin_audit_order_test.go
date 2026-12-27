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
	"errors"
	"fmt"
	"testing"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// orderProbeAuditLogger records events and, at the moment each one is
// written, asks the stores whether the grant it announces is already there.
// A grant visible at that moment was usable before its audit record existed.
type orderProbeAuditLogger struct {
	mockAuditLogger
	admin         AdminStorage
	impersonation ImpersonationStorage
	liveAtLog     map[string]bool
	// failOutcome makes the sink refuse records with this outcome.
	failOutcome AuditOutcome
	// failErr, when set, is the error a refused record returns instead of
	// errAuditSinkDown.
	failErr error
}

func (l *orderProbeAuditLogger) Log(ctx context.Context, event *AuditEvent) error {
	if l.failOutcome != "" && event.Outcome == l.failOutcome {
		if l.failErr != nil {
			return l.failErr
		}
		return errAuditSinkDown
	}
	// A sink honours its caller's cancellation, as a remote one does.
	if err := ctx.Err(); err != nil {
		return err
	}
	// Only the attempt record is written before the store; the record
	// resolving it is written after, when the grant is meant to exist.
	if event.Resource != nil && event.Outcome == AuditOutcomePending {
		switch event.Action {
		case "admin.assignment.create":
			_, err := l.admin.GetAssignment(ctx, event.Resource.ID)
			l.liveAtLog[event.Action] = err == nil
		case "admin.impersonation.start":
			_, err := l.impersonation.GetImpersonationSession(ctx, event.Resource.ID)
			l.liveAtLog[event.Action] = err == nil
		}
	}
	return l.mockAuditLogger.Log(ctx, event)
}

// errStoreDown is the error the failing stores return.
var errStoreDown = errors.New("store down")

// storeFault is how a failing store misbehaves: fail refuses the write;
// commitThenFail performs it and then reports an error, as a write whose
// acknowledgement was lost does; getFail makes the read that would confirm
// the grant fail with an error other than not-found.
type storeFault struct {
	// fail makes the store refuse the write; its error carries
	// qrdbservice.ErrNotStored, the proof that nothing was stored.
	fail           bool
	commitThenFail bool
	getFail        bool
	// cancelOnStore cancels the caller's context during the store, as a
	// deadline that aborts it before any write would; its error carries
	// qrdbservice.ErrNotStored, the proof that nothing was stored.
	cancelOnStore context.CancelFunc
	// failWith makes the store return this error without performing the
	// write, as a write whose outcome is not yet known does.
	failWith error
	// late is set by create when failWith is set; calling it performs the
	// write, as one that commits after its caller gave up does.
	late func() error
}

func (f *storeFault) create(ctx context.Context, put func(context.Context) error) error {
	if f.cancelOnStore != nil {
		f.cancelOnStore()
		return fmt.Errorf("%w: %w", ctx.Err(), qrdbservice.ErrNotStored)
	}
	if f.failWith != nil {
		f.late = func() error { return put(context.WithoutCancel(ctx)) }
		return f.failWith
	}
	if f.fail {
		return fmt.Errorf("%w: %w", errStoreDown, qrdbservice.ErrNotStored)
	}
	if err := put(ctx); err != nil {
		return err
	}
	if f.commitThenFail {
		return errStoreDown
	}
	return nil
}

type failingCreateAdminStorage struct {
	AdminStorage
	VersionedAdminStorage
	storeFault
}

func (s *failingCreateAdminStorage) CreateAssignment(ctx context.Context, a *AdminAssignment) error {
	return s.create(ctx, func(ctx context.Context) error { return s.AdminStorage.CreateAssignment(ctx, a) })
}

func (s *failingCreateAdminStorage) GetAssignment(ctx context.Context, id string) (*AdminAssignment, error) {
	if s.getFail {
		return nil, errStoreDown
	}
	return s.AdminStorage.GetAssignment(ctx, id)
}

type failingCreateImpersonationStorage struct {
	ImpersonationStorage
	storeFault
}

func (s *failingCreateImpersonationStorage) CreateImpersonationSession(ctx context.Context, sess *ImpersonationSession) error {
	return s.create(ctx, func(ctx context.Context) error {
		return s.ImpersonationStorage.CreateImpersonationSession(ctx, sess)
	})
}

func (s *failingCreateImpersonationStorage) GetImpersonationSession(ctx context.Context, id string) (*ImpersonationSession, error) {
	if s.getFail {
		return nil, errStoreDown
	}
	return s.ImpersonationStorage.GetImpersonationSession(ctx, id)
}

type auditOrderFixture struct {
	manager       *AdminManager
	logger        *orderProbeAuditLogger
	admin         *failingCreateAdminStorage
	impersonation *failingCreateImpersonationStorage
}

func newAuditOrderFixture(t *testing.T) *auditOrderFixture {
	t.Helper()
	memory := NewMemoryAdminStorage()
	admin := &failingCreateAdminStorage{AdminStorage: memory, VersionedAdminStorage: memory}
	imp := &failingCreateImpersonationStorage{ImpersonationStorage: NewMemoryImpersonationStorage()}
	logger := &orderProbeAuditLogger{admin: admin, impersonation: imp, liveAtLog: map[string]bool{}}
	manager, err := NewAdminManager(AdminManagerOptions{
		AdminStorage:         admin,
		ImpersonationStorage: imp,
		AuditLogger:          logger,
		TargetResolver: &mapTargetResolver{users: map[string]map[uint64]bool{
			"tenant-1": {50001: true},
		}},
	})
	require.NoError(t, err)
	return &auditOrderFixture{manager: manager, logger: logger, admin: admin, impersonation: imp}
}

// TestAdminManager_AuditRecordedBeforeGrant proves the audit record of an
// admin assignment and of an impersonation session is written while the
// grant does not yet exist: no window lets the grant be used unrecorded
// (#3060 item 3, SPEC row audit-record-before-grant).
func TestAdminManager_AuditRecordedBeforeGrant(t *testing.T) {
	f := newAuditOrderFixture(t)
	ctx := tenantctx.WithSystem(context.Background())

	created, err := f.manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
		UserID:    30020,
		AdminRole: AdminRoleSuperAdmin,
		TenantIDs: []string{"tenant-1"},
		GrantedBy: "owner:break-glass",
	})
	require.NoError(t, err)
	live, logged := f.logger.liveAtLog["admin.assignment.create"]
	require.True(t, logged, "the assignment was not audited")
	require.False(t, live, "the assignment was stored before its audit record")
	_, err = f.manager.GetAssignment(ctx, created.ID)
	require.NoError(t, err, "the assignment is stored after its record")

	session, err := f.manager.StartImpersonation(ctxWithActor(30020), &StartImpersonationOptions{
		TargetUserID: 50001,
		TenantID:     "tenant-1",
		Reason:       "audit order test",
	})
	require.NoError(t, err)
	live, logged = f.logger.liveAtLog["admin.impersonation.start"]
	require.True(t, logged, "the session start was not audited")
	require.False(t, live, "the session was stored before its audit record")
	_, err = f.manager.GetImpersonationSession(ctx, session.ID)
	require.NoError(t, err, "the session is stored after its record")

	// Each attempt is resolved by a success record written after the store
	// (#3853 finding 3): the trail never says success before the grant is.
	requireResolvedRecord(t, f.logger.events, "admin.assignment.create", AuditOutcomeSuccess)
	requireResolvedRecord(t, f.logger.events, "admin.impersonation.start", AuditOutcomeSuccess)
}

// TestAdminManager_StoreFailureAfterAuditIsRecorded proves a store that
// fails after the audit record was written leaves no grant and corrects
// the record: a failure event names the same resource and the event it
// corrects.
func TestAdminManager_StoreFailureAfterAuditIsRecorded(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())

	t.Run("CreateAssignment", func(t *testing.T) {
		f := newAuditOrderFixture(t)
		f.admin.fail = true

		got, err := f.manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
			UserID:    30021,
			AdminRole: AdminRoleTenantAdmin,
			TenantIDs: []string{"tenant-1"},
			GrantedBy: "system",
		})
		require.Error(t, err)
		require.ErrorIs(t, err, errStoreDown)
		require.Nil(t, got)

		requireCorrectedRecord(t, f.logger.events, "admin.assignment.create")
		list, err := f.manager.ListAssignments(ctx, ListAdminAssignmentsOptions{})
		require.NoError(t, err)
		require.Empty(t, list)
	})

	t.Run("StartImpersonation", func(t *testing.T) {
		f := newAuditOrderFixture(t)
		_, err := f.manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
			UserID:    30022,
			AdminRole: AdminRoleSuperAdmin,
			TenantIDs: []string{"tenant-1"},
			GrantedBy: "owner:break-glass",
		})
		require.NoError(t, err)
		f.impersonation.fail = true

		session, err := f.manager.StartImpersonation(ctxWithActor(30022), &StartImpersonationOptions{
			TargetUserID: 50001,
			TenantID:     "tenant-1",
			Reason:       "store failure test",
		})
		require.Error(t, err)
		require.ErrorIs(t, err, errStoreDown)
		require.Nil(t, session)

		requireCorrectedRecord(t, f.logger.events, "admin.impersonation.start")
		active, err := f.manager.GetActiveImpersonations(ctx, 30022)
		require.NoError(t, err)
		require.Empty(t, active)
	})
}

// requireCorrectedRecord asserts events hold, for action, a success record
// followed by a failure record that names the same resource and the
// success record's ID, and that the store's error text is not in it.
func requireCorrectedRecord(t *testing.T, events []*AuditEvent, action string) {
	t.Helper()
	pending, resolution := requireResolvedRecord(t, events, action, AuditOutcomeFailure)
	require.Equal(t, pending.Resource.ID, resolution.Resource.ID)
	for _, v := range resolution.Details {
		if s, ok := v.(string); ok {
			require.NotContains(t, s, errStoreDown.Error())
		}
	}
}

// requireResolvedRecord asserts events hold, for action, exactly one pending
// record of the attempt and exactly one later record resolving it with
// outcome want, and no success record other than that resolution. It returns
// both.
func requireResolvedRecord(t *testing.T, events []*AuditEvent, action string, want AuditOutcome) (*AuditEvent, *AuditEvent) {
	t.Helper()
	var pending, resolution *AuditEvent
	for _, e := range events {
		if e.Action != action {
			continue
		}
		switch e.Outcome {
		case AuditOutcomePending:
			require.Nil(t, pending, "two attempt records for %s", action)
			pending = e
		default:
			require.NotNil(t, pending, "a %s record of %s precedes its attempt record", e.Outcome, action)
			require.Nil(t, resolution, "two resolutions of %s", action)
			resolution = e
		}
	}
	require.NotNil(t, pending, "no attempt record for %s", action)
	require.NotNil(t, resolution, "no record resolves %s", action)
	require.Equal(t, want, resolution.Outcome)
	require.NotEqual(t, pending.ID, resolution.ID)
	require.Equal(t, pending.ID, resolution.Details["resolves_event_id"])
	return pending, resolution
}
