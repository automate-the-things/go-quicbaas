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
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/database"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/tenantcleanup"
	"github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// Resource quota names for tenant quota management.
const (
	QuotaResourceUsers    = "users"
	QuotaResourceRoles    = "roles"
	QuotaResourcePolicies = "policies"
	QuotaResourceApps     = "apps"
	QuotaResourceStorage  = "storage"
)

// QRDBTenantProvisioner abstracts the qrdb engine's tenant lifecycle so the
// IAM layer can fire engine-side tenant provisioning (barrier init, DEK, quota
// bootstrap) without importing go-qrdb packages directly. Implementations
// must be safe for concurrent use.
type QRDBTenantProvisioner interface {
	// CreateTenant provisions a new tenant in the qrdb engine. name is the
	// human-readable display name. isolationType selects the engine
	// isolation strategy: tenant.IsolationBarrier gives the tenant its own
	// DEK and dedicated "{tenantID}/" namespace; an empty string defers to
	// the engine default (prefix). The reserved system tenant must use
	// prefix isolation.
	CreateTenant(ctx context.Context, id, name, isolationType string) error

	// DeleteTenant removes the tenant from the qrdb engine, destroying the
	// per-tenant barrier and purging its DEK.
	DeleteTenant(ctx context.Context, id string) error

	// UpdateQuotas updates the engine-side resource quotas for the tenant
	// identified by id. These are the low-level numeric limits (max
	// databases, keys, storage bytes, etc.) that qrdb enforces
	// independently of the BaaS-layer IAM TenantQuotas.
	UpdateQuotas(ctx context.Context, id string, quotas qrdbsdk.Quotas) error

	// UpdateEntitlements updates the engine-side feature entitlements for
	// the tenant identified by id. Entitlements govern which isolation tiers
	// and dedicated-storage features the tenant's plan permits.
	UpdateEntitlements(ctx context.Context, id string, entitlements qrdbsdk.Entitlements) error
}

// TenantRoleSeeder materializes qrdb's canonical built-in roles inside a
// tenant. Every tenant needs them: a role grant is the only way a user is
// created with any authority, and the role names a token carries are resolved
// to permissions against the same store. First-boot seeds them for the system
// tenant; CreateTenant seeds them for every tenant after it, through this seam.
//
// Implementations must be idempotent — a role that already exists is success,
// not a conflict — so a re-run over a partly seeded tenant converges, and safe
// to run on two nodes at once, because a retry can overtake a creation that is
// still running elsewhere. They must also leave the SYSTEM tenant alone: first-boot creates it through this
// same manager and then seeds its roles itself, and it decides how to resolve
// the platform admin's role grant from whether it found those roles already
// present. Seeding them here would break the admin's creation on a fresh
// install.
type TenantRoleSeeder interface {
	// SeedBuiltInRoles creates the built-in roles in tenantID. A seed that
	// fails removes the roles it created, and returns a *RoleSeedCleanupError
	// when it could not remove them all; under tenantcleanup.CallerCleansUp it
	// leaves them to CreateTenant.
	SeedBuiltInRoles(ctx context.Context, tenantID string) error

	// DeleteBuiltInRoles removes the built-in roles from tenantID. CreateTenant
	// calls it to undo a successful seed when a later step fails, because the
	// engine's tenant deletion does not purge role records.
	DeleteBuiltInRoles(ctx context.Context, tenantID string) error
}

// RoleSeedCleanupError reports a role seed that failed and could not remove
// every role it had created, so roles of the refused tenant may remain.
//
// Error and Unwrap give the seed failure only, so a leader loss met by the
// cleanup never decides whether the seed is retried. The type has no
// ReplayUnsafe and no OperatorDetail method: a later attempt can still
// succeed over the roles left behind, and CreateTenant reports Cleanup as a
// failed rollback once the seed has finally failed.
type RoleSeedCleanupError struct {
	TenantID string
	// Seed is why the seed failed.
	Seed error
	// Cleanup is why the seed's roles could not all be removed.
	Cleanup error
}

// Error returns the text of the seed failure.
func (e *RoleSeedCleanupError) Error() string { return e.Seed.Error() }

// Unwrap returns the seed failure.
func (e *RoleSeedCleanupError) Unwrap() error { return e.Seed }

// TenantPromptSeeder copies the system prompt set into a newly created tenant,
// so a tenant's prompts are its own records from the start: editable,
// versioned, and following the system set until somebody edits them.
//
// Implementations must be idempotent and safe to run on two nodes at once,
// must leave the system tenant alone (the boot reconcile owns its set), and on
// failure must delete every record they wrote before returning. Under
// tenantcleanup.CallerCleansUp they leave those records instead, and CreateTenant
// removes them through TenantPromptPurger.
type TenantPromptSeeder interface {
	// SeedTenant copies the system prompt set into tenantID.
	SeedTenant(ctx context.Context, tenantID string) error
}

// TenantPromptPurger is an optional interface the prompt seeder may
// implement. DeleteTenant uses it to remove the tenant's prompt records
// before the DEK and engine teardown.
type TenantPromptPurger interface {
	// PurgeTenant deletes tenantID's tenant-wide prompt records.
	PurgeTenant(ctx context.Context, tenantID string) error
}

// Tenant ID validation constraints.
const (
	TenantIDMinLength = 3
	TenantIDMaxLength = 63
)

var (
	// tenantIDRegex validates tenant IDs (alphanumeric lowercase, hyphens allowed).
	tenantIDPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
)

// TenantSettingsObserver is notified after a tenant's settings are persisted by
// UpdateTenant so caches keyed by per-tenant settings (e.g. the per-tenant
// WebAuthn relying-party service and the per-tenant OIDC signing key) can
// rebuild on the next access. Implementations must be safe for concurrent use
// and must not block.
type TenantSettingsObserver interface {
	// OnTenantSettingsChanged is invoked with the tenant id whose settings
	// just changed.
	OnTenantSettingsChanged(tenantID string)
}

// TenantCreatedObserver is told after CreateTenant has created and fully
// seeded a tenant. It runs on the creating request's goroutine, must be
// idempotent, and cannot fail the creation: a step that may fail without
// undoing the tenant belongs here, not in a seeder.
type TenantCreatedObserver interface {
	TenantCreated(ctx context.Context, tenantID string)
}

// DefaultTenantManager is the default implementation of TenantManager.
type DefaultTenantManager struct {
	storage         TenantStorage
	provisioner     database.TenantProvisioner
	dekProvisioner  TenantDEKProvisioner
	qrdbProvisioner QRDBTenantProvisioner

	// roleSeeder, when wired, materializes the built-in roles inside each
	// newly created tenant. Wired at server init via SetRoleSeeder. Nil
	// leaves CreateTenant's role-seed step a no-op, which yields a tenant
	// that cannot hold a user until an operator recreates the roles by hand.
	roleSeeder TenantRoleSeeder

	// promptSeeder, when wired, copies the system prompt set into each newly
	// created tenant after its roles are seeded. Wired at server init via
	// SetPromptSeeder. Nil leaves the step a no-op: the tenant's jobs resolve
	// through to the system set until the next boot reconcile seeds it.
	promptSeeder TenantPromptSeeder

	// userStorage, when wired, is the routed (qrdb-backed) user store used by
	// DeleteTenant to deprovision the tenant's users — purging the broker
	// profile and IDMap records that the legacy
	// BackendStorage cascade no longer reaches. Wired at server init via
	// SetUserStorage. Nil leaves DeleteTenant's user-deprovision step a no-op.
	userStorage UserStorage

	// webauthnCredentials, when wired, revokes each user's WebAuthn
	// credentials as the tenant is torn down. Tenant deletion deprovisions
	// users through userStorage directly rather than through
	// IdentityStore.DeleteUser, so without this the tenant's credentials would
	// survive the tenant — filed under (tenant, email) keys whose users no
	// longer exist, and ready to block those addresses if the tenant id is
	// ever reused. Wired at server init via SetWebAuthnCredentialReaper.
	webauthnCredentials WebAuthnCredentialReaper

	// settingsObservers are notified after UpdateTenant persists a change so
	// per-tenant caches can invalidate. The slice is append-only at wiring
	// time (server init) before the manager is shared, so reads during
	// UpdateTenant need no lock.
	settingsObservers []TenantSettingsObserver

	// createdObservers are told after CreateTenant has created and seeded a
	// tenant. The slice is append-only at wiring time (server init) before
	// the manager is shared, so reads during CreateTenant need no lock.
	createdObservers []TenantCreatedObserver

	// seedRetryWait waits d between two attempts of a seed step that lost
	// its qrdb leader. Nil means a timer wait that ends early with ctx.Err()
	// when ctx ends; tests replace it to run without sleeping.
	seedRetryWait func(ctx context.Context, d time.Duration) error

	// now reads the clock of the creation lease; nil means time.Now. Tests
	// replace it to move the clock.
	now func() time.Time
}

// Bounds of CreateTenant's seed retry on a leader loss: up to
// tenantSeedAttempts calls, waiting tenantSeedFirstWait before the second
// and doubling after each, never more than tenantSeedMaxWait in total.
const (
	tenantSeedAttempts  = 5
	tenantSeedFirstWait = 200 * time.Millisecond
	tenantSeedMaxWait   = 3 * time.Second

	// tenantRollbackTimeout bounds the rollback of a failed creation, which
	// outlives the request: a caller that gave up must not strand a
	// partially provisioned tenant.
	tenantRollbackTimeout = 30 * time.Second

	// tenantCreationTimeout bounds a resumable creation: every write it makes
	// is made before it ends. tenantCreationLease is how long its record holds
	// the creation for it. The minute between them covers the clocks of two
	// nodes that differ and a write that lands late, so a creator has stopped
	// before another request may take its record over.
	tenantCreationTimeout = 4 * time.Minute
	tenantCreationLease   = 5 * time.Minute

	// tenantLateWriteGrace is that minute. A creation whose engine create
	// ended with an unknown outcome holds its record this long after it
	// returned, so that a create that commits late still finds the record.
	tenantLateWriteGrace = tenantCreationLease - tenantCreationTimeout
)

// seedWithLeaderRetry runs seed and, while it fails with a leader loss that is
// not replay-unsafe, waits and runs it again, a bounded number of times. It
// guards the tenant record write and both seeders: the seeders are idempotent
// (the prompt seeder deletes its own writes on failure), and a retried record
// write that finds the record already written fails with ErrAlreadyExists,
// which is not a leader loss, so a re-run is safe. Any other error,
// exhaustion of the attempts, or the end of ctx during a wait returns the
// last error, and the caller's rollback then runs.
func (m *DefaultTenantManager) seedWithLeaderRetry(ctx context.Context, seed func(context.Context) error) error {
	wait := m.seedRetryWait
	if wait == nil {
		wait = timerWait
	}
	delay := tenantSeedFirstWait
	var waited time.Duration
	var err error
	for attempt := 1; ; attempt++ {
		err = seed(ctx)
		if err == nil || attempt >= tenantSeedAttempts || !IsLeaderLoss(err) || IsReplayUnsafe(err) {
			return err
		}
		if waited+delay > tenantSeedMaxWait {
			delay = tenantSeedMaxWait - waited
		}
		if waitErr := wait(ctx, delay); waitErr != nil {
			return err
		}
		waited += delay
		delay *= 2
	}
}

// deleteEngineTenantWithLeaderRetry deletes the engine-side tenant during a
// create rollback, retrying a qrdb leader loss with the same bounds as
// seedWithLeaderRetry. ctx is the rollback context.
func (m *DefaultTenantManager) deleteEngineTenantWithLeaderRetry(ctx context.Context, tenantID string) error {
	return m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		return m.qrdbProvisioner.DeleteTenant(ctx, tenantID)
	})
}

