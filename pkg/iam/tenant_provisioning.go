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
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// A qrdb tenant ID is retired for good when its engine tenant is deleted, so
// a creation that a leader election interrupted must not be rolled back: the
// caller could never create that ID again. A creation of a caller-supplied ID
// therefore writes its tenant record first, marked unfinished
// (Tenant.Provisioning), and clears the mark as its last step. When an
// election outlasts the retries, the marked record and the engine tenant stay,
// and the same request sent again takes the record over and finishes it. Any
// other failure is rolled back and retires the ID. The marked record has no
// expiry: it stays until the request is repeated or the tenant is deleted.
//
// A marked tenant is refused to every caller but its own creation:
// GetTenant, CheckQuota (which every user, role and application create
// passes), CheckPolicyQuota and the engine updates answer
// *TenantUnfinishedError.

// TenantProvisioning marks a tenant whose creation has not finished.
type TenantProvisioning struct {
	// Attempt names the one CreateTenant call that owns the creation. It is
	// random; a retry replaces it, which ends the earlier call's ownership.
	// It is stored only: no tenant the manager returns carries it.
	Attempt string `json:"attempt,omitempty"`
	// Request is a digest of what the creation asked for, stored only like
	// Attempt. Only the same request may resume it, because the first
	// request's isolation, quotas, entitlements, settings and registration
	// are the ones its caller was promised.
	Request string `json:"request,omitempty"`
	// State is stored as "" while the creation can be resumed, which the
	// manager returns as TenantProvisioningUnfinished, and as
	// TenantProvisioningRollingBack once its rollback has started.
	State string `json:"state,omitempty"`
}

// The states of an unfinished creation.
const (
	// TenantProvisioningUnfinished: the same create request finishes it.
	TenantProvisioningUnfinished = "unfinished"
	// TenantProvisioningRollingBack: its rollback has started, so it can no
	// longer be resumed.
	TenantProvisioningRollingBack = "rolling-back"
)

// TenantUnfinishedError refuses the use of a tenant whose creation has not
// finished. It is carried by a QBError with the code ErrConflict.
type TenantUnfinishedError struct {
	TenantID string
}

// Error implements error.
func (e *TenantUnfinishedError) Error() string {
	return "tenant " + e.TenantID + " has an unfinished creation; repeat the create request or delete the tenant"
}

// creationKey is the context key of the creation a call belongs to.
type creationKey struct{}

// creationOwner names the attempt that creates a tenant.
type creationOwner struct {
	tenantID, attempt string
}

// refuseUnfinished refuses op on a tenant whose creation has not finished,
// unless ctx belongs to the very attempt that is creating it. An attempt that
// a retry has overtaken is refused like any other caller.
func refuseUnfinished(ctx context.Context, op string, t *Tenant) error {
	if t.Provisioning == nil {
		return nil
	}
	owner, ok := ctx.Value(creationKey{}).(creationOwner)
	if ok && owner.tenantID == t.ID && owner.attempt == t.Provisioning.Attempt {
		return nil
	}
	return &dberrors.QBError{
		Code:    dberrors.ErrConflict,
		Op:      op,
		Err:     &TenantUnfinishedError{TenantID: t.ID},
		Context: map[string]interface{}{"tenant_id": t.ID},
	}
}

// redactProvisioning returns t as callers may see it: an unfinished creation
// shows its state only.
func redactProvisioning(t *Tenant) *Tenant {
	if t == nil || t.Provisioning == nil {
		return t
	}
	out := *t
	state := t.Provisioning.State
	if state == "" {
		state = TenantProvisioningUnfinished
	}
	out.Provisioning = &TenantProvisioning{State: state}
	return &out
}

// TenantRecorder is an optional interface of a TenantManager: it reads a
// tenant whose creation may be unfinished, which GetTenant refuses. Only a
// caller that removes such tenants needs it.
type TenantRecorder interface {
	TenantRecord(ctx context.Context, id string) (*Tenant, error)
}

var _ TenantRecorder = (*DefaultTenantManager)(nil)

// TenantRecord returns the tenant id through tenants, unfinished or not. A
// manager that does not implement TenantRecorder answers with GetTenant.
func TenantRecord(ctx context.Context, tenants TenantManager, id string) (*Tenant, error) {
	if recorder, ok := tenants.(TenantRecorder); ok {
		return recorder.TenantRecord(ctx, id)
	}
	return tenants.GetTenant(ctx, id)
}

