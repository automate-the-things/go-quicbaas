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

	"github.com/stretchr/testify/require"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// actorOn binds an authenticated principal into base, as ctxWithActor does
// over context.Background.
func actorOn(base context.Context, userID uint64) context.Context {
	login := fmt.Sprintf("admin-%d", userID)
	return auth.SubjectIntoContext(tenantctx.WithSystem(base), interfaces.Subject{
		ID:            login,
		Username:      login,
		UserID:        userID,
		Authenticated: true,
	})
}

// grantOp is one of the two audited grants: how to make it on a caller
// context derived from base, how many of them storage holds for userID,
// and the fault switches of its store.
type grantOp struct {
	action string
	run    func(t *testing.T, f *auditOrderFixture, base context.Context, userID uint64) (string, error)
	stored func(t *testing.T, f *auditOrderFixture, userID uint64) int
	fault  func(f *auditOrderFixture) *storeFault
}

func grantOps() []grantOp {
	sys := tenantctx.WithSystem(context.Background())
	return []grantOp{
		{
			action: "admin.assignment.create",
			run: func(t *testing.T, f *auditOrderFixture, base context.Context, userID uint64) (string, error) {
				a, err := f.manager.CreateAssignment(tenantctx.WithSystem(base), CreateAdminAssignmentOptions{
					UserID:    userID,
					AdminRole: AdminRoleTenantAdmin,
					TenantIDs: []string{"tenant-1"},
					GrantedBy: "system",
				})
				if err != nil {
					require.Nil(t, a)
					return "", err
				}
				return a.ID, nil
			},
			stored: func(t *testing.T, f *auditOrderFixture, userID uint64) int {
				list, err := f.admin.AdminStorage.ListAssignments(sys, ListAdminAssignmentsOptions{UserID: userID})
				require.NoError(t, err)
				return len(list)
			},
			fault: func(f *auditOrderFixture) *storeFault { return &f.admin.storeFault },
		},
		{
			action: "admin.impersonation.start",
			run: func(t *testing.T, f *auditOrderFixture, base context.Context, userID uint64) (string, error) {
				// The actor needs the impersonate permission: it is
				// seeded straight into storage, outside the faults.
				require.NoError(t, f.admin.AdminStorage.CreateAssignment(sys, &AdminAssignment{
					ID: fmt.Sprintf("seed-%d", userID), UserID: userID, AdminRole: AdminRoleSuperAdmin,
					TenantIDs: []string{"tenant-1"}, GrantedBy: "seed", Active: true,
				}))
				s, err := f.manager.StartImpersonation(actorOn(base, userID), &StartImpersonationOptions{
					TargetUserID: 50001,
					TenantID:     "tenant-1",
					Reason:       "audit outcome test",
				})
				if err != nil {
					require.Nil(t, s)
					return "", err
				}
				return s.ID, nil
			},
			stored: func(t *testing.T, f *auditOrderFixture, userID uint64) int {
				active, err := f.impersonation.ImpersonationStorage.ListActiveImpersonations(sys, userID)
				require.NoError(t, err)
				return len(active)
			},
			fault: func(f *auditOrderFixture) *storeFault { return &f.impersonation.storeFault },
		},
	}
}

