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
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// ConditionalAppStorage changes an application only while the stored record
// is still the one the caller means. The store decides, so a writer on
// another replica cannot be overwritten.
type ConditionalAppStorage interface {
	// ReplaceAppIf stores next over (tenantID, clientID) while owned accepts
	// the stored record. It reports false when there is none or it is refused.
	ReplaceAppIf(ctx context.Context, tenantID, clientID string, owned func(*Application) bool, next *Application) (bool, error)
	// DeleteAppIf removes (tenantID, clientID) under the same condition.
	DeleteAppIf(ctx context.Context, tenantID, clientID string, owned func(*Application) bool) (bool, error)
}

// FleetEnrolmentClaimer grants one enrolment at a time per node, across every
// replica that shares the store.
type FleetEnrolmentClaimer interface {
	ClaimFleetEnrolment(ctx context.Context, tenantID, nodeName string, ttl time.Duration) (*FleetEnrolmentClaim, error)
}

// FleetEnrolmentClaimedError reports that another enrolment of the node holds
// its claim. Match it with errors.Is(err, ErrFleetEnrolmentClaimed): the
// sentinel is matched by identity, never by an error code another error
// could share.
type FleetEnrolmentClaimedError struct{}

// Error implements the error interface.
func (e *FleetEnrolmentClaimedError) Error() string {
	return "another enrolment of the fleet node holds its claim"
}

// Is matches ErrFleetEnrolmentClaimed.
func (e *FleetEnrolmentClaimedError) Is(target error) bool { return target == ErrFleetEnrolmentClaimed }

// FleetEnrolmentClaimLostError reports that the claim is no longer this
// holder's: it expired and another enrolment took it, or it was removed.
// Match it with errors.Is(err, ErrFleetEnrolmentClaimLost).
type FleetEnrolmentClaimLostError struct{}

// Error implements the error interface.
func (e *FleetEnrolmentClaimLostError) Error() string {
	return "the fleet enrolment claim is no longer this holder's"
}

// Is matches ErrFleetEnrolmentClaimLost.
func (e *FleetEnrolmentClaimLostError) Is(target error) bool {
	return target == ErrFleetEnrolmentClaimLost
}

var (
	// ErrFleetEnrolmentClaimed is returned when another enrolment holds the
	// claim of the node.
	ErrFleetEnrolmentClaimed error = &FleetEnrolmentClaimedError{}

	// ErrFleetEnrolmentClaimLost is returned when the claim is no longer this
	// holder's.
	ErrFleetEnrolmentClaimLost error = &FleetEnrolmentClaimLostError{}
)

// fleetEnrolmentClaimSkew is the clock skew allowed between replicas: a claim
// is taken over only once this long has passed after its expiry.
const fleetEnrolmentClaimSkew = 10 * time.Second

// fleetEnrolmentClaimCleanupTimeout bounds the conditional removal of a claim
// value whose create or swap reported an error but may have landed.
const fleetEnrolmentClaimCleanupTimeout = 5 * time.Second

// fleetClaimStore is the guarded key-value access a claim needs. get reports a
// missing key as not found; create, swap and remove report whether they
// changed the key.
type fleetClaimStore interface {
	get(ctx context.Context, key string) ([]byte, error)
	create(ctx context.Context, key string, value []byte) (bool, error)
	swap(ctx context.Context, key string, expected, next []byte) (bool, error)
	remove(ctx context.Context, key string, expected []byte) (bool, error)
}

// fleetClaimRecord is the stored form of a claim.
type fleetClaimRecord struct {
	Holder    string    `json:"holder"`
	ExpiresAt time.Time `json:"expires_at"`
}

// FleetEnrolmentClaim is one enrolment's hold on a fleet node. It expires on
// its own, so a replica that stops never blocks the node for longer than the
// time it was given.
type FleetEnrolmentClaim struct {
	store  fleetClaimStore
	key    string
	holder string
	now    func() time.Time

	mu    sync.Mutex
	value []byte
}

// fleetEnrolmentClaimKey is the key of (tenantID, nodeName)'s claim.
func fleetEnrolmentClaimKey(tenantID, nodeName string) string {
	return KeyPrefixIAM + "fleet-enrolment:" + tenantID + ":" + nodeName
}

func encodeFleetClaim(holder string, expiresAt time.Time) ([]byte, error) {
	return json.Marshal(fleetClaimRecord{Holder: holder, ExpiresAt: expiresAt.UTC()})
}

