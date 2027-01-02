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
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-webauthn/webauthn/protocol"

	qrdbdao "github.com/jeremyhahn/go-qrdb/pkg/dao"
	qrdbkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	// go-xkms/sdk/go re-exports the WebAuthn CredentialStore and Credential
	// types but not UserStore, so the registrant lookup the factor label and
	// the assurance gate depend on takes the same justified direct package
	// import webauthn_factor_writethrough.go documents.
	xkmswebauthn "github.com/jeremyhahn/go-xkms/pkg/webauthn"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// WebAuthnFactoryConfig holds the relying-party configuration used by the
// per-tenant xkms WebAuthn services. The fields mirror
// xkmswebauthn.Config — the bridge between quicbaas's IAMWebAuthnConfig
// (in pkg/config) and the underlying go-webauthn library.
type WebAuthnFactoryConfig struct {
	RPID                    string
	RPDisplayName           string
	RPOrigins               []string
	Timeout                 time.Duration
	UserVerification        string
	AttestationPreference   string
	ResidentKeyRequirement  string
	AuthenticatorAttachment string
	Debug                   bool
}

// WebAuthnFactoryParams contains the dependencies required to build a
// per-tenant xkms WebAuthn service.
type WebAuthnFactoryParams struct {
	// Config is the WebAuthn relying-party configuration. Required.
	Config WebAuthnFactoryConfig

	// QRDB is the qrdb SDK client used to back the per-tenant user and
	// credential stores via xkms's qrdb adapter pair (Phase 4). The
	// factory does not take ownership of the client lifecycle.
	// Required.
	QRDB *qrdbsdk.Client

	// InProcessQRDB is a private client over the embedded node's in-process
	// services. It checks no caller, so it serves only calls that carry no
	// principal, each bound to the relying party's tenant: an invitee
	// registering a passkey has no session yet, and an index registration has
	// no caller at all. On QRDB such a call runs as the service principal,
	// which go-qrdb refuses in every tenant but the system one. A call with a
	// principal stays on QRDB and is checked as that principal, except for the
	// caller's own passkeys: those are this service's records, so the factory
	// checks that the caller owns them and then reads them here.
	// Optional; when nil every call takes QRDB.
	InProcessQRDB *qrdbsdk.Client

	// AttestationRecorder resolves the node's trusted-server attestation
	// recorder for the fido2 write-through. Required: without it a completed
	// ceremony cannot record what it proved, and the write-through fails the
	// enrollment closed. The server derives it by type assertion on the node's
	// auth-factor servicer (pkg/server); tests inject a fake.
	AttestationRecorder AttestationRecorderResolver

	// Logger is the slog logger passed to each xkms Service. Optional;
	// defaults to slog.Default() when nil.
	Logger *slog.Logger

	// Settings resolves a tenant's per-tenant WebAuthn override so the factory
	// can build a service with that tenant's RPID/RPDisplayName/RPOrigins,
	// falling back per-field to Config when the override is empty. Optional;
	// when nil every tenant uses the global Config (today's behavior).
	Settings TenantWebAuthnSettingsProvider

	// Assurance is the minimum attestation level a NON-administrative
	// registration must prove. Administrative registrations are always held to
	// hardware regardless of this value.
	//
	// The zero value is WebAuthnAssuranceHardware, so a caller that does not
	// set it gets the strict policy. This is deliberate: the field is the one
	// an operator uses to LOOSEN the gate, never to tighten it.
	Assurance WebAuthnAssurance

	// AAGUIDAllowlist is the authenticator-model gate applied once the
	// attestation statement has proven the AAGUID is meaningful. Optional in
	// the sense that the factory constructs without it — but a nil allowlist
	// DENIES any enrollment that must prove hardware, rather than being
	// skipped. See AAGUIDAllowlist.Check.
	AAGUIDAllowlist *AAGUIDAllowlist

	// Admins resolves whether a registrant holds an administrative role, so a
	// tenant-permissive deployment still holds its administrators to hardware.
	// Optional; nil means the gate cannot tell, and it resolves an unknown
	// account to administrative.
	Admins WebAuthnAdminResolver

	// AttestationRoots are the manufacturer attestation roots an authenticator's
	// batch attestation certificate must chain to before it counts as hardware.
	//
	// Nil means no roots are configured, which REFUSES hardware enrollment
	// rather than trusting any attestation certificate: go-webauthn assigns
	// "basic_full" without walking the trust path, so an unverified chain is a
	// claim rather than evidence. See webauthn_attestation_chain.go.
	AttestationRoots *WebAuthnAttestationRoots
}

// TenantWebAuthnSettingsProvider resolves a tenant's WebAuthn relying-party
// override. It is satisfied by the IAM TenantManager (GetTenant -> Settings.
// WebAuthn). Returning (nil, nil) means the tenant has no override and the
// factory uses the global Config unchanged.
type TenantWebAuthnSettingsProvider interface {
	// WebAuthnSettingsFor returns the tenant's WebAuthn override, or nil when
	// the tenant configured none. A non-nil error fails service construction
	// closed (the tenant's WebAuthn surface is unavailable rather than
	// silently using a stale/global RP).
	WebAuthnSettingsFor(ctx context.Context, tenantID string) (*TenantWebAuthnConfig, error)
}

// WebAuthnFactoryConfigError reports an invalid factory configuration.
type WebAuthnFactoryConfigError struct {
	Field string
}

// Error implements error.
func (e *WebAuthnFactoryConfigError) Error() string {
	if e == nil || e.Field == "" {
		return "iam.webauthn.factory: invalid configuration"
	}
	return "iam.webauthn.factory: missing or invalid field: " + e.Field
}

// WebAuthnSettingsReadError reports a genuine store/read failure while
// resolving a tenant's per-tenant WebAuthn relying-party override. It is a
// fail-closed signal: a known-but-unreadable tenant must NOT silently fall
// back to the global RP (an isolation leak). The factory denies the WebAuthn
// ceremony for that tenant rather than serving it under the wrong relying
// party. A not-found tenant is NOT this error — that case is the legitimate
// "no per-tenant override" path and still falls back to the global RP.
type WebAuthnSettingsReadError struct {
	TenantID string
	Cause    error
}

