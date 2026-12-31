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
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/oauth2"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// FederationManager orchestrates external IdP authentication.
type FederationManager interface {
	// Provider Management
	RegisterProvider(ctx context.Context, provider *ExternalProvider) error
	GetProvider(ctx context.Context, tenantID, providerID string) (*ExternalProvider, error)
	GetProviderByName(ctx context.Context, tenantID, providerName string) (*ExternalProvider, error)
	UpdateProvider(ctx context.Context, provider *ExternalProvider) error
	DeleteProvider(ctx context.Context, tenantID, providerID string) error
	ListProviders(ctx context.Context, tenantID string, opts ListOptions) ([]*ExternalProvider, error)

	// Authentication Flow
	BeginLogin(ctx context.Context, tenantID, providerName, redirectURI string) (*LoginRedirect, error)
	HandleCallback(ctx context.Context, stateToken, authCode string) (*FederationResult, error)

	// Account Linking
	LinkAccount(ctx context.Context, userID uint64, tenantID, providerID, externalToken string) error
	UnlinkAccount(ctx context.Context, userID uint64, tenantID, providerID string) error
	GetUserLinks(ctx context.Context, userID uint64, tenantID string) ([]*FederatedIdentity, error)
}

// ProviderResolver performs home-realm provider discovery: it resolves the
// tenant and the home provider from non-secret routing hints. It is satisfied by
// *HomeRealmDirectory and injected into the federation manager so BeginLogin can
// select a provider automatically when the caller does not name one.
type ProviderResolver interface {
	// ResolveProvider resolves both the tenant and the home provider from hints.
	ResolveProvider(ctx context.Context, hints RealmHints, lister ProviderLister) (RealmProvider, error)
	// ResolveProviderForTenant selects the home provider within an already-known
	// tenant (used when BeginLogin is given an explicit tenant ID).
	ResolveProviderForTenant(ctx context.Context, tenantID string, hints RealmHints, lister ProviderLister) (RealmProvider, error)
}

// FederationResult contains the result of a successful federation authentication.
type FederationResult struct {
	// User is the authenticated or provisioned user.
	User *User `json:"user"`

	// FederatedIdentity is the identity link.
	FederatedIdentity *FederatedIdentity `json:"federated_identity"`

	// AccessToken is the QuicBaaS access token.
	AccessToken string `json:"access_token"`

	// RefreshToken is the QuicBaaS refresh token.
	RefreshToken string `json:"refresh_token,omitempty"`

	// ExpiresIn is the access token lifetime in seconds.
	ExpiresIn int64 `json:"expires_in"`

	// Provisioned indicates whether the user was newly created.
	Provisioned bool `json:"provisioned"`

	// ScopesGranted are the platform token scopes (the `scp` catalog) granted to
	// this login, resolved from the IdP claim->scope mappings (or DefaultScopes)
	// and carried on the issued access token.
	ScopesGranted []string `json:"scopes_granted,omitempty"`
}

// OIDCDiscoveryDocument represents the OIDC discovery document.
type OIDCDiscoveryDocument struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	UserinfoEndpoint      string   `json:"userinfo_endpoint"`
	JwksURI               string   `json:"jwks_uri"`
	ScopesSupported       []string `json:"scopes_supported"`
	ClaimsSupported       []string `json:"claims_supported"`
}

// oauthClientCacheEntry holds a cached OAuth2 config and OIDC discovery info.
type oauthClientCacheEntry struct {
	config    *oauth2.Config
	discovery *OIDCDiscoveryDocument
	expiresAt time.Time
}

// DefaultFederationManager is the default implementation of FederationManager.
type DefaultFederationManager struct {
	providerStorage ProviderStorage
	linkStorage     FederationStorage
	stateStorage    StateStorage
	identityStore   *IdentityStore
	oidcProvider    *OIDCProvider
	auditLogger     AuditLogger
	httpClient      *http.Client

	// OAuth client cache (keyed by providerCacheKey: tenant, provider ID,
	// incarnation and configuration)
	clientCache   map[string]*oauthClientCacheEntry
	clientCacheMu sync.RWMutex
	cacheTTL      time.Duration

	// State nonce expiry
	stateExpiry time.Duration

	// ID-token validator cache (keyed by providerCacheKey). Each entry validates the
	// UPSTREAM IdP's ID token (JWKS/iss/aud), distinct from the quicbaas
	// platformtoken validator.
	idTokenValidators   map[string]*idTokenValidatorEntry
	idTokenValidatorsMu sync.RWMutex

	// now is the clock used for ID-token freshness and JWKS-cache expiry. It is
	// injectable for deterministic tests.
	now func() time.Time

	// providerResolver performs home-realm provider discovery for BeginLoginHRD
	// and for BeginLogin when no provider name is supplied. It is optional: when
	// nil, HRD-driven selection is unavailable and a missing provider name is an
	// error (preserving the legacy explicit-name behaviour).
	providerResolver ProviderResolver

	// bootstrapGate reports whether a bootstrap admin already exists. It guards
	// registration of SYSTEM-tenant (operator) providers so the bootstrap
	// ordering invariant holds on EVERY path that reaches RegisterProvider --
	// not just the OperatorSSORegistrar. When nil, system-tenant registration
	// fails closed (no gate => cannot verify the admin => deny). It is never
	// consulted for non-system tenants, which federate independently.
	bootstrapGate AdminPresenceChecker

	// providerLinkMu orders link writes against provider deletion. A link
	// write holds it shared from its final provider check through the
	// write; DeleteProvider holds it exclusively. A write that passed its
	// check therefore lands before the delete, which removes it, and a
	// write that checks after the delete finds the provider gone or
	// re-registered and is refused. The lock orders writers on this server
	// only: a writer on another server sharing storage can commit after the
	// delete's link check. Such a link carries the Created time of the
	// provider it was made for, so it resolves only under it, and the delete
	// removes links only under the caller's roles:assign.
	providerLinkMu sync.RWMutex

	// linkGuard decides whether an existing local account may receive a
	// federated link. When nil, every link to an existing account is refused.
	linkGuard LinkTargetGuard
}

// orphanLinkIndexRemover is implemented by a link store whose external index
// can outlive its link record; DeleteProvider uses it to clear such entries.
type orphanLinkIndexRemover interface {
	DeleteOrphanLinkIndexes(ctx context.Context, tenantID, providerID string) error
}

// FederationManagerOption configures the federation manager.
type FederationManagerOption func(*DefaultFederationManager)

// WithProviderStorage sets the provider storage backend.
func WithProviderStorage(storage ProviderStorage) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.providerStorage = storage
	}
}

// WithLinkStorage sets the federation link storage backend.
func WithLinkStorage(storage FederationStorage) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.linkStorage = storage
	}
}

// WithStateStorage sets the state storage backend.
func WithStateStorage(storage StateStorage) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.stateStorage = storage
	}
}

// WithFederationIdentityStore sets the identity store.
func WithFederationIdentityStore(store *IdentityStore) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.identityStore = store
	}
}

// WithFederationOIDCProvider sets the OIDC provider for token generation.
func WithFederationOIDCProvider(provider *OIDCProvider) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.oidcProvider = provider
	}
}

// WithFederationAuditLogger sets the audit logger.
func WithFederationAuditLogger(logger AuditLogger) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.auditLogger = logger
	}
}

// WithFederationHTTPClient replaces the HTTP client federation sends every
// request with (discovery, token exchange, userinfo and JWKS). The default
// client refuses connections to loopback, private, link-local and other
// reserved addresses; a replacement carries no such check, so it is meant for
// tests only.
func WithFederationHTTPClient(client *http.Client) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.httpClient = client
	}
}

// WithClientCacheTTL sets the OAuth client cache TTL.
func WithClientCacheTTL(ttl time.Duration) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.cacheTTL = ttl
	}
}

// WithStateExpiry sets the state token expiry duration.
func WithStateExpiry(expiry time.Duration) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.stateExpiry = expiry
	}
}

// WithFederationClock sets the clock used for ID-token freshness and JWKS-cache
// expiry. It is primarily used by tests for deterministic behaviour.
func WithFederationClock(now func() time.Time) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		if now != nil {
			m.now = now
		}
	}
}

// WithProviderResolver sets the home-realm provider resolver used for
// HRD-driven provider selection (BeginLoginHRD and BeginLogin without a provider
// name).
func WithProviderResolver(resolver ProviderResolver) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.providerResolver = resolver
	}
}

// WithFederationBootstrapGate sets the admin-presence checker that guards
// SYSTEM-tenant (operator) provider registration. It enforces the bootstrap
// ordering invariant at the manager level so no transport (REST/gRPC/QUIC/MCP)
// can register a system-tenant IdP before a bootstrap admin exists. It is
// optional for non-system tenants; when it is not set, system-tenant
// registration fails closed.
func WithFederationBootstrapGate(gate AdminPresenceChecker) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.bootstrapGate = gate
	}
}

// NewFederationManager creates a new federation manager.
func NewFederationManager(opts ...FederationManagerOption) (*DefaultFederationManager, error) {
	m := &DefaultFederationManager{
		httpClient:        newFederationHTTPClient(),
		clientCache:       make(map[string]*oauthClientCacheEntry),
		idTokenValidators: make(map[string]*idTokenValidatorEntry),
		cacheTTL:          1 * time.Hour,
		stateExpiry:       5 * time.Minute,
		now:               time.Now,
	}

	for _, opt := range opts {
		opt(m)
	}

	if m.providerStorage == nil {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.new", "provider storage is required", nil)
	}
	if m.linkStorage == nil {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.new", "link storage is required", nil)
	}
	if m.stateStorage == nil {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.new", "state storage is required", nil)
	}
	if m.identityStore == nil {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.new", "identity store is required", nil)
	}

	return m, nil
}

