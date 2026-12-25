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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// A qrdb tenant ID is retired for good when its engine tenant is deleted, so
// a creation that a leader election interrupted must not be rolled back: the
// caller could never create that ID again. A creation of a caller-supplied ID
// therefore writes its tenant record first, marked unfinished
// (Tenant.Provisioning), and clears the mark as its last step. When an
// election outlasts the retries, the marked record and the engine tenant stay,
// and the same request sent again takes the record over and finishes it. Any
// other failure is rolled back and retires the ID.

// TenantProvisioning marks a tenant whose creation has not finished.
type TenantProvisioning struct {
	// Attempt names the one CreateTenant call that owns the creation. It is
	// random; a retry replaces it, which ends the earlier call's ownership.
	Attempt string `json:"attempt"`
	// Request is a digest of what the creation asked for. Only the same
	// request may resume it, because the engine tenant already carries the
	// first request's isolation, quotas and entitlements.
	Request string `json:"request"`
	// State is "" while the creation can be resumed and
	// TenantProvisioningRollingBack once its rollback has started.
	State string `json:"state,omitempty"`
}

// TenantProvisioningRollingBack is the TenantProvisioning.State of a creation
// whose rollback has started. It can no longer be resumed.
const TenantProvisioningRollingBack = "rolling-back"

// QRDBTenantProber is an optional interface of a QRDBTenantProvisioner. A
// creation can be resumed only when the provisioner implements it: it is how
// CreateTenant tells its own unfinished engine tenant from one that an
// earlier, failed deletion left behind, which must never be adopted.
type QRDBTenantProber interface {
	// EngineTenantExists reports whether the engine holds a live tenant id.
	EngineTenantExists(ctx context.Context, id string) (bool, error)
}

// resumableCreateStorage is the storage half of a resumable creation.
type resumableCreateStorage interface {
	selfRegistrationFenceStorage
	// swapsTenants reports whether the store can swap a tenant record.
	swapsTenants() bool
}

var (
	_ resumableCreateStorage = (*MemoryStorage)(nil)
	_ resumableCreateStorage = (*BackendStorage)(nil)
)

func (m *MemoryStorage) swapsTenants() bool { return true }

func (s *BackendStorage) swapsTenants() bool {
	_, ok := s.kv.(compareAndSwapKV)
	return ok && s.creator != nil
}

// errCreationNotOwned reports that the record no longer carries this call's
// attempt: a retry took the creation over.
var errCreationNotOwned = &IAMMessageError{Message: "tenant creation was taken over by another request"}

// tenantCreation is one CreateTenant call for a caller-supplied ID.
type tenantCreation struct {
	m       *DefaultTenantManager
	storage resumableCreateStorage
	prober  QRDBTenantProber
	tenant  *Tenant
	opts    CreateTenantOptions
}

// resumableCreation returns the resumable creation of tenant, or nil when the
// ID was generated (a retry gets a fresh one) or the wiring cannot resume.
func (m *DefaultTenantManager) resumableCreation(tenant *Tenant, opts CreateTenantOptions) *tenantCreation {
	if opts.ID == "" || m.qrdbProvisioner == nil {
		return nil
	}
	prober, ok := m.qrdbProvisioner.(QRDBTenantProber)
	if !ok {
		return nil
	}
	storage, ok := m.storage.(resumableCreateStorage)
	if !ok || !storage.swapsTenants() {
		return nil
	}
	return &tenantCreation{m: m, storage: storage, prober: prober, tenant: tenant, opts: opts}
}

// run creates the tenant, or resumes its unfinished creation. exists is
// whether the ID already has a record.
func (c *tenantCreation) run(ctx context.Context, exists bool) (*Tenant, error) {
	id := c.tenant.ID
	// One call per ID in this process: a second one must not take over a
	// creation that is still running.
	if _, running := c.m.creating.LoadOrStore(id, struct{}{}); running {
		return nil, tenantAlreadyExistsError(id)
	}
	defer c.m.creating.Delete(id)

	if err := c.mark(); err != nil {
		return nil, err
	}
	open := c.start
	if exists {
		open = c.takeOver
	}
	if err := open(ctx); err != nil {
		return nil, err
	}

	if err := c.createEngineTenant(ctx, exists); err != nil {
		return nil, err
	}
	if op, err := c.m.configureEngineTenant(ctx, id, c.opts); err != nil {
		if interrupted(ctx, err) {
			return nil, mapQRDBTenantError(op, err)
		}
		var undo []undoStep
		if exists {
			undo = c.m.undoContents(id) // an earlier call may have made them
		}
		marker, owned := c.rollBack(ctx, err, undo)
		if !owned {
			return nil, tenantAlreadyExistsError(id)
		}
		return nil, joinIntoQBError(mapQRDBTenantError(op, err), marker)
	}
	if undo, msg, err := c.m.provisionTenantContents(ctx, id, exists); err != nil {
		if interrupted(ctx, err) {
			return nil, dberrors.Wrapf(err, dberrors.ErrInternal, "iam.CreateTenant", msg)
		}
		marker, owned := c.rollBack(ctx, err, undo)
		if !owned {
			return nil, tenantAlreadyExistsError(id)
		}
		return nil, dberrors.Wrapf(errors.Join(err, marker), dberrors.ErrInternal, "iam.CreateTenant", msg)
	}
	return c.finish(ctx)
}

