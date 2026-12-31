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
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"slices"
	"strconv"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// The first-owner claim is the one hold a tenant's first-owner transition
// takes: a first-owner invite, a tenant provisioning, and the activation of
// an administrator (PIV or WebAuthn) each take it before they act, so on any
// node at most one of them is under way for a tenant at a time. It is a
// leased record in the system catalog, decided by the store's conditional
// create, swap and delete, and it expires on its own, so a node that stops
// never leaves a tenant without a way to get an owner.

// TenantOwnerClaimer takes and resumes a tenant's first-owner claim. A store
// that cannot decide the claim atomically does not implement it.
type TenantOwnerClaimer interface {
	// ClaimTenantOwner takes tenantID's claim for holder until ttl from now.
	// A claim another holder has not let expire refuses with
	// ErrTenantOwnerClaimed; a claim holder already has is extended.
	ClaimTenantOwner(ctx context.Context, tenantID, holder string, ttl time.Duration) (*TenantOwnerClaim, error)

	// ResumeTenantOwnerClaim returns the live claim holder has on tenantID,
	// ErrTenantOwnerClaimed when another holder has a live claim, and a not
	// found error when no live claim is held.
	ResumeTenantOwnerClaim(ctx context.Context, tenantID, holder string) (*TenantOwnerClaim, error)
}

// TenantOwnerClaimedError reports that another first-owner transition holds
// the tenant's claim. Match it with errors.Is(err, ErrTenantOwnerClaimed).
type TenantOwnerClaimedError struct{}

// Error implements the error interface.
func (e *TenantOwnerClaimedError) Error() string {
	return "another first-owner transition of the tenant is under way"
}

// Is matches ErrTenantOwnerClaimed.
func (e *TenantOwnerClaimedError) Is(target error) bool { return target == ErrTenantOwnerClaimed }

// ErrTenantOwnerClaimed is returned when another holder has the tenant's
// first-owner claim.
var ErrTenantOwnerClaimed error = &TenantOwnerClaimedError{}

// TenantOwnerClaimUnsupportedError reports a tenant store that cannot decide
// the first-owner claim atomically. The transition is refused, never run
// without the claim.
type TenantOwnerClaimUnsupportedError struct{}

// Error implements the error interface.
func (e *TenantOwnerClaimUnsupportedError) Error() string {
	return "the tenant store cannot take a first-owner claim atomically"
}

const (
	// tenantOwnerClaimOp names the claim operations in errors.
	tenantOwnerClaimOp = "iam.tenant_owner.claim"

	// TenantOwnerTransitionTTL is how long a provisioning or an activation
	// holds the claim: long enough for the transition, short enough that a
	// node that stops releases the tenant soon.
	TenantOwnerTransitionTTL = 10 * time.Minute
)

// tenantOwnerClaimKey is the key of tenantID's first-owner claim.
func tenantOwnerClaimKey(tenantID string) string {
	return KeyPrefixIAM + "tenant-owner:" + tenantID
}

// TenantOwnerInviteHolder is the holder name of the first-owner invite of
// userID: the claim an invite hands to its invitee, which that invitee's
// activation resumes.
func TenantOwnerInviteHolder(userID uint64) string {
	return "user:" + strconv.FormatUint(userID, 10)
}

// NewTenantOwnerHolder returns a holder name no other transition uses.
func NewTenantOwnerHolder(kind string) (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", &dberrors.QBError{Code: dberrors.ErrInternal, Op: tenantOwnerClaimOp, Err: err}
	}
	return kind + ":" + hex.EncodeToString(id[:]), nil
}

// TenantOwnerClaim is one transition's hold on a tenant's first-owner claim.
type TenantOwnerClaim struct {
	*FleetEnrolmentClaim
	// resumed holds the stored value the claim had when it was resumed, so a
	// failed activation can give the invitee its claim back.
	resumed []byte
}

// HandOver passes the claim to holder until expiresAt, in one swap: the
// first-owner invite hands its claim to the invitee it created, so no other
// transition can take the tenant in between. It returns
// ErrFleetEnrolmentClaimLost when the claim is no longer this holder's.
func (c *TenantOwnerClaim) HandOver(ctx context.Context, holder string, expiresAt time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	next, err := encodeFleetClaim(holder, expiresAt)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: tenantOwnerClaimOp, Err: err}
	}
	swapped, err := c.store.swap(ctx, c.key, c.value, next)
	if err != nil {
		return err
	}
	if !swapped {
		return &dberrors.QBError{Code: dberrors.ErrConflict, Op: tenantOwnerClaimOp, Err: ErrFleetEnrolmentClaimLost}
	}
	c.holder, c.value = holder, next
	return nil
}