// RegisterProvider registers a new external identity provider.
func (m *DefaultFederationManager) RegisterProvider(ctx context.Context, provider *ExternalProvider) error {
	// Generate ID if not provided
	if provider.ID == "" {
		provider.ID = uuid.New().String()
	}

	// Apply defaults before validation
	provider.ApplyDefaults()

	if err := provider.Validate(); err != nil {
		return err
	}
	if err := validateNewProviderID(provider.ID); err != nil {
		return err
	}

	// Bootstrap-ordering gate: a SYSTEM-tenant (operator) IdP may only be
	// registered once the local-factor bootstrap admin exists. This is enforced
	// here -- the single chokepoint every transport routes through -- so no path
	// can bypass it. Non-system tenants are unaffected. When no gate is wired we
	// cannot verify the admin, so we fail closed for the system tenant rather
	// than risk locking out the control plane behind a misconfigured IdP.
	if qrdbsdk.IsSystemTenant(provider.TenantID) {
		if err := m.ensureBootstrapReady(ctx); err != nil {
			m.logProviderEvent(ctx, provider, "register", false,
				map[string]interface{}{"error": err.Error()})
			return err
		}
	}

	// A provider registered under an ID that surviving account links still
	// name would inherit them, so that ID is refused, and so is one whose
	// links cannot be ruled out.
	if err := m.ensureNoRemainingLinks(ctx, provider); err != nil {
		m.logProviderEvent(ctx, provider, "register", false,
			map[string]interface{}{"error": err.Error()})
		return err
	}

	// Check for duplicate name
	existing, err := m.providerStorage.GetProviderByName(ctx, provider.TenantID, provider.Name)
	if err == nil && existing != nil {
		return NewIAMError(ErrProviderAlreadyExists, "iam.federation.register",
			fmt.Sprintf("provider with name '%s' already exists", provider.Name), nil)
	}

	now := time.Now()
	provider.Created = now
	provider.Updated = now

	if err := m.providerStorage.CreateProvider(ctx, provider); err != nil {
		return NewIAMError(ErrProviderInvalid, "iam.federation.register",
			"failed to create provider", err)
	}

	// Log audit event
	m.logProviderEvent(ctx, provider, "register", true, nil)

	return nil
}

// ensureBootstrapReady enforces the bootstrap-ordering invariant for the
// system tenant. It fails closed with ErrBootstrapNotReady when no gate is
// configured or when the gate cannot confirm an admin is present, never opening
// the configuration path on uncertainty.
func (m *DefaultFederationManager) ensureBootstrapReady(ctx context.Context) error {
	if m.bootstrapGate == nil {
		return ErrBootstrapNotReady
	}
	hasAdmin, err := m.bootstrapGate.HasAdmin(ctx)
	if err != nil {
		return NewIAMError(ErrBootstrapNotReady, "iam.federation.register",
			"failed to verify bootstrap admin presence", err)
	}
	if !hasAdmin {
		return ErrBootstrapNotReady
	}
	return nil
}

// GetProvider retrieves a provider by ID.
func (m *DefaultFederationManager) GetProvider(ctx context.Context, tenantID, providerID string) (*ExternalProvider, error) {
	if tenantID == "" || providerID == "" {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.get",
			"tenant ID and provider ID are required", nil)
	}

	provider, err := m.providerStorage.GetProvider(ctx, tenantID, providerID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrProviderNotFound
		}
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.get",
			"failed to get provider", err)
	}

	return provider, nil
}

// GetProviderByName retrieves a provider by name.
func (m *DefaultFederationManager) GetProviderByName(ctx context.Context, tenantID, providerName string) (*ExternalProvider, error) {
	if tenantID == "" || providerName == "" {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.get_by_name",
			"tenant ID and provider name are required", nil)
	}

	provider, err := m.providerStorage.GetProviderByName(ctx, tenantID, providerName)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrProviderNotFound
		}
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.get_by_name",
			"failed to get provider", err)
	}

	return provider, nil
}

// UpdateProvider updates an existing provider.
func (m *DefaultFederationManager) UpdateProvider(ctx context.Context, provider *ExternalProvider) error {
	if err := provider.Validate(); err != nil {
		return err
	}

	// Verify provider exists
	existing, err := m.providerStorage.GetProvider(ctx, provider.TenantID, provider.ID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return ErrProviderNotFound
		}
		return NewIAMError(ErrProviderInvalid, "iam.federation.update",
			"failed to get provider", err)
	}

	// Check for name collision
	if provider.Name != existing.Name {
		byName, err := m.providerStorage.GetProviderByName(ctx, provider.TenantID, provider.Name)
		if err == nil && byName != nil && byName.ID != provider.ID {
			return NewIAMError(ErrProviderAlreadyExists, "iam.federation.update",
				fmt.Sprintf("provider with name '%s' already exists", provider.Name), nil)
		}
	}

	// The snapshot carries the version its caller read and authorized
	// against (Created, the incarnation of the ID a login in flight compares,
	// and Updated, its last write). An update over any other version is
	// refused, so it never lands on a version, say one with a rotated issuer,
	// whose grant its caller was not checked for.
	read := providerVersion{Created: existing.Created, Updated: existing.Updated}
	if !read.matches(provider) {
		return &dberrors.QBError{Code: dberrors.ErrConflict, Op: "iam.federation.update", Err: &ProviderChangedError{ProviderID: provider.ID}}
	}
	// Only DeleteProvider sets or clears the deletion marker.
	provider.DeletePending = existing.DeletePending
	provider.Updated = time.Now()

	var werr error
	if vu, ok := m.providerStorage.(providerVersionedUpdater); ok {
		werr = vu.updateProviderAt(ctx, provider, read)
	} else {
		werr = m.providerStorage.UpdateProvider(ctx, provider)
	}

	// Invalidate cache, whether or not the write returned an error: a rename
	// can land and still return one, when its old name is not released.
	m.invalidateClientCache(provider.TenantID, provider.ID)

	if err := werr; err != nil {
		m.logProviderEvent(ctx, provider, "update", false,
			map[string]interface{}{"error": err.Error()})
		var changed *ProviderChangedError
		if errors.As(err, &changed) {
			return err
		}
		return NewIAMError(ErrProviderInvalid, "iam.federation.update",
			"failed to update provider", err)
	}

	// Log audit event
	m.logProviderEvent(ctx, provider, "update", true, nil)

	return nil
}

// DeleteProvider deletes a provider together with its account links. A
// provider with linked accounts, whose link store cannot say it has none, or
// that can gain links concurrently (AllowLinking or AutoProvision set) also
// takes roles:assign, decided by the CallerGrantDecider bound in ctx; a
// context with none bound is refused (see WithCallerGrantDecider).
func (m *DefaultFederationManager) DeleteProvider(ctx context.Context, tenantID, providerID string) error {
	if tenantID == "" || providerID == "" {
		return NewIAMError(ErrProviderInvalid, "iam.federation.delete",
			"tenant ID and provider ID are required", nil)
	}

	// No link write runs from here through the removal of the provider
	// record on this server: a write that passed its provider check finishes
	// first and its link takes the grant below, and a later write finds the
	// provider marked or gone.
	m.providerLinkMu.Lock()
	defer m.providerLinkMu.Unlock()

	provider, err := m.providerStorage.GetProvider(ctx, tenantID, providerID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return ErrProviderNotFound
		}
		return NewIAMError(ErrProviderInvalid, "iam.federation.delete",
			"failed to get provider", err)
	}
	// A record stored under another ID or tenant is not this provider: the
	// delete acts only on the caller's own provider.
	if provider == nil || provider.ID != providerID || provider.TenantID != tenantID {
		return ErrProviderNotFound
	}

	// A provider that can gain links takes roles:assign whatever links it
	// has, so the grant is decided before the marker: a caller without it
	// never marks the provider, and so never blocks its link writes and
	// logins, even when clearing a marker would fail.
	if provider.AllowLinking || provider.AutoProvision {
		if err := RequireCallerGrant(ctx, providerDeleteGrantResource, providerDeleteGrantAction); err != nil {
			err = &dberrors.QBError{
				Code: dberrors.ErrForbidden,
				Op:   "iam.federation.delete",
				Err: &ProviderDeleteGrantError{
					ProviderID: provider.ID,
					Permission: providerDeleteGrantResource + ":" + providerDeleteGrantAction,
					Cause:      err,
				},
			}
			m.logProviderEvent(ctx, provider, "delete", false,
				map[string]interface{}{"error": err.Error()})
			return err
		}
		ctx = withCallerGrantDecided(ctx, providerDeleteGrantResource, providerDeleteGrantAction)
	}

	// The marker goes on the stored provider before the link check, so a
	// link writer on any server whose provider check runs from here on
	// refuses the provider.
	if err := m.setDeletePending(ctx, provider, true); err != nil {
		return NewIAMError(ErrProviderInvalid, "iam.federation.delete",
			"failed to mark provider for deletion", err)
	}

	// A refused delete opens the provider to links again. A provider
	// replaced under its ID since this delete read it is not touched: the
	// conflict is returned as it is, and the replacement keeps its record,
	// its marker and its links.
	refuse := func(err error) error {
		var changed *ProviderChangedError
		if errors.As(err, &changed) {
			m.logProviderEvent(ctx, provider, "delete", false,
				map[string]interface{}{"error": err.Error()})
			return err
		}
		if clearErr := m.setDeletePending(ctx, provider, false); clearErr != nil && !errors.As(clearErr, &changed) {
			err = errors.Join(err, NewIAMError(ErrProviderInvalid, "iam.federation.delete",
				"failed to clear the deletion marker", clearErr))
		}
		m.logProviderEvent(ctx, provider, "delete", false,
			map[string]interface{}{"error": err.Error()})
		return err
	}

	// Removing linked accounts takes roles:assign from the caller, decided
	// here so every transport that reaches this delete carries it (a
	// provider that can gain links had it decided before the marker, and
	// ctx remembers that decision).
	granted, err := m.requireProviderDeleteGrant(ctx, provider)
	if err != nil {
		return refuse(err)
	}
	if !granted {
		// A link writer on another server may have passed its provider
		// check before the marker landed and committed since: links that
		// appeared take the grant now.
		if granted, err = m.requireProviderDeleteGrant(ctx, provider); err != nil {
			return refuse(err)
		}
	}

	// The provider's account links go with it, before the provider record,
	// so that no later provider under this ID finds them. A delete whose
	// links cannot be removed is refused. Only a caller holding roles:assign
	// removes links: an ungranted delete removes none, and a link committed
	// after its check is stamped with the deleted incarnation, so it never
	// resolves, and keeps the ID from being registered again.
	if granted {
		if err := m.removeProviderLinks(ctx, provider); err != nil {
			return refuse(err)
		}
	}

	// A removal that failed part way can leave external index entries whose
	// link record is gone. The link check above does not count them, so
	// they are removed here on every delete; they name no account, so this
	// takes no grant. A delete whose orphans cannot be removed is refused.
	if remover, ok := m.linkStorage.(orphanLinkIndexRemover); ok {
		if err := remover.DeleteOrphanLinkIndexes(ctx, tenantID, providerID); err != nil {
			return refuse(NewIAMError(ErrProviderInvalid, "iam.federation.delete",
				"failed to remove orphan link indexes", err))
		}
	}

	// The record goes only while it is the provider this delete read: a
	// delete delayed past a delete and re-register under the same ID
	// refuses and leaves the new provider in place.
	if err := m.deleteProviderRecord(ctx, provider); err != nil {
		var changed *ProviderChangedError
		if errors.As(err, &changed) {
			return refuse(err)
		}
		return refuse(NewIAMError(ErrProviderInvalid, "iam.federation.delete",
			"failed to delete provider", err))
	}

	// Invalidate cache
	m.invalidateClientCache(tenantID, providerID)

	// Log audit event
	m.logProviderEvent(ctx, provider, "delete", true, nil)

	return nil
}

