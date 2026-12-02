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
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/database"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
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
// not a conflict — so a re-run over a partly seeded tenant converges. They
// must also leave the SYSTEM tenant alone: first-boot creates it through this
// same manager and then seeds its roles itself, and it decides how to resolve
// the platform admin's role grant from whether it found those roles already
// present. Seeding them here would break the admin's creation on a fresh
// install.
type TenantRoleSeeder interface {
	// SeedBuiltInRoles creates the built-in roles in tenantID.
	SeedBuiltInRoles(ctx context.Context, tenantID string) error

	// DeleteBuiltInRoles removes the built-in roles from tenantID. CreateTenant
	// calls it to undo a successful seed when a later step fails, because the
	// engine's tenant deletion does not purge role records.
	DeleteBuiltInRoles(ctx context.Context, tenantID string) error
}

// TenantPromptSeeder copies the system prompt set into a newly created tenant,
// so a tenant's prompts are its own records from the start: editable,
// versioned, and following the system set until somebody edits them.
//
// Implementations must be idempotent, must leave the system tenant alone (the
// boot reconcile owns its set), and on failure must delete every record they
// wrote before returning, because CreateTenant rolls back only its own steps.
// UnseedTenant undoes a seed that succeeded when a later step of the creation
// fails.
type TenantPromptSeeder interface {
	// SeedTenant copies the system prompt set into tenantID.
	SeedTenant(ctx context.Context, tenantID string) error
	// UnseedTenant deletes the prompt copies SeedTenant writes into
	// tenantID. CreateTenant calls it to undo a seed that succeeded when a
	// later step fails, because the tenant's deletion does not remove prompt
	// records. Absent records are not an error.
	UnseedTenant(ctx context.Context, tenantID string) error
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

	// creationClaims, when wired, fences each creation and each resumption
	// of an interrupted one with a cluster-wide claim on the tenant, so a
	// node never finishes or rolls back a creation another node is running.
	// Wired at server init via SetCreationClaims. Nil leaves CreateTenant
	// unfenced and makes ResumeInterruptedCreations refuse to run.
	creationClaims *TenantCreationClaims
}

