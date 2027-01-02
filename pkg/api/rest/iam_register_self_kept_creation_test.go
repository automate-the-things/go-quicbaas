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
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// memoryEngine is the engine's tenant directory. Like go-qrdb it never makes a
// tenant under the ID of a deleted one again.
type memoryEngine struct {
	// live holds the live tenants' names, deleted the retired IDs.
	live    map[string]string
	deleted map[string]bool
	// answers are the errors the next creates end with before they create
	// anything; creates lists the ID of every create.
	answers []error
	creates []string
}

func newMemoryEngine() *memoryEngine {
	return &memoryEngine{live: map[string]string{}, deleted: map[string]bool{}}
}

func (e *memoryEngine) CreateTenant(_ context.Context, id, name, _ string) error {
	e.creates = append(e.creates, id)
	if len(e.answers) > 0 {
		answer := e.answers[0]
		e.answers = e.answers[1:]
		return answer
	}
	if e.deleted[id] {
		return &qrdbsdk.TenantDeletedError{TenantID: id}
	}
	if _, live := e.live[id]; live {
		return qrdbsdk.ErrTenantExists
	}
	e.live[id] = name
	return nil
}

func (e *memoryEngine) DeleteTenant(_ context.Context, id string) error {
	if _, live := e.live[id]; live {
		delete(e.live, id)
		e.deleted[id] = true
	}
	return nil
}

func (e *memoryEngine) EngineTenant(_ context.Context, id string) (string, bool, error) {
	name, live := e.live[id]
	return name, live, nil
}

func (e *memoryEngine) RenameEngineTenant(_ context.Context, id, name string) error {
	e.live[id] = name
	return nil
}

func (*memoryEngine) UpdateQuotas(context.Context, string, qrdbsdk.Quotas) error { return nil }

func (*memoryEngine) UpdateEntitlements(context.Context, string, qrdbsdk.Entitlements) error {
	return nil
}

// leaderLossSeeder is a role seeder that loses its leader while lost is set.
// retiredIDUsers is the production user store's answer for a retired tenant ID:
// every read in such a tenant is refused as tenant not found.
type retiredIDUsers struct {
	iam.UserStorage

	engine *memoryEngine
}

func (s retiredIDUsers) refuse(tenantID string) error {
	if s.engine.deleted[tenantID] {
		return iam.ErrTenantNotFound
	}
	return nil
}

func (s retiredIDUsers) GetUser(ctx context.Context, tenantID string, userID uint64) (*iam.User, error) {
	if err := s.refuse(tenantID); err != nil {
		return nil, err
	}
	return s.UserStorage.GetUser(ctx, tenantID, userID)
}

func (s retiredIDUsers) GetUserByEmail(ctx context.Context, tenantID, email string) (*iam.User, error) {
	if err := s.refuse(tenantID); err != nil {
		return nil, err
	}
	return s.UserStorage.GetUserByEmail(ctx, tenantID, email)
}

func (s retiredIDUsers) GetUserByUsername(ctx context.Context, tenantID, username string) (*iam.User, error) {
	if err := s.refuse(tenantID); err != nil {
		return nil, err
	}
	return s.UserStorage.GetUserByUsername(ctx, tenantID, username)
}

func (s retiredIDUsers) ListUsers(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.User, error) {
	if err := s.refuse(tenantID); err != nil {
		return nil, err
	}
	return s.UserStorage.ListUsers(ctx, tenantID, opts)
}

type leaderLossSeeder struct {
	iam.TenantRoleSeeder

	lost bool
}

func (s *leaderLossSeeder) SeedBuiltInRoles(ctx context.Context, tenantID string) error {
	if s.lost {
		return &qrdbsdk.NotLeaderError{ShardID: 1}
	}
	return s.TenantRoleSeeder.SeedBuiltInRoles(ctx, tenantID)
}

// keptCreation is a handler over the production tenant manager, whose
// creations keep their record when the role seed loses its leader.
type keptCreation struct {
	handler *IAMHandler
	tenants *iam.DefaultTenantManager
	storage *iam.MemoryStorage
	engine  *memoryEngine
	seeder  *leaderLossSeeder
	sweeper *registrationSweeper
	timers  *fakeTimers
	clock   *testClock
}