// ListProviders returns a list of providers for a tenant.
func (m *DefaultFederationManager) ListProviders(ctx context.Context, tenantID string, opts ListOptions) ([]*ExternalProvider, error) {
	if tenantID == "" {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.list",
			"tenant ID is required", nil)
	}

	providers, err := m.providerStorage.ListProviders(ctx, tenantID, opts)
	if err != nil {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.list",
			"failed to list providers", err)
	}

	return providers, nil
}

// BeginLogin initiates the OAuth2 authorization flow. When providerName is
// supplied the named provider is used (the explicit-name path). When providerName
// is empty, home-realm provider discovery selects the provider WITHIN the given
// tenant (per-tenant default or single-provider shortcut); this requires a
// provider resolver to have been configured.
func (m *DefaultFederationManager) BeginLogin(ctx context.Context, tenantID, providerName, redirectURI string) (*LoginRedirect, error) {
	if tenantID == "" {
		return nil, NewIAMError(ErrFederationStateInvalid, "iam.federation.begin_login",
			"tenant ID is required", nil)
	}

	if providerName == "" {
		// HRD-driven selection within an already-known tenant: select the home
		// provider by per-domain mapping / tenant default / single-provider
		// shortcut, fail-closed when ambiguous.
		if m.providerResolver == nil {
			return nil, NewIAMError(ErrFederationStateInvalid, "iam.federation.begin_login",
				"provider name is required (home-realm discovery is not configured)", nil)
		}
		realm, err := m.providerResolver.ResolveProviderForTenant(ctx, tenantID, RealmHints{}, m)
		if err != nil {
			return nil, NewIAMError(ErrProviderNotFound, "iam.federation.begin_login",
				"home-realm provider discovery failed", err)
		}
		return m.beginLoginFromRealm(ctx, realm, redirectURI)
	}

	// Explicit-name path.
	provider, err := m.providerStorage.GetProviderByName(ctx, tenantID, providerName)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrProviderNotFound
		}
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.begin_login",
			"failed to get provider", err)
	}

	return m.beginLoginForProvider(ctx, provider, redirectURI)
}

// BeginLoginHRD resolves the tenant AND home provider from home-realm discovery
// hints, then begins the login. A resolution to the local realm short-circuits
// to a LoginRedirect carrying LocalRealmProviderID and no AuthURL.
func (m *DefaultFederationManager) BeginLoginHRD(ctx context.Context, hints RealmHints, redirectURI string) (*LoginRedirect, error) {
	if m.providerResolver == nil {
		return nil, NewIAMError(ErrFederationStateInvalid, "iam.federation.begin_login",
			"home-realm provider discovery is not configured", nil)
	}

	realm, err := m.providerResolver.ResolveProvider(ctx, hints, m)
	if err != nil {
		return nil, NewIAMError(ErrProviderNotFound, "iam.federation.begin_login",
			"home-realm provider discovery failed", err)
	}
	return m.beginLoginFromRealm(ctx, realm, redirectURI)
}

// beginLoginFromRealm turns a resolved RealmProvider into a LoginRedirect. A
// local-realm resolution short-circuits to the local-factor sentinel (no OAuth2
// redirect); otherwise the resolved external provider drives the flow.
func (m *DefaultFederationManager) beginLoginFromRealm(ctx context.Context, realm RealmProvider, redirectURI string) (*LoginRedirect, error) {
	// Local realm: route to the tenant's local-factor path. No OAuth2 redirect is
	// produced; the caller drives the local factor stack.
	if realm.IsLocalRealm() {
		return &LoginRedirect{ProviderID: LocalRealmProviderID}, nil
	}

	provider, err := m.providerStorage.GetProvider(ctx, realm.TenantID, realm.ProviderID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrProviderNotFound
		}
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.begin_login",
			"failed to get resolved provider", err)
	}

	return m.beginLoginForProvider(ctx, provider, redirectURI)
}

// beginLoginForProvider performs the OAuth2 authorization-flow setup for an
// already-resolved provider. It is the shared body of BeginLogin and
// BeginLoginHRD.
func (m *DefaultFederationManager) beginLoginForProvider(ctx context.Context, provider *ExternalProvider, redirectURI string) (*LoginRedirect, error) {
	tenantID := provider.TenantID

	if !provider.Enabled {
		return nil, ErrProviderDisabled
	}

	// Get or create OAuth2 config
	oauthConfig, err := m.getOAuthConfig(ctx, provider)
	if err != nil {
		return nil, err
	}

	// Generate cryptographically secure state nonce (32 bytes, base64 encoded)
	stateNonce, err := generateSecureNonce(32)
	if err != nil {
		return nil, NewIAMError(ErrFederationStateInvalid, "iam.federation.begin_login",
			"failed to generate state token", err)
	}

	// Generate a distinct OIDC nonce for ID-token replay protection. The state
	// token above is the CSRF state; the OIDC nonce is echoed back in the ID
	// token's `nonce` claim and checked at callback (OIDC core 3.1.2.7).
	oidcNonce, err := generateSecureNonce(32)
	if err != nil {
		return nil, NewIAMError(ErrFederationStateInvalid, "iam.federation.begin_login",
			"failed to generate OIDC nonce", err)
	}

	// Store state
	now := m.now()
	state := &FederationCallbackState{
		Nonce:           stateNonce,
		OIDCNonce:       oidcNonce,
		ProviderID:      provider.ID,
		ProviderCreated: provider.Created,
		TenantID:        tenantID,
		RedirectURI:     redirectURI,
		ExpiresAt:       now.Add(m.stateExpiry),
	}

	if err := m.stateStorage.SaveState(ctx, state); err != nil {
		return nil, NewIAMError(ErrFederationStateInvalid, "iam.federation.begin_login",
			"failed to store state", err)
	}

	// Generate authorization URL. Include the OIDC nonce so the IdP echoes it in
	// the ID token.
	// The state store may tenant-encode the nonce, so the redirect carries
	// the token it saved.
	authURL := oauthConfig.AuthCodeURL(state.Nonce, oauth2.AccessTypeOffline,
		oauth2.SetAuthURLParam("nonce", oidcNonce))

	return &LoginRedirect{
		AuthURL:    authURL,
		State:      state.Nonce,
		ExpiresAt:  state.ExpiresAt,
		ProviderID: provider.ID,
	}, nil
}

// takeStateFailure classifies a failed state take other than not-found. The
// failure is the server's (a storage error, or a store without a guarded
// delete), never the request's, so it keeps a server-class 5xx code: a transport
// then logs the cause and answers the caller a stable sentence instead of
// echoing the backend's text as a validation message.
func takeStateFailure(err error) error {
	code := dberrors.ErrStorage
	var qbErr *dberrors.QBError
	if errors.As(err, &qbErr) && serverFailureCode(qbErr.Code) {
		code = qbErr.Code
	}
	return dberrors.Wrapf(err, code, "iam.federation.callback", "failed to take state")
}

// serverFailureCode reports whether a cause's code may stand for a failure
// of the server: it must not describe the request (so its text is withheld)
// and must map to a 5xx status. A code such as precondition-failed is
// neither request-class nor 5xx; kept, it would answer a storage failure
// with a 4xx, so it gives way to ErrStorage and survives only as the cause.
func serverFailureCode(code dberrors.ErrorCode) bool {
	return !dberrors.DescribesRequest(code) && code.HTTPStatus() >= 500
}

// HandleCallback processes the OAuth2 callback.
func (m *DefaultFederationManager) HandleCallback(ctx context.Context, stateToken, authCode string) (*FederationResult, error) {
	if stateToken == "" || authCode == "" {
		return nil, NewIAMError(ErrFederationStateInvalid, "iam.federation.callback",
			"state token and auth code are required", nil)
	}

	// Take the state (one-time use): of concurrent callbacks with one state
	// exactly one takes it. An expired state is consumed as well, and a
	// failed take refuses the callback.
	state, err := m.stateStorage.TakeState(ctx, stateToken)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrFederationStateNotFound
		}
		return nil, takeStateFailure(err)
	}

	// Check expiry (5-minute window) against the manager clock so freshness is
	// deterministic in tests and consistent with state creation in BeginLogin.
	if m.now().After(state.ExpiresAt) {
		return nil, ErrFederationStateExpired
	}

	// Get provider
	provider, err := m.providerStorage.GetProvider(ctx, state.TenantID, state.ProviderID)
	if err != nil {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.callback",
			"failed to get provider", err)
	}

	if !provider.Enabled {
		return nil, ErrProviderDisabled
	}

	// Refuse a provider replaced under the same ID since BeginLogin; a zero value is a state from before this field and is accepted for its few minutes of life.
	if !state.ProviderCreated.IsZero() && !provider.Created.Equal(state.ProviderCreated) {
		return nil, &dberrors.QBError{Code: dberrors.ErrConflict, Op: "iam.federation.callback", Err: &ProviderChangedError{ProviderID: provider.ID}}
	}

	// Get OAuth2 config
	oauthConfig, err := m.getOAuthConfig(ctx, provider)
	if err != nil {
		return nil, err
	}

	// Exchange code for tokens
	token, err := oauthConfig.Exchange(context.WithValue(ctx, oauth2.HTTPClient, m.httpClient), authCode)
	if err != nil {
		m.logAuthEvent(ctx, state.TenantID, nil, provider, "callback", false,
			map[string]interface{}{"error": err.Error()})
		return nil, NewIAMError(ErrOIDCTokenExchangeFailed, "iam.federation.callback",
			"token exchange failed", err)
	}

	// Extract claims from the verified ID token (fail-closed). The state carries
	// the OIDC nonce the ID token must echo.
	claims, err := m.extractClaims(ctx, provider, token, state)
	if err != nil {
		m.logAuthEvent(ctx, state.TenantID, nil, provider, "callback", false,
			map[string]interface{}{"error": err.Error()})
		return nil, err
	}

	// Process the authentication
	result, err := m.processAuthentication(ctx, provider, claims, state)
	if err != nil {
		m.logAuthEvent(ctx, state.TenantID, nil, provider, "callback", false,
			map[string]interface{}{"error": err.Error()})
		return nil, err
	}

	// Log successful authentication
	m.logAuthEvent(ctx, state.TenantID, result.User, provider, "callback", true,
		map[string]interface{}{"provisioned": result.Provisioned})

	return result, nil
}