// SetCreationClaims wires the cluster-wide claims that fence tenant creation
// and its recovery. Call during server init before the manager is used
// concurrently.
func (m *DefaultTenantManager) SetCreationClaims(claims *TenantCreationClaims) {
	m.creationClaims = claims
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
// default settings and quotas.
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

	// Claim the tenant before anything is written, so no other node resumes
	// this creation while it runs. The work that follows is bounded so it
	// ends inside the claim's lease.
	var claim *TenantCreationClaim
	if m.creationClaims != nil {
		var err error
		claim, err = m.creationClaims.Claim(ctx, tenantID)
		if err != nil {
			return nil, tenantCreationClaimFailure("iam.CreateTenant", tenantID, err)
		}
		defer releaseTenantCreationClaim(ctx, claim)
	}
	ctx, cancelWork := context.WithTimeout(ctx, tenantCreationWorkTimeout)
	defer cancelWork()

	// Check if tenant already exists
	exists, err := m.storage.TenantExists(ctx, tenantID)
	if err != nil {
		return nil, dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CreateTenant", "failed to check tenant existence")
	}
	if exists {
		return nil, &dberrors.QBError{
			Code: dberrors.ErrAlreadyExists,
			Op:   "iam.CreateTenant",
			Err:  &IAMMessageError{Message: "tenant already exists: " + tenantID},
			Context: map[string]interface{}{
				"tenant_id": tenantID,
			},
		}
	}

	// Initialize default settings if not provided
	settings := TenantSettings{}
	if opts.Settings != nil {
		settings = *opts.Settings
	}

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
		ID:       tenantID,
		Name:     opts.Name,
		Settings: settings,
		Quotas:   quotas,
		Created:  now,
		Updated:  now,

		Provisioning: true,
	}

	// Engine-side provisioning: create the tenant in the qrdb engine FIRST
	// so the per-tenant barrier, DEK, and quota are initialised before any
	// BaaS-layer state is written. On failure the entire creation is aborted.
	if m.qrdbProvisioner != nil {
		if err := m.qrdbProvisioner.CreateTenant(ctx, tenantID, opts.Name, string(opts.IsolationType)); err != nil {
			return nil, mapQRDBTenantError("iam.CreateTenant.provision", err)
		}

		// Apply engine-level quota overrides when provided by the caller (e.g.
		// BaaS operator wiring plan-tier limits at tenant creation time).
		if opts.EngineQuotas != nil {
			if err := m.qrdbProvisioner.UpdateQuotas(ctx, tenantID, *opts.EngineQuotas); err != nil {
				undo := m.undoCreate(ctx, claim, func(cleanupCtx context.Context) error {
					return m.qrdbProvisioner.DeleteTenant(cleanupCtx, tenantID)
				})
				return nil, mapQRDBTenantError("iam.CreateTenant.quotas", errors.Join(err, undo))
			}
		}

		// Apply engine-level entitlement overrides (isolation tiers, dedicated-raft,
		// WAL features, barrier modes) when provided.
		if opts.EngineEntitlements != nil {
			if err := m.qrdbProvisioner.UpdateEntitlements(ctx, tenantID, *opts.EngineEntitlements); err != nil {
				undo := m.undoCreate(ctx, claim, func(cleanupCtx context.Context) error {
					return m.qrdbProvisioner.DeleteTenant(cleanupCtx, tenantID)
				})
				return nil, mapQRDBTenantError("iam.CreateTenant.entitlements", errors.Join(err, undo))
			}
		}
	}

	// Store the tenant in the BaaS-layer IAM storage.
	if err := m.storage.CreateTenant(ctx, tenant); err != nil {
		// Roll back the engine-side tenant creation on BaaS storage failure,
		// on a context the request's cancellation does not reach: without a
		// catalog record, startup recovery cannot find the engine tenant.
		var undo error
		if m.qrdbProvisioner != nil {
			undo = m.undoCreate(ctx, claim, func(cleanupCtx context.Context) error {
				return m.qrdbProvisioner.DeleteTenant(cleanupCtx, tenantID)
			})
		}
		return nil, dberrors.Wrapf(errors.Join(err, undo), dberrors.ErrStorage, "iam.CreateTenant", "failed to create tenant")
	}

	// Provision tenant database infrastructure if a provisioner is configured.
	if m.provisioner != nil {
		if err := m.provisioner.ProvisionTenant(ctx, tenantID); err != nil {
			// Roll back: delete the tenant record since provisioning failed.
			undo := m.undoCreate(ctx, claim, func(cleanupCtx context.Context) error {
				_ = m.storage.DeleteTenant(cleanupCtx, tenantID)
				if m.qrdbProvisioner != nil {
					_ = m.qrdbProvisioner.DeleteTenant(cleanupCtx, tenantID)
				}
				return nil
			})
			return nil, dberrors.Wrapf(errors.Join(err, undo), dberrors.ErrInternal, "iam.CreateTenant", "failed to provision tenant database")
		}
	}

	// Provision tenant DEK if a DEK provisioner is configured.
	if m.dekProvisioner != nil {
		if err := m.dekProvisioner.ProvisionDEK(ctx, tenantID); err != nil {
			// Roll back: deprovision database and delete tenant record.
			undo := m.undoCreate(ctx, claim, func(cleanupCtx context.Context) error {
				if m.provisioner != nil {
					_ = m.provisioner.DeprovisionTenant(cleanupCtx, tenantID)
				}
				_ = m.storage.DeleteTenant(cleanupCtx, tenantID)
				if m.qrdbProvisioner != nil {
					_ = m.qrdbProvisioner.DeleteTenant(cleanupCtx, tenantID)
				}
				return nil
			})
			return nil, dberrors.Wrapf(errors.Join(err, undo), dberrors.ErrInternal, "iam.CreateTenant", "failed to provision tenant DEK")
		}
	}

	// Seed the built-in roles. A tenant with no roles cannot hold a user:
	// every CreateUser that asks for authority names a role, and a name that
	// resolves to nothing fails the create. Seeding is therefore part of
	// creating the tenant, not a follow-up the operator is expected to know
	// about, and a seeding failure fails the whole creation rather than
	// leaving behind a tenant nothing can be provisioned into. The rollback
	// runs even when the request was cancelled, so readable built-in roles
	// never outlive a failed creation.
	if m.roleSeeder != nil {
		if err := m.roleSeeder.SeedBuiltInRoles(ctx, tenantID); err != nil {
			undo := m.undoCreate(ctx, claim, func(cleanupCtx context.Context) error {
				return m.rollbackCreate(cleanupCtx, tenantID)
			})
			return nil, dberrors.Wrapf(errors.Join(err, undo), dberrors.ErrInternal, "iam.CreateTenant", "failed to seed tenant built-in roles")
		}
	}

	// Seed the tenant's prompt set. The seeder deletes its own writes when it
	// fails, so rolling back the steps above leaves nothing behind. A tenant
	// whose prompts could not be copied is refused rather than created half
	// configured, the same reasoning as the roles above.
	if m.promptSeeder != nil {
		if err := m.promptSeeder.SeedTenant(ctx, tenantID); err != nil {
			// The roles seeded above are this creation's own step to undo,
			// innermost first: the tenant's deletion would not remove them.
			// The cleanup runs on a context the request's cancellation does
			// not reach, so a request that timed out mid-seed still leaves no
			// roles or record behind.
			undo := m.undoCreate(ctx, claim, func(cleanupCtx context.Context) error {
				var unseed error
				if m.roleSeeder != nil {
					unseed = m.roleSeeder.DeleteBuiltInRoles(cleanupCtx, tenantID)
				}
				return errors.Join(unseed, m.rollbackCreate(cleanupCtx, tenantID))
			})
			return nil, dberrors.Wrapf(errors.Join(err, undo), dberrors.ErrInternal, "iam.CreateTenant", "failed to seed tenant prompt set")
		}
	}

	// Record the creation complete as its last write. Until this succeeds the
	// record says the tenant is still being created, so a client that met a
	// 409 on a retry can tell a running or failed creation from a finished
	// one; readable roles alone cannot, because the prompt seed after them can
	// still fail and roll everything back. A creation whose claim another node
	// took over after its lease expired writes nothing: that node finished
	// the tenant, and this record would overwrite what was done since.
	if claim != nil {
		if err := claim.Held(ctx); err != nil {
			return nil, dberrors.Wrapf(err, dberrors.ErrConflict, "iam.CreateTenant", "tenant creation was taken over before it completed: %s", tenantID)
		}
	}
	ready := *tenant
	ready.Provisioning = false
	if err := m.storage.UpdateTenant(ctx, &ready); err != nil {
		undo := m.undoCreate(ctx, claim, func(cleanupCtx context.Context) error {
			var unprompt error
			if m.promptSeeder != nil {
				unprompt = m.promptSeeder.UnseedTenant(cleanupCtx, tenantID)
			}
			var unseed error
			if m.roleSeeder != nil {
				unseed = m.roleSeeder.DeleteBuiltInRoles(cleanupCtx, tenantID)
			}
			return errors.Join(unprompt, unseed, m.rollbackCreate(cleanupCtx, tenantID))
		})
		return nil, dberrors.Wrapf(errors.Join(err, undo), dberrors.ErrStorage, "iam.CreateTenant", "failed to record tenant creation complete")
	}
	tenant = &ready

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

