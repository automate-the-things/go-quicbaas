//go:build rest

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

package rest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// memoryEngine is the engine's tenant directory: the live tenants' names.
type memoryEngine map[string]string

func (e memoryEngine) CreateTenant(_ context.Context, id, name, _ string) error {
	if _, live := e[id]; live {
		return qrdbsdk.ErrTenantExists
	}
	e[id] = name
	return nil
}

func (e memoryEngine) DeleteTenant(_ context.Context, id string) error {
	delete(e, id)
	return nil
}

func (e memoryEngine) EngineTenant(_ context.Context, id string) (string, bool, error) {
	name, live := e[id]
	return name, live, nil
}

func (e memoryEngine) RenameEngineTenant(_ context.Context, id, name string) error {
	e[id] = name
	return nil
}

func (memoryEngine) UpdateQuotas(context.Context, string, qrdbsdk.Quotas) error { return nil }

func (memoryEngine) UpdateEntitlements(context.Context, string, qrdbsdk.Entitlements) error {
	return nil
}

// leaderLossSeeder is a role seeder that loses its leader while lost is set.
type leaderLossSeeder struct {
	iam.TenantRoleSeeder

	lost bool
}

func (s *leaderLossSeeder) SeedBuiltInRoles(ctx context.Context, tenantID string) error {
	if s.lost {
		return &qrdbservice.NotLeaderError{ShardID: 1}
	}
	return s.TenantRoleSeeder.SeedBuiltInRoles(ctx, tenantID)
}

// keptCreation is a handler over the production tenant manager, whose
// creations keep their record when the role seed loses its leader.
type keptCreation struct {
	handler *IAMHandler
	tenants *iam.DefaultTenantManager
	storage *iam.MemoryStorage
	engine  memoryEngine
	seeder  *leaderLossSeeder
	sweeper *registrationSweeper
	timers  *fakeTimers
	clock   *testClock
}

func newKeptCreation(t *testing.T) *keptCreation {
	t.Helper()
	handler := setupSelfRegHandler(t, brokerSelfRegConfig())
	svc := handler.server.service.(*selfRegService)
	k := &keptCreation{
		handler: handler,
		storage: svc.tenants.storage,
		engine:  memoryEngine{},
		seeder:  &leaderLossSeeder{TenantRoleSeeder: svc.tenants.roleSeeder, lost: true},
		clock:   &testClock{at: time.Now()},
	}
	k.tenants = iam.NewDefaultTenantManager(k.storage)
	k.tenants.SetQRDBTenantProvisioner(k.engine)
	k.tenants.SetRoleSeeder(k.seeder)
	k.sweeper, k.timers = newTestSweeper(handler, k.clock)
	k.sweeper.tenants = k.tenants
	// The process-wide store holds the sessions other tests began.
	k.sweeper.sessions = &registrationSessionStore{}
	handler.server.registrationSweeper = k.sweeper
	t.Cleanup(func() { handler.server.registrationSweeper = nil })
	return k
}

// register provisions a registration of acme-inc and returns its session.
func (k *keptCreation) register() (*registrationSession, error) {
	sess := &registrationSession{
		tenantID:   "acme-inc",
		tenantName: "Acme Inc",
		email:      "jane@acme.example",
		expiresAt:  time.Now().Add(selfRegistrationSessionTTL),
	}
	svc := k.handler.server.service.(*selfRegService)
	return sess, k.handler.provisionRegistration(context.Background(), k.tenants, svc.store, sess, "")
}

// TestProvisionRegistration_DiscardsAKeptCreationAtItsExpiry: a leader
// election during the creation leaves its record for a retry. No session holds
// it, so the sweeper removes it when the registration expires and the tenant
// ID is free again.
func TestProvisionRegistration_DiscardsAKeptCreationAtItsExpiry(t *testing.T) {
	k := newKeptCreation(t)
	sess, err := k.register()

	require.True(t, iam.IsLeaderLoss(err), "err: %v", err)
	record, err := k.storage.GetTenant(context.Background(), "acme-inc")
	require.NoError(t, err)
	require.NotNil(t, record.Provisioning, "the leader loss leaves the unfinished record")
	require.Len(t, k.timers.all(), 1, "the sweeper has a timer for the record")
	require.InDelta(t, time.Until(sess.expiresAt), k.timers.all()[0].wait, float64(time.Minute))

	k.clock.at = afterExpiry()
	k.timers.all()[0].fire()

	require.Empty(t, tenantIDs(t, k.handler))
	require.Empty(t, k.engine)
	k.seeder.lost = false
	_, err = k.register()
	require.NoError(t, err, "the tenant ID is free")
}