// timerWait waits d, or returns ctx.Err() when ctx ends first.
func timerWait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// SelfRegistrationClaim asks for a tenant's unfinished registration.
type SelfRegistrationClaim struct {
	State  string        // SelfRegistrationFinishing or SelfRegistrationDiscarding
	Holder string        // unique per finish or cleanup attempt
	Lease  time.Duration // how long the claim holds without renewal
	Now    time.Time     // the claim's clock; zero means time.Now()
	// RegistrationID, when set, binds the claim to one registration: a
	// record carrying another registration's ID (a later registration that
	// reused the tenant ID) refuses it as finished.
	RegistrationID string
}

// SelfRegistrationClaimer takes a durable, conditional claim on a tenant's
// unfinished self-registration, so finish and cleanup, on any node, never
// both act on it.
type SelfRegistrationClaimer interface {
	ClaimSelfRegistration(ctx context.Context, tenantID string, claim SelfRegistrationClaim) (*Tenant, error)
}

// selfRegistrationClaimStorage is the storage half of SelfRegistrationClaimer:
// a store that can take the claim atomically.
type selfRegistrationClaimStorage interface {
	ClaimSelfRegistration(ctx context.Context, tenantID string, claim SelfRegistrationClaim) (*Tenant, error)
}

// The reasons a SelfRegistrationClaimError gives.
const (
	// SelfRegistrationClaimFinished: the tenant holds no unfinished
	// registration (it completed, or the tenant is gone).
	SelfRegistrationClaimFinished = "finished"
	// SelfRegistrationClaimHeld: another holder's lease is live.
	SelfRegistrationClaimHeld = "held"
	// SelfRegistrationClaimUnsupported: the store cannot do a conditional
	// write, so it cannot arbitrate the claim.
	SelfRegistrationClaimUnsupported = "unsupported"
	// SelfRegistrationClaimLost refuses a fenced finish or discard whose
	// claim is no longer the record's: another holder took the lapsed lease,
	// or the holder's own later claim moved the version on.
	SelfRegistrationClaimLost = "lost"
)

// SelfRegistrationClaimError reports a claim that was not taken.
type SelfRegistrationClaimError struct {
	TenantID string
	// Reason is SelfRegistrationClaimFinished, SelfRegistrationClaimHeld or
	// SelfRegistrationClaimUnsupported.
	Reason string
	// HeldBy is the state the live claim holds ("finishing" or
	// "discarding") when Reason is held; empty when the claim lost repeated
	// swaps and the holder is not known.
	HeldBy string
	// LeaseUntil is when the live claim lapses, when Reason is held.
	LeaseUntil time.Time
}

// Error implements the error interface.
func (e *SelfRegistrationClaimError) Error() string {
	msg := fmt.Sprintf("iam: self-registration claim on tenant %q refused: %s", e.TenantID, e.Reason)
	if (e.Reason == SelfRegistrationClaimHeld || e.Reason == SelfRegistrationClaimLost) && e.HeldBy != "" {
		msg += " (state " + e.HeldBy + " until " + e.LeaseUntil.UTC().Format(time.RFC3339) + ")"
	}
	return msg
}

var _ SelfRegistrationClaimer = (*DefaultTenantManager)(nil)

// ClaimSelfRegistration takes the claim through the storage, failing closed
// with an "unsupported" error when the storage cannot take it atomically.
func (m *DefaultTenantManager) ClaimSelfRegistration(ctx context.Context, tenantID string, claim SelfRegistrationClaim) (*Tenant, error) {
	claimer, ok := m.storage.(selfRegistrationClaimStorage)
	if !ok {
		return nil, &SelfRegistrationClaimError{TenantID: tenantID, Reason: SelfRegistrationClaimUnsupported}
	}
	return claimer.ClaimSelfRegistration(ctx, tenantID, claim)
}

// decideSelfRegistrationClaim is the one rule both storages apply to the
// record they read: it returns the tenant with the claim written in, or the
// reason the claim is refused. It does not modify t.
func decideSelfRegistrationClaim(t *Tenant, claim SelfRegistrationClaim) (*Tenant, error) {
	if t.SelfRegistration == nil {
		return nil, &SelfRegistrationClaimError{TenantID: t.ID, Reason: SelfRegistrationClaimFinished}
	}
	if claim.RegistrationID != "" && t.SelfRegistration.ID != claim.RegistrationID {
		// The registration the caller means is gone; this record is another's.
		return nil, &SelfRegistrationClaimError{TenantID: t.ID, Reason: SelfRegistrationClaimFinished}
	}
	if t.Provisioning != nil && claim.State == SelfRegistrationFinishing {
		return nil, refuseUnfinished(context.Background(), "iam.ClaimSelfRegistration", t)
	}
	now := claim.Now
	if now.IsZero() {
		now = time.Now()
	}
	cur := t.SelfRegistration
	if cur.State != "" && cur.Holder != claim.Holder && cur.LeaseUntil.After(now) {
		return nil, &SelfRegistrationClaimError{TenantID: t.ID, Reason: SelfRegistrationClaimHeld, HeldBy: cur.State, LeaseUntil: cur.LeaseUntil}
	}
	// A committed discard is past the point of no return: no finish may
	// take it, lapsed or not, and a discard that takes it over keeps it
	// committed so the removal is completed rather than reopened.
	state := claim.State
	if cur.State == SelfRegistrationDiscarded {
		if claim.State != SelfRegistrationDiscarding {
			return nil, &SelfRegistrationClaimError{TenantID: t.ID, Reason: SelfRegistrationClaimHeld, HeldBy: cur.State, LeaseUntil: cur.LeaseUntil}
		}
		state = SelfRegistrationDiscarded
	}
	next := *t
	reg := *cur
	reg.State = state
	reg.Holder = claim.Holder
	reg.LeaseUntil = now.Add(claim.Lease).UTC()
	next.SelfRegistration = &reg
	return &next, nil
}

// SelfRegistrationDiscarded marks a discard that has committed to removing
// the tenant: the fenced DiscardSelfRegistration wrote it before the first
// removal step, so no finish can take the registration back.
const SelfRegistrationDiscarded = "discarded"

// SelfRegistrationFence names the one claim a finish or discard acts under:
// the holder that took it and the claim's version, the lease deadline that
// claim wrote. A later claim, by another holder or by the same one, writes a
// new version, so a fence outlives exactly the claim it was taken from.
type SelfRegistrationFence struct {
	Holder     string
	LeaseUntil time.Time
	// RegistrationID is the registration the claim was taken on. A record
	// carrying another registration's ID refuses the fence.
	RegistrationID string
	// RegistrantID is the pending account the registration recorded at
	// begin; zero when none was recorded.
	RegistrantID uint64
}

// SelfRegistrationFenceOf returns the fence of the claim t carries, as
// ClaimSelfRegistration returned it.
func SelfRegistrationFenceOf(t *Tenant) SelfRegistrationFence {
	if t == nil || t.SelfRegistration == nil {
		return SelfRegistrationFence{}
	}
	return SelfRegistrationFence{
		Holder:         t.SelfRegistration.Holder,
		LeaseUntil:     t.SelfRegistration.LeaseUntil,
		RegistrationID: t.SelfRegistration.ID,
		RegistrantID:   t.SelfRegistration.RegistrantID,
	}
}

// SelfRegistrationFencer finishes or discards a self-registration only while
// the caller's claim is still the record's. The check and the write are one
// compare-and-swap, so a finisher whose lease was taken over aborts instead
// of writing over, or deleting from under, the holder that took it.
type SelfRegistrationFencer interface {
	FinishSelfRegistration(ctx context.Context, tenantID string, fence SelfRegistrationFence) (*Tenant, error)
	DiscardSelfRegistration(ctx context.Context, tenantID string, fence SelfRegistrationFence) error
	// CommitSelfRegistrationDiscard records the discard under the fence
	// without removing the tenant, so a cleanup can prove it still holds
	// its claim before it deletes anything.
	CommitSelfRegistrationDiscard(ctx context.Context, tenantID string, fence SelfRegistrationFence) error
	// RecordSelfRegistrant writes the registration's pending account into
	// the record of registration registrationID, once, by a conditional
	// write. Cleanup removes no tenant holding any other account.
	RecordSelfRegistrant(ctx context.Context, tenantID, registrationID string, userID uint64) error
}

// SelfRegistrationTenantHoldsDataError refuses the removal of a registration's
// tenant that holds records the registration did not create.
type SelfRegistrationTenantHoldsDataError struct {
	TenantID string
	// What names the kind of record found: "users" or "applications".
	What string
}

// Error implements the error interface.
func (e *SelfRegistrationTenantHoldsDataError) Error() string {
	return "iam: tenant " + e.TenantID + " holds " + e.What + " its self-registration did not create; it is not discarded"
}

// selfRegistrationFenceStorage is the storage half of SelfRegistrationFencer:
// it applies next to the stored tenant only while check accepts the stored
// record, atomically with that check.
type selfRegistrationFenceStorage interface {
	swapSelfRegistration(ctx context.Context, tenantID string, check func(*Tenant) error, next func(Tenant) Tenant) (*Tenant, error)
}

// fenceCheck accepts a record whose claim is still fence's, in one of states.
func fenceCheck(fence SelfRegistrationFence, states ...string) func(*Tenant) error {
	return func(t *Tenant) error { return checkSelfRegistrationFence(t, fence, states) }
}

var _ SelfRegistrationFencer = (*DefaultTenantManager)(nil)

// checkSelfRegistrationFence is the one rule both storages apply: the record
// still carries a registration, held in one of states, by fence's holder at
// fence's version. The lease need not be live: the compare-and-swap, not the
// clock, is what proves nobody took the claim.
func checkSelfRegistrationFence(t *Tenant, fence SelfRegistrationFence, states []string) error {
	cur := t.SelfRegistration
	if cur == nil {
		return &SelfRegistrationClaimError{TenantID: t.ID, Reason: SelfRegistrationClaimFinished}
	}
	stateOK := false
	for _, s := range states {
		if cur.State == s {
			stateOK = true
			break
		}
	}
	if fence.Holder == "" || cur.Holder != fence.Holder || !cur.LeaseUntil.Equal(fence.LeaseUntil) || !stateOK ||
		(fence.RegistrationID != "" && cur.ID != fence.RegistrationID) {
		return &SelfRegistrationClaimError{TenantID: t.ID, Reason: SelfRegistrationClaimLost, HeldBy: cur.State, LeaseUntil: cur.LeaseUntil}
	}
	return nil
}

func copySelfRegTenant(t *Tenant) *Tenant {
	out := *t
	if t.SelfRegistration != nil {
		reg := *t.SelfRegistration
		out.SelfRegistration = &reg
	}
	if t.Provisioning != nil {
		p := *t.Provisioning
		out.Provisioning = &p
	}
	return &out
}

// swapSelfRegistration applies next under the fence while holding the
// storage lock.
func (m *MemoryStorage) swapSelfRegistration(_ context.Context, tenantID string, check func(*Tenant) error, next func(Tenant) Tenant) (*Tenant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, exists := m.tenants[tenantID]
	if !exists {
		return nil, &SelfRegistrationClaimError{TenantID: tenantID, Reason: SelfRegistrationClaimFinished}
	}
	if err := check(copySelfRegTenant(cur)); err != nil {
		return nil, err
	}
	updated := next(*copySelfRegTenant(cur))
	m.tenants[tenantID] = copySelfRegTenant(&updated)
	// CreateTenant left the quota out while nothing proved that what the ID
	// holds is this tenant's. Now the record says so.
	if ownsNoContents(cur) && !ownsNoContents(&updated) {
		m.tenantQuotas[tenantID] = initialQuota(&updated)
	}
	return copySelfRegTenant(&updated), nil
}