// interrupted reports whether err leaves the creation to be resumed: a leader
// election outlasted the retries, or the caller's own context ended.
func interrupted(ctx context.Context, err error) bool {
	return IsLeaderLoss(err) || ctx.Err() != nil
}

// mark stamps the tenant with a new attempt and the digest of its request.
func (c *tenantCreation) mark() error {
	attempt, err := xkms.Rand(16)
	if err != nil {
		return dberrors.Wrapf(err, dberrors.ErrInternal, "iam.CreateTenant", "failed to generate the creation attempt")
	}
	request, err := json.Marshal(struct {
		Name             string
		Isolation        string
		Quotas           TenantQuotas
		EngineQuotas     *qrdbsdk.Quotas
		Entitlements     *qrdbsdk.Entitlements
		SelfRegistration bool
	}{c.opts.Name, string(c.opts.IsolationType), c.tenant.Quotas, c.opts.EngineQuotas, c.opts.EngineEntitlements, c.opts.SelfRegistration != nil})
	if err != nil {
		return dberrors.Wrapf(err, dberrors.ErrInternal, "iam.CreateTenant", "failed to encode the creation request")
	}
	digest := sha256.Sum256(request)
	c.tenant.Provisioning = &TenantProvisioning{
		Attempt: hex.EncodeToString(attempt),
		Request: hex.EncodeToString(digest[:]),
	}
	return nil
}

// start writes the unfinished record of a new creation. An engine tenant that
// is live without a record belongs to no creation, so its ID is refused.
func (c *tenantCreation) start(ctx context.Context) error {
	id := c.tenant.ID
	live, err := c.prober.EngineTenantExists(ctx, id)
	if err != nil {
		return mapQRDBTenantError("iam.CreateTenant.provision", err)
	}
	if live {
		return tenantAlreadyExistsError(id)
	}
	err = c.m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		return c.m.storage.CreateTenant(ctx, c.tenant)
	})
	if err == nil {
		return nil
	}
	var qe *dberrors.QBError
	if errors.As(err, &qe) && qe.Code == dberrors.ErrAlreadyExists {
		return tenantAlreadyExistsError(id)
	}
	return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CreateTenant", "failed to create tenant")
}

// takeOver makes this call the owner of the ID's unfinished creation. A
// finished tenant is refused as existing.
func (c *tenantCreation) takeOver(ctx context.Context) error {
	id := c.tenant.ID
	check := func(t *Tenant) error {
		switch {
		case t.Provisioning == nil:
			return tenantAlreadyExistsError(id)
		case t.Provisioning.State != "":
			return unfinishedCreationError(id, "its rollback has started; delete the tenant")
		case t.SelfRegistration != nil && t.SelfRegistration.State != "":
			return unfinishedCreationError(id, "its registration is being completed or discarded")
		case t.Provisioning.Request != c.tenant.Provisioning.Request:
			return unfinishedCreationError(id, "it was started with other options; repeat the original request or delete the tenant")
		}
		return nil
	}
	err := c.swap(ctx, check, func(Tenant) Tenant { return *c.tenant })
	if err == nil {
		return nil
	}
	// A record that is gone or keeps changing is another caller's.
	var claim *SelfRegistrationClaimError
	if errors.As(err, &claim) {
		return tenantAlreadyExistsError(id)
	}
	var qe *dberrors.QBError
	if errors.As(err, &qe) && (qe.Code == dberrors.ErrAlreadyExists || qe.Code == dberrors.ErrConflict) {
		return err
	}
	return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CreateTenant", "failed to resume the tenant's creation")
}

