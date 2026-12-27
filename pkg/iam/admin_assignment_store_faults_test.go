// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// assignmentStoreFault is what one tenant's store does wrong: an error per
// call, or a conditional write that always loses.
type assignmentStoreFault struct {
	getErr, listErr, versionErr, swapErr, deleteErr, createErr error
	loseSwap, loseDelete                                       bool
	// swapCommits makes a swap that fails with swapErr write its record
	// first, as one whose acknowledgement was lost does.
	swapCommits    bool
	swaps, deletes int
}

// errNotStored is errStoreDown with the proof that nothing was written.
var errNotStored = fmt.Errorf("%w: %w", errStoreDown, qrdbservice.ErrNotStored)

// auditOutcomes lists the outcomes logger recorded, in order.
func auditOutcomes(logger *hookAuditLogger) []AuditOutcome {
	outcomes := []AuditOutcome{}
	for _, e := range logger.events {
		outcomes = append(outcomes, e.Outcome)
	}
	return outcomes
}

// requireGrantDenied asserts "grant" gives its user nothing in tenant.
func requireGrantDenied(t *testing.T, m *AdminManager, tenant string) {
	t.Helper()
	resp, err := m.CheckPermission(tenantCtx(tenant), &AdminCheckRequest{UserID: 60001, Permission: PermUserRead})
	require.NoError(t, err)
	require.False(t, resp.Allowed, "a revoked grant still grants in %s: %s", tenant, resp.Reason)
}

// assignmentFaultStorage is tenantStoresAdminStorage with faults per store
// tenant. A call without a fault reaches the embedded store.
type assignmentFaultStorage struct {
	*tenantStoresAdminStorage
	faults map[string]*assignmentStoreFault
}

func newAssignmentFaultStorage() *assignmentFaultStorage {
	return &assignmentFaultStorage{
		tenantStoresAdminStorage: newTenantStoresAdminStorage(),
		faults:                   map[string]*assignmentStoreFault{},
	}
}

// fault returns the faults of tenant's store, to set or to read.
func (s *assignmentFaultStorage) fault(tenant string) *assignmentStoreFault {
	f, ok := s.faults[tenant]
	if !ok {
		f = &assignmentStoreFault{}
		s.faults[tenant] = f
	}
	return f
}

func (s *assignmentFaultStorage) CreateAssignment(ctx context.Context, a *AdminAssignment) error {
	if err := s.fault(s.tenantOf(ctx)).createErr; err != nil {
		return err
	}
	return s.tenantStoresAdminStorage.CreateAssignment(ctx, a)
}

func (s *assignmentFaultStorage) GetAssignment(ctx context.Context, id string) (*AdminAssignment, error) {
	if err := s.fault(s.tenantOf(ctx)).getErr; err != nil {
		return nil, err
	}
	return s.tenantStoresAdminStorage.GetAssignment(ctx, id)
}

func (s *assignmentFaultStorage) ListAssignments(ctx context.Context, opts ListAdminAssignmentsOptions) ([]*AdminAssignment, error) {
	if err := s.fault(s.tenantOf(ctx)).listErr; err != nil {
		return nil, err
	}
	return s.tenantStoresAdminStorage.ListAssignments(ctx, opts)
}

func (s *assignmentFaultStorage) GetAssignmentVersion(ctx context.Context, id string) (*AdminAssignment, []byte, error) {
	if err := s.fault(s.tenantOf(ctx)).versionErr; err != nil {
		return nil, nil, err
	}
	return s.tenantStoresAdminStorage.GetAssignmentVersion(ctx, id)
}

func (s *assignmentFaultStorage) SwapAssignment(ctx context.Context, a *AdminAssignment, version []byte) ([]byte, bool, error) {
	f := s.fault(s.tenantOf(ctx))
	f.swaps++
	if f.swapErr != nil && f.swapCommits {
		if _, _, err := s.tenantStoresAdminStorage.SwapAssignment(ctx, a, version); err != nil {
			return nil, false, err
		}
	}
	if f.swapErr != nil || f.loseSwap {
		return nil, false, f.swapErr
	}
	return s.tenantStoresAdminStorage.SwapAssignment(ctx, a, version)
}

