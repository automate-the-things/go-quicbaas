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

package server

import (
	"context"
	"crypto"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	ggrpc "google.golang.org/grpc"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/fips"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/qrdbadapter"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

type iamComponents struct {
	tenantManager     iam.TenantManager
	identityStore     *iam.IdentityStore
	policyEngine      *iam.PolicyEngine
	appManager        *iam.AppManager
	appStorage        iam.AppStorage
	oidcProvider      *iam.OIDCProvider
	federationManager iam.FederationManager
	mfaManager        *iam.DefaultMFAManager
	webauthnManager   *iam.XKMSWebAuthnManager
	auditLogger       iam.AuditLogger
	adminManager      *iam.AdminManager
	gdprManager       *iam.GDPRManager
	sessionStorage    iam.SessionStorage
	sessionManager    iam.SessionManager
	inviteStore       iam.InviteStore
	pivActivator      *iam.PIVActivator
	provisioner       *tenantProvisioner

	// certLoginFactors enrolls the mtls auth factor that makes an admin
	// certificate binding resolvable by the unified login ceremony. Without it
	// a bound certificate authenticates the TLS handshake but fails
	// FinishLogin with "factor not found".
	certLoginFactors *iam.CertLoginFactorEnroller

	// firstBootClaims is the store arbitrating which node runs first boot
	// (first_boot_claim.go). It is nil when the IAM store cannot do guarded
	// writes, and first boot then refuses.
	firstBootClaims firstBootClaimStore
}

// Compile-time check that iamComponents implements service.IAMComponents.
var _ service.IAMComponents = (*iamComponents)(nil)

// GetTenantManager returns the tenant manager.
func (c *iamComponents) GetTenantManager() iam.TenantManager {
	return c.tenantManager
}

// GetIdentityStore returns the identity store.
func (c *iamComponents) GetIdentityStore() *iam.IdentityStore {
	return c.identityStore
}

// GetPolicyEngine returns the policy engine.
func (c *iamComponents) GetPolicyEngine() *iam.PolicyEngine {
	return c.policyEngine
}

// GetAppManager returns the app manager.
func (c *iamComponents) GetAppManager() *iam.AppManager {
	return c.appManager
}

// GetAppStorage returns the underlying OAuth2 application storage backend.
// Used by mTLS authenticators (self_signed_tls_client_auth, tls_client_auth)
// that require direct storage access outside the AppManager abstraction.
func (c *iamComponents) GetAppStorage() iam.AppStorage {
	return c.appStorage
}

// GetOIDCProvider returns the OIDC provider.
func (c *iamComponents) GetOIDCProvider() *iam.OIDCProvider {
	return c.oidcProvider
}

// GetFederationManager returns the federation manager for external identity providers.
func (c *iamComponents) GetFederationManager() iam.FederationManager {
	return c.federationManager
}

// OperatorSSORegistrar returns the registrar used to configure operator (system
// tenant) external IdPs. Operator SSO is an ADDITIVE login path: operators MAY
// log into quicbaas via an OIDC provider registered for the system tenant, but
// the local-factor (mTLS/WebAuthn/PIV) admin login remains the always-available
// bootstrap + break-glass path and never routes through this registrar.
//
// The registrar enforces the bootstrap-ordering invariant: a system-tenant IdP
// can only be configured once the bootstrap admin exists (no admin -> can't
// configure Okta). It returns an error when federation is unavailable or the
// admin manager is absent.
func (c *iamComponents) OperatorSSORegistrar() (*iam.OperatorSSORegistrar, error) {
	if c.federationManager == nil {
		return nil, &IAMComponentInitError{Component: "operator SSO registrar (federation unavailable)"}
	}
	if c.adminManager == nil {
		return nil, &IAMComponentInitError{Component: "operator SSO registrar (admin manager unavailable)"}
	}
	return iam.NewOperatorSSORegistrar(c.federationManager, c.adminManager)
}

// GetMFAManager returns the MFA manager.
func (c *iamComponents) GetMFAManager() service.MFAManager {
	return c.mfaManager
}

// GetWebAuthnManager returns the WebAuthn manager. The XKMSWebAuthnManager
// type implements service.WebAuthnManager directly; no separate adapter is
// needed since the multi-tenant xkms factory keeps the protocol-vs-map
// conversion contained inside the manager itself.
func (c *iamComponents) GetWebAuthnManager() service.WebAuthnManager {
	if c.webauthnManager == nil {
		return nil
	}
	return c.webauthnManager
}

// GetAuditLogger returns the audit logger.
func (c *iamComponents) GetAuditLogger() iam.AuditLogger {
	return c.auditLogger
}

// GetAdminManager returns the admin manager for delegated administration.
func (c *iamComponents) GetAdminManager() *iam.AdminManager {
	return c.adminManager
}

// GetGDPRManager returns the GDPR compliance manager.
func (c *iamComponents) GetGDPRManager() *iam.GDPRManager {
	return c.gdprManager
}

// GetSessionStorage returns the session storage.
func (c *iamComponents) GetSessionStorage() iam.SessionStorage {
	return c.sessionStorage
}

// GetSessionManager returns the session manager.
func (c *iamComponents) GetSessionManager() iam.SessionManager {
	return c.sessionManager
}

// GetInviteStore returns the invite token store.
func (c *iamComponents) GetInviteStore() iam.InviteStore {
	return c.inviteStore
}

// GetPIVActivator returns the PIV invite-activation service, or nil when PIV
// activation is not configured on this server (iam.piv_login disabled or no
// CA file).
func (c *iamComponents) GetPIVActivator() *iam.PIVActivator {
	return c.pivActivator
}

// GetTenantProvisioner returns the control-plane tenant provisioner.
func (c *iamComponents) GetTenantProvisioner() service.TenantProvisioner {
	// Return a true nil, not a nil *tenantProvisioner inside the interface.
	if c.provisioner == nil {
		return nil
	}
	return c.provisioner
}

// initializeIAMComponents creates and initializes all IAM components.
// Returns nil if the qrdb client is not available (e.g., in standalone/embedded
// mode without storage initialization).
// serverPermissionResolver adapts the Server's late-bound qrdb node client to
// the iam.PermissionResolver seam consumed by the OIDC token service. The qrdb
// node client is constructed later in the server lifecycle than the OIDC
// provider, so the RBAC client is resolved per token-issue (a nil node client
// yields a nil RBAC client, and the token service then falls back to the OIDC
// scope). This mirrors the per-request RBAC resolver the REST/gRPC/QUIC/MCP
// authz gates use (GetQRDBNodeClient().RBAC()).
type serverPermissionResolver struct {
	server *Server
}

// RBACClient returns the qrdb RBAC client, or nil when the node client is not
// yet available.
func (r *serverPermissionResolver) RBACClient() qrdbtransport.RBACClient {
	node := r.server.GetQRDBNodeClient()
	if node == nil {
		return nil
	}
	return node.RBAC()
}

// newIAMBackendStorage builds the persistent IAM storage the server runs on.
//
// It exists as a named seam rather than an inline call so the wiring can be
// regression-tested: the logger argument is the only thing making a pre-KDF
// client secret announce itself, and dropping it changes no behaviour any
// functional test observes. ValidateClientSecret still refuses the record and
// the refusal is still collapsed into an opaque invalid_client before it
// reaches the caller — the ONLY difference is that the operator loses the one
// signal naming rotation as the remedy, exactly when they need it during an
// upgrade over legacy records (#118 F6, #166).
//
// Pinned by TestNewIAMBackendStorage_WarnsOnPreKDFSecret.
func newIAMBackendStorage(kv interfaces.KVStore, log iamStorageLogger) *iam.BackendStorage {
	return iam.NewBackendStorage(kv, iam.WithStorageLogger(log))
}

// iamStorageLogger is the logging surface IAM storage actually needs -- one
// leveled formatter, mirroring iam.WithStorageLogger's own parameter. Naming
// it here rather than taking *logger.Logger keeps the seam honest about its
// requirement and lets a test supply a capturing logger.
type iamStorageLogger interface {
	Warnf(format string, args ...interface{})
}

func (s *Server) initializeIAMComponents() (service.IAMComponents, error) {
	// Check if qrdb client is available before attempting IAM init.
	// In standalone/embedded mode, the qrdb client may not be initialized
	// if storage was skipped (BaaS client mode).
	if s.qrdbClient == nil {
		s.logger.Info("Skipping IAM initialization: qrdb client not available")
		return nil, nil
	}

	s.logger.Info("Initializing IAM components...")

	// Build the IAM KVStore. When the qrdb node exposes a per-tenant
	// StoreResolver (seal enabled with a barrier registry), every IAM
	// operation is routed to the store backing the context tenant: a
	// barrier-isolated tenant's IAM data (policies, apps, users, groups,
	// roles, sessions, tokens, invites, admin assignments) lands in that
	// tenant's own TenantBarrier-backed store (own DEK + namespace), while a
	// prefix / system / legacy tenant uses the shared store. A sealed barrier
	// tenant fails closed (tenant.ErrTenantSealed) with no shared fallback.
	// When no resolver is available (seal disabled) the store is the shared
	// platform shard, preserving prior single-store behaviour.
	//
	// Routing is done at the KVStore seam so the IAM BackendStorage (and the
	// Admin / Impersonation / Invite Backend stores) need no interface change:
	// they each see one interfaces.KVStore. The platform shard is the
	// canonical IAM shard per the architecture docs (qbshards.PlatformShardID).
	iamKV := s.tenantRoutedKVStore()

	// Create the persistent IAM storage. The store satisfies TenantStorage,
	// UserStorage, GroupStorage, RoleStorage, PolicyStorage, AppStorage, and
	// TokenStorage so every IAM mutation survives daemon restarts.
	// The logger is wired so a pre-KDF client secret announces itself: the
	// refusal is collapsed into an opaque invalid_client before it reaches the
	// caller, so without this an upgrade over legacy records would look like a
	// broken token endpoint rather than a rotation the operator has to perform.
	backendStorage := newIAMBackendStorage(iamKV, s.logger)

	// Create tenant manager backed by the persistent IAM storage
	tenantManager := iam.NewDefaultTenantManager(backendStorage)

	// Wire the qrdb engine's TenantServicer so CreateTenant/DeleteTenant
	// initialise barrier, DEK, and quotas on the engine side BEFORE BaaS
	// metadata is written. This is the correctness gap identified in Phase D.5:
	// without this wiring, per-tenant barrier init and DEK lifecycle never fire.
	if node := s.getQRDBNode(); node != nil {
		if svcs := node.Services(); svcs != nil && svcs.Tenant != nil {
			tenantManager.SetQRDBTenantProvisioner(newQRDBTenantProvisionerAdapter(svcs.Tenant))
			s.logger.Info("qrdb TenantServicer wired into IAM tenant lifecycle (barrier+DEK+quota)")
		}
	}

	// Route role persistence to qrdb's canonical RoleServicer (via the SDK
	// RoleClient on the platform shard) so the broker and the qrdb policy
	// decision point share ONE role ID space: a role the broker creates is the
	// same object the PDP resolves to permissions, and a token's role names are
	// recognized by the PDP. The broker-supplied string role ID is passed
	// straight through to qrdb (the deterministic-ID seam), so a later
	// Get/Update/Delete by that SAME id resolves the same record. Group
	// persistence is NOT routed here — qrdb has no Group type — so it stays on
	// the BackendStorage. This mirrors the KVStore-seam tenant routing: the
	// IdentityStore needs no interface change, it just sees a different
	// RoleStorage.
	roleStorage := iam.NewQRDBRoleStorage(newPlatformRoleClientResolver(s.qrdbClient))

	// Route user persistence to qrdb's canonical UserServicer (via the embedded
	// node) so the broker and the qrdb policy decision point share ONE user
	// record: the user the broker creates is the same object login and the PDP
	// resolve against. qrdb owns the user CORE (Username, RoleIDs, Attributes,
	// CertBindings) while a broker side-record holds the broker-only fields
	// (Email/State/MFA/Invite) keyed by the qrdb uint64 id; the string-UUID <->
	// uint64 correlation is the IDMap. This mirrors the role-storage swap: the
	// IdentityStore needs no interface change, it just sees a different
	// UserStorage.
	//
	// There is NO local-store fallback. BackendStorage no longer persists users
	// (phase C1-F), and both standalone and clustered modes always set
	// s.qrdbNode. A nil node here means a qrdb client was wired without a node —
	// an inconsistent state in which there is no place to store users — so IAM
	// fails closed rather than silently routing to an empty store. (The
	// client-less path returned (nil, nil) earlier, before this point.)
	if s.getQRDBNode() == nil {
		return nil, &QRDBUserStorageRequiredError{}
	}
	qrdbUserStorage := qrdbadapter.NewQRDBUserStorage(newPlatformUserServicerResolver(s))
	var userStorage iam.UserStorage = qrdbUserStorage

	// Wire the routed user store into the tenant manager (built above, before
	// userStorage existed) so DeleteTenant deprovisions the tenant's users
	// through the qrdb-backed store — purging the qrdb records the legacy
	// BackendStorage cascade misses.
	tenantManager.SetUserStorage(userStorage)

	// Create identity store with storage backends
	identityStore := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: userStorage,
		RoleStorage: roleStorage,
		Tenants:     tenantManager,
		Logger:      slog.Default(),
	})

	// Seed every new tenant's built-in roles through the SAME adapter
	// qrdbfirstboot.Initialize seeds the system tenant's roles through, so a
	// tenant created at runtime carries the identical role set — same names,
	// same deterministic IDs, same live permission projection. Without this a
	// fresh tenant has zero roles and cannot hold a user at all (#269).
	tenantManager.SetRoleSeeder(qrdbadapter.WrapRole(identityStore))

	// Copy the system prompt set into every new tenant after its roles, so a
	// tenant's prompts are its own versioned records from the start
	// (go-quicbaas#804). No node, no store: jobs resolve to the build.
	if err := s.ensurePromptStore(); err != nil {
		return nil, &PromptReconcileError{TenantID: "", Cause: err}
	}
	if s.promptSeeder != nil {
		tenantManager.SetPromptSeeder(s.promptSeeder)
	}
	// Tell the server's created-hooks after every new tenant (its defaults).
	tenantManager.AddCreatedObserver(&s.tenantCreatedHooks)

	// Create policy cache and engine
	policyCache := iam.NewPolicyCache(&iam.CacheConfig{
		TTL:               5 * time.Minute,
		MaxSize:           10000,
		BloomFilterSize:   1000000,
		BloomFilterHashes: 7,
	})
	// RBACAuthorizer wires PEPService/PolicyEngine.Evaluate onto the single
	// qrdb decision point (P6.1 end-state of the unified login-plane plan):
	// qrdb's own RBAC authorizer, decorated with a live-reloaded ABAC policy
	// set, is the WHOLE decision — the SAME store-resolved role grants and
	// ABAC overlay every other qrdb-fronted authz gate consults
	// (GetQRDBNodeClient().RBAC()). ABACSync/Simulator keep that live
	// decorator synchronized with the policy store on every CRUD mutation
	// and back SimulatePolicy's isolated draft-policy dry run, respectively.
	policyEngine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:        backendStorage,
		Cache:          policyCache,
		RBACAuthorizer: newQRDBPEPRBACAuthorizer(s),
		ABACSync:       newQRDBABACSync(s, tenantManager, backendStorage),
		Simulator:      newQRDBPolicySimulator(),
		Quota:          tenantManager,
	})
	// Initial ABAC load: post-unseal, now that the IAM policy store is
	// readable and the qrdb node is already live (initializeIAMComponents
	// runs after node construction, see lifecycle.go), push every
	// previously stored policy into the node's live ABAC decorator before
	// the first request is evaluated.
	if syncErr := policyEngine.SyncABAC(context.Background()); syncErr != nil {
		s.logger.WithError(syncErr).Warn("Initial ABAC policy sync failed; live enforcement may not reflect previously stored policies")
	}

	// A tenant sealed now stands in the live set as a deny; reload when its
	// barrier opens so its stored policies take over.
	s.resyncABACOnTenantUnseal(policyEngine.SyncABAC)

	// Create the audit logger backed by the embedded qrdb node's audit chain
	// (node_audit_logger.go) — the ONE audit plane every subsystem emits
	// onto (P5.2 of the login-plane plan): a durable, tamper-evident
	// HMAC-chained file log (or a queryable in-memory ring in embedded/test
	// contexts with no persistent audit path), never a per-tenant KV store
	// or an in-memory fallback that loses records on restart. The sink is
	// idempotently constructed here in case IAM init runs before the qrdb
	// node wiring populates it (unifiedModuleServerOptions,
	// qrdb_node.go) — both paths share the exact same sink instance.
	auditLogger := iam.NewNodeAuditLogger(s.ensureQRDBAuditSink())

	// Create app manager
	// The grantor gate on application updates reads the caller's qrdb
	// effective permissions through the same late-bound resolver token
	// issuance uses.
	appManager := iam.NewAppManager(backendStorage, tenantManager, iam.WithGrantorPermissions(&serverPermissionResolver{server: s}), iam.WithGrantorUsers(identityStore), iam.WithAppAuditLogger(auditLogger))

	// Create session storage (WebAuthn sessions) and extended session manager.
	// Both route through the per-tenant KVStore so a barrier-isolated tenant's
	// sessions are stored in its own barrier; the tenant manager enables
	// per-tenant expiry sweeps without a global cross-tenant scan.
	sessionStorage := iam.NewBackendSessionStorage(iamKV, tenantManager)
	sessionExtStorage := iam.NewBackendSessionExtStorage(iamKV, tenantManager)
	sessionManager, err := iam.NewSessionManager(
		iam.WithSessionStorage(sessionExtStorage),
	)
	if err != nil {
		return nil, &IAMComponentInitError{Component: "session manager", Cause: err}
	}

	// Create the OIDC provider with an xkms/KMS/HSM-backed ES256 signing key.
	// The key manager performs get-or-create against the replicated,
	// barrier-encrypted qrdb store (oidcSigningStoreType), so every node signs
	// and verifies platform tokens with one key and one kid; it derives a stable kid from the
	// key's public SPKI, and supports rotation with a JWKS overlap window.
	// If xkms is unavailable or the key cannot be built we log a warning and
	// leave the OIDC provider nil (graceful degradation) rather than panic.
	var oidcProvider *iam.OIDCProvider
	var signingKeyManager *iam.SigningKeyManager
	storeType, err := s.oidcSigningStoreType()
	if err == nil {
		signingKeyManager, err = newOIDCSigningKeyManager(storeType)
	}
	if err != nil {
		s.logger.WithError(err).Warn("Failed to initialize xkms-backed OIDC signing key, OIDC provider will be unavailable")
	} else {
		issuerURL := s.getIssuerURL()
		// Per-tenant signing-key resolver: dedicated tenants are signed with
		// their own ES256 key (own kid) under the same single broker issuer;
		// every other tenant uses the global key. The aggregated JWKS publishes
		// every active kid. Cache rebuilds when a tenant's settings change.
		tenantSigningKeys, tkErr := iam.NewTenantSigningKeyResolver(
			signingKeyManager, iam.NewTenantManagerOIDCSettings(tenantManager))
		if tkErr != nil {
			s.logger.WithError(tkErr).Warn("iam.oidc: per-tenant signing-key resolver unavailable; using global key only")
		} else {
			tenantManager.AddSettingsObserver(tenantSigningKeys)
		}
		if storeType == oidcSigningBackendName {
			// The hosted xkms rotate route rotates the replicated OIDC
			// signing keys through their managers, under the rotation lease.
			dbxkms.RegisterRotationDelegate(oidcSigningBackendName,
				oidcRotationDelegate(signingKeyManager, tenantSigningKeys))
		}
		oidcProvider, err = iam.NewOIDCProvider(
			&iam.OIDCConfig{
				Issuer:            issuerURL,
				SigningAlgorithm:  iam.SigningAlgorithmES256,
				SigningKeyManager: signingKeyManager,
				TenantSigningKeys: tenantSigningKeys,
				// Phase 6: the platform access token is short-lived (5-15 min
				// window). TTLs are config-wired via AuthConfig and default to
				// 15m access / 7d refresh / 1h id / 10m auth-code when unset;
				// the access TTL is bound-checked by the config validator.
				AccessTokenTTL:  s.config.Auth.OIDCAccessTokenTTL(),
				RefreshTokenTTL: s.config.Auth.OIDCRefreshTokenTTL(),
				IDTokenTTL:      s.config.Auth.OIDCIDTokenTTL(),
				AuthCodeTTL:     s.config.Auth.OIDCAuthCodeTTL(),
				PKCERequired:    true,
				AllowedMethods:  []string{"S256"},
			},
			iam.OIDCDependencies{
				IdentityStore: identityStore,
				AppStorage:    backendStorage,
				TokenStorage:  backendStorage,
				// Late-bind the qrdb RBAC client so the scp claim carries the
				// subject's qrdb-resolved effective permissions (colon
				// "resource:action") rather than the OAuth-requested scope. The
				// node client is constructed later in lifecycle, so the resolver
				// is consulted per token-issue via GetQRDBNodeClient().RBAC().
				PermissionResolver: &serverPermissionResolver{server: s},
			},
		)
		if err != nil {
			s.logger.WithError(err).Warn("Failed to create OIDC provider, OIDC features will be unavailable")
			oidcProvider = nil
		}
	}

	// Create MFA manager with in-memory storage
	mfaStorage := iam.NewBackendMFAStorage(iamKV, tenantManager)
	mfaManager, err := iam.NewMFAManager(
		iam.WithMFAStorage(mfaStorage),
		// Route to the qrdb-backed user store (not backendStorage): users live in
		// qrdb, so MFA enrollment must consult the same store login resolves
		// against. Wiring backendStorage here would consult an empty store.
		iam.WithUserStorage(userStorage),
	)
	if err != nil {
		return nil, &IAMComponentInitError{Component: "MFA manager", Cause: err}
	}

	// Build the multi-tenant xkms-backed WebAuthn manager. The qrdb client
	// is required — when unavailable the manager stays nil and the WebAuthn
	// surface returns 503-equivalents (handled at the REST layer).
	var webauthnMgr *iam.XKMSWebAuthnManager
	if s.qrdbClient != nil {
		platformQRDB, qrdbErr := s.qrdbClient.ForShard(qbshards.PlatformShardID)
		if qrdbErr != nil {
			s.logger.WithError(qrdbErr).Warn("iam.webauthn: qrdb client unavailable; WebAuthn surface disabled")
		} else {
			// Derive the WebAuthn relying-party defaults from the canonical
			// issuer URL so the RP ID, RP origin (with port), OIDC issuer, and
			// activation banner all agree. Fail closed at startup when the
			// issuer host is an IP literal (no valid RP ID) and the operator
			// has not supplied an explicit rp_id.
			issuerRPID, issuerRPOrigin, derErr := webauthnDefaultsFromIssuer(s.getIssuerURL())
			if derErr != nil && s.config.IAM.WebAuthn.RPID == "" && len(s.config.IAM.WebAuthn.RPOrigins) == 0 {
				return nil, &IAMComponentInitError{Component: "WebAuthn relying-party defaults", Cause: derErr}
			}
			// Resolve operator config against those defaults and validate the
			// RESULT. Fail closed on the same terms as the derivation error
			// above: a relying party missing an RP ID or an origin accepts no
			// ceremony, and a node that boots with one presents a WebAuthn
			// surface that silently rejects every registration.
			// The relying party never creates an account: self-service
			// registration creates it in the broker and the ceremony only
			// binds a credential (ruling 189, #482).
			resolvedWebAuthn, resolveErr := webauthnFactoryConfigFromOperator(
				s.config.IAM.WebAuthn, issuerRPID, issuerRPOrigin)
			if resolveErr != nil {
				return nil, &IAMComponentInitError{Component: "WebAuthn relying-party configuration", Cause: resolveErr}
			}
			// Resolve the enrollment assurance policy and the AAGUID gate
			// BEFORE constructing the factory: both are applied inside the
			// per-tenant credential store, so a factory built without them
			// would serve ceremonies under the zero-value (strictest) policy
			// and refuse everything rather than enforce what the operator
			// configured. An unparseable assurance value is fatal — a typo
			// must not silently select a policy.
			assurance, assuranceErr := iam.ParseWebAuthnAssurance(s.config.IAM.WebAuthn.Assurance)
			if assuranceErr != nil {
				return nil, &IAMComponentInitError{Component: "WebAuthn enrollment assurance", Cause: assuranceErr}
			}
			// A failure to BUILD the allowlist is fatal too. It used to be
			// logged as "enforcement disabled", which turned an unreadable
			// allowlist file into a deployment that accepted every
			// authenticator — the operator's strictest setting failing open.
			aaguidAllowlist, aaguidErr := buildAAGUIDAllowlist(s.config.IAM.AAGUID)
			if aaguidErr != nil {
				return nil, &IAMComponentInitError{Component: "FIDO2 AAGUID allowlist", Cause: aaguidErr}
			}
			// The manufacturer attestation roots. An empty path is legal and
			// yields no trust store, which REFUSES hardware enrollment at
			// ceremony time with a message naming the setting — a configured
			// path that cannot be read or parsed is fatal, for the same reason
			// an unreadable allowlist is: an operator who configured trust
			// anchors and got a node that verifies nothing is the failure.
			attestationRoots, rootsErr := iam.NewWebAuthnAttestationRootsFromFile(
				s.config.IAM.WebAuthn.AttestationRootsFile)
			if rootsErr != nil {
				return nil, &IAMComponentInitError{Component: "WebAuthn attestation roots", Cause: rootsErr}
			}
			s.logger.Infof("iam.webauthn: enrollment assurance=%s, aaguid policy=%s (entries=%d), attestation roots=%d",
				assurance, aaguidAllowlist.Policy(), aaguidAllowlist.Len(), attestationRoots.Count())
			if !attestationRoots.Configured() && !assurance.AllowsSoftwareAdministrators() {
				s.logger.Warn("iam.webauthn: no attestation roots are configured " +
					"(iam.webauthn.attestation_roots_file), so no authenticator can prove it is hardware " +
					"and administrative enrollment will be refused. Configure the vendor attestation roots " +
					"this deployment trusts.")
			}
			if assurance.AllowsSoftwareAdministrators() {
				// Announced at WARN, unconditionally, on every boot. A
				// deployment running this policy has chosen to let a software
				// authenticator become an administrator credential; that choice
				// must be visible in the log of the node it applies to, not
				// only in the configuration file somebody wrote once.
				s.logger.Warn("iam.webauthn: SECURITY: assurance is insecure-allow-software-administrators — " +
					"a software or virtual authenticator can be enrolled as an ADMINISTRATOR credential. " +
					"This setting is for automated test environments only; set iam.webauthn.assurance to " +
					"\"hardware\" for any deployment holding real administrators.")
			}

			factoryParams := iam.WebAuthnFactoryParams{
				Config:              resolvedWebAuthn,
				QRDB:                platformQRDB,
				AttestationRecorder: s.qrdbAttestationRecorder,
				Settings:            iam.NewTenantManagerWebAuthnSettings(tenantManager),
				Assurance:           assurance,
				AAGUIDAllowlist:     aaguidAllowlist,
				Admins:              iam.NewWebAuthnAdminResolver(userStorage, qrdbadapter.WrapRole(identityStore)),
				AttestationRoots:    attestationRoots,
			}
			factory, fErr := iam.NewWebAuthnServiceFactory(factoryParams)
			if fErr != nil {
				s.logger.WithError(fErr).Warn("iam.webauthn: factory construction failed; WebAuthn surface disabled")
			} else {
				// Rebuild a tenant's cached WebAuthn RP service when its
				// settings change (e.g. RPID/origin update).
				tenantManager.AddSettingsObserver(factory)
				mgr, mErr := iam.NewXKMSWebAuthnManager(factory)
				if mErr != nil {
					s.logger.WithError(mErr).Warn("iam.webauthn: manager construction failed; WebAuthn surface disabled")
				} else {
					webauthnMgr = mgr
					// Wire the canonical user store so FinishLogin re-resolves the
					// authenticated user (external string ID + qrdb-resolved roles)
					// instead of mapping xkms's webauthn handle straight to a
					// half-populated iam.User with a raw-bytes subject and no roles.
					webauthnMgr.SetUserResolver(userStorage)
					// Cascade user deletion into the WebAuthn credential
					// store. The store is keyed by (tenant, email), so a
					// credential left behind by a deleted user is inherited
					// by the next account created under the same email and
					// blocks its registration ceremony permanently.
					identityStore.SetWebAuthnCredentialReaper(webauthnMgr)
					// Tenant teardown deprovisions users through the user
					// store directly, not through IdentityStore.DeleteUser,
					// so it needs the same revocation wired separately or
					// the tenant's credentials outlive the tenant.
					tenantManager.SetWebAuthnCredentialReaper(webauthnMgr)
				}
			}
		}
	}

	// Create admin manager. AdminStorage is persistent because firstBootBootstrap
	// uses ListAssignments to detect whether init has already run — switching
	// back to an in-memory store would break the idempotency contract across
	// restarts and cause duplicate bootstrap admin users.
	adminManager, err := iam.NewAdminManager(iam.AdminManagerOptions{
		AdminStorage:         iam.NewBackendAdminStorage(iamKV),
		ImpersonationStorage: iam.NewBackendImpersonationStorage(iamKV),
		AuditLogger:          auditLogger,
		// The identity store verifies that an impersonation target really
		// is a user of the target tenant before a session is minted; the
		// manager fails closed without it (#357).
		TargetResolver: identityStore,
	})
	if err != nil {
		return nil, &IAMComponentInitError{Component: "admin manager", Cause: err}
	}

	// Create GDPR manager
	// A typed nil would satisfy the interface and then panic on first use, so
	// the reaper is promoted to the interface ONLY when a manager was actually
	// built. Erasure on a node without WebAuthn then finds a nil dependency and
	// skips the category, which is the honest answer for a node that has no
	// credentials to erase.
	var webauthnReaper iam.WebAuthnCredentialReaper
	if webauthnMgr != nil {
		webauthnReaper = webauthnMgr
	}

	gdprManager, err := iam.NewGDPRManager(iam.GDPRManagerDependencies{
		ConsentStorage:    iam.NewBackendConsentStorage(iamKV, tenantManager),
		DataExportStorage: iam.NewBackendDataExportStorage(iamKV, tenantManager),
		DeletionStorage:   iam.NewBackendDeletionStorage(iamKV, tenantManager),
		// Route user/role storage to the qrdb-backed stores so a GDPR export or
		// erasure operates on the same user record and roles the rest of the
		// stack uses; backendStorage would expose an empty user/role view.
		UserStorage:    userStorage,
		SessionStorage: sessionStorage,
		RoleStorage:    roleStorage,
		// An erasure that leaves the subject's authenticators behind has not
		// erased them: a stored credential is personal data, and it would go on
		// to block the next account issued that address (go-quicbaas#273).
		WebAuthnCredentials: webauthnReaper,
		// Each consent change, export and erasure is audited on the node's
		// audit chain, so an erasure the sweep runs leaves a record.
		AuditLogger: gdprAuditAdapter{logger: auditLogger},
	}, iam.WithDefaultDeletionGracePeriodDays(s.config.IAM.GDPR.DeletionGracePeriodDays))
	if err != nil {
		return nil, &IAMComponentInitError{Component: "GDPR manager", Cause: err}
	}

	// The federated link guard refuses a link to the tenant owner, to an
	// account whose roles carry an administrative permission, and to an
	// account with a second factor. A nil lister means this node cannot read
	// WebAuthn credentials, and the guard then refuses every link. Promote
	// only a non-nil manager to the interface, as for the reaper above.
	// qrdb's user-factor store comes up independently of IAM, so the guard
	// resolves it on every check and refuses the link while it is absent.
	var linkLister iam.WebAuthnCredentialLister
	if webauthnMgr != nil {
		linkLister = webauthnMgr
	}
	linkGuard := iam.NewLinkTargetGuard(iam.LinkTargetGuardConfig{
		Users:     userStorage,
		RoleNames: qrdbadapter.WrapRole(identityStore),
		Roles:     identityStore,
		MFA:       mfaStorage,
		WebAuthn:  linkLister,
		Factors: func() qrdbsdk.ActiveFactorChecker {
			c, _ := s.GetQRDBUserAuthFactorServicer().(qrdbsdk.ActiveFactorChecker)
			return c
		},
		Admins: linkGuardAdmins(adminManager),
	})

	// Create federation manager
	var fedMgr iam.FederationManager
	fedMgr, err = iam.NewFederationManager(
		iam.WithProviderStorage(iam.NewBackendProviderStorage(iamKV)),
		iam.WithLinkStorage(iam.NewBackendFederationStorage(iamKV)),
		iam.WithStateStorage(iam.NewBackendStateStorage(iamKV, tenantManager)),
		iam.WithFederationIdentityStore(identityStore),
		iam.WithFederationOIDCProvider(oidcProvider),
		iam.WithFederationAuditLogger(auditLogger),
		// Push the bootstrap-ordering gate DOWN into RegisterProvider so no
		// transport can register a system-tenant operator IdP before the
		// bootstrap admin exists. The AdminManager (built above) satisfies the
		// AdminPresenceChecker via HasAdmin.
		iam.WithFederationBootstrapGate(adminManager),
		iam.WithFederationLinkTargetGuard(linkGuard),
	)
	if err != nil {
		s.logger.WithError(err).Warn("Failed to create federation manager, federation features will be unavailable")
		fedMgr = nil
	}

	// Create the shared fleet registry so orchestration has a fleet view
	// from day one. Registration now flows through the mTLS /api/v1/agents/
	// register endpoint (pkg/api/rest/handlers_fleet_enroll.go) which
	// publishes into this same registry.
	//
	// It binds to the same per-tenant KVStore as the IAM stores above, so an
	// agent registration is durable across restarts and a barrier-isolated
	// tenant's fleet lives inside that tenant's own barrier (own DEK +
	// namespace) rather than a shared table.
	if s.fleetRegistry == nil {
		s.fleetRegistry = orchestration.NewFleetRegistry(
			iamKV,
			orchestration.WithStoreAuditor(newOrchestrationStoreAuditor(func() iam.AuditLogger { return auditLogger })),
			orchestration.WithFleetControlPlaneNames(s.controlPlaneCertNames),
		)
	}

	// The system tenant (qrdbsdk.SystemTenantID) is provisioned by qrdb's
	// first-boot routine via WithInternalCall — it is the ONLY path allowed
	// to create a reserved tenant, and it treats already-exists as idempotent
	// success. By the time we reach this point it is guaranteed to exist, so
	// quicbaas must NOT attempt to create it (and must never re-create the
	// retired "default" tenant, which qrdb permanently reserves and rejects).
	// The orchestrator daemon-client bootstrap below registers its OAuth2 app
	// under qrdbsdk.SystemTenantID, which already has its tenant row in place.

	// Bootstrap the orchestrator's own OAuth2 client for outbound daemon
	// RPCs. The orchestrator presents a JWT minted from these credentials
	// to every daemon it dispatches work to. Stored on the Server so the
	// orchestration lifecycle can wire it into the RemoteBackendResolver.
	orchClient, orchErr := s.ensureOrchestratorDaemonClient(context.Background(), appManager)
	if orchErr != nil {
		s.logger.WithError(orchErr).Warn("Failed to bootstrap orchestrator daemon client — remote daemon dispatch will be disabled until this succeeds")
	} else {
		s.orchestratorDaemonClient = orchClient
	}

	// InviteStore must be persistent: an operator may redeem the first-boot
	// activation URL minutes or hours after the daemon starts, possibly across
	// process restarts.
	//
	// It is go-qrdb's per-tenant invitation store, not a quicbaas-local one.
	// Invitations live in each tenant's own store, so a token issued for one
	// tenant is simply ABSENT from another rather than found-then-rejected —
	// isolation is structural. Token generation, digesting and single-use
	// enforcement all belong to qrdb; this layer only routes and translates.
	inviteStore, inviteErr := s.buildTenantInviteStore()
	if inviteErr != nil {
		return nil, inviteErr
	}

	// Certificate bindings (bootstrap admin PIV cert, provisioned tenant
	// admin cert, PIV invite activation) must ALSO enroll an mtls auth factor
	// in qrdb's UserAuthFactor store — the store the unified login ceremony
	// resolves against. The servicer is resolved lazily per call (the
	// embedded node exposes it only after unseal), so the enroller can be
	// constructed here regardless of the node's current seal state.
	certLoginFactors, err := iam.NewCertLoginFactorEnroller(newQRDBUserAuthFactorServicerProxy(s))
	if err != nil {
		return nil, &IAMComponentInitError{Component: "certificate login factor enroller", Cause: err}
	}

	// PIV invite activation (POST /api/v1/iam/invites/{token}/activate/piv):
	// bind a chain-verified client certificate to a pending user and transition
	// them to active. Gated by the SAME iam.piv_login trust anchor as the PIV
	// login endpoint, so a certificate that activates is guaranteed to verify
	// at login time. A misconfigured CA bundle fails startup (fail closed),
	// mirroring the PIV login TLS pool behavior in lifecycle_rest.go.
	var pivActivator *iam.PIVActivator
	if roots := s.applicationClientTrustPool(); s.config.IAM.PIVLogin.Enabled && roots != nil {
		activationClaims, claimsErr := s.buildUserActivationClaims()
		if claimsErr != nil {
			return nil, &IAMComponentInitError{Component: "user activation claims", Cause: claimsErr}
		}
		pivActivator, err = iam.NewPIVActivator(iam.PIVActivatorDependencies{
			Roots:            roots,
			RootsSource:      s.applicationClientTrustPool,
			UserStorage:      userStorage,
			InviteStore:      inviteStore,
			LoginFactors:     certLoginFactors,
			ActivationClaims: activationClaims,
			AuditLogger:      auditLogger,
			TrustedIssuers:   s.config.IAM.PIVLogin.TrustedIssuers,
			// The trust domain the gRPC tenant interceptor pins for client
			// certificates, so an activation resolves the tenant a
			// certificate logs in to by the same rule.
			TrustDomain: s.config.IAM.SPIFFETrustDomain,
		})
		if err != nil {
			return nil, &IAMComponentInitError{Component: "PIV activator", Cause: err}
		}
		s.logger.Infof("PIV invite activation enabled (roots: security.tls_ca_file %s)", s.config.Security.TLSCAFile)
	}

	components := &iamComponents{
		tenantManager:     tenantManager,
		identityStore:     identityStore,
		policyEngine:      policyEngine,
		appManager:        appManager,
		appStorage:        backendStorage,
		oidcProvider:      oidcProvider,
		federationManager: fedMgr,
		mfaManager:        mfaManager,
		webauthnManager:   webauthnMgr,
		auditLogger:       auditLogger,
		adminManager:      adminManager,
		gdprManager:       gdprManager,
		sessionStorage:    sessionStorage,
		sessionManager:    sessionManager,
		inviteStore:       inviteStore,
		pivActivator:      pivActivator,
		certLoginFactors:  certLoginFactors,
	}
	// Only a node that actually has to bootstrap refuses a store without
	// guarded writes, so a missing claim store is not an init failure here.
	if claims, ok := iamKV.(firstBootClaimStore); ok {
		components.firstBootClaims = claims
	}
	components.provisioner = s.newTenantProvisioner(components)

	// (Default tenant was created earlier, before the orchestrator
	// daemon-client bootstrap that depends on it.)

	// First-boot bootstrap: when no admin assignments exist, create a
	// pending admin user and print an activation invite so the operator
	// can register their FIDO2 / PIV credential. Every QuicBaaS server
	// needs an authenticated admin regardless of whether the encrypted
	// seal barrier is in use — access control and storage encryption
	// are independent concerns.
	//
	// Password-based admin provisioning has been removed; admin enrollment
	// is cert-based (mTLS / PIV / WebAuthn). First-boot therefore always
	// runs, including when BootstrapAdminPIVCertPath is configured for
	// non-interactive PIV pre-provisioning.
	if bootstrapErr := s.firstBootBootstrap(context.Background(), components); bootstrapErr != nil {
		// FATAL, whatever the cause. A failed first-boot means no administrator
		// exists, so nobody can administer this server — and a server nobody can
		// administer is not a working server. The cause does not grade the
		// severity: a missing config line and corrupt storage leave the same
		// hole, and neither is fixable from inside a process that has already
		// started serving.
		//
		// This used to warn and carry on, reasoning that the operator could fix
		// the cause and restart. Refusing serves that identically and does not
		// depend on the operator noticing a WARN — while carrying on yielded a
		// server answering /health/ready with 200 that nobody could administer,
		// which is the more dangerous of the two by a wide margin. Readiness
		// knows only about raft, so it had nothing to say about administrability.
		//
		// A first-boot that SUCCEEDS but issues no certificate (no CA available)
		// is a different, supported case: the admin principal exists, the
		// operator is told on stderr how to finish enrollment, and bootstrap
		// returns nil so this branch is not taken.
		//
		// attachIAMComponents aborts startup on any error from this function, so
		// returning here is the refusal; no separate check is needed there.
		return nil, &NoAdministratorError{Cause: bootstrapErr}
	}

	// Reconcile against qrdb's canonical admin role (created by first-boot in
	// the system tenant) rather than seeding a parallel broker admin. This is a
	// no-op on the happy path; a missing role is logged so operators know a
	// fresh first-boot is required before admin authorization resolves.
	if err := reconcileAdminRole(context.Background(), identityStore); err != nil {
		s.logger.WithError(err).Warn("Canonical admin role not reconciled; admin authorization may be unavailable until first-boot completes")
	}

	// Converge every tenant's built-in roles onto THIS build's definitions.
	// This is the last step of IAM initialization, and deliberately so: qrdb
	// resolves the built-in definitions through the permission registry at call
	// time, and both of this process's registration sites — pkg/permission's
	// Register() from NewServer, and the module's registerRoleGrants() from
	// apimodule.NewModule during embedded-node construction — have already run
	// by the time startService reaches here. Running earlier would converge
	// every tenant onto a definition missing the module's own verbs and report
	// success (go-quicbaas#573).
	//
	// Non-fatal, like the admin-role reconciliation above: a tenant left on a
	// stale grant is a degraded authorization surface an operator can repair
	// with the reconcile verb, not a reason to refuse the boot.
	if err := s.reconcileTenantBuiltInRoles(context.Background(), identityStore, tenantManager); err != nil {
		s.logger.WithError(err).Warn("Built-in tenant roles not reconciled; tenants seeded before a permission change keep their stale grants until POST /api/v1/tenants/{tenant_id}/roles/reconcile is run")
	}

	// Converge the prompt sets: the system set onto this build's defaults, and
	// every tenant seeded with the prompts it lacks. Non-fatal: a tenant left
	// unseeded still resolves through to the system set, and the next boot
	// retries it.
	if err := s.reconcileTenantPrompts(context.Background(), s.promptReconciler(), tenantManager); err != nil {
		s.logger.WithError(err).Warn("Prompt sets not fully reconciled; affected tenants resolve through to the system set until the next boot")
	}

	s.logger.Info("IAM components initialized successfully")
	return components, nil
}