// TestAdminManager_GrantWithoutAuditLoggerIsRefused: with no audit logger
// neither grant is stored, since nothing could record it (#3853 finding 1).
func TestAdminManager_GrantWithoutAuditLoggerIsRefused(t *testing.T) {
	sys := tenantctx.WithSystem(context.Background())
	admin := NewMemoryAdminStorage()
	imp := NewMemoryImpersonationStorage()
	manager, err := NewAdminManager(AdminManagerOptions{
		AdminStorage:         admin,
		ImpersonationStorage: imp,
		TargetResolver: &mapTargetResolver{users: map[string]map[uint64]bool{
			"tenant-1": {50001: true},
		}},
	})
	require.NoError(t, err)

	a, err := manager.CreateAssignment(sys, CreateAdminAssignmentOptions{
		UserID:    30030,
		AdminRole: AdminRoleSuperAdmin,
		TenantIDs: []string{"tenant-1"},
		GrantedBy: "owner:break-glass",
	})
	require.ErrorIs(t, err, ErrAdminAuditLoggerRequired)
	require.Nil(t, a)
	list, err := admin.ListAssignments(sys, ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	require.Empty(t, list, "an assignment was stored with no audit logger")

	// The actor's permission is seeded straight into storage, so the
	// refusal below is the logger's and not the permission check's.
	require.NoError(t, admin.CreateAssignment(sys, &AdminAssignment{
		ID: "seed", UserID: 30030, AdminRole: AdminRoleSuperAdmin,
		TenantIDs: []string{"tenant-1"}, GrantedBy: "seed", Active: true,
	}))
	s, err := manager.StartImpersonation(ctxWithActor(30030), &StartImpersonationOptions{
		TargetUserID: 50001,
		TenantID:     "tenant-1",
		Reason:       "no logger test",
	})
	require.ErrorIs(t, err, ErrAdminAuditLoggerRequired)
	require.Nil(t, s)
	active, err := imp.ListActiveImpersonations(sys, 30030)
	require.NoError(t, err)
	require.Empty(t, active, "a session was stored with no audit logger")
}

// TestAdminManager_GrantOutcomeIsResolvedAfterStore covers the outcome the
// trail states for each way the store can end (#3853 findings 3 and 4).
func TestAdminManager_GrantOutcomeIsResolvedAfterStore(t *testing.T) {
	for _, op := range grantOps() {
		t.Run(op.action, func(t *testing.T) {
			// A store aborted by the caller's cancellation is still
			// corrected: the correction does not run on that context.
			t.Run("caller context cancelled during store", func(t *testing.T) {
				f := newAuditOrderFixture(t)
				base, cancel := context.WithCancel(context.Background())
				defer cancel()
				op.fault(f).cancelOnStore = cancel
				_, err := op.run(t, f, base, 30040)
				require.ErrorIs(t, err, context.Canceled)
				require.Zero(t, op.stored(t, f, 30040))
				requireCorrectedRecord(t, f.logger.events, op.action)
			})

			// A write that commits and then reports an error is a grant
			// that exists: success is recorded, never a failure.
			t.Run("store commits but reports an error", func(t *testing.T) {
				f := newAuditOrderFixture(t)
				op.fault(f).commitThenFail = true
				id, err := op.run(t, f, context.Background(), 30041)
				require.NoError(t, err)
				require.NotEmpty(t, id)
				require.Equal(t, 1, op.stored(t, f, 30041))
				requireResolvedRecord(t, f.logger.events, op.action, AuditOutcomeSuccess)
			})

			// A store error whose persisted state cannot be read leaves the
			// attempt record standing, unresolved: indeterminate.
			t.Run("store fails and storage cannot confirm", func(t *testing.T) {
				f := newAuditOrderFixture(t)
				op.fault(f).commitThenFail = true
				op.fault(f).getFail = true
				_, err := op.run(t, f, context.Background(), 30042)
				require.ErrorIs(t, err, ErrAdminGrantOutcomeUnconfirmed)
				require.ErrorContains(t, err, "could not be confirmed")
				require.True(t, IsReplayUnsafe(err))
				require.ErrorIs(t, err, errStoreDown)
				requireOnlyPending(t, f.logger.events, op.action)
			})

			// A grant stored whose success record cannot be written keeps
			// its attempt record; the caller is told.
			t.Run("success record cannot be written", func(t *testing.T) {
				f := newAuditOrderFixture(t)
				f.logger.failOutcome = AuditOutcomeSuccess
				_, err := op.run(t, f, context.Background(), 30043)
				require.ErrorIs(t, err, ErrAdminGrantOutcomeUnrecorded)
				require.ErrorContains(t, err, "outcome record could not be written")
				require.True(t, IsReplayUnsafe(err))
				require.Equal(t, 1, op.stored(t, f, 30043))
				requireOnlyPending(t, f.logger.events, op.action)
			})

			// A store that times out may still commit after the read that
			// looks for the grant: not-found then is no proof of absence,
			// so no failure is recorded that the late commit would
			// contradict.
			unknownOutcomes := []struct {
				name string
				err  error
			}{
				{"propose error", &qrdbservice.ProposeError{Err: errors.New("no response")}},
				{"context deadline", context.DeadlineExceeded},
				{"timeout class", &dberrors.QBError{Code: dberrors.ErrTimeout, Op: "store", Err: errors.New("no response")}},
				{"context cancelled", context.Canceled},
				{"unmarked error", errStoreDown},
			}
			for i, tc := range unknownOutcomes {
				userID := uint64(30050 + i)
				t.Run("store outcome is unknown and commits later/"+tc.name, func(t *testing.T) {
					f := newAuditOrderFixture(t)
					fault := op.fault(f)
					fault.failWith = tc.err
					_, err := op.run(t, f, context.Background(), userID)
					require.ErrorIs(t, err, ErrAdminGrantOutcomeUnconfirmed)
					require.ErrorContains(t, err, "could not be confirmed")
					require.True(t, IsReplayUnsafe(err))
					require.Zero(t, op.stored(t, f, userID))
					requireOnlyPending(t, f.logger.events, op.action)

					require.NotNil(t, fault.late)
					require.NoError(t, fault.late())
					require.Equal(t, 1, op.stored(t, f, userID))
					requireOnlyPending(t, f.logger.events, op.action)
				})
			}

			// A refusal that proves nothing was stored is still recorded as
			// a failure, and stays a retryable leader loss.
			t.Run("store refuses with proof", func(t *testing.T) {
				f := newAuditOrderFixture(t)
				op.fault(f).failWith = &qrdbservice.NotLeaderError{ShardID: 1}
				_, err := op.run(t, f, context.Background(), 30060)
				require.Error(t, err)
				require.True(t, IsLeaderLoss(err))
				require.False(t, IsReplayUnsafe(err))
				require.Zero(t, op.stored(t, f, 30060))
				requireCorrectedRecord(t, f.logger.events, op.action)
			})

			// A store that refuses the request before any write is proof
			// that nothing was stored: a failure is recorded.
			t.Run("store refuses the request", func(t *testing.T) {
				f := newAuditOrderFixture(t)
				op.fault(f).failWith = &dberrors.QBError{Code: dberrors.ErrInvalidInput, Op: "store", Err: errors.New("bad request")}
				_, err := op.run(t, f, context.Background(), 30062)
				require.Error(t, err)
				require.False(t, IsReplayUnsafe(err))
				require.Zero(t, op.stored(t, f, 30062))
				requireCorrectedRecord(t, f.logger.events, op.action)
			})

			// A refused attempt record is an internal error whatever class
			// the sink's error has, so its text reaches no caller.
			t.Run("attempt record refused", func(t *testing.T) {
				f := newAuditOrderFixture(t)
				f.logger.failOutcome = AuditOutcomePending
				f.logger.failErr = &dberrors.QBError{Code: dberrors.ErrInvalidInput, Op: "audit.append", Err: errors.New("private sink detail")}
				_, err := op.run(t, f, context.Background(), 30061)
				require.Error(t, err)
				require.Zero(t, op.stored(t, f, 30061))
				var qbErr *dberrors.QBError
				require.True(t, errors.As(err, &qbErr))
				require.Equal(t, dberrors.ErrInternal, qbErr.Code)
			})
		})
	}
}

// requireOnlyPending asserts the trail holds the attempt record of action
// and nothing resolving it.
func requireOnlyPending(t *testing.T, events []*AuditEvent, action string) {
	t.Helper()
	var pending int
	for _, e := range events {
		if e.Action != action {
			continue
		}
		require.Equal(t, AuditOutcomePending, e.Outcome, "an unconfirmed grant was resolved as %s", e.Outcome)
		pending++
	}
	require.Equal(t, 1, pending)
}