func (s *assignmentFaultStorage) DeleteAssignmentVersion(ctx context.Context, id string, version []byte) (bool, error) {
	f := s.fault(s.tenantOf(ctx))
	f.deletes++
	if f.deleteErr != nil || f.loseDelete {
		return false, f.deleteErr
	}
	return s.tenantStoresAdminStorage.DeleteAssignmentVersion(ctx, id, version)
}

// newFaultFixture is a manager over a system store that holds "grant" for
// tenant-1, with no fault set.
func newFaultFixture(t *testing.T) (*AdminManager, *hookAuditLogger, *assignmentFaultStorage) {
	t.Helper()
	storage := newAssignmentFaultStorage()
	putAssignment(t, storage.tenantStoresAdminStorage, tenantctx.SystemTenantID, "grant", []string{"tenant-1"})
	m, logger := newVersionedTestManager(t, storage)
	return m, logger, storage
}

// An update that cannot be written, or cannot be recorded, is an error that
// names its cause, and the trail says no more than is known of it: failed
// when nothing was written, pending when that cannot be told.
func TestUpdateAssignment_StoreFaults(t *testing.T) {
	sys := tenantctx.WithSystem(context.Background())
	inactive := false
	revoke := UpdateAdminAssignmentOptions{Active: &inactive}

	t.Run("swap always loses", func(t *testing.T) {
		m, logger, storage := newFaultFixture(t)
		before := storedGrant(t, storage.tenantStoresAdminStorage, "grant")
		f := storage.fault(tenantctx.SystemTenantID)
		f.loseSwap = true

		_, err := m.UpdateAssignment(sys, "grant", revoke)
		require.Error(t, err)
		assert.Equal(t, dberrors.ErrConflict, dberrors.Code(err), "got %v", err)
		assert.Equal(t, assignmentUpdateAttempts, f.swaps)
		assert.Equal(t, before, storedGrant(t, storage.tenantStoresAdminStorage, "grant"))
		requireResolvedRecord(t, logger.events, "admin.assignment.update", AuditOutcomeFailure)
	})

	t.Run("swap error", func(t *testing.T) {
		m, logger, storage := newFaultFixture(t)
		before := storedGrant(t, storage.tenantStoresAdminStorage, "grant")
		storage.fault(tenantctx.SystemTenantID).swapErr = errNotStored

		_, err := m.UpdateAssignment(sys, "grant", revoke)
		require.ErrorIs(t, err, errStoreDown)
		assert.NotErrorIs(t, err, ErrAdminAssignmentNotFound)
		assert.NotContains(t, err.Error(), "could not be confirmed")
		assert.Equal(t, before, storedGrant(t, storage.tenantStoresAdminStorage, "grant"))
		requireResolvedRecord(t, logger.events, "admin.assignment.update", AuditOutcomeFailure)
	})

	t.Run("swap error of unknown outcome", func(t *testing.T) {
		m, logger, storage := newFaultFixture(t)
		storage.fault(tenantctx.SystemTenantID).swapErr = errStoreDown

		_, err := m.UpdateAssignment(sys, "grant", revoke)
		require.ErrorIs(t, err, errStoreDown)
		require.ErrorContains(t, err, "could not be confirmed")
		assert.True(t, IsReplayUnsafe(err))
		requireOnlyPending(t, logger.events, "admin.assignment.update")
	})

	t.Run("swap written but reported as an error", func(t *testing.T) {
		m, logger, storage := newFaultFixture(t)
		f := storage.fault(tenantctx.SystemTenantID)
		f.swapErr, f.swapCommits = errStoreDown, true

		updated, err := m.UpdateAssignment(sys, "grant", revoke)
		require.NoError(t, err)
		assert.False(t, updated.Active)
		assert.False(t, storedGrant(t, storage.tenantStoresAdminStorage, "grant").Active)
		requireResolvedRecord(t, logger.events, "admin.assignment.update", AuditOutcomeSuccess)
	})

	t.Run("system store version read error for a tenant caller", func(t *testing.T) {
		m, logger, storage := newFaultFixture(t)
		storage.fault(tenantctx.SystemTenantID).versionErr = errStoreDown

		_, err := m.UpdateAssignment(tenantCtx("tenant-1"), "grant", revoke)
		require.ErrorIs(t, err, errStoreDown)
		assert.NotErrorIs(t, err, ErrAdminAssignmentNotFound)
		assert.Empty(t, logger.events)
	})

	t.Run("outcome record fails", func(t *testing.T) {
		m, logger, storage := newFaultFixture(t)
		records := 0
		logger.onLog = func() error {
			if records++; records > 1 {
				return errAuditSinkDown
			}
			return nil
		}

		_, err := m.UpdateAssignment(sys, "grant", revoke)
		require.ErrorIs(t, err, errAuditSinkDown)
		require.ErrorContains(t, err, "outcome record could not be written")
		assert.True(t, IsReplayUnsafe(err))
		assert.False(t, storedGrant(t, storage.tenantStoresAdminStorage, "grant").Active, "the recorded attempt stands")
	})
}