// rollbackCreate undoes every provisioning step CreateTenant took before a
// seeding step failed, innermost first. Every step is attempted; the failures
// are returned joined so the caller reports a tenant left partly provisioned
// instead of hiding it.
func (m *DefaultTenantManager) rollbackCreate(ctx context.Context, tenantID string) error {
	var errs []error
	if m.dekProvisioner != nil {
		errs = append(errs, m.dekProvisioner.DeprovisionDEK(ctx, tenantID))
	}
	if m.provisioner != nil {
		errs = append(errs, m.provisioner.DeprovisionTenant(ctx, tenantID))
	}
	errs = append(errs, m.storage.DeleteTenant(ctx, tenantID))
	if m.qrdbProvisioner != nil {
		errs = append(errs, m.qrdbProvisioner.DeleteTenant(ctx, tenantID))
	}
	return errors.Join(errs...)
}

// undoCreate runs a failed creation's rollback, on a bounded context the
// request's cancellation does not reach, only while the creation still holds
// its claim. A creation whose claim another node took over rolls nothing
// back: that node owns the tenant now. It returns the claim-lost error then.
func (m *DefaultTenantManager) undoCreate(ctx context.Context, claim *TenantCreationClaim, undo func(context.Context) error) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tenantCreationCleanupTimeout)
	defer cancel()
	if claim != nil {
		if err := claim.Held(cleanupCtx); err != nil {
			return err
		}
	}
	return undo(cleanupCtx)
}