// adminBundleDirName is the sub-directory of the data dir that receives the
// admin certificate (and, for the generate-and-distribute path, its private
// key) issued by first-boot. The operator copies it to their workstation and
// authenticates over mTLS with it.
const adminBundleDirName = "admin"

// adminCertFileName / adminKeyFileName name the files written into
// <data-dir>/admin by the generate-and-distribute enrollment path.
const (
	adminCertFileName = "admin.crt"
	adminKeyFileName  = "admin.key"
)

// writeFirstBootBannerFn is the function used to emit the enrollment banner.
// It is a package-level variable so unit tests can capture the output without
// touching os.Stderr.
var writeFirstBootBannerFn = func(w interface{ WriteString(string) (int, error) }, b adminEnrollmentBanner) {
	if err := writeFirstBootBanner(w, b); err != nil {
		slog.Warn("first-boot banner not written", slog.String("error", err.Error()))
	}
}

// firstBootBootstrap detects a fresh installation (zero admin assignments) and
// runs qrdb's canonical first-boot: system tenant, built-in roles, platform
// admin user, and — the point of this function — the admin's mTLS enrollment.
//
// Admin enrollment is CERT-BASED. There is no invite token and no activation
// URL; §08 of the bootstrap/auth architecture deleted that mechanism. Two
// enrollment paths, both implemented inside qrdb's firstboot and both ending
// with the certificate's canonical SPKI thumbprint bound to the admin user:
//
//	Path B (preferred, CSR-sign): the operator points
//	  auth.bootstrap_admin_csr_path at an admin-supplied CSR. The xkms CA signs
//	  it and the admin's private key never reaches this process.
//	Path A (generate-and-distribute): with no CSR configured, the xkms CA
//	  generates the keypair and certificate. Both are written to
//	  <data-dir>/admin/ for the operator to collect and remove.
//
// Path (d) — auth.bootstrap_admin_piv_cert_path — remains for deployments that
// pre-provision the admin certificate out of band; it binds that certificate
// instead of issuing one.
//
// On every subsequent boot a usable system administrator exists
// (hasSystemAdministrator) so the function is a no-op. A boot that finds a grant
// which administers nothing — orphaned, tenant-scoped, or on an account that
// cannot authenticate — RE-ENTERS the (idempotent) sequence instead of skipping.
//
// First boot runs under a cluster-wide claim in the IAM store
// (first_boot_claim.go): replicas start in parallel, and a second node
// re-entering would supersede the credential the first is still delivering.
// Once the claim is held, hasSystemAdministrator is checked again, so a node
// that waited behind a holder that finished does nothing.
func (s *Server) firstBootBootstrap(ctx context.Context, c *iamComponents) (retErr error) {
	// Detect first boot: a usable system administrator means a prior bootstrap
	// COMPLETED. An assignment on its own does not — see hasSystemAdministrator.
	//
	// On a fresh cluster, IAM init runs before raft consensus is established, so
	// this read — and the bootstrap writes that follow — initially fail with
	// "not leader, leader unknown". Wait for a leader to serve the read (bounded
	// by firstBootLeaderWait) so the one-time admin bootstrap is not silently
	// skipped on an otherwise-healthy cluster. Once the read succeeds a leader
	// exists, so the subsequent FirstBootInitialize / PIV-bind writes also
	// commit through raft.
	assignments, err := s.waitForAdminAssignmentsCheck(ctx, c)
	if err != nil {
		return &FirstBootBootstrapError{Op: "list admin assignments", Cause: err}
	}
	administered, err := hasSystemAdministrator(ctx, c, assignments)
	if err != nil {
		return err
	}
	if administered {
		// A usable system administrator already exists — nothing to do.
		return nil
	}
	if len(assignments) > 0 {
		reportUnusableAdministrators(ctx, c, assignments, s.logger)
	}

	// Refuse planned hardware login factors before qrdb first-boot creates the
	// administrator, enrolls mTLS, or initializes barrier state. The actual
	// availability decision belongs to qrdb/go-xkms FactorAvailability through
	// the SDK re-exports; quicbaas only chooses the ordering.
	if err := s.PreflightAdminLoginFactors(ctx); err != nil {
		return err
	}

	// Replicas start in parallel, so every step from here to the grant runs
	// under the cluster-wide first-boot claim (first_boot_claim.go). A node
	// that waited for the claim finds the administrator the holder created and
	// stops; one that took over a dead holder's claim re-enters serially.
	claim, err := acquireFirstBootClaim(ctx, c.firstBootClaims, s.logger)
	if err != nil {
		return &FirstBootBootstrapError{Op: "take first-boot claim", Cause: err}
	}
	ctx, release := claim.hold(ctx)
	defer func() {
		var lost *FirstBootClaimLostError
		var claimErr *FirstBootClaimError
		if cause := context.Cause(ctx); retErr != nil && (errors.As(cause, &lost) || errors.As(cause, &claimErr)) {
			retErr = &FirstBootBootstrapError{Op: "hold first-boot claim", Cause: cause}
		}
		if releaseErr := release(); releaseErr != nil && retErr == nil {
			// The lease expires on its own; the bootstrap itself completed.
			s.logger.Warnf("first boot: releasing the bootstrap claim: %v", releaseErr)
		}
	}()

	assignments, err = s.waitForAdminAssignmentsCheck(ctx, c)
	if err != nil {
		return &FirstBootBootstrapError{Op: "list admin assignments", Cause: err}
	}
	administered, err = hasSystemAdministrator(ctx, c, assignments)
	if err != nil {
		return err
	}
	if administered {
		s.logger.Infof("first boot: another node completed the bootstrap while this node waited")
		return nil
	}

	deps, users, err := s.firstBootDependencies(c)
	if err != nil {
		return err
	}

	// Delegate tenant + role + admin-user creation AND admin-mTLS enrollment to
	// qrdb's canonical bootstrap orchestrator. qrdbsdk.BootstrapSystem is the
	// SDK's declared daemon-init entry point ("Higher-level projects drive
	// bootstrap via these"): it brings up the SYSTEM barrier per the resolved
	// strategy (none / passphrase / shamir — idempotent when the barrier is
	// already initialized/unsealed) and then runs first-boot, which creates the
	// system tenant ("system"), registers the built-in roles, creates the
	// platform admin user with the Admin@system grant, issues the admin
	// certificate, and binds its SPKI thumbprint through deps.Binder. quicbaas
	// IAM-specific concerns (admin assignments, login-factor enrollment) layer
	// on top AFTER the orchestrator returns. Consumed via the qrdb SDK (never
	// pkg/bootstrap or pkg/firstboot directly).
	//
	// Mirroring qrdbd's runFirstBoot: the orchestrator is engaged only when
	// seal is enabled and a barrier registry is reachable; with seal disabled
	// the direct first-boot path is kept — BootstrapSystem requires a non-nil
	// barrier registry, and forcing a synthetic barrier would initialize seal
	// state the operator never asked for.
	result, err := s.runBootstrapSystem(ctx, deps)
	if err != nil {
		return err
	}

	// Look up the bootstrap admin user first-boot just created (or confirmed
	// already exists). On the create path the adapter remembers the record it
	// wrote; otherwise the lookup is by username, the principal qrdb's first
	// boot just verified. The email is mutable and may since belong to another
	// account, so it never selects the admin.
	adminTenantID := qrdbsdk.SystemTenantID
	user := users.CreatedUser()
	if user == nil {
		user, err = c.identityStore.GetUserByUsername(ctx, adminTenantID, bootstrapAdminUsername)
		if err != nil {
			return &FirstBootBootstrapError{Op: "lookup bootstrap admin user", Cause: err}
		}
	}

	// Stash the bootstrap admin's UserID on the server so later admin binding
	// paths can find them without re-querying the identity store.
	s.bootstrapAdminUserID = user.ID
	s.bootstrapAdminTenantID = adminTenantID

	// A re-entered first boot accepts the existing admin user whatever its
	// lifecycle, and hasSystemAdministrator re-enters precisely when that user
	// cannot authenticate. Reissuing, delivering and granting for such an
	// account would produce a super-admin nobody can log in as, so the boot
	// fails before anything is issued. The predicate is the same one
	// hasSystemAdministrator uses.
	if (result == nil || !result.AdminCreated) && !user.CanAuthenticate() {
		return &FirstBootBootstrapError{
			Op: "verify re-entered bootstrap admin",
			Cause: &BootstrapAdminUnusableError{
				UserID:    user.ID,
				Email:     user.Email,
				Lifecycle: user.Lifecycle,
			},
		}
	}

	// Make the issued certificate usable for `quicbaas auth login --method
	// mtls`: enroll it as an mtls auth factor in qrdb's UserAuthFactor store.
	// This runs BEFORE the admin assignment so a failure leaves first-boot
	// incomplete and the next boot retries the whole (idempotent) sequence
	// rather than leaving a privileged admin who cannot log in. Every remaining
	// step now shares that ordering — see grantFirstBootSuperAdmin.
	sweep, err := s.reissueAdminCredentialOnReEntry(ctx, c, deps, adminTenantID, user.ID, user.SPKIThumbprint(), result)
	if err != nil {
		return err
	}
	if err := s.enrollFirstBootAdminCert(ctx, c, adminTenantID, user.ID, result, sweep); err != nil {
		return err
	}
	if err := refuseCALessReEntryWhileRecoveryPending(ctx, c, deps, adminTenantID, user.ID, user.SPKIThumbprint(), result); err != nil {
		return err
	}

	// Non-interactive PIV binding (path d, pre-provisioned deployments and
	// integration clusters). When BootstrapAdminPIVCertPath is configured, read
	// the cert, bind both its canonical SPKI thumbprint and the legacy hex
	// digest, and transition the user to active.
	if path := s.config.Auth.BootstrapAdminPIVCertPath; path != "" {
		if err := bindAdminPIVCert(ctx, c, adminTenantID, user.ID, path); err != nil {
			return &FirstBootBootstrapError{Op: "bind bootstrap admin PIV cert", Cause: err}
		}
		s.logger.Infof("Bootstrap admin %d bound to PIV cert at %s", user.ID, path)
		// LAST, exactly as on the enrollment path below.
		if err := verifyFirstBootClaim(ctx, claim); err != nil {
			return err
		}
		return s.grantFirstBootSuperAdmin(ctx, c, user.ID)
	}

	// Enroll the operator's chosen HARDWARE login factors (--admin-factor).
	// This runs after the certificate exists because the mtls factor binds to
	// it, and before the bundle is written so a failed passkey ceremony does
	// not leave an operator believing enrollment completed.
	if err := s.enrollAdminLoginFactors(ctx, c, adminTenantID, user.ID, result); err != nil {
		return err
	}

	// Persist the issued bundle for the operator and tell them where it is,
	// only while this node still holds the first-boot claim.
	if err := verifyFirstBootClaim(ctx, claim); err != nil {
		return err
	}
	banner, err := s.writeAdminBundle(result)
	if err != nil {
		return err
	}

	// DELIVERY MUST HAVE HAPPENED BEFORE THE BOOTSTRAP IS CALLED COMPLETE.
	//
	// On a re-entered bootstrap qrdb's idempotent first-boot returns no
	// AdminCertPEM, so writeAdminBundle succeeds as a NO-OP and the operator
	// never receives the private key matching the certificate already bound to
	// the admin. Granting the assignment there would cement that state: the next
	// boot reads a usable administrator and starts a server whose administrator
	// cannot log in.
	//
	// Checked BEFORE the banner is printed — a banner headed FIRST-BOOT COMPLETE
	// that names no certificate is exactly the reassurance an operator must not
	// be given here.
	//
	// A CA-less deployment is a different case and a supported one, which is why
	// this asks about the CA rather than about the path alone.
	if deps.CA != nil && banner.CertPath == "" {
		return &FirstBootBootstrapError{Op: "deliver admin bundle", Cause: &AdminBundleNotDeliveredError{}}
	}

	// Record the delivery before anything reports it: a later boot without the
	// CA grants only for a first-boot certificate this record names.
	if banner.CertPath != "" {
		if err := verifyFirstBootClaim(ctx, claim); err != nil {
			return err
		}
		if err := recordFirstBootDelivery(ctx, c.firstBootClaims, user.ID, banner.Thumbprint); err != nil {
			return &FirstBootBootstrapError{Op: "record admin credential delivery", Cause: err}
		}
	}

	// Print the enrollment banner to stderr. Use os.Stderr directly — NOT the
	// structured logger — so operators see it regardless of log level.
	writeFirstBootBannerFn(os.Stderr, banner)

	// LAST. Every step above must have succeeded for control to arrive here.
	if err := verifyFirstBootClaim(ctx, claim); err != nil {
		return err
	}
	return s.grantFirstBootSuperAdmin(ctx, c, user.ID)
}