// FederationCodeLinker links an account from an OAuth authorization code: it
// exchanges the code at the provider's token endpoint and links the identity
// the issued access token names. DefaultFederationManager implements it.
type FederationCodeLinker interface {
	LinkAccountWithCode(ctx context.Context, userID uint64, tenantID, providerID, authCode string) error
}

// LinkAccount links an existing user account to an external provider. Its
// lookups and writes run in tenantID, whatever tenant the context binds.
func (m *DefaultFederationManager) LinkAccount(ctx context.Context, userID uint64, tenantID, providerID, externalToken string) error {
	if userID == 0 || tenantID == "" || providerID == "" || externalToken == "" {
		return NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.link",
			"user ID, tenant ID, provider ID, and external token are required", nil)
	}
	return m.linkAccount(ctx, userID, tenantID, providerID, func(context.Context, *ExternalProvider) (*oauth2.Token, error) {
		return &oauth2.Token{AccessToken: externalToken}, nil
	})
}

// LinkAccountWithCode links an existing user account to an external provider
// from the authorization code of the provider's OAuth callback. The code is
// exchanged for an access token only once the provider allows linking, and the
// claims come from that token, never from the code itself.
func (m *DefaultFederationManager) LinkAccountWithCode(ctx context.Context, userID uint64, tenantID, providerID, authCode string) error {
	if userID == 0 || tenantID == "" || providerID == "" || authCode == "" {
		return NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.link",
			"user ID, tenant ID, provider ID, and auth code are required", nil)
	}
	return m.linkAccount(ctx, userID, tenantID, providerID, func(ctx context.Context, provider *ExternalProvider) (*oauth2.Token, error) {
		oauthConfig, err := m.getOAuthConfig(ctx, provider)
		if err != nil {
			return nil, err
		}
		token, err := oauthConfig.Exchange(context.WithValue(ctx, oauth2.HTTPClient, m.httpClient), authCode)
		if err != nil {
			return nil, NewIAMError(ErrOIDCTokenExchangeFailed, "iam.federation.link",
				"token exchange failed", err)
		}
		return token, nil
	})
}

// linkAccount runs the account link with the access token that token answers
// for the resolved provider.
func (m *DefaultFederationManager) linkAccount(ctx context.Context, userID uint64, tenantID, providerID string, token func(context.Context, *ExternalProvider) (*oauth2.Token, error)) error {
	ctx = withTenant(ctx, tenantID)

	// Verify user exists
	user, err := m.identityStore.GetUser(ctx, tenantID, userID)
	if err != nil {
		return m.auditPreResolutionLinkRefusal(ctx, tenantID, nil, userID, providerID, linkRefusalUserNotFound,
			NewIAMError(ErrUserNotFound, "iam.federation.link",
				"user not found", err))
	}

	// Get provider
	provider, err := m.providerStorage.GetProvider(ctx, tenantID, providerID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return m.auditPreResolutionLinkRefusal(ctx, tenantID, user, userID, providerID, linkRefusalProviderUnavailable,
				ErrProviderNotFound)
		}
		return m.auditPreResolutionLinkRefusal(ctx, tenantID, user, userID, providerID, linkRefusalProviderUnavailable,
			NewIAMError(ErrProviderInvalid, "iam.federation.link",
				"failed to get provider", err))
	}

	if !provider.AllowLinking {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, "", linkRefusalDisabled, ErrAccountLinkingDisabled)
	}

	// Linking requires an explicit allowed email domain list.
	if len(provider.AllowedEmailDomains) == 0 {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, "", linkRefusalDomain, NewIAMError(ErrEmailDomainNotAllowed, "iam.federation.link",
			"account linking requires the provider to list its allowed email domains",
			&EmailDomainNotAllowedError{}))
	}

	oauthToken, err := token(ctx, provider)
	if err != nil {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, "", linkRefusalCodeExchange, err)
	}

	// Extract claims. Account linking presents an access token (not an OIDC
	// authorize result), so there is no ID-token nonce to verify; claims are
	// sourced from the provider userinfo endpoint.
	claims, err := m.extractClaims(ctx, provider, oauthToken, nil)
	if err != nil {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, "", linkRefusalClaims, err)
	}

	externalID := m.extractClaim(claims, provider.ClaimMappings.Subject, DefaultSubjectClaim)
	if externalID == "" {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, "", linkRefusalMissingSubject,
			NewIAMError(ErrOIDCClaimMappingFailed, "iam.federation.link",
				"external ID not found in claims", nil))
	}

	// The link needs a verified email in an allowed domain and an eligible
	// account.
	email := m.extractClaim(claims, provider.ClaimMappings.Email, DefaultEmailClaim)
	if email == "" {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, linkRefusalMissingEmail,
			NewIAMError(ErrMissingEmailClaim, "iam.federation.link",
				"email claim missing from IdP token", &MissingEmailClaimError{}))
	}
	// email_verified vouches only for the standard email claim, so the mapped
	// address must be that same mailbox.
	if !verifiedLinkEmail(claims, email) {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, linkRefusalUnverified,
			NewIAMError(ErrEmailNotVerified, "iam.federation.link",
				"IdP email is not verified", &EmailNotVerifiedError{Email: email}))
	}
	// An explicit link joins the provider identity only to the account with
	// the same email address.
	if !sameLinkEmail(email, user.Email) {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, linkRefusalEmailMismatch,
			NewIAMError(ErrLinkTargetIneligible, "iam.federation.link",
				"the provider's verified email does not match the account's email", &LinkTargetIneligibleError{}))
	}
	if err := m.checkLinkAllowed(ctx, provider, tenantID, email, externalID, user, "iam.federation.link"); err != nil {
		return err
	}

	// Check if external ID is already linked
	existingByExternal, err := m.linkByExternal(ctx, provider, externalID)
	if err != nil && !dberrors.IsNotFound(err) {
		// Only a confirmed not-found shows the external identity is free.
		return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, linkRefusalLookup,
			NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.link",
				"failed to look up existing links", err))
	}
	if err == nil && existingByExternal != nil {
		if existingByExternal.UserID == userID {
			return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, linkRefusalAlreadyLinked,
				ErrFederatedIdentityAlreadyLinked)
		}
		return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, linkRefusalAlreadyLinked,
			NewIAMError(ErrFederatedIdentityAlreadyLinked, "iam.federation.link",
				"external identity already linked to another user", nil))
	}

	// Check if user already has a link to this provider. User IDs are only
	// unique within a tenant, so only the links of this tenant count.
	existingLinks, err := m.linkStorage.GetLinksByUser(withTenant(ctx, tenantID), userID)
	if err != nil {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, linkRefusalLookup,
			NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.link",
				"failed to look up existing links", err))
	}
	for _, link := range existingLinks {
		// A link of a deleted incarnation of the provider no longer counts.
		if link.TenantID == tenantID && link.ProviderID == providerID &&
			(link.ProviderCreated.IsZero() || link.ProviderCreated.Equal(provider.Created)) {
			return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, linkRefusalAlreadyLinked,
				ErrFederatedIdentityAlreadyLinked)
		}
	}

	// Create identity link
	now := time.Now()
	identity := &FederatedIdentity{
		ID:            uuid.New().String(),
		UserID:        userID,
		TenantID:      tenantID,
		ProviderID:    providerID,
		ExternalID:    externalID,
		ExternalEmail: email,
		ExternalName:  m.extractClaim(claims, provider.ClaimMappings.Name, DefaultNameClaim),
		Claims:        claims,
		LastLogin:     now,
		Created:       now,
		Updated:       now,
	}

	// The provider must still be the one read above: a delete and re-create
	// under the same ID while the claims were fetched refuses the link. This
	// is the last step before the link is written.
	if err := m.createLinkForCurrentProvider(ctx, tenantID, provider, "iam.federation.link", identity); err != nil {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, linkRefusalLinkWrite, err)
	}
	if err := m.recheckLinkTarget(ctx, tenantID, user, provider, identity, "iam.federation.link"); err != nil {
		return err
	}

	m.auditLinkSuccess(ctx, tenantID, user, provider, identity)

	return nil
}

// UnlinkAccount removes the link between a user and an external provider.
func (m *DefaultFederationManager) UnlinkAccount(ctx context.Context, userID uint64, tenantID, providerID string) error {
	if userID == 0 || tenantID == "" || providerID == "" {
		return NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.unlink",
			"user ID, tenant ID, and provider ID are required", nil)
	}

	// Verify user exists
	user, err := m.identityStore.GetUser(ctx, tenantID, userID)
	if err != nil {
		return NewIAMError(ErrUserNotFound, "iam.federation.unlink",
			"user not found", err)
	}

	// Find the identity link. The lookup is scoped to the caller's tenant:
	// user IDs are only unique within a tenant.
	ctx = withTenant(ctx, tenantID)
	links, err := m.linkStorage.GetLinksByUser(ctx, userID)
	if err != nil {
		return NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.unlink",
			"failed to get identity links", err)
	}

	// Collect every link of the user to this provider: a link left by a
	// deleted incarnation of the provider can sit next to the current one,
	// and unlinking must not leave either behind.
	var targetLinks []*FederatedIdentity
	for _, link := range links {
		if link.TenantID == tenantID && link.ProviderID == providerID {
			targetLinks = append(targetLinks, link)
		}
	}

	if len(targetLinks) == 0 {
		return ErrFederatedIdentityNotFound
	}

	// Get provider for audit
	provider, _ := m.providerStorage.GetProvider(ctx, tenantID, providerID)

	var deleteErr error
	for _, link := range targetLinks {
		if err := m.linkStorage.DeleteLink(ctx, link.ID); err != nil && deleteErr == nil {
			deleteErr = err
		}
	}
	if deleteErr != nil {
		return NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.unlink",
			"failed to delete identity link", deleteErr)
	}

	// Log audit event
	m.logLinkEvent(ctx, tenantID, user, provider, "unlink", true, nil)

	return nil
}

