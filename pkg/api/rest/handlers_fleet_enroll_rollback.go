//go:build rest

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

package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// fleetEnrolmentLocks serializes, within this control-plane instance, the
// enrolments of one fleet node identity from the first credential read to the
// registry commit. Two enrolments of the same node would otherwise interleave
// their writes, and the compensation of the one that fails would run over the
// credentials of the one that succeeded.
var fleetEnrolmentLocks = struct {
	mu    sync.Mutex
	locks map[string]*fleetEnrolmentLock
}{locks: make(map[string]*fleetEnrolmentLock)}

type fleetEnrolmentLock struct {
	mu      sync.Mutex
	holders int
}

// lockFleetNodeEnrolment takes the enrolment lock of (tenantID, appName) and
// returns its release. The entry is dropped when its last holder releases it,
// so the table holds only identities being enrolled now.
func lockFleetNodeEnrolment(tenantID, appName string) func() {
	key := tenantID + "\x00" + appName
	fleetEnrolmentLocks.mu.Lock()
	lock, ok := fleetEnrolmentLocks.locks[key]
	if !ok {
		lock = &fleetEnrolmentLock{}
		fleetEnrolmentLocks.locks[key] = lock
	}
	lock.holders++
	fleetEnrolmentLocks.mu.Unlock()

	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		fleetEnrolmentLocks.mu.Lock()
		lock.holders--
		if lock.holders == 0 {
			delete(fleetEnrolmentLocks.locks, key)
		}
		fleetEnrolmentLocks.mu.Unlock()
	}
}

// fleetNodePriorCredentials is the IAM state an enrolment replaces, read
// before the enrolment writes anything so it can be put back when the
// enrolment does not commit, together with every record the enrolment asked
// the store to write.
//
// Compensation undoes only this enrolment's own writes: a record is put back
// only while it still holds what this enrolment wrote. Which records those are
// comes from the intended writes, handed over by each writer just before it
// writes, never from a read after them: a read that fails, or a write that
// lands but reports an error, would otherwise leave a write unknown and its
// record in place. A record another enrolment of the same node has since
// replaced (on another control-plane instance, which the in-process lock does
// not reach), or an administrator has since changed, is left alone: the
// applications are restored by conditional writes the store decides, and the
// principal only while this enrolment still holds the node's claim.
type fleetNodePriorCredentials struct {
	appStorage iam.AppStorage
	guarded    iam.ConditionalAppStorage
	claim      *iam.FleetEnrolmentClaim
	identity   *iam.IdentityStore
	tenantID   string
	username   string

	// lostClaim is the error of a renewal that found the claim taken: the
	// principal is no longer this enrolment's to restore, and the renewal is
	// not tried again.
	lostClaim error

	// appID, app and wroteApps are the OAuth2 application, its record before
	// the enrolment (nil when none existed) and every record the enrolment
	// asked the store to write.
	appID     string
	app       *iam.Application
	wroteApps []*iam.Application

	// mtlsAppID, mtlsApp and wroteMTLSApps are the same for the
	// self_signed_tls_client_auth application, which holds the pin.
	mtlsAppID     string
	mtlsApp       *iam.Application
	wroteMTLSApps []*iam.Application

	// user is the complete certificate principal before the enrolment (nil
	// when none existed) and wroteUsers every record of it the enrolment
	// asked the store to write.
	user       *iam.User
	wroteUsers []*iam.User
}

// errFleetNodeStorageUnguarded refuses an enrolment whose IAM store cannot
// claim a node and change an application conditionally: its rollback could
// overwrite another replica's enrolment.
var errFleetNodeStorageUnguarded = errors.New("agent register: the IAM application storage has no guarded writes")