// verifyFirstBootClaim checks, right before a write another node's bootstrap
// would conflict with, that this node still holds the first-boot claim.
func verifyFirstBootClaim(ctx context.Context, claim *firstBootClaim) error {
	if err := claim.verify(ctx); err != nil {
		return &FirstBootBootstrapError{Op: "hold first-boot claim", Cause: err}
	}
	return nil
}

// grantFirstBootSuperAdmin gives the bootstrap admin their system super_admin
// assignment. Nil TenantIDs scopes it to the SYSTEM tenant alone
// (iam.AdminAssignment.TenantIDs, #357): it passes unscoped and system-tenant
// permission checks — everything platform management needs — but never a check
// targeting a customer tenant, so this admin cannot, for example, impersonate a
// tenant's users. Cross-tenant administrative reach requires a separate
// assignment naming the tenant explicitly.
//
// IT IS THE LAST STEP OF FIRST-BOOT, and both enrollment paths end here rather
// than granting mid-flow. The grant is what the NEXT boot reads as "bootstrap
// completed" (via hasSystemAdministrator), so every step it vouches for must
// have run before it is written. It used to be created before PIV binding,
// hardware-factor enrollment and bundle delivery — three steps whose failure
// left the grant behind, and the next boot read it as completion and served with
// an administrator who had no usable credential. Anything added to first-boot
// belongs BEFORE this call, never after.
func (s *Server) grantFirstBootSuperAdmin(ctx context.Context, c *iamComponents, userID uint64) error {
	// The first-boot administrator lives in the system tenant (#357).
	ctx = tenantctx.WithTenant(ctx, qrdbsdk.SystemTenantID)
	if _, err := c.adminManager.CreateAssignment(ctx, iam.CreateAdminAssignmentOptions{
		UserID:    userID,
		AdminRole: iam.AdminRoleSuperAdmin,
		TenantIDs: nil, // system-tenant scope only (#357)
		GrantedBy: "system:first-boot",
	}); err != nil {
		return &FirstBootBootstrapError{Op: "create admin assignment", Cause: err}
	}
	return nil
}