// unfinishedCreationError refuses to resume id's creation. It is a conflict
// and not ErrAlreadyExists, which callers read as "the tenant is ready".
func unfinishedCreationError(id, reason string) error {
	return &dberrors.QBError{
		Code:    dberrors.ErrConflict,
		Op:      "iam.CreateTenant",
		Err:     &IAMMessageError{Message: "tenant " + id + " has an unfinished creation: " + reason},
		Context: map[string]interface{}{"tenant_id": id},
	}
}

// createEngineTenant creates the engine tenant. One that exists is this
// creation's own: start found none before it wrote the record.
func (c *tenantCreation) createEngineTenant(ctx context.Context, resumed bool) error {
	id := c.tenant.ID
	err := c.m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		return c.m.qrdbProvisioner.CreateTenant(ctx, id, c.opts.Name, string(c.opts.IsolationType))
	})
	if err == nil || errors.Is(err, qrdbsdk.ErrTenantExists) {
		return nil
	}
	mapped := mapQRDBTenantError("iam.CreateTenant.provision", err)
	if interrupted(ctx, err) {
		return mapped
	}
	// A refused create made no engine tenant, so only the record goes and the
	// ID stays free. A resumed creation may own an engine tenant from its
	// earlier attempt; its record stays, unless the engine says the ID is
	// already retired.
	var retired *qrdbsdk.TenantDeletedError
	if resumed && !errors.As(err, &retired) {
		return mapped
	}
	rbCtx, cancel := rollbackContext(ctx)
	defer cancel()
	rollback := c.beginRollback(rbCtx)
	if errors.Is(rollback, errCreationNotOwned) {
		return tenantAlreadyExistsError(id)
	}
	if rollback == nil {
		rollback = c.m.deleteTenantRecord(rbCtx, id)
	}
	if rollback != nil {
		return joinIntoQBError(mapped, &TenantRollbackError{TenantID: id, Err: rollback})
	}
	return mapped
}

// rollBack undoes the creation after cause and returns the marker its error
// must carry. owned is false when a retry took the creation over: everything
// it made is then the retry's, and nothing was undone.
func (c *tenantCreation) rollBack(ctx context.Context, cause error, undo []undoStep) (marker error, owned bool) {
	id := c.tenant.ID
	rbCtx, cancel := rollbackContext(ctx)
	defer cancel()
	if err := c.beginRollback(rbCtx); err != nil {
		if errors.Is(err, errCreationNotOwned) {
			return nil, false
		}
		return &TenantRollbackError{TenantID: id, Err: err}, true
	}
	return c.m.createRollbackMarker(id, false, cause, c.m.undoCreate(rbCtx, id, undo)), true
}

// beginRollback records that the creation is being undone, so that no retry
// takes it over meanwhile.
func (c *tenantCreation) beginRollback(ctx context.Context) error {
	return c.swapOwned(ctx, func(t Tenant) Tenant {
		p := *t.Provisioning
		p.State = TenantProvisioningRollingBack
		t.Provisioning = &p
		return t
	})
}

// finish clears the unfinished mark. The tenant is created once it returns
// without error; until then the creation can be resumed.
func (c *tenantCreation) finish(ctx context.Context) (*Tenant, error) {
	err := c.swapOwned(ctx, func(t Tenant) Tenant {
		t.Provisioning = nil
		*c.tenant = t
		return t
	})
	if errors.Is(err, errCreationNotOwned) {
		return nil, tenantAlreadyExistsError(c.tenant.ID)
	}
	if err != nil {
		return nil, dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CreateTenant", "failed to finish the tenant's creation")
	}
	return c.tenant, nil
}

// swapOwned applies next while the record still carries this call's attempt,
// and returns errCreationNotOwned when it does not.
func (c *tenantCreation) swapOwned(ctx context.Context, next func(Tenant) Tenant) error {
	attempt := c.tenant.Provisioning.Attempt
	err := c.swap(ctx, func(t *Tenant) error {
		if t.Provisioning == nil || t.Provisioning.Attempt != attempt {
			return errCreationNotOwned
		}
		return nil
	}, next)
	var claim *SelfRegistrationClaimError
	if errors.As(err, &claim) && claim.Reason == SelfRegistrationClaimFinished {
		return errCreationNotOwned // the record is gone
	}
	return err
}

func (c *tenantCreation) swap(ctx context.Context, check func(*Tenant) error, next func(Tenant) Tenant) error {
	return c.m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		_, err := c.storage.swapSelfRegistration(ctx, c.tenant.ID, check, next)
		return err
	})
}