func newKeptCreation(t *testing.T) *keptCreation {
	t.Helper()
	engine := newMemoryEngine()
	var users iam.UserStorage
	handler := setupSelfRegHandlerWithUserStorage(t, brokerSelfRegConfig(), func(s iam.UserStorage) iam.UserStorage {
		users = retiredIDUsers{UserStorage: s, engine: engine}
		return users
	})
	svc := handler.server.service.(*selfRegService)
	k := &keptCreation{
		handler: handler,
		storage: svc.tenants.storage,
		engine:  engine,
		seeder:  &leaderLossSeeder{TenantRoleSeeder: svc.tenants.roleSeeder, lost: true},
		clock:   &testClock{at: time.Now()},
	}
	k.tenants = iam.NewDefaultTenantManager(k.storage)
	k.tenants.SetQRDBTenantProvisioner(k.engine)
	k.tenants.SetRoleSeeder(k.seeder)
	k.tenants.SetUserStorage(users)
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
// it, so the sweeper removes it when the registration expires. The engine
// retired the ID with the tenant, so the next registration gets the next one.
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
	require.Empty(t, k.engine.live)
	k.seeder.lost = false
	sess, err = k.register()
	require.NoError(t, err, "the name can register again")
	require.Equal(t, "acme-inc-2", sess.tenantID)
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
	require.Contains(t, k.engine.live, sess.tenantID)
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

// refusingCreates is a tenant manager whose CreateTenant fails with err and
// whose reads answer with record, or fail with readErr.
type refusingCreates struct {
	iam.TenantManager

	err     error
	record  *iam.Tenant
	readErr error
}

func (r refusingCreates) GetTenant(context.Context, string) (*iam.Tenant, error) {
	return r.record, r.readErr
}

func (r refusingCreates) CreateTenant(context.Context, iam.CreateTenantOptions) (*iam.Tenant, error) {
	return nil, r.err
}

// TestProvisionRegistration_ArmsForWhatACreateMayLeave: while the record cannot
// be read, every failed create may have left its record, whatever its error
// says. Each gets a recheck at the expiry, and never the tenant's own timer,
// which may be another registration's.
func TestProvisionRegistration_ArmsForWhatACreateMayLeave(t *testing.T) {
	failedRollback := &iam.TenantRollbackError{TenantID: "acme-inc", Err: errors.New("store down")}
	tests := []struct {
		name string
		err  error
	}{
		{"storage failure", errors.New("store down")},
		{"already exists", &dberrors.QBError{Code: dberrors.ErrAlreadyExists}},
		{"another creation runs", &dberrors.QBError{Code: dberrors.ErrConflict}},
		{"already exists, own record not removed", &dberrors.QBError{Code: dberrors.ErrAlreadyExists, Err: failedRollback}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := newKeptCreation(t)
			sess := &registrationSession{tenantID: "acme-inc", expiresAt: time.Now().Add(selfRegistrationSessionTTL)}

			err := k.handler.provisionRegistration(context.Background(), refusingCreates{err: tt.err, readErr: errors.New("store down")}, nil, sess, "")

			require.Same(t, tt.err, err)
			require.Len(t, k.timers.all(), 1)
			require.InDelta(t, time.Until(sess.expiresAt), k.timers.all()[0].wait, float64(time.Minute))
			_, recheck := k.sweeper.timers.Load(recheckKey{tenantID: "acme-inc", registrationID: sess.registrationID})
			require.True(t, recheck, "the timer is a recheck of this registration")
		})
	}
}

// TestProvisionRegistration_ArmsForItsOwnRecord: what the stored record says
// decides, not the class of the error. A creation that lost an answer keeps
// its record whatever the engine answers later, and a record of another
// registration keeps the time of its own timer.
func TestProvisionRegistration_ArmsForItsOwnRecord(t *testing.T) {
	t.Run("lost answer, then refused", func(t *testing.T) {
		k := newKeptCreation(t)
		k.engine.answers = []error{&qrdbsdk.NotLeaderError{ShardID: 1}, qrdbsdk.ErrMigrationInProgress}

		sess, err := k.register()

		require.True(t, dberrors.Is(err, dberrors.ErrConflict), "err: %v", err)
		record, err := k.storage.GetTenant(context.Background(), "acme-inc")
		require.NoError(t, err, "the lost answer leaves the record")
		require.Equal(t, sess.registrationID, record.SelfRegistration.ID)
		require.Len(t, k.timers.all(), 1, "the record has a timer")
	})

	records := map[string]refusingCreates{
		"another registration's record": {record: &iam.Tenant{ID: "acme-inc", SelfRegistration: &iam.TenantSelfRegistration{ID: "theirs"}}},
		"a tenant made by an operator":  {record: &iam.Tenant{ID: "acme-inc"}},
		"no record":                     {readErr: iam.NewTenantNotFoundError("acme-inc")},
	}
	for name, tenants := range records {
		t.Run(name, func(t *testing.T) {
			k := newKeptCreation(t)
			tenants.err = errors.New("store down")
			sess := &registrationSession{tenantID: "acme-inc", expiresAt: time.Now().Add(selfRegistrationSessionTTL)}

			err := k.handler.provisionRegistration(context.Background(), tenants, nil, sess, "")

			require.Same(t, tenants.err, err)
			require.Empty(t, k.timers.all())
		})
	}
}