// ownsNoContents reports whether t is a creation that has not proven that the
// ID's engine tenant, and so what the ID holds, is its own.
func ownsNoContents(t *Tenant) bool {
	return t.Provisioning != nil && !t.Provisioning.EngineOwned
}

// swapSelfRegistration applies next under the fence by compare-and-swap on
// the stored bytes, so a claim taken between the read and the write makes
// the write fail and the re-read refuse.
func (s *BackendStorage) swapSelfRegistration(ctx context.Context, tenantID string, check func(*Tenant) error, next func(Tenant) Tenant) (*Tenant, error) {
	const op = "iam.tenant.fence_self_registration"
	cas, ok := s.kv.(compareAndSwapKV)
	if !ok {
		return nil, &SelfRegistrationClaimError{TenantID: tenantID, Reason: SelfRegistrationClaimUnsupported}
	}
	key := tenantKey(tenantID)
	ctx = tenantCatalogContext(ctx)
	for range selfRegistrationClaimAttempts {
		raw, err := s.get(ctx, key)
		if err != nil {
			if dberrors.IsNotFound(err) {
				return nil, &SelfRegistrationClaimError{TenantID: tenantID, Reason: SelfRegistrationClaimFinished}
			}
			return nil, err
		}
		var cur Tenant
		if err := json.Unmarshal(raw, &cur); err != nil {
			return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
		}
		if err := check(&cur); err != nil {
			return nil, err
		}
		updated := next(cur)
		data, err := json.Marshal(&updated)
		if err != nil {
			return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
		}
		swapped, err := cas.CompareAndSwap(ctx, key, raw, data)
		if err != nil {
			return nil, err
		}
		if swapped {
			return &updated, nil
		}
	}
	return nil, &SelfRegistrationClaimError{TenantID: tenantID, Reason: SelfRegistrationClaimLost}
}

// removeTenantRecord removes the record of tenantID, and nothing else, while
// check accepts it. Both run under the storage lock.
func (m *MemoryStorage) removeTenantRecord(_ context.Context, tenantID string, check func(*Tenant) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, exists := m.tenants[tenantID]
	if !exists {
		return NewTenantNotFoundError(tenantID)
	}
	if err := check(copySelfRegTenant(cur)); err != nil {
		return err
	}
	delete(m.tenants, tenantID)
	return nil
}

// removeTenantRecord removes the record of tenantID, and no other key, while
// check accepts it. The delete is conditional on the stored bytes, so a record
// that changed between the read and the delete is read and checked again. A
// store without a conditional delete refuses; there is no plain delete.
func (s *BackendStorage) removeTenantRecord(ctx context.Context, tenantID string, check func(*Tenant) error) error {
	if s.deleter == nil {
		return &SelfRegistrationClaimError{TenantID: tenantID, Reason: SelfRegistrationClaimUnsupported}
	}
	key := tenantKey(tenantID)
	ctx = tenantCatalogContext(ctx)
	for range selfRegistrationClaimAttempts {
		raw, err := s.get(ctx, key)
		if err != nil {
			return err
		}
		var cur Tenant
		if err := json.Unmarshal(raw, &cur); err != nil {
			return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.tenant.remove_record", Err: err}
		}
		if err := check(&cur); err != nil {
			return err
		}
		deleted, err := s.deleter.CompareAndDelete(ctx, key, raw)
		if err != nil {
			return err
		}
		if deleted {
			return nil
		}
	}
	return &SelfRegistrationClaimError{TenantID: tenantID, Reason: SelfRegistrationClaimLost}
}

func (m *DefaultTenantManager) selfRegistrationFencer(tenantID string) (selfRegistrationFenceStorage, error) {
	if err := validateTenantIDPattern(tenantID); err != nil {
		return nil, err
	}
	fencer, ok := m.storage.(selfRegistrationFenceStorage)
	if !ok {
		return nil, &SelfRegistrationClaimError{TenantID: tenantID, Reason: SelfRegistrationClaimUnsupported}
	}
	return fencer, nil
}

