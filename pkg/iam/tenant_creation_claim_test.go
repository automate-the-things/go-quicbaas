package iam

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// creationClaimClock is a clock the tests move by hand, shared by every node
// in a test so a lease can expire without waiting for it.
type creationClaimClock struct {
	mu  sync.Mutex
	now time.Time
}

func newCreationClaimClock() *creationClaimClock {
	return &creationClaimClock{now: time.Now().UTC()}
}

func (c *creationClaimClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *creationClaimClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// newTestCreationClaims builds one node's claims over a store resolver the
// nodes of a test share.
func newTestCreationClaims(t *testing.T, resolver qrdbsdk.TenantStoreResolver, clock *creationClaimClock) *TenantCreationClaims {
	t.Helper()
	claims, err := NewTenantCreationClaims(resolver)
	if err != nil {
		t.Fatalf("NewTenantCreationClaims: %v", err)
	}
	if clock != nil {
		claims.now = clock.Now
	}
	return claims
}

func newCreationClaimStores() *memoryPromptStores {
	return &memoryPromptStores{stores: map[string]qrdbsdk.KVStore{}}
}

func TestTenantCreationClaims_NilResolver(t *testing.T) {
	claims, err := NewTenantCreationClaims(nil)
	var cfg *TenantCreationClaimConfigError
	if !errors.As(err, &cfg) || claims != nil {
		t.Fatalf("NewTenantCreationClaims(nil) = %v, %v; want a config error", claims, err)
	}
}

func TestTenantCreationClaim_LiveClaimRefusesASecondHolder(t *testing.T) {
	ctx := context.Background()
	stores := newCreationClaimStores()
	clock := newCreationClaimClock()
	a := newTestCreationClaims(t, stores, clock)
	b := newTestCreationClaims(t, stores, clock)

	held, err := a.Claim(ctx, "burnin")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	var busy *TenantCreationInProgressError
	if _, err := b.Claim(ctx, "burnin"); !errors.As(err, &busy) {
		t.Errorf("second Claim = %v, want in progress", err)
	}
	if _, err := b.TakeOver(ctx, "burnin"); !errors.As(err, &busy) {
		t.Errorf("TakeOver of a live claim = %v, want in progress", err)
	}
	if err := held.Held(ctx); err != nil {
		t.Errorf("Held by its holder = %v, want nil", err)
	}
	if _, err := b.Claim(ctx, "other"); err != nil {
		t.Errorf("Claim of another tenant = %v: claims are per tenant", err)
	}
}

func TestTenantCreationClaim_ExpiredClaimIsTakenOverOnce(t *testing.T) {
	ctx := context.Background()
	stores := newCreationClaimStores()
	clock := newCreationClaimClock()
	a := newTestCreationClaims(t, stores, clock)
	b := newTestCreationClaims(t, stores, clock)
	c := newTestCreationClaims(t, stores, clock)

	first, err := a.Claim(ctx, "burnin")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	clock.Advance(tenantCreationClaimLease + time.Second)

	second, err := b.TakeOver(ctx, "burnin")
	if err != nil {
		t.Fatalf("TakeOver of an expired claim: %v", err)
	}
	var busy *TenantCreationInProgressError
	if _, err := c.TakeOver(ctx, "burnin"); !errors.As(err, &busy) {
		t.Errorf("third TakeOver = %v, want in progress: the new claim is live", err)
	}

	var lost *TenantCreationClaimLostError
	if err := first.Held(ctx); !errors.As(err, &lost) {
		t.Errorf("Held by the superseded holder = %v, want claim lost", err)
	}
	if err := first.Release(ctx); !errors.As(err, &lost) {
		t.Errorf("Release by the superseded holder = %v, want claim lost", err)
	}
	if err := second.Held(ctx); err != nil {
		t.Errorf("Held by the new holder after the old one released = %v: its claim was removed", err)
	}
}

func TestTenantCreationClaim_ExpiredClaimIsClaimedByANewCreation(t *testing.T) {
	ctx := context.Background()
	stores := newCreationClaimStores()
	clock := newCreationClaimClock()
	a := newTestCreationClaims(t, stores, clock)
	b := newTestCreationClaims(t, stores, clock)

	if _, err := a.Claim(ctx, "burnin"); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	clock.Advance(tenantCreationClaimLease + time.Second)
	if _, err := b.Claim(ctx, "burnin"); err != nil {
		t.Errorf("Claim over a dead holder's expired claim = %v, want it taken", err)
	}
}

// A holder stops writing before any other node can judge its claim expired:
// its own deadline falls the clock-skew margin short of the lease.
func TestTenantCreationClaim_HeldEndsAtTheLocalDeadline(t *testing.T) {
	ctx := context.Background()
	stores := newCreationClaimStores()
	clock := newCreationClaimClock()
	a := newTestCreationClaims(t, stores, clock)
	b := newTestCreationClaims(t, stores, clock)

	held, err := a.Claim(ctx, "burnin")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	clock.Advance(tenantCreationWorkTimeout + tenantCreationCleanupTimeout + time.Second)

	var lost *TenantCreationClaimLostError
	if err := held.Held(ctx); !errors.As(err, &lost) {
		t.Errorf("Held past the local deadline = %v, want claim lost", err)
	}
	var busy *TenantCreationInProgressError
	if _, err := b.TakeOver(ctx, "burnin"); !errors.As(err, &busy) {
		t.Errorf("TakeOver inside the skew margin = %v, want in progress", err)
	}
}

func TestTenantCreationClaim_ReleaseFreesTheTenant(t *testing.T) {
	ctx := context.Background()
	stores := newCreationClaimStores()
	a := newTestCreationClaims(t, stores, nil)
	b := newTestCreationClaims(t, stores, nil)

	held, err := a.Claim(ctx, "burnin")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if err := held.Release(ctx); err != nil {
		t.Fatalf("Release: %v", err)
	}
	var lost *TenantCreationClaimLostError
	if err := held.Held(ctx); !errors.As(err, &lost) {
		t.Errorf("Held after Release = %v, want claim lost", err)
	}
	if _, err := b.TakeOver(ctx, "burnin"); err != nil {
		t.Errorf("TakeOver after Release = %v, want the claim free", err)
	}
}