// TestProvisionRegistration_ArmsForARecordItMovesOnFrom: a create that lost an
// answer and then finds its ID retired leaves its record, and the registration
// goes on under the next ID. The record it left has its timer.
// unreadableRecords is the production tenant manager, whose record reads fail
// while fails is above zero.
type unreadableRecords struct {
	*iam.DefaultTenantManager

	fails int
}

func (u *unreadableRecords) TenantRecord(ctx context.Context, id string) (*iam.Tenant, error) {
	if u.fails > 0 {
		u.fails--
		return nil, errors.New("store down")
	}
	return u.DefaultTenantManager.TenantRecord(ctx, id)
}

// registerUnreadable provisions a registration whose create loses an engine
// answer and is then refused with a conflict, so that it leaves its record,
// while the record cannot be read. It returns the registration's recheck.
func (k *keptCreation) registerUnreadable(t *testing.T) (*unreadableRecords, *registrationSession, *fakeTimer) {
	t.Helper()
	tenants := &unreadableRecords{DefaultTenantManager: k.tenants, fails: 1}
	k.sweeper.tenants = tenants
	k.engine.answers = []error{&qrdbsdk.NotLeaderError{ShardID: 1}, qrdbsdk.ErrMigrationInProgress}
	sess := &registrationSession{
		tenantID:   "acme-inc",
		tenantName: "Acme Inc",
		email:      "jane@acme.example",
		expiresAt:  time.Now().Add(selfRegistrationSessionTTL),
	}
	before := len(k.timers.all())
	svc := k.handler.server.service.(*selfRegService)
	err := k.handler.provisionRegistration(context.Background(), tenants, svc.store, sess, "")
	require.True(t, dberrors.Is(err, dberrors.ErrConflict), "err: %v", err)
	record, err := k.storage.GetTenant(context.Background(), "acme-inc")
	require.NoError(t, err, "the lost answer leaves the record")
	require.Equal(t, sess.registrationID, record.SelfRegistration.ID)
	timers := k.timers.all()
	require.Len(t, timers, before+1)
	require.InDelta(t, time.Until(sess.expiresAt), timers[before].wait, float64(time.Minute))
	return tenants, sess, timers[before]
}

// endLease ends the lease of acme-inc's creation. The tenant manager reads the
// real clock, and the lease is over at the expiry.
func (k *keptCreation) endLease(t *testing.T) {
	t.Helper()
	k.rewrite(t, "acme-inc", func(record *iam.Tenant) {
		mark := *record.Provisioning
		mark.LeaseUntil = time.Now().Add(-time.Second)
		record.Provisioning = &mark
	})
}

func (k *keptCreation) requireGone(t *testing.T) {
	t.Helper()
	_, err := k.storage.GetTenant(context.Background(), "acme-inc")
	require.True(t, dberrors.IsNotFound(err), "err: %v", err)
}