// GetUserLinks returns all federated identities for a user.
func (m *DefaultFederationManager) GetUserLinks(ctx context.Context, userID uint64, tenantID string) ([]*FederatedIdentity, error) {
	if userID == 0 || tenantID == "" {
		return nil, NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.get_links",
			"user ID and tenant ID are required", nil)
	}

	links, err := m.linkStorage.GetLinksByUser(ctx, userID)
	if err != nil {
		return nil, NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.get_links",
			"failed to list identity links", err)
	}

	// Filter by tenant
	var result []*FederatedIdentity
	for _, link := range links {
		if link.TenantID == tenantID {
			result = append(result, link)
		}
	}

	return result, nil
}

// getOAuthConfig returns or creates an OAuth2 config for the provider.
func (m *DefaultFederationManager) getOAuthConfig(ctx context.Context, provider *ExternalProvider) (*oauth2.Config, error) {
	// Check cache
	m.clientCacheMu.RLock()
	entry, ok := m.clientCache[providerCacheKey(provider)]
	m.clientCacheMu.RUnlock()

	if ok && time.Now().Before(entry.expiresAt) {
		return entry.config, nil
	}

	// Build OAuth2 config
	var authURL, tokenURL string

	if provider.Type == ProviderTypeOIDC {
		// Check if explicit endpoints are provided
		if provider.AuthURL != "" && provider.TokenURL != "" {
			authURL = provider.AuthURL
			tokenURL = provider.TokenURL
		} else {
			// Perform OIDC discovery
			discovery, err := m.discoverOIDC(ctx, provider.IssuerURL)
			if err != nil {
				return nil, err
			}
			authURL = discovery.AuthorizationEndpoint
			tokenURL = discovery.TokenEndpoint

			cfg := &oauth2.Config{
				ClientID:     provider.ClientID,
				ClientSecret: provider.ClientSecret,
				Endpoint: oauth2.Endpoint{
					AuthURL:  authURL,
					TokenURL: tokenURL,
				},
				Scopes: provider.Scopes,
			}

			// Cache with discovery info. Return the local config: another
			// goroutine may invalidate the entry once the lock is released.
			m.clientCacheMu.Lock()
			m.clientCache[providerCacheKey(provider)] = &oauthClientCacheEntry{
				config:    cfg,
				discovery: discovery,
				expiresAt: time.Now().Add(m.cacheTTL),
			}
			m.clientCacheMu.Unlock()

			return cfg, nil
		}
	} else {
		// Non-OIDC provider - use explicit endpoints
		authURL = provider.AuthURL
		tokenURL = provider.TokenURL
	}

	config := &oauth2.Config{
		ClientID:     provider.ClientID,
		ClientSecret: provider.ClientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:  authURL,
			TokenURL: tokenURL,
		},
		Scopes: provider.Scopes,
	}

	// Cache
	m.clientCacheMu.Lock()
	m.clientCache[providerCacheKey(provider)] = &oauthClientCacheEntry{
		config:    config,
		expiresAt: time.Now().Add(m.cacheTTL),
	}
	m.clientCacheMu.Unlock()

	return config, nil
}

// discoverOIDC performs OIDC discovery.
func (m *DefaultFederationManager) discoverOIDC(ctx context.Context, issuerURL string) (*OIDCDiscoveryDocument, error) {
	discoveryURL := strings.TrimSuffix(issuerURL, "/") + "/.well-known/openid-configuration"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.discover",
			"failed to create discovery request", err)
	}

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.discover",
			"failed to fetch discovery document", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.discover",
			(&DiscoveryStatusError{StatusCode: resp.StatusCode}).Error(), nil)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.discover",
			"failed to read discovery document", err)
	}

	var discovery OIDCDiscoveryDocument
	if err := json.Unmarshal(body, &discovery); err != nil {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.discover",
			"failed to parse discovery document", err)
	}

	return &discovery, nil
}

// extractClaims extracts user claims from the OAuth2 token. When an OIDC ID
// token is present it is fully verified (signature via the provider JWKS, exact
// iss, aud containing the client ID, exp/iat freshness, and nonce match against
// the login state) before its claims are trusted. Verification failure is
// fatal and fails closed — there is no fall-through to the unverified payload.
//
// state may be nil only on the account-linking path, which presents an access
// token rather than an OIDC authorize result; in that case claims are sourced
// from the userinfo endpoint.
func (m *DefaultFederationManager) extractClaims(ctx context.Context, provider *ExternalProvider, token *oauth2.Token, state *FederationCallbackState) (map[string]interface{}, error) {
	claims := make(map[string]interface{})

	// Verify and use the ID token when present (OIDC authorize result).
	if idToken, ok := token.Extra("id_token").(string); ok && idToken != "" {
		validator, err := m.idTokenValidator(ctx, provider)
		if err != nil {
			return nil, err
		}

		validated, err := validator.Validate(ctx, idToken)
		if err != nil {
			// Fail closed: a forged/unsigned/expired/wrong-iss/wrong-aud token
			// is rejected outright. No fall-through to an unverified payload.
			return nil, NewIAMError(ErrOIDCTokenExchangeFailed, "iam.federation.claims",
				"ID token verification failed", err)
		}

		// Replay protection: the ID token nonce MUST equal the OIDC nonce we
		// stashed at BeginLogin. Skipped only on the linking path (state == nil),
		// which never carries an ID token via the authorize flow.
		if state != nil && state.OIDCNonce != "" {
			if validated.Nonce != state.OIDCNonce {
				return nil, NewIAMError(ErrOIDCTokenExchangeFailed, "iam.federation.claims",
					"ID token nonce mismatch", &IDTokenNonceError{})
			}
		}

		for k, v := range validated.Raw {
			claims[k] = v
		}
		return claims, nil
	}

	// Fetch userinfo
	userInfoURL := provider.UserInfoURL
	if userInfoURL == "" {
		// Try to get from cached discovery
		m.clientCacheMu.RLock()
		entry, ok := m.clientCache[providerCacheKey(provider)]
		m.clientCacheMu.RUnlock()
		if ok && entry.discovery != nil {
			userInfoURL = entry.discovery.UserinfoEndpoint
		}
	}

	if userInfoURL == "" {
		return nil, NewIAMError(ErrOIDCUserInfoFailed, "iam.federation.claims",
			"no userinfo endpoint available", nil)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userInfoURL, nil)
	if err != nil {
		return nil, NewIAMError(ErrOIDCUserInfoFailed, "iam.federation.claims",
			"failed to create userinfo request", err)
	}
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, NewIAMError(ErrOIDCUserInfoFailed, "iam.federation.claims",
			"failed to fetch userinfo", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, NewIAMError(ErrOIDCUserInfoFailed, "iam.federation.claims",
			(&UserInfoStatusError{StatusCode: resp.StatusCode}).Error(), nil)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, NewIAMError(ErrOIDCUserInfoFailed, "iam.federation.claims",
			"failed to read userinfo response", err)
	}

	if err := json.Unmarshal(body, &claims); err != nil {
		return nil, NewIAMError(ErrOIDCUserInfoFailed, "iam.federation.claims",
			"failed to parse userinfo response", err)
	}

	return claims, nil
}

// idTokenValidator returns a cached per-provider ID-token validator, building it
// (and resolving the JWKS URL from the provider config or OIDC discovery) on
// first use. Each provider has its own issuer/JWKS/clientID.
func (m *DefaultFederationManager) idTokenValidator(ctx context.Context, provider *ExternalProvider) (*IDTokenValidator, error) {
	key := providerCacheKey(provider)
	trust := idTokenTrustKey(provider)

	m.idTokenValidatorsMu.RLock()
	entry, ok := m.idTokenValidators[key]
	m.idTokenValidatorsMu.RUnlock()
	if ok && entry.trust == trust {
		return entry.validator, nil
	}

	// Resolve the JWKS URL: explicit override, cached discovery for this
	// issuer, or fresh discovery from the issuer.
	jwksURL := provider.JWKSURL
	if jwksURL == "" {
		m.clientCacheMu.RLock()
		cachedEntry, cached := m.clientCache[key]
		m.clientCacheMu.RUnlock()
		if cached && cachedEntry.discovery != nil &&
			strings.TrimSuffix(cachedEntry.discovery.Issuer, "/") == strings.TrimSuffix(provider.IssuerURL, "/") {
			jwksURL = cachedEntry.discovery.JwksURI
		}
	}
	// If still unknown, the validator discovers it lazily from the issuer.

	validator, err := NewIDTokenValidator(IDTokenValidatorConfig{
		Issuer:     provider.IssuerURL,
		Audience:   provider.ClientID,
		JWKSURL:    jwksURL,
		CacheTTL:   m.cacheTTL,
		HTTPClient: m.httpClient,
		Now:        m.now,
	})
	if err != nil {
		return nil, NewIAMError(ErrProviderInvalid, "iam.federation.idtoken",
			"failed to build ID token validator", err)
	}

	// Reuse a validator stored concurrently only when it was built for the
	// same trust configuration; otherwise this one replaces it.
	m.idTokenValidatorsMu.Lock()
	if existing, ok := m.idTokenValidators[key]; ok && existing.trust == trust {
		validator = existing.validator
	} else {
		m.idTokenValidators[key] = &idTokenValidatorEntry{validator: validator, trust: trust}
	}
	m.idTokenValidatorsMu.Unlock()

	return validator, nil
}

// idTokenValidatorEntry binds a cached ID-token validator to the provider
// trust configuration it was built for.
type idTokenValidatorEntry struct {
	validator *IDTokenValidator
	trust     string
}

// idTokenTrustKey identifies the provider fields an ID-token validator trusts:
// a change to any of them (e.g. on another node) forces a rebuild.
func idTokenTrustKey(provider *ExternalProvider) string {
	return provider.IssuerURL + "\x00" + provider.ClientID + "\x00" + provider.JWKSURL
}