// FinishSelfRegistration clears the tenant's unfinished registration only
// while fence's finishing claim is still the record's. A finisher whose
// lease was taken over gets SelfRegistrationClaimLost and writes nothing.
func (m *DefaultTenantManager) FinishSelfRegistration(ctx context.Context, tenantID string, fence SelfRegistrationFence) (*Tenant, error) {
	fencer, err := m.selfRegistrationFencer(tenantID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tenant, err := fencer.swapSelfRegistration(ctx, tenantID, fenceCheck(fence, SelfRegistrationFinishing), func(t Tenant) Tenant {
		t.SelfRegistration = nil
		t.Updated = now
		return t
	})
	if err != nil {
		return nil, err
	}
	for _, obs := range m.settingsObservers {
		obs.OnTenantSettingsChanged(tenantID)
	}
	return tenant, nil
}

// DiscardSelfRegistration removes the unfinished registration's tenant only
// while fence's discarding claim is still the record's. It first commits the
// discard by compare-and-swap (SelfRegistrationDiscarded, same holder and
// version, so the holder can retry a removal that failed part way), and only
// then removes anything. A discard whose lease was taken over gets
// SelfRegistrationClaimLost and removes nothing.
func (m *DefaultTenantManager) DiscardSelfRegistration(ctx context.Context, tenantID string, fence SelfRegistrationFence) error {
	if err := m.CommitSelfRegistrationDiscard(ctx, tenantID, fence); err != nil {
		return err
	}
	// A discard repeated after a failed step continues from the deleting
	// mark, written after the residue checks passed; nothing could be added
	// under the mark, and the tenant's stores may already be gone.
	record, err := m.loadTenant(ctx, tenantID)
	if err != nil {
		return err
	}
	// An unfinished creation that owns no engine tenant has no contents to
	// look at, and its ID may be retired: deprovisionTenantWith then removes
	// the record alone, and checks the residue of one that does own it.
	if record.Provisioning == nil {
		if err := m.checkSelfRegistrationResidue(ctx, tenantID, nil); err != nil {
			return err
		}
	}
	// A rollback may have retired the ID before it stopped. Its stores are
	// then gone, and hold nothing.
	var gone func(error) error
	if p := record.Provisioning; p != nil && p.State == TenantProvisioningRollingBack {
		gone = unlessGone
	}
	// The committed discard fences new users, roles and applications
	// (CheckQuota), and the residue is checked again just before anything is
	// destroyed. The registrant is already gone, so no user is swept: a user
	// that appeared after the check refuses the removal instead. The fence
	// must still hold when the record is marked deleting.
	return m.deprovisionTenantWith(ctx, tenantID, deprovisionOptions{
		beforeDestroy: func() error { return m.checkSelfRegistrationResidue(ctx, tenantID, gone) },
		fence:         fenceCheck(fence, SelfRegistrationDiscarded),
	})
}

// checkSelfRegistrationResidue refuses the removal of a registration's tenant
// while it holds any user or application. The caller has already removed the
// registrant, which is the only account a registration creates, and a
// registration creates no application, so anything found is someone else's.
// The discard is committed before this check, so no finish can activate the
// registration under it. gone, when set, maps the error of each store read.
func (m *DefaultTenantManager) checkSelfRegistrationResidue(ctx context.Context, tenantID string, gone func(error) error) error {
	if gone == nil {
		gone = func(err error) error { return err }
	}
	var users interface {
		ListUsers(ctx context.Context, tenantID string, opts ListOptions) ([]*User, error)
	}
	if m.userStorage != nil {
		users = m.userStorage
	} else if us, ok := m.storage.(interface {
		ListUsers(ctx context.Context, tenantID string, opts ListOptions) ([]*User, error)
	}); ok {
		users = us
	}
	if users != nil {
		list, err := users.ListUsers(ctx, tenantID, ListOptions{Limit: 1})
		if err = gone(err); err != nil {
			return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DiscardSelfRegistration", "failed to list tenant users")
		}
		if len(list) > 0 {
			return &SelfRegistrationTenantHoldsDataError{TenantID: tenantID, What: "users"}
		}
	}
	if idx, ok := m.storage.(tenantAppIndexCounter); ok {
		// The raw index, not ListApps: a listing skips a record it cannot
		// read, and a live application must never pass as absent.
		n, err := idx.CountTenantAppIndex(ctx, tenantID)
		if err = gone(err); err != nil {
			return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DiscardSelfRegistration", "failed to read tenant application index")
		}
		if n > 0 {
			return &SelfRegistrationTenantHoldsDataError{TenantID: tenantID, What: "applications"}
		}
	} else if apps, ok := m.storage.(interface {
		ListApps(ctx context.Context, tenantID string, opts ListOptions) ([]*Application, error)
	}); ok {
		list, err := apps.ListApps(ctx, tenantID, ListOptions{Limit: 1})
		if err = gone(err); err != nil && !dberrors.IsNotFound(err) {
			return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DiscardSelfRegistration", "failed to list tenant applications")
		}
		if len(list) > 0 {
			return &SelfRegistrationTenantHoldsDataError{TenantID: tenantID, What: "applications"}
		}
	}
	// A registration creates no policy, so any policy, even one stored
	// in a form that no longer decodes, is someone else's.
	if pols, ok := m.storage.(interface {
		ListPolicies(ctx context.Context, tenantID string, opts ListOptions) ([]*Policy, error)
	}); ok {
		list, err := pols.ListPolicies(ctx, tenantID, ListOptions{Limit: 1})
		if err = gone(err); err != nil && !dberrors.IsNotFound(err) {
			return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DiscardSelfRegistration", "failed to list tenant policies")
		}
		if len(list) > 0 {
			return &SelfRegistrationTenantHoldsDataError{TenantID: tenantID, What: "policies"}
		}
	}
	return m.checkTenantDatabaseEmpty(ctx, tenantID)
}

// TenantDataProber reports whether a tenant's databases hold any
// application rows. A database.TenantProvisioner implements it so that a
// self-registration discard can tell an empty tenant database from one that
// someone has written to.
type TenantDataProber interface {
	TenantHoldsData(ctx context.Context, tenantID string) (bool, error)
}

// checkTenantDatabaseEmpty refuses the removal while the tenant's databases
// hold application rows. A registration writes none, so any row is someone
// else's. A provisioner that cannot answer, or a probe that fails, refuses
// too: the tenant is kept rather than destroyed unseen.
func (m *DefaultTenantManager) checkTenantDatabaseEmpty(ctx context.Context, tenantID string) error {
	if m.provisioner == nil {
		return nil
	}
	prober, ok := m.provisioner.(TenantDataProber)
	if !ok {
		return &SelfRegistrationTenantHoldsDataError{TenantID: tenantID, What: "unverifiable tenant database"}
	}
	holds, err := prober.TenantHoldsData(ctx, tenantID)
	if err != nil {
		return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DiscardSelfRegistration", "failed to probe tenant database")
	}
	if holds {
		return &SelfRegistrationTenantHoldsDataError{TenantID: tenantID, What: "database rows"}
	}
	return nil
}

// tenantAppIndexCounter counts a tenant's application index entries,
// including any whose record cannot be read.
type tenantAppIndexCounter interface {
	CountTenantAppIndex(ctx context.Context, tenantID string) (int, error)
}

// RecordSelfRegistrant writes userID as the registrant of registration
// registrationID. It is refused when the record carries another registration,
// a claim, or a different registrant.
func (m *DefaultTenantManager) RecordSelfRegistrant(ctx context.Context, tenantID, registrationID string, userID uint64) error {
	fencer, err := m.selfRegistrationFencer(tenantID)
	if err != nil {
		return err
	}
	_, err = fencer.swapSelfRegistration(ctx, tenantID, registrantCheck(registrationID, userID), func(t Tenant) Tenant {
		reg := *t.SelfRegistration
		reg.RegistrantID = userID
		t.SelfRegistration = &reg
		return t
	})
	return err
}

// registrantCheck accepts an unclaimed record of registration registrationID
// that records no registrant, or already records userID.
func registrantCheck(registrationID string, userID uint64) func(*Tenant) error {
	return func(t *Tenant) error {
		cur := t.SelfRegistration
		if cur == nil || registrationID == "" || cur.ID != registrationID {
			return &SelfRegistrationClaimError{TenantID: t.ID, Reason: SelfRegistrationClaimFinished}
		}
		if cur.State != "" || (cur.RegistrantID != 0 && cur.RegistrantID != userID) {
			return &SelfRegistrationClaimError{TenantID: t.ID, Reason: SelfRegistrationClaimLost, HeldBy: cur.State, LeaseUntil: cur.LeaseUntil}
		}
		return nil
	}
}

// CommitSelfRegistrationDiscard records the registration as discarded under
// the caller's fence and removes nothing. It changes only the state, so the
// fence stays valid and the discard can be committed again by the same
// holder; a fence whose claim was taken over is refused with
// SelfRegistrationClaimLost.
func (m *DefaultTenantManager) CommitSelfRegistrationDiscard(ctx context.Context, tenantID string, fence SelfRegistrationFence) error {
	fencer, err := m.selfRegistrationFencer(tenantID)
	if err != nil {
		return err
	}
	_, err = fencer.swapSelfRegistration(ctx, tenantID, fenceCheck(fence, SelfRegistrationDiscarding, SelfRegistrationDiscarded), func(t Tenant) Tenant {
		reg := *t.SelfRegistration
		reg.State = SelfRegistrationDiscarded
		t.SelfRegistration = &reg
		return t
	})
	return err
}

// AddSettingsObserver registers an observer notified after each successful
// UpdateTenant. Call during server init before the manager is used
// concurrently.
func (m *DefaultTenantManager) AddSettingsObserver(obs TenantSettingsObserver) {
	if obs == nil {
		return
	}
	m.settingsObservers = append(m.settingsObservers, obs)
}

// NewDefaultTenantManager creates a new default tenant manager with the provided storage backend.
func NewDefaultTenantManager(storage TenantStorage) *DefaultTenantManager {
	return &DefaultTenantManager{
		storage: storage,
	}
}

// CreateTenant creates a new tenant with the specified options.
// It validates the tenant ID, generates one if not provided, and initializes
// default settings and quotas. The existence check is only a fast path: the
// stored create is decided once by the store, so of concurrent creates of
// one id exactly one succeeds and every other caller gets ErrAlreadyExists.
// A create of a caller-supplied ID that a qrdb leader election interrupts
// keeps the ID: the same request sent again finishes it (TenantProvisioning).
func (m *DefaultTenantManager) CreateTenant(ctx context.Context, opts CreateTenantOptions) (*Tenant, error) {
	// Validate required fields
	if opts.Name == "" {
		return nil, dberrors.InvalidInput("iam.CreateTenant", "tenant name is required")
	}

	if err := validateTenantSettings("iam.CreateTenant", opts.Settings); err != nil {
		return nil, err
	}

	// Generate or validate tenant ID
	tenantID := opts.ID
	idGenerated := opts.ID == ""
	if tenantID == "" {
		var err error
		tenantID, err = generateTenantIDString()
		if err != nil {
			return nil, dberrors.Wrapf(err, dberrors.ErrInternal, "iam.CreateTenant", "failed to generate tenant ID")
		}
	} else {
		if err := validateTenantIDPattern(tenantID); err != nil {
			return nil, err
		}
	}

	// Initialize default settings if not provided
	settings := TenantSettings{}
	if opts.Settings != nil {
		settings = *opts.Settings
	}
	settings.syncMFARequired()

	// Initialize default BaaS-layer IAM quotas if not provided.
	// Engine-level quotas (users, roles, storage) are set on qrdb's TenantServicer.
	quotas := TenantQuotas{
		MaxPolicies: 1000,
		MaxApps:     100,
	}
	if opts.Quotas != nil {
		quotas = *opts.Quotas
	}

	// Create tenant object
	now := time.Now()
	tenant := &Tenant{
		ID:               tenantID,
		Name:             opts.Name,
		Settings:         settings,
		Quotas:           quotas,
		Created:          now,
		Updated:          now,
		SelfRegistration: opts.SelfRegistration,
	}

	if _, ok := m.qrdbProvisioner.(QRDBTenantProber); ok && !idGenerated {
		// In one pass, a leader election would retire the caller's ID.
		if err := m.refuseUnguardedStore("iam.CreateTenant", tenantID); err != nil {
			return nil, err
		}
	}
	creation := m.resumableCreation(tenant, opts)
	exists, err := m.storage.TenantExists(ctx, tenantID)
	if err != nil {
		return nil, dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CreateTenant", "failed to check tenant existence")
	}
	switch {
	case creation != nil:
		// An existing record is refused there unless it is unfinished.
		tenant, err = creation.run(ctx, exists)
	case exists:
		err = tenantAlreadyExistsError(tenantID)
	default:
		err = m.createWithRollback(ctx, tenant, opts, idGenerated)
	}
	if err != nil {
		return nil, err
	}

	// The tenant now exists and is fully seeded. Observers follow it through
	// even when the caller has gone, and cannot undo it.
	if len(m.createdObservers) > 0 {
		observerCtx := context.WithoutCancel(ctx)
		for _, observer := range m.createdObservers {
			observer.TenantCreated(observerCtx, tenantID)
		}
	}

	return tenant, nil
}

// createWithRollback creates tenant in one pass and undoes it on any failure.
// It serves generated IDs, which a retry does not reuse, and wirings that
// cannot resume a creation (see resumableCreation).
func (m *DefaultTenantManager) createWithRollback(ctx context.Context, tenant *Tenant, opts CreateTenantOptions, idGenerated bool) error {
	tenantID := tenant.ID

	// Engine-side provisioning: create the tenant in the qrdb engine FIRST
	// so the per-tenant barrier, DEK, and quota are initialised before any
	// BaaS-layer state is written. On failure the entire creation is aborted.
	if m.qrdbProvisioner != nil {
		if err := m.qrdbProvisioner.CreateTenant(ctx, tenantID, opts.Name, string(opts.IsolationType)); err != nil {
			return mapQRDBTenantError("iam.CreateTenant.provision", err)
		}
		if op, err := m.configureEngineTenant(ctx, tenantID, opts); err != nil {
			rbCtx, cancel := rollbackContext(ctx)
			defer cancel()
			rollback := m.deleteEngineTenantWithLeaderRetry(rbCtx, tenantID)
			return joinIntoQBError(mapQRDBTenantError(op, err), m.createRollbackMarker(tenantID, idGenerated, err, rollback))
		}
	}

	// Store the tenant in the BaaS-layer IAM storage.
	// A qrdb leader election is retried like the seed steps: the write
	// either landed or did not, and a retried write that finds the record
	// (ErrAlreadyExists) is not a leader loss, so it returns at once.
	if err := m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		return m.storage.CreateTenant(ctx, tenant)
	}); err != nil {
		// Another caller created this id between the check above and this
		// create, and the store's create decided for it. The engine-side
		// tenant is that caller's, so it is left in place.
		var qe *dberrors.QBError
		if errors.As(err, &qe) && qe.Code == dberrors.ErrAlreadyExists {
			return tenantAlreadyExistsError(tenantID)
		}
		// Roll back the engine-side tenant creation on BaaS storage failure.
		rbCtx, cancel := rollbackContext(ctx)
		defer cancel()
		var rollback error
		if m.qrdbProvisioner != nil {
			rollback = m.deleteEngineTenantWithLeaderRetry(rbCtx, tenantID)
		}
		return dberrors.Wrapf(errors.Join(err, m.createRollbackMarker(tenantID, idGenerated, err, rollback)), dberrors.ErrStorage, "iam.CreateTenant", "failed to create tenant")
	}

	if undo, msg, err := m.provisionTenantContents(ctx, tenantID, false); err != nil {
		rbCtx, cancel := rollbackContext(ctx)
		defer cancel()
		rollback := m.undoCreate(rbCtx, tenantID, undo)
		return dberrors.Wrapf(errors.Join(err, m.createRollbackMarker(tenantID, idGenerated, err, rollback)), dberrors.ErrInternal, "iam.CreateTenant", msg)
	}
	return nil
}

// configureEngineTenant applies the caller's engine quota overrides (e.g. an
// operator wiring plan-tier limits) and entitlement overrides (isolation
// tiers, dedicated raft, WAL features, barrier modes) to a created engine
// tenant. On failure it returns the operation that failed with its raw error.
func (m *DefaultTenantManager) configureEngineTenant(ctx context.Context, tenantID string, opts CreateTenantOptions) (op string, err error) {
	if opts.EngineQuotas != nil {
		if err := m.qrdbProvisioner.UpdateQuotas(ctx, tenantID, *opts.EngineQuotas); err != nil {
			return "iam.CreateTenant.quotas", err
		}
	}
	if opts.EngineEntitlements != nil {
		if err := m.qrdbProvisioner.UpdateEntitlements(ctx, tenantID, *opts.EngineEntitlements); err != nil {
			return "iam.CreateTenant.entitlements", err
		}
	}
	return "", nil
}

// undoStep undoes one finished step of a tenant creation.
type undoStep func(context.Context) error

// undoContents returns the undo step of each content of a tenant that its
// deletion would not remove, in the order provisionTenantContents makes them:
// its database, its DEK, its built-in roles and its prompt set. A content with
// no provisioner configured has a step that does nothing.
func (m *DefaultTenantManager) undoContents(tenantID string) []undoStep {
	return []undoStep{
		func(ctx context.Context) error {
			if m.provisioner == nil {
				return nil
			}
			return m.provisioner.DeprovisionTenant(ctx, tenantID)
		},
		func(ctx context.Context) error {
			if m.dekProvisioner == nil {
				return nil
			}
			return m.dekProvisioner.DeprovisionDEK(ctx, tenantID)
		},
		func(ctx context.Context) error {
			if m.roleSeeder == nil {
				return nil
			}
			return m.roleSeeder.DeleteBuiltInRoles(ctx, tenantID)
		},
		func(ctx context.Context) error {
			purger, ok := m.promptSeeder.(TenantPromptPurger)
			if !ok {
				return nil
			}
			return purger.PurgeTenant(ctx, tenantID)
		},
	}
}