// hasSystemAdministrator reports whether the assignments contain a usable SYSTEM
// administrator — not merely something active.
//
// A COUNT IS NOT AN ADMINISTRATOR. The caller used to ask whether the listing
// was non-empty, and ListAssignments accepts any active assignment: an orphaned
// grant whose user was deleted, or a tenant-scoped administrator with no system
// authority, both satisfy "len > 0" while leaving nobody able to administer the
// platform. Skipping bootstrap on that is the same fail-open this refusal exists
// to remove, reached by a longer route.
//
// Three things must hold together: the grant is SUPER-ADMIN, it is SYSTEM-WIDE
// (no tenant scoping — that is how first-boot creates it), and the user it names
// still exists and MAY AUTHENTICATE. The last is asked of iam.User.CanAuthenticate
// rather than compared against a state here, so a lifecycle the store refuses to
// log in with is refused here too, by the same rule.
//
// A lookup failure is not "absent": it is reported, and the caller fails closed
// rather than guessing that nobody is there.
func hasSystemAdministrator(ctx context.Context, c *iamComponents, assignments []*iam.AdminAssignment) (bool, error) {
	var lookupErr error

	for _, a := range assignments {
		if a == nil || a.AdminRole != iam.AdminRoleSuperAdmin || len(a.TenantIDs) != 0 {
			continue
		}

		// A grant naming no user, like an orphaned one, confers nothing.
		if a.UserID == 0 {
			continue
		}
		user, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, a.UserID)
		if err != nil {
			if dberrors.IsNotFound(err) {
				// An ORPHANED grant: the assignment outlived its user. It
				// confers nothing, and it is a clean answer rather than a
				// failure — absent and unreadable are different facts.
				continue
			}
			// The lookup could not answer. Remember it and keep looking: another
			// assignment may confirm an administrator outright, and only if none
			// does is the unresolved error surfaced. Fail closed rather than read
			// "I could not check" as "there is nobody".
			lookupErr = err
			continue
		}
		if user.CanAuthenticate() {
			return true, nil
		}
		// A grant on an account that cannot authenticate confers nothing. Not an
		// error: the assignment simply does not make anyone an administrator.
	}

	if lookupErr != nil {
		return false, &FirstBootBootstrapError{Op: "verify bootstrap administrator", Cause: lookupErr}
	}
	return false, nil
}

