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
	"strings"
	"sync"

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
// enrolment does not commit, together with what the enrolment itself wrote.
//
// Compensation undoes only this enrolment's own writes: a record is put back
// only while it still holds exactly what this enrolment wrote. A record
// another enrolment of the same node has since replaced (on another
// control-plane instance, which the in-process lock does not reach) is that
// enrolment's, and is left alone.
type fleetNodePriorCredentials struct {
	appStorage iam.AppStorage
	identity   *iam.IdentityStore
	tenantID   string
	username   string

	// appID, app and wroteApp are the OAuth2 application, its record before
	// the enrolment (nil when none existed) and the record the enrolment
	// wrote (nil until it is known).
	appID    string
	app      *iam.Application
	wroteApp *iam.Application

	// mtlsAppID, mtlsApp and wroteMTLSApp are the same for the
	// self_signed_tls_client_auth application, which holds the pin.
	mtlsAppID    string
	mtlsApp      *iam.Application
	wroteMTLSApp *iam.Application

	// user is the complete certificate principal before the enrolment (nil
	// when none existed) and wroteUser the record the enrolment left.
	user      *iam.User
	wroteUser *iam.User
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
func snapshotFleetNodeCredentials(ctx context.Context, service interface{}, accessor fleetAppManagerAccessor, tenantID, commonName, appName string) (*fleetNodePriorCredentials, error) {
	appStorage, err := accessor.GetAppStorage(ctx)
	if err != nil {
		return nil, err
	}
	if appStorage == nil {
		return nil, errFleetNodeAppStorageUnavailable
	}
	prior := &fleetNodePriorCredentials{
		appStorage: appStorage,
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

// recordWrittenApp, recordWrittenMTLSApp and recordWrittenUser read back what
// the enrolment just wrote. A record that cannot be read back is not known to
// be this enrolment's, so its compensation is skipped (and reported) rather
// than run over a record it cannot tell apart from another enrolment's.
func (p *fleetNodePriorCredentials) recordWrittenApp(ctx context.Context) error {
	app, err := p.readApp(ctx, p.appID)
	p.wroteApp = app
	return err
}

func (p *fleetNodePriorCredentials) recordWrittenMTLSApp(ctx context.Context) error {
	app, err := p.readApp(ctx, p.mtlsAppID)
	p.wroteMTLSApp = app
	return err
}

func (p *fleetNodePriorCredentials) recordWrittenUser(ctx context.Context) error {
	user, err := p.readUser(ctx)
	p.wroteUser = user
	return err
}

// restore puts back what this enrolment replaced, in the enrolling tenant: each
// application is rewritten as it was, or removed when the enrolment created
// it, and the certificate principal is rewritten as its complete prior record,
// or removed when the enrolment created it. Each is touched only while it
// still holds what this enrolment wrote.
func (p *fleetNodePriorCredentials) restore(ctx context.Context) error {
	ctx = p.scoped(ctx)
	return errors.Join(
		p.restoreApp(ctx, p.appID, p.app, p.wroteApp),
		p.restoreApp(ctx, p.mtlsAppID, p.mtlsApp, p.wroteMTLSApp),
		p.restoreUser(ctx),
	)
}

func (p *fleetNodePriorCredentials) restoreApp(ctx context.Context, clientID string, saved, wrote *iam.Application) error {
	if wrote == nil {
		return nil
	}
	current, err := p.readApp(ctx, clientID)
	if err != nil || current == nil {
		return err
	}
	if same, err := sameFleetNodeRecord(current, wrote); err != nil || !same {
		return err
	}
	if saved != nil {
		restored := *saved
		return p.appStorage.UpdateApp(ctx, &restored)
	}
	if err := p.appStorage.DeleteApp(ctx, clientID); err != nil && !dberrors.IsNotFound(err) {
		return err
	}
	return nil
}

func (p *fleetNodePriorCredentials) restoreUser(ctx context.Context) error {
	if p.identity == nil || p.wroteUser == nil {
		return nil
	}
	current, err := p.readUser(ctx)
	if err != nil || current == nil {
		return err
	}
	if same, err := sameFleetNodeRecord(current, p.wroteUser); err != nil || !same {
		return err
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