// TestRegistrationRecheck_SettlesItsOwnRecord: a record that could be read
// again at the expiry, or only after further failures, is discarded. The
// failures are repeated with a growing wait and leave the tenant's timer alone.
func TestRegistrationRecheck_SettlesItsOwnRecord(t *testing.T) {
	for _, fails := range []int{0, 2} {
		t.Run(fmt.Sprintf("%d failed reads", fails), func(t *testing.T) {
			k := newKeptCreation(t)
			tenants, _, recheck := k.registerUnreadable(t)
			k.endLease(t)
			k.sweeper.arm(context.Background(), "acme-inc", time.Hour)
			other := k.timers.all()[1]
			k.clock.at = afterExpiry()
			tenants.fails = fails

			for attempt := 1; attempt <= fails; attempt++ {
				recheck.fire()
				timers := k.timers.all()
				require.Len(t, timers, 2+attempt)
				recheck = timers[1+attempt]
				require.Equal(t, registrationRetryDelay(attempt), recheck.wait)
				_, err := k.storage.GetTenant(context.Background(), "acme-inc")
				require.NoError(t, err)
			}
			recheck.fire()

			k.requireGone(t)
			require.Len(t, k.timers.all(), 2+fails, "nothing is left to look at")
			require.False(t, other.stopped.Load(), "the tenant's own timer keeps its time")
			k.sweeper.failures.Range(func(key, _ any) bool {
				t.Errorf("failure count left for %v", key)
				return true
			})
		})
	}
}

// TestRegistrationRecheck_RetriesAFailedDiscard: the record is the
// registration's, but its creation still holds it. The discard is retried under
// the tenant's own timer.
func TestRegistrationRecheck_RetriesAFailedDiscard(t *testing.T) {
	k := newKeptCreation(t)
	_, _, recheck := k.registerUnreadable(t)
	k.clock.at = afterExpiry()

	recheck.fire()

	_, err := k.storage.GetTenant(context.Background(), "acme-inc")
	require.NoError(t, err)
	timers := k.timers.all()
	require.Len(t, timers, 2)
	require.Equal(t, registrationRetryDelay(1), timers[1].wait)
	_, armed := k.sweeper.timers.Load("acme-inc")
	require.True(t, armed)
}

// TestRegistrationRecheck_LeavesWhatIsNotItsOwn: a record of another
// registration, an operator's tenant and a missing record end the recheck.
func TestRegistrationRecheck_LeavesWhatIsNotItsOwn(t *testing.T) {
	t.Run("another registration's", func(t *testing.T) {
		k := newKeptCreation(t)
		_, _, recheck := k.registerUnreadable(t)
		k.endLease(t)
		k.rewrite(t, "acme-inc", func(record *iam.Tenant) {
			record.SelfRegistration = &iam.TenantSelfRegistration{ID: "theirs", Expires: afterExpiry().Add(time.Hour)}
		})
		k.sweeper.arm(context.Background(), "acme-inc", time.Hour)
		theirs := k.timers.all()[1]
		k.clock.at = afterExpiry()

		recheck.fire()

		record, err := k.storage.GetTenant(context.Background(), "acme-inc")
		require.NoError(t, err)
		require.Equal(t, "theirs", record.SelfRegistration.ID)
		require.Empty(t, record.SelfRegistration.Holder, "the registration was not claimed")
		require.Len(t, k.timers.all(), 2)
		require.False(t, theirs.stopped.Load(), "the other registration's timer keeps its time")
	})

	t.Run("an operator's tenant", func(t *testing.T) {
		k := newKeptCreation(t)
		_, _, recheck := k.registerUnreadable(t)
		k.rewrite(t, "acme-inc", func(record *iam.Tenant) {
			record.Provisioning = nil
			record.SelfRegistration = nil
		})
		k.clock.at = afterExpiry()

		recheck.fire()

		_, err := k.storage.GetTenant(context.Background(), "acme-inc")
		require.NoError(t, err)
		require.Len(t, k.timers.all(), 1)
	})

	t.Run("none", func(t *testing.T) {
		k := newKeptCreation(t)
		_, _, recheck := k.registerUnreadable(t)
		require.NoError(t, k.storage.DeleteTenant(context.Background(), "acme-inc"))
		k.clock.at = afterExpiry()

		recheck.fire()

		k.requireGone(t)
		require.Len(t, k.timers.all(), 1)
	})
}

// TestRegistrationRecheck_KeepsOnePerRegistration: two registrations of one
// tenant ID each have their own recheck.
func TestRegistrationRecheck_KeepsOnePerRegistration(t *testing.T) {
	k := newKeptCreation(t)
	ctx := context.Background()

	k.sweeper.recheck(ctx, "acme-inc", "first", time.Minute)
	k.sweeper.recheck(ctx, "acme-inc", "second", time.Hour)

	timers := k.timers.all()
	require.Len(t, timers, 2)
	require.False(t, timers[0].stopped.Load())
	require.False(t, timers[1].stopped.Load())
}