// releaseTenantCreationClaim gives up a claim when its holder is done. A
// claim another node took over is left to that node.
func releaseTenantCreationClaim(ctx context.Context, claim *TenantCreationClaim) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tenantCreationCleanupTimeout)
	defer cancel()
	_ = claim.Release(releaseCtx)
}

// tenantCreationClaimFailure maps a failure to take a creation claim to the
// error the caller answers: a conflict while another node holds the claim.
func tenantCreationClaimFailure(op, tenantID string, err error) error {
	var busy *TenantCreationInProgressError
	if errors.As(err, &busy) {
		return &dberrors.QBError{
			Code:    dberrors.ErrConflict,
			Op:      op,
			Err:     err,
			Context: map[string]interface{}{"tenant_id": tenantID},
		}
	}
	return dberrors.Wrapf(err, dberrors.ErrInternal, op, "failed to claim tenant creation: %s", tenantID)
}

// ResumeInterruptedCreations finishes every tenant creation a stopped
// process left part-way: a record that still carries Provisioning. It
// redoes the seed steps, which are idempotent, records the creation
// complete and tells the created observers, as CreateTenant would have.
// A tenant whose step fails keeps the flag and is reported, not deleted;
// the next call retries it. Call at boot, before the manager serves
// requests. It returns the IDs it finished.
//
// Each tenant is resumed only under its creation claim: a creation another
// node is still running holds a live claim and is skipped, and of several
// nodes resuming at once exactly one takes each claim. Without claims wired
// it refuses to resume anything, since it could not tell a running creation
// from an interrupted one.
func (m *DefaultTenantManager) ResumeInterruptedCreations(ctx context.Context) ([]string, error) {
	resumed, _, err := m.resumeInterrupted(ctx)
	return resumed, err
}

// TenantCreationRecoveryInterval is how often RecoverInterruptedCreations
// should be ticked. It is well under the creation claim's lease, so a
// creation skipped because a dead creator's claim was still live is
// finished soon after that claim expires.
const TenantCreationRecoveryInterval = time.Minute

// RecoverInterruptedCreations retries, on every tick, the interrupted
// creations a resume pass could not finish: those skipped because another
// node's claim was still live (a creator that died inside its lease), and
// those whose step failed. report is called after a pass that finished a
// tenant or met an error. It returns when ctx is done, when a pass leaves
// nothing pending, or when the manager has no creation claims.
func (m *DefaultTenantManager) RecoverInterruptedCreations(ctx context.Context, tick <-chan time.Time, report func(resumed []string, err error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
		resumed, pending, err := m.resumeInterrupted(ctx)
		if len(resumed) > 0 || err != nil {
			report(resumed, err)
		}
		var cfg *TenantCreationClaimConfigError
		if errors.As(err, &cfg) {
			return
		}
		if pending == 0 && err == nil {
			return
		}
	}
}

// resumeInterrupted runs one resume pass. pending counts the tenants still
// being created after it: skipped because another node holds a live claim,
// or failed.
func (m *DefaultTenantManager) resumeInterrupted(ctx context.Context) (resumed []string, pending int, err error) {
	const op = "iam.ResumeInterruptedCreations"
	tenants, err := m.storage.ListTenants(ctx, ListOptions{})
	if err != nil {
		return nil, 0, dberrors.Wrapf(err, dberrors.ErrStorage, op, "failed to list tenants")
	}
	var errs []error
	for _, tenant := range tenants {
		if tenant == nil || !tenant.Provisioning {
			continue
		}
		if m.creationClaims == nil {
			return nil, 0, dberrors.Wrapf(&TenantCreationClaimConfigError{Field: "TenantCreationClaims"}, dberrors.ErrInternal, op, "interrupted tenant creations cannot be resumed without creation claims")
		}
		done, busy, err := m.resumeCreation(ctx, tenant.ID)
		if err != nil {
			errs = append(errs, err)
			pending++
			continue
		}
		if busy {
			pending++
			continue
		}
		if done {
			resumed = append(resumed, tenant.ID)
		}
	}
	return resumed, pending, errors.Join(errs...)
}