// provisionTenantContents fills a tenant whose record is stored: its database,
// its DEK, its built-in roles and its prompt set. On failure it returns the
// undo steps of what was made, in the order it was made, and a message naming
// the step that failed. For a resumed creation those are the steps of every
// content, because an earlier call may have made any of them.
func (m *DefaultTenantManager) provisionTenantContents(ctx context.Context, tenantID string, resumed bool) (undo []undoStep, msg string, err error) {
	steps := m.undoContents(tenantID)
	if resumed {
		undo = steps
	}
	made := func(n int) {
		if !resumed {
			undo = steps[:n:n]
		}
	}
	// A seeder of a resumable creation leaves what a failed seed wrote.
	partial := func(n int) {
		if tenantcleanup.CallerCleansUp(ctx) {
			made(n)
		}
	}
	if m.provisioner != nil {
		if err := m.provisioner.ProvisionTenant(ctx, tenantID); err != nil {
			return undo, "failed to provision tenant database", err
		}
	}
	made(1)
	if m.dekProvisioner != nil {
		if err := m.dekProvisioner.ProvisionDEK(ctx, tenantID); err != nil {
			return undo, "failed to provision tenant DEK", err
		}
	}
	made(2)

	// Seed the built-in roles. A tenant with no roles cannot hold a user:
	// every CreateUser that asks for authority names a role, and a name that
	// resolves to nothing fails the create. Seeding is therefore part of
	// creating the tenant, not a follow-up the operator is expected to know
	// about, and a seeding failure fails the whole creation rather than
	// leaving behind a tenant nothing can be provisioned into.
	if m.roleSeeder != nil {
		// Why roles of a failed attempt could not be removed. It counts only
		// when the seed finally fails: a later attempt accepts the canonical
		// roles it finds.
		var leftover []error
		if err := m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
			err := m.roleSeeder.SeedBuiltInRoles(ctx, tenantID)
			var cleanupErr *RoleSeedCleanupError
			if errors.As(err, &cleanupErr) {
				leftover = append(leftover, cleanupErr.Cleanup)
			}
			return err
		}); err != nil {
			partial(3)
			undo = append(undo, func(context.Context) error { return errors.Join(leftover...) })
			return undo, "failed to seed tenant built-in roles", err
		}
	}
	made(3)

	// Seed the tenant's prompt set. Outside a resumable creation the seeder
	// deletes its own writes when it fails, so undoing the steps above leaves
	// nothing behind. A tenant whose prompts could not be copied is refused
	// rather than created half configured, the same reasoning as the roles
	// above.
	if m.promptSeeder != nil {
		if err := m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
			return m.promptSeeder.SeedTenant(ctx, tenantID)
		}); err != nil {
			partial(4)
			return undo, "failed to seed tenant prompt set", err
		}
	}
	return undo, "", nil
}

// tenantAlreadyExistsError is the error CreateTenant returns when tenantID
// is taken, whether its existence check or the stored create found it.
func tenantAlreadyExistsError(tenantID string) error {
	return &dberrors.QBError{
		Code: dberrors.ErrAlreadyExists,
		Op:   "iam.CreateTenant",
		Err:  &IAMMessageError{Message: "tenant already exists: " + tenantID},
		Context: map[string]interface{}{
			"tenant_id": tenantID,
		},
	}
}

// rollbackContext returns the context a failed creation's rollback runs on:
// ctx's values without its cancellation, bounded by tenantRollbackTimeout.
func rollbackContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), tenantRollbackTimeout)
}

// undoCreate undoes a failed creation, innermost step first: the undo steps,
// the tenant record, then the engine tenant. Every step is attempted; the
// failures are returned joined so the caller reports a tenant left partly
// provisioned instead of hiding it. A step that finds nothing to remove is
// done: a resumed creation undoes contents that may never have been made.
func (m *DefaultTenantManager) undoCreate(ctx context.Context, tenantID string, undo []undoStep) error {
	var errs []error
	for _, step := range slices.Backward(undo) {
		errs = append(errs, unlessGone(step(ctx)))
	}
	errs = append(errs, unlessGone(m.deleteTenantRecord(ctx, tenantID)))
	if m.qrdbProvisioner != nil {
		errs = append(errs, unlessGone(m.deleteEngineTenantWithLeaderRetry(ctx, tenantID)))
	}
	return errors.Join(errs...)
}

// deleteTenantRecord deletes the tenant record during a create rollback,
// retrying a leader loss as deleteEngineTenantWithLeaderRetry does.
func (m *DefaultTenantManager) deleteTenantRecord(ctx context.Context, tenantID string) error {
	return m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		return m.storage.DeleteTenant(ctx, tenantID)
	})
}

// TenantRollbackError reports that undoing a failed tenant creation itself
// failed, so the tenant's record or engine state may survive. A caller must
// treat it as terminal: replaying the creation can meet the leftover tenant.
// Unwrap returns the rollback failure.
type TenantRollbackError struct {
	TenantID string
	Err      error
}

// Error implements error.
func (e *TenantRollbackError) Error() string {
	return "rollback of tenant " + e.TenantID + " failed: " + e.Err.Error()
}

// Unwrap returns the rollback failure.
func (e *TenantRollbackError) Unwrap() error {
	return e.Err
}

// ReplayUnsafe reports true: the tenant the rollback failed to remove may
// survive, so a replayed creation would meet it.
func (e *TenantRollbackError) ReplayUnsafe() bool { return true }

// OperatorDetail names the tenant and the rollback failure for the server log.
func (e *TenantRollbackError) OperatorDetail() string {
	return "rollback of tenant " + e.TenantID + " failed: " + e.Err.Error()
}

// TenantIDRetiredError reports that the rollback of a failed tenant creation
// deleted the engine tenant, which retires its ID for good: a replay of the
// same creation cannot succeed and needs a new tenant ID. Callers must treat
// it as terminal. Unwrap returns the failure that aborted the creation.
type TenantIDRetiredError struct {
	TenantID string
	Cause    error
}

// Error implements error.
func (e *TenantIDRetiredError) Error() string {
	return "tenant ID " + e.TenantID + " was retired by the rollback of a failed creation; a new tenant ID is needed"
}

// Unwrap returns the failure that aborted the creation.
func (e *TenantIDRetiredError) Unwrap() error {
	return e.Cause
}

// ReplayUnsafe reports true: the retired ID can never be created again.
func (e *TenantIDRetiredError) ReplayUnsafe() bool { return true }

// TenantEngineCleanupError reports that DeleteTenant could not delete the
// tenant's qrdb engine tenant. Its record stays, marked
// TenantProvisioningDeleting, which refuses the tenant like an unfinished
// creation (on a store that cannot swap a record, the record is already
// gone). The deletion is never advertised as retryable, whatever Err is: an
// operator repeats the DELETE, which continues from the mark. Err is carried
// for the operator; it is kept out of Error so engine internals stay
// unnamed.
type TenantEngineCleanupError struct {
	TenantID string
	Err      error
}

func (e *TenantEngineCleanupError) Error() string {
	return "the engine tenant of tenant " + e.TenantID + " was not deleted; repeat the delete"
}

// Unwrap returns the engine deletion failure.
func (e *TenantEngineCleanupError) Unwrap() error { return e.Err }

// OperatorDetail names the tenant and the engine deletion failure for the
// server log.
func (e *TenantEngineCleanupError) OperatorDetail() string {
	cause := "unknown error"
	if e.Err != nil {
		cause = e.Err.Error()
	}
	return "engine cleanup of tenant " + e.TenantID + " failed: " + cause
}

// ReplayUnsafe reports true: the tenant is already partly destroyed, so
// repeating the DELETE is an operator's decision and not an automatic retry.
func (e *TenantEngineCleanupError) ReplayUnsafe() bool { return true }

var _ ReplayUnsafe = (*TenantEngineCleanupError)(nil)
var _ OperatorDetail = (*TenantEngineCleanupError)(nil)

// createRollbackMarker returns what a creation that failed with cause after
// its first write must carry about its rollback: a *TenantRollbackError when
// the rollback failed, a *TenantIDRetiredError when it deleted the engine
// tenant of a caller-supplied ID, and nil when it cleanly undid writes a
// replay can redo. A replay of a creation whose ID was generated asks for a
// fresh ID, so a clean rollback leaves it replayable even when the engine
// tenant was deleted.
func (m *DefaultTenantManager) createRollbackMarker(tenantID string, idGenerated bool, cause, rollback error) error {
	if rollback != nil {
		return &TenantRollbackError{TenantID: tenantID, Err: rollback}
	}
	if m.qrdbProvisioner != nil && !idGenerated {
		return &TenantIDRetiredError{TenantID: tenantID, Cause: cause}
	}
	return nil
}

// joinIntoQBError attaches marker to err's *dberrors.QBError, so the error
// keeps its code while carrying the marker. The marker rides on a
// markedError: it is reachable by errors.As, errors.Is and IsReplayUnsafe but
// adds nothing to the error text, so a request-class refusal (e.g. a 403
// entitlement) keeps its public reason and the rollback detail reaches the
// operator only (OperatorDetails). A nil marker leaves err as is.
func joinIntoQBError(err, marker error) error {
	if marker == nil {
		return err
	}
	var qbErr *dberrors.QBError
	if errors.As(err, &qbErr) {
		qbErr.Err = &markedError{err: qbErr.Err, marker: marker}
		return err
	}
	return &markedError{err: err, marker: marker}
}

// markedError carries marker beside err without changing err's text.
type markedError struct {
	err    error
	marker error
}

// Error returns err's text only.
func (e *markedError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}

// Unwrap returns both err and the marker.
func (e *markedError) Unwrap() []error { return []error{e.err, e.marker} }

// GetTenant retrieves a tenant by ID. A tenant whose creation has not finished
// is refused with *TenantUnfinishedError.
func (m *DefaultTenantManager) GetTenant(ctx context.Context, id string) (*Tenant, error) {
	tenant, err := m.loadTenant(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := refuseUnfinished(ctx, "iam.GetTenant", tenant); err != nil {
		return nil, err
	}

	return tenant, nil
}

// tenantModifier is the capability of a TenantStorage that applies change to
// the stored tenant and stores the result in one atomic step, so two calls at
// the same time keep each other's changes. change may run more than once, each
// time on a fresh copy, and must not call the storage. It cannot change
// SelfRegistration or Provisioning.
type tenantModifier interface {
	ModifyTenant(ctx context.Context, id string, change func(*Tenant)) (*Tenant, error)
}

// modifyTenant applies change to the stored tenant and returns the result. A
// storage without the tenantModifier capability gets a read and an update,
// which another writer can come between.
func (m *DefaultTenantManager) modifyTenant(ctx context.Context, id string, change func(*Tenant)) (*Tenant, error) {
	if storage, ok := m.storage.(tenantModifier); ok {
		return storage.ModifyTenant(ctx, id, change)
	}
	current, err := m.storage.GetTenant(ctx, id)
	if err != nil {
		return nil, err
	}
	next := *current
	change(&next)
	if err := m.storage.UpdateTenant(ctx, &next); err != nil {
		return nil, err
	}
	return &next, nil
}

// UpdateTenant updates an existing tenant with the specified options.
func (m *DefaultTenantManager) UpdateTenant(ctx context.Context, id string, opts UpdateTenantOptions) (*Tenant, error) {
	if err := validateTenantIDPattern(id); err != nil {
		return nil, err
	}
	if err := validateTenantSettings("iam.UpdateTenant", opts.Settings); err != nil {
		return nil, err
	}

	if err := opts.SettingsUpdate.validate("iam.UpdateTenant"); err != nil {
		return nil, err
	}

	// A missing tenant is reported before a bad name.
	if _, err := m.GetTenant(ctx, id); err != nil {
		return nil, err
	}
	if opts.Name != nil && *opts.Name == "" {
		return nil, dberrors.InvalidInput("iam.UpdateTenant", "tenant name cannot be empty")
	}

	// The changes are applied to the record the storage swaps, so an update
	// that runs at the same time keeps its own changes.
	tenant, err := m.modifyTenant(ctx, id, func(stored *Tenant) {
		setIfPresent(&stored.Name, opts.Name)
		setIfPresent(&stored.Settings, opts.Settings)
		opts.SettingsUpdate.applyTo(&stored.Settings)
		stored.Settings.syncMFARequired()
		setIfPresent(&stored.Quotas, opts.Quotas)
		stored.Updated = time.Now()
	})
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, NewTenantNotFoundError(id)
		}
		return nil, dberrors.Wrapf(err, dberrors.ErrStorage, "iam.UpdateTenant", "failed to update tenant")
	}

	// Notify per-tenant settings caches (WebAuthn RP service, OIDC signing key)
	// so they rebuild from the new settings on next access.
	for _, obs := range m.settingsObservers {
		obs.OnTenantSettingsChanged(id)
	}

	return tenant, nil
}