// TestRegistrationRecheck_StopCancelsIt: a stopped server has no recheck left,
// and one that fires meanwhile neither reads nor arms.
func TestRegistrationRecheck_StopCancelsIt(t *testing.T) {
	k := newKeptCreation(t)
	tenants, sess, recheck := k.registerUnreadable(t)
	k.clock.at = afterExpiry()
	tenants.fails = 1

	k.sweeper.stop()

	require.True(t, recheck.stopped.Load())
	recheck.fire()
	require.Equal(t, 1, tenants.fails, "the record is not read after the stop")
	k.sweeper.recheck(context.Background(), "acme-inc", sess.registrationID, time.Second)
	require.Len(t, k.timers.all(), 1)
	_, err := k.storage.GetTenant(context.Background(), "acme-inc")
	require.NoError(t, err)
}

func TestProvisionRegistration_ArmsForARecordItMovesOnFrom(t *testing.T) {
	k := newKeptCreation(t)
	k.seeder.lost = false
	k.engine.deleted["acme-inc"] = true
	k.engine.answers = []error{&qrdbsdk.NotLeaderError{ShardID: 1}}

	sess, err := k.register()

	require.NoError(t, err)
	require.Equal(t, "acme-inc-2", sess.tenantID)
	left, err := k.storage.GetTenant(context.Background(), "acme-inc")
	require.NoError(t, err, "the lost answer leaves the record")
	require.NotEqual(t, sess.registrationID, left.SelfRegistration.ID, "each create has its own registration ID")
	require.Len(t, k.timers.all(), 1)

	// The lost create holds the record for a minute, which is over at the
	// expiry. The tenant manager reads the real clock, so the lease ends here.
	left.Provisioning.LeaseUntil = time.Now().Add(-time.Second)
	require.NoError(t, k.storage.DeleteTenant(context.Background(), "acme-inc"))
	require.NoError(t, k.storage.CreateTenant(context.Background(), left))
	k.clock.at = afterExpiry()
	k.timers.all()[0].fire()

	_, err = k.storage.GetTenant(context.Background(), "acme-inc")
	require.True(t, dberrors.IsNotFound(err), "err: %v", err)
	_, err = k.tenants.GetTenant(context.Background(), "acme-inc-2")
	require.NoError(t, err, "the timer discards the record it was armed for only")
}

// TestProvisionRegistration_EndsOnARetiredIDAfterTheLastTry: a registration
// tries ten IDs made from the name and then a random one.
// rewrite changes the stored record of id.
func (k *keptCreation) rewrite(t *testing.T, id string, change func(*iam.Tenant)) {
	t.Helper()
	ctx := context.Background()
	stored, err := k.storage.GetTenant(ctx, id)
	require.NoError(t, err)
	record := *stored
	change(&record)
	require.NoError(t, k.storage.DeleteTenant(ctx, id))
	require.NoError(t, k.storage.CreateTenant(ctx, &record))
}

// TestProvisionRegistration_DiscardsARemovalWithARetiredID: a rollback or a
// deletion may have deleted the engine tenant before it stopped. The users of
// the retired ID cannot be listed, and the record goes at the expiry.
func TestProvisionRegistration_DiscardsARemovalWithARetiredID(t *testing.T) {
	for _, state := range []string{iam.TenantProvisioningRollingBack, iam.TenantProvisioningDeleting} {
		t.Run(state, func(t *testing.T) {
			ctx := context.Background()
			k := newKeptCreation(t)
			_, err := k.register()
			require.True(t, iam.IsLeaderLoss(err), "err: %v", err)
			k.rewrite(t, "acme-inc", func(record *iam.Tenant) {
				mark := *record.Provisioning
				mark.State = state
				record.Provisioning = &mark
			})
			require.NoError(t, k.engine.DeleteTenant(ctx, "acme-inc"))

			k.clock.at = afterExpiry()
			k.timers.all()[0].fire()

			_, err = k.storage.GetTenant(ctx, "acme-inc")
			require.True(t, dberrors.IsNotFound(err), "err: %v", err)
			require.Len(t, k.timers.all(), 1, "nothing is left to retry")
		})
	}
}