// linkGuardAdmins hands the link guard the admin-assignment lister. A nil
// manager stays a nil interface, so the guard fails closed instead of
// calling a nil pointer.
func linkGuardAdmins(m *iam.AdminManager) iam.LinkTargetAdminLister {
	if m == nil {
		return nil
	}
	return systemAdminLister{m: m}
}

// systemAdminLister lets the federation link guard see every admin grant a
// link target holds, system-scope grants included, whatever tenant the
// login runs in: AdminManager.ListAssignments confines a tenant caller to
// its own tenant's assignments, which would hide exactly the privileged
// grants the guard exists to find.
type systemAdminLister struct {
	m *iam.AdminManager
}

// ListAssignments lists as the system tenant.
func (l systemAdminLister) ListAssignments(ctx context.Context, opts iam.ListAdminAssignmentsOptions) ([]*iam.AdminAssignment, error) {
	return l.m.ListAssignments(tenantctx.WithSystem(ctx), opts)
}

// reportUnusableAdministrators names every system super-admin grant and why it
// does not make anyone an administrator, before an EXISTING node re-enters
// first-boot. Re-entering is correct — the grants confer nothing — but it is
// never expected on a node that has been running, and without this line the
// operator sees only the failure of whatever first-boot tried next.
func reportUnusableAdministrators(ctx context.Context, c *iamComponents, assignments []*iam.AdminAssignment, log iamStorageLogger) {
	for _, a := range assignments {
		if a == nil || a.AdminRole != iam.AdminRoleSuperAdmin || len(a.TenantIDs) != 0 {
			continue
		}
		if a.UserID == 0 {
			log.Warnf("first-boot: super-admin grant %s names no user", a.ID)
			continue
		}
		user, err := c.identityStore.GetUser(ctx, qrdbsdk.SystemTenantID, a.UserID)
		switch {
		case err != nil:
			log.Warnf("first-boot: super-admin grant %s names user %d, which cannot be read: %s", a.ID, a.UserID, err.Error())
		case !user.CanAuthenticate():
			log.Warnf("first-boot: super-admin grant %s names user %d (%s), whose lifecycle %v cannot authenticate", a.ID, a.UserID, user.Email, user.Lifecycle)
		}
	}
	log.Warnf("first-boot: none of %d admin grants makes a usable system administrator; re-entering first-boot", len(assignments))
}

// firstBootDependencies assembles the seam set handed to qrdb's first-boot,
// including the admin-mTLS seams the enrollment depends on. It returns the
// dependency set and the user adapter (which doubles as the CertBinder and
// remembers the admin record it creates).
//
// Which enrollment path qrdb takes is decided by what this function puts in
// deps, and quicbaas generates nothing on either one:
//
//	Path B (auth.bootstrap_admin_csr_path set): deps.AdminCSRPEM carries the
//	  admin's own CSR, qrdb signs it through deps.Signer, and the admin's
//	  private key never reaches this host.
//	Path A (no CSR configured): deps.AdminCSRPEM stays empty, so qrdb calls
//	  deps.CA.GenerateAdminCert — go-xkms's own generate-and-distribute
//	  implementation (pkg/init/firstboot_adapter.go). go-xkms creates the admin
//	  keypair, signs the CSR with the same CA, and returns both, which qrdb
//	  surfaces as FirstBootResult.AdminKeyPEM for the caller to write out.
//
// Path A used to be forked here: quicbaas generated the admin keypair and CSR
// itself and fed them in as Path B. That was a Layer Ownership violation with
// no upside — the code it duplicated is go-xkms's, reached through a seam this
// function already populates (go-quicbaas#910).
//
// The CA seams are populated from the server's xkms CA, which initializeCA
// brings up before IAM init. When no CA is available (TLS disabled and no
// external CA supplied) the cert seams stay nil and qrdb's first-boot creates
// the tenant/roles/admin without issuing a certificate — the admin then
// enrolls through the PIV path or a later ceremony.
func (s *Server) firstBootDependencies(c *iamComponents) (*qrdbsdk.FirstBootDependencies, *qrdbadapter.UserAdapter, error) {
	users := qrdbadapter.WrapUser(c.identityStore)
	roles := qrdbadapter.WrapRole(c.identityStore)
	deps := &qrdbsdk.FirstBootDependencies{
		Tenants: qrdbadapter.WrapTenant(c.tenantManager),
		Roles:   roles,
		// The same adapter answers "which role is named N in tenant T".
		//
		// First-boot needs it on the RE-RUN path: it is idempotent, so a second
		// run over an already-seeded system tenant finds the built-in roles
		// present rather than creating them, and it must then bind the admin's
		// grant to the identifier those roles are ACTUALLY persisted under. A
		// cluster seeded before system role IDs moved off UUIDv5 keeps the
		// legacy identifiers forever, so a derived identifier would name no
		// role and the grant would silently confer nothing. With nothing able
		// to resolve them, first-boot refuses to guess and fails with
		// UnresolvableSystemRoleError instead.
		//
		// Wired explicitly rather than left to qrdb's fallback (which would
		// pick the Roles surface up on its own now that it implements the
		// interface): the dependency this bootstrap has on a name lookup
		// should be visible here, not inferred from a type assertion.
		RoleResolver: roles,
		Users:        users,
		Binder:       users,
		Logger:       slog.Default(),
		// Strict (least-privilege) RBAC under FIPS 140-3: the bootstrap admin
		// keeps only the canonical Admin@system grant and the all-permission
		// Owner role is never seeded.
		SeparationOfDuties: fips.Enabled(),
	}

	ca := s.ceremonyCAAdapter()
	if ca == nil {
		s.logger.Warn("First-boot: no certificate authority available — the platform admin will be created WITHOUT an mTLS certificate")
		return deps, users, nil
	}
	deps.CA = ca
	deps.Signer = ca

	// FAIL CLOSED without a SPIFFE trust domain.
	//
	// The xkms CAAdapter stamps the tenant-scoped SPIFFE URI SAN
	// (spiffe://<trust-domain>/tenant/system/user/admin) onto the admin
	// certificate ONLY when a trust domain is configured, and REST's
	// deriveLoginTenant resolves and PINS the login tenant from exactly that
	// SAN. With no trust domain the certificate carries no SPIFFE SAN, login
	// falls back to home-realm discovery, and a freshly initialized node has no
	// HRD routing entries — so the credential would be unusable.
	//
	// Issuing it anyway (with a warning) is the appears-to-work-but-doesn't
	// failure mode: the operator receives a real certificate and only discovers
	// at first login that it cannot authenticate. Refuse instead.
	//
	// The two rejected alternatives, recorded so they are not re-litigated:
	//   - Synthesizing a trust domain (e.g. from --hostname) would bake a
	//     PINNED security identifier into every issued certificate; configuring
	//     a real trust domain later would silently invalidate all of them.
	//   - Seeding a system-tenant home-realm entry would make "system"
	//     resolvable for ANY unrouted login attempt, permanently widening the
	//     authentication surface to buy first-boot convenience.
	// Requiring the value invents no identifier and widens nothing; the
	// operator must declare a trust domain eventually regardless.
	//
	// This is the authoritative enforcement point because it is where the
	// certificate is issued: it covers `quicbaasd start` against a data dir
	// with no init marker (a supported path — see resolveBarrierStrategy case
	// 3) and embedded/library consumers that never invoke the CLI. The CLI adds
	// an earlier fail-fast so the operator learns before any side effect.
	if s.config.IAM.SPIFFETrustDomain == "" {
		return nil, nil, &FirstBootBootstrapError{
			Op:    "issue admin certificate",
			Cause: ErrNoSPIFFETrustDomain,
		}
	}

	if path := s.config.Auth.BootstrapAdminCSRPath; path != "" {
		csrPEM, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, &FirstBootBootstrapError{Op: "read admin CSR " + path, Cause: err}
		}
		if len(csrPEM) == 0 {
			return nil, nil, &FirstBootBootstrapError{Op: "read admin CSR " + path, Cause: ErrEmptyAdminCSR}
		}
		deps.AdminCSRPEM = csrPEM
		return deps, users, nil
	}

	// No operator CSR: leave deps.AdminCSRPEM empty so qrdb selects Path A and
	// go-xkms's CAAdapter.GenerateAdminCert creates the keypair. The key comes
	// back on FirstBootResult.AdminKeyPEM.
	return deps, users, nil
}

// ErrNoSPIFFETrustDomain reports that first-boot was asked to issue the admin
// certificate with no iam.spiffe_trust_domain configured. Without a trust
// domain the certificate carries no tenant SPIFFE SAN and login cannot resolve
// a tenant from it, so the credential would be unusable.
var ErrNoSPIFFETrustDomain = errors.New(
	"first-boot: iam.spiffe_trust_domain is required to issue the admin certificate " +
		"(example: iam.spiffe_trust_domain: quicbaas.example.test)")

// ErrNoDataDirForAdminBundle reports that first-boot issued an admin credential
// but storage.data_dir is unset, so there is no safe place to write it.
var ErrNoDataDirForAdminBundle = errors.New("first-boot: storage.data_dir is required to write the admin bundle")

// ErrEmptyAdminCSR reports that auth.bootstrap_admin_csr_path pointed at an
// empty file. Falling through to the generate-and-distribute path would
// silently produce a private key the operator did not ask this process to
// hold, so the bootstrap fails closed instead.
var ErrEmptyAdminCSR = errors.New("first-boot: configured admin CSR file is empty")

// ErrBootstrapAdminUnusable reports that first boot re-entered for an admin
// account that already exists but cannot authenticate (suspended, locked,
// disabled or being deleted). Reissuing a credential for it would deliver a
// bundle and a super-admin grant nobody can log in with.
var ErrBootstrapAdminUnusable = errors.New("first-boot: the existing bootstrap admin cannot authenticate")

// bootstrapAdminUsername is the username go-qrdb's first boot creates and
// verifies the platform admin by (go-qrdb user.BootstrapAdminUsername). A
// re-entered boot resolves the admin by it, because the email is mutable and
// may since belong to another account.
const bootstrapAdminUsername = "admin"

// BootstrapAdminUnusableError names the re-entered bootstrap admin that cannot
// authenticate and the lifecycle state that stops it. First boot does not
// change the account's lifecycle itself: that is the operator's decision.
type BootstrapAdminUnusableError struct {
	UserID    uint64
	Email     string
	Lifecycle iam.Lifecycle
}

func (e *BootstrapAdminUnusableError) Error() string {
	return fmt.Sprintf("first-boot: the existing bootstrap admin (user %d, %s) is %s and cannot authenticate, "+
		"so no credential or super-admin grant was issued; reactivate the account (or delete it) and start again",
		e.UserID, e.Email, e.Lifecycle)
}

// Unwrap returns ErrBootstrapAdminUnusable.
func (e *BootstrapAdminUnusableError) Unwrap() error { return ErrBootstrapAdminUnusable }

// reissueAdminCredentialOnReEntry reissues the admin credential on re-entry. qrdb's
// idempotent first boot issues no certificate for an admin that already
// exists, so a re-entered bootstrap (an earlier boot created the admin but
// never completed) holds no credential to deliver; the certificate bound by
// that earlier boot has a private key nobody received. Persisting pending
// key material across boots was the rejected alternative: it would keep an
// undelivered private key at rest. Instead the re-entry issues a fresh
// credential through the same path first boot chose — CSR-sign when the
// operator supplied a CSR, generate-and-distribute otherwise — binds its
// SPKI thumbprint in place of the undelivered one (enrollFirstBootAdminCert
// then revokes the old certificate's login factor), and fills result so the
// enrollment and delivery steps that follow treat it as this run's issue.
//
// It does nothing when there is no CA, when this run created the admin, or
// when first boot already issued a certificate. The bound certificate's
// factor is revoked by a strict lookup before the rebind, so an unreadable
// factor stops the boot with the old binding intact.
func (s *Server) reissueAdminCredentialOnReEntry(
	ctx context.Context,
	c *iamComponents,
	deps *qrdbsdk.FirstBootDependencies,
	tenantID string,
	userID uint64,
	boundThumbprint string,
	result *qrdbsdk.FirstBootResult,
) (*iam.SupersededCertSweep, error) {
	if deps == nil || deps.CA == nil || result == nil || result.AdminCreated || len(result.AdminCertPEM) > 0 {
		return nil, nil
	}
	// go-quicbaas#2992: the superseded-factor sweep in enrollFirstBootAdminCert
	// needs a complete enumeration of the admin's factors. Take it now, under
	// the first-boot claim and before any credential changes: an enumeration
	// that fails after the bound factor was revoked and the thumbprint
	// rebound would leave the delivered bundle dead and the new one never
	// delivered. On an error the prior binding and factor stay as they are.
	// The prepared sweep then uses this enumeration rather than taking a
	// second one after the change.
	sweep, err := c.certLoginFactors.PrepareSupersededSweep(qrdbsdk.ContextWithTenant(ctx, tenantID), userID, adminCertBindingSourceFirstBoot)
	if err != nil {
		return nil, &FirstBootBootstrapError{Op: "enumerate admin login factors", Cause: err}
	}
	const subject = "admin"
	var certPEM, keyPEM []byte
	if len(deps.AdminCSRPEM) > 0 && deps.Signer != nil {
		certPEM, err = deps.Signer.SignAdminCSR(ctx, tenantID, subject, deps.AdminCSRPEM)
	} else {
		certPEM, keyPEM, err = deps.CA.GenerateAdminCert(ctx, tenantID, subject)
	}
	if err != nil {
		return nil, &FirstBootBootstrapError{Op: "reissue admin certificate", Cause: err}
	}
	cert, err := parseCertLoginPEM(certPEM)
	if err != nil {
		return nil, &FirstBootBootstrapError{Op: "parse reissued admin certificate", Cause: err}
	}
	thumbprint := qrdbsdk.ComputeSPKIThumbprint(cert)
	// A reissue over the same key keeps its factor, as the superseded-factor
	// sweep does; a new key retires the bound one before the rebind. The
	// successor factor is enrolled first so the bound factor is never the
	// admin's last: qrdb disables a user whose last factor is force-removed.
	// enrollFirstBootAdminCert's later Enroll of the same cert is idempotent.
	if boundThumbprint != "" && boundThumbprint != thumbprint {
		if err := enrollAdminCertLoginFactor(ctx, c, tenantID, userID, cert, adminCertBindingSourceFirstBoot); err != nil {
			return nil, &FirstBootBootstrapError{Op: "enroll reissued admin mtls login factor", Cause: err}
		}
		if err := c.certLoginFactors.RevokeBoundCertFactor(qrdbsdk.ContextWithTenant(ctx, tenantID), userID, boundThumbprint); err != nil {
			return nil, &FirstBootBootstrapError{Op: "revoke the bound admin login factor", Cause: err}
		}
	}
	if _, err := c.identityStore.UpdateUser(ctx, tenantID, userID, iam.UpdateUserOptions{
		SPKICertThumbprint: &thumbprint,
	}); err != nil {
		return nil, &FirstBootBootstrapError{Op: "bind reissued admin certificate", Cause: err}
	}
	result.AdminCertPEM = certPEM
	result.AdminKeyPEM = keyPEM
	result.AdminCertThumbprint = thumbprint
	s.logger.Warnf("First-boot re-entry: admin %d existed without a delivered credential; reissued its certificate (SPKI thumbprint %s)",
		userID, thumbprint)
	return sweep, nil
}

