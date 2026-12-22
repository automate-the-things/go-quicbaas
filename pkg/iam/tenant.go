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

	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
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
	// prefix isolation. opts are the engine's own create options, forwarded
	// as given: the engine refuses a tenant whose first admin no
	// tenant.WithFirstAdmin binder names.
	CreateTenant(ctx context.Context, id, name, isolationType string, opts ...qrdbsdk.CreateTenantOption) error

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

	// Check if tenant already exists
	exists, err := m.storage.TenantExists(ctx, tenantID)
	if err != nil {
		return nil, dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CreateTenant", "failed to check tenant existence")
	}
	if exists {
		return nil, tenantAlreadyExistsError(tenantID)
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
	}

	// qrdb binds a tenant's first admin inside its own create, before this
	// manager has stored the tenant and seeded its roles, which the admin's
	// account needs. The engine gets a binder that records the tenant it
	// committed; the caller's binder runs once the tenant is fully seeded.
	engineOpts, firstAdmin := deferFirstAdmin(opts.EngineOptions)

	// Engine-side provisioning: create the tenant in the qrdb engine FIRST
	// so the per-tenant barrier, DEK, and quota are initialised before any
	// BaaS-layer state is written. On failure the entire creation is aborted.
	if m.qrdbProvisioner != nil {
		if err := m.qrdbProvisioner.CreateTenant(ctx, tenantID, opts.Name, string(opts.IsolationType), engineOpts...); err != nil {
			return nil, mapQRDBTenantError("iam.CreateTenant.provision", err)
		}

		// Apply engine-level quota overrides when provided by the caller (e.g.
		// BaaS operator wiring plan-tier limits at tenant creation time).
		if opts.EngineQuotas != nil {
			if err := m.qrdbProvisioner.UpdateQuotas(ctx, tenantID, *opts.EngineQuotas); err != nil {
				rbCtx, cancel := rollbackContext(ctx)
				defer cancel()
				rollback := m.qrdbProvisioner.DeleteTenant(rbCtx, tenantID)
				return nil, joinIntoQBError(mapQRDBTenantError("iam.CreateTenant.quotas", err), m.createRollbackMarker(tenantID, idGenerated, err, rollback))
			}
		}

		// Apply engine-level entitlement overrides (isolation tiers, dedicated-raft,
		// WAL features, barrier modes) when provided.
		if opts.EngineEntitlements != nil {
			if err := m.qrdbProvisioner.UpdateEntitlements(ctx, tenantID, *opts.EngineEntitlements); err != nil {
				rbCtx, cancel := rollbackContext(ctx)
				defer cancel()
				rollback := m.qrdbProvisioner.DeleteTenant(rbCtx, tenantID)
				return nil, joinIntoQBError(mapQRDBTenantError("iam.CreateTenant.entitlements", err), m.createRollbackMarker(tenantID, idGenerated, err, rollback))
			}
		}
	}

	// Store the tenant in the BaaS-layer IAM storage.
	// A qrdb leader election is retried like the seed steps below: the write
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
			return nil, tenantAlreadyExistsError(tenantID)
		}
		// Roll back the engine-side tenant creation on BaaS storage failure.
		rbCtx, cancel := rollbackContext(ctx)
		defer cancel()
		var rollback error
		if m.qrdbProvisioner != nil {
			rollback = m.deleteEngineTenantWithLeaderRetry(rbCtx, tenantID)
		}
		return nil, dberrors.Wrapf(errors.Join(err, m.createRollbackMarker(tenantID, idGenerated, err, rollback)), dberrors.ErrStorage, "iam.CreateTenant", "failed to create tenant")
	}

	// Provision tenant database infrastructure if a provisioner is configured.
	if m.provisioner != nil {
		if err := m.provisioner.ProvisionTenant(ctx, tenantID); err != nil {
			// Roll back: delete the tenant record since provisioning failed.
			rbCtx, cancel := rollbackContext(ctx)
			defer cancel()
			rollback := []error{m.storage.DeleteTenant(rbCtx, tenantID)}
			if m.qrdbProvisioner != nil {
				rollback = append(rollback, m.qrdbProvisioner.DeleteTenant(rbCtx, tenantID))
			}
			return nil, dberrors.Wrapf(errors.Join(err, m.createRollbackMarker(tenantID, idGenerated, err, errors.Join(rollback...))), dberrors.ErrInternal, "iam.CreateTenant", "failed to provision tenant database")
		}
	}

	// Provision tenant DEK if a DEK provisioner is configured.
	if m.dekProvisioner != nil {
		if err := m.dekProvisioner.ProvisionDEK(ctx, tenantID); err != nil {
			// Roll back: deprovision database and delete tenant record.
			rbCtx, cancel := rollbackContext(ctx)
			defer cancel()
			var rollback []error
			if m.provisioner != nil {
				rollback = append(rollback, m.provisioner.DeprovisionTenant(rbCtx, tenantID))
			}
			rollback = append(rollback, m.storage.DeleteTenant(rbCtx, tenantID))
			if m.qrdbProvisioner != nil {
				rollback = append(rollback, m.qrdbProvisioner.DeleteTenant(rbCtx, tenantID))
			}
			return nil, dberrors.Wrapf(errors.Join(err, m.createRollbackMarker(tenantID, idGenerated, err, errors.Join(rollback...))), dberrors.ErrInternal, "iam.CreateTenant", "failed to provision tenant DEK")
		}
	}

	// Seed the built-in roles. A tenant with no roles cannot hold a user:
	// every CreateUser that asks for authority names a role, and a name that
	// resolves to nothing fails the create. Seeding is therefore part of
	// creating the tenant, not a follow-up the operator is expected to know
	// about, and a seeding failure fails the whole creation rather than
	// leaving behind a tenant nothing can be provisioned into.
	if m.roleSeeder != nil {
		// The roles are written inside the tenant: go-qrdb refuses a
		// system-tenant caller writing into another tenant.
		if err := m.seedWithLeaderRetry(qrdbsdk.ContextWithTenant(ctx, tenantID), func(ctx context.Context) error {
			return m.roleSeeder.SeedBuiltInRoles(ctx, tenantID)
		}); err != nil {
			rbCtx, cancel := rollbackContext(ctx)
			defer cancel()
			return nil, dberrors.Wrapf(errors.Join(err, m.createRollbackMarker(tenantID, idGenerated, err, m.rollbackCreate(rbCtx, tenantID))), dberrors.ErrInternal, "iam.CreateTenant", "failed to seed tenant built-in roles")
		}
	}

	// Seed the tenant's prompt set. The seeder deletes its own writes when it
	// fails, so rolling back the steps above leaves nothing behind. A tenant
	// whose prompts could not be copied is refused rather than created half
	// configured, the same reasoning as the roles above.
	if m.promptSeeder != nil {
		if err := m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
			return m.promptSeeder.SeedTenant(ctx, tenantID)
		}); err != nil {
			// The roles seeded above are this creation's own step to undo,
			// innermost first: the tenant's deletion would not remove them.
			rbCtx, cancel := rollbackContext(ctx)
			defer cancel()
			var unseed error
			if m.roleSeeder != nil {
				unseed = m.roleSeeder.DeleteBuiltInRoles(rbCtx, tenantID)
			}
			return nil, dberrors.Wrapf(errors.Join(err, m.createRollbackMarker(tenantID, idGenerated, err, errors.Join(unseed, m.rollbackCreate(rbCtx, tenantID)))), dberrors.ErrInternal, "iam.CreateTenant", "failed to seed tenant prompt set")
		}
	}

	// The tenant is fully seeded: bind its first admin, as the engine would
	// have, and undo the whole creation when that fails.
	if firstAdmin != nil {
		if err := firstAdmin.bind(ctx, tenantID, opts.Name); err != nil {
			rbCtx, cancel := rollbackContext(ctx)
			defer cancel()
			var unseed []error
			if purger, ok := m.promptSeeder.(TenantPromptPurger); ok {
				unseed = append(unseed, purger.PurgeTenant(rbCtx, tenantID))
			}
			if m.roleSeeder != nil {
				unseed = append(unseed, m.roleSeeder.DeleteBuiltInRoles(rbCtx, tenantID))
			}
			undo := errors.Join(errors.Join(unseed...), m.rollbackCreate(rbCtx, tenantID))
			return nil, &qrdbtenant.FirstAdminBindError{TenantID: tenantID, Cause: err, UndoErr: undo}
		}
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

// rollbackCreate undoes every provisioning step CreateTenant took before a
// seeding step failed, innermost first. Every step is attempted; the failures
// are returned joined so the caller reports a tenant left partly provisioned
// instead of hiding it.
// rollbackContext returns the context a failed creation's rollback runs on:
// ctx's values without its cancellation, bounded by tenantRollbackTimeout.
func rollbackContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), tenantRollbackTimeout)
}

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