// A delete that cannot be written keeps the grant. One whose outcome cannot
// be recorded has revoked it, and made again finishes.
func TestDeleteAssignment_StoreFaults(t *testing.T) {
	sys := tenantctx.WithSystem(context.Background())
	const action = "admin.assignment.delete"

	t.Run("swap always loses", func(t *testing.T) {
		m, logger, storage := newFaultFixture(t)
		f := storage.fault(tenantctx.SystemTenantID)
		f.loseSwap = true

		err := m.DeleteAssignment(sys, "grant")
		require.Error(t, err)
		assert.Equal(t, dberrors.ErrConflict, dberrors.Code(err), "got %v", err)
		assert.Equal(t, assignmentUpdateAttempts, f.swaps)
		assert.True(t, storedGrant(t, storage.tenantStoresAdminStorage, "grant").Active)
		requireResolvedRecord(t, logger.events, action, AuditOutcomeFailure)
	})

	t.Run("swap error", func(t *testing.T) {
		m, logger, storage := newFaultFixture(t)
		storage.fault(tenantctx.SystemTenantID).swapErr = errNotStored

		require.ErrorIs(t, m.DeleteAssignment(sys, "grant"), errStoreDown)
		assert.True(t, storedGrant(t, storage.tenantStoresAdminStorage, "grant").Active)
		requireResolvedRecord(t, logger.events, action, AuditOutcomeFailure)
	})

	t.Run("swap error of unknown outcome", func(t *testing.T) {
		m, logger, storage := newFaultFixture(t)
		storage.fault(tenantctx.SystemTenantID).swapErr = errStoreDown

		require.ErrorContains(t, m.DeleteAssignment(sys, "grant"), "could not be confirmed")
		requireOnlyPending(t, logger.events, action)
	})

	t.Run("swap written but reported as an error", func(t *testing.T) {
		m, logger, storage := newFaultFixture(t)
		f := storage.fault(tenantctx.SystemTenantID)
		f.swapErr, f.swapCommits = errStoreDown, true

		require.NoError(t, m.DeleteAssignment(sys, "grant"))
		requireGrantDenied(t, m, "tenant-1")
		requireResolvedRecord(t, logger.events, action, AuditOutcomeSuccess)
	})

	t.Run("outcome record fails", func(t *testing.T) {
		m, logger, _ := newFaultFixture(t)
		records := 0
		logger.onLog = func() error {
			if records++; records > 1 {
				return errAuditSinkDown
			}
			return nil
		}
		require.ErrorIs(t, m.DeleteAssignment(sys, "grant"), errAuditSinkDown)
		requireGrantDenied(t, m, "tenant-1")

		logger.onLog = nil
		require.NoError(t, m.DeleteAssignment(sys, "grant"), "the delete must be possible again")
		requireResolvedRecord(t, logger.events, action, AuditOutcomeSuccess)
		assert.ErrorIs(t, m.DeleteAssignment(sys, "grant"), ErrAdminAssignmentNotFound)
	})
}

