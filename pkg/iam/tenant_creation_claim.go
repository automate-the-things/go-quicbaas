package iam

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

const (
	// tenantCreationClaimPrefix keys a tenant's creation claim in the system
	// tenant's store: the tenant being created has no store of its own yet
	// that every node could agree on.
	tenantCreationClaimPrefix = "iam/tenant-creation-claims/"

	// tenantCreationWorkTimeout bounds the work a creation or a resumption
	// does while it holds its claim: the provisioning steps, the seeds and
	// the completion write.
	tenantCreationWorkTimeout = 2 * time.Minute

	// tenantCreationCleanupTimeout bounds the rollback of a failed creation.
	tenantCreationCleanupTimeout = time.Minute

	// tenantCreationClockSkew is the margin between the holder's own deadline
	// and the expiry another node judges by its clock.
	tenantCreationClockSkew = 2 * time.Minute

	// tenantCreationClaimLease is how long a claim protects a creation whose
	// holder never released it, for example because its process died.
	tenantCreationClaimLease = tenantCreationWorkTimeout + tenantCreationCleanupTimeout + tenantCreationClockSkew

	tenantCreationHolderBytes = 16
)

// TenantCreationClaims arbitrates who may write a tenant's creation: the node
// creating it, or a node finishing a creation a stopped process left
// part-way.
//
// The STORE decides the claim. It is a create-if-absent write to the system
// tenant's store, evaluated inside qrdb's state machine, so it holds across
// nodes; an in-process lock would not. A claim whose holder vanished can be
// taken over once its lease has expired, with a swap conditional on the exact
// value read, so of several nodes that find it expired exactly one takes it.
//
// A holder writes only while Held confirms the claim is still its own and its
// local deadline, which falls the clock-skew margin short of the lease, has
// not passed. A creator that was only slow therefore stops before another
// node can take its claim over.
type TenantCreationClaims struct {
	resolver qrdbsdk.TenantStoreResolver
	now      func() time.Time
}

// NewTenantCreationClaims builds the claim store over the tenant store
// resolver of the embedded qrdb node.
func NewTenantCreationClaims(resolver qrdbsdk.TenantStoreResolver) (*TenantCreationClaims, error) {
	if resolver == nil {
		return nil, &TenantCreationClaimConfigError{Field: "TenantStoreResolver"}
	}
	return &TenantCreationClaims{resolver: resolver, now: time.Now}, nil
}

// tenantCreationClaimRecord is the stored claim.
type tenantCreationClaimRecord struct {
	Holder    string    `json:"holder"`
	ExpiresAt time.Time `json:"expires_at"`
}

// TenantCreationClaim is a claim held by one creation or resumption.
type TenantCreationClaim struct {
	store    qrdbsdk.AtomicKVStore
	now      func() time.Time
	tenantID string
	key      string
	value    []byte
	deadline time.Time
}

// Claim takes the claim for a new tenant's creation. It returns a
// *TenantCreationInProgressError when another node holds a live claim on the
// tenant. A claim left by a holder whose lease expired is taken over.
func (c *TenantCreationClaims) Claim(ctx context.Context, tenantID string) (*TenantCreationClaim, error) {
	return c.acquire(ctx, tenantID)
}

// TakeOver takes the claim on a tenant whose creation was interrupted, for
// resuming it: the claim when it is absent, or one whose lease has expired.
// It returns a *TenantCreationInProgressError while the claim is live.
func (c *TenantCreationClaims) TakeOver(ctx context.Context, tenantID string) (*TenantCreationClaim, error) {
	return c.acquire(ctx, tenantID)
}

