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
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// AppManager manages OAuth2 applications (clients).
type AppManager struct {
	storage AppStorage
	tenants TenantManager
	// grantor resolves the calling identity's qrdb effective permissions for
	// the grantor gate on application updates (authorizeScopeGrant). When
	// nil, an update that submits permission scopes is refused.
	grantor PermissionResolver
	// grantorUsers looks up a bearer-token caller's stored user, so the
	// grantor gate resolves that user's current roles (the token's identity
	// carries none). When nil, a bearer-token caller's update that submits
	// permission scopes is refused.
	grantorUsers GrantorUserLookup
	// auditLogger records each change of a client's certificates. Nil records
	// none.
	auditLogger AuditLogger
}

// NewAppManager creates a new application manager.
func NewAppManager(storage AppStorage, tenants TenantManager, opts ...AppManagerOption) *AppManager {
	m := &AppManager{
		storage: storage,
		tenants: tenants,
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// RegisterApp registers a new OAuth2 application. The returned Application
// carries the plaintext client secret (the only time it is visible); no RFC 7592
// registration access token is issued. Use RegisterDCRApp for clients created
// through Dynamic Client Registration, which must own such a token.
func (m *AppManager) RegisterApp(ctx context.Context, tenantID string, opts RegisterAppOptions) (*Application, error) {
	app, _, err := m.registerApp(ctx, tenantID, opts, false)
	return app, err
}

// RegisterAgentApp registers the OAuth2 client a fleet node daemon authenticates
// with, keyed on the agent's identity (tenant + certificate Common Name) so the
// call is IDEMPOTENT: a daemon that enrolls again -- after a restart, a dropped
// response, or a supervisor retry loop -- gets the client it already has, with
// a freshly rotated secret it can actually use.
//
// Re-registration used to mint a new random client every time while the mTLS
// client and the fleet registry both answered already_exists, so a looping
// daemon left a trail of orphan OAuth2 records and never converged on a working
// credential (go-quicbaas#644). The secret is rotated rather than returned,
// because it is stored as a digest and cannot be recovered; the caller is the
// register endpoint, which authenticated the daemon's mTLS certificate for this
// exact identity before calling, so it is entitled to a new one.
//
// The returned application carries the PLAINTEXT secret. It is the only time
// the value exists outside the daemon.
func (m *AppManager) RegisterAgentApp(ctx context.Context, tenantID, commonName string, opts RegisterAppOptions) (*Application, error) {
	return m.RegisterAgentAppRecorded(ctx, tenantID, commonName, opts, nil)
}

// RegisterAgentAppRecorded registers the OAuth2 client a fleet node daemon
// authenticates with, keyed on the agent's identity (tenant + certificate
// Common Name) so the call is IDEMPOTENT: a daemon that enrolls again -- after
// a restart, a dropped response, or a supervisor retry loop -- gets the client
// it already has, with a freshly rotated secret it can actually use.
//
// Re-registration used to mint a new random client every time while the mTLS
// client and the fleet registry both answered already_exists, so a looping
// daemon left a trail of orphan OAuth2 records and never converged on a working
// credential (go-quicbaas#644). The secret is rotated rather than returned,
// because it is stored as a digest and cannot be recovered; the caller is the
// register endpoint, which authenticated the daemon's mTLS certificate for this
// exact identity before calling, so it is entitled to a new one.
//
// beforeWrite, when not nil, gets a copy of each record, with the secret
// already hashed, immediately before the store is asked to write it, whether
// or not the write then succeeds. It may be called more than once: a create
// lost to a concurrent enrolment is followed by a rotation.
//
// The returned application carries the PLAINTEXT secret. It is the only time
// the value exists outside the daemon.
func (m *AppManager) RegisterAgentAppRecorded(ctx context.Context, tenantID, commonName string, opts RegisterAppOptions, beforeWrite func(stored *Application)) (*Application, error) {
	if tenantID == "" {
		return nil, &IAMMessageError{Message: "tenant ID is required"}
	}
	if commonName == "" {
		return nil, &IAMMessageError{Message: "certificate common name is required"}
	}

	clientID := FleetNodeClientID(tenantID, commonName)
	if _, err := m.storage.GetAppByTenant(ctx, tenantID, clientID); err == nil {
		return m.rotateAgentCredential(ctx, tenantID, clientID, opts.Scopes, beforeWrite)
	} else if !dberrors.IsNotFound(err) {
		return nil, &IAMContextError{Message: "failed to resolve agent application", Cause: err}
	}

	app, _, err := m.registerAppWithClientID(ctx, tenantID, clientID, opts, false, beforeWrite)
	if err == nil {
		return app, nil
	}
	// A concurrent enrollment of the same identity won the create; converge on
	// it rather than failing the daemon that lost the race.
	//
	// coded-sentinel-ok: the whole already-exists class is the intent. The
	// client id is derived from the identity this call was given, so anything
	// the store reports as already present under it is that same agent's
	// record, whichever layer raised it -- and the response to all of them is
	// the same: adopt the existing client rather than mint a second one.
	if errors.Is(err, ErrAlreadyExists) {
		return m.rotateAgentCredential(ctx, tenantID, clientID, opts.Scopes, beforeWrite)
	}
	return nil, err
}

// rotateAgentCredential is RotateSecret for a re-enrolling agent: it rotates
// the secret AND converges the application's grant onto the set enrollment is
// conferring, in the same storage write.
//
// The convergence is what makes the grant a live entitlement rather than a
// one-shot stamped at first enrollment. An application registered by an older
// build carries no grant at all, so without this a daemon that has already
// enrolled once could rotate its secret forever and still be refused on every
// heartbeat (go-quicbaas#653); and a build that narrows the agent grant would
// leave every existing daemon holding the wider one.
func (m *AppManager) rotateAgentCredential(ctx context.Context, tenantID, clientID string, scopes []string, beforeWrite func(*Application)) (*Application, error) {
	// One secret per call: a try that loses its write sets the same one on
	// the record it reads again.
	clientSecret, hashedSecret, err := generateClientSecret()
	if err != nil {
		return nil, &IAMContextError{Message: "failed to generate client secret", Cause: err}
	}

	app, err := m.replaceAppGuarded(ctx, tenantID, clientID, func(app *Application) (bool, error) {
		app.ClientSecret = hashedSecret
		app.Scopes = scopes
		app.Updated = time.Now()
		// beforeWrite sees the record this try writes, on every try.
		if beforeWrite != nil {
			stored := *app
			beforeWrite(&stored)
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}

	result := *app
	result.ClientSecret = clientSecret
	result.RegistrationTokenHash = ""
	return &result, nil
}

// registerApp is the single creation path for OAuth2 applications. When
// withRegistrationToken is set it also mints an RFC 7592 registration access
// token, persists only its hash on the application record, and returns the
// plaintext token — which the caller must hand to the client because it is
// never recoverable afterwards. The token hash is written in the SAME storage
// write as the application, so a registered DCR client can never exist without
// its management credential.
func (m *AppManager) registerApp(ctx context.Context, tenantID string, opts RegisterAppOptions, withRegistrationToken bool) (*Application, string, error) {
	return m.registerAppWithClientID(ctx, tenantID, "", opts, withRegistrationToken, nil)
}

// registerAppWithClientID is registerApp with the client identifier supplied by
// the caller. An empty clientID mints a random one, which is the path every
// public registration verb takes; a non-empty one is a DERIVED identifier the
// manager itself computed (FleetNodeClientID), which is what makes an enrollment
// idempotent. It is deliberately unexported and absent from
// RegisterAppOptions: a transport that could name its own client id could
// squat another tenant's identifier space.
func (m *AppManager) registerAppWithClientID(ctx context.Context, tenantID, clientID string, opts RegisterAppOptions, withRegistrationToken bool, beforeWrite func(*Application)) (*Application, string, error) {
	// Validate inputs
	if err := m.validateRegisterOptions(opts); err != nil {
		return nil, "", &AppMetadataError{Cause: err}
	}

	// Check tenant quota
	if m.tenants != nil {
		if err := m.tenants.CheckQuota(ctx, tenantID, QuotaResourceApps); err != nil {
			return nil, "", err
		}
	}

	// Generate client ID and secret
	var err error
	if clientID == "" {
		clientID, err = generateClientID(tenantID)
		if err != nil {
			return nil, "", &IAMContextError{Message: "failed to generate client ID", Cause: err}
		}
	}

	clientSecret, hashedSecret, err := generateClientSecret()
	if err != nil {
		return nil, "", &IAMContextError{Message: "failed to generate client secret", Cause: err}
	}

	var registrationToken, registrationTokenHash string
	if withRegistrationToken {
		registrationToken, registrationTokenHash, err = generateRegistrationAccessToken()
		if err != nil {
			return nil, "", &IAMContextError{Message: "failed to generate registration access token", Cause: err}
		}
	}

	now := time.Now()

	// Create application
	app := &Application{
		ClientID:              clientID,
		ClientSecret:          hashedSecret,
		RegistrationTokenHash: registrationTokenHash,
		Name:                  opts.Name,
		TenantID:              tenantID,
		RedirectURIs:          opts.RedirectURIs,
		ResourcePrefix:        opts.ResourcePrefix,
		Scopes:                opts.Scopes,
		DefaultAudience:       opts.DefaultAudience,
		GrantTypes:            opts.GrantTypes,
		ResponseTypes:         opts.ResponseTypes,
		Created:               now,
		Updated:               now,
	}

	// Set defaults. A client of a certificate method gets client_credentials
	// alone and no response type: it has no secret, and the token endpoint
	// grants it nothing else.
	app.TokenEndpointAuthMethod = registeredAuthMethod(opts.TokenEndpointAuthMethod)
	app.GrantTypes = effectiveGrantTypes(registeredGrantTypes(app.TokenEndpointAuthMethod, app.GrantTypes))
	if len(app.ResponseTypes) == 0 && methodAcceptsSecret(app.TokenEndpointAuthMethod) {
		app.ResponseTypes = []string{ResponseTypeCode}
	}
	app.JWKS = opts.JWKS
	app.JWKSURI = opts.JWKSURI

	// Store application
	if beforeWrite != nil {
		stored := *app
		beforeWrite(&stored)
	}
	// The attempt to set the client's certificates is recorded before the
	// client is stored, so a client never authenticates with certificates
	// the audit chain does not name; a second record states the result.
	event := m.clientCertificatesEvent(ctx, auditActionClientCertificatesSet, app, clientCertificates{})
	if err := m.recordClientCertificates(ctx, event); err != nil {
		return nil, "", err
	}
	if err := m.storage.CreateApp(ctx, app); err != nil {
		m.resolveClientCertificates(ctx, event, AuditOutcomeFailure, "the application was not stored")
		return nil, "", &IAMContextError{Message: "failed to store application", Cause: err}
	}
	m.resolveClientCertificates(ctx, event, AuditOutcomeSuccess, "")

	// Return application with plaintext secret (only time it's visible). The
	// registration token hash never leaves the manager. A client registered to
	// authenticate with a certificate gets no secret: the store refuses one for
	// it, and the digest kept is of a value nobody holds.
	result := *app
	result.ClientSecret = clientSecret
	if !methodAcceptsSecret(app.TokenEndpointAuthMethod) {
		result.ClientSecret = ""
	}
	result.RegistrationTokenHash = ""

	return &result, registrationToken, nil
}

// GetApp retrieves an application by client ID. The lookup is NOT tenant
// scoped; callers that hold a tenant (every authenticated management surface)
// must use GetAppInTenant so a client id from one tenant cannot address a
// client in another.
func (m *AppManager) GetApp(ctx context.Context, clientID string) (*Application, error) {
	app, err := m.storage.GetApp(ctx, clientID)
	if err != nil {
		return nil, err
	}
	return redactAppSecrets(app), nil
}

// GetAppInTenant retrieves an application by client ID, requiring it to belong
// to tenantID. An empty tenantID falls back to the unscoped lookup.
func (m *AppManager) GetAppInTenant(ctx context.Context, tenantID, clientID string) (*Application, error) {
	app, err := m.resolveApp(ctx, tenantID, clientID)
	if err != nil {
		return nil, err
	}
	return redactAppSecrets(app), nil
}

// resolveApp loads the raw stored application, tenant-scoped when tenantID is
// non-empty. It is the single read seam every AppManager verb funnels through,
// so tenant scoping cannot be forgotten in one path and enforced in another.
// The returned record still carries its credential hashes; callers that hand it
// to a consumer must redact it.
func (m *AppManager) resolveApp(ctx context.Context, tenantID, clientID string) (*Application, error) {
	if tenantID == "" {
		return m.storage.GetApp(ctx, clientID)
	}
	return m.storage.GetAppByTenant(ctx, tenantID, clientID)
}

// redactAppSecrets clears every credential-bearing field before an Application
// leaves the manager. It is the single place the hashed client secret and the
// RFC 7592 registration access token hash are stripped, so no read path can
// leak them to a transport.
func redactAppSecrets(app *Application) *Application {
	app.ClientSecret = ""
	app.RegistrationTokenHash = ""
	return app
}

// GrantScopes converges an application's granted permission set onto scopes and
// returns the updated record. It is idempotent: an application that already
// agrees writes nothing.
//
// GrantScopes (through applyScopeGrant) is the single writer of
// Application.Scopes after registration. Called directly it is a server-side
// grantor path -- agent enrollment, the central's dispatch-client bootstrap --
// and checks no caller. Scopes submitted by a caller on UpdateAppOptions reach
// it only through the grantor gate in UpdateAppInTenant (authorizeScopeGrant):
// a caller may grant only permissions its own qrdb identity holds, so "update
// my app" never becomes "grant my app any permission I can name".
func (m *AppManager) GrantScopes(ctx context.Context, tenantID, clientID string, scopes []string) (*Application, error) {
	app, err := m.replaceAppGuarded(ctx, tenantID, clientID, func(app *Application) (bool, error) {
		if !applyScopeGrant(app, scopes) {
			return false, nil
		}
		app.Updated = time.Now()
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return redactAppSecrets(app), nil
}

// applyScopeGrant sets app's granted permission set to scopes and reports
// whether it changed. It is the one assignment to Application.Scopes after
// registration; GrantScopes and the gated UpdateAppInTenant both call it.
func applyScopeGrant(app *Application, scopes []string) bool {
	if slices.Equal(app.Scopes, scopes) {
		return false
	}
	app.Scopes = scopes
	return true
}

// UpdateApp updates an existing application. The lookup is NOT tenant scoped;
// callers that hold a tenant must use UpdateAppInTenant.
func (m *AppManager) UpdateApp(ctx context.Context, clientID string, opts UpdateAppOptions) (*Application, error) {
	return m.UpdateAppInTenant(ctx, "", clientID, opts)
}

// UpdateAppInTenant updates an application, requiring it to belong to tenantID.
// An empty tenantID falls back to the unscoped lookup. It is the update of an
// administrator, who may switch a certificate client to a method that needs a
// secret and then rotate the secret.
func (m *AppManager) UpdateAppInTenant(ctx context.Context, tenantID, clientID string, opts UpdateAppOptions) (*Application, error) {
	return m.updateApp(ctx, tenantID, clientID, opts, false)
}

// UpdateAppByClient is the update a client makes of its own registration
// (RFC 7592), requiring it to belong to tenantID. It is UpdateAppInTenant,
// except that it refuses an update that switches a record of a certificate
// method to a method that needs a client secret, with *AppMetadataError
// wrapping *CertificateClientSecretMethodError. A certificate client holds no
// secret, so its own switch would lock it out. The check runs on the record
// the guarded write replaces, before any field is applied, so a method changed
// meanwhile is the one decided on.
func (m *AppManager) UpdateAppByClient(ctx context.Context, tenantID, clientID string, opts UpdateAppOptions) (*Application, error) {
	return m.updateApp(ctx, tenantID, clientID, opts, true)
}

// updateApp is the body of UpdateAppInTenant and UpdateAppByClient; byClient
// marks the client's own update.
func (m *AppManager) updateApp(ctx context.Context, tenantID, clientID string, opts UpdateAppOptions, byClient bool) (*Application, error) {
	// A field Application cannot store is refused, never dropped.
	if fields := opts.unstoredFields(); len(fields) > 0 {
		return nil, &AppMetadataError{Cause: &AppFieldNotStoredError{Fields: fields}}
	}

	// Validate new redirect URIs exactly as registration does, before any
	// field is applied, so a refused update leaves the app unchanged.
	if opts.RedirectURIs != nil {
		if err := validateRedirectURIs(*opts.RedirectURIs); err != nil {
			return nil, &AppMetadataError{Cause: err}
		}
	}

	app, err := m.replaceAppGuarded(ctx, tenantID, clientID, func(app *Application) (bool, error) {
		// The grantor gate runs before any field is applied: a submitted
		// scope the caller cannot grant refuses the whole update. It runs on
		// every try, so a role that ended meanwhile grants nothing.
		if opts.Scopes != nil {
			if err := m.authorizeScopeGrant(ctx, app.TenantID, app.ClientID, *opts.Scopes); err != nil {
				return false, err
			}
		}
		if err := applyAppUpdate(app, opts, byClient); err != nil {
			return false, err
		}
		app.Updated = time.Now()
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return redactAppSecrets(app), nil
}

// replaceAppGuarded is the one writer of a stored application record after
// its registration. Each try reads the record (resolveApp), lets change edit a
// copy of it, and writes that copy under the record's own tenant with
// ReplaceAppIf, which lands only while the store still holds the record this
// try read. A try that loses its write to another writer reads again and
// changes that record, so a change committed meanwhile (a certificate
// rotation) is kept and a record deleted meanwhile is not found; losing every
// try is an *AppUpdateConflictError. A write that the store refuses without
// comparing a record has no record to replace, as for an application that
// exists only as a full copy of an older build: it is not found, and no repeat
// is asked for. A later try stays with the tenant the
// first one found. change therefore runs once a try, makes all its checks on
// the record it is given, and reports whether the copy is to be written; a copy
// it leaves unchanged is returned unwritten. The whole record is written, so a
// store without a conditional replace is refused, never written over. The
// returned record still carries its credential hashes.
func (m *AppManager) replaceAppGuarded(ctx context.Context, tenantID, clientID string, change func(*Application) (bool, error)) (*Application, error) {
	guarded, ok := m.storage.(ConditionalAppStorage)
	if !ok {
		return nil, &IAMContextError{Message: "failed to update application", Cause: &guardedDeleteUnsupportedError{op: "iam.app.update"}}
	}

	for try := 0; try < appUpdateTries; try++ {
		stored, err := m.resolveApp(ctx, tenantID, clientID)
		if err != nil {
			return nil, err
		}
		tenantID = stored.TenantID
		// Fields are changed on a copy, so a store that hands out its own
		// record is not changed before the guarded write decides.
		app := cloneApplication(stored)
		read, err := json.Marshal(app)
		if err != nil {
			return nil, &IAMContextError{Message: "failed to update application", Cause: err}
		}
		certificatesBefore := clientCertificatesOf(app)
		write, err := change(app)
		if err != nil {
			return nil, err
		}
		if !write {
			return app, nil
		}

		compared := false
		unchanged := func(current *Application) bool {
			compared = true
			raw, err := json.Marshal(current)
			return err == nil && bytes.Equal(raw, read)
		}
		// The attempt to change the certificates is recorded before it is
		// written: a sink failure refuses the update, and a retry records
		// it again. A second record states the result of each try.
		event := m.clientCertificatesEvent(ctx, auditActionClientCertificatesChanged, app, certificatesBefore)
		if err := m.recordClientCertificates(ctx, event); err != nil {
			return nil, err
		}
		won, err := guarded.ReplaceAppIf(ctx, app.TenantID, app.ClientID, unchanged, app)
		if err != nil {
			m.resolveClientCertificates(ctx, event, AuditOutcomeFailure, "the application was not written")
			return nil, &IAMContextError{Message: "failed to update application", Cause: err}
		}
		if !won && !compared {
			m.resolveClientCertificates(ctx, event, AuditOutcomeFailure, "the application has no record")
			return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "iam.app.update"}
		}
		if !won {
			m.resolveClientCertificates(ctx, event, AuditOutcomeFailure, "another change of the application came first")
			continue
		}
		m.resolveClientCertificates(ctx, event, AuditOutcomeSuccess, "")
		return app, nil
	}
	return nil, &AppUpdateConflictError{ClientID: clientID, Tries: appUpdateTries}
}

// cloneApplication returns a copy of app that shares no slice with it.
func cloneApplication(app *Application) *Application {
	c := *app
	c.RedirectURIs = slices.Clone(app.RedirectURIs)
	c.Scopes = slices.Clone(app.Scopes)
	c.GrantTypes = slices.Clone(app.GrantTypes)
	c.ResponseTypes = slices.Clone(app.ResponseTypes)
	return &c
}

// appUpdateTries bounds the tries of an application update that loses its
// conditional write to another writer.
const appUpdateTries = 4

// applyAppUpdate applies the requested fields of opts to app. A refused field
// returns an error with app possibly part-changed: the caller then writes
// nothing. byClient marks the client's own update, which may not switch a
// certificate method to a method that needs a secret.
func applyAppUpdate(app *Application, opts UpdateAppOptions, byClient bool) error {
	// app is the record the guarded write replaces, so the method it holds
	// now is the one the switch is decided on.
	if byClient && opts.TokenEndpointAuthMethod != nil &&
		!methodAcceptsSecret(app.TokenEndpointAuthMethod) && methodNeedsSecret(*opts.TokenEndpointAuthMethod) {
		return &AppMetadataError{Cause: &CertificateClientSecretMethodError{
			From: app.TokenEndpointAuthMethod, To: *opts.TokenEndpointAuthMethod,
		}}
	}
	if opts.Name != nil {
		app.Name = *opts.Name
	}
	if opts.RedirectURIs != nil {
		app.RedirectURIs = *opts.RedirectURIs
	}
	if opts.ResourcePrefix != nil {
		app.ResourcePrefix = *opts.ResourcePrefix
	}
	if opts.DefaultAudience != nil {
		if err := ValidateDefaultAudience(*opts.DefaultAudience); err != nil {
			return &AppMetadataError{Cause: &IAMContextError{Message: "invalid default audience", Cause: err}}
		}
		app.DefaultAudience = *opts.DefaultAudience
	}
	if opts.GrantTypes != nil {
		for _, gt := range *opts.GrantTypes {
			if !isValidGrantType(gt) {
				return &AppMetadataError{Cause: newInvalidGrantTypeError(gt)}
			}
		}
		app.GrantTypes = *opts.GrantTypes
	}
	if opts.ResponseTypes != nil {
		// app.GrantTypes already holds any grant types this update sets.
		if err := validateResponseTypes(*opts.ResponseTypes, app.GrantTypes); err != nil {
			return &AppMetadataError{Cause: err}
		}
		app.ResponseTypes = *opts.ResponseTypes
	}
	if opts.Scopes != nil {
		applyScopeGrant(app, *opts.Scopes)
	}
	if err := applyMTLSUpdate(app, opts); err != nil {
		return &AppMetadataError{Cause: err}
	}
	// A client set to a certificate method is granted client_credentials
	// alone, so a response type it does not name again is not kept.
	if opts.TokenEndpointAuthMethod != nil && opts.ResponseTypes == nil && !methodAcceptsSecret(app.TokenEndpointAuthMethod) {
		app.ResponseTypes = nil
	}
	// The grant rule of a certificate method is checked on the resulting
	// record, but only by an update that sets the method or the grant types:
	// renaming a record an older build registered keeps working.
	if opts.TokenEndpointAuthMethod != nil || opts.GrantTypes != nil {
		if err := validateCertificateClientGrants(app.TokenEndpointAuthMethod, app.GrantTypes); err != nil {
			return &AppMetadataError{Cause: err}
		}
	}
	return nil
}

// registeredAuthMethod is the token endpoint auth method a registration
// records: the one it names, client_secret_basic when it names none.
func registeredAuthMethod(method string) string {
	if method == "" {
		return AuthMethodClientSecretBasic
	}
	return method
}

// registeredGrantTypes is the grant types a registration of method submits,
// with client_credentials for a certificate client that names none: such a
// client has no secret, and the token endpoint grants it nothing else.
func registeredGrantTypes(method string, grantTypes []string) []string {
	if len(grantTypes) == 0 && !methodAcceptsSecret(method) {
		return []string{GrantTypeClientCredentials}
	}
	return grantTypes
}

// validateCertificateClientGrants refuses, for a client of a certificate
// method, any grant type but client_credentials. Clients of the secret
// methods and of none are not checked here.
func validateCertificateClientGrants(method string, grantTypes []string) error {
	if methodAcceptsSecret(method) {
		return nil
	}
	for _, gt := range grantTypes {
		if gt != GrantTypeClientCredentials {
			return &CertificateClientGrantError{Method: method, GrantType: gt}
		}
	}
	return nil
}

// applyMTLSUpdate applies the token endpoint auth method and the certificates
// an update carries. The new certificates replace the old ones in the same
// write, so an old certificate stops binding at once. A
// self_signed_tls_client_auth client may not be left without a certificate.
func applyMTLSUpdate(app *Application, opts UpdateAppOptions) error {
	if opts.TokenEndpointAuthMethod == nil && opts.MTLSCertThumbprint == nil &&
		opts.JWKS == nil && opts.JWKSURI == nil {
		return nil
	}
	if opts.TokenEndpointAuthMethod != nil {
		if err := ValidateTokenEndpointAuthMethod(*opts.TokenEndpointAuthMethod); err != nil {
			return err
		}
		app.TokenEndpointAuthMethod = *opts.TokenEndpointAuthMethod
	}
	// A client with a registered set refuses a pin, and the set it has
	// before this update counts: clearing it in the same update must not
	// make a new pin authoritative.
	hadKeySet := app.JWKS != "" || app.JWKSURI != ""
	if err := applyKeySetUpdate(app, opts); err != nil {
		return err
	}
	if opts.MTLSCertThumbprint != nil {
		if *opts.MTLSCertThumbprint != "" {
			if err := ValidateCertThumbprint(*opts.MTLSCertThumbprint); err != nil {
				return err
			}
			if hadKeySet || app.JWKS != "" || app.JWKSURI != "" {
				return ErrMTLSPinWithKeySet
			}
		}
		app.MTLSCertThumbprint = *opts.MTLSCertThumbprint
	}
	if app.TokenEndpointAuthMethod == AuthMethodSelfSignedTLSClientAuth &&
		app.JWKS == "" && app.JWKSURI == "" && app.MTLSCertThumbprint == "" {
		return ErrMTLSThumbprintRequired
	}
	return nil
}

// applyKeySetUpdate applies the jwks and jwks_uri an update carries. Either one
// replaces the other and a pinned thumbprint. A client that leaves
// self_signed_tls_client_auth leaves its set too, so the certificates do not
// return with the method.
func applyKeySetUpdate(app *Application, opts UpdateAppOptions) error {
	jwks, jwksURI := app.JWKS, app.JWKSURI
	if app.TokenEndpointAuthMethod != AuthMethodSelfSignedTLSClientAuth {
		jwks, jwksURI = "", ""
	}
	if opts.JWKS != nil {
		jwks = *opts.JWKS
		if jwks != "" {
			jwksURI = ""
		}
	}
	if opts.JWKSURI != nil {
		jwksURI = *opts.JWKSURI
		if jwksURI != "" && opts.JWKS == nil {
			jwks = ""
		}
	}
	if err := validateClientKeySet(app.TokenEndpointAuthMethod, jwks, jwksURI); err != nil {
		return err
	}
	app.JWKS, app.JWKSURI = jwks, jwksURI
	if jwks != "" || jwksURI != "" {
		app.MTLSCertThumbprint = ""
	}
	return nil
}

// newInvalidGrantTypeError codes an unsupported grant type as invalid input,
// so the transports answer InvalidArgument / 400 rather than an internal error.
func newInvalidGrantTypeError(grantType string) error {
	return &dberrors.QBError{
		Code: dberrors.ErrInvalidInput,
		Op:   "iam.app",
		Err:  &IAMMessageError{Message: "invalid grant type: " + grantType},
	}
}

// DeleteApp deletes an application. The lookup is NOT tenant scoped; callers
// that hold a tenant must use DeleteAppInTenant.
func (m *AppManager) DeleteApp(ctx context.Context, clientID string) error {
	return m.DeleteAppInTenant(ctx, "", clientID)
}

// DeleteAppInTenant deletes the application tenantID holds under clientID. An
// application of another tenant is not found, also when it has the same client
// ID. A store that cannot delete within a tenant is refused. An empty tenantID
// falls back to the unscoped delete.
func (m *AppManager) DeleteAppInTenant(ctx context.Context, tenantID, clientID string) error {
	var err error
	if tenantID != "" {
		err = m.deleteAppInTenant(ctx, tenantID, clientID)
		if dberrors.IsNotFound(err) {
			return err
		}
	} else {
		err = m.storage.DeleteApp(ctx, clientID)
	}
	if err != nil {
		return &IAMContextError{Message: "failed to delete application", Cause: err}
	}
	return nil
}

// deleteAppInTenant asks the store for its tenant-scoped delete.
func (m *AppManager) deleteAppInTenant(ctx context.Context, tenantID, clientID string) error {
	deleter, ok := m.storage.(tenantAppDeleter)
	if !ok {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.app.delete", Err: &tenantDeleteUnsupportedError{}}
	}
	return deleter.DeleteAppByTenant(ctx, tenantID, clientID)
}

// ListApps lists applications for a tenant.
func (m *AppManager) ListApps(ctx context.Context, tenantID string, opts ListOptions) ([]*Application, error) {
	apps, err := m.storage.ListApps(ctx, tenantID, opts)
	if err != nil {
		return nil, &IAMContextError{Message: "failed to list applications", Cause: err}
	}

	// Remove hashed secrets
	for _, app := range apps {
		redactAppSecrets(app)
	}

	return apps, nil
}

// RotateSecret generates a new client secret for an application. The lookup is
// NOT tenant scoped; callers that hold a tenant must use RotateSecretInTenant.
func (m *AppManager) RotateSecret(ctx context.Context, clientID string) (*Application, error) {
	return m.RotateSecretInTenant(ctx, "", clientID)
}

// RotateSecretInTenant generates a new client secret for an application,
// requiring it to belong to tenantID. An empty tenantID falls back to the
// unscoped lookup.
func (m *AppManager) RotateSecretInTenant(ctx context.Context, tenantID, clientID string) (*Application, error) {
	// One secret per call: a try that loses its write sets the same one on
	// the record it reads again.
	clientSecret, hashedSecret, err := generateClientSecret()
	if err != nil {
		return nil, &IAMContextError{Message: "failed to generate client secret", Cause: err}
	}

	app, err := m.replaceAppGuarded(ctx, tenantID, clientID, func(app *Application) (bool, error) {
		app.ClientSecret = hashedSecret
		app.Updated = time.Now()
		return true, nil
	})
	if err != nil {
		return nil, err
	}

	// Return application with plaintext secret (only time it's visible)
	result := *app
	result.ClientSecret = clientSecret
	result.RegistrationTokenHash = ""

	return &result, nil
}

// ValidateClient validates a client ID and secret.
//
// The secret is checked before the app is read, so an unknown client, a record
// that does not decode and a known client each pay exactly one derivation, and
// client ids cannot be told apart by latency. A store outage and a failed key
// derivation are reported as "client authentication unavailable"; every other
// failure is the one opaque "invalid client credentials".
func (m *AppManager) ValidateClient(ctx context.Context, clientID, clientSecret string) (*Application, error) {
	valid, err := m.storage.ValidateClientSecret(ctx, clientID, clientSecret)
	if err != nil || !valid {
		if clientAuthUnavailable(err) {
			return nil, &IAMContextError{Message: "client authentication unavailable", Cause: err}
		}
		return nil, &IAMMessageError{Message: "invalid client credentials"}
	}

	// The secret was valid, so this read is not a probe.
	app, err := m.storage.GetApp(ctx, clientID)
	if err != nil {
		return nil, &IAMContextError{Message: "failed to load application", Cause: err}
	}

	return redactAppSecrets(app), nil
}

// ValidateClientCredentials validates client credentials and returns whether they are valid.
func (m *AppManager) ValidateClientCredentials(ctx context.Context, clientID, clientSecret string) (bool, error) {
	_, err := m.ValidateClient(ctx, clientID, clientSecret)
	if err != nil {
		return false, err
	}
	return true, nil
}

// ValidateClientCredentialsInTenant reports whether clientSecret is the
// current secret of the client clientID in tenantID. An empty tenantID is
// refused as invalid input: the caller resolves the tenant, and no client is
// ever checked in a tenant nobody named.
//
// It answers false with no error for a wrong secret, an unknown client, a
// client of another tenant and a client whose stored record or secret cannot
// be used, so a caller cannot tell those apart; each costs one derivation, so
// neither can the latency. An error means the check was not made: the store or
// the key derivation failed, the context ended or no secret was given. It
// never names the secret.
func (m *AppManager) ValidateClientCredentialsInTenant(ctx context.Context, tenantID, clientID, clientSecret string) (bool, error) {
	if tenantID == "" {
		return false, dberrors.New(dberrors.ErrInvalidInput, "iam.app.validate_credentials", "tenant_id is required")
	}
	ctx = appTenantContext(ctx, tenantID)
	if err := clientSecretCheckable(ctx, clientSecret); err != nil {
		return false, clientCheckError(clientID, err)
	}

	// The secret is compared with the record this read returned: a second read
	// by client ID could find another tenant's record, or a newer one.
	app, err := m.storage.GetAppByTenant(ctx, tenantID, clientID)
	// A caller that left during the read must not buy a derivation, whatever
	// the read returned: the derivation cannot be cancelled.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, clientCheckError(clientID, ctxErr)
	}
	valid, reason, err := checkRecordSecret(app, err, clientID, clientSecret)
	if !valid {
		if l, ok := m.storage.(clientAuthRefusalLogger); ok {
			l.logClientAuthRefusal(clientID, tenantID, reason, err)
		}
	}
	if err != nil && !isClientCredentialRefusal(err) {
		return false, clientCheckError(clientID, err)
	}
	return err == nil && valid, nil
}

// Helper methods

func (m *AppManager) validateRegisterOptions(opts RegisterAppOptions) error {
	if opts.Name == "" {
		return &IAMMessageError{Message: "application name is required"}
	}

	// Redirect URIs are only required for interactive grants (authorization
	// code, implicit, hybrid). A client configured exclusively for
	// non-interactive grants (client_credentials, device, JWT bearer) does
	// not use redirect URIs at all — per RFC 6749 §4.4 they are irrelevant.
	method := registeredAuthMethod(opts.TokenEndpointAuthMethod)
	grants := registeredGrantTypes(method, opts.GrantTypes)
	if appRequiresRedirectURIs(grants) {
		if err := validateRedirectURIs(opts.RedirectURIs); err != nil {
			return err
		}
	}

	// Validate grant types (if provided) - empty is allowed since defaults will be applied
	for _, gt := range opts.GrantTypes {
		if !isValidGrantType(gt) {
			return newInvalidGrantTypeError(gt)
		}
	}
	if err := validateCertificateClientGrants(method, grants); err != nil {
		return err
	}

	// Submitted response types are checked against the grant types the app
	// will hold, the defaults included; empty takes the default "code".
	if err := validateResponseTypes(opts.ResponseTypes, effectiveGrantTypes(grants)); err != nil {
		return err
	}

	// Validate the per-app default service audience (empty = no default).
	if err := ValidateDefaultAudience(opts.DefaultAudience); err != nil {
		return &IAMContextError{Message: "invalid default audience", Cause: err}
	}

	// The method and the client's certificates are checked by the same rules
	// an update applies.
	if err := ValidateTokenEndpointAuthMethod(method); err != nil {
		return err
	}
	if method == AuthMethodSelfSignedTLSClientAuth && opts.JWKS == "" && opts.JWKSURI == "" {
		return ErrMTLSThumbprintRequired
	}
	return validateClientKeySet(method, opts.JWKS, opts.JWKSURI)
}

// appRequiresRedirectURIs reports whether any of the provided grant types is
// an interactive grant that uses redirect URIs. When the grant types list is
// empty we return true because the defaults applied in RegisterApp include
// authorization_code, which does require redirects.
func appRequiresRedirectURIs(grants []string) bool {
	if len(grants) == 0 {
		return true
	}
	for _, g := range grants {
		if g == GrantTypeAuthorizationCode {
			return true
		}
	}
	return false
}

// RedirectURIFragmentError reports a redirect URI that carries a fragment
// component, which draft-ietf-oauth-v2-1 §2.3 forbids.
type RedirectURIFragmentError struct {
	URI string
}

func (e *RedirectURIFragmentError) Error() string {
	return "redirect URI must not contain a fragment: " + e.URI
}

// validateRedirectURIs checks a non-empty set of redirect URIs with
// validateRedirectURI. Registration and update share it so both refuse the
// same URIs with the same error.
func validateRedirectURIs(uris []string) error {
	if len(uris) == 0 {
		return &InvalidRedirectURIError{Reason: "at least one redirect URI is required"}
	}
	for _, uri := range uris {
		if err := validateRedirectURI(uri); err != nil {
			return err
		}
	}
	return nil
}

// validateRedirectURI validates a redirect URI according to OAuth2
// requirements. Every refusal is an *InvalidRedirectURIError.
func validateRedirectURI(uri string) error {
	if uri == "" {
		return &InvalidRedirectURIError{Reason: "redirect URI cannot be empty"}
	}

	parsed, err := url.Parse(uri)
	if err != nil {
		return &InvalidRedirectURIError{URI: uri, Reason: "invalid URI format", Cause: err}
	}

	// Must not have a fragment, not even an empty one (draft-ietf-oauth-v2-1
	// §2.3): url.Parse leaves Fragment empty for a trailing bare '#', so
	// check the raw string.
	if strings.Contains(uri, "#") {
		return &InvalidRedirectURIError{
			URI:    uri,
			Reason: "redirect URI must not contain a fragment",
			Cause:  &RedirectURIFragmentError{URI: uri},
		}
	}

	// Must have a scheme
	if parsed.Scheme == "" {
		return &InvalidRedirectURIError{URI: uri, Reason: "URI must have a scheme"}
	}

	// HTTP is only allowed for localhost (development)
	if parsed.Scheme == "http" {
		host := parsed.Hostname()
		if host != "localhost" && host != "127.0.0.1" && host != "::1" {
			return &InvalidRedirectURIError{URI: uri, Reason: "HTTP scheme is only allowed for localhost"}
		}
	} else if parsed.Scheme != "https" {
		return &InvalidRedirectURIError{URI: uri, Reason: "URI scheme must be HTTPS (or HTTP for localhost)"}
	}

	return nil
}

// isValidGrantType checks if a grant type is a valid OAuth2.1 grant type.
// The password and implicit grant types are excluded per OAuth 2.1 (draft-ietf-oauth-v2-1).
func isValidGrantType(grantType string) bool {
	validGrantTypes := map[string]bool{
		"authorization_code": true,
		"client_credentials": true,
		"refresh_token":      true,
		"urn:ietf:params:oauth:grant-type:device_code": true,
	}
	return validGrantTypes[grantType]
}

// supportedResponseTypes is the one list of response types the authorization
// endpoint serves. Discovery advertises it as response_types_supported and
// registration and update accept nothing outside it.
// effectiveGrantTypes returns the grant types a registration stores:
// grantTypes, or the authorization_code + refresh_token default when empty.
func effectiveGrantTypes(grantTypes []string) []string {
	if len(grantTypes) == 0 {
		return []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken}
	}
	return grantTypes
}

var supportedResponseTypes = []string{ResponseTypeCode}

// SupportedResponseTypes returns a copy of the response types this
// authorization server supports, the value discovery advertises.
func SupportedResponseTypes() []string {
	return slices.Clone(supportedResponseTypes)
}

// validateResponseTypes reports ErrInvalidResponseType when a response type
// is not in supportedResponseTypes, or when "code" is requested without the
// authorization_code grant (RFC 7591 §2.1).
func validateResponseTypes(responseTypes, grantTypes []string) error {
	for _, rt := range responseTypes {
		if !slices.Contains(supportedResponseTypes, rt) {
			return ErrInvalidResponseType
		}
	}
	if slices.Contains(responseTypes, ResponseTypeCode) && !slices.Contains(grantTypes, GrantTypeAuthorizationCode) {
		return ErrInvalidResponseType
	}
	return nil
}

// Helper functions

// clientIDSuffixEncoding encodes the random segment of a client identifier.
//
// It is base32 (RFC 4648, unpadded) rather than base64url deliberately: the
// identifier is tenant + ClientIDSeparator + suffix, and TenantFromClientID
// recovers the tenant by splitting on the LAST separator. base64url's alphabet
// contains "_", so roughly one suffix in six carried the separator and the
// split cut the identifier in the wrong place — the client was then looked up
// under a tenant that does not exist and could never authenticate
// (go-quicbaas#644). base32's alphabet is A-Z2-7, which is disjoint from the
// separator, so the split is unambiguous for every suffix the generator can
// produce, whatever the tenant id contains.
var clientIDSuffixEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// generateClientID generates a unique client ID for an application. The tenant
// segment is recoverable with TenantFromClientID, which is how every token
// endpoint scopes its storage context before resolving the client.
func generateClientID(tenantID string) (string, error) {
	// Generate random suffix
	b, err := xkms.Rand(8)
	if err != nil {
		return "", err
	}
	suffix := clientIDSuffixEncoding.EncodeToString(b)

	return ClientIDPrefix + tenantID + ClientIDSeparator + suffix, nil
}

// generateClientSecret generates a secure client secret and its hash.
// Returns (plaintext_secret, hashed_secret, error).
func generateClientSecret() (string, string, error) {
	// Generate secure random bytes
	b, err := xkms.Rand(32)
	if err != nil {
		return "", "", err
	}

	// Encode as base64
	plaintext := "sk_" + base64.RawURLEncoding.EncodeToString(b)

	// Store the secret as a PBKDF2-HMAC-SHA256 digest (#37). bcrypt's Blowfish
	// core is not FIPS-approved, and x/crypto/bcrypt never enters crypto/* so
	// the fips140=only gate cannot catch it; deriveSecretHash is the KDF the
	// rest of IAM already uses.
	hashed, err := deriveSecretHash(plaintext)
	if err != nil {
		return "", "", err
	}

	return plaintext, hashed, nil
}

// verifyClientSecret checks a plaintext client secret against its stored hash.
//
// Only the current PBKDF2-HMAC-SHA256 digest is verified. Anything else --
// the pre-#37 bcrypt form, or any value that does not parse as a digest this
// package wrote -- is refused outright, in every mode, and reported as
// ErrSecretRotationRequired rather than as a mismatch (owner-ruled
// 2026-08-25). The predicate is orchestrator_auth.go's isLegacySecretHash,
// the same "does not parse" test service-account secrets already use, so an
// unrecognized digest is never fed to a comparison that cannot understand it.
//
// Refusing rather than accepting is the safer half of the migration, for three
// reasons. bcrypt cannot run under GODEBUG=fips140=only at all -- its Blowfish
// core is unapproved and x/crypto/bcrypt never enters crypto/*, so the module
// cannot intercept it -- which would make legacy acceptance dead code in
// exactly the regulated deployments #37 exists to serve. Honouring a stored
// digest's own embedded cost would also let a tampered record dictate how long
// an authentication worker is occupied; secret_kdf.go already refuses that for
// PBKDF2, calling a single accepted work factor "a security property rather
// than a simplification", and accepting arbitrary bcrypt costs would
// contradict it. And refusal removes the cost-pinning denial-of-service class
// outright instead of capping it.
//
// The remedy for a legacy record is rotation, which is why the error is
// distinguishable from bad credentials: an operator reading it should see
// "rotate me", not "authentication is broken". Callers on the wire must still
// not echo it -- see the AuthenticateClient path, which maps every failure to
// one opaque response.
func verifyClientSecret(stored, plaintext string) (bool, error) {
	// Every path performs exactly one derivation, at the accepted work factor.
	// A record with no usable digest is compared against timingEqualizerDigest
	// and the result discarded: returning early instead would make an obsolete
	// or malformed record answer in microseconds while a current one costs
	// pbkdf2Iterations, so response latency would tell an unauthenticated
	// caller which client IDs exist and how their secrets are stored. That is
	// the enumeration channel secret_kdf.go refuses for the work factor, and
	// collapsing the error text alone does not close it (Codex review of #118).
	if isLegacySecretHash(stored) {
		if err := equalizeSecretCheck(plaintext); err != nil {
			return false, err
		}
		return false, &SecretRotationRequiredError{}
	}
	return checkSecretHash(stored, plaintext)
}

// equalizeSecretCheck pays the one derivation a real comparison costs, for a
// client that has no usable digest. It fails when that derivation fails, as
// the comparison for a known client does: a client that has a usable digest
// must not be told from one that has none while the KDF is failing.
func equalizeSecretCheck(plaintext string) error {
	_, err := checkSecretHash(timingEqualizerDigest, plaintext)
	return err
}

// clientSecretCheckable reports why a presented client secret must not be
// checked at all. Neither answer depends on stored state, so neither probes
// for a client ID and neither costs a derivation. The derivation cannot be
// cancelled, so a caller that has already gone away must not buy one.
func clientSecretCheckable(ctx context.Context, clientSecret string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if clientSecret == "" {
		return ErrSecretEmpty
	}
	return nil
}

// clientAuthRefusalLogger is a storage that writes the reason a client
// authentication was refused to the operator's log. reason is one of the
// clientAuthReason constants, or empty when the store failed; err is the error
// of the check, if any.
type clientAuthRefusalLogger interface {
	logClientAuthRefusal(clientID, tenantID, reason string, err error)
}

// checkRecordSecret checks clientSecret against the application record a
// lookup of clientID returned, app or readErr. It holds every rule on such a
// record, so the storages, which look a client up by its ID, and the
// AppManager, which looks it up in a tenant, cannot differ. reason names the
// refusal for the operator's log.
//
// ONLY a genuine not-found and a record that does not decode are equalized: a
// lookup miss that answered without deriving would leak which client IDs
// exist, and so would a broken record, so each pays the cost of a real
// verification. Every other lookup error -- cancellation, deadline, a backend
// outage -- is returned at once. Deriving for those would burn 600,000
// uncancellable iterations for a caller that has already left, and during a
// storage incident it would add that cost to every failing authentication,
// amplifying the outage it is reacting to. Nor is there anything to hide: a
// backend failure is not a per-client signal (Codex review of #118).
//
// A store outage is returned as clientStoreUnavailableError, so the token
// endpoint can answer server_error instead of telling the client its
// credentials are wrong.
func checkRecordSecret(app *Application, readErr error, clientID, clientSecret string) (valid bool, reason string, err error) {
	switch {
	case readErr == nil:
	case dberrors.IsNotFound(readErr):
		reason = clientAuthReasonUnknownClient
	case errors.As(readErr, new(*appRecordCorruptError)):
		reason = clientAuthReasonRecordCorrupt
	case errors.Is(readErr, context.Canceled) || errors.Is(readErr, context.DeadlineExceeded):
		return false, "", readErr
	default:
		return false, "", &clientStoreUnavailableError{ClientID: clientID, Cause: readErr}
	}
	if readErr != nil {
		if err := equalizeSecretCheck(clientSecret); err != nil {
			return false, clientAuthReasonDerivationFailed, err
		}
		return false, reason, readErr
	}

	valid, err = verifyClientSecret(app.ClientSecret, clientSecret)
	switch {
	case errors.As(err, new(*secretDerivationError)):
		return false, clientAuthReasonDerivationFailed, err
	case err != nil:
		return false, clientAuthReasonSecretUnusable, err
	case !valid:
		return false, clientAuthReasonSecretMismatch, nil
	// The derivation above ran whatever the method, so a certificate client
	// answers in the same time as a secret one.
	case !methodAcceptsSecret(app.TokenEndpointAuthMethod):
		return false, clientAuthReasonCertificateMethod, nil
	}
	return true, "", nil
}

// StorageOption configures an IAM storage implementation. It is variadic on
// the constructors so adding one never breaks an existing caller.
type StorageOption func(*storageOptions)

type storageOptions struct {
	logger storageLogger
}

// storageLogger is the smallest logger a storage needs: one leveled formatter.
// Narrowing it to this rather than interfaces.Logger is what lets the server
// pass its concrete *logger.Logger directly -- that type satisfies Warnf but
// not the full interface, whose WithError returns a different logger type.
type storageLogger interface {
	Warnf(format string, args ...interface{})
}

// WithStorageLogger gives a storage a logger for operator-facing events.
// Without one those events are silently dropped, which is the pre-existing
// behavior and is why this is an option rather than a required argument.
func WithStorageLogger(l storageLogger) StorageOption {
	return func(o *storageOptions) { o.logger = l }
}

func applyStorageOptions(opts []StorageOption) storageOptions {
	var o storageOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}
	return o
}

// warnRotationRequired records that a stored client secret predates the
// current KDF and the application must be rotated.
//
// Without it the refusal is invisible: ErrSecretRotationRequired is collapsed
// into the same opaque response as any other authentication failure before it
// reaches the caller, so an operator upgrading a deployment that still holds
// legacy records would see a wave of invalid_client with nothing anywhere
// naming rotation as the remedy. This mirrors what AuthenticateServiceAccount
// already does for service accounts (#118 F6).
func warnRotationRequired(l storageLogger, clientID string) {
	if l == nil {
		return
	}
	l.Warnf("oauth2 application holds a pre-KDF client secret; rotation required (see AppManager.RotateSecret or iam.HashClientSecret): client_id=%s", clientID)
}

// constantTimeCompare performs constant-time string comparison.
func constantTimeCompare(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