// A tenant copy that cannot be removed fails the delete and names the
// tenant. The revocation is recorded and holds in that tenant all the same,
// and the delete made again removes the copy.
func TestDeleteAssignment_CopyFaults(t *testing.T) {
	requireConflict := func(t *testing.T, err error) {
		var qe *dberrors.QBError
		require.True(t, errors.As(err, &qe), "got %v", err)
		assert.Equal(t, dberrors.ErrConflict, qe.Code)
	}
	requireStoreDown := func(t *testing.T, err error) { require.ErrorIs(t, err, errStoreDown) }

	for _, tc := range []struct {
		name  string
		set   func(*assignmentStoreFault)
		check func(*testing.T, error)
	}{
		{"delete always loses", func(f *assignmentStoreFault) { f.loseDelete = true }, requireConflict},
		{"delete error", func(f *assignmentStoreFault) { f.deleteErr = errStoreDown }, requireStoreDown},
		{"version read error", func(f *assignmentStoreFault) { f.versionErr = errStoreDown }, requireStoreDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logger, storage := newFaultFixture(t)
			putAssignment(t, storage.tenantStoresAdminStorage, "tenant-1", "grant", []string{"tenant-1"})
			tc.set(storage.fault("tenant-1"))
			sys := tenantctx.WithSystem(context.Background())

			err := m.DeleteAssignment(sys, "grant")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "tenant-1")
			tc.check(t, err)

			kept, err := storage.tenantStoresAdminStorage.GetAssignment(tenantCtx("tenant-1"), "grant")
			require.NoError(t, err, "the copy must still be in the tenant's store")
			assert.True(t, kept.Active)
			requireGrantDenied(t, m, "tenant-1")
			_, err = m.GetAssignment(sys, "grant")
			require.ErrorIs(t, err, ErrAdminAssignmentNotFound)
			assert.Equal(t, []AuditOutcome{AuditOutcomePending, AuditOutcomeSuccess}, auditOutcomes(logger))

			*storage.fault("tenant-1") = assignmentStoreFault{}
			require.NoError(t, m.DeleteAssignment(sys, "grant"), "the delete must be possible again")
			_, err = storage.tenantStoresAdminStorage.GetAssignment(tenantCtx("tenant-1"), "grant")
			assert.True(t, dberrors.IsNotFound(err), "the copy must be gone, got %v", err)
			requireGrantDenied(t, m, "tenant-1")
			assert.Equal(t, []AuditOutcome{AuditOutcomePending, AuditOutcomeSuccess, AuditOutcomePending, AuditOutcomeSuccess}, auditOutcomes(logger))
			assert.ErrorIs(t, m.DeleteAssignment(sys, "grant"), ErrAdminAssignmentNotFound)
		})
	}
}

// A delete of an assignment only a tenant's own store holds leaves nothing
// there, not even a marker.
func TestDeleteAssignment_TenantOwnGrantLeavesNoRecord(t *testing.T) {
	m, logger, storage := newFaultFixture(t)
	putAssignment(t, storage.tenantStoresAdminStorage, "tenant-1", "own", []string{"tenant-1"})
	require.NoError(t, m.DeleteAssignment(tenantCtx("tenant-1"), "own"))
	_, err := storage.tenantStoresAdminStorage.GetAssignment(tenantCtx("tenant-1"), "own")
	assert.True(t, dberrors.IsNotFound(err), "got %v", err)
	requireResolvedRecord(t, logger.events, "admin.assignment.delete", AuditOutcomeSuccess)
}