// Error implements error.
func (e *WebAuthnSettingsReadError) Error() string {
	if e == nil {
		return "iam.webauthn.settings: read error"
	}
	msg := "iam.webauthn.settings: failed to resolve tenant override: " + e.TenantID
	if e.Cause != nil {
		return msg + ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the underlying cause for errors.Is and errors.As support.
func (e *WebAuthnSettingsReadError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// WebAuthnTenantRPError reports a tenant whose resolved relying party — the
// global config with the tenant's stored override merged on — fails the
// relying-party shape rules. It is a fail-closed signal: the factory builds
// no service for the tenant, so its ceremonies are denied rather than served
// by a relying party that can never verify one. Correcting the tenant's
// WebAuthn settings clears it.
type WebAuthnTenantRPError struct {
	TenantID string
	Cause    error
}

// Error implements error.
func (e *WebAuthnTenantRPError) Error() string {
	return "iam.webauthn.factory: tenant " + e.TenantID +
		" has an invalid relying party: " + e.Cause.Error()
}

// Unwrap returns the *TenantWebAuthnOverrideError naming the bad field.
func (e *WebAuthnTenantRPError) Unwrap() error { return e.Cause }

// WebAuthnLoginSessionError reports a failure to correlate a FinishLogin
// assertion back to its originating BeginLogin ceremony session. It is an
// auth fail-closed signal: the manager refuses to dispatch the assertion to
// xkms when the per-ceremony challenge is absent or does not match any stored
// session, preventing a concurrent or forged request from being cross-wired
// onto another in-flight login.
type WebAuthnLoginSessionError struct {
	Reason string
}

// Error implements error.
func (e *WebAuthnLoginSessionError) Error() string {
	if e == nil || e.Reason == "" {
		return "iam.webauthn.login: login session not found"
	}
	return "iam.webauthn.login: " + e.Reason
}

// WebAuthnUserResolverError reports that FinishLogin could not map the asserted
// webauthn identity back to a canonical broker iam.User. It is an auth
// fail-closed signal: the manager refuses to surface a half-populated user
// (which would yield a token with an unusable subject and no roles) when the
// canonical user store is missing or returns no user.
type WebAuthnUserResolverError struct {
	Reason string
}

// Error implements error.
func (e *WebAuthnUserResolverError) Error() string {
	if e == nil || e.Reason == "" {
		return "iam.webauthn.login: canonical user resolution failed"
	}
	return "iam.webauthn.login: " + e.Reason
}

// WebAuthnServiceFactory builds and caches per-tenant xkms WebAuthn
// services. Each tenant gets its own *xkmswebauthn.Service backed by
// the xkms qrdb adapter pair scoped to that tenant id (Option A from
// the Phase 5 plan: lazy-cached per-tenant services). The cache uses
// sync.Map for concurrent-safe lookups; the first lookup for a given
// tenant constructs the service, subsequent lookups hit the cache.
//
// The factory deliberately does not pre-create services for every
// tenant — most tenants never use webauthn, and constructing a service
// per tenant carries a per-instance cost (the user/credential store
// adapter pair plus the in-memory ceremony session store). Lazy
// construction keeps the platform's footprint proportional to active
// usage.
type WebAuthnServiceFactory struct {
	params WebAuthnFactoryParams
	logger *slog.Logger

	// services caches one *xkmswebauthn.Service per tenant. An entry never
	// outlives a ResetTenant or Reset issued after its build began: see
	// ResetTenant for the ordering that guarantees it.
	services sync.Map // map[tenantID]*xkmssdk.WebAuthnService

	// constructLocks serialises ServiceFor builds for the same tenant id
	// so concurrent lookups don't construct duplicate services. The
	// stored value is a *sync.Mutex per tenant id; the per-tenant locks
	// avoid global contention. Resets never take these locks: they are
	// ordered against an in-flight build by generations instead.
	constructLocks sync.Map // map[tenantID]*sync.Mutex

	// generations counts the resets issued for each tenant id. ServiceFor
	// compares the count before and after a build to detect a reset that
	// raced it. Like constructLocks, it grows with the number of tenants.
	generations sync.Map // map[tenantID]*atomic.Uint64
}

// NewWebAuthnServiceFactory constructs the factory. The QRDB client and
// the WebAuthn config must be valid; the factory validates the config
// up-front so misconfiguration surfaces at startup rather than at
// first ceremony.
func NewWebAuthnServiceFactory(params WebAuthnFactoryParams) (*WebAuthnServiceFactory, error) {
	if params.QRDB == nil {
		return nil, &WebAuthnFactoryConfigError{Field: "QRDB"}
	}
	if params.AttestationRecorder == nil {
		return nil, &WebAuthnFactoryConfigError{Field: "AttestationRecorder"}
	}
	if params.Config.RPID == "" {
		return nil, &WebAuthnFactoryConfigError{Field: "Config.RPID"}
	}
	if params.Config.RPDisplayName == "" {
		return nil, &WebAuthnFactoryConfigError{Field: "Config.RPDisplayName"}
	}
	if len(params.Config.RPOrigins) == 0 {
		return nil, &WebAuthnFactoryConfigError{Field: "Config.RPOrigins"}
	}
	logger := params.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &WebAuthnServiceFactory{
		params: params,
		logger: logger,
	}, nil
}

// ServiceFor returns the cached xkms webauthn service for the given
// tenant id, constructing one on first access. Concurrent calls for
// the same tenant id construct only one service. The per-tenant
// relying-party configuration is resolved from the settings provider
// (when wired) with per-field fallback to the global Config; a tenant
// that configures nothing keeps the global RP unchanged.
func (f *WebAuthnServiceFactory) ServiceFor(ctx context.Context, tenantID string) (*xkmssdk.WebAuthnService, error) {
	if tenantID == "" {
		return nil, &WebAuthnFactoryConfigError{Field: "tenantID"}
	}
	if v, ok := f.services.Load(tenantID); ok {
		if svc, ok := v.(*xkmssdk.WebAuthnService); ok {
			return svc, nil
		}
	}

	// Per-tenant construction lock to prevent duplicate construction.
	lockI, _ := f.constructLocks.LoadOrStore(tenantID, &sync.Mutex{})
	lock, _ := lockI.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()

	// Re-check after acquiring the lock — another goroutine may have
	// constructed the service while we waited.
	if v, ok := f.services.Load(tenantID); ok {
		if svc, ok := v.(*xkmssdk.WebAuthnService); ok {
			return svc, nil
		}
	}

	// Capture the reset generation before the build reads any settings, so
	// a reset that lands during the build is detected below.
	gen := f.generation(tenantID)
	start := gen.Load()

	svc, err := f.buildService(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	f.services.Store(tenantID, svc)
	if gen.Load() != start {
		// A reset raced the build, which may have read the old settings.
		// Evict the entry, but still hand the caller the service it built.
		f.services.CompareAndDelete(tenantID, svc)
	}
	return svc, nil
}

// generation returns the tenant's reset counter, creating it on first use.
func (f *WebAuthnServiceFactory) generation(tenantID string) *atomic.Uint64 {
	v, _ := f.generations.LoadOrStore(tenantID, &atomic.Uint64{})
	gen, _ := v.(*atomic.Uint64)
	return gen
}

// resolveConfig builds the effective per-tenant WebAuthn relying-party
// configuration: it starts from the global Config and overrides only the
// fields the tenant explicitly set (per-field fallback). An empty RPID
// inherits the global RPID, empty origins inherit the global origins, and so
// on, mirroring the DisplayName->Name / SandboxPolicy->server-default idiom.
// When no settings provider is wired, or the tenant configured no override,
// the global Config is returned unchanged (today's behavior).
//
// A genuine store/read error from the settings provider is propagated
// (fail-closed): the WebAuthn ceremony for that tenant is denied rather than
// silently served under the global relying party. The provider distinguishes
// "tenant not found / no override" (-> nil, nil -> global fallback) from a
// store read error (-> non-nil error).
func (f *WebAuthnServiceFactory) resolveConfig(ctx context.Context, tenantID string) (WebAuthnFactoryConfig, error) {
	cfg := f.params.Config
	if f.params.Settings == nil {
		return cfg, nil
	}
	override, err := f.params.Settings.WebAuthnSettingsFor(ctx, tenantID)
	if err != nil {
		return WebAuthnFactoryConfig{}, err
	}
	if override == nil {
		return cfg, nil
	}
	if override.RPID != "" {
		cfg.RPID = override.RPID
	}
	if override.RPDisplayName != "" {
		cfg.RPDisplayName = override.RPDisplayName
	}
	if len(override.RPOrigins) > 0 {
		cfg.RPOrigins = override.RPOrigins
	}
	return cfg, nil
}

// publicRegistrationClosed is go-xkms's AllowPublicRegistration as quicbaas
// always sets it: false, written explicitly rather than left nil. A ceremony
// never creates an account. Self-service registration is the BROKER's: the
// identity store creates the pending account and the ceremony only binds a
// credential to it (ruling 189, #482). When this was open, go-xkms created the
// account itself with the email as its username, and the broker's own create
// then collided on the email.
func publicRegistrationClosed() *bool {
	closed := false
	return &closed
}

// xkmsWebAuthnConfig projects the resolved per-tenant factory config onto the
// go-xkms relying-party config. It is the one place the projection happens,
// kept separate from buildService so the field-for-field mapping — including
// AllowPublicRegistration, which go-xkms reads as closed when left nil — can
// be asserted without a live qrdb transport.
func xkmsWebAuthnConfig(resolved WebAuthnFactoryConfig) *xkmssdk.WebAuthnConfig {
	return &xkmssdk.WebAuthnConfig{
		RPID:                    resolved.RPID,
		RPDisplayName:           resolved.RPDisplayName,
		RPOrigins:               resolved.RPOrigins,
		Timeout:                 resolved.Timeout,
		UserVerification:        resolved.UserVerification,
		AttestationPreference:   resolved.AttestationPreference,
		ResidentKeyRequirement:  resolved.ResidentKeyRequirement,
		AuthenticatorAttachment: resolved.AuthenticatorAttachment,
		Debug:                   resolved.Debug,
		AllowPublicRegistration: publicRegistrationClosed(),
	}
}

// buildService constructs a single per-tenant xkms webauthn service.
// The user and credential stores are wired through xkms's
// QRDBUserStoreAdapter (Phase 4), keyed by tenant id. The session
// store is the lightweight in-memory store that ships with xkms —
// ceremony sessions are short-lived (~60s) and process-local, so the
// in-memory implementation is a deliberate fit.
//
// The credential store is decorated with webAuthnFactorWriteThrough so a
// completed registration ALSO enrolls the authenticator in qrdb's
// UserAuthFactor store — the store the unified login ceremony resolves
// against. This is the single choke point every registration entry point
// converges on (xkms Service.FinishRegistration -> CredentialStore.Save);
// see webauthn_factor_writethrough.go for the ordering and compensation
// rationale. The same decorator revokes that factor when the credential is
// deleted, so the pair stays consistent whichever direction the mutation runs.
func (f *WebAuthnServiceFactory) buildService(ctx context.Context, tenantID string) (*xkmssdk.WebAuthnService, error) {
	resolved, err := f.resolveConfig(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	// Tenant writes validate the override, but one stored before they did
	// would otherwise reach the relying party unchecked and fail only at
	// ceremony time. Refuse to build it instead.
	merged := TenantWebAuthnConfig{RPID: resolved.RPID, RPOrigins: resolved.RPOrigins}
	if err := merged.Validate(); err != nil {
		return nil, &WebAuthnTenantRPError{TenantID: tenantID, Cause: err}
	}
	cfg := &xkmssdk.WebAuthnConfig{
		RPID:                    resolved.RPID,
		RPDisplayName:           resolved.RPDisplayName,
		RPOrigins:               resolved.RPOrigins,
		Timeout:                 resolved.Timeout,
		UserVerification:        resolved.UserVerification,
		AttestationPreference:   f.attestationConveyance(resolved.AttestationPreference),
		ResidentKeyRequirement:  resolved.ResidentKeyRequirement,
		AuthenticatorAttachment: resolved.AuthenticatorAttachment,
		Debug:                   resolved.Debug,
		AllowPublicRegistration: publicRegistrationClosed(),
	}
	users, creds, err := f.tenantStores(tenantID)
	if err != nil {
		return nil, err
	}
	logger := f.tenantLogger(tenantID)
	f.carryOverLegacyCredentials(ctx, tenantID, creds, logger)
	writeThrough, err := f.newFactorWriteThrough(creds, users, tenantID)
	if err != nil {
		return nil, err
	}
	sessions := xkmssdk.NewWebAuthnMemorySessionStore()
	return xkmssdk.NewWebAuthnService(xkmssdk.WebAuthnServiceParams{
		Config:          cfg,
		UserStore:       users,
		SessionStore:    sessions,
		CredentialStore: writeThrough,
		Logger:          logger,
	})
}

// carryOverLegacyCredentials moves tenantID's passkeys out of the keyspace an
// earlier version kept every tenant's passkeys in and into creds. It runs
// before the store serves a ceremony and is repeatable: a passkey already moved
// is not moved again, and one owned in another tenant stays where it is until
// that tenant's store opens.
//
// It works for the tenant and not for the caller whose ceremony happens to open
// the store, so it drops that caller's principal and outlives its request. The
// owner lookup is the client's own Users, which finds only users of the bound
// tenant: go-qrdb has no lookup of a user by ID across tenants, so a passkey of
// another tenant and one whose owner is gone are both reported as an owner not
// found here. Neither is a fault of this tenant's store.
//
// A passkey that cannot be moved is logged and stays in place; it does not keep
// the tenant from the passkeys its store already holds.
func (f *WebAuthnServiceFactory) carryOverLegacyCredentials(ctx context.Context, tenantID string, creds xkmssdk.WebAuthnCredentialStore, logger *slog.Logger) {
	client := f.params.InProcessQRDB
	if client == nil {
		return
	}
	ctx = qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(context.WithoutCancel(ctx), tenantID), nil)
	report, err := xkmssdk.MigrateWebAuthnLegacyCredentials(ctx, xkmswebauthn.LegacyCredentialMigration{
		Legacy:   client.KV(),
		Users:    client.Users(),
		TenantID: tenantID,
		Store:    creds,
	})
	ownerElsewhere, cause := legacyCredentialFailures(report, err)
	counts := []any{"migrated", report.Migrated, "skipped", report.Skipped,
		"owner_not_in_tenant", ownerElsewhere, "failed", report.Failed - ownerElsewhere}
	switch {
	case cause != nil:
		logger.WarnContext(ctx, "passkeys of an earlier version were not all carried over", append(counts, "error", cause)...)
	case report.Migrated > 0 || ownerElsewhere > 0:
		logger.InfoContext(ctx, "passkeys of an earlier version carried over", counts...)
	}
}

// legacyCredentialFailures separates the passkeys whose owner is not a user of
// the tenant from the ones that could not be moved. cause is the first of the
// latter, or err when the run failed without reaching a passkey, and nil when
// nothing went wrong.
func legacyCredentialFailures(report xkmswebauthn.CredentialMigrationReport, err error) (ownerElsewhere int, cause error) {
	for _, failure := range report.Failures {
		var unresolved *xkmswebauthn.CredentialOwnerUnresolvedError
		var notFound *qrdbtransport.UserNotFoundError
		if errors.As(failure, &unresolved) && errors.As(failure, &notFound) {
			ownerElsewhere++
		} else if cause == nil {
			cause = failure
		}
	}
	if cause == nil && len(report.Failures) == 0 {
		cause = err
	}
	return ownerElsewhere, cause
}

// tenantLogger returns the logger every per-tenant WebAuthn component in this
// factory annotates its records with, so a relying party built here and one
// built for the composed go-xkms module are attributable to the same tenant in
// the log.
func (f *WebAuthnServiceFactory) tenantLogger(tenantID string) *slog.Logger {
	return f.logger.With("component", "iam.webauthn", "tenant_id", tenantID)
}

// tenantStores builds the qrdb-backed WebAuthn user and credential store pair
// scoped to tenantID. It is the same adapter construction go-xkms performs for
// its own relying party, so both surfaces read and write ONE store.
func (f *WebAuthnServiceFactory) tenantStores(tenantID string) (xkmswebauthn.UserStore, xkmssdk.WebAuthnCredentialStore, error) {
	if f == nil || f.params.QRDB == nil {
		return nil, nil, &WebAuthnFactoryConfigError{Field: "QRDB"}
	}
	clients := f.tenantClients(tenantID)
	users, creds, err := xkmssdk.NewWebAuthnQRDBUserStoreAdapter(xkmssdk.WebAuthnQRDBUserStoreOptions{
		Users:      clients.users(),
		DAOFactory: clients.daoFactory(),
		TenantID:   tenantID,
	})
	if err != nil {
		return nil, nil, err
	}
	tenantUsers := &webAuthnTenantUserStore{UserStore: users, records: clients.users(), clients: clients}
	return tenantUsers, &webAuthnTenantCredentials{WebAuthnCredentialStore: creds, users: users, clients: clients}, nil
}

// tenantClients returns the go-qrdb clients tenantID's relying party works on.
func (f *WebAuthnServiceFactory) tenantClients(tenantID string) webAuthnTenantClients {
	return webAuthnTenantClients{node: f.params.QRDB, inProcess: f.params.InProcessQRDB, tenantID: tenantID}
}

// webAuthnTenantClients chooses, per call, the go-qrdb client a tenant's
// passkey calls run on: the node's client for a call carrying a principal,
// the in-process client for one without. Both are bound to the relying
// party's tenant, so a principal of another tenant is refused. A caller's own
// passkeys are the one exception: see callerHandle.
type webAuthnTenantClients struct {
	node      *qrdbsdk.Client
	inProcess *qrdbsdk.Client
	tenantID  string
}

// bind returns ctx bound to the relying party's tenant, and whether the call
// runs in process because no principal is behind it.
func (c webAuthnTenantClients) bind(ctx context.Context) (context.Context, bool) {
	return qrdbsdk.ContextWithTenant(ctx, c.tenantID), qrdbsdk.IdentityFromContext(ctx) == nil
}

// callerHandle returns the WebAuthn handle of the account behind ctx, when that
// account may own passkeys of this relying party: the principal is bound to its
// tenant and resolved to an account. The account is the one the caller was
// authenticated as, never its name or a value of the request.
func (c webAuthnTenantClients) callerHandle(ctx context.Context) ([]byte, bool) {
	identity := qrdbsdk.IdentityFromContext(ctx)
	if c.inProcess == nil || identity == nil || identity.TenantID == "" || identity.TenantID != c.tenantID {
		return nil, false
	}
	userID := auth.SubjectFromIdentity(identity).UserID
	if userID == 0 {
		return nil, false
	}
	return xkmswebauthn.HandleFromUserID(userID), true
}

// ownerContext returns the context the caller's own passkeys are reached with
// once ownership was checked: the relying party's tenant and no principal, so
// the calls made with it run in process.
func (c webAuthnTenantClients) ownerContext(ctx context.Context) context.Context {
	return qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(ctx, c.tenantID), nil)
}

// users returns the user client of the tenant's user store.
func (c webAuthnTenantClients) users() qrdbtransport.UserClient {
	if c.inProcess == nil {
		return c.node.Users()
	}
	return &webAuthnTenantUsers{UserClient: c.node.Users(), inProcess: c.inProcess.Users(), clients: c}
}

// factors returns the auth-factor client of the tenant's login factors, or
// nil when the node's client serves none.
func (c webAuthnTenantClients) factors() qrdbtransport.UserAuthFactorClient {
	node := c.node.UserAuthFactors()
	if node == nil || c.inProcess == nil {
		return node
	}
	inProcess := c.inProcess.UserAuthFactors()
	if inProcess == nil {
		return node
	}
	return &webAuthnTenantFactors{UserAuthFactorClient: node, inProcess: inProcess, clients: c}
}

// daoFactory returns the DAO factory of the tenant's credential store.
func (c webAuthnTenantClients) daoFactory() *qrdbsdk.DAOFactory {
	if c.inProcess == nil {
		return qrdbsdk.NewClientDAOFactory(c.node)
	}
	return qrdbdao.NewFactoryWithConfig(&qrdbdao.FactoryConfig{
		KVStoreProvider: func(uint64) qrdbkvstore.KVStore {
			node, nodeOK := c.node.KVStore().(webAuthnKVStore)
			inProcess, inProcessOK := c.inProcess.KVStore().(webAuthnKVStore)
			if !nodeOK || !inProcessOK {
				// The DAO refuses a factory that yields no store.
				return nil
			}
			return &webAuthnTenantKVStore{node: node, inProcess: inProcess, clients: c}
		},
	})
}

// webAuthnTenantUsers is the user client of a tenant's WebAuthn user store.
// It covers the calls that store makes; any other call is the node client's.
type webAuthnTenantUsers struct {
	qrdbtransport.UserClient
	inProcess qrdbtransport.UserClient
	clients   webAuthnTenantClients
}

func (u *webAuthnTenantUsers) pick(ctx context.Context) (context.Context, qrdbtransport.UserClient) {
	ctx, inProcess := u.clients.bind(ctx)
	if inProcess {
		return ctx, u.inProcess
	}
	return ctx, u.UserClient
}

// GetUser answers a user of the relying party's tenant. A user ID is unique
// across tenants, so a record of another tenant is reported as not found.
func (u *webAuthnTenantUsers) GetUser(ctx context.Context, id uint64) (*qrdbtransport.User, error) {
	ctx, client := u.pick(ctx)
	user, err := client.GetUser(ctx, id)
	if err != nil {
		return nil, err
	}
	if user == nil || user.TenantID != u.clients.tenantID {
		return nil, &qrdbtransport.UserNotFoundError{ID: id}
	}
	return user, nil
}

func (u *webAuthnTenantUsers) GetUserByEmail(ctx context.Context, tenantID, email string) (*qrdbtransport.User, error) {
	ctx, client := u.pick(ctx)
	return client.GetUserByEmail(ctx, tenantID, email)
}

func (u *webAuthnTenantUsers) GetUserByUsername(ctx context.Context, tenantID, username string) (*qrdbtransport.User, error) {
	ctx, client := u.pick(ctx)
	return client.GetUserByUsername(ctx, tenantID, username)
}

func (u *webAuthnTenantUsers) CreateUser(ctx context.Context, req *qrdbtransport.CreateUserRequest) (*qrdbtransport.User, error) {
	ctx, client := u.pick(ctx)
	return client.CreateUser(ctx, req)
}

func (u *webAuthnTenantUsers) UpdateUser(ctx context.Context, req *qrdbtransport.UpdateUserRequest) (*qrdbtransport.User, error) {
	ctx, client := u.pick(ctx)
	return client.UpdateUser(ctx, req)
}

func (u *webAuthnTenantUsers) DeleteUser(ctx context.Context, id uint64) error {
	ctx, client := u.pick(ctx)
	return client.DeleteUser(ctx, id)
}

// webAuthnTenantFactors is the auth-factor client of a tenant's passkeys. It
// covers the listing and the removal; any other call is the node client's.
type webAuthnTenantFactors struct {
	qrdbtransport.UserAuthFactorClient
	inProcess qrdbtransport.UserAuthFactorClient
	clients   webAuthnTenantClients
}

func (c *webAuthnTenantFactors) pick(ctx context.Context) (context.Context, qrdbtransport.UserAuthFactorClient) {
	ctx, inProcess := c.clients.bind(ctx)
	if inProcess {
		return ctx, c.inProcess
	}
	return ctx, c.UserAuthFactorClient
}

func (c *webAuthnTenantFactors) ListAuthFactors(ctx context.Context, req *qrdbtransport.AuthFactorListRequest) (*qrdbtransport.AuthFactorListResponse, error) {
	ctx, client := c.pick(ctx)
	return client.ListAuthFactors(ctx, req)
}

func (c *webAuthnTenantFactors) RemoveAuthFactor(ctx context.Context, req *qrdbtransport.AuthFactorRemoveRequest) (*qrdbtransport.AuthFactorRemoveResponse, error) {
	ctx, client := c.pick(ctx)
	return client.RemoveAuthFactor(ctx, req)
}

// webAuthnKVStore is the go-qrdb client store with the atomic writes the
// credential DAO needs.
type webAuthnKVStore interface {
	qrdbkvstore.AtomicKVStore
	qrdbkvstore.MultiGuardedBatchKVStore
}

// webAuthnTenantKVStore is the store under a tenant's credential DAO.
type webAuthnTenantKVStore struct {
	node      webAuthnKVStore
	inProcess webAuthnKVStore
	clients   webAuthnTenantClients
}

var _ webAuthnKVStore = (*webAuthnTenantKVStore)(nil)

func (s *webAuthnTenantKVStore) pick(ctx context.Context) (context.Context, webAuthnKVStore) {
	ctx, inProcess := s.clients.bind(ctx)
	if inProcess {
		return ctx, s.inProcess
	}
	return ctx, s.node
}

// RegisterEntityIndexes runs in process: a registration takes no context, so
// there is never a caller behind it.
func (s *webAuthnTenantKVStore) RegisterEntityIndexes(entityType string, indexes []qrdbkvstore.EntityIndex) error {
	return s.inProcess.RegisterEntityIndexes(entityType, indexes)
}

func (s *webAuthnTenantKVStore) Put(ctx context.Context, key string, value []byte) error {
	ctx, store := s.pick(ctx)
	return store.Put(ctx, key, value)
}

func (s *webAuthnTenantKVStore) Get(ctx context.Context, key string) ([]byte, error) {
	ctx, store := s.pick(ctx)
	return store.Get(ctx, key)
}

func (s *webAuthnTenantKVStore) Delete(ctx context.Context, key string) error {
	ctx, store := s.pick(ctx)
	return store.Delete(ctx, key)
}

func (s *webAuthnTenantKVStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	ctx, store := s.pick(ctx)
	return store.Scan(ctx, prefix, fn)
}

func (s *webAuthnTenantKVStore) List(ctx context.Context, prefix string) ([]string, error) {
	ctx, store := s.pick(ctx)
	return store.List(ctx, prefix)
}

func (s *webAuthnTenantKVStore) Exists(ctx context.Context, key string) (bool, error) {
	ctx, store := s.pick(ctx)
	return store.Exists(ctx, key)
}

func (s *webAuthnTenantKVStore) QueryIndex(ctx context.Context, indexName string, value []byte) ([][]byte, error) {
	ctx, store := s.pick(ctx)
	return store.QueryIndex(ctx, indexName, value)
}

func (s *webAuthnTenantKVStore) ScanIndex(ctx context.Context, indexName string, start, end []byte) (map[string][][]byte, error) {
	ctx, store := s.pick(ctx)
	return store.ScanIndex(ctx, indexName, start, end)
}

func (s *webAuthnTenantKVStore) QueryCompoundIndex(ctx context.Context, indexName string, values [][]byte) ([][]byte, error) {
	ctx, store := s.pick(ctx)
	return store.QueryCompoundIndex(ctx, indexName, values)
}

func (s *webAuthnTenantKVStore) ScanCompoundIndex(ctx context.Context, indexName string, prefix [][]byte, start, end []byte) (map[string][][]byte, error) {
	ctx, store := s.pick(ctx)
	return store.ScanCompoundIndex(ctx, indexName, prefix, start, end)
}

func (s *webAuthnTenantKVStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	ctx, store := s.pick(ctx)
	return store.PutIfAbsent(ctx, key, value)
}

func (s *webAuthnTenantKVStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	ctx, store := s.pick(ctx)
	return store.CompareAndDelete(ctx, key, expected)
}

func (s *webAuthnTenantKVStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	ctx, store := s.pick(ctx)
	return store.CompareAndSwap(ctx, key, expected, next)
}

func (s *webAuthnTenantKVStore) PutAllIfUnchanged(ctx context.Context, guardKey string, guardValue []byte, writes []qrdbkvstore.KV) (bool, error) {
	ctx, store := s.pick(ctx)
	return store.PutAllIfUnchanged(ctx, guardKey, guardValue, writes)
}

func (s *webAuthnTenantKVStore) PutAllIfAllUnchanged(ctx context.Context, guards []qrdbkvstore.Guard, writes []qrdbkvstore.KV) (bool, error) {
	ctx, store := s.pick(ctx)
	return store.PutAllIfAllUnchanged(ctx, guards, writes)
}

// webAuthnTenantUserStore is a tenant's WebAuthn user store. A user it returns
// carries the user's passkeys. The user record is always read as the caller, so
// go-qrdb decides who reads it; the passkeys that come with the caller's own
// record are the caller's own and are read in process.
type webAuthnTenantUserStore struct {
	xkmswebauthn.UserStore
	records qrdbtransport.UserClient
	clients webAuthnTenantClients
}

// TenantID returns the tenant this store looks users up in.
func (s *webAuthnTenantUserStore) TenantID() string { return s.clients.tenantID }

// own returns the caller's own user when lookup, run as the caller, answers the
// caller's own record, and nil otherwise. The caller then makes the plain call,
// which reports what stood in the way.
func (s *webAuthnTenantUserStore) own(ctx context.Context, lookup func(ctx context.Context) (*qrdbtransport.User, error)) (xkmswebauthn.User, error) {
	handle, ok := s.clients.callerHandle(ctx)
	if !ok {
		return nil, nil
	}
	record, err := lookup(ctx)
	if err != nil || record == nil || !bytes.Equal(xkmswebauthn.HandleFromUserID(record.ID), handle) {
		return nil, nil
	}
	return s.UserStore.GetByID(s.clients.ownerContext(ctx), handle)
}

// GetByID returns the user with the handle userID.
func (s *webAuthnTenantUserStore) GetByID(ctx context.Context, userID []byte) (xkmswebauthn.User, error) {
	if handle, ok := s.clients.callerHandle(ctx); ok && bytes.Equal(handle, userID) {
		user, err := s.own(ctx, func(ctx context.Context) (*qrdbtransport.User, error) {
			id, err := xkmswebauthn.UserIDFromHandle(userID)
			if err != nil {
				return nil, err
			}
			return s.records.GetUser(ctx, id)
		})
		if user != nil || err != nil {
			return user, err
		}
	}
	return s.UserStore.GetByID(ctx, userID)
}

// GetByEmail returns the user with the given email address.
func (s *webAuthnTenantUserStore) GetByEmail(ctx context.Context, email string) (xkmswebauthn.User, error) {
	user, err := s.own(ctx, func(ctx context.Context) (*qrdbtransport.User, error) {
		return s.records.GetUserByEmail(ctx, s.clients.tenantID, email)
	})
	if user != nil || err != nil {
		return user, err
	}
	return s.UserStore.GetByEmail(ctx, email)
}

// GetByUsername returns the user with the given username.
func (s *webAuthnTenantUserStore) GetByUsername(ctx context.Context, username string) (xkmswebauthn.User, error) {
	user, err := s.own(ctx, func(ctx context.Context) (*qrdbtransport.User, error) {
		return s.records.GetUserByUsername(ctx, s.clients.tenantID, username)
	})
	if user != nil || err != nil {
		return user, err
	}
	return s.UserStore.GetByUsername(ctx, username)
}

// webAuthnTenantCredentials confines a credential store to the passkeys of
// one tenant's users. The node's client keeps every tenant's credentials in
// one keyspace, under the credential ID alone, so a credential belongs to a
// tenant only through its owner: one whose owner is not a user of the tenant
// is reported as not found.
//
// A passkey is this service's own record, so the store decides about a caller's
// own passkeys itself: a caller who is a user of the tenant reaches the
// passkeys of that account in process, after the owner was compared. Any other
// call with a principal is go-qrdb's to decide, on the node's client.
type webAuthnTenantCredentials struct {
	xkmssdk.WebAuthnCredentialStore
	users   xkmswebauthn.UserStore
	clients webAuthnTenantClients
}

// ownsUser reports whether userID names a user of the store's tenant.
func (s *webAuthnTenantCredentials) ownsUser(ctx context.Context, userID []byte) (bool, error) {
	if _, err := s.users.GetByID(ctx, userID); err != nil {
		if errors.Is(err, xkmswebauthn.ErrUserNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// caller returns the handle of the user of the tenant behind ctx and the
// context that user's own passkeys are reached with. A nil handle is a call
// the owner rule does not cover.
func (s *webAuthnTenantCredentials) caller(ctx context.Context) ([]byte, context.Context, error) {
	handle, ok := s.clients.callerHandle(ctx)
	if !ok {
		return nil, ctx, nil
	}
	own := s.clients.ownerContext(ctx)
	owned, err := s.ownsUser(own, handle)
	if err != nil || !owned {
		return nil, ctx, err
	}
	return handle, own, nil
}

// forUser returns the context the passkeys of userID are reached with: the
// owner's when the caller is that user, and ctx itself for any other call.
func (s *webAuthnTenantCredentials) forUser(ctx context.Context, userID []byte) (context.Context, error) {
	if handle, ok := s.clients.callerHandle(ctx); !ok || !bytes.Equal(handle, userID) {
		return ctx, nil
	}
	_, scoped, err := s.caller(ctx)
	return scoped, err
}

// find returns the passkey credID, the context it is reached with, and whether
// it is the caller's own by the owner of the stored record. A user of the
// tenant who may read neither it nor other users' passkeys gets the same
// ErrCredentialNotFound whether or not the passkey exists.
func (s *webAuthnTenantCredentials) find(ctx context.Context, credID []byte) (*xkmssdk.WebAuthnCredential, context.Context, bool, error) {
	handle, own, err := s.caller(ctx)
	if err != nil {
		return nil, ctx, false, err
	}
	if handle != nil {
		cred, ownErr := s.WebAuthnCredentialStore.GetByCredentialID(own, credID)
		if ownErr == nil && bytes.Equal(cred.UserID, handle) {
			return cred, own, true, nil
		}
		if ownErr != nil && !errors.Is(ownErr, xkmswebauthn.ErrCredentialNotFound) {
			return nil, ctx, false, ownErr
		}
	}
	cred, err := s.tenantCredential(ctx, credID)
	if handle != nil && qrdbDenied(err) {
		err = xkmswebauthn.ErrCredentialNotFound
	}
	if err != nil {
		return nil, ctx, false, err
	}
	return cred, ctx, false, nil
}

// qrdbDenied reports whether err is go-qrdb's refusal of the caller, as opposed
// to a call that failed.
func qrdbDenied(err error) bool {
	var rbacDenied *qrdbsdk.PermissionDeniedError
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	return errors.As(err, &rbacDenied) || errors.As(err, &abacDenied)
}

// tenantCredential reads the passkey credID with ctx when its owner is a user
// of the tenant.
func (s *webAuthnTenantCredentials) tenantCredential(ctx context.Context, credID []byte) (*xkmssdk.WebAuthnCredential, error) {
	cred, err := s.WebAuthnCredentialStore.GetByCredentialID(ctx, credID)
	if err != nil {
		return nil, err
	}
	owned, err := s.ownsUser(ctx, cred.UserID)
	if err != nil {
		return nil, err
	}
	if !owned {
		return nil, xkmswebauthn.ErrCredentialNotFound
	}
	return cred, nil
}

// Save stores a new passkey. A caller adds one to the caller's own account; a
// credential ID that is already stored is refused whoever owns it.
func (s *webAuthnTenantCredentials) Save(ctx context.Context, cred *xkmssdk.WebAuthnCredential) error {
	if cred != nil {
		var err error
		if ctx, err = s.forUser(ctx, cred.UserID); err != nil {
			return err
		}
	}
	return s.WebAuthnCredentialStore.Save(ctx, cred)
}

// GetByUserID returns the passkeys of a user of the tenant, and none for any
// other user.
func (s *webAuthnTenantCredentials) GetByUserID(ctx context.Context, userID []byte) ([]*xkmssdk.WebAuthnCredential, error) {
	ctx, err := s.forUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	owned, err := s.ownsUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !owned {
		return []*xkmssdk.WebAuthnCredential{}, nil
	}
	return s.WebAuthnCredentialStore.GetByUserID(ctx, userID)
}

// GetByCredentialID returns the passkey when its owner is a user of the
// tenant and the caller may read it.
func (s *webAuthnTenantCredentials) GetByCredentialID(ctx context.Context, credID []byte) (*xkmssdk.WebAuthnCredential, error) {
	cred, _, _, err := s.find(ctx, credID)
	return cred, err
}

// forUpdate returns the context the stored passkey cred names is changed with.
// The owner of the stored record decides, and an update never moves the
// caller's own passkey to another account.
func (s *webAuthnTenantCredentials) forUpdate(ctx context.Context, cred *xkmssdk.WebAuthnCredential) (context.Context, error) {
	if cred == nil || len(cred.ID) == 0 {
		return ctx, nil
	}
	stored, scoped, own, err := s.find(ctx, cred.ID)
	if err != nil {
		return nil, err
	}
	if own && !bytes.Equal(stored.UserID, cred.UserID) {
		return nil, xkmswebauthn.ErrCredentialOwnerMismatch
	}
	return scoped, nil
}

// Update refreshes a passkey of the tenant.
func (s *webAuthnTenantCredentials) Update(ctx context.Context, cred *xkmssdk.WebAuthnCredential) error {
	ctx, err := s.forUpdate(ctx, cred)
	if err != nil {
		return err
	}
	return s.WebAuthnCredentialStore.Update(ctx, cred)
}

// UpdateSignCount refreshes the sign counter of a passkey of the tenant.
func (s *webAuthnTenantCredentials) UpdateSignCount(ctx context.Context, cred *xkmssdk.WebAuthnCredential, checked uint32) error {
	ctx, err := s.forUpdate(ctx, cred)
	if err != nil {
		return err
	}
	return s.WebAuthnCredentialStore.UpdateSignCount(ctx, cred, checked)
}

// Delete removes a passkey of the tenant.
func (s *webAuthnTenantCredentials) Delete(ctx context.Context, credID []byte) error {
	_, scoped, _, err := s.find(ctx, credID)
	if err != nil {
		return err
	}
	return s.WebAuthnCredentialStore.Delete(scoped, credID)
}

// DeleteByUserID removes the passkeys of a user of the tenant.
func (s *webAuthnTenantCredentials) DeleteByUserID(ctx context.Context, userID []byte) error {
	ctx, err := s.forUser(ctx, userID)
	if err != nil {
		return err
	}
	owned, err := s.ownsUser(ctx, userID)
	if err != nil || !owned {
		return err
	}
	return s.WebAuthnCredentialStore.DeleteByUserID(ctx, userID)
}

// newFactorWriteThrough is THE construction path for the qrdb fido2
// write-through decorator. Both relying parties that persist passkeys on a
// composed node go through it: the per-tenant service this factory builds
// (buildService) and the composed go-xkms module's own service, which reaches
// it through DecorateCredentialStore. Forking the construction is what
// produced go-quicbaas#484 — a credential registered on one surface with no
// login factor on the other — so there is deliberately only one.
func (f *WebAuthnServiceFactory) newFactorWriteThrough(
	inner xkmssdk.WebAuthnCredentialStore,
	users xkmswebauthn.UserStore,
	tenantID string,
) (*webAuthnFactorWriteThrough, error) {
	if f == nil || f.params.QRDB == nil {
		return nil, &WebAuthnFactoryConfigError{Field: "QRDB"}
	}
	return newWebAuthnFactorWriteThrough(
		inner, users, f.tenantClients(tenantID).factors(), f.params.AttestationRecorder, tenantID, f.gate(), f.tenantLogger(tenantID))
}

// DecorateCredentialStore wraps inner — a WebAuthn credential store built by a
// relying party this factory did NOT construct — so a registration completed
// there enrolls the same qrdb fido2 login factor a registration on quicbaas's
// own surface does.
//
// The composed go-xkms module serves its own registration ceremony at
// /api/v1/webauthn/sdk/registration/* (what `xkey auth register` posts to) over
// the SAME qrdb-backed credential store, through a relying party it builds
// itself. Without this decoration that surface persists a credential and no
// login factor, and the unified login ceremony then refuses the resulting
// assertion with "factor not found" — go-quicbaas#484.
//
// The user store is rebuilt here rather than taken from the caller because the
// factor's label and the assurance gate's administrator check both read the
// registrant through the store scoped to tenantID, and only this factory knows
// how that adapter is constructed.
func (f *WebAuthnServiceFactory) DecorateCredentialStore(
	inner xkmssdk.WebAuthnCredentialStore,
	tenantID string,
) (xkmssdk.WebAuthnCredentialStore, error) {
	if f == nil {
		return nil, &WebAuthnFactoryConfigError{Field: "factory"}
	}
	if tenantID == "" {
		return nil, &WebAuthnFactorStoreConfigError{Field: "tenantID"}
	}
	// Validated BEFORE the stores are derived: a doomed call must not first
	// construct qrdb adapters it will throw away, and the refusal must not
	// depend on how far into construction the failure happens to surface.
	if inner == nil {
		return nil, &WebAuthnFactorStoreConfigError{Field: "CredentialStore"}
	}
	// Only the user store is wanted: inner already IS the credential store
	// the caller's relying party built over this tenant, so the adapter's own
	// credential store would be a second handle on the same records.
	users, _, err := f.tenantStores(tenantID)
	if err != nil {
		return nil, err
	}
	writeThrough, err := f.newFactorWriteThrough(inner, users, tenantID)
	if err != nil {
		// Widened explicitly rather than returned through, so an error yields a
		// genuinely nil interface. `return f.newFactorWriteThrough(...)` would
		// hand back a nil *webAuthnFactorWriteThrough inside a NON-nil
		// interface, which reads as a usable store to any caller that checks
		// the value rather than the error — go-xkms's own decorator seam grew a
		// typed-nil guard for exactly this shape. Today every reachable failure
		// is refused above, so this is the guard that keeps that true when a new
		// failure mode is added to newFactorWriteThrough.
		return nil, err
	}
	return writeThrough, nil
}

// gate builds the enrollment assurance gate the per-tenant write-through
// applies. It is constructed per service rather than stored once so a factory
// Reset picks up a re-wired allowlist.
func (f *WebAuthnServiceFactory) gate() *WebAuthnAttestationGate {
	return NewWebAuthnAttestationGate(
		f.params.Assurance,
		f.params.AAGUIDAllowlist,
		f.params.Admins,
	)
}

// AttestationRoots returns the configured manufacturer attestation roots, or
// nil when none are configured. Ceremony entry points read them through the
// factory so the trust store and the gate that depends on it are wired from one
// place.
func (f *WebAuthnServiceFactory) AttestationRoots() *WebAuthnAttestationRoots {
	if f == nil {
		return nil
	}
	return f.params.AttestationRoots
}

// VerifyAttestationChain verifies a parsed registration's attestation trust
// path and returns a context carrying the result for the assurance gate.
//
// It is the single helper every ceremony entry point calls, so the three
// surfaces that can finish a registration — the manager, the tenant-scoped
// route that dispatches into xkms, and the multi-protocol FIDO2 service — agree
// on what was verified rather than each deciding for itself.
//
// A verification failure is NOT fatal here. Enrollment policy belongs to the
// gate: a tenant-permissive deployment may legitimately enroll an authenticator
// with no usable chain, and refusing at this point would apply the
// administrator's rule to everyone. The context simply carries no verified
// chain, which the gate reads as "not proven" and refuses only where hardware
// is required. The reason is returned so the caller can log it.
func (f *WebAuthnServiceFactory) VerifyAttestationChain(
	ctx context.Context,
	parsed *protocol.ParsedCredentialCreationData,
) (context.Context, error) {
	chain, err := f.AttestationRoots().VerifyChain(parsed)
	if err != nil {
		// Clear, do not pass through: a proof this server did not just produce
		// must not survive a verification that failed.
		return clearAttestationChain(ctx), err
	}
	return contextWithAttestationChain(ctx, chain), nil
}

// attestationConveyance resolves the attestation conveyance the relying party
// asks the browser for.
//
// A deployment that requires hardware MUST request "direct": with the default
// "none" conveyance the browser strips the attestation statement before the RP
// ever sees it, so the authenticator reports no AAGUID and there is nothing to
// verify. That is the defect that made the AAGUID allowlist vacuous even when
// an operator configured it strictly — the gate was asked to test an
// identifier the ceremony had already discarded.
//
// The override raises conveyance, never lowers it: an operator who configured
// "enterprise" keeps it, and one who configured "none" while requiring
// hardware gets "direct" rather than a gate that can only ever refuse.
func (f *WebAuthnServiceFactory) attestationConveyance(configured string) string {
	// Conveyance is raised whenever ANY registration on this node might have to
	// prove hardware — which includes assurance "any", because administrators
	// are held to hardware under that policy too. Raising it only for
	// assurance=="hardware" left a deployment where admins could never enroll:
	// the browser stripped the statement the gate then demanded.
	if f.params.Assurance.AllowsSoftwareAdministrators() {
		return configured
	}
	switch strings.ToLower(strings.TrimSpace(configured)) {
	case "direct", "enterprise":
		return configured
	default:
		return "direct"
	}
}

// Reset clears all cached services. Tests use this to force fresh
// construction; production callers should not need it. The factory
// remains usable after Reset.
//
// Reset bumps every tenant's generation, not only the cached tenants', because
// a tenant whose build is in flight is not cached yet. The ordering argument
// is the one ResetTenant documents.
func (f *WebAuthnServiceFactory) Reset() {
	f.generations.Range(func(_, v any) bool {
		if gen, ok := v.(*atomic.Uint64); ok {
			gen.Add(1)
		}
		return true
	})
	f.services.Range(func(k, _ any) bool {
		f.services.Delete(k)
		return true
	})
}

// ResetTenant evicts the cached service for a single tenant so the next
// ServiceFor rebuilds it from the tenant's current settings. Callers invoke
// it after a tenant updates its WebAuthn override (RPID/origins/display name)
// so the change takes effect without restarting the process. Evicting an
// uncached tenant is a no-op.
//
// ResetTenant takes no lock, so it never waits on a build in progress. It
// bumps the tenant's generation first and deletes the cached entry second;
// ServiceFor captures the generation before its build and re-reads it after
// storing the result. Every interleaving with an in-flight build therefore
// leaves no stale entry behind:
//   - If the reset bumps the generation before ServiceFor re-reads it,
//     ServiceFor sees the change and evicts its own entry.
//   - If the reset bumps it after the re-read, the store has already
//     happened, so the reset's delete evicts the entry.
//   - If the reset happened before ServiceFor captured the generation, the
//     build reads the settings that were already committed, and its entry
//     is fresh.
func (f *WebAuthnServiceFactory) ResetTenant(tenantID string) {
	f.generation(tenantID).Add(1)
	f.services.Delete(tenantID)
}

// OnTenantSettingsChanged implements TenantSettingsObserver: it evicts the
// tenant's cached WebAuthn service so the next ServiceFor rebuilds it from the
// tenant's updated RPID/origins/display-name override.
func (f *WebAuthnServiceFactory) OnTenantSettingsChanged(tenantID string) {
	f.ResetTenant(tenantID)
}

// TenantManagerWebAuthnSettings adapts a TenantManager into a
// TenantWebAuthnSettingsProvider for the factory: it resolves a tenant's
// WebAuthn override from TenantSettings.WebAuthn. A tenant that does not exist
// or that configured no override yields (nil, nil) so the factory uses the
// global Config (today's behavior is preserved).
type TenantManagerWebAuthnSettings struct {
	tenants TenantManager
}

// NewTenantManagerWebAuthnSettings wraps a TenantManager as a
// TenantWebAuthnSettingsProvider.
func NewTenantManagerWebAuthnSettings(tenants TenantManager) *TenantManagerWebAuthnSettings {
	return &TenantManagerWebAuthnSettings{tenants: tenants}
}

// WebAuthnSettingsFor returns the tenant's WebAuthn override, or nil when the
// tenant has no per-tenant settings.
//
// It fails closed on a genuine store/read error: a known-but-unreadable
// tenant must NOT silently fall back to the global relying party (an isolation
// leak). The resolution distinguishes the two cases the tenant store already
// exposes:
//
//   - tenant not found (dberrors.IsNotFound) -> (nil, nil): the legitimate
//     "no per-tenant override" path; the factory uses the global RP. Existing
//     tenants that never configured an override are unaffected.
//   - any other GetTenant error (storage/transport/decode failure) ->
//     (*WebAuthnSettingsReadError): the WebAuthn ceremony for that tenant is
//     denied rather than served under the wrong relying party.
//
// The tenant catalog lives in the system namespace, so the read is bound to
// it whatever tenant ctx carries: a caller acting inside tenantID (credential
// administration) would otherwise read that tenant's own store, find no
// catalog record there, and get the global relying party as "no override".
func (a *TenantManagerWebAuthnSettings) WebAuthnSettingsFor(ctx context.Context, tenantID string) (*TenantWebAuthnConfig, error) {
	if a == nil || a.tenants == nil {
		return nil, nil
	}
	tenant, err := a.tenants.GetTenant(tenantctx.WithSystem(ctx), tenantID) // the tenant catalog lives in the system namespace
	if err != nil {
		if dberrors.IsNotFound(err) {
			// No such tenant: the legitimate not-configured case. Fall back
			// to the global RP, preserving today's behavior.
			return nil, nil
		}
		// Genuine store/read error for a tenant that may well exist: fail
		// closed instead of leaking the global RP into another tenant's
		// ceremony.
		return nil, &WebAuthnSettingsReadError{TenantID: tenantID, Cause: err}
	}
	return tenant.Settings.WebAuthn, nil
}
