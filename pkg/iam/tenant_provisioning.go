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
	"slices"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/tenantcleanup"
	"github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// A qrdb tenant ID is retired for good when its engine tenant is deleted, so
// a creation whose outcome is unknown must not be rolled back: the caller
// could never create that ID again. A creation of a caller-supplied ID
// therefore writes its tenant record first, marked unfinished
// (Tenant.Provisioning), and clears the mark as its last step. The marked
// record and the engine tenant stay when an election outlasts the retries of
// any step, when the engine reports a deadline or a cancellation of its own for
// its create, and when the record's own update fails while the caller still
// waits. The same request sent again takes the record over and finishes it. Any
// other failure is rolled back, the caller's own cancelled request or passed
// deadline among them, and the ID is retired only when the rollback deleted the
// creation's engine tenant. The marked record stays until the request is
// repeated or the tenant is deleted.
//
// The record also holds the creation for the one request working on it, on
// every node: until TenantProvisioning.LeaseUntil, a repeated create and a
// DELETE answer a conflict (409). A request that keeps the record gives the
// lease up when it returns, unless its engine create ended with an unknown
// outcome, as after a leader loss or a deadline that the engine reports: that
// create may still commit, and a record removed before it does would leave an
// engine tenant that nobody can delete.
// The lease then ends tenantLateWriteGrace, one minute, after the request
// returned, and the same request resumes the creation. After a node was lost,
// the lease runs out within tenantCreationLease, five minutes. A DELETE holds
// the record it marked in the same way: another one is a conflict until it
// returns, or until its lease runs out.
//
// The record also proves which engine tenant is this tenant's. The engine
// tenant is created under the creation's token name and renamed to the
// requested name only after the record says EngineOwned. A tenant the engine
// already holds under another name is someone else's: the creation answers
// already exists and never touches it. An engine tenant is deleted only when
// the record says EngineOwned or the live name is the token name, so an ID
// that only the engine holds is not found to DeleteTenant. A creation makes
// contents only after the record says EngineOwned, so a creation or a deletion
// without that proof removes the record and nothing else that the ID holds. A
// deletion first marks the record TenantProvisioningDeleting and removes it
// last, so a deletion that stopped anywhere can be sent again.
//
// A marked tenant is refused to every caller but its own creation:
// GetTenant, CheckQuota (which every user, role and application create
// passes), CheckPolicyQuota and the engine updates answer
// *TenantUnfinishedError.

// TenantProvisioning marks a tenant whose creation has not finished.
type TenantProvisioning struct {
	// Attempt names the one CreateTenant call that owns the creation. It is
	// random; a retry replaces it, which ends the earlier call's ownership.
	// A deleting mark carries the token of the DELETE that removes the tenant
	// instead, which a repeated DELETE replaces in the same way. It is stored
	// only: no tenant the manager returns carries it.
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
	// Engine is the token of the engine tenant's creation, stored only. It is
	// made once for a creation and kept when a retry takes it over: the
	// engine tenant is created under the name engineCreationName(Engine), so
	// a live engine tenant with that exact name is this creation's own.
	Engine string `json:"engine,omitempty"`
	// EngineOwned is set, stored only, once the engine tenant is proven to be
	// this creation's (or, while a deletion runs, this tenant's).
	EngineOwned bool `json:"engine_owned,omitempty"`
	// LeaseUntil is when the running call's hold on the record ends, stored
	// only. Until then no other request takes the creation over, and no other
	// DELETE removes the record. A creation that returns and keeps the record
	// gives it up, or shortens it to tenantLateWriteGrace when its engine
	// create may still commit. A DELETE renews it before each step and gives
	// it up when it fails; without an engine it keeps tenantLateWriteGrace
	// when a write may still land. The lease of a call that was lost runs out.
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	// Emptied is set, stored only, once a deletion has removed the tenant's
	// users and prompts and what its own store holds beside its policies. A
	// repeated DELETE then starts at the key, since that store may not open
	// any more. The policy sync of the server reads it too: while the policies
	// of a deleting tenant cannot be loaded and none are remembered, only an
	// emptied tenant's barrier and DELETE are exempt from the deny.
	Emptied bool `json:"emptied,omitempty"`
}