// A store that cannot be read is an error, never a missing assignment, an
// empty list or a permission decision.
func TestAssignmentReads_StoreFaults(t *testing.T) {
	sys := tenantctx.WithSystem(context.Background())
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		store string
	}{
		{"tenant caller, system store", tenantCtx("tenant-1"), tenantctx.SystemTenantID},
		{"tenant caller, own store", tenantCtx("tenant-1"), "tenant-1"},
		{"system caller, system store", sys, tenantctx.SystemTenantID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _, storage := newFaultFixture(t)
			f := storage.fault(tc.store)
			f.getErr, f.listErr = errStoreDown, errStoreDown

			got, err := m.GetAssignment(tc.ctx, "in-no-store")
			require.ErrorIs(t, err, errStoreDown)
			assert.NotErrorIs(t, err, ErrAdminAssignmentNotFound)
			assert.Nil(t, got)

			listed, err := m.ListAssignments(tc.ctx, ListAdminAssignmentsOptions{})
			require.ErrorIs(t, err, errStoreDown)
			assert.Nil(t, listed)
		})
	}

	t.Run("check cannot ask the system store", func(t *testing.T) {
		storage := newAssignmentFaultStorage()
		putAssignment(t, storage.tenantStoresAdminStorage, "tenant-1", "own-grant", []string{"tenant-1"})
		m, _ := newVersionedTestManager(t, storage)
		storage.fault(tenantctx.SystemTenantID).getErr = errStoreDown

		resp, err := m.CheckPermission(tenantCtx("tenant-1"), &AdminCheckRequest{UserID: 60001, Permission: PermUserRead})
		require.ErrorIs(t, err, errStoreDown)
		assert.Nil(t, resp)
	})
}

// Recording a grant's use is advisory: a check is answered the same when the
// record cannot be written.
func TestCheckPermission_UseRecordIsAdvisory(t *testing.T) {
	check := func(t *testing.T, m *AdminManager) {
		t.Helper()
		resp, err := m.CheckPermission(tenantCtx("tenant-1"), &AdminCheckRequest{UserID: 60001, Permission: PermUserRead})
		require.NoError(t, err)
		assert.True(t, resp.Allowed, "reason: %s", resp.Reason)
	}

	t.Run("version read error", func(t *testing.T) {
		m, _, storage := newFaultFixture(t)
		f := storage.fault(tenantctx.SystemTenantID)
		f.versionErr = errStoreDown
		check(t, m)
		assert.Zero(t, f.swaps, "no swap without a version")
	})

	t.Run("swap loses", func(t *testing.T) {
		m, _, storage := newFaultFixture(t)
		f := storage.fault(tenantctx.SystemTenantID)
		f.loseSwap = true
		check(t, m)
		assert.Equal(t, 1, f.swaps, "a lost use record is not retried")
	})
}

func TestPageAssignments(t *testing.T) {
	a, b, c := &AdminAssignment{ID: "a"}, &AdminAssignment{ID: "b"}, &AdminAssignment{ID: "c"}
	list := []*AdminAssignment{a, b, c}
	for _, tc := range []struct {
		name          string
		offset, limit int
		want          []*AdminAssignment
	}{
		{"negative offset", -1, 2, []*AdminAssignment{a, b}},
		{"offset at the end", 3, 1, []*AdminAssignment{}},
		{"offset past the end", 4, 0, []*AdminAssignment{}},
		{"limit 0", 1, 0, []*AdminAssignment{b, c}},
		{"negative limit", 1, -1, []*AdminAssignment{b, c}},
		{"limit inside the list", 1, 1, []*AdminAssignment{b}},
		{"limit past the end", 1, 5, []*AdminAssignment{b, c}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := pageAssignments(list, tc.offset, tc.limit)
			assert.NotNil(t, got)
			assert.Equal(t, tc.want, got)
		})
	}
}