// TestProvisionRegistration_LeavesAnOperatorsTenantUnderARetiredID: a finished
// tenant without a registration is not the timer's, whatever its ID was.
func TestProvisionRegistration_LeavesAnOperatorsTenantUnderARetiredID(t *testing.T) {
	ctx := context.Background()
	k := newKeptCreation(t)
	sess, err := k.register()
	require.True(t, iam.IsLeaderLoss(err), "err: %v", err)
	require.NoError(t, k.engine.DeleteTenant(ctx, "acme-inc"))
	k.rewrite(t, "acme-inc", func(record *iam.Tenant) {
		record.Name = "Operator"
		record.Provisioning = nil
		record.SelfRegistration = nil
	})
	require.NoError(t, k.storage.CreateUser(ctx, &iam.User{ID: 99, TenantID: "acme-inc", Username: "op", Email: "op@acme.example"}))

	k.clock.at = afterExpiry()
	k.timers.all()[0].fire()
	svc := k.handler.server.service.(*selfRegService)
	require.NoError(t, discardUnfinishedTenant(ctx, k.tenants, svc.store, unfinishedRegistration{
		tenantID: "acme-inc", registrationID: sess.registrationID,
	}))

	record, err := k.storage.GetTenant(ctx, "acme-inc")
	require.NoError(t, err)
	require.Equal(t, "Operator", record.Name)
	users, err := k.storage.ListUsers(ctx, "acme-inc", iam.ListOptions{})
	require.NoError(t, err)
	require.Len(t, users, 1)
}

// finishedAfterRead is the production tenant manager, which runs then after
// the first read of a tenant record.
type finishedAfterRead struct {
	*iam.DefaultTenantManager

	then func()
}

func (f *finishedAfterRead) TenantRecord(ctx context.Context, id string) (*iam.Tenant, error) {
	record, err := f.DefaultTenantManager.TenantRecord(ctx, id)
	if then := f.then; then != nil {
		f.then = nil
		then()
	}
	return record, err
}

// TestDiscardUnfinishedTenant_KeepsACreationFinishedAfterTheRead: the removal
// loads the record itself, and refuses a tenant that has a user by then.
func TestDiscardUnfinishedTenant_KeepsACreationFinishedAfterTheRead(t *testing.T) {
	ctx := context.Background()
	k := newKeptCreation(t)
	sess, err := k.register()
	require.True(t, iam.IsLeaderLoss(err), "err: %v", err)
	finished := false
	tenants := &finishedAfterRead{DefaultTenantManager: k.tenants, then: func() {
		finished = true
		k.rewrite(t, "acme-inc", func(record *iam.Tenant) { record.Provisioning = nil })
		require.NoError(t, k.storage.CreateUser(ctx, &iam.User{ID: 99, TenantID: "acme-inc", Username: "jane", Email: "jane@acme.example"}))
	}}
	svc := k.handler.server.service.(*selfRegService)

	err = discardUnfinishedTenant(ctx, tenants, svc.store, unfinishedRegistration{
		tenantID: "acme-inc", registrationID: sess.registrationID,
	})

	require.True(t, finished)
	var inUse *SelfRegistrationTenantInUseError
	require.ErrorAs(t, err, &inUse)
	_, err = k.storage.GetTenant(ctx, "acme-inc")
	require.NoError(t, err)
	require.Contains(t, k.engine.live, "acme-inc")
	users, err := k.storage.ListUsers(ctx, "acme-inc", iam.ListOptions{})
	require.NoError(t, err)
	require.Len(t, users, 1)
}

// TestDiscardUnfinishedTenant_ReturnsAFailedUserListing: for a finished tenant
// a listing that fails never reads as a tenant without users.
func TestDiscardUnfinishedTenant_ReturnsAFailedUserListing(t *testing.T) {
	ctx := context.Background()
	k := newKeptCreation(t)
	k.seeder.lost = false
	sess, err := k.register()
	require.NoError(t, err)
	k.engine.deleted["acme-inc"] = true
	svc := k.handler.server.service.(*selfRegService)

	err = discardUnfinishedTenant(ctx, k.tenants, svc.store, unfinishedRegistration{
		tenantID: "acme-inc", registrationID: sess.registrationID,
	})

	require.ErrorIs(t, err, iam.ErrTenantNotFound)
	_, err = k.storage.GetTenant(ctx, "acme-inc")
	require.NoError(t, err)
	require.Contains(t, k.engine.live, "acme-inc")
}