// claimFleetEnrolment takes the claim of (tenantID, appName) in the tenant's
// store, which serialises the enrolments of one node across every replica.
// A store that cannot claim a node or change an application conditionally is
// refused here, before anything is written.
func claimFleetEnrolment(ctx context.Context, accessor fleetAppManagerAccessor, tenantID, appName string) (*iam.FleetEnrolmentClaim, error) {
	appStorage, err := accessor.GetAppStorage(ctx)
	if err != nil {
		return nil, err
	}
	if appStorage == nil {
		return nil, errFleetNodeAppStorageUnavailable
	}
	claimer, ok := appStorage.(iam.FleetEnrolmentClaimer)
	if !ok {
		return nil, errFleetNodeStorageUnguarded
	}
	if _, ok := appStorage.(iam.ConditionalAppStorage); !ok {
		return nil, errFleetNodeStorageUnguarded
	}
	return claimer.ClaimFleetEnrolment(ctx, tenantID, appName, fleetEnrolmentClaimTTL)
}

// scoped binds the enrolling tenant to ctx. The public enrolment route carries
// none, and an application or principal of a barrier-isolated tenant is only
// found in that tenant's store.
func (p *fleetNodePriorCredentials) scoped(ctx context.Context) context.Context {
	return tenantctx.WithTenant(ctx, p.tenantID)
}

// snapshotFleetNodeCredentials reads the credentials the enrolment of
// (tenantID, commonName) is about to replace, in the enrolling tenant. A
// record that does not exist is recorded as absent; any other read failure is
// returned, because an enrolment that cannot put the credentials back must not
// replace them.
func snapshotFleetNodeCredentials(ctx context.Context, service interface{}, accessor fleetAppManagerAccessor, claim *iam.FleetEnrolmentClaim, tenantID, commonName, appName string) (*fleetNodePriorCredentials, error) {
	appStorage, err := accessor.GetAppStorage(ctx)
	if err != nil {
		return nil, err
	}
	if appStorage == nil {
		return nil, errFleetNodeAppStorageUnavailable
	}
	guarded, ok := appStorage.(iam.ConditionalAppStorage)
	if !ok {
		return nil, errFleetNodeStorageUnguarded
	}
	prior := &fleetNodePriorCredentials{
		appStorage: appStorage,
		guarded:    guarded,
		claim:      claim,
		tenantID:   tenantID,
		username:   strings.TrimSpace(commonName),
		appID:      iam.FleetNodeClientID(tenantID, commonName),
		mtlsAppID:  appName + "-mtls",
	}
	if prior.app, err = prior.readApp(ctx, prior.appID); err != nil {
		return nil, err
	}
	if prior.mtlsApp, err = prior.readApp(ctx, prior.mtlsAppID); err != nil {
		return nil, err
	}

	if store, ok := service.(fleetIdentityStoreAccessor); ok {
		identity, err := store.GetIdentityStore(ctx)
		if err != nil {
			return nil, err
		}
		prior.identity = identity
	}
	if prior.user, err = prior.readUser(ctx); err != nil {
		return nil, err
	}
	return prior, nil
}