// deferredFirstAdmin holds the first-admin binder of a create and the tenant
// the engine committed, so the binder runs after this manager's own steps.
type deferredFirstAdmin struct {
	binder qrdbsdk.FirstAdminBinder
	info   *qrdbsdk.ServiceTenantInfo
	ctx    context.Context
}

// deferFirstAdmin returns opts with their first-admin binder, if any,
// replaced by one that only records what the engine passes it, and the
// deferral that runs the original later. Without a binder it returns opts
// unchanged and nil.
func deferFirstAdmin(opts []qrdbsdk.CreateTenantOption) ([]qrdbsdk.CreateTenantOption, *deferredFirstAdmin) {
	binder := qrdbtenant.FirstAdminOf(opts...)
	if binder == nil {
		return opts, nil
	}
	d := &deferredFirstAdmin{binder: binder}
	record := qrdbsdk.FirstAdminBinderFunc(func(ctx context.Context, info *qrdbsdk.ServiceTenantInfo) error {
		d.ctx, d.info = ctx, info
		return nil
	})
	deferred := make([]qrdbsdk.CreateTenantOption, 0, len(opts)+1)
	deferred = append(deferred, opts...)
	return append(deferred, qrdbsdk.WithFirstAdmin(record)), d
}

// bind runs the deferred binder on the context and tenant the engine handed
// it, or, when no engine create ran, on ctx bound to tenantID, as the engine
// would have.
func (d *deferredFirstAdmin) bind(ctx context.Context, tenantID, name string) error {
	bindCtx, info := d.ctx, d.info
	if bindCtx == nil {
		bindCtx = qrdbtenant.WithTenantID(ctx, tenantID)
	}
	if info == nil {
		info = &qrdbsdk.ServiceTenantInfo{ID: tenantID, Name: name}
	}
	return d.binder.BindFirstAdmin(bindCtx, info)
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

// TenantEngineCleanupError reports that DeleteTenant removed the tenant's
// catalog record but could not delete its qrdb engine tenant. The deletion is
// terminal: a replay finds no catalog record and answers not found, so the
// failure is never advertised as retryable, whatever Err is. Err is carried
// for the operator; it is kept out of Error so engine internals stay
// unnamed.
type TenantEngineCleanupError struct {
	TenantID string
	Err      error
}

func (e *TenantEngineCleanupError) Error() string {
	return "tenant " + e.TenantID + " was removed from the catalog but its engine tenant was not deleted"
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

// ReplayUnsafe reports that the catalog record is already gone, so a replay
// of the DELETE cannot finish the cleanup.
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
		// The users are read and removed inside the tenant: go-qrdb refuses a
		// system-tenant caller acting on another tenant's users. The audit
		// records the actor as this tenant-bound context gives it.
		tctx := qrdbsdk.ContextWithTenant(ctx, id)
		const userPage = 1000
		for {
			users, listErr := m.userStorage.ListUsers(tctx, id, ListOptions{Limit: userPage})
			if listErr != nil {
				return dberrors.Wrapf(listErr, dberrors.ErrStorage, "iam.DeleteTenant", "failed to list tenant users for deprovision")
			}
			if len(users) == 0 {
				break
			}
			if err := m.deprovisionTenantUsers(tctx, id, users); err != nil {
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
			return dberrors.Wrapf(&TenantEngineCleanupError{TenantID: id, Err: err},
				dberrors.ErrInternal, "iam.DeleteTenant", "qrdb engine tenant deletion failed")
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