// processAuthentication handles user provisioning, account linking, and
// per-login role synchronization from the IdP claims.
func (m *DefaultFederationManager) processAuthentication(ctx context.Context, provider *ExternalProvider, claims map[string]interface{}, state *FederationCallbackState) (*FederationResult, error) {
	// Every lookup and write below runs in the tenant the login state was
	// issued for, whatever tenant the request context binds.
	ctx = withTenant(ctx, state.TenantID)
	// Extract claims using mappings
	externalID := m.extractClaim(claims, provider.ClaimMappings.Subject, DefaultSubjectClaim)
	email := m.extractClaim(claims, provider.ClaimMappings.Email, DefaultEmailClaim)
	name := m.extractClaim(claims, provider.ClaimMappings.Name, DefaultNameClaim)

	if externalID == "" {
		return nil, NewIAMError(ErrOIDCClaimMappingFailed, "iam.federation.process",
			"external ID not found in claims", nil)
	}

	// Email-based linking and email-based JIT both key off the IdP-asserted
	// email. When either is in play we enforce the email security controls on
	// the verified IdP claims BEFORE touching any user record (fail-closed):
	//
	//   1. The email claim MUST be present (no silent substitution of the
	//      external subject ID).
	//   2. The IdP MUST report email_verified == true (linking/JIT on an
	//      unverified address is an account-takeover vector).
	//   3. When AllowedEmailDomains is configured, the email's domain MUST be in
	//      the allowlist.
	emailBased := provider.AllowLinking || provider.AutoProvision
	if emailBased {
		// On a linking provider these refusals are link refusals too, and
		// are audited as such. No account is resolved yet, so the event
		// names none.
		refuse := func(reason string, err error) (*FederationResult, error) {
			if provider.AllowLinking {
				return nil, m.auditLinkRefusal(ctx, state.TenantID, nil, provider, externalID, reason, err)
			}
			return nil, err
		}
		if email == "" {
			return refuse(linkRefusalMissingEmail, NewIAMError(ErrMissingEmailClaim, "iam.federation.process",
				"email claim missing from IdP token", &MissingEmailClaimError{}))
		}
		if !claimEmailVerified(claims) {
			return refuse(linkRefusalUnverified, NewIAMError(ErrEmailNotVerified, "iam.federation.process",
				"IdP email is not verified", &EmailNotVerifiedError{Email: email}))
		}
		// A linking provider may bind this login to an existing account by
		// the mapped address, and email_verified vouches only for the
		// standard email claim: the two must be the same mailbox.
		if provider.AllowLinking && !verifiedLinkEmail(claims, email) {
			return refuse(linkRefusalUnverified, NewIAMError(ErrEmailNotVerified, "iam.federation.process",
				"the mapped email is not the IdP's verified email", &EmailNotVerifiedError{Email: email}))
		}
		if !emailDomainAllowed(provider.AllowedEmailDomains, email) {
			return refuse(linkRefusalDomain, NewIAMError(ErrEmailDomainNotAllowed, "iam.federation.process",
				"IdP email domain is not in the provider allowlist",
				&EmailDomainNotAllowedError{Domain: emailDomain(email)}))
		}
	}

	// Resolve the tenant roles from the IdP groups/roles claims BEFORE touching
	// any user record. This fails closed: if claim->role mappings are configured
	// but the IdP values match none, the login is denied here (no user is
	// provisioned, no roles are synced).
	resolution, err := resolveRoles(provider, claims)
	if err != nil {
		return nil, NewIAMError(ErrOIDCClaimMappingFailed, "iam.federation.process",
			"federated login denied by claim mapping", err)
	}

	// Fail-closed role posture: when the provider requires an explicit role
	// mapping, a login that resolved to zero roles (no GroupRoleMapping matched
	// AND no DefaultRoles configured) is denied. No zero-role user is ever
	// provisioned or linked.
	if provider.RequireExplicitRoleMapping && len(resolution.RoleIDs) == 0 {
		return nil, NewIAMError(ErrNoRolesResolvable, "iam.federation.process",
			"federated login denied: no roles resolvable", &NoRolesResolvableError{ProviderID: provider.ID})
	}

	// Resolve the platform token scopes from the IdP groups/roles claims, on the
	// same axis as roles. This also fails closed: if claim->scope mappings are
	// configured but the IdP values match none, the login is denied here before
	// any user record is touched.
	scopeResolution, err := resolveScopes(provider, claims)
	if err != nil {
		return nil, NewIAMError(ErrOIDCClaimMappingFailed, "iam.federation.process",
			"federated login denied by scope mapping", err)
	}

	now := m.now()

	// Try to find existing identity link
	identity, err := m.linkByExternal(ctx, provider, externalID)
	// coded-sentinel-ok: the CLASS is the intent; only "no link" goes on to linking or provisioning.
	if err != nil && !errors.Is(err, ErrLinkNotFound) && !dberrors.IsNotFound(err) {
		return nil, NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.process",
			"failed to read the identity link", err)
	}
	if err == nil && identity != nil {
		// User is already linked
		user, err := m.identityStore.GetUser(ctx, state.TenantID, identity.UserID)
		if err != nil {
			return nil, NewIAMError(ErrUserNotFound, "iam.federation.process",
				"linked user not found", err)
		}

		// Re-sync roles from the current IdP groups on every login.
		if err := m.syncUserRoles(ctx, state.TenantID, user.ID, resolution); err != nil {
			return nil, err
		}

		// Update last login and claims
		identity.LastLogin = now
		identity.Updated = now
		identity.Claims = claims
		_ = m.linkStorage.UpdateLink(ctx, identity)

		// Generate tokens
		return m.generateTokenResult(ctx, user, identity, false, scopeResolution)
	}

	// No existing link - try to link by email if allowed
	if provider.AllowLinking && email != "" {
		// Look the account up by the canonical form of the address the IdP
		// verified. An address that has no canonical form cannot be linked.
		lookup, ok := canonicalLinkEmail(email)
		if !ok {
			return nil, m.auditLinkRefusal(ctx, state.TenantID, nil, provider, externalID, linkRefusalDomain,
				NewIAMError(ErrLinkTargetIneligible, "iam.federation.process",
					"the IdP email address cannot be linked", &LinkTargetIneligibleError{}))
		}
		user, err := m.identityStore.GetUserByEmail(ctx, state.TenantID, lookup)
		if err != nil && !IsUserNotFound(err) && !dberrors.IsNotFound(err) {
			// Only a confirmed not-found may fall through to provisioning.
			return nil, m.auditLinkRefusal(ctx, state.TenantID, nil, provider, externalID, linkRefusalLookup,
				NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.process",
					"failed to look up the account to link", err))
		}
		if err == nil && user != nil && user.TenantID == state.TenantID {
			// The store compares addresses case-insensitively; link only the
			// mailbox the IdP named, never another spelling of it.
			if !sameLinkEmail(email, user.Email) {
				return nil, m.auditLinkRefusal(ctx, state.TenantID, user, provider, externalID, linkRefusalEmailMismatch,
					NewIAMError(ErrLinkTargetIneligible, "iam.federation.process",
						"the IdP email address does not match the account", &LinkTargetIneligibleError{}))
			}
			// Linking by email needs an explicit domain list and an eligible
			// account, and the role sync below must not make the account
			// administrative. A refusal ends the login; it never falls
			// through to provisioning.
			if err := m.checkLinkAllowed(ctx, provider, state.TenantID, email, externalID, user, "iam.federation.process"); err != nil {
				return nil, err
			}
			if err := m.confirmProviderCurrent(ctx, state.TenantID, provider, "iam.federation.process"); err != nil {
				return nil, err
			}

			if err := m.checkLinkRoleSync(ctx, provider, state.TenantID, externalID, user, resolution, "iam.federation.process"); err != nil {
				return nil, err
			}

			// Snapshot the roles so a failed sync can be undone.
			rolesBefore, err := m.userRoleIDs(ctx, state.TenantID, user.ID)
			if err != nil {
				return nil, m.auditLinkRefusal(ctx, state.TenantID, user, provider, externalID, linkRefusalRoleSync,
					NewIAMError(ErrUserInvalid, "iam.federation.process",
						"failed to read the account's roles", err))
			}

			// Link to existing user
			identity = &FederatedIdentity{
				ID:            uuid.New().String(),
				UserID:        user.ID,
				TenantID:      state.TenantID,
				ProviderID:    provider.ID,
				ExternalID:    externalID,
				ExternalEmail: email,
				ExternalName:  name,
				Claims:        claims,
				LastLogin:     now,
				Created:       now,
				Updated:       now,
			}

			if err := m.createLinkForCurrentProvider(ctx, state.TenantID, provider, "iam.federation.process", identity); err != nil {
				return nil, m.auditLinkRefusal(ctx, state.TenantID, user, provider, externalID, linkRefusalLinkWrite, err)
			}
			if err := m.recheckLinkTarget(ctx, state.TenantID, user, provider, identity, "iam.federation.process"); err != nil {
				return nil, err
			}

			// Re-sync roles from the current IdP groups, only once the link
			// is written and the account re-checked. The role-sync check
			// above refused any sync that grants an administrative
			// permission.
			if err := m.syncUserRoles(ctx, state.TenantID, user.ID, resolution); err != nil {
				// Undo the partial sync, then the link.
				if restoreErr := m.restoreUserRoles(ctx, state.TenantID, user.ID, rolesBefore); restoreErr != nil {
					err = errors.Join(err, fmt.Errorf("failed to restore roles after the role sync failed: %w", restoreErr))
				}
				if delErr := m.linkStorage.DeleteLink(ctx, identity.ID); delErr != nil {
					err = errors.Join(err, fmt.Errorf("failed to delete identity link %s after the role sync failed: %w", identity.ID, delErr))
				}
				return nil, m.auditLinkRefusal(ctx, state.TenantID, user, provider, externalID, linkRefusalRoleSync, err)
			}
			m.auditLinkSuccess(ctx, state.TenantID, user, provider, identity)

			return m.generateTokenResult(ctx, user, identity, false, scopeResolution)
		}
	}

	// No existing user - provision if allowed
	if !provider.AutoProvision {
		return nil, ErrJITProvisioningDisabled
	}

	if err := m.confirmProviderCurrent(ctx, state.TenantID, provider, "iam.federation.process"); err != nil {
		return nil, err
	}

	// JIT user provisioning with the resolved roles.
	user, err := m.provisionUser(ctx, provider, state.TenantID, externalID, email, name, resolution)
	if err != nil {
		return nil, err
	}

	// Create identity link
	identity = &FederatedIdentity{
		ID:            uuid.New().String(),
		UserID:        user.ID,
		TenantID:      state.TenantID,
		ProviderID:    provider.ID,
		ExternalID:    externalID,
		ExternalEmail: email,
		ExternalName:  name,
		Claims:        claims,
		LastLogin:     now,
		Created:       now,
		Updated:       now,
	}

	err = m.createLinkForCurrentProvider(ctx, state.TenantID, provider, "iam.federation.process", identity)
	if err == nil {
		// The link is written: the provisioned user leaves pending and may
		// sign in. A failed transition is rolled back as a refused link is.
		active := LifecycleActive
		activated, actErr := m.identityStore.UpdateUser(ctx, state.TenantID, user.ID, UpdateUserOptions{Lifecycle: &active})
		if actErr == nil {
			user = activated
		} else {
			err = NewIAMError(ErrUserInvalid, "iam.federation.process", "failed to activate the provisioned user", actErr)
		}
	}
	if err != nil {
		// The user was provisioned for this link only; a refused link removes
		// it while no other link names it, so a retry through the current
		// provider can provision it again. A user a concurrent login has
		// linked meanwhile is kept.
		// A link write that failed part-way may have left the link behind,
		// so it goes first.
		if identity.ID != "" {
			rbErr := m.linkStorage.DeleteLink(ctx, identity.ID)
			// coded-sentinel-ok: the CLASS is the intent; the link may never have been written.
			if rbErr != nil && !errors.Is(rbErr, ErrLinkNotFound) && !dberrors.IsNotFound(rbErr) {
				// While the link cannot be removed the user stays, so no
				// link points at a removed user.
				return nil, errors.Join(err, NewIAMError(ErrFederatedIdentityNotFound, "iam.federation.process", "failed to remove the link of a refused link write", rbErr))
			}
		}
		others, lerr := m.linkStorage.GetLinksByUser(ctx, user.ID)
		if lerr != nil {
			return nil, errors.Join(err, NewIAMError(ErrUserInvalid, "iam.federation.process",
				"kept the provisioned user: its links could not be read", lerr))
		}
		for _, other := range others {
			if other != nil && other.TenantID == state.TenantID && other.ID != identity.ID {
				return nil, err
			}
		}
		if rbErr := m.identityStore.DeleteUser(ctx, state.TenantID, user.ID); rbErr != nil {
			return nil, errors.Join(err, NewIAMError(ErrUserInvalid, "iam.federation.process", "failed to remove the user provisioned for a refused link", rbErr))
		}
		return nil, err
	}

	return m.generateTokenResult(ctx, user, identity, true, scopeResolution)
}