// TenantRecord returns the tenant id, unfinished or not. A caller that uses
// the tenant calls GetTenant.
func (m *DefaultTenantManager) TenantRecord(ctx context.Context, id string) (*Tenant, error) {
	t, err := m.loadTenant(ctx, id)
	return redactProvisioning(t), err
}

// loadTenant reads the stored record of id.
func (m *DefaultTenantManager) loadTenant(ctx context.Context, id string) (*Tenant, error) {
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
		return nil, unfinishedCreationError(id, "another request is creating it")
	}
	defer c.m.creating.Delete(id)

	if err := c.mark(); err != nil {
		return nil, err
	}
	// The steps may write into the tenant only while this attempt owns it, and
	// leave what a failed step made to this call: a seeder of an overtaken
	// attempt must not remove what the retry already relies on.
	ctx = context.WithValue(ctx, creationKey{}, creationOwner{tenantID: id, attempt: c.tenant.Provisioning.Attempt})
	ctx = tenantctx.WithCallerCleanup(ctx)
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
			return nil, c.lost(ctx)
		}
		return nil, joinIntoQBError(mapQRDBTenantError(op, err), marker)
	}
	if undo, msg, err := c.m.provisionTenantContents(ctx, id, exists); err != nil {
		if interrupted(ctx, err) {
			return nil, dberrors.Wrapf(err, dberrors.ErrInternal, "iam.CreateTenant", msg)
		}
		marker, owned := c.rollBack(ctx, err, undo)
		if !owned {
			return nil, c.lost(ctx)
		}
		return nil, dberrors.Wrapf(errors.Join(err, marker), dberrors.ErrInternal, "iam.CreateTenant", msg)
	}
	return c.finish(ctx)
}

// interrupted reports whether err leaves the creation to be resumed: a leader
// election outlasted the retries, or the step failed because the caller's own
// context ended. A step refused for another reason is not interrupted, even
// when the context has ended since.
func interrupted(ctx context.Context, err error) bool {
	if IsLeaderLoss(err) {
		return true
	}
	return ctx.Err() != nil &&
		(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
			dberrors.IsCanceled(err) || dberrors.Is(err, dberrors.ErrTimeout))
}

// lost is the answer to a call whose creation is no longer its own.
func (c *tenantCreation) lost(ctx context.Context) error {
	id := c.tenant.ID
	stored, err := c.m.storage.GetTenant(context.WithoutCancel(ctx), id)
	if err == nil && stored.Provisioning == nil {
		return tenantAlreadyExistsError(id)
	}
	return unfinishedCreationError(id, "another request took it over or deleted it")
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
		Settings         TenantSettings
		Quotas           TenantQuotas
		EngineQuotas     *qrdbsdk.Quotas
		Entitlements     *qrdbsdk.Entitlements
		SelfRegistration *TenantSelfRegistration
	}{c.opts.Name, string(c.opts.IsolationType), c.tenant.Settings, c.tenant.Quotas, c.opts.EngineQuotas, c.opts.EngineEntitlements, c.opts.SelfRegistration})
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
	var live bool
	err := c.m.seedWithLeaderRetry(ctx, func(ctx context.Context) (err error) {
		live, err = c.prober.EngineTenantExists(ctx, id)
		return err
	})
	if err != nil {
		return mapQRDBTenantError("iam.CreateTenant.provision", err)
	}
	if live {
		return c.taken(ctx)
	}
	err = c.m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		return c.m.storage.CreateTenant(ctx, c.tenant)
	})
	if err == nil {
		return nil
	}
	var qe *dberrors.QBError
	if errors.As(err, &qe) && qe.Code == dberrors.ErrAlreadyExists {
		return c.taken(ctx)
	}
	return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CreateTenant", "failed to create tenant")
}

// taken answers for an ID that start found in use: nil when the record is this
// call's own, whose write landed although an election hid the answer.
func (c *tenantCreation) taken(ctx context.Context) error {
	id := c.tenant.ID
	stored, err := c.m.storage.GetTenant(ctx, id)
	switch {
	case dberrors.IsNotFound(err):
		return tenantAlreadyExistsError(id)
	case err != nil:
		return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CreateTenant", "failed to read the tenant's record")
	case stored.Provisioning == nil:
		return tenantAlreadyExistsError(id)
	case stored.Provisioning.Attempt == c.tenant.Provisioning.Attempt:
		return nil
	}
	return unfinishedCreationError(id, "another request is creating it")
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
		return c.lost(ctx)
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
		return c.lost(ctx)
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
		return nil, c.lost(ctx)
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