// GiveBack ends a resumed claim's transition without the transition taking
// effect: the invitee's claim is restored as it was resumed, so its invite
// stays the tenant's one first-owner invite. A claim that was not resumed is
// released.
func (c *TenantOwnerClaim) GiveBack(ctx context.Context) error {
	if c.resumed == nil {
		return c.Release(ctx)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.store.swap(ctx, c.key, c.value, c.resumed); err != nil {
		return err
	}
	c.value = c.resumed
	return nil
}

// claimTenantOwner takes key for holder until ttl from now: a missing claim
// is created, and one that expired more than the skew allowance ago, or that
// holder already has, is swapped by its exact stored value, so of two takers
// one wins.
func claimTenantOwner(ctx context.Context, store fleetClaimStore, key, holder string, ttl time.Duration, now func() time.Time) (*TenantOwnerClaim, error) {
	next, err := encodeFleetClaim(holder, now().Add(ttl))
	if err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: tenantOwnerClaimOp, Err: err}
	}
	claimed := func() (*TenantOwnerClaim, error) {
		return &TenantOwnerClaim{FleetEnrolmentClaim: &FleetEnrolmentClaim{
			store: store, key: key, holder: holder, now: now, value: next}}, nil
	}
	refused := &dberrors.QBError{Code: dberrors.ErrConflict, Op: tenantOwnerClaimOp, Err: ErrTenantOwnerClaimed}
	for attempt := 0; attempt < 2; attempt++ {
		created, err := store.create(ctx, key, next)
		if err != nil {
			removeUnclearFleetClaim(ctx, store, key, next)
			return nil, err
		}
		if created {
			return claimed()
		}
		current, held, err := readTenantOwnerClaim(ctx, store, key)
		if err != nil {
			if dberrors.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		if held.Holder != holder && !now().After(held.ExpiresAt.Add(fleetEnrolmentClaimSkew)) {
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

// resumeTenantOwnerClaim takes over the live claim holder has on key,
// extending it to TenantOwnerTransitionTTL from now. A claim that has expired
// is not live, even for its own holder.
func resumeTenantOwnerClaim(ctx context.Context, store fleetClaimStore, key, holder string, now func() time.Time) (*TenantOwnerClaim, error) {
	current, held, err := readTenantOwnerClaim(ctx, store, key)
	if err != nil {
		return nil, err
	}
	live := !now().After(held.ExpiresAt)
	if held.Holder != holder {
		if live || !now().After(held.ExpiresAt.Add(fleetEnrolmentClaimSkew)) {
			return nil, &dberrors.QBError{Code: dberrors.ErrConflict, Op: tenantOwnerClaimOp, Err: ErrTenantOwnerClaimed}
		}
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: tenantOwnerClaimOp}
	}
	if !live {
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: tenantOwnerClaimOp}
	}
	next, err := encodeFleetClaim(holder, now().Add(TenantOwnerTransitionTTL))
	if err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: tenantOwnerClaimOp, Err: err}
	}
	swapped, err := store.swap(ctx, key, current, next)
	if err != nil {
		removeUnclearFleetClaim(ctx, store, key, next)
		return nil, err
	}
	if !swapped {
		return nil, &dberrors.QBError{Code: dberrors.ErrConflict, Op: tenantOwnerClaimOp, Err: ErrTenantOwnerClaimed}
	}
	return &TenantOwnerClaim{
		FleetEnrolmentClaim: &FleetEnrolmentClaim{store: store, key: key, holder: holder, now: now, value: next},
		resumed:             slices.Clone(current),
	}, nil
}

// readTenantOwnerClaim reads key's stored claim. A record this code cannot
// read is an error, never a free claim.
func readTenantOwnerClaim(ctx context.Context, store fleetClaimStore, key string) ([]byte, fleetClaimRecord, error) {
	var held fleetClaimRecord
	current, err := store.get(ctx, key)
	if err != nil {
		return nil, held, err
	}
	if err := json.Unmarshal(current, &held); err != nil {
		return nil, held, &dberrors.QBError{Code: dberrors.ErrInternal, Op: tenantOwnerClaimOp, Err: err}
	}
	return current, held, nil
}

// backendCatalogClaimStore is the claim store over a BackendStorage's guarded
// verbs in the system catalog, where the claim of a tenant that does not
// exist yet can be kept too.
type backendCatalogClaimStore struct {
	s *BackendStorage
}

func (b backendCatalogClaimStore) get(ctx context.Context, key string) ([]byte, error) {
	return b.s.get(tenantCatalogContext(ctx), key)
}

func (b backendCatalogClaimStore) create(ctx context.Context, key string, value []byte) (bool, error) {
	return b.s.creator.PutIfAbsent(tenantCatalogContext(ctx), key, value)
}

func (b backendCatalogClaimStore) swap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return b.s.swapper.CompareAndSwap(tenantCatalogContext(ctx), key, expected, next)
}