// readApp returns a copy of the application stored under clientID in the
// enrolling tenant, or nil when there is none.
func (p *fleetNodePriorCredentials) readApp(ctx context.Context, clientID string) (*iam.Application, error) {
	app, err := p.appStorage.GetAppByTenant(p.scoped(ctx), p.tenantID, clientID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if app == nil {
		return nil, nil
	}
	saved := &iam.Application{}
	if err := deepCopyFleetNodeRecord(app, saved); err != nil {
		return nil, err
	}
	return saved, nil
}

// readUser returns a copy of the certificate principal, or nil when there is
// none or no identity store is wired.
func (p *fleetNodePriorCredentials) readUser(ctx context.Context) (*iam.User, error) {
	if p.identity == nil || p.username == "" {
		return nil, nil
	}
	user, err := p.identity.GetUserByUsername(p.scoped(ctx), p.tenantID, p.username)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if user == nil {
		return nil, nil
	}
	saved := &iam.User{}
	if err := deepCopyFleetNodeRecord(user, saved); err != nil {
		return nil, err
	}
	return saved, nil
}

// recordApp, recordMTLSApp and recordUser take a record the enrolment is
// about to ask the store to write. They are handed to the writers, which call
// them before each write, whether or not the write then succeeds.
func (p *fleetNodePriorCredentials) recordApp(stored *iam.Application) {
	p.wroteApps = append(p.wroteApps, stored)
}

func (p *fleetNodePriorCredentials) recordMTLSApp(stored *iam.Application) {
	p.wroteMTLSApps = append(p.wroteMTLSApps, stored)
}

func (p *fleetNodePriorCredentials) recordUser(stored *iam.User) {
	p.wroteUsers = append(p.wroteUsers, stored)
}

// fleetEnrolmentRestoreAttempts and fleetEnrolmentRestoreBackoff bound the
// retries of a restore whose read or write failed.
const (
	fleetEnrolmentRestoreAttempts = 3
	fleetEnrolmentRestoreBackoff  = 100 * time.Millisecond
)

// restore puts back what this enrolment replaced, in the enrolling tenant: each
// application is rewritten as it was, or removed when the enrolment created
// it, and the certificate principal is rewritten as its complete prior record,
// or removed when the enrolment created it. Each is touched only while it
// still holds a record this enrolment wrote.
//
// A failed restore is tried again, up to fleetEnrolmentRestoreAttempts times
// while ctx is alive. Every part is safe to repeat: a part already restored no
// longer holds a record this enrolment wrote, so it is left alone. A lost
// claim is not retried.
func (p *fleetNodePriorCredentials) restore(ctx context.Context) error {
	ctx = p.scoped(ctx)
	var err error
	for attempt := 0; attempt < fleetEnrolmentRestoreAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return errors.Join(err, ctx.Err())
			case <-time.After(fleetEnrolmentRestoreBackoff):
			}
		}
		var retry bool
		retry, err = p.restoreOnce(ctx)
		if !retry || ctx.Err() != nil {
			return err
		}
	}
	return err
}

// restoreOnce runs every part of the restore once and reports whether a part
// failed in a way another attempt can mend.
func (p *fleetNodePriorCredentials) restoreOnce(ctx context.Context) (bool, error) {
	appErr := errors.Join(
		p.restoreApp(ctx, p.appID, p.app, p.wroteApps),
		p.restoreApp(ctx, p.mtlsAppID, p.mtlsApp, p.wroteMTLSApps),
	)
	userErr := p.restoreUser(ctx)
	retry := appErr != nil || (userErr != nil && p.lostClaim == nil)
	return retry, errors.Join(appErr, userErr)
}

// restoreApp puts clientID back to saved, or removes it when saved is nil,
// by a conditional write the store decides: only while the stored record is
// one this enrolment wrote. Another replica's write in between is kept.
func (p *fleetNodePriorCredentials) restoreApp(ctx context.Context, clientID string, saved *iam.Application, wrote []*iam.Application) error {
	if len(wrote) == 0 {
		return nil
	}
	owned := func(current *iam.Application) bool {
		ok, err := ownsFleetNodeApp(current, wrote)
		return err == nil && ok
	}
	if saved != nil {
		restored := *saved
		_, err := p.guarded.ReplaceAppIf(ctx, p.tenantID, clientID, owned, &restored)
		return err
	}
	_, err := p.guarded.DeleteAppIf(ctx, p.tenantID, clientID, owned)
	return err
}