// resumeCreation finishes one interrupted creation under its claim. It
// reports busy when another node holds a live claim on the tenant, and
// neither done nor busy when the tenant is no longer being created. A failed
// step is not undone: the record keeps the flag, so it stays unusable and
// the next pass retries it.
func (m *DefaultTenantManager) resumeCreation(ctx context.Context, tenantID string) (done, busy bool, err error) {
	const op = "iam.ResumeInterruptedCreations"
	claim, err := m.creationClaims.TakeOver(ctx, tenantID)
	if err != nil {
		var inProgress *TenantCreationInProgressError
		if errors.As(err, &inProgress) {
			return false, true, nil
		}
		return false, false, dberrors.Wrapf(err, dberrors.ErrInternal, op, "failed to claim tenant creation: %s", tenantID)
	}
	defer releaseTenantCreationClaim(ctx, claim)
	ctx, cancel := context.WithTimeout(ctx, tenantCreationWorkTimeout)
	defer cancel()

	// The listed record may be stale: read it again under the claim.
	tenant, err := m.storage.GetTenant(ctx, tenantID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return false, false, nil
		}
		return false, false, dberrors.Wrapf(err, dberrors.ErrStorage, op, "failed to read tenant: %s", tenantID)
	}
	if tenant == nil || !tenant.Provisioning {
		return false, false, nil
	}
	if m.provisioner != nil || m.dekProvisioner != nil {
		// Those steps are not known to be idempotent, so they are not redone.
		return false, false, &dberrors.QBError{
			Code:    dberrors.ErrConflict,
			Op:      op,
			Err:     &IAMMessageError{Message: "tenant creation was interrupted before its database and key steps could be confirmed: " + tenantID},
			Context: map[string]interface{}{"tenant_id": tenantID},
		}
	}
	if m.roleSeeder != nil {
		if err := m.roleSeeder.SeedBuiltInRoles(ctx, tenantID); err != nil {
			return false, false, dberrors.Wrapf(err, dberrors.ErrInternal, op, "failed to seed tenant built-in roles: %s", tenantID)
		}
	}
	if m.promptSeeder != nil {
		if err := m.promptSeeder.SeedTenant(ctx, tenantID); err != nil {
			return false, false, dberrors.Wrapf(err, dberrors.ErrInternal, op, "failed to seed tenant prompt set: %s", tenantID)
		}
	}
	if err := claim.Held(ctx); err != nil {
		return false, false, dberrors.Wrapf(err, dberrors.ErrConflict, op, "tenant creation was taken over before it completed: %s", tenantID)
	}
	ready := *tenant
	ready.Provisioning = false
	ready.Updated = time.Now()
	if err := m.storage.UpdateTenant(ctx, &ready); err != nil {
		return false, false, dberrors.Wrapf(err, dberrors.ErrStorage, op, "failed to record tenant creation complete: %s", tenantID)
	}
	if len(m.createdObservers) > 0 {
		observerCtx := context.WithoutCancel(ctx)
		for _, observer := range m.createdObservers {
			observer.TenantCreated(observerCtx, tenantID)
		}
	}
	return true, false, nil
}

// GetTenant retrieves a tenant by ID.
func (m *DefaultTenantManager) GetTenant(ctx context.Context, id string) (*Tenant, error) {
	if err := validateTenantIDPattern(id); err != nil {
		return nil, err
	}

	tenant, err := m.storage.GetTenant(ctx, id)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, NewTenantNotFoundError(id)
		}
		return nil, dberrors.Wrapf(err, dberrors.ErrStorage, "iam.GetTenant", "failed to get tenant")
	}

	return tenant, nil
}

