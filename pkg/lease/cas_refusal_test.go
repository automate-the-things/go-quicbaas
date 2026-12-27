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

package lease

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

// TestManager_RefusesAStoreWithoutCompareAndSwap proves a store that cannot
// arbitrate a compare-and-swap is refused: no grant is issued on it, and a
// lease already on it is neither renewed nor revoked through an unguarded
// write.
func TestManager_RefusesAStoreWithoutCompareAndSwap(t *testing.T) {
	ctx := context.Background()
	inner := kvstore.NewMemory()
	capable := newTestManagerOn(t, inner, 0)
	existing, err := capable.CreateLease(ctx, "existing", time.Hour, nil)
	require.NoError(t, err)

	// NewManager refuses such a store; a manager whose store loses the
	// capability after construction must still refuse every write.
	mgr := newTestManagerOn(t, inner, 0)
	mgr.store = &noCASKV{KVStore: inner}

	_, err = mgr.CreateLease(ctx, "refused", time.Hour, nil)
	require.ErrorContains(t, err, "no compare-and-swap")
	leases, err := capable.ListLeases(ctx, "")
	require.NoError(t, err)
	assert.Len(t, leases, 1, "a refused grant writes nothing")

	_, err = mgr.RenewLease(ctx, existing.LeaseID, time.Hour)
	require.ErrorContains(t, err, "no compare-and-swap")
	require.ErrorContains(t, mgr.RevokeLease(ctx, existing.LeaseID), "no compare-and-swap")

	stored, err := capable.GetLease(ctx, existing.LeaseID)
	require.NoError(t, err)
	assert.Equal(t, existing.ExpiresAt.UnixNano(), stored.ExpiresAt.UnixNano(), "the refused renew wrote nothing")
	assert.Equal(t, 0, stored.RenewCount)
	assert.Nil(t, stored.RevokedAt, "the refused revoke wrote nothing")
}

// TestClaimExpiry_EdgeCases proves the reaper claims nothing it already
// holds, nothing that is gone, and fails on a store read error.
func TestClaimExpiry_EdgeCases(t *testing.T) {
	ctx := context.Background()
	store := newFaultKV()
	mgr := newTestManagerOn(t, store, 0)
	lapsed := storeLapsedLease(t, mgr, "lease_claim")

	claimed, err := mgr.claimExpiry(ctx, "test", lapsed)
	require.NoError(t, err)
	require.True(t, claimed)
	again, err := mgr.claimExpiry(ctx, "test", lapsed)
	require.NoError(t, err)
	assert.False(t, again, "a claim this reaper holds is not taken twice")
	mgr.releaseExpiryClaim(lapsed.LeaseID)

	gone, err := mgr.claimExpiry(ctx, "test", &Lease{LeaseID: "lease_gone"})
	require.NoError(t, err)
	assert.False(t, gone, "a lease that is gone is not claimed")

	store.getErr = errors.New("store down")
	_, err = mgr.claimExpiry(ctx, "test", &Lease{LeaseID: "lease_other"})
	require.ErrorIs(t, err, store.getErr)
}

// TestUnclaimAndRevokeClaimed_EdgeCases proves that without a claim, or once
// the lease is gone, neither unclaim nor revoke writes anything, that a read
// error is returned, and that a failed swap is an error, not a revocation.
func TestUnclaimAndRevokeClaimed_EdgeCases(t *testing.T) {
	ctx := context.Background()
	store := newFaultKV()
	mgr := newTestManagerOn(t, store, 0)

	require.NoError(t, mgr.unclaimExpiry(ctx, "test", "lease_unclaimed"))
	revoked, err := mgr.revokeClaimed(ctx, "test", "lease_unclaimed")
	require.NoError(t, err)
	assert.False(t, revoked)

	// A claim whose lease is then removed.
	gone := storeLapsedLease(t, mgr, "lease_removed")
	claimed, err := mgr.claimExpiry(ctx, "test", gone)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, mgr.purgeLease(ctx, "test", gone.LeaseID))
	require.NoError(t, mgr.unclaimExpiry(ctx, "test", gone.LeaseID))
	revoked, err = mgr.revokeClaimed(ctx, "test", gone.LeaseID)
	require.NoError(t, err)
	assert.False(t, revoked, "a removed lease is not revoked")
	mgr.releaseExpiryClaim(gone.LeaseID)

	// A claim whose store read then fails.
	lapsed := storeLapsedLease(t, mgr, "lease_readfail")
	claimed, err = mgr.claimExpiry(ctx, "test", lapsed)
	require.NoError(t, err)
	require.True(t, claimed)
	store.getErr = errors.New("store down")
	require.ErrorIs(t, mgr.unclaimExpiry(ctx, "test", lapsed.LeaseID), store.getErr)
	_, err = mgr.revokeClaimed(ctx, "test", lapsed.LeaseID)
	require.ErrorIs(t, err, store.getErr)
	store.getErr = nil

	// A claim whose revoking swap fails.
	store.casErr = errors.New("swap refused")
	revoked, err = mgr.revokeClaimed(ctx, "test", lapsed.LeaseID)
	require.ErrorIs(t, err, store.casErr)
	assert.False(t, revoked)
	store.casErr = nil
	mgr.releaseExpiryClaim(lapsed.LeaseID)

	stored, err := mgr.GetLease(ctx, lapsed.LeaseID)
	require.NoError(t, err)
	assert.Nil(t, stored.RevokedAt, "a failed swap revokes nothing")
}