// restoreUser puts the certificate principal back while it holds a record
// this enrolment wrote.
//
// The node's enrolment claim serialises enrolments across replicas: it is
// renewed first, and when it is no longer this enrolment's the principal is
// not touched, since another replica's enrolment may own it now. The user
// store has no conditional write, so the comparison and the write below are
// two steps: an administrator's edit landing in the moment between them is
// not covered.
func (p *fleetNodePriorCredentials) restoreUser(ctx context.Context) error {
	if p.identity == nil || len(p.wroteUsers) == 0 {
		return nil
	}
	if p.lostClaim != nil {
		return p.lostClaim
	}
	if err := p.claim.Renew(ctx, fleetEnrolmentClaimTTL); err != nil {
		if errors.Is(err, iam.ErrFleetEnrolmentClaimLost) {
			p.lostClaim = err
		}
		return err
	}
	current, err := p.readUser(ctx)
	if err != nil || current == nil {
		return err
	}
	if !ownsFleetNodeUser(current, p.wroteUsers) {
		return nil
	}
	if p.user != nil {
		return p.identity.ReplaceFleetNodeCertUser(ctx, p.tenantID, p.user)
	}
	// The principal did not exist before this enrolment: it was created by
	// it, holds the fleet runtime role and may authenticate, so it goes.
	if err := p.identity.DeleteUser(ctx, p.tenantID, current.ID); err != nil && !dberrors.IsNotFound(err) {
		return err
	}
	return nil
}

// ownsFleetNodeApp reports whether current holds one of the records this
// enrolment wrote. Updated is left out: a store may stamp it on write. Both
// sides are compared as deep copies, so their times have lost any monotonic
// reading.
func ownsFleetNodeApp(current *iam.Application, wrote []*iam.Application) (bool, error) {
	have := &iam.Application{}
	if err := deepCopyFleetNodeRecord(current, have); err != nil {
		return false, err
	}
	have.Updated = time.Time{}
	for _, w := range wrote {
		want := &iam.Application{}
		if err := deepCopyFleetNodeRecord(w, want); err != nil {
			return false, err
		}
		want.Updated = time.Time{}
		same, err := sameFleetNodeRecord(have, want)
		if err != nil {
			return false, err
		}
		if same {
			return true, nil
		}
	}
	return false, nil
}

// ownsFleetNodeUser reports whether current holds the state one of this
// enrolment's writes gave the principal: exactly that one certificate
// binding, its lifecycle, roles and authentication methods. An
// administrator's disable or role change made since is a difference, so it
// is never undone.
func ownsFleetNodeUser(current *iam.User, wrote []*iam.User) bool {
	if len(current.CertBindings) != 1 {
		return false
	}
	for _, w := range wrote {
		if len(w.CertBindings) != 1 {
			continue
		}
		have, want := current.CertBindings[0], w.CertBindings[0]
		if have.Thumbprint != want.Thumbprint || have.Kind != want.Kind ||
			!have.NotAfter.Truncate(time.Second).Equal(want.NotAfter.Truncate(time.Second)) {
			continue
		}
		if fleetNodeLifecycle(current.Lifecycle) != fleetNodeLifecycle(w.Lifecycle) {
			continue
		}
		if !sameStringSet(current.Roles, w.Roles) || !sameStringSet(current.AuthMethods, w.AuthMethods) {
			continue
		}
		return true
	}
	return false
}

// fleetNodeLifecycle reads an unset lifecycle as active, as the store does.
func fleetNodeLifecycle(lifecycle iam.Lifecycle) iam.Lifecycle {
	if lifecycle == "" {
		return iam.LifecycleActive
	}
	return lifecycle
}

// sameStringSet reports whether a and b hold the same values, in any order.
func sameStringSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// deepCopyFleetNodeRecord copies an IAM record through its JSON form, which is
// also its stored form, so no slice or map is shared with the store.
func deepCopyFleetNodeRecord(from, to interface{}) error {
	data, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, to)
}

// sameFleetNodeRecord reports whether current still is the record wrote.
func sameFleetNodeRecord(current, wrote interface{}) (bool, error) {
	a, err := json.Marshal(current)
	if err != nil {
		return false, err
	}
	b, err := json.Marshal(wrote)
	if err != nil {
		return false, err
	}
	return bytes.Equal(a, b), nil
}