// enrollFirstBootAdminCert enrolls the certificate first-boot issued as an mtls
// login factor. It is a no-op when no certificate was issued (no CA wired, or
// an idempotent re-run where the admin already existed). It then revokes the
// factors earlier boots enrolled for superseded first-boot certificates, from
// sweep when reissueAdminCredentialOnReEntry prepared one.
func (s *Server) enrollFirstBootAdminCert(
	ctx context.Context,
	c *iamComponents,
	tenantID string,
	userID uint64,
	result *qrdbsdk.FirstBootResult,
	sweep *iam.SupersededCertSweep,
) error {
	if result == nil || len(result.AdminCertPEM) == 0 {
		return nil
	}
	cert, err := parseCertLoginPEM(result.AdminCertPEM)
	if err != nil {
		return &FirstBootBootstrapError{Op: "parse issued admin certificate", Cause: err}
	}
	if err := enrollAdminCertLoginFactor(ctx, c, tenantID, userID, cert, adminCertBindingSourceFirstBoot); err != nil {
		return &FirstBootBootstrapError{Op: "enroll admin mtls login factor", Cause: err}
	}
	// A re-entered bootstrap reissued the credential: the factor an earlier
	// boot enrolled for the previous certificate must not keep logging in.
	// The sweep enumerates the admin's factors strictly and fails closed when
	// it cannot (go-quicbaas#2992), stopping the boot before the grant. A boot
	// that created the admin skips it: a user this run created has no factor
	// an earlier boot enrolled.
	if !result.AdminCreated {
		tctx := qrdbsdk.ContextWithTenant(ctx, tenantID)
		var err error
		if sweep != nil {
			err = sweep.Revoke(tctx, cert)
		} else {
			err = c.certLoginFactors.RevokeSupersededCertFactors(tctx, userID, cert, adminCertBindingSourceFirstBoot)
		}
		if err != nil {
			return &FirstBootBootstrapError{Op: "revoke superseded admin login factors", Cause: err}
		}
	}
	// go-quicbaas#2132: the issued cert logs in only if mtls is a permitted method.
	if _, err := c.identityStore.PermitCertificateLogin(ctx, tenantID, userID); err != nil {
		return &FirstBootBootstrapError{Op: "permit admin certificate login", Cause: err}
	}
	s.logger.Infof("Bootstrap admin %d enrolled with mTLS certificate (SPKI thumbprint %s)",
		userID, result.AdminCertThumbprint)
	return nil
}

// adminCertRecoveryPendingError reports that a first boot without a
// certificate authority re-entered while a first-boot certificate login
// factor of the admin, other than the one bound to the admin, is still
// active: an earlier boot reissued the certificate and its superseded-factor
// sweep did not complete. Only a boot with the CA can finish that recovery.
type adminCertRecoveryPendingError struct {
	userID   uint64
	factorID string
}

// Error implements error.
func (e *adminCertRecoveryPendingError) Error() string {
	return "first boot: admin " + strconv.FormatUint(e.userID, 10) +
		" still has superseded certificate login factor " + e.factorID +
		" from an incomplete credential reissue; restart with the certificate authority to finish it"
}

// adminCredentialNotDeliveredError reports that a first boot without a
// certificate authority re-entered while the certificate bound to the admin
// has no record of having been delivered: an earlier boot stopped after it
// bound the certificate and before the operator had its key.
type adminCredentialNotDeliveredError struct {
	userID uint64
}

// Error implements error.
func (e *adminCredentialNotDeliveredError) Error() string {
	return "first boot: the certificate bound to admin " + strconv.FormatUint(e.userID, 10) +
		" has no delivery record; restart with the certificate authority to reissue it"
}

// refuseCALessReEntryWhileRecoveryPending stops a re-entered first boot that
// has no certificate authority while an earlier boot's certificate recovery
// is pending (go-quicbaas#2992). Without a CA nothing is issued, so
// enrollFirstBootAdminCert sweeps nothing and the grant would otherwise
// proceed while a superseded factor may still log in.
//
// Recovery is pending when a strict enumeration of the admin's factors either
// fails or finds an active first-boot mtls factor that is not the one bound to
// the admin. An admin with an empty binding is not exempt: no factor matches
// an empty binding, so any active first-boot mtls factor refuses.
//
// An admin with an empty binding and no active factor at all is the deployment
// that never issued a certificate. Nothing can log in as it, so it needs no
// enumeration and is not affected. That answer comes from the store's own
// fail-closed check, and a check that is missing or fails refuses. On a store
// with no strict enumeration, an admin with an empty binding and any active
// factor is therefore refused.
//
// A bound certificate must also have reached the operator. Either the operator
// supplied it (an active mtls factor of another binding source carries its
// key), or the delivery record names it. With neither, an earlier boot stopped
// between the binding and the delivery, and the grant would go to an admin
// whose key nobody holds.
func refuseCALessReEntryWhileRecoveryPending(
	ctx context.Context,
	c *iamComponents,
	deps *qrdbsdk.FirstBootDependencies,
	tenantID string,
	userID uint64,
	boundThumbprint string,
	result *qrdbsdk.FirstBootResult,
) error {
	if deps == nil || deps.CA != nil {
		return nil
	}
	if result != nil && (result.AdminCreated || len(result.AdminCertPEM) > 0) {
		return nil
	}
	const op = "verify superseded admin login factors"
	tctx := qrdbsdk.ContextWithTenant(ctx, tenantID)
	if boundThumbprint == "" {
		active, err := c.certLoginFactors.HasActiveFactor(tctx, userID)
		if err != nil {
			return &FirstBootBootstrapError{Op: op, Cause: err}
		}
		if !active {
			return nil
		}
	}
	factors, err := c.certLoginFactors.ListStrict(tctx, userID)
	if err != nil {
		return &FirstBootBootstrapError{Op: op, Cause: err}
	}
	for _, f := range factors {
		if f == nil || !f.IsActive() || f.Type != qrdbsdk.AuthFactorMTLS || f.UserID != userID || f.Metadata["binding_source"] != adminCertBindingSourceFirstBoot {
			continue
		}
		if len(f.SPKICredential) > 0 && base64.RawURLEncoding.EncodeToString(f.SPKICredential) == boundThumbprint {
			continue
		}
		return &FirstBootBootstrapError{Op: op, Cause: &adminCertRecoveryPendingError{userID: userID, factorID: f.ID}}
	}
	if boundThumbprint == "" || operatorSuppliedCert(factors, userID, boundThumbprint) {
		return nil
	}
	delivered, err := firstBootCredentialDelivered(ctx, c.firstBootClaims, userID, boundThumbprint)
	if err != nil {
		return &FirstBootBootstrapError{Op: op, Cause: err}
	}
	if !delivered {
		return &FirstBootBootstrapError{Op: op, Cause: &adminCredentialNotDeliveredError{userID: userID}}
	}
	return nil
}

// operatorSuppliedCert reports whether factors hold an active mtls factor of
// userID for the certificate key with thumbprint that first boot did not
// issue. A factor that names no binding source proves nothing.
func operatorSuppliedCert(factors []*qrdbsdk.AuthFactor, userID uint64, thumbprint string) bool {
	for _, f := range factors {
		if f == nil || !f.IsActive() || f.Type != qrdbsdk.AuthFactorMTLS || f.UserID != userID || len(f.SPKICredential) == 0 {
			continue
		}
		source := f.Metadata["binding_source"]
		if source == "" || source == adminCertBindingSourceFirstBoot {
			continue
		}
		if base64.RawURLEncoding.EncodeToString(f.SPKICredential) == thumbprint {
			return true
		}
	}
	return false
}

// adminEnrollmentBanner carries the operator-facing result of first-boot admin
// enrollment: where the issued material landed and how the admin authenticates.
type adminEnrollmentBanner struct {
	// CertPath is the file the issued admin certificate was written to. Empty
	// when no certificate was issued.
	CertPath string

	// KeyPath is the file the admin private key was written to. Empty for the
	// CSR-sign path (the admin already holds the key) and when no certificate
	// was issued.
	KeyPath string

	// Thumbprint is the canonical SPKI thumbprint bound to the admin user.
	Thumbprint string
}

// writeAdminBundle persists the certificate (and, for the
// generate-and-distribute path, the private key) first-boot issued into
// <data-dir>/admin so the operator can collect it. It returns the banner
// describing what was written; when no certificate was issued the banner is
// empty and nothing is written. A bundle without a private key (the CSR-sign
// and adopted-certificate paths) removes any admin.key an earlier
// generated-key boot left in the directory, so a retry never publishes the new
// certificate beside an obsolete key; a failure to remove it fails the boot
// before the grant.
func (s *Server) writeAdminBundle(result *qrdbsdk.FirstBootResult) (adminEnrollmentBanner, error) {
	var banner adminEnrollmentBanner
	if result == nil || len(result.AdminCertPEM) == 0 {
		return banner, nil
	}
	banner.Thumbprint = result.AdminCertThumbprint

	// Refuse to write anywhere but the configured data dir. With an empty
	// DataDir, filepath.Join would yield the RELATIVE path "admin", dropping the
	// admin private key into whatever the process CWD happens to be — the source
	// tree in development. Fail closed instead; the certificate is already bound
	// to the admin, so the operator can re-issue rather than hunt for a key in an
	// unexpected directory.
	if s.config.Storage.DataDir == "" {
		return banner, &FirstBootBootstrapError{
			Op:    "write admin bundle",
			Cause: ErrNoDataDirForAdminBundle,
		}
	}

	dir := filepath.Join(s.config.Storage.DataDir, adminBundleDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return banner, &FirstBootBootstrapError{Op: "create admin bundle dir " + dir, Cause: err}
	}

	certPath := filepath.Join(dir, adminCertFileName)
	if err := os.WriteFile(certPath, result.AdminCertPEM, 0o600); err != nil {
		return banner, &FirstBootBootstrapError{Op: "write " + certPath, Cause: err}
	}
	banner.CertPath = certPath

	// AdminKeyPEM is nil for the CSR-sign path (Path B) and for an adopted
	// certificate (Path C) — the admin kept their key and there is nothing here
	// to distribute. On Path A it holds the keypair go-xkms generated. A
	// keyless bundle removes the key an earlier generated-key boot wrote, which
	// no longer matches admin.crt.
	keyPath := filepath.Join(dir, adminKeyFileName)
	if len(result.AdminKeyPEM) == 0 {
		if err := os.Remove(keyPath); err != nil && !os.IsNotExist(err) {
			return banner, &FirstBootBootstrapError{Op: "remove stale " + keyPath, Cause: err}
		}
	}
	if len(result.AdminKeyPEM) > 0 {
		if err := os.WriteFile(keyPath, result.AdminKeyPEM, 0o600); err != nil {
			return banner, &FirstBootBootstrapError{Op: "write " + keyPath, Cause: err}
		}
		banner.KeyPath = keyPath
	}
	return banner, nil
}

// firstBootLeaderWait bounds how long firstBootBootstrap waits for the raft
// shard to elect a leader before giving up. In a fresh cluster IAM init runs
// before consensus, so the bootstrap must wait for leadership; a healthy
// cluster elects within seconds, and an unhealthy one falls through to the
// bootstrap failure after the deadline — which now refuses the boot, because a
// node that cannot read its own admin assignments cannot establish that anyone
// can administer it.
const firstBootLeaderWait = 90 * time.Second