// DeleteTenant removes a tenant, finished or not. An ID without a catalog
// record is not found, even when the engine holds it. Before anything is
// touched the record must prove that the engine tenant is the tenant's: an
// unfinished creation that never owned one leaves only its record, and only
// that goes. Otherwise the record is marked TenantProvisioningDeleting first
// and goes last: a DELETE that failed part way, for example in its engine
// cleanup (*TenantEngineCleanupError), can be repeated until nothing is left.
// The mark holds the record for this DELETE, on every node: another one is a
// conflict until this one returns or its lease runs out. A store whose backend
// lacks a conditional record write is refused before anything is touched.
func (m *DefaultTenantManager) DeleteTenant(ctx context.Context, id string) error {
	if err := validateTenantIDPattern(id); err != nil {
		return err
	}

	return m.deprovisionTenant(ctx, id)
}

// deprovisionTenant removes the tenant with its users. DeleteTenant and the
// fenced DiscardSelfRegistration share deprovisionTenantWith.
func (m *DefaultTenantManager) deprovisionTenant(ctx context.Context, id string) error {
	return m.deprovisionTenantWith(ctx, id, deprovisionOptions{sweepUsers: true})
}

// deprovisionOptions shapes one tenant removal.
type deprovisionOptions struct {
	// sweepUsers deprovisions every user the tenant holds first. The
	// self-registration discard leaves it off: it removed its one account
	// itself and must never remove anyone else's.
	sweepUsers bool
	// beforeDestroy, when set, runs before the record is marked deleting; an
	// error stops the removal with nothing changed. A repeated removal, whose
	// record is already marked deleting, skips it.
	beforeDestroy func() error
	// fence, when set, must accept the record when it is marked deleting.
	fence func(*Tenant) error
}

// deprovisionTenantWith removes the tenant id: it proves what the tenant owns,
// checks what can refuse the removal, marks the record deleting, and then
// removes the users, prompts, built-in roles of an unfinished creation, what
// the tenant's own store holds, DEK, database, engine tenant, what the catalog
// holds of it, and the record.
func (m *DefaultTenantManager) deprovisionTenantWith(ctx context.Context, id string, opts deprovisionOptions) error {
	// An ID without a catalog record is not found, even when the engine holds
	// it: a tenant made through the engine's own tenant API is not IAM's.
	record, err := m.loadTenant(ctx, id)
	if err != nil {
		return err
	}
	// A creation that is still running holds its record: nothing is removed.
	if err := m.refuseRunningCreation(record); err != nil {
		return err
	}
	if err := m.refuseRunningDeletion(record, ""); err != nil {
		return err
	}
	if err := m.refuseUnguardedStore("iam.DeleteTenant", id); err != nil {
		return err
	}
	if !m.swapsTenants() {
		return m.deprovisionUnmarked(ctx, record, opts)
	}

	owned, err := m.ownsContents(ctx, record)
	if err != nil {
		return dberrors.Wrapf(err, dberrors.ErrInternal, "iam.DeleteTenant", "failed to check whose engine tenant the ID names")
	}
	if !owned {
		// The creation made no contents: it makes them only after its record
		// says that it owns the engine tenant.
		return m.removeUnownedRecord(ctx, record, opts.fence)
	}

	d := &tenantDeletion{m: m, id: id}
	if p := record.Provisioning; p != nil {
		d.tolerant = p.State == TenantProvisioningDeleting || p.State == TenantProvisioningRollingBack
	}
	// Whatever can refuse the removal without changing anything does so
	// before the mark. Each part of the sweep lists again, under the mark. An
	// emptied tenant has no user left, and its store may not open any more.
	if opts.sweepUsers && m.userStorage != nil && !emptied(record) {
		if _, err := d.listUsers(ctx); err != nil {
			return err
		}
	}
	if opts.beforeDestroy != nil && (record.Provisioning == nil || record.Provisioning.State != TenantProvisioningDeleting) {
		if err := opts.beforeDestroy(); err != nil {
			return err
		}
	}
	if err := d.mark(ctx, record, opts.fence); err != nil {
		return err
	}
	return d.run(ctx, opts.sweepUsers)
}

// deprovisionUnmarked removes a tenant from a TenantStorage that has no
// conditional record writes at all, which neither storage of this package is:
// the contents, the record, then the engine tenant LAST so the
// per-tenant barrier and DEK are destroyed after BaaS-layer state is gone.
func (m *DefaultTenantManager) deprovisionUnmarked(ctx context.Context, record *Tenant, opts deprovisionOptions) error {
	id, mark := record.ID, record.Provisioning
	unfinished := mark != nil
	deleting := unfinished && mark.State == TenantProvisioningDeleting
	// A DELETE that already started, and a creation's rollback, may have
	// removed any step's object, so a step that finds nothing is done. A
	// finished tenant's first DELETE stays fail-closed.
	d := &tenantDeletion{m: m, id: id, tolerant: deleting || (unfinished && mark.State == TenantProvisioningRollingBack)}
	if opts.sweepUsers {
		if err := d.sweepUsers(ctx); err != nil {
			return err
		}
	}
	if opts.beforeDestroy != nil && !deleting {
		if err := opts.beforeDestroy(); err != nil {
			return err
		}
	}
	if err := d.purgePrompts(ctx); err != nil {
		return err
	}
	d.tolerant = unfinished // the creation may have stopped before the rest
	if err := d.deleteDEK(ctx); err != nil {
		return err
	}
	if err := d.deleteDatabase(ctx); err != nil {
		return err
	}
	if err := m.deleteRecord(ctx, id); err != nil {
		return err
	}
	if m.qrdbProvisioner != nil {
		if err := d.gone(m.qrdbProvisioner.DeleteTenant(ctx, id)); err != nil {
			return engineCleanupFailed(id, err)
		}
	}
	return nil
}

// engineCleanupFailed is the answer of a DELETE whose engine step failed.
func engineCleanupFailed(id string, err error) error {
	return dberrors.Wrapf(&TenantEngineCleanupError{TenantID: id, Err: err},
		dberrors.ErrInternal, "iam.DeleteTenant", "qrdb engine tenant deletion failed")
}

// errTenantRemoved says that another DELETE finished a removal.
var errTenantRemoved = errors.New("iam: the tenant's record is gone")

// tenantDeletion is one call's removal of the tenant id.
type tenantDeletion struct {
	m  *DefaultTenantManager
	id string
	// token is this call's own, carried by the record's deleting mark as its
	// Attempt. It is empty for a store that cannot mark a record.
	token string
	// tolerant takes a step that finds nothing to remove for done.
	tolerant bool
	// repeated is set when the record already had a mark: an unfinished
	// creation, or an earlier DELETE.
	repeated bool
	// emptied is set when an earlier DELETE emptied the tenant's own store.
	emptied bool
}

// gone returns err, or nil when d accepts that the object was not there.
func (d *tenantDeletion) gone(err error) error {
	if d.tolerant {
		return unlessGone(err)
	}
	return err
}

// mark swaps the record to the deleting mark with this call's own token, while
// fence, when set, still accepts it and it is still the tenant that loaded
// was read from. The token ends the ownership of every earlier DELETE whose
// lease ran out, and no creation can write into the record again. The engine
// tenant is the tenant's: that was proven before.
func (d *tenantDeletion) mark(ctx context.Context, loaded *Tenant, fence func(*Tenant) error) error {
	m, id := d.m, d.id
	token, err := xkms.Rand(16)
	if err != nil {
		return dberrors.Wrapf(err, dberrors.ErrInternal, "iam.DeleteTenant", "failed to generate the deletion token")
	}
	d.token = hex.EncodeToString(token)
	// The lease is checked again here: this is the check that counts, since a
	// retry may have taken the creation over since the record was read.
	check := func(t *Tenant) error {
		if fence != nil {
			if err := fence(t); err != nil {
				return err
			}
		}
		if err := m.refuseRunningCreation(t); err != nil {
			return err
		}
		if err := m.refuseRunningDeletion(t, d.token); err != nil {
			return err
		}
		if !sameTenantRecord(loaded, t) {
			return deletionTakenOver(id)
		}
		return nil
	}
	next := func(t Tenant) Tenant {
		mark := TenantProvisioning{
			State: TenantProvisioningDeleting, Attempt: d.token, EngineOwned: true,
			LeaseUntil: m.clock().Add(tenantCreationLease),
		}
		if p := t.Provisioning; p != nil {
			mark.Engine = p.Engine
			mark.Emptied = emptied(&t)
			// A swap that landed and lost its answer meets its own mark.
			d.repeated = d.repeated || p.Attempt != d.token
		}
		d.emptied = mark.Emptied
		t.Provisioning = &mark
		return t
	}
	fencer, ok := m.storage.(selfRegistrationFenceStorage)
	if !ok {
		return &SelfRegistrationClaimError{TenantID: id, Reason: SelfRegistrationClaimUnsupported}
	}
	err = m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		_, err := fencer.swapSelfRegistration(ctx, id, check, next)
		return err
	})
	var claim *SelfRegistrationClaimError
	switch {
	case err == nil:
		d.tolerant = d.repeated
		return nil
	case fence == nil && errors.As(err, &claim) && claim.Reason == SelfRegistrationClaimFinished:
		return NewTenantNotFoundError(id) // the record is gone
	case errors.As(err, &claim), isDeletionRefusal(err):
		return err
	}
	return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DeleteTenant", "failed to mark the tenant deleting")
}

// run removes the marked tenant. Each step runs under a lease that it takes
// first and ends before (see bounded): no other DELETE can finish the removal,
// and no creation can reuse the ID, while a step still writes. The tenant's own
// store goes before the key, the database and the engine tenant that it is read
// with. Everything after the users reads what the record names, so the record
// goes last. A failed step gives the lease up, so the DELETE can be repeated.
func (d *tenantDeletion) run(ctx context.Context, sweepUsers bool) error {
	var steps []func(context.Context) error
	add := func(step func(context.Context) error) {
		steps = append(steps, func(ctx context.Context) error { return d.bounded(ctx, step) })
	}
	// The store of an emptied tenant may not open any more.
	if !d.emptied {
		if sweepUsers {
			steps = append(steps, d.sweepUsers)
		}
		add(d.purgePrompts)
		if d.repeated {
			add(d.deleteBuiltInRoles)
		}
		add(d.cascade(cascadeTenantStore))
		add(d.markEmptied)
	}
	add(d.deleteDEK)
	add(d.deleteDatabase)
	add(d.deleteEngineTenant)
	if d.m.qrdbProvisioner == nil {
		add(d.cascade(cascadeTenantPolicies))
	}
	// A removal cut off between the last cascade and the record leaves a
	// tenant marked deleting that has no policy left. That is accepted: its
	// users, its database and its engine tenant are already gone.
	add(d.cascade(cascadeCatalog))
	add(d.removeRecord)
	for _, step := range steps {
		err := step(ctx)
		if err == nil {
			continue
		}
		// A step can fail because another DELETE took this one over.
		if heldErr := d.held(ctx); errors.Is(heldErr, errTenantRemoved) || isDeletionRefusal(heldErr) {
			err = heldErr
		}
		if errors.Is(err, errTenantRemoved) {
			return nil
		}
		d.release(ctx, err)
		return err
	}
	return nil
}

// bounded runs step while this call holds the record: it renews the lease
// first, and step's context ends tenantLateWriteGrace before the lease does.
func (d *tenantDeletion) bounded(ctx context.Context, step func(context.Context) error) error {
	if d.token != "" {
		if err := d.lease(ctx, func(time.Time) time.Time { return d.m.clock().Add(tenantCreationLease) }); err != nil {
			return err
		}
	}
	stepCtx, cancel := context.WithTimeout(ctx, tenantCreationTimeout)
	defer cancel()
	return step(stepCtx)
}

// lease moves the end of this call's lease, while the record carries its token.
func (d *tenantDeletion) lease(ctx context.Context, until func(time.Time) time.Time) error {
	return d.update(ctx, func(p *TenantProvisioning) { p.LeaseUntil = until(p.LeaseUntil) })
}