func (b backendCatalogClaimStore) remove(ctx context.Context, key string, expected []byte) (bool, error) {
	return b.s.deleter.CompareAndDelete(tenantCatalogContext(ctx), key, expected)
}

// ClaimTenantOwner implements TenantOwnerClaimer.
func (s *BackendStorage) ClaimTenantOwner(ctx context.Context, tenantID, holder string, ttl time.Duration) (*TenantOwnerClaim, error) {
	if err := s.requireGuardedWrites(tenantOwnerClaimOp); err != nil {
		return nil, err
	}
	return claimTenantOwner(ctx, backendCatalogClaimStore{s: s}, tenantOwnerClaimKey(tenantID), holder, ttl, time.Now)
}

// ResumeTenantOwnerClaim implements TenantOwnerClaimer.
func (s *BackendStorage) ResumeTenantOwnerClaim(ctx context.Context, tenantID, holder string) (*TenantOwnerClaim, error) {
	if err := s.requireGuardedWrites(tenantOwnerClaimOp); err != nil {
		return nil, err
	}
	return resumeTenantOwnerClaim(ctx, backendCatalogClaimStore{s: s}, tenantOwnerClaimKey(tenantID), holder, time.Now)
}

// ClaimTenantOwner implements TenantOwnerClaimer under the storage's claim
// lock.
func (m *MemoryStorage) ClaimTenantOwner(ctx context.Context, tenantID, holder string, ttl time.Duration) (*TenantOwnerClaim, error) {
	return claimTenantOwner(ctx, &m.fleetClaims, tenantOwnerClaimKey(tenantID), holder, ttl, time.Now)
}

// ResumeTenantOwnerClaim implements TenantOwnerClaimer under the storage's
// claim lock.
func (m *MemoryStorage) ResumeTenantOwnerClaim(ctx context.Context, tenantID, holder string) (*TenantOwnerClaim, error) {
	return resumeTenantOwnerClaim(ctx, &m.fleetClaims, tenantOwnerClaimKey(tenantID), holder, time.Now)
}

// ClaimTenantOwner takes the claim through the storage, refusing when the
// storage cannot take it atomically.
func (m *DefaultTenantManager) ClaimTenantOwner(ctx context.Context, tenantID, holder string, ttl time.Duration) (*TenantOwnerClaim, error) {
	claimer, ok := m.storage.(TenantOwnerClaimer)
	if !ok {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: tenantOwnerClaimOp, Err: &TenantOwnerClaimUnsupportedError{}}
	}
	return claimer.ClaimTenantOwner(ctx, tenantID, holder, ttl)
}

// ResumeTenantOwnerClaim resumes the claim through the storage, refusing
// when the storage cannot take it atomically.
func (m *DefaultTenantManager) ResumeTenantOwnerClaim(ctx context.Context, tenantID, holder string) (*TenantOwnerClaim, error) {
	claimer, ok := m.storage.(TenantOwnerClaimer)
	if !ok {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: tenantOwnerClaimOp, Err: &TenantOwnerClaimUnsupportedError{}}
	}
	return claimer.ResumeTenantOwnerClaim(ctx, tenantID, holder)
}

var (
	_ TenantOwnerClaimer = (*BackendStorage)(nil)
	_ TenantOwnerClaimer = (*MemoryStorage)(nil)
	_ TenantOwnerClaimer = (*DefaultTenantManager)(nil)
)

// ownerClaimer returns the identity store's tenant manager as a
// TenantOwnerClaimer, or the refusal for one that cannot take the claim.
func (s *IdentityStore) ownerClaimer() (TenantOwnerClaimer, error) {
	claimer, ok := s.tenants.(TenantOwnerClaimer)
	if !ok || claimer == nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: tenantOwnerClaimOp, Err: &TenantOwnerClaimUnsupportedError{}}
	}
	return claimer, nil
}

// ClaimTenantOwner takes tenantID's first-owner claim for holder through the
// identity store's tenant manager.
func (s *IdentityStore) ClaimTenantOwner(ctx context.Context, tenantID, holder string, ttl time.Duration) (*TenantOwnerClaim, error) {
	if err := validateTenantID(tenantID); err != nil {
		return nil, err
	}
	claimer, err := s.ownerClaimer()
	if err != nil {
		return nil, err
	}
	return claimer.ClaimTenantOwner(ctx, tenantID, holder, ttl)
}