// TestProvisionRegistration_KeepsATenantFinishedBeforeTheExpiry: the timer of
// a kept creation leaves a tenant alone whose creation and registration were
// finished meanwhile.
func TestProvisionRegistration_KeepsATenantFinishedBeforeTheExpiry(t *testing.T) {
	ctx := context.Background()
	k := newKeptCreation(t)
	sess, err := k.register()
	require.True(t, iam.IsLeaderLoss(err), "err: %v", err)
	require.Len(t, k.timers.all(), 1)

	k.seeder.lost = false
	_, err = k.tenants.CreateTenant(ctx, iam.CreateTenantOptions{
		ID:               sess.tenantID,
		Name:             sess.tenantName,
		IsolationType:    selfRegistrationIsolationType(sess.isolationMode),
		Settings:         &iam.TenantSettings{DisplayName: sess.tenantName},
		SelfRegistration: &iam.TenantSelfRegistration{Expires: sess.expiresAt, ID: sess.registrationID},
	})
	require.NoError(t, err)
	sess.claimFence, err = claimRegistration(ctx, k.tenants, sess.tenantID, sess.registrationID, iam.SelfRegistrationFinishing, "finish")
	require.NoError(t, err)
	require.NoError(t, finishRegistration(ctx, k.tenants, sess))

	k.clock.at = afterExpiry()
	k.timers.all()[0].fire()

	_, err = k.tenants.GetTenant(ctx, sess.tenantID)
	require.NoError(t, err)
	require.Contains(t, k.engine, sess.tenantID)
	require.Len(t, k.timers.all(), 1, "nothing is left to discard")
}

// TestProvisionRegistration_ATakenIDArmsNothing: a refusal because the ID is
// taken stored nothing, so the timer of the registration that holds the ID
// keeps its time.
func TestProvisionRegistration_ATakenIDArmsNothing(t *testing.T) {
	k := newKeptCreation(t)
	k.seeder.lost = false
	_, err := k.register()
	require.NoError(t, err)
	k.sweeper.arm(context.Background(), "acme-inc", time.Second)

	_, err = k.register()

	require.True(t, dberrors.Is(err, dberrors.ErrAlreadyExists), "err: %v", err)
	require.Len(t, k.timers.all(), 1)
	require.False(t, k.timers.all()[0].stopped.Load(), "the earlier timer still runs")
}

// refusingCreates is a tenant manager whose CreateTenant fails with err.
type refusingCreates struct {
	iam.TenantManager

	err error
}

func (r refusingCreates) CreateTenant(context.Context, iam.CreateTenantOptions) (*iam.Tenant, error) {
	return nil, r.err
}

// TestProvisionRegistration_ArmsForWhatACreateMayLeave: every failed create
// may have left its record, except a refusal that names another owner of the
// ID and does not report a rollback of its own that failed.
func TestProvisionRegistration_ArmsForWhatACreateMayLeave(t *testing.T) {
	failedRollback := &iam.TenantRollbackError{TenantID: "acme-inc", Err: errors.New("store down")}
	tests := []struct {
		name  string
		err   error
		armed int
	}{
		{"storage failure", errors.New("store down"), 1},
		{"already exists", &dberrors.QBError{Code: dberrors.ErrAlreadyExists}, 0},
		{"another creation runs", &dberrors.QBError{Code: dberrors.ErrConflict}, 0},
		{"already exists, own record not removed", &dberrors.QBError{Code: dberrors.ErrAlreadyExists, Err: failedRollback}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := newKeptCreation(t)
			sess := &registrationSession{tenantID: "acme-inc", expiresAt: time.Now().Add(selfRegistrationSessionTTL)}

			err := k.handler.provisionRegistration(context.Background(), refusingCreates{err: tt.err}, nil, sess, "")

			require.Same(t, tt.err, err)
			require.Len(t, k.timers.all(), tt.armed)
		})
	}
}

func TestProvisionRegistration_ReturnsTheErrorWithoutASweeper(t *testing.T) {
	k := newKeptCreation(t)
	k.handler.server.registrationSweeper = nil

	_, err := k.register()

	require.True(t, iam.IsLeaderLoss(err), "err: %v", err)
	require.Empty(t, k.timers.all())
}
