//go:build rest

package rest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// A finisher whose lease lapsed and was taken over by a cleanup holds a
// stale fence: its finish writes nothing, and nothing it does on the way
// out (discarding under that fence, or claiming the registration back for
// its own discard) removes the account or the tenant. The cleanup that
// took the lease still completes the discard under its own fence.
func TestRegistrationFence_StaleFinisherAfterTakeoverNeitherFinishesNorDeletes(t *testing.T) {
	ctx := context.Background()
	handler := setupSelfRegHandler(t, brokerSelfRegConfig())
	svc := handler.server.service.(*selfRegService)
	newXKMSCeremony(svc, true)
	selfRegBegin(t, handler, "Acme Inc", "jane@acme.example")
	users := usersIn(t, handler, claimRaceTenant)
	require.Len(t, users, 1)

	// The finisher's claim was taken long enough ago that its lease lapsed...
	stale := claimFor(t, svc, iam.SelfRegistrationFinishing, "finish-A", time.Now().Add(-2*registrationClaimLease))
	// ...and a cleanup on another node took the registration over.
	live := claimFor(t, svc, iam.SelfRegistrationDiscarding, "cleanup-B", time.Time{})

	// The stale finisher's finish is refused as lost and writes nothing.
	sess := &registrationSession{tenantID: claimRaceTenant, userID: users[0].ID, claimHolder: "finish-A", claimFence: stale}
	err := finishRegistration(ctx, svc.tenants, sess)
	require.True(t, registrationClaimLost(err), "stale finish must be lost, got %v", err)

	// Its discard under the stale fence removes no tenant.
	err = discardRegistrationRecord(ctx, svc.tenants, claimRaceTenant, stale)
	require.True(t, registrationClaimLost(err), "stale discard must be lost, got %v", err)
	assert.Equal(t, []string{claimRaceTenant}, tenantIDs(t, handler), "the stale finisher deletes no tenant")

	// Claiming the registration back for its own discard is refused while
	// the cleanup's lease is live, so it removes nothing either.
	err = discardUnfinishedTenant(ctx, svc.tenants, svc.store, unfinishedRegistration{tenantID: claimRaceTenant, holder: "finish-A"})
	var held *SelfRegistrationClaimHeldError
	require.True(t, errors.As(err, &held), "the stale finisher's cleanup must see the registration held, got %v", err)
	assert.Equal(t, []string{claimRaceTenant}, tenantIDs(t, handler), "the stale finisher deletes no tenant")
	kept := usersIn(t, handler, claimRaceTenant)
	require.Len(t, kept, 1, "the stale finisher deletes no account")
	assert.Equal(t, iam.LifecyclePending, kept[0].Lifecycle, "the stale finisher activates nothing")

	// The cleanup that holds the live claim completes the discard.
	require.NoError(t, removeRegistration(ctx, svc.tenants, svc.store, &registrationSession{tenantID: claimRaceTenant, userID: kept[0].ID}, live))
	assert.Empty(t, tenantIDs(t, handler), "the live cleanup removes the tenant")
	assert.Empty(t, usersIn(t, handler, claimRaceTenant), "the live cleanup removes the account")
}

func TestRegistrationFence_LostDiscardClaimDeletesNoAccount(t *testing.T) {
	ctx := context.Background()
	handler := setupSelfRegHandler(t, brokerSelfRegConfig())
	svc := handler.server.service.(*selfRegService)
	newXKMSCeremony(svc, true)
	selfRegBegin(t, handler, "Acme Inc", "jane@acme.example")
	users := usersIn(t, handler, claimRaceTenant)
	require.Len(t, users, 1)

	// cleanup-A's discarding claim lapsed and cleanup-B took it over.
	stale := claimFor(t, svc, iam.SelfRegistrationDiscarding, "cleanup-A", time.Now().Add(-2*registrationClaimLease))
	claimFor(t, svc, iam.SelfRegistrationDiscarding, "cleanup-B", time.Time{})

	// cleanup-A's removal is refused as lost before it deletes anything.
	err := removeRegistration(ctx, svc.tenants, svc.store, &registrationSession{tenantID: claimRaceTenant, userID: users[0].ID}, stale)
	require.True(t, registrationClaimLost(err), "stale cleanup must be lost, got %v", err)

	kept := usersIn(t, handler, claimRaceTenant)
	require.Len(t, kept, 1, "a cleanup whose claim was taken over deletes no account")
	assert.Equal(t, iam.LifecyclePending, kept[0].Lifecycle)
	assert.Equal(t, []string{claimRaceTenant}, tenantIDs(t, handler), "a cleanup whose claim was taken over deletes no tenant")
}