// waitForAdminAssignmentsCheck lists the SUPER-ADMIN assignments, retrying
// while the read fails because the raft shard has no leader yet (the canonical
// "not leader, leader unknown" startup condition). It returns the assignments
// once a leader serves the read, the last error after firstBootLeaderWait
// elapses, or ctx.Err() if the context is cancelled. Using the read itself as
// the readiness probe means no separate leadership API is required, and once it
// succeeds the follow-on bootstrap writes commit against the same leader.
func (s *Server) waitForAdminAssignmentsCheck(ctx context.Context, c *iamComponents) ([]*iam.AdminAssignment, error) {
	// The first-boot administrator lives in the system tenant (#357).
	ctx = tenantctx.WithTenant(ctx, qrdbsdk.SystemTenantID)
	deadline := time.Now().Add(firstBootLeaderWait)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		assignments, err := c.adminManager.ListAssignments(tenantctx.WithSystem(ctx), iam.ListAdminAssignmentsOptions{
			ActiveOnly: true,
			// UNLIMITED, and filtered to the role first-boot grants.
			//
			// This read used to carry Limit: 1 because its only consumer was a
			// count. hasSystemAdministrator asks a question of the assignments
			// themselves, and a truncated page can answer it WRONGLY: with one
			// row returned, an orphaned or tenant-scoped grant that happened to
			// sort first would hide a real administrator and send an already
			// bootstrapped node back through first-boot. The storage scans every
			// assignment and filters in memory either way, so the page limit
			// bought nothing and could only mislead.
			AdminRole: iam.AdminRoleSuperAdmin,
		})
		if err == nil {
			return assignments, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

// ErrCertPEMEmpty indicates the certificate PEM input is empty.
var ErrCertPEMEmpty = errors.New("cert pem: empty input")

// ErrCertPEMNoBlock indicates the certificate PEM input has no PEM block.
var ErrCertPEMNoBlock = errors.New("cert pem: no PEM block")

// CertPEMParseError indicates the certificate PEM body could not be
// parsed into an X.509 certificate.
type CertPEMParseError struct {
	Reason string
}

// Error implements the error interface.
func (e *CertPEMParseError) Error() string {
	return "cert pem: parse failed: " + e.Reason
}

// parseCertLoginPEM decodes the single PEM-encoded certificate an admin binding
// path was handed. The binding needs the parsed certificate itself — not just a
// digest — because the mtls login factor is enrolled from both the certificate
// DER and its SubjectPublicKeyInfo.
func parseCertLoginPEM(certPEM []byte) (*x509.Certificate, error) {
	if len(certPEM) == 0 {
		return nil, ErrCertPEMEmpty
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return nil, ErrCertPEMNoBlock
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, &CertPEMParseError{Reason: err.Error()}
	}
	return cert, nil
}

// bindAdminPIVCert reads a PEM-encoded client certificate from path, enrolls it
// as an mtls login factor, binds its thumbprints to the bootstrap admin user,
// and transitions the user to active. Used by the non-interactive
// pre-provisioned bootstrap (auth.bootstrap_admin_piv_cert_path).
//
// The factor enrollment comes FIRST — see enrollAdminCertLoginFactor for the
// ordering rationale. Without it the certificate authenticates the TLS handshake
// but `quicbaas auth login --method mtls` fails FinishLogin with
// "factor not found", because the login ceremony resolves qrdb's UserAuthFactor
// store rather than the user-side thumbprint index written below.
func bindAdminPIVCert(ctx context.Context, c *iamComponents, tenantID string, userID uint64, path string) error {
	certPEM, err := os.ReadFile(path)
	if err != nil {
		return &PIVBootstrapError{Op: "read PIV cert", Path: path, Cause: err}
	}
	cert, err := parseCertLoginPEM(certPEM)
	if err != nil {
		// Distinguish "this file is not PEM at all" from "the PEM body is not a
		// certificate" so the operator knows which half of the input is wrong.
		if errors.Is(err, ErrCertPEMEmpty) || errors.Is(err, ErrCertPEMNoBlock) {
			return &PIVBootstrapError{Op: "decode PIV cert PEM", Path: path, Cause: err}
		}
		return &PIVBootstrapError{Op: "parse PIV cert", Path: path, Cause: err}
	}

	if err := enrollAdminCertLoginFactor(ctx, c, tenantID, userID, cert, adminCertBindingSourceBootstrap); err != nil {
		return &PIVBootstrapError{Op: "enroll bootstrap admin mtls login factor", Path: path, Cause: err}
	}

	// Bind BOTH thumbprints, exactly as the interactive PIV activation path
	// does (see pkg/iam/piv.go): the canonical SPKI thumbprint that qrdb's
	// UserByCertThumbprint index resolves and survives renewal with the same
	// key, plus the legacy hex digest of the certificate DER, which the same
	// qrdb index resolves.
	thumbprints := []string{
		qrdbsdk.ComputeSPKIThumbprint(cert),
		xkmssdk.PIVThumbprintSHA256(cert),
	}
	active := iam.LifecycleActive
	if _, err := c.identityStore.UpdateUser(ctx, tenantID, userID, iam.UpdateUserOptions{
		Lifecycle:          &active,
		PIVCertThumbprints: &thumbprints,
	}); err != nil {
		return &PIVBootstrapError{Op: "update bootstrap admin with PIV thumbprint", Path: path, Cause: err}
	}

	// The certificate is how this admin logs in, so the account's
	// permitted-method policy must say so: the certificate login checks it for
	// mtls, and CreateUser left the webauthn default (go-quicbaas#1727).
	if _, err := c.identityStore.PermitCertificateLogin(ctx, tenantID, userID); err != nil {
		return &PIVBootstrapError{Op: "permit bootstrap admin certificate login", Path: path, Cause: err}
	}
	return nil
}

// Admin certificate binding provenance recorded on the enrolled login factor.
const (
	// adminCertBindingSourceBootstrap marks the non-interactive
	// auth.bootstrap_admin_piv_cert_path binding.
	adminCertBindingSourceBootstrap = "bootstrap_admin_cert"

	// adminCertBindingSourceFirstBoot marks the certificate qrdb's first-boot
	// issued (generate-and-distribute) or CSR-signed for the platform admin.
	adminCertBindingSourceFirstBoot = "first_boot_admin_cert"

	// adminCertBindingSourceTenantProvision marks the certificate tenant
	// provisioning CSR-signed for a new tenant's admin.
	adminCertBindingSourceTenantProvision = "tenant_provision_admin_cert"
)

// AdminCertFactorUnavailableError reports that an admin certificate binding was
// attempted before the components that make the certificate usable for login
// were wired. It fails the binding closed: silently skipping the enrollment is
// exactly the split-store defect that made a bound certificate unable to log in.
type AdminCertFactorUnavailableError struct {
	// Component names the missing dependency.
	Component string
}

// Error implements the error interface.
func (e *AdminCertFactorUnavailableError) Error() string {
	if e == nil || e.Component == "" {
		return "admin cert binding: login factor enrollment is unavailable"
	}
	return "admin cert binding: login factor enrollment is unavailable: " + e.Component + " is not wired"
}

// enrollAdminCertLoginFactor enrolls the admin certificate as an mtls auth
// factor in qrdb's UserAuthFactor store — the store go-qrdb's LoginResolver
// reads through LookupByCredentialKey. This is what makes a bound certificate
// resolvable by `quicbaas auth login --method mtls`; the user-side PIV
// thumbprint index the callers write afterwards serves a DIFFERENT lookup (the
// REST PIV login handler's user resolution).
//
// ORDERING (deliberate): callers enroll the factor BEFORE persisting the
// binding, so a failure leaves nothing written and the operator sees a clean
// no-op. Binding first and compensating on failure was rejected because undoing
// a factor requires a FORCE removal, which qrdb escalates into disabling the
// user when it is their last active factor — a destructive action to take on a
// bootstrap error path. See pkg/iam/cert_login_factor.go.
func enrollAdminCertLoginFactor(
	ctx context.Context,
	c *iamComponents,
	tenantID string,
	userID uint64,
	cert *x509.Certificate,
	source string,
) error {
	if c == nil {
		return &AdminCertFactorUnavailableError{Component: "certificate login factor enroller"}
	}
	return enrollCertLoginFactor(ctx, c.certLoginFactors, tenantID, userID, cert, source)
}

// enrollCertLoginFactor enrolls cert as userID's mtls login factor through
// enroller, recording tenantID and source as the factor's provenance. The
// factor store routes by the context tenant, which the caller's
// pre-authentication context need not carry, so tenantID is bound into it.
func enrollCertLoginFactor(
	ctx context.Context,
	enroller *iam.CertLoginFactorEnroller,
	tenantID string,
	userID uint64,
	cert *x509.Certificate,
	source string,
) error {
	if enroller == nil {
		return &AdminCertFactorUnavailableError{Component: "certificate login factor enroller"}
	}
	_, err := enroller.Enroll(qrdbsdk.ContextWithTenant(ctx, tenantID), iam.CertLoginFactorEnrollment{
		UserID:      userID,
		Certificate: cert,
		Label:       adminCertFactorLabel(cert),
		Metadata:    adminCertFactorMetadata(tenantID, userID, source, cert),
	})
	return err
}

// adminCertFactorLabel derives the operator-visible factor label from the bound
// certificate's subject, falling back to a generic label for a certificate with
// no common name.
func adminCertFactorLabel(cert *x509.Certificate) string {
	if cn := cert.Subject.CommonName; cn != "" {
		return "admin certificate (" + cn + ")"
	}
	return "admin certificate"
}

// adminCertFactorMetadata projects the non-secret binding provenance onto the
// factor record: which binding path created it, the owning tenant and broker
// user, and the certificate's subject / serial / expiry. It never carries key
// material.
func adminCertFactorMetadata(tenantID string, userID uint64, source string, cert *x509.Certificate) map[string]string {
	return map[string]string{
		"binding_source": source,
		"tenant_id":      tenantID,
		"broker_user_id": strconv.FormatUint(userID, 10),
		"cert_subject":   cert.Subject.String(),
		"cert_serial":    cert.SerialNumber.String(),
		"cert_not_after": cert.NotAfter.UTC().Format(time.RFC3339),
	}
}

// PIVBootstrapError reports failures binding a PIV certificate to the
// bootstrap admin during non-interactive cluster initialization.
type PIVBootstrapError struct {
	Op    string
	Path  string
	Cause error
}

func (e *PIVBootstrapError) Error() string {
	if e.Cause != nil {
		return e.Op + " " + e.Path + ": " + e.Cause.Error()
	}
	return e.Op + " " + e.Path
}

func (e *PIVBootstrapError) Unwrap() error { return e.Cause }

// writeFirstBootBanner writes the admin enrollment banner to w. Extracted for
// testability.
//
// Admin enrollment is cert-based: first-boot already issued (or CSR-signed) the
// platform admin certificate and bound its SPKI thumbprint to the admin user.
// The banner tells the operator where that material is and how to use it. There
// is no invite token and no activation URL — §08 deleted that mechanism.
func writeFirstBootBanner(w interface{ WriteString(string) (int, error) }, b adminEnrollmentBanner) error {
	const sep = "============================================================"
	lines := []string{"", sep, "  FIRST-BOOT COMPLETE: platform admin created."}

	if b.CertPath == "" {
		lines = append(lines,
			"",
			"  No certificate authority was available, so NO admin certificate",
			"  was issued. Enable TLS (or supply an external CA) and restart, or",
			"  pre-provision one via auth.bootstrap_admin_piv_cert_path.",
		)
	} else {
		lines = append(lines,
			"",
			"  Admin mTLS certificate:",
			"        "+b.CertPath,
		)
		if b.KeyPath != "" {
			lines = append(lines,
				"  Admin private key (generate-and-distribute path):",
				"        "+b.KeyPath,
				"",
				"  Copy BOTH files to the administrator's workstation over a secure",
				"  channel and DELETE them from this host. To keep the private key",
				"  off this host entirely, use the CSR-sign path instead: set",
				"  auth.bootstrap_admin_csr_path to an admin-supplied CSR.",
			)
		} else {
			lines = append(lines,
				"",
				"  The private key never reached this host (CSR-sign path). Give the",
				"  certificate above to the administrator who holds the key.",
			)
		}
		lines = append(lines,
			"",
			"  Bound SPKI thumbprint: "+b.Thumbprint,
			"",
			"  Authenticate with:",
			"        quicbaas auth login --method mtls",
		)
	}

	lines = append(lines,
		"",
		"  This banner appears only on first boot.",
		sep,
		"",
	)
	if _, err := w.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		return &FirstBootBootstrapError{Op: "write enrollment banner", Cause: err}
	}
	return nil
}

// getIssuerURL constructs the canonical external URL for this server — the
// single source of truth shared by the OIDC issuer claim, the first-boot
// activation banner, and the WebAuthn relying-party defaults.
//
// Loopback bind hosts (the empty / wildcard bind address and the IPv4/IPv6
// loopback literals) are canonicalised to "localhost" rather than an IP
// literal. This is mandated by the WebAuthn specification: the RP ID derived
// from this URL must be a registrable domain, and browsers reject IP literals
// as invalid domains. Binding still happens on the configured Server.Host;
// only the externally advertised URL is normalised.
func (s *Server) getIssuerURL() string {
	return issuerURLFromConfig(s.config)
}

// iamComponentsGetter is an internal interface for accessing IAM components
// from the QuicBaaS service. Implementations that support IAM should implement
// this interface to provide component access for gRPC service registration.
type iamComponentsGetter interface {
	GetTenantManager(ctx context.Context) (iam.TenantManager, error)
	GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	GetAppManager(ctx context.Context) (*iam.AppManager, error)
	GetAdminManager(ctx context.Context) (*iam.AdminManager, error)
	GetGDPRManager(ctx context.Context) (*iam.GDPRManager, error)
	GetFederationManager(ctx context.Context) (iam.FederationManager, error)
	GetMFAManager(ctx context.Context) (service.MFAManager, error)
	GetWebAuthnManager(ctx context.Context) (service.WebAuthnManager, error)
	GetAuditLogger(ctx context.Context) (iam.AuditLogger, error)
	GetSessionStorage(ctx context.Context) (iam.SessionStorage, error)
	GetInviteStore(ctx context.Context) (iam.InviteStore, error)
}

// inviteOrigin is the origin activation links are built under: the first
// configured WebAuthn origin, else the one derived from the issuer URL. It is
// the origin the relying party accepts a ceremony from, so a link built under
// any other loads and then fails at the authenticator. Empty when neither
// yields one; links are then left unset rather than wrong.
func (s *Server) inviteOrigin() string {
	if origins := s.config.IAM.WebAuthn.RPOrigins; len(origins) > 0 {
		return origins[0]
	}
	_, origin, err := webauthnDefaultsFromIssuer(s.getIssuerURL())
	if err != nil {
		s.logger.WithError(err).Warn("No WebAuthn origin for invite links; gRPC CreateUser returns no invite_url")
		return ""
	}
	return origin
}

// tenantProvisionerGetter is the optional capability that exposes the
// control-plane tenant provisioner to the gRPC IAM adapter.
type tenantProvisionerGetter interface {
	GetTenantProvisioner(ctx context.Context) (service.TenantProvisioner, error)
}

// inviteActivationGetter is the optional capability that exposes the invite
// activation service to the gRPC IAM adapter.
type inviteActivationGetter interface {
	InviteActivation() service.InviteActivationService
}

// registerIAMService registers IAM-related gRPC services with the gRPC server.
// It retrieves IAM components from the QuicBaaS service via the iamComponentsGetter
// interface. It builds the MFA server locally and registers the host-built
// IAM, Federation, PEP, Session and Audit servers the node also mounts.
func (s *Server) registerIAMService(grpcServer *ggrpc.Server) {
	if s.quicBaaSService == nil {
		return
	}

	getter, ok := s.quicBaaSService.(iamComponentsGetter)
	if !ok {
		s.logger.Debug("QuicBaaS service does not implement iamComponentsGetter, skipping IAM gRPC registration")
		return
	}

	iamServer := s.buildIAMServer(getter)
	if iamServer == nil {
		return
	}
	iampb.RegisterIAMServiceServer(grpcServer, iamServer)
	s.logger.Info("Registered IAM gRPC service")

	ctx := context.Background()
	_, err := getter.GetPolicyEngine(ctx)
	if err != nil {
		s.logger.WithError(err).Warn("Failed to get policy engine, skipping the remaining IAM gRPC registrations")
		return
	}

	// Register Federation service if available. The Unix listener starts
	// after startService has attached IAM, so the shared servers are built
	// here over the real components; if IAM is not ready, neither host
	// service is registered rather than one over missing components.
	host, err := s.hostGRPCServers()
	if err != nil {
		s.logger.WithError(err).Warn("Federation and Session gRPC services are not registered on the Unix socket")
	}
	if host.Federation != nil {
		iampb.RegisterFederationServiceServer(grpcServer, host.Federation)
		s.logger.Info("Registered Federation gRPC service")
	}

	// Register MFA service if available
	mfaMgr, _ := getter.GetMFAManager(ctx)
	if mfaMgr != nil {
		mfaAdapter := grpcapi.NewMFAServiceAdapter(mfaMgr)
		if mfaAdapter != nil {
			mfaServer := grpcapi.NewMFAServer(mfaAdapter, s.logger)
			iampb.RegisterMFAServiceServer(grpcServer, mfaServer)
			s.logger.Info("Registered MFA gRPC service")
		}
	}

	// Register PEP service: the same instance the node mounts (see
	// buildPEPServer).
	if host.PEP != nil {
		iampb.RegisterPEPServiceServer(grpcServer, host.PEP)
		s.logger.Info("Registered PEP gRPC service")
	}
	if host.PolicyDocuments != nil {
		pb.RegisterPolicyDocumentServiceServer(grpcServer, host.PolicyDocuments)
		s.logger.Info("Registered policy documents gRPC service")
	}

	// Register Session service (in-memory storage fallback: see
	// buildSessionServer)
	if host.Session != nil {
		iampb.RegisterSessionServiceServer(grpcServer, host.Session)
		s.logger.Info("Registered Session gRPC service")
	}

	// Register Audit service: the same instance the node mounts (see
	// buildAuditServer).
	if host.Audit != nil {
		iampb.RegisterAuditServiceServer(grpcServer, host.Audit)
		s.logger.Info("Registered Audit gRPC service")
	}
}

// buildIAMServer builds the IAMService server over the IAM components the
// getter resolves. registerIAMService registers it on the legacy Unix
// listener, and buildHostGRPCServers hands it to the API module, so the
// node's Unix and TCP servers serve IAMService under network serving too.
// It returns nil when a core component is unavailable.
func (s *Server) buildIAMServer(getter iamComponentsGetter) iampb.IAMServiceServer {
	ctx := context.Background()

	// Retrieve core IAM components
	tenantMgr, err := getter.GetTenantManager(ctx)
	if err != nil {
		s.logger.WithError(err).Warn("Failed to get tenant manager, skipping IAM gRPC registration")
		return nil
	}

	identityStore, err := getter.GetIdentityStore(ctx)
	if err != nil {
		s.logger.WithError(err).Warn("Failed to get identity store, skipping IAM gRPC registration")
		return nil
	}

	policyEngine, err := getter.GetPolicyEngine(ctx)
	if err != nil {
		s.logger.WithError(err).Warn("Failed to get policy engine, skipping IAM gRPC registration")
		return nil
	}

	appManager, err := getter.GetAppManager(ctx)
	if err != nil {
		s.logger.WithError(err).Warn("Failed to get app manager, skipping IAM gRPC registration")
		return nil
	}

	// Retrieve optional components
	adminManager, _ := getter.GetAdminManager(ctx)
	gdprManager, _ := getter.GetGDPRManager(ctx)

	// Create the IAM gRPC service adapter
	iamAdapter := grpcapi.NewIAMServiceAdapter(tenantMgr, identityStore, policyEngine, appManager, adminManager, gdprManager)
	// WebAuthn credential administration over gRPC (and the Unix socket that
	// delegates to it). The service is built from the components already
	// resolved here so gRPC runs the SAME user-id-to-email translation REST,
	// the embedded transport and MCP do; a nil WebAuthn manager makes the
	// verbs report unavailable rather than misresolve.
	webauthnMgr, _ := getter.GetWebAuthnManager(ctx)
	iamAdapter.SetWebAuthnCredentials(
		service.NewWebAuthnCredentialServiceFor(identityStore, webauthnMgr))
	// Control-plane tenant provisioning: the same provisioner the service
	// layer hands REST, MCP and the embedded transport.
	if pg, ok := getter.(tenantProvisionerGetter); ok {
		provisioner, err := pg.GetTenantProvisioner(ctx)
		if err != nil {
			s.logger.WithError(err).Warn("Tenant provisioner unavailable; gRPC ProvisionTenant will report it unconfigured")
		}
		iamAdapter.SetTenantProvisioner(provisioner)
	}
	// CreateUser issues activation invites from the same store REST and the
	// activation endpoints use. Without one, a pending create is refused as
	// unavailable rather than leaving an account nothing can activate.
	inviteStore, err := getter.GetInviteStore(ctx)
	if err != nil {
		s.logger.WithError(err).Warn("Invite store unavailable; gRPC CreateUser refuses pending users")
	}
	iamAdapter.SetInviteStore(inviteStore)
	// The public invite activation verbs redeem through the same service
	// REST and the embedded transport use.
	if ag, ok := s.quicBaaSService.(inviteActivationGetter); ok {
		iamAdapter.SetInviteActivation(ag.InviteActivation())
	}
	iamServer := grpcapi.NewIAMServer(iamAdapter, s.logger)
	iamServer.SetInviteOrigin(s.inviteOrigin())
	// UpdateUser asks this validator for roles:assign when a request names
	// roles, on every gRPC listener. Without it such requests are refused.
	if validator, err := s.buildPlatformValidator(ctx); err != nil {
		s.logger.WithError(err).Warn("IAM gRPC role assignment disabled: platform-token validator unavailable")
	} else {
		iamServer.SetRoleAuthorizer(validator)
	}
	// The deletion RPCs record the caller's own account as the actor, so they
	// resolve it the way the REST routes do; without a resolver they refuse.
	if callers, ok := s.quicBaaSServiceRef().(service.CallerAccountResolver); ok {
		iamServer.SetCallerAccounts(callers)
	} else {
		s.logger.Warn("QuicBaaS service does not resolve caller accounts; gRPC deletion RPCs will refuse every caller")
	}
	// The handler's argument check is asked with the same stored-user identity
	// as the gate, so both decisions see the same roles and attributes.
	iamServer.SetArgumentAuthorizer(s.grpcArgumentAuthorizer)
	return iamServer
}

// OrchestratorDaemonClientAppName is the fixed OAuth2 application name the
// central uses for its own outbound calls to remote fleet node daemons. The name
// is stable across restarts so the app is created once per data directory.
const OrchestratorDaemonClientAppName = "quicbaas-orchestrator-daemon-client"

// ensureOrchestratorDaemonClient ensures the central's well-known OAuth2
// application for daemon dispatch exists. Idempotent across restarts: on
// the first start it creates the app via AppManager.RegisterApp and caches
// the plaintext client_secret to disk under the data directory; on
// subsequent starts the cached credentials are returned without creating a
// duplicate app.
//
// Storing the client_secret on the local filesystem is acceptable here
// because (a) it lives alongside the CA root key which is at least as
// sensitive, (b) the permissions are 0600, and (c) it never transits the
// network — the central uses it to sign requests to daemons, which the
// daemons validate against their own knowledge of the central's OIDC issuer.
func (s *Server) ensureOrchestratorDaemonClient(ctx context.Context, appManager *iam.AppManager) (*OrchestratorDaemonClient, error) {
	path := filepath.Join(s.config.Storage.DataDir, "orchestrator_daemon_client.json")

	// The dispatch client's grant: the three service-surface scopes a remote
	// daemon's gRPC spawn server checks on every inbound RPC. It is a grant,
	// not a label — the token the central presents carries exactly what this
	// application record holds (go-quicbaas#653) — and it is the whole of the
	// central's authority AS A CLIENT of its own fleet. It confers nothing on
	// the control plane, where the central acts under its own identity.
	scopes := iam.DefaultFleetRuntimeScopes()

	// Fast path: credentials already cached on disk. Trust the cache — on a
	// corrupted file we re-bootstrap which is cheap. The cache short-circuits
	// creation, so converge the grant here too: an application registered by a
	// build that had no grants would otherwise keep its cached secret forever
	// and never acquire one, leaving the fleet undispatchable after upgrade.
	if existing, err := readOrchestratorDaemonClient(path); err == nil && existing != nil {
		if appManager != nil {
			if _, grantErr := appManager.GrantScopes(ctx, existing.TenantID, existing.ClientID, scopes); grantErr != nil {
				return nil, &ServerCauseError{Message: "ensureOrchestratorDaemonClient: converge grant", Cause: grantErr}
			}
		}
		return existing, nil
	}

	// The orchestrator client is provisioned under the control-plane system
	// tenant (qrdbsdk.SystemTenantID), which qrdb's first-boot always
	// provisions. Dispatching to daemons in other tenants requires a
	// per-tenant client app; see ensureOrchestratorDaemonClientForTenant for
	// that path. The system tenant hosts the orchestrator so the first-start
	// flow works without explicit tenant management; other tenants are
	// created on first dispatch.
	systemTenant := qrdbsdk.SystemTenantID
	app, err := appManager.RegisterApp(ctx, systemTenant, iam.RegisterAppOptions{
		Name:           OrchestratorDaemonClientAppName,
		GrantTypes:     []string{iam.GrantTypeClientCredentials},
		ResponseTypes:  []string{},
		ResourcePrefix: "orchestrator",
		Scopes:         scopes,
	})
	if err != nil {
		// If the app already exists from a prior run but the cache file is
		// gone, we can't recover the plaintext secret (AppManager never
		// stores it). Rotate the secret to get a fresh plaintext.
		if strings.Contains(err.Error(), "already") {
			return nil, &ServerCauseError{Message: fmt.Sprintf("ensureOrchestratorDaemonClient: app %q exists but cache %q is missing — delete the app via `quicbaas iam app delete` and restart to re-bootstrap", OrchestratorDaemonClientAppName, path), Cause: err}
		}
		return nil, &ServerCauseError{Message: "ensureOrchestratorDaemonClient: register app", Cause: err}
	}

	client := &OrchestratorDaemonClient{
		ClientID:     app.ClientID,
		ClientSecret: app.ClientSecret, // plaintext — only visible here
		Scopes:       append([]string(nil), scopes...),
		TenantID:     systemTenant,
	}
	if err := writeOrchestratorDaemonClient(path, client); err != nil {
		return nil, &ServerCauseError{Message: "ensureOrchestratorDaemonClient: persist cache", Cause: err}
	}
	s.logger.Infof("Bootstrapped orchestrator daemon client (app=%q, client_id=%s) — credentials cached at %s",
		OrchestratorDaemonClientAppName, client.ClientID, path)
	return client, nil
}

// readOrchestratorDaemonClient loads cached credentials from disk. Returns
// (nil, nil) when the file is missing; any other read/unmarshal error is
// returned so the caller can log and re-bootstrap.
func readOrchestratorDaemonClient(path string) (*OrchestratorDaemonClient, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var c OrchestratorDaemonClient
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if c.ClientID == "" || c.ClientSecret == "" {
		return nil, errors.New("orchestrator daemon client cache missing required fields")
	}
	return &c, nil
}

// AdminTenantID is the tenant that owns the canonical admin role and the
// bootstrap admin user. qrdb's first-boot seeds the built-in roles and the
// admin user in the system tenant; the broker reconciles against that single
// source of truth rather than minting a parallel admin in another tenant.
var AdminTenantID = qrdbsdk.SystemTenantID

// AdminRoleID is the deterministic, cluster-stable ID of qrdb's canonical
// "admin" role in the system tenant. It is NOT a broker-invented identifier:
// it resolves to the exact role object qrdb's first-boot creates and that the
// qrdb policy decision point resolves to admin permissions. Using qrdb's
// deterministic ID means a token carrying the admin role binds to the same
// role the PDP authorizes against — there is one admin role across the stack,
// never two.
var AdminRoleID = qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameAdmin)