func TestProvisionRegistration_EndsOnARetiredIDAfterTheLastTry(t *testing.T) {
	retired := func(n int) []error {
		answers := make([]error, n)
		for i := range answers {
			answers[i] = &qrdbsdk.TenantDeletedError{TenantID: "acme-inc"}
		}
		return answers
	}

	t.Run("the random ID is free", func(t *testing.T) {
		k := newKeptCreation(t)
		k.seeder.lost = false
		k.engine.answers = retired(10)

		sess, err := k.register()

		require.NoError(t, err)
		require.Len(t, k.engine.creates, 11)
		require.Equal(t, "acme-inc-10", k.engine.creates[9])
		require.NoError(t, uuid.Validate(sess.tenantID), "tenant ID: %s", sess.tenantID)
		require.Equal(t, sess.tenantID, k.engine.creates[10])
	})

	t.Run("every ID is retired", func(t *testing.T) {
		k := newKeptCreation(t)
		k.engine.answers = retired(12)

		_, err := k.register()

		var deleted *qrdbsdk.TenantDeletedError
		require.ErrorAs(t, err, &deleted)
		require.Len(t, k.engine.creates, 11)
		require.Empty(t, tenantIDs(t, k.handler))
		require.Empty(t, k.timers.all(), "the refused creates left no record")
	})
}

// TestProvisionRegistration_RefusesATakenEmailInTheNextID: an account that the
// next ID already holds for the email is refused before a tenant is made there.
func TestProvisionRegistration_RefusesATakenEmailInTheNextID(t *testing.T) {
	k := newKeptCreation(t)
	k.seeder.lost = false
	k.engine.deleted["acme-inc"] = true
	require.NoError(t, k.storage.CreateUser(context.Background(), &iam.User{
		ID: 99, TenantID: "acme-inc-2", Username: "jane", Email: "jane@acme.example",
	}))

	_, err := k.register()

	require.ErrorIs(t, err, iam.ErrEmailAlreadyExists)
	require.Equal(t, []string{"acme-inc"}, k.engine.creates)
	require.Empty(t, tenantIDs(t, k.handler))
}

// productionTenants serves the handler with the production tenant manager.
type productionTenants struct {
	*selfRegService

	tenants *iam.DefaultTenantManager
}

func (s productionTenants) GetTenantManager(context.Context) (iam.TenantManager, error) {
	return s.tenants, nil
}

// TestRegisterSelf_ANameWithARetiredIDRegisters: the ID made from the name was
// used and deleted, and the next one is taken. The registration gets the one
// after, and its ceremony and its finish work on that tenant.
func TestRegisterSelf_ANameWithARetiredIDRegisters(t *testing.T) {
	ctx := context.Background()
	k := newKeptCreation(t)
	k.seeder.lost = false
	k.engine.deleted["acme-inc"] = true
	require.NoError(t, k.storage.CreateTenant(ctx, &iam.Tenant{ID: "acme-inc-2", Name: "Another Acme"}))
	svc := k.handler.server.service.(*selfRegService)
	newXKMSCeremony(svc, false)
	k.handler.server.service = productionTenants{selfRegService: svc, tenants: k.tenants}

	sessionID := selfRegBegin(t, k.handler, "Acme Inc", "jane@acme.example")
	value, ok := globalRegSessionStore.sessions.Load(sessionID)
	require.True(t, ok)
	require.Equal(t, "acme-inc-3", value.(*registrationSession).tenantID)
	w := selfRegFinish(t, k.handler, sessionID)

	require.Equal(t, http.StatusOK, w.Code, "finish body: %s", w.Body.String())
	users := usersIn(t, k.handler, "acme-inc-3")
	require.Len(t, users, 1)
	require.Equal(t, "jane@acme.example", users[0].Email)
	require.Equal(t, iam.LifecycleActive, users[0].Lifecycle)
	require.ElementsMatch(t, []string{"acme-inc-2", "acme-inc-3"}, tenantIDs(t, k.handler))
}

func TestProvisionRegistration_ReturnsTheErrorWithoutASweeper(t *testing.T) {
	k := newKeptCreation(t)
	k.handler.server.registrationSweeper = nil

	_, err := k.register()

	require.True(t, iam.IsLeaderLoss(err), "err: %v", err)
	require.Empty(t, k.timers.all())
}