// engineCreationName is the engine tenant's name while its creation runs.
func engineCreationName(token string) string {
	return "creating:" + token
}

// The states of an unfinished creation.
const (
	// TenantProvisioningUnfinished: the same create request finishes it.
	TenantProvisioningUnfinished = "unfinished"
	// TenantProvisioningRollingBack: its rollback has started, so it can no
	// longer be resumed.
	TenantProvisioningRollingBack = "rolling-back"
	// TenantProvisioningDeleting: a DELETE has started to destroy the tenant;
	// repeating the DELETE finishes it.
	TenantProvisioningDeleting = "deleting"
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

// TenantEmptiedReader is an optional interface of a TenantManager. It is for
// the policy sync of the server alone: no API shows what it reads.
type TenantEmptiedReader interface {
	// TenantEmptied reports whether a running deletion of the tenant id has
	// already emptied the tenant's own store.
	TenantEmptied(ctx context.Context, id string) (bool, error)
}

var _ TenantEmptiedReader = (*DefaultTenantManager)(nil)

// TenantEmptied implements TenantEmptiedReader.
func (m *DefaultTenantManager) TenantEmptied(ctx context.Context, id string) (bool, error) {
	t, err := m.loadTenant(ctx, id)
	if err != nil {
		return false, err
	}
	return emptied(t), nil
}

// emptied reports whether a deletion has emptied the own store of t.
func emptied(t *Tenant) bool {
	p := t.Provisioning
	return p != nil && p.State == TenantProvisioningDeleting && p.Emptied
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
// creation can be resumed only when the provisioner implements it. It is how
// CreateTenant and DeleteTenant tell an engine tenant that a creation made
// from one that anybody else made: the creation names its engine tenant with
// its own token and renames it once the catalog record says it owns it.
type QRDBTenantProber interface {
	// EngineTenant reports whether the engine holds a live tenant id, and
	// under which name.
	EngineTenant(ctx context.Context, id string) (name string, live bool, err error)
	// RenameEngineTenant gives the live engine tenant id the name name.
	RenameEngineTenant(ctx context.Context, id, name string) error
}

// resumableCreateStorage is the storage half of a resumable creation.
type resumableCreateStorage interface {
	selfRegistrationFenceStorage
	// swapsTenants reports whether the store can swap a tenant record and
	// remove one conditionally.
	swapsTenants() bool
	// removeTenantRecord removes the record of tenantID, and nothing else,
	// while check accepts it. A record that is not there is not found.
	removeTenantRecord(ctx context.Context, tenantID string, check func(*Tenant) error) error
	// cascadeTenant removes part of what the storage holds of the tenant id,
	// never its record. Nothing is removed once check refuses the stored
	// record or ctx has ended. A nil check accepts every record.
	cascadeTenant(ctx context.Context, id string, part cascadePart, check func(*Tenant) error) error
}

// cascadePart names a part of what a storage holds of a tenant. The tenant's
// own store refuses every access once its engine tenant is retired, so a
// removal empties it before that, and the system catalog after it.
type cascadePart int

const (
	// cascadeTenantStore is what the tenant's own store holds, except its
	// access policies: they apply until the engine tenant is gone.
	cascadeTenantStore cascadePart = iota
	// cascadeTenantPolicies is the access policies in the tenant's own store.
	// Only a manager without an engine removes them: an engine removes them
	// with its tenant.
	cascadeTenantPolicies
	// cascadeCatalog is everything that is held outside the tenant's own
	// store.
	cascadeCatalog
)

var (
	_ resumableCreateStorage = (*MemoryStorage)(nil)
	_ resumableCreateStorage = (*BackendStorage)(nil)
)

func (m *MemoryStorage) swapsTenants() bool { return true }

func (s *BackendStorage) swapsTenants() bool {
	_, ok := s.kv.(compareAndSwapKV)
	return ok && s.creator != nil && s.deleter != nil
}

// errTenantSwapUnsupported refuses a tenant create or delete on a store that
// cannot hold a tenant record for one request.
var errTenantSwapUnsupported = errors.New("iam: tenant storage cannot swap and conditionally delete a tenant record")

// refuseUnguardedStore refuses op, before it changes anything, on a store that
// knows conditional record writes but whose backend lacks one of them: without
// it a create cannot keep its ID and a delete cannot mark its record.
func (m *DefaultTenantManager) refuseUnguardedStore(op, id string) error {
	storage, ok := m.storage.(resumableCreateStorage)
	if !ok || storage.swapsTenants() {
		return nil
	}
	return &dberrors.QBError{
		Code:    dberrors.ErrInternal,
		Op:      op,
		Err:     errTenantSwapUnsupported,
		Context: map[string]interface{}{"tenant_id": id},
	}
}

// errCreationNotOwned reports that the record no longer carries this call's
// attempt: a retry took the creation over.
var errCreationNotOwned = &IAMMessageError{Message: "tenant creation was taken over by another request"}

// errCreationFinished reports that the record is the finished tenant that
// this call's own finishing swap wrote, although its answer was lost.
var errCreationFinished = &IAMMessageError{Message: "tenant creation was finished by this request"}

// errCreationTakenOver ends takeOver's swap on a record that this call's own
// takeover wrote, although its answer was lost.
var errCreationTakenOver = &IAMMessageError{Message: "tenant creation was taken over by this request"}

// clock reads the clock of the creation lease.
func (m *DefaultTenantManager) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// tenantCreation is one CreateTenant call for a caller-supplied ID.
type tenantCreation struct {
	m       *DefaultTenantManager
	storage resumableCreateStorage
	prober  QRDBTenantProber
	tenant  *Tenant
	opts    CreateTenantOptions
	// kept is set when the call returns and leaves its record to be resumed.
	kept bool
	// engineUnknown is set with kept when the engine create ended with an
	// unknown outcome: it may still commit after the call returned.
	engineUnknown bool
	// finishing is set once the finishing swap has been sent. A record
	// without a mark whose Created is this call's is then this call's own
	// committed write, which done holds once a swap has read it.
	finishing bool
	done      *Tenant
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
//
// The record holds the creation for this call until its lease ends, on every
// node: no other request takes it over and no DELETE removes it meanwhile.
// The creation itself ends tenantCreationTimeout after it started, before
// its lease does, so a call that is still running has stopped writing when
// another may take its record over. A call that returns and keeps the record
// to be resumed gives the lease up at once, unless its engine create may still
// commit (see release).
func (c *tenantCreation) run(ctx context.Context, exists bool) (*Tenant, error) {
	start := c.m.clock()
	if err := c.mark(start); err != nil {
		return nil, err
	}
	// The steps may write into the tenant only while this attempt owns it, and
	// leave what a failed step made to this call: a seeder of an overtaken
	// attempt must not remove what the retry already relies on.
	ctx = context.WithValue(ctx, creationKey{}, creationOwner{tenantID: c.tenant.ID, attempt: c.tenant.Provisioning.Attempt})
	ctx = tenantcleanup.WithCallerCleanup(ctx)
	end := start.Add(tenantCreationTimeout)
	stepCtx, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	// The engine create does not end with the caller (see createEngineTenant).
	engineCtx, cancelEngine := context.WithDeadline(context.WithoutCancel(ctx), end)
	defer cancelEngine()

	tenant, err := c.steps(ctx, stepCtx, engineCtx, exists)
	if err != nil && c.kept {
		if done := c.release(ctx); done != nil {
			return done, nil
		}
	}
	return tenant, err
}

// steps runs the creation under ctx; caller is the request's own context and
// engineCtx the one of the engine create.
func (c *tenantCreation) steps(caller, ctx, engineCtx context.Context, exists bool) (*Tenant, error) {
	id := c.tenant.ID
	open := c.start
	if exists {
		open = c.takeOver
	}
	if err := open(ctx); err != nil {
		c.kept = interrupted(err)
		return nil, err
	}

	if err := c.createEngineTenant(caller, ctx, engineCtx); err != nil {
		return nil, err
	}
	if err := c.renameEngineTenant(ctx); err != nil {
		return nil, c.failed(ctx, mapQRDBTenantError("iam.CreateTenant.rename", err), err, exists)
	}
	if op, err := c.m.configureEngineTenant(ctx, id, c.opts); err != nil {
		return nil, c.failed(ctx, mapQRDBTenantError(op, err), err, exists)
	}
	if undo, msg, err := c.m.provisionTenantContents(ctx, id, exists); err != nil {
		if interrupted(err) {
			c.kept = true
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

// failed answers for an engine step after the engine create that failed with
// err: a leader loss keeps the record, anything else rolls the creation back.
// A resumed creation also undoes the contents an earlier call may have made.
func (c *tenantCreation) failed(ctx context.Context, mapped, err error, resumed bool) error {
	if interrupted(err) {
		c.kept = true
		return mapped
	}
	var undo []undoStep
	if resumed {
		undo = c.m.undoContents(c.tenant.ID)
	}
	marker, owned := c.rollBack(ctx, err, undo)
	if !owned {
		return c.lost(ctx)
	}
	return joinIntoQBError(mapped, marker)
}

// interrupted reports whether err leaves the creation to be resumed: a leader
// election outlasted the retries. Any other failure, the caller's own
// cancellation or deadline among them, rolls the creation back.
func interrupted(err error) bool {
	return IsLeaderLoss(err)
}

// endedContext reports whether err says only that a context ended.
func endedContext(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		dberrors.IsCanceled(err) || dberrors.Is(err, dberrors.ErrTimeout)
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

// mark stamps the tenant with a new attempt, the digest of its request and
// the lease of a creation that starts at start.
func (c *tenantCreation) mark(start time.Time) error {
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
	engine, err := xkms.Rand(16)
	if err != nil {
		return dberrors.Wrapf(err, dberrors.ErrInternal, "iam.CreateTenant", "failed to generate the engine tenant's token")
	}
	digest := sha256.Sum256(request)
	c.tenant.Provisioning = &TenantProvisioning{
		Attempt:    hex.EncodeToString(attempt),
		Request:    hex.EncodeToString(digest[:]),
		Engine:     hex.EncodeToString(engine),
		LeaseUntil: start.Add(tenantCreationLease),
	}
	return nil
}

// start writes the unfinished record of a new creation. An engine tenant that
// is live without a record belongs to no creation, so its ID is refused.
func (c *tenantCreation) start(ctx context.Context) error {
	id := c.tenant.ID
	var live bool
	err := c.m.seedWithLeaderRetry(ctx, func(ctx context.Context) (err error) {
		_, live, err = c.prober.EngineTenant(ctx, id)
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
	failed := dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CreateTenant", "failed to create tenant")
	// A write that the caller's end cut off may still have landed.
	if !interrupted(err) && ctx.Err() != nil {
		if marker, owned := c.rollBack(ctx, err, nil); owned {
			return joinIntoQBError(failed, marker)
		}
	}
	return failed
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
// finished tenant is refused as existing, and a creation whose lease has not
// ended as still running. A record that already carries this call's attempt is
// its own takeover, whose answer was lost.
func (c *tenantCreation) takeOver(ctx context.Context) error {
	id := c.tenant.ID
	// The engine token is the creation's, not the attempt's: the engine tenant
	// an earlier attempt made carries it.
	keepEngine := func(p *TenantProvisioning) {
		if p.Engine != "" {
			c.tenant.Provisioning.Engine = p.Engine
			c.tenant.Provisioning.EngineOwned = p.EngineOwned
		}
	}
	check := func(t *Tenant) error {
		switch {
		case t.Provisioning == nil:
			return tenantAlreadyExistsError(id)
		case t.Provisioning.State == "" && t.Provisioning.Attempt == c.tenant.Provisioning.Attempt:
			keepEngine(t.Provisioning)
			return errCreationTakenOver
		case t.Provisioning.State == TenantProvisioningDeleting:
			return unfinishedCreationError(id, "it is being deleted; repeat the delete")
		case t.Provisioning.State != "":
			return unfinishedCreationError(id, "its rollback has started; delete the tenant")
		case t.Provisioning.LeaseUntil.After(c.m.clock()):
			return unfinishedCreationError(id, "another request is creating it")
		case t.SelfRegistration != nil && t.SelfRegistration.State != "":
			return unfinishedCreationError(id, "its registration is being completed or discarded")
		case t.Provisioning.Request != c.tenant.Provisioning.Request:
			return unfinishedCreationError(id, "it was started with other options; repeat the original request or delete the tenant")
		}
		return nil
	}
	err := c.swap(ctx, check, func(t Tenant) Tenant {
		keepEngine(t.Provisioning)
		return *c.tenant
	})
	if err == nil || errors.Is(err, errCreationTakenOver) {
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

// createEngineTenant creates the engine tenant under the creation's token
// name and records that the creation owns it. The probe in start and this
// create are two steps, so an engine tenant that exists is this creation's
// only when it carries the token name: the engine stores a tenant with its
// name in one step. Any other is someone else's, and the ID is refused
// without touching it. A record that already owns its engine tenant skips
// the create.
//
// A create that the caller's end cut off may still commit after a rollback
// has looked for it, so the create and its probe run under engineCtx, which
// ends with the creation only; the caller's context is checked afterwards.
// When the creation's own end cuts the create off, or the engine reports a
// deadline or a cancellation of its own, its outcome is unknown and the record
// stays, as after a leader loss. The create may then still commit, so release
// keeps the lease for tenantLateWriteGrace. One call may send the create more than once, and a lost try may still commit after a
// later one was refused: a refusal rolls the creation back only when no
// earlier try was lost. A try that finds the engine tenant existing settles
// the lost ones, since the token name then proves whose it is.
func (c *tenantCreation) createEngineTenant(caller, ctx, engineCtx context.Context) error {
	id := c.tenant.ID
	if c.tenant.Provisioning.EngineOwned {
		return nil
	}
	want := engineCreationName(c.tenant.Provisioning.Engine)
	unknown := func(err error) bool {
		return interrupted(err) || endedContext(err)
	}
	var lostTry bool
	err := c.m.seedWithLeaderRetry(engineCtx, func(ctx context.Context) error {
		err := c.m.qrdbProvisioner.CreateTenant(ctx, id, want, string(c.opts.IsolationType))
		lostTry = lostTry || unknown(err)
		return err
	})
	if errors.Is(err, qrdbsdk.ErrTenantExists) {
		lostTry = false
		var ours bool
		err = c.m.seedWithLeaderRetry(engineCtx, func(ctx context.Context) error {
			name, live, err := c.prober.EngineTenant(ctx, id)
			ours = live && name == want
			return err
		})
		if err == nil && !ours {
			return c.foreign(ctx)
		}
	}
	if err == nil {
		if ended := caller.Err(); ended != nil {
			// The rollback finds the engine tenant by its token name.
			marker, owned := c.rollBack(ctx, ended, nil)
			if !owned {
				return c.lost(ctx)
			}
			return joinIntoQBError(mapQRDBTenantError("iam.CreateTenant.provision", ended), marker)
		}
		return c.ownEngineTenant(ctx)
	}
	mapped := mapQRDBTenantError("iam.CreateTenant.provision", err)
	if lostTry || unknown(err) {
		c.kept = true
		c.engineUnknown = true
		return mapped
	}
	return c.refused(ctx, mapped, err)
}

// refused rolls back a creation whose engine create the engine refused, new
// or resumed alike. An engine tenant goes only when the token name or the
// record proves it is this creation's, and only then is the ID retired: a
// refused create made none, so otherwise the ID stays free.
func (c *tenantCreation) refused(ctx context.Context, mapped, cause error) error {
	id := c.tenant.ID
	rbCtx, cancel := rollbackContext(ctx)
	defer cancel()
	rollback := c.beginRollback(rbCtx)
	if errors.Is(rollback, errCreationNotOwned) {
		return c.lost(ctx)
	}
	var deleted bool
	if rollback == nil {
		deleted, rollback = c.m.deleteOwnedEngineTenant(rbCtx, id, c.tenant.Provisioning)
		if rollback == nil {
			rollback = c.removeRecord(rbCtx)
		}
	}
	if rollback != nil {
		c.release(ctx)
	}
	switch {
	case deleted:
		return joinIntoQBError(mapped, c.m.createRollbackMarker(id, false, cause, rollback))
	case rollback != nil:
		return joinIntoQBError(mapped, &TenantRollbackError{TenantID: id, Err: rollback})
	}
	return mapped
}

// ownEngineTenant records that the engine tenant is this creation's. Until it
// is stored, the token name is the only proof, so a failure keeps the record
// for a retry, unless the caller has ended: the creation is then rolled back.
func (c *tenantCreation) ownEngineTenant(ctx context.Context) error {
	err := c.swapOwned(ctx, func(t Tenant) Tenant {
		p := *t.Provisioning
		p.EngineOwned = true
		t.Provisioning = &p
		return t
	})
	if errors.Is(err, errCreationNotOwned) {
		return c.lost(ctx)
	}
	if err != nil {
		mapped := dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CreateTenant", "failed to record the engine tenant's owner")
		if interrupted(err) || ctx.Err() == nil {
			c.kept = true
			return mapped
		}
		marker, owned := c.rollBack(ctx, err, nil)
		if !owned {
			return c.lost(ctx)
		}
		return joinIntoQBError(mapped, marker)
	}
	c.tenant.Provisioning.EngineOwned = true
	return nil
}

// renameEngineTenant gives the owned engine tenant the requested name. It is
// repeated by a resumed creation, which cannot know whether it landed.
func (c *tenantCreation) renameEngineTenant(ctx context.Context) error {
	return c.m.seedWithLeaderRetry(ctx, func(ctx context.Context) error {
		return c.prober.RenameEngineTenant(ctx, c.tenant.ID, c.opts.Name)
	})
}

// removeRecord removes this creation's record, and nothing else that the ID
// holds. A record that is gone or that a DELETE has taken over is done: this
// creation no longer has one.
func (c *tenantCreation) removeRecord(ctx context.Context) error {
	attempt := c.tenant.Provisioning.Attempt
	err := c.m.removeRecordWithLeaderRetry(ctx, c.tenant.ID, func(t *Tenant) error {
		if t.Provisioning == nil || t.Provisioning.Attempt != attempt {
			return errCreationNotOwned
		}
		return nil
	})
	if errors.Is(err, errCreationNotOwned) {
		return nil
	}
	return unlessGone(err)
}

// foreign answers for an ID whose engine tenant another caller made: only
// this creation's record goes, and the engine tenant is never touched.
func (c *tenantCreation) foreign(ctx context.Context) error {
	id := c.tenant.ID
	rbCtx, cancel := rollbackContext(ctx)
	defer cancel()
	rollback := c.beginRollback(rbCtx)
	if errors.Is(rollback, errCreationNotOwned) {
		return c.lost(ctx)
	}
	if rollback == nil {
		rollback = c.removeRecord(rbCtx)
	}
	if rollback != nil {
		c.release(ctx)
		return joinIntoQBError(tenantAlreadyExistsError(id), &TenantRollbackError{TenantID: id, Err: rollback})
	}
	return tenantAlreadyExistsError(id)
}

// rollBack undoes the creation after cause and returns the marker its error
// must carry. owned is false when a retry took the creation over: everything
// it made is then the retry's, and nothing was undone. A creation that turns
// out to be finished is not undone either: c.done then holds the tenant. A
// rollback that leaves the record gives its lease up.
func (c *tenantCreation) rollBack(ctx context.Context, cause error, undo []undoStep) (marker error, owned bool) {
	id := c.tenant.ID
	rbCtx, cancel := rollbackContext(ctx)
	defer cancel()
	if err := c.beginRollback(rbCtx); err != nil {
		if errors.Is(err, errCreationNotOwned) {
			return nil, false
		}
		if errors.Is(err, errCreationFinished) {
			return nil, true
		}
		c.release(ctx)
		return &TenantRollbackError{TenantID: id, Err: err}, true
	}
	rollback := c.undo(rbCtx, undo)
	if rollback != nil {
		c.release(ctx)
	}
	return c.m.createRollbackMarker(id, false, cause, rollback), true
}

// undo undoes a creation whose rollback has begun: what the tenant's own store
// holds, the undo steps, innermost first, the engine tenant, what the catalog
// holds of the ID, then the record. A creation that owns no engine tenant made
// no contents: what the ID holds is someone else's, and only the record goes.
// It stops at the first step that fails, since a later step removes what the
// failed one needs to run again: the key and the database that a store is read
// with, and the engine tenant. DeleteTenant then finishes the removal. A step
// that finds nothing to remove is done: a resumed creation undoes contents
// that may never have been made.
func (c *tenantCreation) undo(ctx context.Context, undo []undoStep) error {
	id := c.tenant.ID
	owned, err := c.m.ownsEngineTenant(ctx, id, c.tenant.Provisioning)
	if err != nil {
		return err
	}
	if !owned {
		return c.removeRecord(ctx)
	}
	attempt := c.tenant.Provisioning.Attempt
	check := func(t *Tenant) error {
		if t.Provisioning == nil || t.Provisioning.Attempt != attempt {
			return errCreationNotOwned
		}
		return nil
	}
	if err := unlessGone(c.storage.cascadeTenant(ctx, id, cascadeTenantStore, check)); err != nil {
		return err
	}
	for _, step := range slices.Backward(undo) {
		if err := unlessGone(step(ctx)); err != nil {
			return err
		}
	}
	if _, err := c.m.deleteOwnedEngineTenant(ctx, id, &TenantProvisioning{EngineOwned: true}); err != nil {
		return err
	}
	if err := c.storage.cascadeTenant(ctx, id, cascadeCatalog, check); err != nil {
		return err
	}
	return c.removeRecord(ctx)
}

// ownsContents reports whether what the ID of the tenant t holds is t's own. A
// finished tenant owns it, and so does a tenant that was never made for an
// engine. An unfinished creation owns it only with the engine tenant, since it
// makes no contents before its record says that it owns that.
func (m *DefaultTenantManager) ownsContents(ctx context.Context, t *Tenant) (bool, error) {
	if t.Provisioning == nil || (m.qrdbProvisioner == nil && t.Provisioning.Engine == "") {
		return true, nil
	}
	return m.ownsEngineTenant(ctx, t.ID, t.Provisioning)
}

// errEngineOwnerUnknown says that no engine can be asked whose tenant an
// unfinished creation's ID names.
var errEngineOwnerUnknown = errors.New("iam: no engine can tell whose tenant the ID names")

// ownsEngineTenant reports whether p proves that the engine tenant id is the
// tenant's: p says so, or the live engine tenant carries p's token name. When
// p names an engine tenant that the manager cannot ask for, it is an error:
// nothing says whose the tenant is.
func (m *DefaultTenantManager) ownsEngineTenant(ctx context.Context, id string, p *TenantProvisioning) (bool, error) {
	if p.EngineOwned {
		return true, nil
	}
	if p.Engine == "" {
		return false, nil
	}
	prober, ok := m.qrdbProvisioner.(QRDBTenantProber)
	if !ok {
		return false, errEngineOwnerUnknown
	}
	var name string
	var live bool
	err := m.seedWithLeaderRetry(ctx, func(ctx context.Context) (err error) {
		name, live, err = prober.EngineTenant(ctx, id)
		return err
	})
	return err == nil && live && name == engineCreationName(p.Engine), err
}

// deleteOwnedEngineTenant deletes the engine tenant of id only when p proves
// it is the tenant's (ownsEngineTenant). Any other engine tenant is left, and
// one that is gone is done. deleted reports whether this call deleted one.
func (m *DefaultTenantManager) deleteOwnedEngineTenant(ctx context.Context, id string, p *TenantProvisioning) (deleted bool, err error) {
	if m.qrdbProvisioner == nil {
		return false, nil
	}
	if owned, err := m.ownsEngineTenant(ctx, id, p); err != nil || !owned {
		return false, err
	}
	if err := m.deleteEngineTenantWithLeaderRetry(ctx, id); err != nil {
		return false, unlessGone(err)
	}
	return true, nil
}

// beginRollback records that the creation is being undone, so that no retry
// takes it over meanwhile. The rollback runs detached from the creation's
// context, so its lease covers the rollback's own bound.
func (c *tenantCreation) beginRollback(ctx context.Context) error {
	lease := c.m.clock().Add(tenantRollbackTimeout + time.Minute)
	return c.swapOwned(ctx, func(t Tenant) Tenant {
		p := *t.Provisioning
		p.State = TenantProvisioningRollingBack
		p.LeaseUntil = lease
		t.Provisioning = &p
		return t
	})
}

// release gives up the lease of a creation whose record stays, while the
// record still carries this attempt. After an engine create of unknown outcome
// it shortens the lease to tenantLateWriteGrace from now instead, and never
// moves it later: the create may still commit, and until the lease ends the
// same request and a DELETE are refused, so neither misses its engine tenant.
// When the write of the lease fails too, the full lease runs out. It returns
// the tenant when it finds this call's own finished record.
func (c *tenantCreation) release(ctx context.Context) *Tenant {
	rbCtx, cancel := rollbackContext(ctx)
	defer cancel()
	var grace time.Time
	if c.engineUnknown {
		grace = c.m.clock().Add(tenantLateWriteGrace)
	}
	err := c.swapOwned(rbCtx, func(t Tenant) Tenant {
		p := *t.Provisioning
		if grace.Before(p.LeaseUntil) {
			p.LeaseUntil = grace
		}
		t.Provisioning = &p
		return t
	})
	if errors.Is(err, errCreationFinished) {
		return c.done
	}
	return nil
}

// finish clears the unfinished mark. The tenant is created once it returns
// without error. Its outcome is unknown when it fails, so the record is kept
// and the creation can be resumed; a later swap of this call that finds the
// finished record (see swapOwned) returns the tenant. When the caller's end
// failed it, nobody is left to resume the creation: it is rolled back like any
// other cancelled step, unless the swap had committed.
func (c *tenantCreation) finish(ctx context.Context) (*Tenant, error) {
	c.finishing = true
	var finished Tenant
	err := c.swapOwned(ctx, func(t Tenant) Tenant {
		t.Provisioning = nil
		finished = t
		return t
	})
	switch {
	case err == nil:
		*c.tenant = finished
		return c.tenant, nil
	case errors.Is(err, errCreationFinished):
		return c.done, nil
	case errors.Is(err, errCreationNotOwned):
		return nil, c.lost(ctx)
	}
	failed := dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CreateTenant", "failed to finish the tenant's creation")
	if ctx.Err() != nil {
		marker, owned := c.rollBack(ctx, err, c.m.undoContents(c.tenant.ID))
		switch {
		case c.done != nil:
			return c.done, nil
		case !owned:
			return nil, c.lost(ctx)
		}
		return nil, joinIntoQBError(failed, marker)
	}
	c.kept = true
	return nil, failed
}

// swapOwned applies next while the record still carries this call's attempt,
// and returns errCreationNotOwned when it does not. Once the finishing swap
// was sent, a record without a mark and with this call's Created is this
// call's committed write: no other call's record has it, since every record
// of the creation is written with this call's Created. swapOwned then keeps
// it in c.done and returns errCreationFinished.
func (c *tenantCreation) swapOwned(ctx context.Context, next func(Tenant) Tenant) error {
	attempt := c.tenant.Provisioning.Attempt
	created := c.tenant.Created
	err := c.swap(ctx, func(t *Tenant) error {
		if c.finishing && t.Provisioning == nil && t.Created.Equal(created) {
			c.done = t
			return errCreationFinished
		}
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