// linkByExternal resolves the link of (providerID, externalID) and returns it
// only when the link names that provider and external ID. A link of any other
// pair is treated as no link and reports ErrLinkNotFound, so a lookup can
// never resolve a login or a link request through another provider. A link
// stamped with another incarnation of the provider (another Created time) is
// treated the same, so a link written for a deleted provider never resolves
// under one registered again with its ID; an unstamped link is accepted. A
// link of another tenant than the provider's is no link either.
func (m *DefaultFederationManager) linkByExternal(ctx context.Context, provider *ExternalProvider, externalID string) (*FederatedIdentity, error) {
	link, err := m.linkStorage.GetLinkByExternal(ctx, provider.ID, externalID)
	if err != nil {
		return nil, err
	}
	if link == nil || link.ProviderID != provider.ID || link.ExternalID != externalID || link.TenantID != provider.TenantID {
		return nil, ErrLinkNotFound
	}
	if !link.ProviderCreated.IsZero() && !link.ProviderCreated.Equal(provider.Created) {
		return nil, ErrLinkNotFound
	}
	return link, nil
}

// ProviderChangedError reports that a sign-in or link request was refused
// because its provider was deleted, or deleted and created again under the
// same ID, after the request read it. Cause, when set, is the lookup failure;
// it is not part of the message.
type ProviderChangedError struct {
	ProviderID string
	Cause      error
}

// Error implements the error interface.
func (e *ProviderChangedError) Error() string {
	return "provider " + e.ProviderID + " changed while the request was in progress"
}

// Unwrap returns the underlying cause.
func (e *ProviderChangedError) Unwrap() error { return e.Cause }

// confirmProviderCurrent re-reads provider from tenantID and fails closed
// unless it still exists with the Created time the caller read. Created is
// set once when a provider is registered and kept by updates, so a different
// value means the ID now names another provider.
func (m *DefaultFederationManager) confirmProviderCurrent(ctx context.Context, tenantID string, provider *ExternalProvider, op string) error {
	current, err := m.providerStorage.GetProvider(ctx, tenantID, provider.ID)
	if err != nil {
		return &dberrors.QBError{
			Code: dberrors.ErrConflict,
			Op:   op,
			Err:  &ProviderChangedError{ProviderID: provider.ID, Cause: err},
		}
	}
	if current == nil || current.DeletePending || !current.Created.Equal(provider.Created) {
		return &dberrors.QBError{
			Code: dberrors.ErrConflict,
			Op:   op,
			Err:  &ProviderChangedError{ProviderID: provider.ID},
		}
	}
	return nil
}

// createLinkForCurrentProvider makes the final provider check and writes the
// link as one step against DeleteProvider: both run under providerLinkMu
// held shared, so a delete and re-registration of the provider ID on this
// manager cannot fall between them. The link is stamped with the provider's
// Created time, so a link that another manager's delete and re-registration
// overtook never resolves under the new provider. A refused check returns
// its error unwrapped. A link of the same subject stamped with another
// incarnation of the provider is removed before the write, so it does not
// hold the subject.
func (m *DefaultFederationManager) createLinkForCurrentProvider(ctx context.Context, tenantID string, provider *ExternalProvider, op string, identity *FederatedIdentity) error {
	m.providerLinkMu.RLock()
	defer m.providerLinkMu.RUnlock()
	if err := m.confirmProviderCurrent(ctx, tenantID, provider, op); err != nil {
		return err
	}
	if err := m.removeStaleIncarnationLink(ctx, tenantID, provider, identity.ExternalID, op); err != nil {
		return err
	}
	identity.ProviderCreated = provider.Created
	if err := m.linkStorage.CreateLink(ctx, identity); err != nil {
		return NewIAMError(ErrFederatedIdentityNotFound, op, "failed to create identity link", err)
	}
	// providerLinkMu holds only this node's writers: another node can have
	// replaced the provider since the confirm above. The login completes
	// only while the provider is still the generation the link is stamped
	// with; otherwise the link just written is removed again.
	if err := m.confirmProviderCurrent(ctx, tenantID, provider, op); err != nil {
		// coded-sentinel-ok: the CLASS is the intent; the delete is idempotent.
		if derr := m.linkStorage.DeleteLink(ctx, identity.ID); derr != nil && !errors.Is(derr, ErrLinkNotFound) {
			return errors.Join(err, derr)
		}
		return err
	}
	return nil
}

// removeStaleIncarnationLink removes the link of externalID under provider
// when it is stamped with another incarnation of the provider. Such a link
// can never resolve again (linkByExternal), so it is removed before the
// current link is written instead of holding the subject. A legacy link
// without a stamp is kept, and CreateLink decides. A failed read or removal
// refuses the write. The read and the removal run in the login's tenant, and
// only a link of that tenant, the provider's, is removed: a link of another
// tenant is never touched here.
func (m *DefaultFederationManager) removeStaleIncarnationLink(ctx context.Context, tenantID string, provider *ExternalProvider, externalID, op string) error {
	ctx = tenantctx.WithTenant(ctx, tenantID)
	link, err := m.linkStorage.GetLinkByExternal(ctx, provider.ID, externalID)
	// coded-sentinel-ok: the CLASS is the intent; nothing to remove.
	if errors.Is(err, ErrLinkNotFound) || dberrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return NewIAMError(ErrFederatedIdentityNotFound, op, "failed to read the existing identity link", err)
	}
	if link == nil || link.TenantID != tenantID || link.TenantID != provider.TenantID ||
		link.ProviderID != provider.ID || link.ExternalID != externalID ||
		link.ProviderCreated.IsZero() || link.ProviderCreated.Equal(provider.Created) {
		return nil
	}
	// Only a link of an OLDER generation is stale. A newer one was written
	// by a replacement provider (on another node, after this request read
	// its provider): this request is the stale one and is refused.
	if !link.ProviderCreated.Before(provider.Created) {
		return &dberrors.QBError{
			Code: dberrors.ErrConflict,
			Op:   op,
			Err:  &ProviderChangedError{ProviderID: provider.ID},
		}
	}
	// coded-sentinel-ok: the CLASS is the intent; the delete is idempotent.
	if err := m.linkStorage.DeleteLink(ctx, link.ID); err != nil && !errors.Is(err, ErrLinkNotFound) && !dberrors.IsNotFound(err) {
		return NewIAMError(ErrFederatedIdentityNotFound, op, "failed to remove a link of a deleted provider", err)
	}
	return nil
}

// syncUserRoles reconciles a user's role assignments to exactly the set the IdP
// claims resolved to. Stale federation-assigned roles are revoked and newly
// resolved roles are assigned. When the resolution used static DefaultRoles
// (no claim->role mappings configured), existing roles are left intact and the
// defaults are additively ensured, preserving locally-granted roles.
func (m *DefaultFederationManager) syncUserRoles(ctx context.Context, tenantID string, userID uint64, resolution *RoleResolution) error {
	if resolution == nil {
		return nil
	}

	if resolution.UsedDefaults {
		// Additive: ensure default roles are present without revoking others.
		for _, roleID := range resolution.RoleIDs {
			if err := m.identityStore.AssignRole(ctx, tenantID, userID, roleID); err != nil {
				return NewIAMError(ErrUserInvalid, "iam.federation.sync_roles",
					"failed to assign default role", err)
			}
		}
		return nil
	}

	// Claim-mapped: the IdP is authoritative. Reconcile to exactly RoleIDs.
	want := make(map[string]struct{}, len(resolution.RoleIDs))
	for _, r := range resolution.RoleIDs {
		want[r] = struct{}{}
	}

	current, err := m.identityStore.GetUserRoles(ctx, tenantID, userID)
	if err != nil {
		return NewIAMError(ErrUserInvalid, "iam.federation.sync_roles",
			"failed to read current roles", err)
	}
	have := make(map[string]struct{}, len(current))
	for _, role := range current {
		have[role.ID] = struct{}{}
		if _, keep := want[role.ID]; !keep {
			if err := m.identityStore.RevokeRole(ctx, tenantID, userID, role.ID); err != nil {
				return NewIAMError(ErrUserInvalid, "iam.federation.sync_roles",
					"failed to revoke stale role", err)
			}
		}
	}
	for roleID := range want {
		if _, ok := have[roleID]; ok {
			continue
		}
		if err := m.identityStore.AssignRole(ctx, tenantID, userID, roleID); err != nil {
			return NewIAMError(ErrUserInvalid, "iam.federation.sync_roles",
				"failed to assign mapped role", err)
		}
	}
	return nil
}