// UpdateTenant updates an existing tenant with the specified options.
func (m *DefaultTenantManager) UpdateTenant(ctx context.Context, id string, opts UpdateTenantOptions) (*Tenant, error) {
	if err := validateTenantIDPattern(id); err != nil {
		return nil, err
	}
	if err := validateTenantSettings("iam.UpdateTenant", opts.Settings); err != nil {
		return nil, err
	}

	// Get existing tenant
	tenant, err := m.GetTenant(ctx, id)
	if err != nil {
		return nil, err
	}
	// CreateTenant clears the flag as its last write, from the record it
	// wrote first; an update accepted before then would be overwritten by
	// that write. The flag is cleared once and never set again, so an update
	// that reads it clear can no longer be lost.
	if tenant.Provisioning {
		return nil, &dberrors.QBError{
			Code:    dberrors.ErrConflict,
			Op:      "iam.UpdateTenant",
			Err:     &IAMMessageError{Message: "tenant is still being created: " + id},
			Context: map[string]interface{}{"tenant_id": id},
		}
	}

	// Apply updates
	if opts.Name != nil {
		if *opts.Name == "" {
			return nil, dberrors.InvalidInput("iam.UpdateTenant", "tenant name cannot be empty")
		}
		tenant.Name = *opts.Name
	}

	if opts.Settings != nil {
		tenant.Settings = *opts.Settings
	}

	if opts.Quotas != nil {
		tenant.Quotas = *opts.Quotas
	}

	tenant.Updated = time.Now()

	// Store updated tenant
	if err := m.storage.UpdateTenant(ctx, tenant); err != nil {
		return nil, dberrors.Wrapf(err, dberrors.ErrStorage, "iam.UpdateTenant", "failed to update tenant")
	}

	// Notify per-tenant settings caches (WebAuthn RP service, OIDC signing key)
	// so they rebuild from the new settings on next access.
	for _, obs := range m.settingsObservers {
		obs.OnTenantSettingsChanged(id)
	}

	return tenant, nil
}

// DeleteTenant marks a tenant as deleted (soft delete).
func (m *DefaultTenantManager) DeleteTenant(ctx context.Context, id string) error {
	if err := validateTenantIDPattern(id); err != nil {
		return err
	}

	// Verify tenant exists
	_, err := m.GetTenant(ctx, id)
	if err != nil {
		return err
	}

	// Deprovision the tenant's users through the routed (qrdb-backed) user
	// store so each user's broker profile and IDMap
	// records are purged — state the legacy BackendStorage cascade no longer
	// reaches post-C1. Page until the listing is drained (a partial page or an
	// empty page signals the end) rather than assuming a single page. Fail the
	// tenant delete on any per-user deprovision error (fail-closed, consistent
	// with the DEK / database / engine steps below).
	if m.userStorage != nil {
		const userPage = 1000
		for {
			users, listErr := m.userStorage.ListUsers(ctx, id, ListOptions{Limit: userPage})
			if listErr != nil {
				return dberrors.Wrapf(listErr, dberrors.ErrStorage, "iam.DeleteTenant", "failed to list tenant users for deprovision")
			}
			if len(users) == 0 {
				break
			}
			if err := m.deprovisionTenantUsers(ctx, id, users); err != nil {
				return err
			}
			// DeleteUser removes the listed records, so the next page reads
			// the new head of the list (Offset stays 0). A page shorter than
			// the limit means no more users remain.
			if len(users) < userPage {
				break
			}
		}
	}

	// Remove the tenant's prompt records before the DEK so the tenant's store
	// still resolves; the engine reclaim would delete them one key per proposal.
	if purger, ok := m.promptSeeder.(TenantPromptPurger); ok {
		if err := purger.PurgeTenant(ctx, id); err != nil {
			return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DeleteTenant", "failed to purge tenant prompts")
		}
	}

	// Deprovision tenant DEK if a DEK provisioner is configured.
	if m.dekProvisioner != nil {
		if err := m.dekProvisioner.DeprovisionDEK(ctx, id); err != nil {
			return dberrors.Wrapf(err, dberrors.ErrInternal, "iam.DeleteTenant", "failed to deprovision tenant DEK")
		}
	}

	// Deprovision tenant database infrastructure if a provisioner is configured.
	if m.provisioner != nil {
		if err := m.provisioner.DeprovisionTenant(ctx, id); err != nil {
			return dberrors.Wrapf(err, dberrors.ErrInternal, "iam.DeleteTenant", "failed to deprovision tenant database")
		}
	}

	// Delete the tenant from BaaS-layer IAM storage.
	if err := m.storage.DeleteTenant(ctx, id); err != nil {
		if dberrors.IsNotFound(err) {
			return NewTenantNotFoundError(id)
		}
		return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.DeleteTenant", "failed to delete tenant")
	}

	// Engine-side cleanup: delete the tenant from the qrdb engine LAST so the
	// per-tenant barrier and DEK are destroyed after BaaS-layer state is gone.
	if m.qrdbProvisioner != nil {
		if err := m.qrdbProvisioner.DeleteTenant(ctx, id); err != nil {
			return dberrors.Wrapf(err, dberrors.ErrInternal, "iam.DeleteTenant", "qrdb engine tenant deletion failed")
		}
	}

	return nil
}