// HoldOwnerActivation takes the first-owner claim for the activation of
// userID in tenantID, the step PIV and WebAuthn activation share. A user that
// holds none of the tenant's administrator roles needs no claim, and nil is
// returned. An administrator resumes the claim its first-owner invite handed
// it, or takes the claim when none is held; when another transition holds it
// the activation is refused with ErrTenantOwnerClaimed. The caller ends the
// claim with Release once the user is active, or GiveBack when it is not.
//
// Under the claim, a tenant that already has another active owner refuses
// with ErrTenantHasActiveOwner unless the tenant itself issued the invite: a
// second first-owner invite that was still outstanding when the first was
// activated makes no second owner. An invite with no record of its issuer
// counts as a first-owner invite.
func (s *IdentityStore) HoldOwnerActivation(ctx context.Context, tenantID string, userID uint64) (*TenantOwnerClaim, error) {
	user, err := s.GetUser(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	ownerRoleIDs, err := s.TenantOwnerRoleIDs(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(EffectiveRoleIDs(user), func(id string) bool { return slices.Contains(ownerRoleIDs, id) }) {
		return nil, nil
	}
	claimer, err := s.ownerClaimer()
	if err != nil {
		return nil, err
	}
	holder := TenantOwnerInviteHolder(userID)
	claim, err := claimer.ResumeTenantOwnerClaim(ctx, tenantID, holder)
	if dberrors.IsNotFound(err) {
		claim, err = claimer.ClaimTenantOwner(ctx, tenantID, holder, TenantOwnerTransitionTTL)
	}
	if err != nil {
		return nil, err
	}
	overtaken, err := s.ownerActivationOvertaken(ctx, claimer, tenantID, userID)
	if err != nil {
		// The invite can still be used, so the claim goes back to it.
		EndTenantOwnerClaim(ctx, claim, false)
		return nil, err
	}
	if overtaken {
		// The invite can never be used, so its claim is released.
		EndTenantOwnerClaim(ctx, claim, true)
		return nil, ErrTenantHasActiveOwner
	}
	return claim, nil
}

// ownerActivationOvertaken reports whether the tenant has another active
// owner and did not issue the invite of administrator userID, whose activation
// must then be refused. The caller holds the tenant's first-owner claim.
func (s *IdentityStore) ownerActivationOvertaken(ctx context.Context, claimer TenantOwnerClaimer, tenantID string, userID uint64) (bool, error) {
	owned, err := s.HasActiveOwnerOtherThan(ctx, tenantID, userID)
	if err != nil || !owned {
		return false, err
	}
	// Resuming as a holder that never holds the mark only reads it: a live
	// mark answers that another holder has it, a missing one not found.
	_, err = claimer.ResumeTenantOwnerClaim(ctx, tenantIssuedInviteScope(tenantID, userID), tenantIssuedInviteReader)
	switch {
	case stderrors.Is(err, ErrTenantOwnerClaimed):
		return false, nil
	case err == nil || dberrors.IsNotFound(err):
		return true, nil
	default:
		return false, err
	}
}

// tenantIssuedInviteReader is the holder name the mark of a tenant-issued
// invite is read under. No mark is ever held by it.
const tenantIssuedInviteReader = "reader"

// tenantIssuedInviteScope is the claim scope of the mark that userID's invite
// was issued by tenantID itself. A tenant ID holds no slash, so the scope is
// never a tenant's own first-owner claim.
func tenantIssuedInviteScope(tenantID string, userID uint64) string {
	return tenantID + "/invite/" + strconv.FormatUint(userID, 10)
}

// markTenantIssuedInvite records that the invite of userID, valid for ttl, is
// issued by tenantID itself. The mark is a leased record beside the tenant's
// first-owner claim and outlives the invite by TenantOwnerTransitionTTL. An
// identity store that cannot take claims has no mark, and refuses the
// activation of an administrator itself.
func (s *IdentityStore) markTenantIssuedInvite(ctx context.Context, tenantID string, userID uint64, ttl time.Duration) (*TenantOwnerClaim, error) {
	claimer, err := s.ownerClaimer()
	if err == nil {
		var mark *TenantOwnerClaim
		mark, err = claimer.ClaimTenantOwner(ctx, tenantIssuedInviteScope(tenantID, userID),
			TenantOwnerInviteHolder(userID), ttl+TenantOwnerTransitionTTL)
		if err == nil {
			return mark, nil
		}
	}
	var unsupported *TenantOwnerClaimUnsupportedError
	if stderrors.As(err, &unsupported) {
		return nil, nil
	}
	return nil, err
}

// EndTenantOwnerClaim releases claim, or gives it back when the transition
// did not take effect, detached from ctx so a cancelled request still frees
// the tenant. A nil claim is a no-op. A failure is left to the lease.
func EndTenantOwnerClaim(ctx context.Context, claim *TenantOwnerClaim, tookEffect bool) {
	if claim == nil {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fleetEnrolmentClaimCleanupTimeout)
	defer cancel()
	if tookEffect {
		_ = claim.Release(cleanupCtx)
		return
	}
	_ = claim.GiveBack(cleanupCtx)
}