// provisionUser creates a new user from external identity claims and assigns the
// roles resolved from the IdP claim mappings (or DefaultRoles fallback).
func (m *DefaultFederationManager) provisionUser(ctx context.Context, provider *ExternalProvider, tenantID, externalID, email, name string, resolution *RoleResolution) (*User, error) {
	// Generate username from email or external ID
	username := email
	if username == "" {
		username = externalID
	}
	// Sanitize username
	username = strings.ReplaceAll(username, "@", "_")
	username = strings.ReplaceAll(username, ".", "_")
	if len(username) > 64 {
		username = username[:64]
	}

	// Prepare create options.
	//
	// The user is created pending and made active only once its own link
	// is written (processAuthentication). Until then no other login may
	// link it by email (the link target guard refuses an account that is
	// not active), so a refused link write can remove the user without
	// removing it from under a link another login wrote.
	enabled := true
	opts := CreateUserOptions{
		Email:     email,
		Username:  username,
		Name:      name,
		Enabled:   &enabled,
		Lifecycle: LifecyclePending,
	}

	// Create user
	user, err := m.identityStore.CreateUser(ctx, tenantID, opts)
	if err != nil {
		return nil, NewIAMError(ErrUserInvalid, "iam.federation.provision",
			"failed to create user", err)
	}

	// Assign the resolved roles. Failure here is fatal: a provisioned user with
	// the wrong roles is a privilege-boundary violation, so we fail closed.
	if err := m.syncUserRoles(ctx, tenantID, user.ID, resolution); err != nil {
		return nil, err
	}

	return user, nil
}

// generateTokenResult generates a FederationResult with QuicBaaS tokens. The
// resolved platform scopes (from the IdP claim->scope mappings or DefaultScopes)
// are unioned with the base OIDC scopes and carried onto the issued access token
// so the `scp` catalog reflects the tenant's claim mappings.
func (m *DefaultFederationManager) generateTokenResult(ctx context.Context, user *User, identity *FederatedIdentity, provisioned bool, scopeResolution *ScopeResolution) (*FederationResult, error) {
	scopes := federationTokenScopes(scopeResolution)

	// Generate QuicBaaS tokens using OIDC provider if available
	if m.oidcProvider != nil {
		tokenResp, err := m.oidcProvider.generateTokenResponse(ctx, user, "", scopes, "", "", nil)
		if err != nil {
			return nil, NewIAMError(ErrOIDCTokenExchangeFailed, "iam.federation.tokens",
				"failed to generate tokens", err)
		}

		return &FederationResult{
			User:              user,
			FederatedIdentity: identity,
			AccessToken:       tokenResp.AccessToken,
			RefreshToken:      tokenResp.RefreshToken,
			ExpiresIn:         tokenResp.ExpiresIn,
			Provisioned:       provisioned,
			ScopesGranted:     scopes,
		}, nil
	}

	// Return result without tokens if no OIDC provider
	return &FederationResult{
		User:              user,
		FederatedIdentity: identity,
		Provisioned:       provisioned,
		ScopesGranted:     scopes,
	}, nil
}

// federationBaseScopes are the OIDC scopes always present on a federated login's
// issued token. Resolved platform scopes are unioned on top of these.
var federationBaseScopes = []string{"openid", "profile", "email"}

// federationTokenScopes unions the base OIDC scopes with the resolved platform
// scopes, de-duplicated and order-stable (base scopes first). A nil resolution
// yields just the base scopes.
func federationTokenScopes(resolution *ScopeResolution) []string {
	seen := make(map[string]struct{}, len(federationBaseScopes))
	out := make([]string, 0, len(federationBaseScopes))
	add := func(scope string) {
		if scope == "" {
			return
		}
		if _, ok := seen[scope]; ok {
			return
		}
		seen[scope] = struct{}{}
		out = append(out, scope)
	}
	for _, s := range federationBaseScopes {
		add(s)
	}
	if resolution != nil {
		for _, s := range resolution.Scopes {
			add(s)
		}
	}
	return out
}

// extractClaim extracts a claim value using the mapping or default key.
func (m *DefaultFederationManager) extractClaim(claims map[string]interface{}, mappedKey, defaultKey string) string {
	key := mappedKey
	if key == "" {
		key = defaultKey
	}

	if val, ok := claims[key]; ok {
		switch v := val.(type) {
		case string:
			return v
		case float64:
			return fmt.Sprintf("%.0f", v)
		default:
			return fmt.Sprintf("%v", v)
		}
	}

	return ""
}

// invalidateClientCache removes a provider from the OAuth client cache and the
// ID-token validator cache so config changes (issuer/JWKS/clientID) take effect.
func (m *DefaultFederationManager) invalidateClientCache(tenantID, providerID string) {
	prefix := providerCachePrefix(tenantID, providerID)
	m.clientCacheMu.Lock()
	for k := range m.clientCache {
		if strings.HasPrefix(k, prefix) {
			delete(m.clientCache, k)
		}
	}
	m.clientCacheMu.Unlock()

	m.idTokenValidatorsMu.Lock()
	for k := range m.idTokenValidators {
		if strings.HasPrefix(k, prefix) {
			delete(m.idTokenValidators, k)
		}
	}
	m.idTokenValidatorsMu.Unlock()
}

// providerCachePrefix is the prefix every cache key of providerID in
// tenantID starts with, and that no key of another tenant or provider
// starts with.
func providerCachePrefix(tenantID, providerID string) string {
	return strconv.Itoa(len(tenantID)) + ":" + tenantID + "/" +
		strconv.Itoa(len(providerID)) + ":" + providerID + "/"
}

// providerCacheKey binds a cache entry to the provider's tenant, ID,
// incarnation (its creation time) and the configuration the entry is built
// from, so another tenant's provider of the same ID, a replaced provider or
// a changed configuration never reuses it.
func providerCacheKey(p *ExternalProvider) string {
	h := sha256.New()
	for _, f := range append([]string{
		p.IssuerURL, p.ClientID, p.ClientSecret, p.AuthURL, p.TokenURL, p.UserInfoURL, p.JWKSURL,
		strconv.Itoa(len(p.Scopes)),
	}, p.Scopes...) {
		h.Write([]byte(strconv.Itoa(len(f)) + ":" + f))
	}
	return providerCachePrefix(p.TenantID, p.ID) +
		strconv.FormatInt(p.Created.UnixNano(), 10) + ":" + hex.EncodeToString(h.Sum(nil))
}

// generateSecureNonce generates a cryptographically secure nonce.
func generateSecureNonce(length int) (string, error) {
	b := make([]byte, length)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// logProviderEvent logs an audit event for provider operations.
func (m *DefaultFederationManager) logProviderEvent(ctx context.Context, provider *ExternalProvider, action string, success bool, details map[string]interface{}) {
	if m.auditLogger == nil {
		return
	}

	outcome := AuditOutcomeSuccess
	if !success {
		outcome = AuditOutcomeFailure
	}

	event := &AuditEvent{
		TenantID:  provider.TenantID,
		EventType: AuditEventAppEvent,
		Category:  AuditCategoryAdministration,
		Actor:     callerAuditActor(ctx),
		Resource: &AuditResource{
			Type: "federation_provider",
			ID:   provider.ID,
			Name: provider.Name,
		},
		Action:  action,
		Outcome: outcome,
		Details: details,
	}

	_ = m.auditLogger.Log(ctx, event)
}

// callerAuditActor names the authenticated caller bound in ctx by the
// transport, or returns nil when ctx carries no authenticated subject. The
// user ID is the caller's account ID when the transport resolved one, else
// the subject ID it authenticated.
func callerAuditActor(ctx context.Context) *AuditActor {
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated {
		return nil
	}
	userID := subject.ID
	if subject.UserID != 0 {
		userID = strconv.FormatUint(subject.UserID, 10)
	}
	return &AuditActor{UserID: userID, Username: subject.Username}
}

// logAuthEvent logs an audit event for federation authentication.
func (m *DefaultFederationManager) logAuthEvent(ctx context.Context, tenantID string, user *User, provider *ExternalProvider, action string, success bool, details map[string]interface{}) {
	if m.auditLogger == nil {
		return
	}

	outcome := AuditOutcomeSuccess
	if !success {
		outcome = AuditOutcomeFailure
	}

	var actor *AuditActor
	if user != nil {
		actor = &AuditActor{
			UserID:   strconv.FormatUint(user.ID, 10),
			Username: user.Username,
			Email:    user.Email,
		}
	}

	if details == nil {
		details = make(map[string]interface{})
	}
	if provider != nil {
		details["provider_id"] = provider.ID
		details["provider_name"] = provider.Name
		details["provider_type"] = provider.Type
	}

	event := &AuditEvent{
		TenantID:  tenantID,
		EventType: AuditEventAuthentication,
		Category:  AuditCategoryAuthentication,
		Actor:     actor,
		Action:    "federation_" + action,
		Outcome:   outcome,
		Details:   details,
	}

	_ = m.auditLogger.Log(ctx, event)
}

// logLinkEvent logs an audit event for account linking operations.
func (m *DefaultFederationManager) logLinkEvent(ctx context.Context, tenantID string, user *User, provider *ExternalProvider, action string, success bool, details map[string]interface{}) {
	if m.auditLogger == nil {
		return
	}

	outcome := AuditOutcomeSuccess
	if !success {
		outcome = AuditOutcomeFailure
	}

	var actor *AuditActor
	if user != nil {
		actor = &AuditActor{
			UserID:   strconv.FormatUint(user.ID, 10),
			Username: user.Username,
			Email:    user.Email,
		}
	}

	if details == nil {
		details = make(map[string]interface{})
	}
	if provider != nil {
		details["provider_id"] = provider.ID
		details["provider_name"] = provider.Name
	}

	event := &AuditEvent{
		TenantID:  tenantID,
		EventType: AuditEventUserManagement,
		Category:  AuditCategorySecurity,
		Actor:     actor,
		Action:    "federation_" + action,
		Outcome:   outcome,
		Details:   details,
	}

	_ = m.auditLogger.Log(ctx, event)
}

// Ensure DefaultFederationManager implements FederationManager.
var _ FederationManager = (*DefaultFederationManager)(nil)