// tenantUserDeprovisionWorkers bounds how many users of one listing page are
// deprovisioned at once. Each deprovision is a chain of about six sequential
// replicated writes, so throughput depends on how many writes are in flight
// for the consensus layer to batch into each commit round. With too few
// workers, a tenant with a thousand users cannot be removed inside a
// request-scoped deadline.
const tenantUserDeprovisionWorkers = 64

// deprovisionTenantUsers revokes each listed user's WebAuthn credentials and
// deletes the user, a bounded number of users at a time. It is fail-closed:
// once any user fails, no further user is started, and the first error is
// returned after the in-flight ones finish.
func (m *DefaultTenantManager) deprovisionTenantUsers(ctx context.Context, id string, users []*User) error {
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
			if err := m.deprovisionTenantUser(ctx, id, u); err != nil {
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

// deprovisionTenantUser revokes one user's WebAuthn credentials and deletes
// the user. The credentials go first, for the same reason
// IdentityStore.DeleteUser revokes them first: the credential store is keyed
// by (tenant, email), so once the user record is gone the address that names
// its credentials is gone too.
func (m *DefaultTenantManager) deprovisionTenantUser(ctx context.Context, id string, u *User) error {
	if m.webauthnCredentials != nil && u.Email != "" {
		if _, rErr := m.webauthnCredentials.DeleteCredentials(ctx, id, u.Email); rErr != nil {
			return dberrors.Wrapf(rErr, dberrors.ErrStorage, "iam.DeleteTenant", "failed to revoke tenant user webauthn credentials")
		}
	}
	if delErr := m.userStorage.DeleteUser(ctx, id, u.ID); delErr != nil {
		return dberrors.Wrapf(delErr, dberrors.ErrStorage, "iam.DeleteTenant", "failed to deprovision tenant user")
	}
	return nil
}

// ListTenants retrieves tenants with pagination and filtering.
func (m *DefaultTenantManager) ListTenants(ctx context.Context, opts ListOptions) ([]*Tenant, error) {
	tenants, err := m.storage.ListTenants(ctx, opts)
	if err != nil {
		return nil, dberrors.Wrapf(err, dberrors.ErrStorage, "iam.ListTenants", "failed to list tenants")
	}

	return tenants, nil
}

// CheckQuota verifies that a resource increment would not exceed quota limits.
func (m *DefaultTenantManager) CheckQuota(ctx context.Context, tenantID string, resource string) error {
	if err := validateTenantIDPattern(tenantID); err != nil {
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

// UpdateEngineQuotas updates the engine-side numeric resource limits for the
// tenant by delegating to the QRDBTenantProvisioner. Returns nil when no
// engine provisioner is wired (backwards-compatible no-op).
func (m *DefaultTenantManager) UpdateEngineQuotas(ctx context.Context, id string, quotas qrdbsdk.Quotas) error {
	if m.qrdbProvisioner == nil {
		return nil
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