func (c *TenantCreationClaims) acquire(ctx context.Context, tenantID string) (*TenantCreationClaim, error) {
	if c == nil || c.resolver == nil {
		return nil, &TenantCreationClaimConfigError{Field: "TenantStoreResolver"}
	}
	store, err := c.resolver.Resolve(ctx, SystemTenantID)
	if err != nil {
		return nil, &TenantCreationClaimError{TenantID: tenantID, Op: "resolve store", Cause: err}
	}
	atomic, ok := store.(qrdbsdk.AtomicKVStore)
	if !ok {
		return nil, &TenantCreationClaimUnsupportedError{StoreType: fmt.Sprintf("%T", store)}
	}
	buf := make([]byte, tenantCreationHolderBytes)
	if _, err := rand.Read(buf); err != nil {
		return nil, &TenantCreationClaimError{TenantID: tenantID, Op: "generate holder", Cause: err}
	}
	now := c.now
	if now == nil {
		now = time.Now
	}
	takenAt := now().UTC()
	value, err := json.Marshal(tenantCreationClaimRecord{
		Holder:    hex.EncodeToString(buf),
		ExpiresAt: takenAt.Add(tenantCreationClaimLease),
	})
	if err != nil {
		return nil, &TenantCreationClaimError{TenantID: tenantID, Op: "encode claim", Cause: err}
	}
	claim := &TenantCreationClaim{
		store:    atomic,
		now:      now,
		tenantID: tenantID,
		key:      tenantCreationClaimPrefix + tenantID,
		value:    value,
		deadline: takenAt.Add(tenantCreationWorkTimeout + tenantCreationCleanupTimeout),
	}

	stored, err := atomic.PutIfAbsent(ctx, claim.key, value)
	if err != nil {
		return nil, &TenantCreationClaimError{TenantID: tenantID, Op: "claim", Cause: err}
	}
	if stored {
		return claim, nil
	}

	current, err := atomic.Get(ctx, claim.key)
	if err != nil {
		// The holder may have released the claim between the create and this
		// read. The caller retries later rather than this method racing on.
		return nil, &TenantCreationInProgressError{TenantID: tenantID, Cause: err}
	}
	var record tenantCreationClaimRecord
	if err := json.Unmarshal(current, &record); err != nil {
		return nil, &TenantCreationInProgressError{TenantID: tenantID, Cause: err}
	}
	if !now().After(record.ExpiresAt) {
		return nil, &TenantCreationInProgressError{TenantID: tenantID}
	}
	swapped, err := atomic.CompareAndSwap(ctx, claim.key, current, value)
	if err != nil {
		return nil, &TenantCreationClaimError{TenantID: tenantID, Op: "take over expired claim", Cause: err}
	}
	if !swapped {
		return nil, &TenantCreationInProgressError{TenantID: tenantID}
	}
	return claim, nil
}

// Held confirms the claim is still this holder's: the store still holds its
// value and its local deadline has not passed. It returns a
// *TenantCreationClaimLostError otherwise, and the holder must not write.
func (h *TenantCreationClaim) Held(ctx context.Context) error {
	if !h.now().Before(h.deadline) {
		return &TenantCreationClaimLostError{TenantID: h.tenantID}
	}
	current, err := h.store.Get(ctx, h.key)
	if err != nil {
		return &TenantCreationClaimLostError{TenantID: h.tenantID, Cause: err}
	}
	if !bytes.Equal(current, h.value) {
		return &TenantCreationClaimLostError{TenantID: h.tenantID}
	}
	return nil
}

// Release gives up the claim. It deletes the claim only while it still holds
// this holder's value, so a claim taken over after its lease expired is never
// removed from under its new holder.
func (h *TenantCreationClaim) Release(ctx context.Context) error {
	deleted, err := h.store.CompareAndDelete(ctx, h.key, h.value)
	if err != nil {
		return &TenantCreationClaimError{TenantID: h.tenantID, Op: "release claim", Cause: err}
	}
	if !deleted {
		return &TenantCreationClaimLostError{TenantID: h.tenantID}
	}
	return nil
}

// TenantCreationClaimConfigError reports claims built or used without a
// required dependency.
type TenantCreationClaimConfigError struct {
	Field string
}

func (e *TenantCreationClaimConfigError) Error() string {
	return "iam: tenant creation claims: " + e.Field + " is required"
}

// TenantCreationClaimUnsupportedError reports a store that cannot perform the
// guarded writes a claim needs. The claim fails closed.
type TenantCreationClaimUnsupportedError struct {
	StoreType string
}

func (e *TenantCreationClaimUnsupportedError) Error() string {
	return "iam: tenant creation claims: store " + e.StoreType + " cannot perform guarded writes"
}

// TenantCreationClaimError reports a store failure while taking or releasing
// a claim.
type TenantCreationClaimError struct {
	TenantID string
	Op       string
	Cause    error
}

func (e *TenantCreationClaimError) Error() string {
	msg := "iam: tenant creation claim: " + e.Op
	if e.TenantID != "" {
		msg += " for tenant " + e.TenantID
	}
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

func (e *TenantCreationClaimError) Unwrap() error { return e.Cause }

// TenantCreationClaimLostError reports that a holder no longer holds its
// claim: its local deadline passed, or another node took the claim over.
type TenantCreationClaimLostError struct {
	TenantID string
	Cause    error
}

func (e *TenantCreationClaimLostError) Error() string {
	msg := "iam: tenant creation claim for " + e.TenantID + " is no longer held"
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

func (e *TenantCreationClaimLostError) Unwrap() error { return e.Cause }

// TenantCreationInProgressError reports that another node holds a live claim
// on the tenant's creation.
type TenantCreationInProgressError struct {
	TenantID string
	Cause    error
}

func (e *TenantCreationInProgressError) Error() string {
	msg := "iam: tenant " + e.TenantID + " is already being created"
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

func (e *TenantCreationInProgressError) Unwrap() error { return e.Cause }