// markEmptied records that the tenant's own store is emptied, while the record
// carries this call's token.
func (d *tenantDeletion) markEmptied(ctx context.Context) error {
	return d.update(ctx, func(p *TenantProvisioning) { p.Emptied = true })
}

// update changes the deleting mark, while the record carries this call's token.
func (d *tenantDeletion) update(ctx context.Context, change func(*TenantProvisioning)) error {
	storage, err := d.m.recordStorage(d.id)
	if err != nil {
		return err
	}
	err = d.m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		_, err := storage.swapSelfRegistration(ctx, d.id, d.holds, func(t Tenant) Tenant {
			p := *t.Provisioning
			change(&p)
			t.Provisioning = &p
			return t
		})
		return err
	})
	var claim *SelfRegistrationClaimError
	if errors.As(err, &claim) && claim.Reason == SelfRegistrationClaimFinished {
		return errTenantRemoved
	}
	return err
}

// release gives the lease up after the removal stopped with cause. Without an
// engine the ID can be created again, so when a write of the failed step may
// still land, the lease ends only tenantLateWriteGrace from now. When this
// write fails too, the lease runs out by itself.
func (d *tenantDeletion) release(ctx context.Context, cause error) {
	rbCtx, cancel := rollbackContext(ctx)
	defer cancel()
	var end time.Time
	if d.m.qrdbProvisioner == nil && (IsLeaderLoss(cause) || endedContext(cause)) {
		end = d.m.clock().Add(tenantLateWriteGrace)
	}
	_ = d.lease(rbCtx, func(was time.Time) time.Time {
		if was.Before(end) {
			return was
		}
		return end
	})
}

// held returns nil while the record carries this call's token, a conflict when
// another request has the record, and errTenantRemoved when it is gone.
func (d *tenantDeletion) held(ctx context.Context) error {
	if d.token == "" {
		return nil
	}
	err := d.m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		t, err := d.m.loadTenant(ctx, d.id)
		if err != nil {
			return err
		}
		return d.holds(t)
	})
	if dberrors.IsNotFound(err) {
		return errTenantRemoved
	}
	return err
}

// holds refuses a record that does not carry this call's token.
func (d *tenantDeletion) holds(t *Tenant) error {
	if t.Provisioning == nil || t.Provisioning.Attempt != d.token {
		return deletionTakenOver(d.id)
	}
	return nil
}

// tenantUserPage is how many users of a tenant a removal lists at once.
const tenantUserPage = 1000

// listUsers returns the first page of the tenant's users.
func (d *tenantDeletion) listUsers(ctx context.Context) ([]*User, error) {
	users, err := d.m.userStorage.ListUsers(ctx, d.id, ListOptions{Limit: tenantUserPage})
	if err = d.gone(err); err != nil {
		return nil, dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DeleteTenant", "failed to list tenant users for deprovision")
	}
	return users, nil
}

// sweepUsers deprovisions the tenant's users through the routed (qrdb-backed)
// user store so each user's broker profile and IDMap records are purged, state
// that the storage cascade does not reach. It pages until the listing is
// drained and fails the removal on any per-user error (fail-closed, like the
// DEK, database and engine steps). Each page is bounded by a lease of its own.
func (d *tenantDeletion) sweepUsers(ctx context.Context) error {
	if d.m.userStorage == nil {
		return nil
	}
	for more := true; more; {
		if err := d.bounded(ctx, func(ctx context.Context) error {
			users, err := d.listUsers(ctx)
			// DeleteUser removes the listed records, so the next page reads
			// the new head of the list (Offset stays 0). A page shorter than
			// the limit means no more users remain.
			more = len(users) == tenantUserPage
			if err != nil || len(users) == 0 {
				return err
			}
			return d.deprovisionUsers(ctx, users)
		}); err != nil {
			return err
		}
	}
	return nil
}

// purgePrompts removes the tenant's prompt records, before the DEK so the
// tenant's store still resolves; the engine reclaim would delete them one key
// per proposal.
func (d *tenantDeletion) purgePrompts(ctx context.Context) error {
	purger, ok := d.m.promptSeeder.(TenantPromptPurger)
	if !ok {
		return nil
	}
	if err := d.gone(purger.PurgeTenant(ctx, d.id)); err != nil {
		return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DeleteTenant", "failed to purge tenant prompts")
	}
	return nil
}

// deleteBuiltInRoles removes the roles that an interrupted creation seeded,
// while the engine tenant still takes the write.
func (d *tenantDeletion) deleteBuiltInRoles(ctx context.Context) error {
	if d.m.roleSeeder == nil {
		return nil
	}
	if err := d.gone(d.m.roleSeeder.DeleteBuiltInRoles(ctx, d.id)); err != nil {
		return dberrors.Wrapf(err, dberrors.ErrInternal, "iam.DeleteTenant", "failed to delete the tenant's built-in roles")
	}
	return nil
}

// deleteDEK deprovisions the tenant DEK if a DEK provisioner is configured.
func (d *tenantDeletion) deleteDEK(ctx context.Context) error {
	if d.m.dekProvisioner == nil {
		return nil
	}
	if err := d.gone(d.m.dekProvisioner.DeprovisionDEK(ctx, d.id)); err != nil {
		return dberrors.Wrapf(err, dberrors.ErrInternal, "iam.DeleteTenant", "failed to deprovision tenant DEK")
	}
	return nil
}

// deleteDatabase deprovisions the tenant database infrastructure if a
// provisioner is configured.
func (d *tenantDeletion) deleteDatabase(ctx context.Context) error {
	if d.m.provisioner == nil {
		return nil
	}
	if err := d.gone(d.m.provisioner.DeprovisionTenant(ctx, d.id)); err != nil {
		return dberrors.Wrapf(err, dberrors.ErrInternal, "iam.DeleteTenant", "failed to deprovision tenant database")
	}
	return nil
}

// deleteEngineTenant deletes the engine tenant, which the mark says is the
// tenant's.
func (d *tenantDeletion) deleteEngineTenant(ctx context.Context) error {
	if _, err := d.m.deleteOwnedEngineTenant(ctx, d.id, &TenantProvisioning{EngineOwned: true}); err != nil {
		return engineCleanupFailed(d.id, err)
	}
	return nil
}

// cascade returns the step that removes part of what the storage holds of the
// tenant beside its record, while the record carries this call's token.
func (d *tenantDeletion) cascade(part cascadePart) func(context.Context) error {
	return func(ctx context.Context) error {
		storage, err := d.m.recordStorage(d.id)
		if err != nil {
			return err
		}
		if err := d.gone(storage.cascadeTenant(ctx, d.id, part, d.holds)); err != nil {
			return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DeleteTenant", "failed to delete tenant")
		}
		return nil
	}
}

// removeRecord removes the record while it carries this call's token.
func (d *tenantDeletion) removeRecord(ctx context.Context) error {
	err := unlessGone(d.m.removeRecordWithLeaderRetry(ctx, d.id, d.holds))
	if err == nil || isDeletionRefusal(err) {
		return err
	}
	return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DeleteTenant", "failed to delete tenant")
}

// recordStorage returns the store's conditional record operations.
func (m *DefaultTenantManager) recordStorage(id string) (resumableCreateStorage, error) {
	storage, ok := m.storage.(resumableCreateStorage)
	if !ok {
		return nil, &SelfRegistrationClaimError{TenantID: id, Reason: SelfRegistrationClaimUnsupported}
	}
	return storage, nil
}

// removeRecordWithLeaderRetry removes the record of id, and nothing else,
// while check accepts it, retrying a leader loss as
// deleteEngineTenantWithLeaderRetry does.
func (m *DefaultTenantManager) removeRecordWithLeaderRetry(ctx context.Context, id string, check func(*Tenant) error) error {
	storage, err := m.recordStorage(id)
	if err != nil {
		return err
	}
	return m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		return storage.removeTenantRecord(ctx, id, check)
	})
}

// removeUnownedRecord removes the record of a creation that owns no engine
// tenant, and nothing else, while it is still the record that was read: what
// the ID holds beside it was made by someone else.
func (m *DefaultTenantManager) removeUnownedRecord(ctx context.Context, loaded *Tenant, fence func(*Tenant) error) error {
	id := loaded.ID
	accepted := false
	err := m.removeRecordWithLeaderRetry(ctx, id, func(t *Tenant) error {
		if fence != nil {
			if err := fence(t); err != nil {
				return err
			}
		}
		if err := m.refuseRunningCreation(t); err != nil {
			return err
		}
		p := t.Provisioning
		if p == nil || p.Attempt != loaded.Provisioning.Attempt || p.State != loaded.Provisioning.State || p.EngineOwned {
			return deletionTakenOver(id)
		}
		accepted = true
		return nil
	})
	var claim *SelfRegistrationClaimError
	switch {
	case err == nil:
		return nil
	case dberrors.IsNotFound(err):
		if accepted {
			return nil // removed by this call, whose answer was lost, or meanwhile
		}
		return NewTenantNotFoundError(id)
	case errors.As(err, &claim), isDeletionRefusal(err):
		return err
	}
	return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DeleteTenant", "failed to delete tenant")
}

// sameTenantRecord reports whether now is still the tenant that was read as
// loaded, so that what was proven of loaded holds for it. A creation is known
// by its engine token, which a retry keeps, and any other tenant by when it
// was created.
func sameTenantRecord(loaded, now *Tenant) bool {
	was, is := loaded.Provisioning, now.Provisioning
	switch {
	case was == nil && is != nil && is.State != TenantProvisioningDeleting:
		return false // a new creation
	case was != nil && is == nil:
		return false // finished meanwhile
	case was != nil && was.Engine != "":
		return was.Engine == is.Engine
	}
	return loaded.Created.Equal(now.Created)
}

// tenantCreationRunningError refuses to delete a tenant whose creation a
// request is still working on. It is carried by a QBError with ErrConflict.
type tenantCreationRunningError struct {
	tenantID string
}

// Error implements error.
func (e *tenantCreationRunningError) Error() string {
	return "tenant " + e.tenantID + " has an unfinished creation: a request is still working on it; send the delete again later"
}

// tenantDeletionTakenOverError reports that the record of a tenant no longer
// belongs to the DELETE that answers with it: another request has it. It is
// carried by a QBError with ErrConflict.
type tenantDeletionTakenOverError struct {
	tenantID string
}

// Error implements error.
func (e *tenantDeletionTakenOverError) Error() string {
	return "tenant " + e.tenantID + " is being deleted or was replaced by another request; read it again before repeating the delete"
}

// deletionTakenOver is the conflict of a DELETE that no longer has the record.
func deletionTakenOver(id string) error {
	return &dberrors.QBError{
		Code:    dberrors.ErrConflict,
		Op:      "iam.DeleteTenant",
		Err:     &tenantDeletionTakenOverError{tenantID: id},
		Context: map[string]interface{}{"tenant_id": id},
	}
}

// isDeletionRefusal reports whether err is a conflict that a DELETE answers
// as it is.
func isDeletionRefusal(err error) bool {
	var running *tenantCreationRunningError
	var taken *tenantDeletionTakenOverError
	return errors.As(err, &running) || errors.As(err, &taken)
}

// refuseRunningCreation refuses the removal of t while a creation holds its
// record: its state is not deleting and its lease has not ended. A store that
// cannot swap a record has no unfinished creations.
func (m *DefaultTenantManager) refuseRunningCreation(t *Tenant) error {
	p := t.Provisioning
	if p == nil || p.State == TenantProvisioningDeleting || !p.LeaseUntil.After(m.clock()) {
		return nil
	}
	return &dberrors.QBError{
		Code:    dberrors.ErrConflict,
		Op:      "iam.DeleteTenant",
		Err:     &tenantCreationRunningError{tenantID: t.ID},
		Context: map[string]interface{}{"tenant_id": t.ID},
	}
}