// reconcileAdminRole verifies that qrdb's canonical "admin" role is present and
// addressable in the system tenant after first-boot has run. qrdb's first-boot
// (qrdbsdk.FirstBootInitialize) is the SOLE creator of the built-in admin role;
// this function does NOT mint a second one. It exists so a restart against an
// already-bootstrapped data dir, or a deployment whose first-boot was skipped,
// still surfaces a clear error when the canonical admin role is missing rather
// than silently rendering an empty Roles tab.
//
// Idempotent and read-only on the happy path: when the admin role already
// exists (the normal case) the function is a no-op. A missing role is returned
// as a typed not-found error so the caller can log and re-bootstrap. The role is
// resolved by qrdb's deterministic admin ID.
func reconcileAdminRole(ctx context.Context, identityStore *iam.IdentityStore) error {
	if identityStore == nil {
		return nil
	}
	_, err := identityStore.GetRole(ctx, AdminTenantID, AdminRoleID)
	if err == nil {
		return nil
	}
	// IsRoleNotFound, not errors.Is: errors.Is compares the QBError CODE, so
	// every not-found the role lookup could raise -- an absent tenant, a store
	// answering 404 -- was reported as the canonical admin role being missing,
	// which is the mistake the comment below this one forbids
	// (go-quicbaas#434).
	if iam.IsRoleNotFound(err) {
		// qrdb's first-boot is the sole creator of the admin role under its
		// deterministic id; a not-found here means the canonical admin role is
		// genuinely absent (first-boot skipped or storage wiped).
		return ErrAdminRoleMissing
	}
	// A transport/storage error (e.g. sealed barrier) is not a missing role —
	// surface it verbatim so the caller does not mistake it for a
	// reconciliation gap.
	return err
}

// writeOrchestratorDaemonClient persists the central's daemon-dispatch
// credentials with 0600 permissions via atomic rename.
func writeOrchestratorDaemonClient(path string, c *OrchestratorDaemonClient) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// oidcRotationOp names the hosted OIDC signing key rotation in tenant-binding
// errors.
const oidcRotationOp = "xkms.rotateKey"

// OIDCSigningKeyNotDedicatedError reports a hosted rotation of the OIDC
// signing key by a caller acting for a tenant with no dedicated signing key:
// that tenant's tokens are signed with the platform key, which only the
// system tenant rotates.
type OIDCSigningKeyNotDedicatedError struct {
	TenantID string
}

// Error implements error.
func (e *OIDCSigningKeyNotDedicatedError) Error() string {
	return "server: tenant " + e.TenantID + " has no dedicated oidc signing key to rotate; the platform key rotates only for the system tenant"
}

// ErrorCode classifies the refusal as forbidden.
func (e *OIDCSigningKeyNotDedicatedError) ErrorCode() dberrors.ErrorCode {
	return dberrors.ErrForbidden
}

// OIDCSigningKeyNameError reports a hosted rotation of a key in the OIDC
// signing backend that is not the OIDC signing key.
type OIDCSigningKeyNameError struct {
	KID string
}

// Error implements error.
func (e *OIDCSigningKeyNameError) Error() string {
	return "server: " + e.KID + " names no oidc signing key; the keys in backend " +
		oidcSigningBackendName + " are named " + iam.OIDCSigningKeyCN
}

// ErrorCode classifies the error as invalid input.
func (e *OIDCSigningKeyNameError) ErrorCode() dberrors.ErrorCode {
	return dberrors.ErrInvalidInput
}

// oidcRotationDelegate is the hosted rotation of the replicated OIDC signing
// keys (ruling 725 (b)): it rotates through the signing key manager, which
// takes the cluster rotation lease, the key of the tenant the caller acts
// for: the platform key for the system tenant, a dedicated tenant's own key
// for that tenant. tenants may be nil, when only the platform key exists.
func oidcRotationDelegate(global *iam.SigningKeyManager, tenants *iam.TenantSigningKeyResolver) dbxkms.RotationDelegate {
	return func(ctx context.Context, kid string) (crypto.PrivateKey, error) {
		parts := strings.Split(kid, ":")
		if !strings.EqualFold(strings.TrimSpace(parts[len(parts)-1]), iam.OIDCSigningKeyCN) {
			return nil, &OIDCSigningKeyNameError{KID: kid}
		}
		tenantID, err := tenantctx.FromContext(ctx, oidcRotationOp)
		if err != nil {
			return nil, err
		}
		mgr := global
		if !tenantctx.IsSystem(tenantID) {
			if tenants == nil {
				return nil, &OIDCSigningKeyNotDedicatedError{TenantID: tenantID}
			}
			if mgr, err = tenants.ManagerFor(ctx, tenantID); err != nil {
				return nil, err
			}
			if mgr == tenants.Global() {
				return nil, &OIDCSigningKeyNotDedicatedError{TenantID: tenantID}
			}
		}
		if err := mgr.Rotate(); err != nil {
			return nil, err
		}
		_, signer, _ := mgr.Current()
		if signer == nil {
			return nil, &iam.SigningKeyUnavailableError{}
		}
		return signer, nil
	}
}