// acquireFleetEnrolmentClaim takes key for ttl. A claim already there is
// taken over only once it has expired by more than the skew allowance, and
// only by swapping the exact value read, so of two takers one wins.
func acquireFleetEnrolmentClaim(ctx context.Context, store fleetClaimStore, key string, ttl time.Duration, now func() time.Time) (*FleetEnrolmentClaim, error) {
	const op = "iam.fleet_enrolment.claim"
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	holder := hex.EncodeToString(id[:])
	next, err := encodeFleetClaim(holder, now().Add(ttl))
	if err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	claimed := func() (*FleetEnrolmentClaim, error) {
		return &FleetEnrolmentClaim{store: store, key: key, holder: holder, now: now, value: next}, nil
	}
	refused := &dberrors.QBError{Code: dberrors.ErrConflict, Op: op, Err: ErrFleetEnrolmentClaimed}

	// The record can vanish between a refused create and the read that
	// follows it; the create is then tried once more.
	for attempt := 0; attempt < 2; attempt++ {
		created, err := store.create(ctx, key, next)
		if err != nil {
			removeUnclearFleetClaim(ctx, store, key, next)
			return nil, err
		}
		if created {
			return claimed()
		}
		current, err := store.get(ctx, key)
		if err != nil {
			if dberrors.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		var held fleetClaimRecord
		if err := json.Unmarshal(current, &held); err != nil {
			// A record this code cannot read is never taken over: its
			// holder may be a writer that reads it.
			return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
		}
		if !now().After(held.ExpiresAt.Add(fleetEnrolmentClaimSkew)) {
			return nil, refused
		}
		swapped, err := store.swap(ctx, key, current, next)
		if err != nil {
			removeUnclearFleetClaim(ctx, store, key, next)
			return nil, err
		}
		if !swapped {
			return nil, refused
		}
		return claimed()
	}
	return nil, refused
}

// removeUnclearFleetClaim removes value from key, best effort, after a write
// of it reported an error: the write may have landed, and a claim nobody
// holds would block the node until it expires.
func removeUnclearFleetClaim(ctx context.Context, store fleetClaimStore, key string, value []byte) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fleetEnrolmentClaimCleanupTimeout)
	defer cancel()
	_, _ = store.remove(cleanupCtx, key, value)
}

// Renew extends the claim to ttl from now. It returns
// ErrFleetEnrolmentClaimLost when the claim is no longer this holder's.
func (c *FleetEnrolmentClaim) Renew(ctx context.Context, ttl time.Duration) error {
	const op = "iam.fleet_enrolment.renew"
	c.mu.Lock()
	defer c.mu.Unlock()
	next, err := encodeFleetClaim(c.holder, c.now().Add(ttl))
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	swapped, err := c.store.swap(ctx, c.key, c.value, next)
	if err != nil {
		// The swap may have landed before its answer was lost.
		if current, getErr := c.store.get(ctx, c.key); getErr == nil && bytes.Equal(current, next) {
			c.value = next
			return nil
		}
		return err
	}
	if !swapped {
		return &dberrors.QBError{Code: dberrors.ErrConflict, Op: op, Err: ErrFleetEnrolmentClaimLost}
	}
	c.value = next
	return nil
}

// Release removes the claim while it is still this holder's. A claim already
// gone, or taken over by another enrolment, is left as it is.
func (c *FleetEnrolmentClaim) Release(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.store.remove(ctx, c.key, c.value)
	return err
}

// backendFleetClaimStore is the claim store over a BackendStorage's guarded
// verbs, in the tenant's own store.
type backendFleetClaimStore struct {
	s        *BackendStorage
	tenantID string
}

func (b backendFleetClaimStore) get(ctx context.Context, key string) ([]byte, error) {
	return b.s.get(appTenantContext(ctx, b.tenantID), key)
}

func (b backendFleetClaimStore) create(ctx context.Context, key string, value []byte) (bool, error) {
	return b.s.creator.PutIfAbsent(appTenantContext(ctx, b.tenantID), key, value)
}

func (b backendFleetClaimStore) swap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return b.s.swapper.CompareAndSwap(appTenantContext(ctx, b.tenantID), key, expected, next)
}

func (b backendFleetClaimStore) remove(ctx context.Context, key string, expected []byte) (bool, error) {
	return b.s.deleter.CompareAndDelete(appTenantContext(ctx, b.tenantID), key, expected)
}

// memoryFleetClaimStore is the claim store of a MemoryStorage.
type memoryFleetClaimStore struct {
	mu     sync.Mutex
	claims map[string][]byte
}

func (m *memoryFleetClaimStore) get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.claims[key]
	if !ok {
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "iam.fleet_enrolment.get"}
	}
	return bytes.Clone(v), nil
}

func (m *memoryFleetClaimStore) create(_ context.Context, key string, value []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.claims == nil {
		m.claims = make(map[string][]byte)
	}
	if _, ok := m.claims[key]; ok {
		return false, nil
	}
	m.claims[key] = bytes.Clone(value)
	return true, nil
}

func (m *memoryFleetClaimStore) swap(_ context.Context, key string, expected, next []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.claims[key]
	if !ok || !bytes.Equal(v, expected) {
		return false, nil
	}
	m.claims[key] = bytes.Clone(next)
	return true, nil
}

func (m *memoryFleetClaimStore) remove(_ context.Context, key string, expected []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.claims[key]
	if !ok || !bytes.Equal(v, expected) {
		return false, nil
	}
	delete(m.claims, key)
	return true, nil
}