// refuseRunningDeletion refuses the removal of t while another DELETE than the
// one with token holds its record: it is marked deleting and its lease has not
// ended.
func (m *DefaultTenantManager) refuseRunningDeletion(t *Tenant, token string) error {
	p := t.Provisioning
	if p == nil || p.State != TenantProvisioningDeleting || p.Attempt == token || !p.LeaseUntil.After(m.clock()) {
		return nil
	}
	return deletionTakenOver(t.ID)
}

// deleteRecord deletes the catalog record of a removed tenant.
func (m *DefaultTenantManager) deleteRecord(ctx context.Context, id string) error {
	if err := m.storage.DeleteTenant(ctx, id); err != nil {
		if dberrors.IsNotFound(err) {
			return NewTenantNotFoundError(id)
		}
		return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DeleteTenant", "failed to delete tenant")
	}
	return nil
}

// swapsTenants reports whether the manager's store can swap a tenant record.
func (m *DefaultTenantManager) swapsTenants() bool {
	storage, ok := m.storage.(resumableCreateStorage)
	return ok && storage.swapsTenants()
}

// unlessGone returns err, or nil when err says only that what was to be
// removed is not there. A joined error may hide another failure behind its
// not-found, so it is always returned.
func unlessGone(err error) error {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if _, joined := e.(interface{ Unwrap() []error }); joined {
			return err
		}
	}
	var deleted *qrdbsdk.TenantDeletedError
	if dberrors.IsNotFound(err) || errors.Is(err, qrdbsdk.ErrTenantMissing) || errors.As(err, &deleted) {
		return nil
	}
	return err
}

// tenantUserDeprovisionWorkers bounds how many users of one listing page are
// deprovisioned at once. Each deprovision is a chain of about six sequential
// replicated writes, so throughput depends on how many writes are in flight
// for the consensus layer to batch into each commit round. With too few
// workers, a tenant with a thousand users cannot be removed inside a
// request-scoped deadline.
const tenantUserDeprovisionWorkers = 64

// deprovisionUsers revokes each listed user's WebAuthn credentials and
// deletes the user, a bounded number of users at a time. It is fail-closed:
// once any user fails, no further user is started, and the first error is
// returned after the in-flight ones finish. gone maps each store's error: a
// repeated removal passes over what is no longer there.
func (d *tenantDeletion) deprovisionUsers(ctx context.Context, users []*User) error {
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	failed := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return firstErr != nil
	}
	sem := make(chan struct{}, tenantUserDeprovisionWorkers)
	for _, u := range users {
		if failed() {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(u *User) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := d.deprovisionUser(ctx, u); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		}(u)
	}
	wg.Wait()
	return firstErr
}

// deprovisionUser revokes one user's WebAuthn credentials and deletes the user,
// each while the record carries this call's token: a later tenant's user can
// have the same address. The credentials go first, for the same reason
// IdentityStore.DeleteUser revokes them first: the credential store is keyed
// by (tenant, email), so once the user record is gone the address that names
// its credentials is gone too.
func (d *tenantDeletion) deprovisionUser(ctx context.Context, u *User) error {
	m, id := d.m, d.id
	if m.webauthnCredentials != nil && u.Email != "" {
		if err := d.held(ctx); err != nil {
			return err
		}
		_, rErr := m.webauthnCredentials.DeleteCredentials(ctx, id, u.Email)
		if rErr = d.gone(rErr); rErr != nil {
			return dberrors.Wrapf(rErr, dberrors.ErrStorage, "iam.DeleteTenant", "failed to revoke tenant user webauthn credentials")
		}
	}
	if err := d.held(ctx); err != nil {
		return err
	}
	if delErr := d.gone(m.userStorage.DeleteUser(ctx, id, u.ID)); delErr != nil {
		return dberrors.Wrapf(delErr, dberrors.ErrStorage, "iam.DeleteTenant", "failed to deprovision tenant user")
	}
	return nil
}

// ListTenants retrieves tenants with pagination and filtering. A tenant whose
// creation has not finished is listed with Provisioning set; a caller that
// goes on to use the listed tenants skips it.
func (m *DefaultTenantManager) ListTenants(ctx context.Context, opts ListOptions) ([]*Tenant, error) {
	tenants, err := m.storage.ListTenants(ctx, opts)
	if err != nil {
		return nil, dberrors.Wrapf(err, dberrors.ErrStorage, "iam.ListTenants", "failed to list tenants")
	}
	out := make([]*Tenant, len(tenants))
	for i, t := range tenants {
		out[i] = redactProvisioning(t)
	}
	return out, nil
}

// checkTenantNotDiscarding refuses a write into a tenant whose creation has
// not finished, unless the write is part of that creation, and into one whose
// unfinished self-registration cleanup has claimed or committed its discard. Every
// user, role and application create passes CheckQuota, so nothing new lands
// in a tenant that cleanup is about to remove.
//
// A tenant with no catalog record has no self-registration to discard: the
// engine-provisioned system tenant is one, and its first application (the
// orchestrator's own client) is created at boot before any record exists.
// The quota read below already answers such a tenant with no limit.
func (m *DefaultTenantManager) checkTenantNotDiscarding(ctx context.Context, tenantID string) error {
	tenant, err := m.storage.GetTenant(ctx, tenantID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil
		}
		return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CheckQuota", "failed to get tenant")
	}
	if err := refuseUnfinished(ctx, "iam.CheckQuota", tenant); err != nil {
		return err
	}
	if reg := tenant.SelfRegistration; reg != nil {
		switch reg.State {
		case SelfRegistrationDiscarding, SelfRegistrationDiscarded:
			return &TenantDiscardingError{TenantID: tenantID}
		}
	}
	return nil
}

// TenantDiscardingError refuses a write into a tenant whose unfinished
// self-registration is being discarded: cleanup removes the tenant and
// everything in it.
type TenantDiscardingError struct {
	TenantID string
}

func (e *TenantDiscardingError) Error() string {
	return fmt.Sprintf("tenant %q is being removed: its self-registration was abandoned", e.TenantID)
}

// CheckQuota verifies that a resource increment would not exceed quota limits.
func (m *DefaultTenantManager) CheckQuota(ctx context.Context, tenantID string, resource string) error {
	if err := validateTenantIDPattern(tenantID); err != nil {
		return err
	}
	if err := m.checkTenantNotDiscarding(ctx, tenantID); err != nil {
		return err
	}

	quota, err := m.storage.GetQuota(ctx, tenantID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return NewTenantNotFoundError(tenantID)
		}
		return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CheckQuota", "failed to get quota")
	}

	// Check BaaS-layer IAM quota only. Users, roles, and storage are
	// engine-level quotas enforced by qrdb's TenantServicer — call
	// qrdb's IncrementQuotaUsage for those resources instead.
	var limit, current int64
	switch resource {
	case QuotaResourcePolicies:
		limit, current = quota.MaxPolicies, quota.CurrentPolicies
	case QuotaResourceApps:
		limit, current = quota.MaxApps, quota.CurrentApps
	default:
		// QuotaResourceUsers, QuotaResourceRoles, QuotaResourceStorage are
		// owned by qrdb. Unknown resources are silently allowed here.
		return nil
	}

	// limit == 0 means unlimited
	if limit > 0 && current >= limit {
		return NewQuotaExceededError(tenantID, resource, limit, current)
	}

	return nil
}

// CheckPolicyQuota is the policy create's write gate. It refuses a write into
// a tenant whose abandoned self-registration is being discarded, and a create
// that would take the tenant past its MaxPolicies, judged against stored, the
// number of policies the tenant holds now as the policy engine counts them.
// The usage counter in the tenant's quota record is not read: no policy write
// keeps it in step, so it stays zero and would admit every create.
func (m *DefaultTenantManager) CheckPolicyQuota(ctx context.Context, tenantID string, stored int64) error {
	if err := validateTenantIDPattern(tenantID); err != nil {
		return err
	}
	if err := m.checkTenantNotDiscarding(ctx, tenantID); err != nil {
		return err
	}

	quota, err := m.storage.GetQuota(ctx, tenantID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return NewTenantNotFoundError(tenantID)
		}
		return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CheckPolicyQuota", "failed to get quota")
	}

	// A limit of zero means unlimited.
	if quota.MaxPolicies > 0 && stored >= quota.MaxPolicies {
		return NewQuotaExceededError(tenantID, QuotaResourcePolicies, quota.MaxPolicies, stored)
	}
	return nil
}

// checkEngineUpdate refuses op on a tenant whose creation has not finished: a
// retry of the creation would overwrite the change. A tenant with no catalog
// record, such as the system tenant, has no creation to wait for.
func (m *DefaultTenantManager) checkEngineUpdate(ctx context.Context, op, id string) error {
	tenant, err := m.storage.GetTenant(ctx, id)
	if dberrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return dberrors.Wrapf(err, dberrors.ErrStorage, op, "failed to get tenant")
	}
	return refuseUnfinished(ctx, op, tenant)
}

// UpdateEngineQuotas updates the engine-side numeric resource limits for the
// tenant by delegating to the QRDBTenantProvisioner. Returns nil when no
// engine provisioner is wired (backwards-compatible no-op).
func (m *DefaultTenantManager) UpdateEngineQuotas(ctx context.Context, id string, quotas qrdbsdk.Quotas) error {
	if m.qrdbProvisioner == nil {
		return nil
	}
	if err := m.checkEngineUpdate(ctx, "iam.UpdateEngineQuotas", id); err != nil {
		return err
	}
	return mapQRDBTenantError("iam.UpdateEngineQuotas", m.qrdbProvisioner.UpdateQuotas(ctx, id, quotas))
}

// UpdateEngineEntitlements updates the engine-side feature entitlements for
// the tenant by delegating to the QRDBTenantProvisioner. Returns nil when no
// engine provisioner is wired (backwards-compatible no-op).
func (m *DefaultTenantManager) UpdateEngineEntitlements(ctx context.Context, id string, entitlements qrdbsdk.Entitlements) error {
	if m.qrdbProvisioner == nil {
		return nil
	}
	if err := m.checkEngineUpdate(ctx, "iam.UpdateEngineEntitlements", id); err != nil {
		return err
	}
	return mapQRDBTenantError("iam.UpdateEngineEntitlements", m.qrdbProvisioner.UpdateEntitlements(ctx, id, entitlements))
}

// validateTenantIDPattern validates a tenant ID according to the rules:
// - Alphanumeric lowercase characters and hyphens only
// - Must start and end with alphanumeric character
// - Length between 3 and 63 characters.
func validateTenantIDPattern(id string) error {
	if id == "" {
		return NewInvalidTenantIDError(id, "ID cannot be empty")
	}

	if len(id) < TenantIDMinLength {
		return NewInvalidTenantIDError(id, fmt.Sprintf("ID must be at least %d characters", TenantIDMinLength))
	}

	if len(id) > TenantIDMaxLength {
		return NewInvalidTenantIDError(id, fmt.Sprintf("ID must not exceed %d characters", TenantIDMaxLength))
	}

	if !tenantIDPattern.MatchString(id) {
		return NewInvalidTenantIDError(id, "ID must contain only lowercase alphanumeric characters and hyphens, and must start and end with an alphanumeric character")
	}

	return nil
}

// generateTenantIDString generates a random tenant ID.
func generateTenantIDString() (string, error) {
	// Generate 8 random bytes (16 hex characters)
	b, err := xkms.Rand(8)
	if err != nil {
		return "", err
	}

	// Format as "tenant-" prefix + hex string
	return "tenant-" + hex.EncodeToString(b), nil
}
