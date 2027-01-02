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
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	xkmscaprovider "github.com/jeremyhahn/go-xkms/pkg/ca/provider"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	qrdbgrpc "github.com/jeremyhahn/go-qrdb/pkg/api/grpc"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	qbsealedwindow "github.com/jeremyhahn/go-quicbaas/pkg/api/sealedwindow"
	"github.com/jeremyhahn/go-quicbaas/pkg/backup"
	"github.com/jeremyhahn/go-quicbaas/pkg/cache"
	"github.com/jeremyhahn/go-quicbaas/pkg/cas"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/cluster"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/messaging"
	"github.com/jeremyhahn/go-quicbaas/pkg/routing"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"

	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
	qbstorage "github.com/jeremyhahn/go-quicbaas/pkg/storage"
	"github.com/jeremyhahn/go-quicbaas/pkg/watchbridge"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// Seam injection points for unit testing.
// NOTE: REST, MCP, and Vector seams are defined in their respective
// conditional compilation files (lifecycle_rest.go, lifecycle_mcp.go,
// lifecycle_vector.go).
var (
	seamMu sync.Mutex // Protects seam variables during testing

	listenFunc = net.Listen
	newGRPCAPI = grpcapi.NewServer
	// additional seams for unit tests.
	grpcStopTimeout  = 10 * time.Second
	grpcGracefulStop = func(s *ggrpc.Server) { s.GracefulStop() }
	grpcForceStop    = func(s *ggrpc.Server) { s.Stop() }
	// Seams for backup, secrets, catalog, and worker constructors.
	newSecretsMgr          = secrets.NewManager
	newCatalogKV           = defaultCatalogKV
	newCatalogStore        = catalog.NewKVStorage
	newCatalogMgr          = catalog.NewCatalogManager
	newBackendMgr          = catalog.NewBackendManager
	newReplicationWorkerFn = catalog.NewReplicationWorker
	newArchiveWorkerFn     = catalog.NewArchiveWorker
	newVerifyWorkerFn      = catalog.NewVerifyWorker
	newRetentionWorkerFn   = catalog.NewRetentionWorker
	closeBackupMgrFn       = func(m *backup.BackupManager) error { return m.Close() }
	// Seams for KMS constructor functions in startKMS.
	newKMSKeyStorage = xkmssdk.NewMemoryBackend
	// buildKMSServiceBackendFn resolves and constructs the KMS service backend
	// via the central BackendResolver, injecting the persistent key store so KMS
	// keys survive restarts. It is a seam so tests can force a construction
	// failure without a real TPM/HSM.
	buildKMSServiceBackendFn = func(r *BackendResolver, spec BackendSpec, store xkmssdk.StorageBackend) (xkmssdk.ServiceBackend, error) {
		return r.ServiceBackendWithStore(spec, store)
	}
	initXKMS = dbxkms.Initialize
	// closeXKMSFn releases the process-global xkms service this server
	// initialized. Seam so tests can observe the release and force a failure.
	closeXKMSFn = dbxkms.Close
	// registerXKMSBackendFn adds a resolved KMS backend to an already-
	// initialized global xkms service (the initializeCA-first boot order).
	// Seam so tests can force a registration failure.
	registerXKMSBackendFn = dbxkms.RegisterBackend
	newKMSBackendFactory  = kms.NewBackendFactory
	newKMSServiceFn       = kms.NewKMSService
	// Seam for cache.NewManager in startService.
	newCacheManagerFn = cache.NewManager
	// Seam for watchbridge.New in startWatchBridge.
	newWatchBridgeFn = watchbridge.NewWatchBridge
	// Seams for IAM init, reencrypt path, routing, and worker management.
	initIAMComponentsFn      = func(s *Server) (service.IAMComponents, error) { return s.initializeIAMComponents() }
	newKMSDEKProviderFn      = catalog.NewKMSDEKProvider
	newEncryptionManagerFn   = catalog.NewEncryptionManager
	newReencryptWorkerSeamFn = catalog.NewReencryptWorker
	validateRoutingFn        = validateRouting
	initFromXKMSFn           = func(factory *kms.BackendFactory, ctx context.Context, backends []config.BackendType) error {
		return factory.InitializeFromXKMS(ctx, backends)
	}
	workerMgrRegisterFn = func(mgr *catalog.WorkerManager, w catalog.Worker) error { return mgr.Register(w) }
	workerMgrStartAllFn = func(mgr *catalog.WorkerManager, ctx context.Context) error { return mgr.StartAll(ctx) }
	// Seams for messaging push service start and watch bridge start.
	pushServiceStartFn = func(ps *messaging.PushService, ctx context.Context) error { return ps.Start(ctx) }
	watchBridgeStartFn = func(b *watchbridge.WatchBridge, ctx context.Context) error { return b.Start(ctx) }
	// Seam for CA construction.
	newCAFn = xkmssdk.NewTrustedCA
	// Seam for CA initialization (allows tests to bypass full CA setup).
	initializeCAFn = func(s *Server) error { return s.initializeCA() }
)

// initializeCA initializes the Certificate Authority for TLS.
// On first startup it creates a root CA and issues a server certificate.
// On subsequent startups it loads the existing CA from disk.
// optionalMTLSClientAuth returns the TLS client-authentication mode for the
// server's opportunistic-mTLS path. When Security.RequireMTLS is true the
// server enforces a strict posture (RequireAndVerifyClientCert, SC-7); the
// default false preserves the historical VerifyClientCertIfGiven behavior so
// browser-origin requests proceed without a client certificate.
func (s *Server) optionalMTLSClientAuth() tls.ClientAuthType {
	if s.config.Security.RequireMTLS {
		return tls.RequireAndVerifyClientCert
	}
	return tls.VerifyClientCertIfGiven
}

// appendPlatformClientCAs is the full-mTLS counterpart of the opportunistic-mTLS
// branch in initializeCA. When the operator sets Security.TLSClientAuth, every
// connection on the shared in-memory tls.Config (the one the REST, gRPC, QUIC and
// MCP listeners all clone) must present a CA-signed client certificate. This
// helper guarantees the platform xkms CA bundle is present in ClientCAs so client
// certificates issued by the platform CA — notably the agent mTLS certs
// (OU=agents) consumed by the MCP agent authenticator — chain-verify and populate
// r.TLS.VerifiedChains in that posture too.
//
// The xkms bundle is APPENDED to whatever client-CA pool is already on the config
// (the pool seeded by xkms ServerTLSConfig, or an operator-supplied pool) rather
// than replacing it, so operator clients and platform agents both verify.
func (s *Server) appendPlatformClientCAs(tlsConfig *tls.Config) error {
	if err := s.trustPlatformClientCAs(tlsConfig); err != nil {
		return err
	}
	tlsConfig.ClientAuth = tls.RequireAndVerifyClientCert
	s.logger.Info("TLS configured with mutual TLS (client certificate required, platform CA trusted)")
	return nil
}

// applyClientCertPosture trusts the operator's client trust anchors and the
// platform xkms CA on tlsConfig and sets its client-auth mode: every client
// must present a certificate with Security.TLSClientAuth, otherwise one is
// requested whenever a client CA is configured.
func (s *Server) applyClientCertPosture(tlsConfig *tls.Config) error {
	// Trust the operator's security.tls_ca_file set in the handshake,
	// with optional mTLS unless full mTLS is configured.
	if s.clientTrustAnchors != nil {
		s.appendClientTrustAnchors(tlsConfig)
		if !s.config.Security.TLSClientAuth {
			tlsConfig.ClientAuth = s.optionalMTLSClientAuth()
		}
	}
	// Both postures trust the platform xkms CA alongside the operator's
	// client CAs, so the certificates this node issues (agent mTLS certs,
	// cert-mode tenant admins) verify on its own listener. Full-mTLS
	// clusters also require every client to present a cert
	// (go-quicbaas#1727).
	if s.config.Security.TLSClientAuth {
		return s.appendPlatformClientCAs(tlsConfig)
	}
	if err := s.trustPlatformClientCAs(tlsConfig); err != nil {
		return err
	}
	if tlsConfig.ClientCAs != nil {
		tlsConfig.ClientAuth = s.optionalMTLSClientAuth()
	}
	return nil
}

// trustPlatformClientCAs appends the platform xkms CA bundle to
// tlsConfig.ClientCAs without changing the client-auth mode. The CA signs the
// certificates this node hands out itself (cert-mode tenant admins, agent mTLS
// certs), so its own listener must trust them in every posture. In TLS 1.3 a
// client sends a certificate only when its issuer is among the CAs the server
// names, so a missing platform CA means the certificate is never presented.
func (s *Server) trustPlatformClientCAs(tlsConfig *tls.Config) error {
	if s.xkmsCA != nil {
		caBundle, err := s.xkmsCA.CABundle()
		if err != nil {
			return api.NewOperationFailedError("get xkms CA bundle for client auth", err)
		}
		if len(caBundle) > 0 {
			if tlsConfig.ClientCAs == nil {
				tlsConfig.ClientCAs = x509.NewCertPool()
			}
			if !tlsConfig.ClientCAs.AppendCertsFromPEM(caBundle) {
				return api.NewInvalidFormatError("xkms CA bundle", nil)
			}
		}
	}
	return nil
}

// resolveCASigningSpec builds the BackendSpec for the CA SIGNING key only.
// Precedence, highest first:
//  1. crypto.subsystems.ca   (per-subsystem override)
//  2. crypto.backend         (process-wide default)
//  3. ca.keystore_type       (legacy CA-local field)
//  4. "" / auto              (hardware-prefer: TPM2 if present, else software)
//
// KeyRef falls back from the CA subsystem ref to the process-wide crypto ref.
// This drives ONLY the CA signing key; the TLS server key is always software
// (it must be exportable for transport) and is resolved independently.
func (s *Server) resolveCASigningSpec() BackendSpec {
	spec := BackendSpec{
		Backend: s.config.Crypto.Subsystems.CA.Backend,
		KeyRef:  s.config.Crypto.Subsystems.CA.KeyRef,
	}
	if spec.Backend == "" {
		spec.Backend = s.config.Crypto.Backend
	}
	if spec.Backend == "" {
		spec.Backend = config.BackendType(s.config.CA.KeystoreType)
	}
	if spec.KeyRef == "" {
		spec.KeyRef = s.config.Crypto.KeyRef
	}
	return spec
}

// caBackendForStore builds the per-key CA backend-resolution closure passed to
// the go-xkms CA as Params.BackendForStore. It is invoked once per unique
// StoreType in the CA identity's Keys slice. The software StoreType always maps
// back to the supplied PKCS#8 software backend so the CA's leaf/TLS keys (which
// the CA generates through ca.keyStore) stay software and exportable; every
// other StoreType delegates to the central BackendResolver, which constructs
// the configured backend (e.g. tpm2) or surfaces a typed BackendNotCompiledError
// for an uncompiled one — never a silent software downgrade.
//
// The non-software backend is resolved once and the instance is shared by
// every caller of the closure: the CA, and start-up's root key lookup. A
// hardware backend (TPM2, PKCS#11) opened twice could hang on a
// single-session device or leave a second context and its PIN behind. A
// failed resolution is not kept, so a later call tries again.
func (s *Server) caBackendForStore(
	softwareBackend xkmssdk.ServiceBackend,
	caSpec BackendSpec,
	resolve func(BackendSpec) (xkmssdk.ServiceBackend, error),
) xkmssdk.TrustedCABackendForStoreFunc {
	var (
		mu       sync.Mutex
		resolved xkmssdk.ServiceBackend
	)
	return func(cn string, storeType xkmssdk.StoreType) (xkmssdk.ServiceBackend, error) {
		if storeType == xkmssdk.StoreSoftware {
			return softwareBackend, nil
		}
		mu.Lock()
		defer mu.Unlock()
		if resolved != nil {
			return resolved, nil
		}
		backend, err := resolve(caSpec)
		if err != nil {
			return nil, err
		}
		resolved = backend
		return resolved, nil
	}
}

// resolveCAStoreType resolves the go-xkms StoreType for the CA SIGNING key.
//
// Empty/auto keeps the conservative software default: the CA signing key is the
// trust root for every certificate this node issues, so it is never silently
// auto-promoted to hardware on a TPM-equipped host — only an EXPLICIT operator
// backend (crypto.subsystems.ca / crypto.backend / ca.keystore_type) selects a
// non-software store type. An explicit non-software type is now fully honored:
// initializeCA wires Params.BackendForStore (per-key routing) so the CA signing
// key physically lands in the configured backend (e.g. tpm2) while the TLS
// server LEAF key stays software. Resolution routes through the central
// BackendResolver so a configured-but-not-compiled backend surfaces
// BackendNotCompiledError instead of silently downgrading to software.
func (s *Server) resolveCAStoreType() (xkmssdk.StoreType, error) {
	spec := s.resolveCASigningSpec()
	if config.IsAutoBackend(spec.Backend) {
		return xkmssdk.StoreSoftware, nil
	}
	return NewBackendResolver(s.config).StoreType(spec)
}

func (s *Server) initializeCA() error {
	// Release the go-xkms module's resolver on every return
	// (xkmsServiceForModule), except while the cluster CA is deferred to the
	// unseal: initializeDeferredClusterCA settles it once it binds the CA.
	defer func() {
		if !s.clusterCADeferred {
			s.caSettled.Store(true)
		}
	}()
	// A sealed node has no client to reach the replicated cluster CA shard,
	// nor the node-backed credentials a root key password may name: its
	// unseal listeners serve without the CA, and the cluster CA, the secret
	// registry and the stores open once the node is unsealed.
	sealedCluster := s.sealedClusterCANode()
	// Build the unified secret resolver registry FIRST, before any of the
	// CA-specific early returns below. The secrets manager is a core,
	// always-on service: kms:// / credential:// URIs must resolve in EVERY
	// mode, including embedded/in-process servers that disable TLS and callers
	// that supply an external CA. Building it as a side effect of a successful
	// internal-CA bootstrap silently left s.secretRegistry nil on those paths,
	// so embedded SDK clients fell back to a fail-closed kms:// resolver and
	// every kms:// config reference failed to resolve.
	//
	// Built lazily: a registry already injected by a caller (or test) is left
	// intact. In production this is always a first build.
	// A sealed cluster node defers it to the unseal on every path below
	// (initializeDeferredSecretRegistry), not only when the internal CA is
	// deferred: the external-CA and TLS-off returns need it too.
	if s.secretRegistry == nil {
		if sealedCluster {
			s.secretRegistryDeferred = true
		} else {
			s.secretRegistry = s.buildSecretRegistry()
		}
	}

	// Load the operator's security.tls_ca_file before the path is defaulted
	// below. A configured file that cannot be read is a boot error.
	if err := s.loadOperatorClientTrustAnchors(); err != nil {
		return err
	}

	// When the caller provides an external CA, adopt it. This MUST happen
	// before the TLSEnabled early-return below: an operator-supplied CA backs
	// Security().Certificate()/CertificateExt()/Trust() on the service facade,
	// which are core capabilities independent of whether this server terminates
	// TLS on a network listener. Checking TLSEnabled first silently dropped the
	// CA for embedded/in-process servers (TLS off, no listeners) even though
	// they had explicitly passed WithCA(...), leaving those SDK accessors nil.
	if s.opts.externalCA != nil {
		s.adoptCA(s.opts.externalCA)
		s.logger.Info("Using external certificate authority — skipping internal CA bootstrap")
		// The supplied CA and certificate are not this server's data-dir
		// chain, so the token endpoint is trusted the way an operator
		// certificate is: the system roots plus the configured CA file, if
		// any (an empty file means the system roots alone).
		s.operatorListenerCert = true
		s.operatorListenerCAFile = s.config.Security.TLSCAFile
		// Only issue a TLS serving cert when this server actually serves TLS.
		if !s.config.Security.TLSEnabled {
			return nil
		}
		return s.issueTLSCertFromExternalCA()
	}

	// Skip internal CA bootstrap when TLS is disabled and no external CA was
	// supplied — there is nothing to issue a serving certificate for.
	if !s.config.Security.TLSEnabled {
		return nil
	}

	if sealedCluster {
		return s.deferClusterCAUntilUnseal()
	}

	// Apply CA config defaults
	if s.config.CA.RootCommonName == "" {
		s.config.CA.RootCommonName = "QuicBaaS Root CA"
	}
	if s.config.CA.RootOrganization == "" {
		s.config.CA.RootOrganization = "QuicBaaS"
	}
	if s.config.CA.RootValidYears == 0 {
		s.config.CA.RootValidYears = 10
	}
	if s.config.CA.DefaultValidityDays == 0 {
		s.config.CA.DefaultValidityDays = 365
	}

	// Determine directories
	dataDir := s.config.Storage.DataDir
	keysDir := filepath.Join(dataDir, "keys")
	if s.config.CA.KeysDir != "" {
		keysDir = s.config.CA.KeysDir
	}
	certsDir := filepath.Join(dataDir, "certs")

	// Create file-based storage backends.
	// The resulting keyStorage is also stored on the Server so that startKMS
	// can reuse it instead of creating a parallel key store under a different
	// directory. One storage root = one KEK universe = no wrap/unwrap mismatch.
	keyStorage, err := xkmssdk.NewFileStorageBackend(keysDir)
	if err != nil {
		return api.NewOperationFailedError("create key storage", err)
	}
	s.xkmsKeyStorage = keyStorage
	certFileStorage, err := xkmssdk.NewFileStorageBackend(certsDir)
	if err != nil {
		return api.NewOperationFailedError("create cert storage", err)
	}

	// Create PKCS#8 backend for key operations.
	// AllowPlaintextKeys is true when no RootKeyPassword is configured,
	// preserving backward-compatible unencrypted key storage for deployments
	// that rely on filesystem/volume-level encryption instead of a key
	// password. When RootKeyPassword is set the backend rejects plaintext
	// storage, enforcing that the CA signing key is always password-protected.
	pkcs8Backend, err := xkmssdk.NewPKCS8Backend(&xkmssdk.PKCS8BackendConfig{
		KeyStorage:         keyStorage,
		AllowPlaintextKeys: s.config.CA.RootKeyPassword == "",
	})
	if err != nil {
		return api.NewOperationFailedError("create PKCS#8 backend", err)
	}

	// Create the CA's xkms backend: PKCS#8 asymmetric operations with the
	// RootKeyPassword plaintext-rejection semantics configured above. This
	// instance is handed to the TrustedCA as its private KeyStore below.
	xkmsBackend, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{
		Backend:     pkcs8Backend,
		CertStorage: certFileStorage,
	})
	if err != nil {
		return api.NewOperationFailedError("create xkms backend", err)
	}

	// Build the process-global xkms registration from the SAME key universe.
	// The singleton serves two consumers with ONE composition:
	//   - IAM's OIDC signing key (NewSigningKeyManagerFromXKMS) and every
	//     other global-xkms asymmetric consumer — required even when the
	//     optional KMS service is disabled (startKMS is a no-op when
	//     kms.enabled=false); without it the OIDC provider never comes up and
	//     the RequireAuthz fail-closed gates correctly refuse to start;
	//   - the KMS service's SYMMETRIC operations (AES-GCM keys / data keys)
	//     when kms.enabled=true — startKMS reuses this registration via
	//     ErrAlreadyInitialized instead of forking a second key chain.
	// The pkcs8-only CA backend above cannot serve the second consumer (it
	// implements no SymmetricKeyProvider), so the singleton gets the UNIFIED
	// go-xkms software backend (PKCS#8 asymmetric + AES symmetric) over the
	// SAME storage root and the SAME persistent cert storage: one storage
	// root = one KEK universe = no wrap/unwrap mismatch.
	softwareProvider, err := xkmssdk.NewSoftwareBackend(&xkmssdk.SoftwareBackendConfig{
		KeyStorage: keyStorage,
	})
	if err != nil {
		return api.NewOperationFailedError("create unified software backend", err)
	}
	globalXKMSBackend, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{
		Backend:     softwareProvider,
		CertStorage: certFileStorage,
	})
	if err != nil {
		return api.NewOperationFailedError("create global xkms backend", err)
	}

	// Register the unified backend as the process-global xkms service. This
	// runs whenever the CA key universe exists — independent of the optional
	// KMS service.
	keyVersions, err := s.keyVersionStore()
	if err != nil {
		return api.NewOperationFailedError("create key version store", err)
	}
	if err := initXKMS(&dbxkms.Config{
		DefaultBackend: string(xkmssdk.StoreSoftware),
		Backends: map[string]xkmssdk.ServiceBackend{
			string(xkmssdk.StoreSoftware): globalXKMSBackend,
		},
		KeyVersions: keyVersions,
		Logger:      logger.NewAdapter(s.logger),
	}); err != nil {
		if !errors.Is(err, dbxkms.ErrAlreadyInitialized) {
			return api.NewOperationFailedError("initialize XKMS from CA backend", err)
		}
		s.logger.Info("XKMS already initialized — CA backend not re-registered")
	} else {
		s.ownsXKMS = true
		s.logger.Info("XKMS global service initialized from CA key universe")
	}

	// Create certificate store
	certAdapter := xkmssdk.NewStorageCertAdapter(certFileStorage)
	cs, err := xkmssdk.NewCertStore(&xkmssdk.CertStoreConfig{
		CertStorage: certAdapter,
	})
	if err != nil {
		return api.NewOperationFailedError("create cert store", err)
	}

	// Resolve the CA SIGNING-key store from crypto config (see
	// resolveCASigningSpec for precedence). An EXPLICIT backend
	// (crypto.subsystems.ca / crypto.backend / ca.keystore_type) drives the CA
	// store type through the central resolver, so a configured-but-not-compiled
	// backend (e.g. pkcs11 without -tags pkcs11) surfaces the resolver's typed
	// BackendNotCompiledError instead of silently downgrading to software.
	//
	// Empty/auto keeps the conservative SOFTWARE default (the CA trust root is
	// never auto-promoted to hardware). An explicit non-software type now lands
	// the CA SIGNING key in that backend via Params.BackendForStore (wired
	// below); only the CA signing key routes there — the TLS SERVER (leaf) key
	// always stays software and exportable.
	caStoreType, err := s.resolveCAStoreType()
	if err != nil {
		return api.NewOperationFailedError("resolve CA keystore type", err)
	}

	// (The unified secret registry is built unconditionally at the top of
	// initializeCA so it exists in every mode — see the comment there.)

	// Build key config from QuicBaaS config
	keyAlgo := xkmssdk.AlgorithmECDSA
	if s.config.CA.RootKeyAlgorithm == "RSA" {
		keyAlgo = xkmssdk.AlgorithmRSA
	}

	keyConfig := &xkmssdk.KeyConfig{
		KeyAlgorithm:       keyAlgo,
		KeyType:            xkmssdk.KeyTypeStringCA,
		Hash:               xkmssdk.HashSHA256,
		SignatureAlgorithm: xkmssdk.SigECDSAWithSHA256,
		StoreType:          caStoreType,
		ECCConfig:          &xkmssdk.KeyECCConfig{Curve: xkmssdk.CurveP256},
	}

	// Resolve the CA signing-key password when one is configured. The
	// RootKeyPassword field accepts a literal string, a credential://
	// reference (resolved via the qrdb credential store), or a kms://
	// reference (resolved via the local KMS, available after startSecrets).
	// An empty RootKeyPassword keeps the PKCS#8 key unencrypted (default).
	if raw := s.config.CA.RootKeyPassword; raw != "" {
		sv, err := s.secretRegistry.Resolve(context.Background(), raw)
		if err != nil {
			return api.NewOperationFailedError("resolve CA root key password", err)
		}
		// Custody transfer, not a copy: sv is freshly resolved and owned by
		// nobody else, so moving it into KeyConfig.Password hands its enclave to
		// the CA key config, which carries it for the CA's lifetime. The
		// plaintext never becomes a Go string, and sv is not cleared because
		// the config now owns the same enclave.
		keyConfig.Password = sv
	}

	// Handle RSA vs ECDSA config
	if keyAlgo == xkmssdk.AlgorithmRSA {
		keyConfig.RSAConfig = &xkmssdk.KeyRSAConfig{KeySize: 2048}
		keyConfig.SignatureAlgorithm = xkmssdk.SigSHA256WithRSA
		keyConfig.ECCConfig = nil
	} else {
		// Handle curve selection
		switch s.config.CA.RootKeyCurve {
		case "P-384":
			keyConfig.ECCConfig = &xkmssdk.KeyECCConfig{Curve: xkmssdk.CurveP384}
			keyConfig.SignatureAlgorithm = xkmssdk.SigECDSAWithSHA384
		case "P-521":
			keyConfig.ECCConfig = &xkmssdk.KeyECCConfig{Curve: xkmssdk.CurveP521}
			keyConfig.SignatureAlgorithm = xkmssdk.SigECDSAWithSHA512
		}
	}

	// Build CA config with unified Identity-based hierarchy
	caConfig := &xkmssdk.TrustedCAMultiIdentityConfig{
		Identity: []xkmssdk.TrustedCAIdentity{
			{
				Subject: xkmssdk.TrustedCASubject{
					CommonName:   s.config.CA.RootCommonName,
					Organization: s.config.CA.RootOrganization,
				},
				Valid:  s.config.CA.RootValidYears,
				Keys:   []*xkmssdk.KeyConfig{keyConfig},
				IsRoot: true,
			},
		},
		SelectedCA:          0,
		DefaultValidityDays: s.config.CA.DefaultValidityDays,
		HomeDir:             dataDir,
	}

	// Create CA - derive KeyAttributes and CAConfig from the identity
	issuingIdentity := caConfig.IssuingIdentity()
	keyAttrs, err := issuingIdentity.ToKeyAttributes()
	if err != nil {
		return api.NewOperationFailedError("derive CA key attributes", err)
	}
	caCAConfig := &xkmssdk.TrustedCAConfig{
		Identity:                issuingIdentity.Subject.CommonName,
		Subject:                 &issuingIdentity.Subject,
		ValidityDays:            issuingIdentity.GetValidityDays(),
		IsRootCA:                issuingIdentity.IsRoot,
		MaxPathLength:           1,
		StoreType:               issuingIdentity.GetStoreType(),
		DefaultCertValidityDays: caConfig.GetDefaultValidityDays(),
	}
	if anchors := s.config.CA.TCG.TrustAnchorPaths; len(anchors) > 0 {
		caCAConfig.TCGConfig = newOf(caCAConfig.TCGConfig)
		caCAConfig.TCGConfig.TrustAnchors = newOf(caCAConfig.TCGConfig.TrustAnchors)
		caCAConfig.TCGConfig.TrustAnchors.ExternalRootPaths = slices.Clone(anchors)
	}
	// Revocation state and the CRL derived from it are persisted beside the
	// CA's certificates. go-xkms requires a durable store and has no in-memory
	// fallback, so a revocation survives a restart.
	revocationStorage, err := xkmssdk.NewFileStorageBackend(filepath.Join(dataDir, "revocations"))
	if err != nil {
		return api.NewOperationFailedError("create CA revocation storage", err)
	}

	// Per-key CA backend routing. go-xkms routes every CA key by StoreType and
	// requires the resolver be supplied. The software StoreType resolves back to
	// the existing PKCS#8 xkmsBackend, so leaf/TLS keys (which the CA generates
	// via its software ca.keyStore) are unaffected; any other StoreType goes to
	// the configured crypto backend through the central BackendResolver — the
	// same selector that backs KMS, seal and PIN — so an explicit
	// crypto.subsystems.ca.backend=tpm2 physically places the CA signing key in
	// the TPM.
	params := &xkmssdk.TrustedCAParams{
		Config:        caCAConfig,
		KeyAttributes: keyAttrs,
		KeyStore:      xkmsBackend,
		CertStore:     cs,
		BackendForStore: s.caBackendForStore(
			xkmsBackend, s.resolveCASigningSpec(), NewBackendResolver(s.config).ServiceBackend),
		RevocationStore: revocationStorage,
	}

	var xkmsCA xkmssdk.TrustedCA
	var store caStore
	if s.clusterCAConfig != nil && s.clusterCAKeyStrategy != nil {
		// Cluster-ACME mode: build the CA from the full hierarchy (root +
		// dedicated cluster intermediate). The cluster CA key custody strategy
		// resolves this node's runtime keystore — for the barrier strategy the
		// first node's bootstrap key is promoted into the replicated
		// barrier-encrypted store and every node loads it, so any node can issue.
		clusterBackend, resolveErr := s.resolveClusterCARuntimeBackend()
		if resolveErr != nil {
			return api.NewOperationFailedError("resolve cluster CA keystore", resolveErr)
		}
		identities := s.clusterCAConfig.Identity
		anchors := s.enrollmentAnchors()
		signers := caStore{identities: identities, keys: func(string, xkmssdk.StoreType) (xkmssdk.ServiceBackend, error) {
			return clusterBackend, nil
		}}
		verify := func(certs map[string]*x509.Certificate) error {
			return signers.verifySigners(context.Background(), certs)
		}
		// Adopt the pre-staged certificate set first so Load finds the whole
		// hierarchy without re-running Init (which would fork a second root).
		// The whole set, its anchors, its runtime signing keys and its
		// agreement with the certificates held are checked before the first
		// write.
		if adoptErr := s.adoptStagedClusterCACerts(cs, identities, anchors, verify); adoptErr != nil {
			return fmt.Errorf("%w: the staged cluster CA hierarchy: %w", ErrCAStoreUnloadable, adoptErr)
		}
		// A node that joined after the first one has nothing staged: it
		// adopts the hierarchy its go-xkms enrollment delivered, checked
		// against its anchors, the runtime signing keys and the certificates
		// it holds before anything is stored. The enrollment is the only
		// delivery: the root from truststrap and the cluster intermediate
		// from the chain of the certificate the cluster CA issued at
		// enrollment. QuicBaaS keeps no replicated copy of the hierarchy.
		candidates := s.clusterEnrollment.caCertificates()
		if adopted, adoptErr := adoptEnrolledClusterCAHierarchy(identities, candidates, cs, anchors, verify); adoptErr != nil {
			return fmt.Errorf("%w: adopt the enrolled cluster CA hierarchy: %w", ErrCAStoreUnloadable, adoptErr)
		} else if adopted {
			s.logger.Info("Adopted the enrolled cluster CA hierarchy into the node's certificate store")
		}
		// Whatever the store holds now, staged, enrolled or kept from an
		// earlier boot, is the cluster's only if it holds an enrolled anchor.
		if anchorErr := checkClusterCAAnchors(identities, cs, anchors); anchorErr != nil {
			return fmt.Errorf("%w: %w", ErrCAStoreUnloadable, anchorErr)
		}
		clusterRevocations, revErr := s.clusterCARevocationStore()
		if revErr != nil {
			return api.NewOperationFailedError("resolve cluster CA revocation store", revErr)
		}
		serialStorage, serr := s.clusterCASerialStore()
		if serr != nil {
			return api.NewOperationFailedError("resolve cluster CA serial store", serr)
		}
		xkmsCA, store, err = newClusterCA(s.clusterCAConfig, clusterCAStores{
			certs:       cs,
			certIDs:     certAdapter.ListCerts,
			keys:        clusterBackend,
			leafKeys:    xkmsBackend,
			serials:     serialStorage,
			revocations: clusterRevocations,
		})
	} else {
		xkmsCA, err = newCAFn(params)
		store = caStore{
			identities: []xkmssdk.TrustedCAIdentity{*issuingIdentity},
			certs:      cs,
			keys:       params.BackendForStore,
			certIDs:    certAdapter.ListCerts,
			localKeys:  xkmsBackend,
		}
	}
	if err != nil {
		return api.NewOperationFailedError("create certificate authority", err)
	}

	// Load the CA from the store. A new CA is created only when the store
	// holds none of it; anything else refuses the start.
	created, err := loadOrCreateCA(context.Background(), xkmsCA, store)
	if err != nil {
		return err
	}
	if created {
		s.logger.Info("Certificate authority initialized with new keys and certificates")
	} else {
		s.logger.Info("Certificate authority loaded from existing files")
	}

	s.adoptCA(xkmsCA)

	// Update config paths for TLS transports unless the operator has already
	// configured them (via security.tls_cert_file / tls_key_file / tls_ca_file
	// in config or QUICBAAS_SECURITY_TLS_*_FILE env vars). This lets
	// deployments that mount their own CA (e.g. integration tests sharing a
	// single CA across all nodes) bypass the auto-generated per-node CA path
	// while keeping the default behaviour intact for plain installs.
	//
	// serverCertProvenance decides, from the configured cert and key paths,
	// whether the server issues its own certificate (no path configured),
	// keeps managing one its CA issued at the configured paths, or serves
	// the operator's as given. A configured path that is unset or absent
	// refuses the boot before anything is written.
	certCN := s.config.Server.Host
	if certCN == "" || certCN == "0.0.0.0" {
		certCN = "localhost"
	}
	certSource, err := serverCertProvenance(xkmsCA, s.config.Security.TLSCertFile, s.config.Security.TLSKeyFile, certCN)
	if err != nil {
		return err
	}
	// Record the listener's certificate source for the token exchange; the
	// CA file is read before the embedded chain default below fills it in.
	s.operatorListenerCert = certSource == serverCertOperator
	s.operatorListenerCAFile = ""
	if s.operatorListenerCert {
		s.operatorListenerCAFile = s.config.Security.TLSCAFile
	}
	if certSource == serverCertUnconfigured {
		s.config.Security.TLSCertFile = filepath.Join(certsDir, "server.crt")
		s.config.Security.TLSKeyFile = filepath.Join(certsDir, "server.key")
	}
	if s.config.Security.TLSCAFile == "" {
		s.config.Security.TLSCAFile = s.defaultTLSCAFile()
		s.tlsCAFileDefaulted = true
	}
	s.config.Security.TLSEnabled = true

	// The operator's own cert and key (e.g. an integration cluster mounting
	// a shared CA across all nodes, or a production deployment with
	// externally-managed certs) are loaded directly and never re-issued, so
	// the listener serves the operator's chain instead of a per-node cert
	// that no external client can trust.
	if certSource == serverCertOperator {
		pair, loadErr := tls.LoadX509KeyPair(s.config.Security.TLSCertFile, s.config.Security.TLSKeyFile)
		if loadErr != nil {
			return api.NewOperationFailedError("load operator server cert/key", loadErr)
		}
		tlsConfig := &tls.Config{
			Certificates: []tls.Certificate{pair},
			MinVersion:   tls.VersionTLS13,
			NextProtos:   []string{"h2", "http/1.1"},
		}
		if err := s.applyClientCertPosture(tlsConfig); err != nil {
			return err
		}
		s.publishTLSConfig(tlsConfig)
		s.logger.Infof("TLS configured from operator-provided cert: %s", s.config.Security.TLSCertFile)
		return nil
	}

	// Issue (or keep, or re-issue) the server TLS certificate - CA generates
	// the key through its keystore backend. A self-issued cert at configured
	// paths takes this path too, and is written back to those paths.

	serverRequest := &xkmssdk.TrustedCACertificateRequest{
		Subject: xkmssdk.TrustedCASubject{
			CommonName:   certCN,
			Organization: s.config.CA.RootOrganization,
		},
		SANS:  s.serverCertSANs(),
		Valid: s.config.CA.DefaultValidityDays,
	}

	issuedCert, err := s.issueServerCert(context.Background(), xkmsCA, serverRequest)
	if err != nil {
		return err
	}

	// Build server key attributes matching what the CA generated. The TLS
	// SERVER (leaf) key ALWAYS lives in the software keystore: the CA's
	// CreateCSR -> getOrGenerateKey path generates it through ca.keyStore (the
	// software xkmsBackend) and the transport listeners require it to be
	// exportable. Pinning the leaf StoreType to software keeps key generation
	// and lookup ids in agreement even when the CA SIGNING key routes to a
	// hardware backend — preventing the "key not found: tpm2:tls:..." boot crash.
	keyConfig.KeyType = xkmssdk.KeyTypeStringTLS
	keyConfig.StoreType = xkmssdk.StoreSoftware
	serverKeyAttrs, err := xkmssdk.KeyAttributesFromConfig(keyConfig)
	if err != nil {
		return api.NewOperationFailedError("parse server key config", err)
	}
	serverKeyAttrs.CN = certCN

	// Get in-memory TLS config backed by OpaqueKey. ServerTLSConfig
	// (not bare TLSConfig) makes server intent explicit and silences
	// the false-positive "ServerName not specified" WARN.
	// Composed here and published once start-up has completed (publishTLSConfig).
	tlsConfig, err := xkmsCA.ServerTLSConfig(context.Background(), serverKeyAttrs, false)
	if err != nil {
		return api.NewOperationFailedError("create server TLS config", err)
	}
	// Enforce TLS 1.3 minimum
	tlsConfig.MinVersion = tls.VersionTLS13
	// Wire client-certificate verification onto the in-memory tls.Config that
	// every public listener (REST, gRPC, QUIC, MCP) clones. The platform xkms CA
	// bundle MUST be present in ClientCAs in BOTH postures so client certificates
	// issued by the platform CA — notably the agent mTLS certs (OU=agents)
	// consumed by the MCP agent authenticator — chain-verify and populate
	// r.TLS.VerifiedChains:
	//   - TLSClientAuth=false → VerifyClientCertIfGiven: browser-origin requests
	//     proceed without a cert; agents may present one for per-route validation.
	//   - TLSClientAuth=true  → RequireAndVerifyClientCert: every connection must
	//     present a CA-signed client cert, with the platform CA appended to any
	//     operator-supplied client CAs (appendPlatformClientCAs).
	// The operator's security.tls_ca_file set is trusted alongside the
	// platform CA in both postures.
	if !s.config.Security.TLSClientAuth {
		pool := x509.NewCertPool()
		platformTrusted := false
		if caBundle, caErr := xkmsCA.CABundle(); caErr == nil && len(caBundle) > 0 {
			platformTrusted = pool.AppendCertsFromPEM(caBundle)
		}
		s.clientTrustAnchors.appendTo(pool)
		if platformTrusted || s.clientTrustAnchors != nil {
			tlsConfig.ClientCAs = pool
			tlsConfig.ClientAuth = s.optionalMTLSClientAuth()
			s.logger.Info("TLS configured with optional mTLS (per-route client cert validation)")
		}
	} else {
		s.appendClientTrustAnchors(tlsConfig)
		if err := s.appendPlatformClientCAs(tlsConfig); err != nil {
			return err
		}
	}

	// Advertise gRPC ALPN (h2) on the in-memory TLS config so gRPC
	// clients (e.g. the agent event forwarder's PushEvents stream)
	// negotiate HTTP/2 cleanly. http/1.1 is appended for clients that
	// dial the same TLS config without HTTP/2 support. The REST listener
	// clones this config and overrides NextProtos for its own dispatch.
	tlsConfig.NextProtos = []string{"h2", "http/1.1"}

	// Save the server cert to disk when it was issued on this boot (a kept
	// cert is already there).
	if issuedCert != nil {
		if err := saveServerCert(issuedCert, s.config.Security.TLSCertFile); err != nil {
			return err
		}
	}

	// Restore the CA chain on every boot of a node-managed certificate, not
	// only when the leaf is issued: a deleted chain file, or a newly configured
	// chain path, would otherwise stay missing on a restart that keeps the
	// leaf, and clients could not load the configured trust chain.
	// The chain is written only to the path this boot defaulted: an
	// operator's tls_ca_file, even at the same path, is their trust-anchor
	// set and is never overwritten.
	if s.tlsCAFileDefaulted {
		caBundle, err := xkmsCA.CABundle()
		if err != nil {
			return api.NewOperationFailedError("get CA bundle", err)
		}
		onDisk, readErr := os.ReadFile(s.config.Security.TLSCAFile)
		if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
			return api.NewDataDirOperationError("server.initializeCA", "write CA chain", s.config.Security.TLSCAFile, readErr)
		}
		if readErr != nil || !bytes.Equal(onDisk, caBundle) {
			if err := os.WriteFile(s.config.Security.TLSCAFile, caBundle, 0600); err != nil {
				return api.NewDataDirOperationError("server.initializeCA", "write CA chain", s.config.Security.TLSCAFile, err)
			}
		}
	}

	// Export key from keystore's file storage for TLS transports.
	if !xkmsBackend.KeyProvider().Capabilities().Export {
		return &qberrors.QBError{
			Code: qberrors.ErrConfiguration,
			Op:   "server.initializeCA",
			Err:  &api.ConfigurationError{Action: "TLS requires an exportable key backend (software/PKCS#8)"},
		}
	}
	// Read key DER from the file storage backend and write as PEM.
	keyDER, err := xkmssdk.StorageGetKey(context.Background(), keyStorage, serverKeyAttrs.ID())
	if err != nil {
		return api.NewOperationFailedError("export server key", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	// #nosec G306 - Key file permissions are restrictive (0600)
	if err := os.WriteFile(s.config.Security.TLSKeyFile, keyPEM, 0600); err != nil {
		return api.NewDataDirOperationError("server.initializeCA", "write server key", s.config.Security.TLSKeyFile, err)
	}

	s.logger.WithFields(map[string]interface{}{
		"ca_cert":     s.config.Security.TLSCAFile,
		"server_cert": s.config.Security.TLSCertFile,
		"certs_dir":   certsDir,
	}).Info("TLS certificates ready")

	// Every check has passed: the listeners serve the runtime configuration
	// from here on.
	s.publishTLSConfig(tlsConfig)
	return nil
}

// clusterCAStores are the stores the cluster CA is built over: this node's
// certificate store, the runtime keystore the cluster CA key custody
// strategy resolved for the CA keys, the node-local keystore for leaf keys,
// and the replicated serial and revocation stores.
type clusterCAStores struct {
	certs   xkmssdk.CertStore
	certIDs func(context.Context) ([]string, error)
	keys    xkmssdk.ServiceBackend
	// leafKeys is the node-local software keystore the CA creates leaf keys
	// in (the server's TLS serving key), the same one start-up exports the
	// serving key from.
	leafKeys    xkmssdk.ServiceBackend
	serials     xkmssdk.StorageBackend
	revocations xkmssdk.StorageBackend
}

// newClusterCA builds the cluster CA from its full hierarchy (root and
// cluster intermediate) over its stores, and the caStore start-up inspects
// before it loads or creates that CA.
func newClusterCA(cfg *xkmssdk.TrustedCAMultiIdentityConfig, stores clusterCAStores) (xkmssdk.TrustedCA, caStore, error) {
	// The cluster CA keeps every CA key in the one runtime keystore its
	// custody strategy resolved, whatever StoreType a key names; leaf keys
	// (the TLS serving key) are created in the node-local leaf keystore.
	clusterKeys := func(string, xkmssdk.StoreType) (xkmssdk.ServiceBackend, error) {
		return stores.keys, nil
	}
	ca, err := xkmssdk.NewTrustedCAFromMultiIdentityConfig(&xkmssdk.TrustedCAMultiIdentityParams{
		Config:          cfg,
		KeyStore:        stores.leafKeys,
		CertStore:       stores.certs,
		SerialGen:       xkmssdk.NewSerialGenerator(xkmssdk.NewBackendStorage(stores.serials)),
		BackendForStore: clusterKeys,
		RevocationStore: stores.revocations,
	})
	// The root key is looked up in the shared runtime keystore: a node whose
	// certificate store is empty (a joiner with nothing staged) finds the
	// cluster's established key there, and start-up refuses rather than
	// creating a second root over it. The chain is recovered only from the
	// staged certificate set (adoptStagedClusterCACerts) or the hierarchy the
	// cluster published (importClusterCAHierarchy); a store that holds none
	// of the hierarchy is refused, never initialized with the root alone.
	return ca, caStore{identities: cfg.Identity, certs: stores.certs, certIDs: stores.certIDs, keys: clusterKeys, staged: true}, err
}

// adoptCA makes ca the node's certificate authority. The CA adapter built
// by NewServer takes it under its lock, so certificate logins already being
// served (the unified listeners start before initializeCA) see either no CA
// and fail closed, or this one. It also hands the CA to the composed XKMS
// service through bindCAToXKMSService, and wireTrustedCA hands the QuicBaaS
// facade the same CA.
//
// The CA is changed under the node-link credential's lock, the lock its
// issuance holds, and the cached credential is dropped with it, so no
// credential the previous CA issued is stored after the change.
func (s *Server) adoptCA(ca xkmssdk.TrustedCA) {
	s.nodeLinkCredential.adoptCA(&s.xkmsCA, ca)
	if err := s.registerFleetNodeProfile(); err != nil && s.logger != nil {
		// Fleet node certificates requested by profile name then fail with
		// the CA's typed profile-not-found error; nothing else depends on it.
		s.logger.Warnf("Fleet node certificate profile not registered: %v", err)
	}
	s.publishCAToAdapter()
	s.bindCAToXKMSService()
	s.wireTrustedCA()
}

// publishCAToAdapter hands the CA current now to the CA adapter. The CA is
// read under caPublishMu, never taken from the caller: a rotation overtaken by
// a later one then publishes the later CA, not the one it was called with.
func (s *Server) publishCAToAdapter() {
	if s.caAdapter == nil {
		return
	}
	s.caPublishMu.Lock()
	defer s.caPublishMu.Unlock()
	s.caAdapter.SetCA(s.clientCASnapshot().ca)
}

// wireTrustedCA hands the QuicBaaS facade the go-xkms CA adapter the REST
// and MCP transports serve, so the embedded transport's
// Security().TrustedCA() reaches the same CA (#1330). It runs both when the
// CA is adopted and when the facade is built, whichever comes second wins.
func (s *Server) wireTrustedCA() {
	s.mu.RLock()
	svc := s.quicBaaSService
	s.mu.RUnlock()
	if svc == nil {
		return
	}
	ca := s.trustedCAService()
	if ca == nil {
		return
	}
	if setter, ok := svc.(interface {
		SetTrustedCA(service.TrustedCAService)
	}); ok {
		setter.SetTrustedCA(ca)
	}
}

// bindCAToXKMSService hands the node's adopted CA to the composed XKMS
// service, so the canonical KeystoreService CA RPCs the go-xkms module serves
// on the node (SignCSR, which PIV enrollment over gRPC uses) sign with the
// same CA as the quicbaas CA adapter. It is a no-op until both the CA is
// adopted and the XKMS service resolves, and it is called from both places,
// whichever comes last. The configured SPIFFE trust domain is set on the
// service, and the CA is wrapped by withCallerTenant: issuance is bound to the
// authenticated caller's tenant, TCG issuance is refused to all but the system
// tenant, and a tenant's certificate carries its SPIFFE SAN under the
// configured trust domain. The CA is read under caPublishMu, so of two
// concurrent calls the later one binds the CA current at its read.
//
// The XKMS service is shared by every server in the process, and a server
// clears only the binding it made itself. An adopted CA that is no XKMS CA
// provider clears the binding when this server bound a CA before, so the
// service never signs with the CA it replaced; a server that never bound one
// leaves the service alone and does not even resolve it.
func (s *Server) bindCAToXKMSService() {
	s.caPublishMu.Lock()
	defer s.caPublishMu.Unlock()
	ca := s.clientCASnapshot().ca
	if ca == nil {
		return
	}
	pc, ok := ca.(xkmscaprovider.CA)
	if !ok {
		if s.logger != nil {
			s.logger.Warn("adopted CA does not implement the XKMS CA provider; canonical KeystoreService CA RPCs are unconfigured")
		}
		if !s.xkmsCABound {
			return
		}
	}
	x, err := xkmssdk.Get()
	if err != nil || x == nil {
		return
	}
	if !ok {
		x.SetCA(nil)
		s.xkmsCABound = false
		return
	}
	trustDomain := ""
	if s.config != nil {
		trustDomain = s.config.IAM.SPIFFETrustDomain
	}
	x.SetSPIFFETrustDomain(trustDomain)
	x.SetCA(withCallerTenant(pc, ca, trustDomain))
	s.xkmsCABound = true
}

// issueTLSCertFromExternalCA configures TLS using the externally injected CA.
// If a pre-issued TLS certificate was provided via WithTLSCertificate, it is
// used directly. Otherwise a new server certificate is issued through the
// external CA following the same SAN/CN logic as internal CA issuance.
func (s *Server) issueTLSCertFromExternalCA() error {
	// If a pre-issued certificate was provided, use it directly
	if s.opts.tlsCertificate != nil {
		s.logger.Info("Using pre-issued TLS certificate — skipping certificate issuance")
		s.tlsConfig = &tls.Config{
			Certificates: []tls.Certificate{*s.opts.tlsCertificate},
			MinVersion:   tls.VersionTLS13,
			NextProtos:   []string{"h2", "http/1.1"},
		}
		return s.applyClientCertPosture(s.tlsConfig)
	}

	// Issue a server TLS certificate through the external CA
	s.logger.Info("Issuing server TLS certificate from external CA")

	certCN := s.config.Server.Host
	if certCN == "" || certCN == "0.0.0.0" {
		certCN = "localhost"
	}

	serverRequest := &xkmssdk.TrustedCACertificateRequest{
		Subject: xkmssdk.TrustedCASubject{
			CommonName:   certCN,
			Organization: s.config.CA.RootOrganization,
		},
		SANS:  s.serverCertSANs(),
		Valid: s.config.CA.DefaultValidityDays,
	}

	if _, err := s.issueServerCert(context.Background(), s.xkmsCA, serverRequest); err != nil {
		return err
	}

	// Build key attributes for TLSConfig lookup
	keyAlgo := xkmssdk.AlgorithmECDSA
	if s.config.CA.RootKeyAlgorithm == "RSA" {
		keyAlgo = xkmssdk.AlgorithmRSA
	}
	keyConfig := &xkmssdk.KeyConfig{
		KeyAlgorithm:       keyAlgo,
		KeyType:            xkmssdk.KeyTypeStringTLS,
		Hash:               xkmssdk.HashSHA256,
		SignatureAlgorithm: xkmssdk.SigECDSAWithSHA256,
		StoreType:          xkmssdk.StoreSoftware,
		ECCConfig:          &xkmssdk.KeyECCConfig{Curve: xkmssdk.CurveP256},
	}
	if keyAlgo == xkmssdk.AlgorithmRSA {
		keyConfig.RSAConfig = &xkmssdk.KeyRSAConfig{KeySize: 2048}
		keyConfig.SignatureAlgorithm = xkmssdk.SigSHA256WithRSA
		keyConfig.ECCConfig = nil
	} else {
		switch s.config.CA.RootKeyCurve {
		case "P-384":
			keyConfig.ECCConfig = &xkmssdk.KeyECCConfig{Curve: xkmssdk.CurveP384}
			keyConfig.SignatureAlgorithm = xkmssdk.SigECDSAWithSHA384
		case "P-521":
			keyConfig.ECCConfig = &xkmssdk.KeyECCConfig{Curve: xkmssdk.CurveP521}
			keyConfig.SignatureAlgorithm = xkmssdk.SigECDSAWithSHA512
		}
	}

	serverKeyAttrs, err := xkmssdk.KeyAttributesFromConfig(keyConfig)
	if err != nil {
		return api.NewOperationFailedError("parse server key config for external CA", err)
	}
	serverKeyAttrs.CN = certCN

	// Get in-memory TLS config backed by the external CA's OpaqueKey.
	// ServerTLSConfig (not bare TLSConfig) makes server intent explicit
	// and silences the false-positive "ServerName not specified" WARN.
	s.tlsConfig, err = s.xkmsCA.ServerTLSConfig(context.Background(), serverKeyAttrs, false)
	if err != nil {
		return api.NewOperationFailedError("create server TLS config from external CA", err)
	}
	s.tlsConfig.MinVersion = tls.VersionTLS13
	// Advertise gRPC ALPN (h2) on the externally-issued TLS config so
	// the gRPC server's TLS handshake completes for clients that
	// negotiate HTTP/2.
	s.tlsConfig.NextProtos = []string{"h2", "http/1.1"}
	if err := s.applyClientCertPosture(s.tlsConfig); err != nil {
		return err
	}

	s.logger.Info("TLS certificate issued from external CA")
	return nil
}

// saveServerCert saves an issued certificate chain to a PEM file.
func saveServerCert(issued *xkmssdk.TrustedCAIssuedCertificate, certPath string) error {
	certDir := filepath.Dir(certPath)
	// #nosec G301 - Certs directory needs 0750 for group access
	if err := os.MkdirAll(certDir, 0750); err != nil {
		return api.NewDataDirOperationError("server.saveServerCert", "create certs directory", certDir, err)
	}

	// Build full chain PEM: server cert + CA cert
	var fullChainPEM []byte
	fullChainPEM = append(fullChainPEM, issued.CertificatePEM...)
	if issued.CACertificatePEM != nil {
		fullChainPEM = append(fullChainPEM, issued.CACertificatePEM...)
	}
	if issued.ChainPEM != nil {
		fullChainPEM = append(fullChainPEM, issued.ChainPEM...)
	}

	// Write cert file
	// #nosec G306 - Server cert needs 0640 for group read access
	if err := os.WriteFile(certPath, fullChainPEM, 0640); err != nil {
		return api.NewDataDirOperationError("server.saveServerCert", "write server certificate", certPath, err)
	}

	return nil
}

// initDataPlaneEncryptor builds the canonical data-plane StorageBarrier and
// derives the single atrest.Encryptor from it. This must run BEFORE
// initVectorStorage and initTimeSeriesStorage, which need the encryptor to open their Pebble stores
// with FS-level AES-256-GCM encryption.
//
// The encryptor is stored on s.dataPlaneEncryptor. When the data-plane barrier
// cannot be constructed (no DataDir, construction error) the encryptor is a
// no-op and all stores open in plaintext, preserving backward compatibility.
func (s *Server) initDataPlaneEncryptor() error {
	dataPlaneBarrierSvc, rawBarrier, _, dataPlaneBarrierCloser, dpErr := buildDataPlaneBarrierService(s.config, slog.Default())
	if dpErr != nil {
		s.logger.Warnf("Data-plane barrier construction failed (%v) — stores will open in plaintext", dpErr)
	}
	if dataPlaneBarrierCloser != nil {
		s.dataPlaneBarrierCloser = dataPlaneBarrierCloser
	}
	if rawBarrier != nil {
		s.dataPlaneBarrier.Store(rawBarrier)
		s.logger.Info("Data-plane StorageBarrier constructed for at-rest encryption")
	}
	// Stash the service for later injection into the sharded client
	// (used by startService). Store via a package-level variable so
	// startService can pick it up without re-building the barrier.
	if dataPlaneBarrierSvc != nil {
		s.cachedDataPlaneBarrierSvc = dataPlaneBarrierSvc
	}
	// Build the single atrest.Encryptor. A nil barrier produces a no-op
	// Encryptor so callers do not need to nil-check before passing it on.
	s.dataPlaneEncryptor = qrdbsdk.NewAtRestEncryptor(rawBarrier)
	return nil
}

// startStorage initializes the storage layer based on the configured
// backend. For persistent backends (pebble, file), creates the data
// directory. For memory backend, no initialization is needed.
func (s *Server) startStorage() error {
	backend := s.config.Storage.Backend
	if backend == "" {
		backend = config.StorageBackendMemory
	}

	switch backend {
	case config.StorageBackendPebble, config.StorageBackendFile:
		dataDir := s.config.Storage.DataDir
		if dataDir == "" {
			return &StorageInitError{Backend: backend, Err: ErrDataDirRequired}
		}
		if err := os.MkdirAll(dataDir, 0750); err != nil {
			return &StorageInitError{Backend: backend, Err: err}
		}
		s.logger.WithFields(map[string]interface{}{
			"backend":  backend,
			"data_dir": dataDir,
		}).Info("Storage initialized")

	case config.StorageBackendMemory:
		s.logger.Info("Using in-memory storage (data will not persist across restarts)")

	default:
		s.logger.Infof("Using in-memory storage (unrecognized backend %q, falling back)", backend)
	}

	return nil
}

// startIndexes is a no-op. QuicBaaS operates as a BaaS client
// and does not host a local index manager.
func (s *Server) startIndexes() error {
	s.logger.Info("Index initialization skipped (BaaS client mode)")
	return nil
}

// startKMS initializes the KMS infrastructure when KMS is enabled in
// configuration. When s.config.KMS.Enabled is false, this is a no-op and
// s.kmsManager remains nil — callers that depend on the manager must check
// for nil before use. Build-tag gating still controls whether the KMS code
// is compiled into the binary at all.
func (s *Server) startKMS() error {
	if !s.config.KMS.Enabled {
		s.logger.Info("KMS service is disabled, skipping initialization")
		return nil
	}

	s.logger.Info("Initializing KMS infrastructure...")

	// Create logger adapter for XKMS
	logAdapter := logger.NewAdapter(s.logger)

	// Reuse the CA chain's key storage when available so that KEKs and
	// asymmetric CA keys share a single on-disk directory and a single XKMS
	// instance. This eliminates the two-chain problem: previously startKMS
	// created a parallel store under $DATA_DIR/kms-keys while initializeCA
	// had already registered $DATA_DIR/keys with the XKMS global singleton.
	// Wrap used one chain, unwrap saw the other → "cipher: message
	// authentication failed" on every first boot.
	//
	// When TLS is disabled (no CA chain) and a data directory is configured,
	// fall back to creating a file store under $DATA_DIR/xkms-keys so that
	// KEKs still survive restarts. Without a data directory (unit tests),
	// use the in-memory seam.
	var keyStorage xkmssdk.StorageBackend
	if s.xkmsKeyStorage != nil {
		// CA chain was initialised — reuse its storage root (canonical path).
		keyStorage = s.xkmsKeyStorage
		s.logger.Info("KMS key storage reusing CA chain storage (single XKMS key universe)")
	} else if dataDir := s.config.Storage.DataDir; dataDir != "" {
		xkmsKeysDir := filepath.Join(dataDir, "xkms-keys")
		var ksErr error
		keyStorage, ksErr = xkmssdk.NewFileStorageBackend(xkmsKeysDir)
		if ksErr != nil {
			return api.NewOperationFailedError("create KMS file key storage", ksErr)
		}
		s.logger.WithField("xkms_keys_dir", xkmsKeysDir).Info("KMS key storage backed by filesystem (TLS disabled)")
	} else {
		var ksErr error
		keyStorage, ksErr = newKMSKeyStorage()
		if ksErr != nil {
			return api.NewOperationFailedError("create key storage", ksErr)
		}
		s.logger.Info("KMS key storage backed by memory (no data directory configured)")
	}
	// Resolve the configured KMS crypto backend through the central resolver so
	// hardware backends are honored instead of silently downgraded to software.
	// Precedence (highest first):
	//   1. crypto.subsystems.kms       — per-subsystem override
	//   2. crypto.backend              — process-wide crypto default (applied
	//                                    when the subsystem spec is unset/"auto")
	//   3. kms.backend                 — legacy field, honored only when NO
	//                                    crypto.* backend is configured at all
	// An unset chain leaves spec.Backend == "", which the resolver treats as
	// hardware-prefer auto-detection (TPM2 if present, else software). With no
	// hardware the resolved backend is software — byte-for-byte the historical
	// behavior, so existing deployments are unaffected.
	kmsSpec := kmsBackendSpec(s.config)

	resolver := NewBackendResolver(s.config)
	resolvedBackend, err := resolver.Resolve(kmsSpec)
	if err != nil {
		// A configured-but-not-compiled or unknown backend is a hard, typed
		// failure (BackendNotCompiledError / UnknownBackendError) — never a
		// silent downgrade to software.
		return api.NewOperationFailedError("resolve KMS backend", err)
	}
	backendName := string(resolvedBackend)

	// Construct the resolved backend with the PERSISTENT key store built above so
	// KMS keys survive restarts. The resolver centralises all build-tag /
	// hardware-prefer dispatch; startKMS only injects persistence.
	primaryBackend, err := buildKMSServiceBackendFn(resolver, kmsSpec, keyStorage)
	if err != nil {
		return api.NewOperationFailedError("construct KMS backend", err)
	}
	s.logger.WithField("backend", backendName).Info("KMS crypto backend resolved")

	// Initialize XKMS with the resolved backend, registered under its type name.
	keyVersions, err := s.keyVersionStore()
	if err != nil {
		return api.NewOperationFailedError("create key version store", err)
	}
	xkmsConfig := &dbxkms.Config{
		DefaultBackend: backendName,
		Backends: map[string]xkmssdk.ServiceBackend{
			backendName: primaryBackend,
		},
		KeyVersions: keyVersions,
		Logger:      logAdapter,
	}

	if err := initXKMS(xkmsConfig); err != nil {
		if !errors.Is(err, dbxkms.ErrAlreadyInitialized) {
			return api.NewOperationFailedError("initialize XKMS", err)
		}
		// initializeCA already initialized the global singleton from the CA
		// storage root. Its "software" registration is the UNIFIED software
		// backend (PKCS#8 asymmetric + AES symmetric) over the SAME store
		// resolved above, so when the KMS backend resolves to software there
		// is nothing to add. A resolved NON-software backend (tpm2 / pkcs11 /
		// cloud KMS) is not part of the CA registration and MUST be added to
		// the running service — anything else would silently degrade KMS to
		// software-only crypto.
		if slices.Contains(dbxkms.Backends(), backendName) {
			s.logger.WithField("backend", backendName).Info(
				"XKMS already initialized — KMS reusing registered backend")
		} else {
			if regErr := registerXKMSBackendFn(backendName, primaryBackend); regErr != nil {
				return api.NewOperationFailedError("register KMS backend with XKMS", regErr)
			}
			s.logger.WithField("backend", backendName).Info(
				"XKMS already initialized — KMS backend added to running service")
		}
	} else {
		s.ownsXKMS = true
	}

	// Create BackendFactory to manage multiple backends via registry
	factory, err := newKMSBackendFactory(&kms.BackendFactoryConfig{
		Logger:              logAdapter,
		EnabledBackends:     s.config.KMS.EnabledBackends,
		HealthCheckInterval: 30,
		KeyNameStoreFor: kmsKeyOwnerStores(keyStorage, func() (xkmssdk.StorageBackend, error) {
			return s.kmsReplicatedKeyOwnerStore(keyStorage)
		}),
	})
	if err != nil {
		return api.NewOperationFailedError("create backend factory", err)
	}

	// Initialize factory from go-xkms's available backends
	ctx := context.Background()
	if err := initFromXKMSFn(factory, ctx, s.config.KMS.EnabledBackends); err != nil {
		return api.NewOperationFailedError("initialize KMS backends from XKMS", err)
	}

	// Get the registry populated with backends
	registry := factory.Registry()

	s.logger.WithFields(map[string]interface{}{
		"backends_count": len(registry.List()),
		"backends":       dbxkms.Backends(),
	}).Info("KMS backend registry initialized from go-xkms")

	// Create KMS Manager with the registry
	kmsMgr, err := newKMSServiceFn(&kms.KMSServiceOptions{
		Registry:         registry,
		Logger:           logAdapter,
		CacheKeyMaterial: s.config.KMS.Cache.Enabled,
	})
	if err != nil {
		return api.NewOperationFailedError("create KMS manager", err)
	}

	s.kmsManager = kmsMgr
	s.logger.WithFields(map[string]interface{}{
		"backends_count": kmsMgr.BackendCount(),
	}).Info("KMS manager initialized with backend registry")

	return nil
}

// kmsBackendSpec is the KMS crypto backend cfg selects, by the precedence
// startKMS documents: crypto.subsystems.kms, then crypto.backend, then the
// legacy kms.backend when no crypto.* backend is set.
func kmsBackendSpec(cfg *config.Config) BackendSpec {
	spec := BackendSpec{
		Backend: cfg.Crypto.Subsystems.KMS.Backend,
		KeyRef:  cfg.Crypto.Subsystems.KMS.KeyRef,
	}
	if config.IsAutoBackend(spec.Backend) && cfg.Crypto.Backend != "" {
		spec.Backend = cfg.Crypto.Backend
	}
	if spec.Backend == "" {
		spec.Backend = cfg.KMS.Backend
	}
	if spec.KeyRef == "" {
		spec.KeyRef = cfg.Crypto.KeyRef
	}
	return spec
}

// kmsKeyOwnerStores returns the chooser that picks each registered KMS
// backend's XKMS ownership proofs and key-name markers store from where that
// backend's key material lives: the node-local store for backends whose key
// material is on this node, the replicated store for backends every node
// shares. So the node-local CA software backend never writes to the
// replicated store when the primary backend is shared. The replicated store
// is opened on first use and reused after that; a failed open is returned and
// not cached, so the next call opens again. The backend factory calls the
// chooser under its own lock.
func kmsKeyOwnerStores(local xkmssdk.StorageBackend, replicated func() (xkmssdk.StorageBackend, error)) func(backendName string) (xkmssdk.StorageBackend, error) {
	var shared xkmssdk.StorageBackend
	return func(backendName string) (xkmssdk.StorageBackend, error) {
		if backendName != "" && kmsBackendNodeLocal(config.BackendType(backendName)) {
			return local, nil
		}
		if shared != nil {
			return shared, nil
		}
		store, err := replicated()
		if err != nil {
			return nil, err
		}
		if store == nil {
			return nil, fmt.Errorf("replicated KMS key owner store for backend %q is nil", backendName)
		}
		shared = store
		return shared, nil
	}
}

// kmsReplicatedKeyOwnerStore opens the key owner store on the replicated
// cluster shard. startKMS runs before the sharded client exists, so it builds
// one from the running qrdb node; with neither it returns local.
func (s *Server) kmsReplicatedKeyOwnerStore(local xkmssdk.StorageBackend) (xkmssdk.StorageBackend, error) {
	client := s.qrdbClient
	if client == nil {
		node := s.getQRDBNode()
		if node == nil {
			s.logger.Warn("No qrdb node: KMS key ownership proofs stay on this node")
			return local, nil
		}
		client = newNodeBackedShardedClient(node)
	}
	shardClient, err := client.ForShard(clusterCAShardID)
	if err != nil {
		return nil, err
	}
	return xkmssdk.NewStoragePrefixBackend(xkmssdk.NewQRDBStorageBackend(shardClient.KV()), "kms-key-owners/")
}

// startSecrets initializes the secrets manager unconditionally when the
// secrets package is compiled into the binary. Per operator decision
// (2026-04-22): "if the feature has been compiled into the binary then it's
// enabled". The previous Enabled config gate caused platformd to FATAL on
// App.Init for any node whose config carried kms:// URIs (TPM PINs, CA
// passwords, ACME account keys) when QuicBaaS Secrets defaulted to disabled.
// Build-tag gating still controls whether the secrets code is compiled into
// the binary at all; cfg.Secrets.Enabled is no longer consulted here.
func (s *Server) startSecrets() error {
	s.logger.Info("Initializing Secrets manager...")

	// Secrets live on the one embedded qrdb node, in the platform shard.
	// startService calls this once the node's client exists and before the
	// facade captures the manager (issue #138). There is no in-memory
	// fallback: a second store beside the node would hold secrets that die
	// with the process.
	if s.qrdbClient == nil {
		return api.NewOperationFailedError("start secrets manager", ErrSecretsNeedNode)
	}
	backend := secrets.NewKVBackend(s.GetKVStore(qbshards.PlatformShardID))
	s.logger.Info("Secrets backend: the embedded qrdb node's platform shard")

	// Create secrets manager with logger adapter.
	//
	// Locker is intentionally nil: the Manager's EnsureSecret falls back to a
	// process-local sync.Mutex keyed by secret path, which is correct for
	// single-node deployments. Distributed locking via qrdb's lock.Service
	// can be wired here in a future phase for multi-node cluster mode.
	atRestEncrypted, err := secretsAtRestEncrypted(context.Background(), s.nodeBarrier())
	if err != nil {
		return api.NewOperationFailedError("resolve secrets seal state", err)
	}
	if !atRestEncrypted {
		s.logger.Warn("Secrets require a configured seal: secret reads and writes are refused until seal.enabled is true with a strategy other than none")
	}
	logAdapter := logger.NewAdapter(s.logger)
	secretsMgr, err := newSecretsMgr(&secrets.ManagerOptions{
		Backend: backend,
		Logger:  logAdapter,
		Locker:  nil,
		// Bounds the versions each secret keeps; scheduled rotations
		// write a version per interval, so without it they grow forever.
		MaxVersions:     secretsMaxVersions(s.config),
		AtRestEncrypted: atRestEncrypted,
	})
	if err != nil {
		return api.NewOperationFailedError("create secrets manager", err)
	}

	s.secretsManager = secretsMgr
	s.logger.Info("Secrets manager initialized")

	return nil
}

// secretsMaxVersions is the secrets.versioning.max_versions bound the
// Manager prunes to; 0 (keep every version) when it is unset or the
// configuration is absent. The backends version every write whatever
// versioning.enabled says, so the bound applies either way.
func secretsMaxVersions(cfg *config.Config) int {
	if cfg == nil || cfg.Secrets.Versioning.MaxVersions < 0 {
		return 0
	}
	return cfg.Secrets.Versioning.MaxVersions
}

// startCatalogManager initializes the catalog manager, backend manager, and background workers
// if object storage is configured or enabled via environment variable.
// newObjectStoreResolver builds the object store config resolver shared by the
// reencrypt worker and the object storage service. The cluster defaults carry
// the resolved primary backend, so a request without a target backend always
// reaches a configured backend.
func (s *Server) newObjectStoreResolver() (*config.ObjectStoreResolver, error) {
	primary, err := s.config.ObjectStorage.ResolvePrimaryBackend()
	if err != nil {
		return nil, err
	}
	defaults := config.DefaultObjectStoreDefaults()
	defaults.PrimaryBackend = primary
	fullConfig := &config.ObjectStoreFullConfig{
		Backends: s.config.ObjectStorage.Backends,
		Defaults: *defaults,
	}
	nodeConfig := &config.NodeObjectStorageConfig{
		EnabledBackends: slices.Sorted(maps.Keys(s.config.ObjectStorage.Backends)),
	}
	return config.NewObjectStoreResolver(fullConfig, nodeConfig), nil
}

func (s *Server) startCatalogManager() error {
	// Skip if object storage is neither configured with backends nor enabled
	if !s.config.ObjectStorage.Enabled && len(s.config.ObjectStorage.Backends) == 0 {
		s.logger.Info("Object storage not configured, skipping catalog manager initialization")
		return nil
	}

	s.logger.Info("Initializing catalog manager for object storage...")

	// If enabled but no backends configured, create a default memory backend
	if s.config.ObjectStorage.Enabled && len(s.config.ObjectStorage.Backends) == 0 {
		s.logger.Info("Object storage enabled without backends, creating default memory backend")
		if s.config.ObjectStorage.Backends == nil {
			s.config.ObjectStorage.Backends = make(map[string]*config.StorageBackendConfig)
		}
		s.config.ObjectStorage.Backends["default"] = &config.StorageBackendConfig{
			Type:        "memory",
			Config:      map[string]string{},
			Description: "Auto-created default memory backend",
		}
	}

	// Refuse to start when no primary backend can be resolved: a request
	// without a target backend must never fall back to an empty name.
	if _, err := s.config.ObjectStorage.ResolvePrimaryBackend(); err != nil {
		return err
	}

	// Create logger adapter
	logAdapter := logger.NewAdapter(s.logger)

	// The catalog of object metadata is stored in go-qrdb, on the node's own
	// client under the system catalog namespace. Shutdown stops the catalog
	// manager before it closes the qrdb node, so the catalog never writes to a
	// closed node.
	catalogKV, err := newCatalogKV(s)
	if err != nil {
		return api.NewOperationFailedError("create catalog storage", err)
	}
	catalogStorage, err := newCatalogStore(catalogKV)
	if err != nil {
		_ = catalogKV.Close()
		return api.NewOperationFailedError("create catalog storage", err)
	}

	// Create catalog manager
	catalogMgr, err := newCatalogMgr(&catalog.ManagerConfig{
		Storage: catalogStorage,
		Logger:  logAdapter,
	})
	if err != nil {
		return api.NewOperationFailedError("create catalog manager", err)
	}

	s.catalogManager = catalogMgr
	s.mu.Lock()
	s.catalogKV = catalogKV
	s.mu.Unlock()
	s.logger.Info("Catalog manager initialized")

	// Create backend manager for storage backends
	backendMgrConfig := catalog.DefaultBackendManagerConfig()
	backendMgr, err := newBackendMgr(backendMgrConfig)
	if err != nil {
		return api.NewOperationFailedError("create backend manager", err)
	}

	// Register configured storage backends
	for name, backendConfig := range s.config.ObjectStorage.Backends {
		cfg := &catalog.BackendConfig{
			Type:     backendConfig.Type,
			Enabled:  true,
			Settings: backendConfig.Config,
		}
		if err := backendMgr.RegisterBackend(name, cfg); err != nil {
			s.logger.WithFields(map[string]interface{}{
				"backend": name,
				"type":    backendConfig.Type,
				"error":   err.Error(),
			}).Warn("Failed to register storage backend, continuing without it")
		} else {
			s.logger.WithFields(map[string]interface{}{
				"backend": name,
				"type":    backendConfig.Type,
			}).Info("Registered storage backend")
		}
	}

	s.backendManager = backendMgr
	s.logger.Info("Backend manager initialized")

	// Create worker manager for background tasks
	workerMgr := catalog.NewWorkerManager(logAdapter)
	s.workerManager = workerMgr

	// Create default worker configuration with reasonable defaults
	workerConfig := catalog.DefaultWorkerConfig()

	// Create and register background workers
	replicationWorker, err := newReplicationWorkerFn(catalogMgr, backendMgr, workerConfig, logAdapter)
	if err != nil {
		s.logger.WithError(err).Warn("Failed to create replication worker")
	} else {
		if err := workerMgrRegisterFn(workerMgr, replicationWorker); err != nil {
			s.logger.WithError(err).Warn("Failed to register replication worker")
		} else {
			s.logger.Info("Registered replication worker")
		}
	}

	archiveWorker, err := newArchiveWorkerFn(catalogMgr, backendMgr, workerConfig, logAdapter)
	if err != nil {
		s.logger.WithError(err).Warn("Failed to create archive worker")
	} else {
		if err := workerMgrRegisterFn(workerMgr, archiveWorker); err != nil {
			s.logger.WithError(err).Warn("Failed to register archive worker")
		} else {
			s.logger.Info("Registered archive worker")
		}
	}

	verifyWorker, err := newVerifyWorkerFn(catalogMgr, backendMgr, workerConfig, logAdapter)
	if err != nil {
		s.logger.WithError(err).Warn("Failed to create verify worker")
	} else {
		if err := workerMgrRegisterFn(workerMgr, verifyWorker); err != nil {
			s.logger.WithError(err).Warn("Failed to register verify worker")
		} else {
			s.logger.Info("Registered verify worker")
		}
	}

	retentionConfig := catalog.DefaultRetentionWorkerConfig()
	retentionWorker, err := newRetentionWorkerFn(catalogMgr, backendMgr, retentionConfig, logAdapter)
	if err != nil {
		s.logger.WithError(err).Warn("Failed to create retention worker")
	} else {
		if err := workerMgrRegisterFn(workerMgr, retentionWorker); err != nil {
			s.logger.WithError(err).Warn("Failed to register retention worker")
		} else {
			s.logger.Info("Registered retention worker")
		}
	}

	// ReencryptWorker - re-encrypts objects when keys are rotated
	if s.kmsManager != nil {
		dekProvider, dekErr := newKMSDEKProviderFn(&catalog.KMSDEKProviderConfig{
			KMSManager: s.kmsManager,
			Logger:     logAdapter,
		})
		if dekErr != nil {
			s.logger.WithError(dekErr).Warn("Failed to create DEK provider, reencrypt worker will not be registered")
		} else {
			configResolver, resolverErr := s.newObjectStoreResolver()
			if resolverErr != nil {
				return resolverErr
			}

			encryptionMgr, encErr := newEncryptionManagerFn(dekProvider, configResolver)
			if encErr != nil {
				s.logger.WithError(encErr).Warn("Failed to create encryption manager, reencrypt worker will not be registered")
			} else {
				reencryptConfig := catalog.DefaultReencryptWorkerConfig()
				reencryptWorker, reencryptErr := newReencryptWorkerSeamFn(catalogMgr, backendMgr, encryptionMgr, reencryptConfig, logAdapter)
				if reencryptErr != nil {
					s.logger.WithError(reencryptErr).Warn("Failed to create reencrypt worker")
				} else {
					if err := workerMgrRegisterFn(workerMgr, reencryptWorker); err != nil {
						s.logger.WithError(err).Warn("Failed to register reencrypt worker")
					} else {
						s.logger.Info("Registered reencrypt worker with KMS-backed DEK provider")
					}
				}
			}
		}
	}

	// Start all registered workers
	if err := workerMgrStartAllFn(workerMgr, context.Background()); err != nil {
		s.logger.WithError(err).Warn("Failed to start some background workers")
	}

	s.logger.WithFields(map[string]interface{}{
		"backends_count": len(s.config.ObjectStorage.Backends),
		"workers_count":  workerMgr.WorkerCount(),
	}).Info("Object storage catalog, backend manager, and background workers initialized")

	return nil
}

// defaultCatalogKV returns the KV the object catalog is stored in: go-qrdb,
// through the qrdb node's own client, under the system catalog namespace.
// The node exists before startCatalogManager runs in both standalone and
// clustered modes; a server without a live node has no catalog and fails
// closed with ErrCatalogNeedsQRDB.
//
// Catalog batches commit through catalogTransactor, so every catalog write
// commits atomically in the node's mode, or the catalog does not start.
func defaultCatalogKV(s *Server) (catalog.KV, error) {
	node := s.getQRDBNode()
	if node == nil {
		return nil, ErrCatalogNeedsQRDB
	}
	client := node.Client()
	if client == nil {
		return nil, ErrCatalogNeedsQRDB
	}
	txn, err := s.catalogTransactor(context.Background(), client.Transaction(), client.Batch(), client.KV())
	if err != nil {
		return nil, err
	}
	return catalog.NewQRDBKV(client.KV(), txn, catalog.DefaultQRDBNamespace)
}

// catalogTransactor picks the substrate the object catalog commits its
// batches through, proven before the catalog starts.
//
// The qrdb transaction plane commits a batch atomically, so it is used
// whenever it answers, in every mode. A standalone qrdb client may hand back
// a transaction handle with no servicer behind it (the case
// verifyTransactionPlane exists for); a single-node mode then commits through
// the node's qrdb batch plane, which applies a batch all together or not at
// all, proven with a probe batch before the catalog starts. When neither
// plane answers the catalog fails closed, rather than committing op by op
// and leaving an entry without its index keys after a failed write. A
// cluster-like mode has no fallback: a catalog written outside raft would
// diverge between nodes, so a silent plane there is fatal.
func (s *Server) catalogTransactor(ctx context.Context, tx cas.Transactor, batch transport.BatchClient, kv catalogKeyReader) (cas.Transactor, error) {
	planeErr := ErrCatalogNeedsQRDB
	if tx != nil {
		planeErr = verifyTransactionPlane(ctx, tx)
		if planeErr == nil {
			return tx, nil
		}
	}
	if config.IsClusterLikeMode(s.getEffectiveMode()) {
		return nil, fmt.Errorf("object catalog: qrdb transaction plane unavailable: %w", planeErr)
	}
	if batch == nil {
		return nil, planeErr
	}
	probeKey := []byte(catalogBatchProbeKey)
	probe := []transport.Op{
		{Type: transport.OpPut, Key: probeKey, Value: []byte("probe")},
		{Type: transport.OpDelete, Key: probeKey},
	}
	if _, err := batch.ExecuteBatch(ctx, probe); err != nil {
		return nil, fmt.Errorf("object catalog: no atomic write plane: %w", errors.Join(planeErr, err))
	}
	return &catalogBatchTransactor{batch: batch, kv: kv}, nil
}

// catalogBatchProbeKey is the key the boot probe of the batch plane writes
// and deletes in one batch.
const catalogBatchProbeKey = "__sys:catalog-probe/boot"

// stopCatalogManager shuts down the catalog manager.
func (s *Server) stopCatalogManager() error {
	if s.catalogManager == nil {
		return nil
	}

	// The state backend's locks are in the catalog's KV, and the REST
	// listeners are still up: no lock is granted from here on.
	if !s.stateBackendGate.close(stateGateGrace, stateGateLimit) {
		s.logger.Warn("state backend requests still running while the catalog manager closes")
	}

	s.logger.Debug("Closing catalog manager...")
	if err := s.catalogManager.Close(); err != nil {
		return api.NewOperationFailedError("close catalog manager", err)
	}

	s.catalogManager = nil
	s.mu.Lock()
	s.catalogKV = nil
	s.mu.Unlock()
	s.logger.Debug("Catalog manager closed")
	return nil
}

// stopBackendManager shuts down the backend manager and all storage backends.
func (s *Server) stopBackendManager() error {
	if s.backendManager == nil {
		return nil
	}

	s.logger.Debug("Closing backend manager...")
	if err := s.backendManager.Close(); err != nil {
		return api.NewOperationFailedError("close backend manager", err)
	}

	s.backendManager = nil
	s.logger.Debug("Backend manager closed")
	return nil
}

// stopWorkerManager shuts down all background workers.
func (s *Server) stopWorkerManager() error {
	if s.workerManager == nil {
		return nil
	}

	s.logger.Debug("Stopping background workers...")
	if err := s.workerManager.StopAll(); err != nil {
		return api.NewOperationFailedError("stop worker manager", err)
	}

	s.workerManager = nil
	s.logger.Debug("Background workers stopped")
	return nil
}

// startBackupManager initializes the backup manager if enabled in config.
func (s *Server) startBackupManager() error {
	// Skip if backup is not enabled
	if !s.config.Backup.Enabled {
		s.logger.Info("Backup service is disabled, skipping initialization")
		return nil
	}

	s.logger.Info("Initializing backup manager...")

	// Determine where backups go, with every setting the store reads
	storageBackend, storageConfig, err := backupDestination(s.config)
	if err != nil {
		return err
	}

	// Determine compression type
	var compression backup.CompressionType
	switch s.config.Backup.DefaultCompression {
	case "none":
		compression = backup.CompressionNone
	case "gzip":
		compression = backup.CompressionGzip
	case "zstd", "":
		compression = backup.CompressionZstd
	default:
		compression = backup.CompressionZstd
	}

	// Determine encryption type
	var encryption backup.EncryptionType
	var encryptionKey []byte
	switch s.config.Backup.DefaultEncryption {
	case "aes-256-gcm":
		if s.config.Backup.EncryptionKey != "" {
			encryption = backup.EncryptionAES256GCM
			var err error
			encryptionKey, err = base64.StdEncoding.DecodeString(s.config.Backup.EncryptionKey)
			if err != nil {
				encryptionKey = []byte(s.config.Backup.EncryptionKey)
			}
			if len(encryptionKey) != 32 {
				return api.NewEncryptionKeySizeError("server.startBackupManager", 32, len(encryptionKey))
			}
		} else {
			s.logger.WithFields(map[string]interface{}{
				"component": "server",
			}).Warn("AES-256-GCM encryption configured but no key provided, disabling backup encryption")
			encryption = backup.EncryptionNone
		}
	case "none", "":
		encryption = backup.EncryptionNone
	default:
		return api.NewUnsupportedValueError("server.startBackupManager", "backup.default_encryption",
			s.config.Backup.DefaultEncryption+" (supported: none, aes-256-gcm)")
	}

	// Determine timeout
	timeout := s.config.Backup.Timeout
	if timeout == 0 {
		timeout = 30 * time.Minute
	}

	// Determine work directory
	workDir := s.config.Backup.WorkDir
	if workDir == "" {
		workDir = filepath.Join(s.config.Storage.DataDir, "backup-work")
	}

	// Create backup config
	backupConfig := &backup.Config{
		StorageBackend:     storageBackend,
		StorageConfig:      storageConfig,
		DefaultCompression: compression,
		DefaultEncryption:  encryption,
		EncryptionKey:      encryptionKey,
		WorkDir:            workDir,
		Timeout:            timeout,
	}

	// The backup manager's data store is the embedded qrdb node's live
	// platform-shard keyspace. It resolves the node per call and fails
	// closed when no node is running, so startup without a node still
	// succeeds.
	s.backupStorage = newBackupLiveStorage(s.backupLiveStore)

	// Create the backup manager
	mgr, err := backup.NewBackupManager(backupConfig, s.backupStorage, s.raftNode, s.logger)
	if err != nil {
		// Clean up storage on failure
		if closeErr := s.backupStorage.Close(); closeErr != nil {
			s.logger.WithError(closeErr).Warn("Failed to close backup storage during cleanup")
		}
		s.backupStorage = nil
		return api.NewOperationFailedError("create backup manager", err)
	}
	s.backupManager = mgr

	s.logger.Info("Backup manager initialized successfully")
	return nil
}

// stopBackupManager shuts down the backup manager.
// attachIAMComponents builds the IAM subsystem and hands it to the service
// facade, and is the one place that decides what an IAM failure means.
//
// A FAILURE ABORTS STARTUP. It used to be downgraded to a warning and the boot
// continued, which is the fail-open this closes (#170): every IAM accessor on
// the service facade returns (nil, nil) when no provider was set — not an
// error — so a caller checking `err != nil` sees success and a nil store. The
// server then serves with authentication and tenancy absent, and nothing on the
// request path can tell that from a deployment that has no IAM by design.
//
// Refusing to start is available BECAUSE those two cases are already
// distinguishable at this seam, and it is worth being explicit about why:
//
//	(nil, nil) — IAM does not apply to this deployment. initializeIAMComponents
//	             returns it when there is no qrdb client (BaaS client mode,
//	             storage skipped). Supported, and still supported: it does not
//	             travel through the error branch.
//	(nil, err) — IAM was configured and could not be built. The operator asked
//	             for authentication and tenancy and does not have them.
//
// So failing closed on the error cannot break the IAM-less deployment, which is
// the thing that would have made this the wrong call.
//
// Refusing to START rather than starting with IAM-dependent surfaces returning
// 503: the damage is not confined to IAM endpoints. Authentication and tenancy
// are what everything else is served THROUGH, so a partial boot would keep
// serving the rest of the surface in exactly the unauthenticated state the
// issue reports. A process that exits says so once, loudly, at the moment the
// operator can act on it; a process that serves says nothing.
//
// The sealed-boot path does not reach here in a failing state: the
// sealed-window phase (server.go initialize) blocks until the barrier is
// unsealed and tears its listeners down before the full boot proceeds, so a
// sealed node reaches startService already unsealed.
func (s *Server) attachIAMComponents(svc service.QuicBaaS) error {
	iamComponents, err := initIAMComponentsFn(s)
	if err != nil {
		return api.NewOperationFailedError("initialize IAM components", err)
	}
	if iamComponents == nil {
		s.logger.Info("IAM components not configured for this deployment; IAM surfaces are unavailable")
		s.iamReady.Store(true)
		return nil
	}

	s.iamComponents = iamComponents
	if gdpr := gdprManagerOf(iamComponents); gdpr != nil {
		s.startGDPRDeletionSweep(gdpr)
	}
	svc.SetIAMProvider(iamComponents)
	s.logger.Info("IAM components attached to service")

	// Bind the OIDC provider to the late-bound login session issuer that was
	// injected into the qrdb node before IAM init. This activates OIDC bearer
	// issuance for the node's in-process login ceremony.
	s.bindLoginCeremonyProvider(iamComponents)
	// Only now may the host-built gRPC servers (hostGRPCServers) be built:
	// before this point the facade has no federation manager or session
	// storage, and a server built over them would be cached for good.
	s.iamReady.Store(true)
	return nil
}

func (s *Server) stopBackupManager() error {
	if s.backupManager == nil {
		return nil
	}

	s.logger.Debug("Closing backup manager...")
	if err := closeBackupMgrFn(s.backupManager); err != nil {
		return api.NewOperationFailedError("close backup manager", err)
	}

	s.backupManager = nil

	// Release the live storage adapter; closing it leaves the qrdb node running.
	if s.backupStorage != nil {
		if err := s.backupStorage.Close(); err != nil {
			s.logger.WithError(err).Warn("Failed to close backup storage")
		}
		s.backupStorage = nil
	}

	s.logger.Debug("Backup manager closed")
	return nil
}

// startService creates the QuicBaaS facade used by all API servers.
func (s *Server) startService() error {
	s.logger.Info("Initializing QuicBaaS facade...")

	// Create service configuration
	shards := s.config.Server.Shards
	if len(shards) == 0 {
		shards = []uint64{1}
	}

	// Include vector shard in service config if vectors are enabled
	if s.config.Vector.Enabled {
		vectorShardID := s.config.Vector.ShardID
		if vectorShardID == 0 {
			vectorShardID = qbshards.PlatformShardID
		}
		vectorShardExists := false
		for _, sid := range shards {
			if sid == vectorShardID {
				vectorShardExists = true
				break
			}
		}
		if !vectorShardExists {
			shards = append(shards, vectorShardID)
		}
	}

	// Include time series shard in service config if timeseries is enabled
	if s.config.TimeSeries.Enabled {
		tsShardID := s.config.TimeSeries.ShardID
		if tsShardID == 0 {
			tsShardID = qbshards.PlatformShardID
		}
		tsShardExists := false
		for _, sid := range shards {
			if sid == tsShardID {
				tsShardExists = true
				break
			}
		}
		if !tsShardExists {
			shards = append(shards, tsShardID)
		}
	}

	svcConfig := &service.ServiceConfig{
		NodeID:                     s.config.Raft.NodeID,
		Mode:                       s.config.Server.Mode,
		Version:                    "1.0.0",
		Shards:                     shards,
		EnableAuth:                 false,
		EnableMetrics:              true,
		EnableScheduler:            s.config.Scheduler.Enabled,
		SchedulerTickInterval:      s.config.Scheduler.TickInterval,
		SchedulerMaxConcurrentJobs: s.config.Scheduler.MaxConcurrentJobs,
		TimeSeriesShardID:          s.config.TimeSeries.ShardID,
		TenantIsolation:            s.config.Security.TenantIsolation,
	}

	// Build the QuicBaaS service using the builder pattern
	builder := service.NewServiceBuilder().
		WithLogger(logger.NewAdapter(s.logger)).
		WithConfig(svcConfig)

	// Wire the raft node when present. On the qrdb-node path s.raftNode
	// is nil; the service builder tolerates nil raftNode when qrdbClient
	// is set (which it always is on the node path via newNodeBackedShardedClient).
	if s.raftNode != nil {
		builder = builder.WithRaftNode(s.raftNode)
	}

	// A secret read for a caller, as for a backend's credential references,
	// is decided by the node authorizer with the stored-user re-check.
	builder = builder.WithSecretReadAuthorizer(s.secretReadAuthorizer())

	// Add KMS manager if initialized
	if s.kmsManager != nil {
		builder = builder.WithKMSManager(s.kmsManager)
		builder = builder.WithKeyUseLogger(iam.NewNodeAuditLogger(s.ensureQRDBAuditSink()))
		s.logger.Info("KMS manager attached to service")

		cryptoMgr := crypto.NewMemoryCryptoManager(s.kmsManager)
		builder = builder.WithCryptoManager(cryptoMgr)
		s.logger.Info("CryptoManager attached to service")
	}

	// The secrets manager is attached AFTER the qrdb client is established
	// (below), so the facade captures the persistent KV-backed manager and
	// not the boot-window in-memory one — see the upgrade before
	// WithKVStoreProvider.

	// Add Object Storage dependencies if catalog manager is initialized
	if s.catalogManager != nil && s.backendManager != nil {
		builder = builder.WithCatalogManager(s.catalogManager)
		builder = builder.WithBackendManager(s.backendManager)
		s.logger.Info("Object storage catalog and backend managers attached to service")
		if len(s.config.ObjectStorage.Backends) > 0 {
			configResolver, err := s.newObjectStoreResolver()
			if err != nil {
				return err
			}
			builder = builder.WithObjectStoreConfigResolver(configResolver)
			s.logger.Info("Object storage config resolver attached to service")
		}

		if s.workerManager != nil {
			builder = builder.WithWorkerManager(s.workerManager)
			s.logger.Info("Object storage worker manager attached to service")
		}
	}

	// Add Vector service if initialized
	if s.vectorService != nil {
		builder = builder.WithVectorService(s.vectorService)
		s.logger.Info("Vector service attached to service builder")
	}

	// Add Time Series storage if initialized
	if s.timeSeriesStorage != nil {
		builder = builder.WithTimeSeriesStorage(s.timeSeriesStorage)
		s.logger.Info("Time series storage attached to service builder")
	}

	// Add Embedding manager if initialized
	if s.embeddingManager != nil {
		adapter := service.NewEmbeddingManagerAdapter(s.embeddingManager)
		builder = builder.WithEmbeddingManager(adapter)
		s.logger.Info("Embedding manager attached to service builder")
	}

	// Add Ollama service if initialized
	if s.ollamaService != nil {
		builder = builder.WithOllamaService(s.ollamaService)
		s.logger.Info("Ollama service attached to service builder")
	}

	// Add Backup manager if initialized
	if s.backupManager != nil {
		backupAdapter := service.NewBackupManagerAdapter(s.backupManager)
		builder = builder.WithBackupManager(backupAdapter)
		s.logger.Info("Backup manager attached to service builder")
	}

	// Initialize and add Cache manager
	cacheConfig := cache.Config{
		L1Size:          1000,
		L1TTL:           5 * time.Minute,
		CleanupInterval: 1 * time.Minute,
	}
	if s.config.Cache.Enabled {
		if s.config.Cache.MaxSize > 0 {
			cacheConfig.L1Size = s.config.Cache.MaxSize
		}
		if s.config.Cache.DefaultTTL > 0 {
			cacheConfig.L1TTL = s.config.Cache.DefaultTTL
		}
		if s.config.Cache.CleanupInterval > 0 {
			cacheConfig.CleanupInterval = s.config.Cache.CleanupInterval
		}
	}
	cacheMgr, err := newCacheManagerFn(cacheConfig, logger.NewAdapter(s.logger))
	if err != nil {
		s.logger.Warnf("Failed to initialize cache manager: %v", err)
	} else {
		s.cacheManager = cacheMgr
		builder = builder.WithCacheManager(cacheMgr)
		s.logger.Info("Cache manager attached to service builder")
	}

	// Initialize the qrdb ShardedClient before building the service so that
	// the KVStore provider (used by Scheduler during Build) can resolve shards.
	//
	// Standalone mode: s.qrdbNode is the real qrdb engine. All data-plane
	// operations go through node.Client(), which is backed by the in-process
	// embedded transport. The node owns the barrier, at-rest encryptor, and
	// all storage — quicbaas does not build duplicate stores here.
	//
	// Both standalone and clustered modes set s.qrdbNode via
	// initStandaloneQRDBNode / initClusteredQRDBNode respectively, so this
	// branch is the live path for all configured server modes.
	if node := s.getQRDBNode(); node != nil {
		// Standalone/clustered node path: back the ShardedClient with the
		// qrdb node's SDK client. All shard IDs resolve to the same client;
		// the embedded engine handles routing internally. The node's SDK
		// client already has barrier/ceremony/credential wired via its
		// embedded transport — no duplicate construction needed here.
		s.qrdbClient = newNodeBackedShardedClient(node)
		s.logger.Info("qrdb ShardedClient backed by real qrdb engine node")

		// Cluster members trust each other's platform CA as a client CA:
		// publish this node's bundle for the other members' listeners, then
		// keep the trusted set to the current members' bundles.
		if s.isClusterMode() {
			go s.runClusterClientCAPublisher()
		}

		// Populate s.ceremonyServices from the node's services so that the
		// gRPC barrier/ceremony adapters and REST /api/v1/init/* routes can
		// resolve the barrier and ceremony service without re-building the
		// stack.
		if svcs := node.Services(); svcs != nil && svcs.Barrier != nil {
			s.ceremonyServices = &CeremonyServices{
				Barrier:    svcs.Barrier,
				Credential: s.guardCredentialServicer(svcs.Credential),
				Ceremony:   svcs.Ceremony,
			}
			s.publishBarrierServicer(svcs.Barrier)
			// The native listeners serve credentials through the proxy
			// nodeBarrierServerOptions(true) installs: publish the node's
			// service to it, so native reads carry the lease check too.
			s.publishCredentialServicer(svcs.Credential)
			s.logger.Info("Node barrier/ceremony/credential services wired from qrdb node")
		} else {
			// Seal is disabled: the node exposes no seal-layer services and
			// its embedded transport carries no Barrier/Ceremony/Credential
			// servicers (qrdb wires them only when cfg.Seal.Enabled). Build
			// the bootstrap ceremony stack (manual credential + ceremony
			// service) plus an in-process qrdb SDK client over it so every
			// transport — REST, gRPC, QUIC, MCP, Unix, and the SDK embedded
			// transport — serves barrier, ceremony, and credential verbs
			// from the SAME instances during the bootstrap window (Phase 8
			// transport-parity rule).
			bootstrapServices, wireErr := buildBootstrapCeremonyServices(
				slog.Default(), s.config.Storage.DataDir)
			if wireErr != nil {
				return wireErr
			}

			// Issue from the platform xkms CA. Unlike the node-owned ceremony
			// service (which receives the CA through qrdbsdk.WithCeremonyCA at
			// node construction), this stack is built here, after initializeCA,
			// so the CA is attached directly to its core. Without it every
			// CA-dependent ceremony verb fails closed.
			if ca := s.ceremonyCAAdapter(); ca != nil {
				// Ceremony CSR signing resolves named role profiles
				// (security-officer, custodian, ...); register them before
				// any ceremony verb can reach the CA.
				if profErr := s.registerCeremonyProfiles(); profErr != nil {
					return profErr
				}
				bootstrapServices.Core.SetCA(ca)
				s.logger.Info("Bootstrap ceremony service bound to the platform xkms CA")
			} else {
				s.logger.Warn("Bootstrap ceremony service has no certificate authority: ceremony issuance will fail closed")
			}

			// The `barrier` CLI verbs must operate on the PERSISTENT
			// data-plane barrier over <dataDir>/seal — independent of
			// cfg.Seal.Enabled — so init/unseal state survives restarts and
			// status reports the configured strategy while uninitialised
			// (see buildDataPlaneBarrierService / strategyAwareBarrierService).
			// The node with seal disabled never opens the seal sub-store, so
			// there is no double-open. Only when no persistent DataDir
			// exists (all-nil return) does the bootstrap stack's in-memory
			// barrier remain the barrier servicer.
			dpSvc, rawBarrier, dpCeremonyCore, dpCloser, dpErr := buildDataPlaneBarrierService(
				s.config, slog.Default())
			if dpErr != nil {
				return dpErr
			}
			if dpSvc != nil {
				bootstrapServices.Barrier = dpSvc
				s.dataPlaneBarrierCloser = dpCloser
				s.publishDataPlaneBarrier(rawBarrier)
				// Bind the platform xkms CA to the persistent-barrier ceremony
				// core too, so officer CSR signing through the data-plane
				// barrier's officer verbs issues from the same CA as the
				// bootstrap ceremony stack.
				if dpCeremonyCore != nil {
					if ca := s.ceremonyCAAdapter(); ca != nil {
						dpCeremonyCore.SetCA(ca)
					}
				}
			}

			// Every direct credential read checks a generated credential's lease.
			bootstrapServices.Credential = s.guardCredentialServicer(bootstrapServices.Credential)
			bootstrapClient, clientErr := newBootstrapCeremonyClient(
				s.GetQRDBKVServicer(), s.GetQRDBAdminServicer(), bootstrapServices, s.pinBackend)
			if clientErr != nil {
				return clientErr
			}
			s.ceremonyServices = bootstrapServices
			s.bootstrapCeremonyClient = bootstrapClient
			// The proxy serves the direct barrier servicer, which keeps the
			// verified SO PIN and the Shamir counts the client adapter drops.
			s.publishBarrierServicer(bootstrapServices.Barrier)
			// The node's protocol servers serve credentials through the credential proxy.
			s.publishCredentialServicer(bootstrapServices.Credential)
			s.logger.Info("Bootstrap ceremony services wired (node seal disabled): persistent data-plane barrier + manual credential/ceremony")
		}
	}
	// Phase E: the else (legacy in-process transport) branch is removed.
	// s.qrdbNode is always set (both standalone and clustered modes build a
	// real qrdb node). The node-backed ShardedClient is the only code path.

	// Upgrade the secrets manager to the persistent KV backend NOW — after
	// the qrdb client exists, BEFORE the facade captures the manager
	// (issue #138). The facade snapshot is what REST, gRPC and the SDLC
	// module all serve; an upgrade after the facade is built reaches none of
	// them, leaving every client-stored secret in a manager that dies with
	// the process while the module's webhook resolution answers not_found.
	if s.qrdbClient != nil {
		if err := s.startSecrets(); err != nil {
			return err
		}
	}
	if s.secretsManager != nil {
		builder = builder.WithSecretsManager(s.secretsManager)
		s.logger.Info("Secrets manager attached to service")
	}

	// Add KVStore provider for Scheduler and other services
	builder = builder.WithKVStoreProvider(func(shardID uint64) interface{} {
		return s.GetKVStore(shardID)
	})
	s.logger.Info("KVStore provider attached to service builder")

	// On a clustered boot the scheduler must be the clustered one: leader-gated
	// and claim-arbitrated. Supplying nothing here is what a standalone boot
	// does, and the service builder reads that as "single node". A clustered
	// boot that cannot supply the whole set fails construction there rather
	// than silently running the single-node engine on every node (docs/18 V4).
	if clustering := s.schedulerClustering(); clustering != nil {
		builder = builder.WithSchedulerClustering(clustering)
		s.logger.Info("Clustered scheduler wiring attached to service builder",
			"node_id", clustering.NodeID)
	}
	if notice := s.standaloneRegistryNotice(); notice != "" {
		s.logger.Info(notice, "mode", s.getEffectiveMode())
	}

	// Back the project store and agent registry with the tenant-routed store
	// so they persist across restarts and a barrier-isolated tenant's records
	// land in that tenant's own barrier. Mutations are recorded on the same
	// audit trail as IAM changes.
	builder = builder.
		WithOrchestrationKVStore(s.durableKVStore()).
		WithOrchestrationAuditor(newOrchestrationStoreAuditor(s.auditLoggerForStores))
	s.logger.Info("Durable orchestration store attached to service builder")

	builder = builder.WithQRDBClient(s.qrdbClient)
	s.logger.Info("qrdb SDK client attached to service builder")

	// Thread the trusted-computing seam. The verifier half of
	// Security().Attestation() composes go-xkms pkg/attestation and is wired
	// unconditionally; the orchestration half stays nil until an embedding
	// application registers a ContainerAttestor via WithContainerAttestor,
	// at which point AttestContainer stops returning the typed
	// not-configured error. This mirrors the DANE publisher seam above.
	builder = builder.WithAttestationTrustAnchors(s.opts.attestationTrustAnchors)
	builder = builder.WithAttestationVerifier(s.opts.attestationVerifier)
	if s.opts.attestationVerifier != nil {
		s.logger.Info("Attestation verifier attached to service builder: the Verifier verbs delegate to it")
	}
	if s.opts.containerAttestor != nil {
		builder = builder.WithContainerAttestor(s.opts.containerAttestor)
		s.logger.Info("Container attestor attached to service builder")
	}
	servicePlane, err := s.composedServicePlaneRuntime()
	if err != nil {
		return fmt.Errorf("service plane: %w", err)
	}
	var resolve service.ServicePlaneResolver
	if servicePlane != nil {
		resolve = s.servicePlaneResolver(*servicePlane)
		builder = builder.WithServicePlane(resolve)
		// Abandoned claims (a crash mid-verb, a lost settlement) are
		// settled halted, so their owners can act on them again.
		s.startServicePlaneRecovery(resolve)
	}
	serviceJobs := serviceJobHandler(resolve)
	builder = builder.WithSchedulerHandler(serviceJobs.Name(), serviceJobs.Handler())
	if s.opts.measuredLaunch != nil {
		builder = builder.WithMeasuredLaunch(*s.opts.measuredLaunch)
		s.logger.Info("Measured launch attached to service builder")
	}

	// Wire the Certificate Authority into the service builder so the
	// CertificateService inside QuicBaaS can issue and revoke certificates
	// on behalf of in-process callers (Security().Certificate().*). The CA
	// is the same instance used for TLS bootstrap above; whether it was
	// supplied externally via WithCA or created internally by initializeCA,
	// it is now reachable through the service facade for callers such as
	// platformd's provisionDaemonIdentity.
	if s.xkmsCA != nil {
		// NewServer builds s.caAdapter before any listener starts and
		// initializeCA published the CA into it, so it is reused here and
		// never reassigned. Only a Server built without NewServer has none.
		caAdapter := s.caAdapter
		var caErr error
		if caAdapter == nil {
			caAdapter, caErr = newCAServiceAdapter(s.xkmsCA)
			if caErr == nil {
				s.caAdapter = caAdapter
			}
		}
		if caErr != nil {
			s.logger.Warnf("Failed to wire CA into service builder: %v", caErr)
		} else {
			// Propagate the operator-configured SPIFFE trust domain so issued
			// certificates carry their tenant-scoped SPIFFE URI SAN; login
			// derives the tenant from the verified peer certificate.
			caAdapter.SetSPIFFETrustDomain(s.config.IAM.SPIFFETrustDomain)
			builder = builder.WithCAService(caAdapter)
			s.caWired.Store(true)
			// Thread the application-supplied DANE publisher (if any) so
			// Trust().PublishDANE has a DNS hook. xkms ships none; when unset
			// PublishDANE returns a typed not-configured error.
			if s.opts.danePublisher != nil {
				builder = builder.WithDANEPublisher(s.opts.danePublisher)
			}
			s.logger.Info("CA service attached to service builder via TrustedCA adapter")

			// Compose the go-xkms ACME (RFC 8555) server off the same CA +
			// qrdb datastore and attach it to the facade. ACME is HTTP-native;
			// it is reachable over REST + the embedded transport only. A nil
			// servicer (ACME not configured) is benign; a construction error
			// is logged but does not abort startup.
			acmeSvc, acmeErr := s.buildACMEService(s.clientCASnapshot().ca, caAdapter)
			if acmeErr != nil {
				s.logger.Warnf("Failed to compose ACME service: %v", acmeErr)
			} else if acmeSvc != nil {
				builder = builder.WithACMEService(acmeSvc)
				s.logger.Info("ACME (RFC 8555) service attached to service builder")
			}
		}
	}

	// The SSH key store: barrier-sealed, never plaintext on disk. Built
	// last, after every fallible builder step, and closed if Build fails.
	sshClient, err := s.buildSSHClient()
	if err != nil {
		return err
	}
	if sshClient != nil {
		builder = builder.WithSSHClient(sshClient)
	}

	svc, err := builder.Build()
	if err != nil {
		if sshClient != nil {
			if closeErr := sshClient.Close(); closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}
		return api.NewOperationFailedError("create QuicBaaS", err)
	}

	// Checked before the facade serves a project delete: without the profile
	// that uses a project, the project would look free.
	if err := s.checkRecordedProfiles(context.Background()); err != nil {
		// Build started the facade's scheduler engine, and a facade that is
		// never published is out of Shutdown's reach: close it here. Its
		// Close also closes the SSH client and the cache manager. Shutdown
		// closes a cache manager left without a facade, and closing one
		// twice panics, so the server drops its reference.
		s.cacheManager = nil
		return errors.Join(err, svc.Close())
	}

	// Publish the facade under s.mu so unified-server request goroutines
	// (which resolve it via quicBaaSServiceRef, see pkg/server/qrdb_node.go)
	// observe either the pre-composition nil or the fully-built svc, never a
	// torn/partial value. The embedded qrdb node's transports can begin
	// accepting connections as soon as node construction completes — well
	// before startService reaches this point — so this publish must be
	// synchronized, not a bare field assignment.
	s.mu.Lock()
	s.quicBaaSService = svc
	s.mu.Unlock()
	s.wireTrustedCA()
	s.logger.Info("QuicBaaS facade initialized")

	// Wire the unified secret resolver registry (built unconditionally by
	// startSecrets/buildSecretRegistry before startService) into the service so
	// embedded SDK clients auto-populate Security().SecretResolver() — the
	// secrets manager is a core, always-on service reachable in every mode.
	if s.secretRegistry != nil {
		svc.SetSecretRegistry(s.secretRegistry)
		s.logger.Info("secret resolver registry wired into QuicBaaS facade")
	}

	svc.SetQRDBClient(s.qrdbClient)
	s.logger.Info("qrdb ShardedClient attached to service")

	// Wire the unified login-ceremony facade. The login ceremony is hosted
	// in-process by the composed qrdb node; only node.Client().Login() exposes
	// a transport.LoginClient. The facade forwards BeginLogin/FinishLogin to it
	// and enforces the mTLS anti-spoofing model. When no node (or login client)
	// is present the facade fails closed with LoginCeremonyUnavailableError.
	if node := s.getQRDBNode(); node != nil {
		if nodeClient := node.Client(); nodeClient != nil {
			if lc := nodeClient.Login(); lc != nil {
				login := service.NewLoginService(lc)
				// Wire the rejection sink in the SAME statement that builds
				// the facade. A login-capable deployment must never be able
				// to reach a state where a ceremony can be refused and
				// nothing anywhere records why (go-quicbaas#484).
				login.SetCeremonyAuditor(newLoginCeremonyAuditorFor(s.logger, svc))
				svc.SetLoginService(login)
				s.logger.Info("unified login ceremony facade wired from qrdb node")
			}
		}
	}

	// Project deletes are checked against SDLC bindings on every node with a
	// tenant store resolver, independent of whether the SDLC module runs.
	if err := s.wireProjectBindings(svc); err != nil {
		return err
	}

	// Wire the embedded node's identity clients into the GLOBAL XKMSService
	// singleton (distinct from svc, quicbaas's own QuicBaaS facade above):
	// mirrors xkmsd's own composition (go-xkms pkg/server/server.go's
	// XKMSService.SetUserClients / SetUserAuthFactorClient call sites).
	// Without this the xkms ServiceModule's self-built REST surface (wired
	// in unifiedModuleServerOptions, qrdb_node.go) has a nil users client,
	// so BindUserCert, WebAuthn user resolution, and the credential
	// surfaces all fail closed with "keystore: subsystem not configured" --
	// the SAME root cause behind fido2/piv/oidc login failures on a
	// composed node, even though mTLS (which does not resolve a user via
	// this client) already works. Runs here (after the qrdb node exists,
	// alongside where startService already touches the xkms service via
	// the module's late-bound resolver) rather than at node-construction
	// time in qrdb_node.go, because xkmssdk.Get() only resolves once
	// dbxkms.Initialize has run, which happens independently of node
	// construction ordering.
	if xkmsService, getErr := xkmssdk.Get(); getErr == nil {
		// The CA may have been adopted before the XKMS service resolved.
		s.bindCAToXKMSService()
		if client := s.GetQRDBNodeClient(); client != nil {
			xkmsService.SetUserClients(client.Users(), client.Roles())
			// UserAuthFactors returns nil when the transport predates the
			// user-side surface, so the servicer stays unconfigured rather
			// than holding a typed-nil client that would panic on first
			// call (mirrors xkmsd's own nil-check at server.go:672-677).
			if factors := client.UserAuthFactors(); factors != nil {
				xkmsService.SetUserAuthFactorClient(factors)
				// The same client lets a WebAuthn login REPLAY the attestation
				// its factor recorded at enrollment onto the session it issues
				// (#394). Before this the evidence was written at enrollment and
				// read nowhere, so only the registering session carried it.
				// The field is qrdb's SessionIssuer interface; the setter is
				// ours, so the concrete type is asserted exactly as
				// bindLoginCeremonyProvider asserts it for SetProvider.
				if issuer, ok := s.loginSessionIssuer.(*oidcSessionIssuer); ok && issuer != nil {
					issuer.SetAuthFactorClient(factors)
				}
			}
			s.logger.Info("embedded qrdb node's user/role/user-auth-factor clients wired into xkms service")
		}
	}

	// Inject SDK client provider into vector service for write operations.
	// The vector service is created before the ShardedClient (startVector runs
	// before startService), so we inject the provider after construction.
	if s.vectorService != nil {
		if setter, ok := s.vectorService.(service.VectorSDKProviderSetter); ok {
			setter.SetSDKProvider(s.qrdbClient)
			s.logger.Info("SDK client provider injected into vector service")
		}
	}

	if err := s.attachIAMComponents(svc); err != nil {
		return err
	}

	if err := s.attachPromptService(svc); err != nil {
		return err
	}
	s.attachPolicyDocumentService(svc)

	// Tenant barrier lifecycle is owned by the qrdb node's TenantServicer.
	// When the qrdb node is initialized (initStandaloneQRDBNode/initClusteredQRDBNode),
	// barrier isolation is configured via the qrdb server options. No separate
	// BaaS-layer BarrierIsolationManager is needed.

	return nil
}

// startGRPCServer initializes and starts the gRPC server.
// In embedded mode, this creates the service without starting any listeners.
// grpcServerInterceptors builds the broker gRPC server's unary and stream
// interceptor chains, in order. The same chain backs the Unix-domain-socket
// listener. Under RequireAuthz a validator that cannot be built is returned as
// a typed construction error.
func (s *Server) grpcServerInterceptors() ([]ggrpc.UnaryServerInterceptor, []ggrpc.StreamServerInterceptor, error) {
	// Add interceptors. The tenant interceptor runs after recovery so a panic
	// is still trapped, and before the handlers so tenant-scoped operations
	// observe the caller's qrdb tenant.
	trustDomain := s.config.IAM.SPIFFETrustDomain
	unaryInterceptors := []ggrpc.UnaryServerInterceptor{
		grpcapi.UnaryTimeoutInterceptor(30 * time.Second),
		grpcapi.UnaryLoggingInterceptor(s.logger),
		grpcapi.UnaryMetricsInterceptor(),
		grpcapi.UnaryRecoveryInterceptor(s.logger),
		grpcapi.UnaryTenantInterceptor(trustDomain),
		qrdbDatabaseScopeInterceptor,
	}
	streamInterceptors := []ggrpc.StreamServerInterceptor{
		grpcapi.StreamTimeoutInterceptor(5 * time.Minute),
		grpcapi.StreamLoggingInterceptor(s.logger),
		grpcapi.StreamMetricsInterceptor(),
		grpcapi.StreamRecoveryInterceptor(s.logger),
		grpcapi.StreamTenantInterceptor(trustDomain),
	}

	// Install the sealed-window interceptors (qrdb's own, consumed via the
	// SDK re-export) ahead of the tenant and authz interceptors. They are
	// probe-driven: a pass-through while the barrier is unsealed, and a
	// deny-everything-off-allowlist gate the instant the barrier is sealed
	// (e.g. a post-boot barrier seal). The allowlist is derived from the
	// single canonical table in pkg/api/sealedwindow, service-qualified so a
	// same-named method on another co-registered service (e.g.
	// "/quicbaas.tenant.v1.TenantBarrier/Status") stays sealed. The same chain
	// backs the Unix-domain-socket listener, so one installation covers both
	// the gRPC and Unix transports.
	sealedProbe := s.SealedWindowProbe()
	sealedAllow := qbsealedwindow.GRPCFullMethodAllowlist()
	unaryInterceptors = append(unaryInterceptors,
		qrdbsdk.SealedWindowUnaryInterceptor(sealedProbe, sealedAllow))
	streamInterceptors = append(streamInterceptors,
		qrdbsdk.SealedWindowStreamInterceptor(sealedProbe, sealedAllow))

	// Gate the canonical qrdb.v1 BarrierSeal on the SO PIN, as the
	// BarrierService facade gates REST, MCP and quicbaas.v1 seal (#946).
	unaryInterceptors = append(unaryInterceptors, s.qrdbSealSOPINInterceptor())

	// Install the platform-token authorization interceptors after the sealed
	// gate (so sealed-window denials never require a token) when
	// RequireAuthz=true. Post-unseal gate construction is FAIL-CLOSED: under
	// RequireAuthz a validator that cannot be built is a typed construction
	// error that aborts startup (refuse-to-start posture) — never a silent
	// nil gate. When authz is off the builder returns (nil, nil, nil) and
	// the chain is unchanged. The same chain backs the Unix-domain-socket
	// gRPC listener, so this one installation covers both transports.
	unaryAuthz, streamAuthz, authzErr := s.grpcAuthorizationInterceptors()
	if authzErr != nil {
		return nil, nil, authzErr
	}
	if unaryAuthz != nil {
		unaryInterceptors = append(unaryInterceptors, unaryAuthz)
		streamInterceptors = append(streamInterceptors, streamAuthz)
		s.logger.Info("gRPC authorization installed: platform-token validator and go-qrdb authorizer (RequireAuthz=true)")
	}

	// go-qrdb reads an absent tenant as the system tenant; the registry-backed
	// data calls need an authenticated tenant, so refuse them without one.
	unaryInterceptors = append(unaryInterceptors, grpcapi.UnaryQRDBDataTenantInterceptor())
	streamInterceptors = append(streamInterceptors, grpcapi.StreamQRDBDataTenantInterceptor())

	// Resolve the qrdb database a call targets from its x-qrdb-database
	// metadata, as qrdb's own server does. Without it the data services
	// fall back to the system database whatever the client selected.
	unaryInterceptors = append(unaryInterceptors, qrdbgrpc.DatabaseScopeUnaryInterceptor)
	streamInterceptors = append(streamInterceptors, qrdbgrpc.DatabaseScopeStreamInterceptor)

	return unaryInterceptors, streamInterceptors, nil
}

func (s *Server) startGRPCServer() error {
	// Check for embedded mode - skip all listeners but still initialize services
	if s.config.Server.Embedded {
		s.logger.Info("Running in embedded mode - skipping gRPC listener setup")
		s.logger.Info("Access QuicBaaS via Server.Service() directly")
		return nil
	}

	s.logger.Info("Initializing gRPC server...")

	// TLS is always enabled
	var grpcOpts []ggrpc.ServerOption
	creds := grpcapi.ServerTLSCredentialsFromConfig(s.tlsConfig)

	grpcOpts = []ggrpc.ServerOption{
		ggrpc.Creds(creds),
		ggrpc.MaxRecvMsgSize(10 * 1024 * 1024), // 10MB
		ggrpc.MaxSendMsgSize(10 * 1024 * 1024), // 10MB
		ggrpc.MaxConcurrentStreams(256),
		ggrpc.NumStreamWorkers(uint32(runtime.NumCPU())),
		ggrpc.KeepaliveParams(keepalive.ServerParameters{
			MaxConnectionIdle: 15 * time.Minute,
			MaxConnectionAge:  30 * time.Minute,
			Time:              5 * time.Minute,
			Timeout:           20 * time.Second,
		}),
		ggrpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             30 * time.Second,
			PermitWithoutStream: false,
		}),
	}

	if s.config.Security.TLSClientAuth {
		s.logger.Info("Mutual TLS (client authentication) enabled")
	}

	unaryInterceptors, streamInterceptors, err := s.grpcServerInterceptors()
	if err != nil {
		return err
	}

	grpcOpts = append(grpcOpts,
		ggrpc.ChainUnaryInterceptor(unaryInterceptors...),
		ggrpc.ChainStreamInterceptor(streamInterceptors...),
	)

	// Create gRPC server
	grpcServer := ggrpc.NewServer(grpcOpts...)

	// Create QuicBaaS gRPC service using QuicBaaS facade
	quicbaasService, err := newGRPCAPI(
		s.quicBaaSService,
		s.logger,
		s.config.Raft.NodeID,
		s.config.Server.Host,
	)
	if err != nil {
		return api.NewOperationFailedError("create gRPC service", err)
	}

	// Configure routing based on config
	vectorShardID := s.config.Vector.ShardID
	if vectorShardID == 0 && s.config.Vector.Enabled {
		vectorShardID = qbshards.PlatformShardID
	}
	kmsShardID := s.config.KMS.Raft.ShardID
	if kmsShardID == 0 {
		kmsShardID = qbshards.PlatformShardID
	}
	kvShardList := kvShards(s.config.Server.Shards, vectorShardID, s.config.TimeSeries.ShardID, kmsShardID)
	if err := validateRoutingFn(kvShardList, s.config.Server.EntityShardPins); err != nil {
		return api.NewConfigurationError("server.startGRPCServer", "validate routing config", err)
	}
	router := routing.NewWithShards(kvShardList)
	for et, shard := range s.config.Server.EntityShardPins {
		router.SetEntityShard(et, shard)
	}
	quicbaasService.SetShardRouter(router)
	quicbaasService.SetVectorShardID(vectorShardID)

	// Register QuicBaaS service
	pb.RegisterQuicBaaSServer(grpcServer, quicbaasService)

	// Register KMS services (if enabled)
	if kmsMgr := s.quicBaaSService.KMSManager(); kmsMgr != nil {
		kmsSvc := s.quicBaaSService.KMS()
		kmsServer := grpcapi.NewKMSServerWithService(kmsMgr, kmsSvc, s.logger)
		pb.RegisterKeyManagementServer(grpcServer, kmsServer)
		s.logger.Info("Registered KMS gRPC service with service layer support")
	}

	// Register Secrets service (if enabled)
	if secretsSvc := s.quicBaaSService.Secrets(); secretsSvc != nil {
		secretsServer := grpcapi.NewSecretsServer(secretsSvc, s.logger)
		pb.RegisterSecretsManagementServer(grpcServer, secretsServer)
		s.logger.Info("Registered Secrets gRPC service")
	}

	// Register Crypto service (if enabled)
	if cryptoSvc := s.quicBaaSService.Crypto(); cryptoSvc != nil {
		cryptoServer := grpcapi.NewCryptoServer(cryptoSvc, s.logger)
		pb.RegisterCryptoServer(grpcServer, cryptoServer)
		s.logger.Info("Registered Crypto gRPC service")
	}

	// Register VectorDB service (if enabled)
	if vectorSvc := s.quicBaaSService.Vector(); vectorSvc != nil {
		vectorWrapper := grpcapi.NewVectorDBWrapper(quicbaasService)
		pb.RegisterVectorDBServer(grpcServer, vectorWrapper)
		s.logger.Info("Registered VectorDB gRPC service")

		vectorAdminWrapper := grpcapi.NewVectorAdminWrapper(quicbaasService)
		pb.RegisterVectorAdminServer(grpcServer, vectorAdminWrapper)
		s.logger.Info("Registered VectorAdmin gRPC service")
	}

	// Register Parameter Store service (if enabled)
	if parameterSvc := s.quicBaaSService.ParameterStoreService(); parameterSvc != nil {
		parameterServer := grpcapi.NewParameterStoreServer(parameterSvc, s.logger)
		pb.RegisterParameterStoreServer(grpcServer, parameterServer)
		s.logger.Info("Registered ParameterStore gRPC service")
	}

	// Register DynamicSecrets service (if enabled). The handlers live on the
	// same *grpcapi.Server that backs the QuicBaaS facade and delegate to
	// service.DynamicSecrets(); registering them keeps the gRPC dynamic
	// secrets surface symmetric with the REST /api/v1/secrets/dynamic routes
	// and the QUIC/MCP/Unix/embedded transports. Without this call the
	// fully-implemented handlers were unreachable and every gRPC caller got
	// codes.Unimplemented.
	if dynSecretsSvc := s.quicBaaSService.DynamicSecrets(); dynSecretsSvc != nil {
		grpcapi.RegisterDynamicSecretsServiceServer(grpcServer, quicbaasService)
		s.logger.Info("Registered DynamicSecrets gRPC service")
	}

	// Register ObjectStorage service (if enabled)
	if objSvc := s.quicBaaSService.ObjectStorageService(); objSvc != nil {
		grpcapi.RegisterObjectStorageServer(grpcServer, objSvc)
		s.logger.Info("Registered ObjectStorage gRPC service")
	}

	// Register ObjectStorageAdmin service (if enabled)
	if objAdminSvc := s.quicBaaSService.ObjectStorageAdminService(); objAdminSvc != nil {
		grpcapi.RegisterObjectStorageAdminServer(grpcServer, objAdminSvc)
		s.logger.Info("Registered ObjectStorageAdmin gRPC service")
	}

	// Register Scheduler service (if either its job or its placement half
	// is enabled)
	if schedulerSvc, placementSvc := s.quicBaaSService.Scheduler(), s.quicBaaSService.Placement(); schedulerSvc != nil || placementSvc != nil {
		schedulerServer := grpcapi.NewSchedulerServer(schedulerSvc, placementSvc, s.logger)
		pb.RegisterSchedulerServiceServer(grpcServer, schedulerServer)
		s.logger.Info("Registered Scheduler gRPC service")
	}

	// Register Orchestrator service (if enabled)
	if agentSvc := s.quicBaaSService.Agent(); agentSvc != nil {
		orchestratorServer := grpcapi.NewOrchestratorServer(agentSvc, s.logger)
		if provider, ok := s.quicBaaSService.(service.FleetPlacementProvider); ok {
			orchestratorServer.WithFleetPlacement(provider)
		}
		pb.RegisterOrchestratorServiceServer(grpcServer, orchestratorServer)
		s.logger.Info("Registered Orchestrator gRPC service")

		// The tenant AI agent catalog: Agents and the pools slots fail over
		// along. Served over the same agent service, and carried verbatim by
		// the Unix transport.
		pb.RegisterAgentCatalogServiceServer(grpcServer, grpcapi.NewAgentCatalogServer(agentSvc, s.logger))
		s.logger.Info("Registered AgentCatalog gRPC service")
	}

	// Register Project service (if enabled). Projects sit between Tenant and
	// Workflow in the orchestration hierarchy; wiring the handlers here keeps
	// the gRPC surface symmetric with the REST /api/v1/projects routes and
	// with the Unix transport, which delegates to gRPC verbatim.
	if projectSvc := s.quicBaaSService.Project(); projectSvc != nil {
		projectServer := grpcapi.NewProjectServer(projectSvc, s.logger)
		pb.RegisterProjectServiceServer(grpcServer, projectServer)
		s.logger.Info("Registered Project gRPC service")
	}

	// Register the SDLC module's service. Always registered: the server
	// resolves the binding service per call through the facade, so a node
	// with the module disabled answers Unavailable rather than Unimplemented,
	// and the Unix transport, which delegates to gRPC verbatim, carries it.
	pb.RegisterSDLCServiceServer(grpcServer, grpcapi.NewSDLCServer(s.quicBaaSService, s.logger))
	s.logger.Info("Registered SDLC gRPC service")

	// Register the prompt service. Always registered: the server resolves
	// the prompt service per call through the facade, so a node without a
	// prompt store answers Unavailable rather than Unimplemented, and the
	// Unix transport, which delegates to gRPC verbatim, carries it.
	pb.RegisterPromptServiceServer(grpcServer, grpcapi.NewPromptServer(s.quicBaaSService, s.logger))
	s.logger.Info("Registered Prompt gRPC service")

	// Register Account service (pooled provider accounts). Always present:
	// the service container constructs it unconditionally, and its
	// credential-bearing verbs fail closed when no SecretsManager is wired.
	if accountSvc := s.quicBaaSService.Account(); accountSvc != nil {
		accountServer := grpcapi.NewAccountServer(accountSvc, s.logger)
		pb.RegisterAccountServiceServer(grpcServer, accountServer)
		s.logger.Info("Registered Account gRPC service")
	}

	// Register SSH service. Registered unconditionally: when the deployment
	// has no SSH store the service-layer verbs report
	// *service.SSHNotConfiguredError, which maps to codes.Unavailable — a
	// clearer contract than an unregistered service's codes.Unimplemented.
	sshServer := grpcapi.NewSSHServer(
		service.SSHServiceFor(s.quicBaaSService), s.logger)
	pb.RegisterSSHServiceServer(grpcServer, sshServer)
	s.logger.Info("Registered SSH gRPC service")

	// Register Messaging service (if enabled)
	if messagingSvc := s.quicBaaSService.Messaging(); messagingSvc != nil {
		messagingServer := grpcapi.NewMessagingServer(messagingSvc, s.logger)
		pb.RegisterMessagingServiceServer(grpcServer, messagingServer)
		s.logger.Info("Registered Messaging gRPC service")
	}

	// Register Embedding service
	if s.quicBaaSService.Embedding() != nil {
		pb.RegisterEmbeddingServiceServer(grpcServer, quicbaasService)
		s.logger.Info("Registered Embedding gRPC service")
	}

	// Register IAM service
	s.registerIAMService(grpcServer)

	// Register Ollama service (no-op when rag build tag is not set)
	s.registerOllamaService(grpcServer)

	// Register RAG service (no-op when rag build tag is not set)
	s.registerRAGService(grpcServer)

	// Register CertificateService (CA) gRPC handlers. They live on the same
	// *grpcapi.Server that backs QuicBaaS and delegate to service.Certificate()
	// which composes the xkms TrustedCA, keeping the gRPC certificate surface
	// symmetric with the REST /api/v1/ca routes and the QUIC/MCP/Unix transports.
	s.registerCertificateService(grpcServer, quicbaasService)

	// Register TrustService (cross-sign / AIA) gRPC handlers. They live on
	// the same *grpcapi.Server and delegate to service.Trust(), keeping the
	// gRPC trust surface symmetric with REST /api/v1/trust and the QUIC/MCP/
	// Unix transports.
	s.registerTrustService(grpcServer, quicbaasService)
	s.registerAttestationService(grpcServer, quicbaasService)
	s.registerRegistryService(grpcServer)
	s.registerServicesService(grpcServer)

	// Register the FIDO2 (WebAuthn ceremony) and PIV gRPC services. The
	// handlers delegate to the tenant-scoped FIDO2() and backend-scoped
	// PIV() composition services, keeping the gRPC surface symmetric with
	// REST /api/v1/iam/{tenant}/webauthn + /api/v1/xkms/piv and the
	// QUIC/MCP/Unix/embedded transports.
	s.registerFIDO2Service(grpcServer, quicbaasService)
	s.registerPIVService(grpcServer, quicbaasService)
	s.registerTrustedCAService(grpcServer, quicbaasService)

	// Register Barrier and Ceremony gRPC services. The handlers delegate to
	// the embedded go-qrdb instance via the QuicBaaS service facade, keeping
	// the gRPC surface symmetric with /api/v1/barrier and /api/v1/init REST.
	s.registerBarrierCeremonyServices(grpcServer)

	// Register the unified Login ceremony gRPC service. The handler extracts
	// the verified mTLS peer certificate from the gRPC TLS handshake and
	// delegates to the LoginCeremony() facade (-> embedded qrdb node).
	s.registerLoginService(grpcServer, quicbaasService)

	// Register qrdb.v1.QRDBService so SDK clients hitting quicbaasd via
	// gRPC (and Unix-over-gRPC) can reach the credential management surface
	// (Security().Credentials()) that lives on go-qrdb's proto interface.
	s.registerQRDBService(grpcServer)

	s.grpcServer = grpcServer
	s.grpcAPI = quicbaasService

	// gRPC network serving (server.grpc.enabled) now runs exclusively on the
	// embedded qrdb node's own unified-server gRPC listener (see
	// (*config.Config).NetworkServing and pkg/server/qrdb_node.go's
	// buildQRDBConfig/unifiedModuleServerOptions) — grpcServer above is used
	// ONLY to serve the local Unix-domain-socket transport (CLI compatibility
	// / local IPC), independent of network-serving configuration. There is no
	// TCP listener here anymore: the node already owns server.grpc.port.
	// Under network serving the node owns server.unix.socket as well (see
	// quicbaasServesUnixSocket), so this listener only runs without it.
	if s.quicbaasServesUnixSocket() {
		if err := s.startUnixSocketListener(grpcServer); err != nil {
			return err
		}

		// Give the Unix listener a moment to start.
		select {
		case <-time.After(100 * time.Millisecond):
		case <-s.shutdownChan:
			return nil
		}
	}

	return nil
}

// quicbaasServesUnixSocket reports whether quicbaas's own grpcServer binds
// server.unix.socket after the full boot. Under network serving the embedded
// node owns that socket (buildQRDBConfig), serving it behind the node's own
// authentication middleware exactly as its gRPC TCP listener; quicbaas's
// grpcServer then must not bind (and so replace) it. The sealed window,
// which tears its listener down before the node binds, is not affected.
func (s *Server) quicbaasServesUnixSocket() bool {
	return s.config.Server.Unix.Socket != "" && !s.config.NetworkServing()
}

// nodeServesUnixSocket reports whether the embedded qrdb node serves
// server.unix.socket: a socket is configured and the node's network
// transports serve (buildQRDBConfig turns the node's Unix protocol on).
func (s *Server) nodeServesUnixSocket() bool {
	return s.config.Server.Unix.Socket != "" && s.config.NetworkServing()
}

// startUnixSocketListener creates and starts a Unix domain socket listener.
func (s *Server) startUnixSocketListener(grpcServer *ggrpc.Server) error {
	socketPath := s.config.Server.Unix.Socket

	// Create directory if it doesn't exist
	// #nosec G301 - Socket directory needs 0750 for group access but not world readable
	socketDir := filepath.Dir(socketPath)
	if err := os.MkdirAll(socketDir, 0750); err != nil {
		return api.NewDataDirOperationError("server.startUnixSocketListener", "create socket directory", socketDir, err)
	}

	// Remove existing socket file (in case of unclean shutdown)
	if err := os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
		return api.NewOperationFailedError("remove existing socket file", err)
	}

	// Create Unix socket listener
	unixListener, err := listenFunc("unix", socketPath)
	if err != nil {
		return api.NewOperationFailedError("create Unix socket listener", err)
	}

	// Set permissions on socket file
	// #nosec G302 - Socket file needs 0660 for group access to allow local clients
	if err := os.Chmod(socketPath, 0660); err != nil {
		_ = unixListener.Close()
		return api.NewOperationFailedError("set socket permissions", err)
	}

	s.grpcUnixListener = unixListener

	go func() {
		s.logger.Infof("Starting gRPC server on Unix socket %s", socketPath)
		if err := grpcServer.Serve(unixListener); err != nil {
			s.logger.WithError(err).Error("gRPC server Unix socket error")
		}
	}()

	s.logger.Infof("Unix socket listener started on %s", socketPath)
	return nil
}

// stopGRPCServer gracefully shuts down the gRPC server.
func (s *Server) stopGRPCServer() {
	if s.grpcServer == nil {
		return
	}

	// Capture seam values to avoid race conditions in tests
	seamMu.Lock()
	gracefulStopFn := grpcGracefulStop
	forceStopFn := grpcForceStop
	timeout := grpcStopTimeout
	seamMu.Unlock()

	// Attempt graceful shutdown with timeout
	done := make(chan struct{})
	go func() {
		gracefulStopFn(s.grpcServer)
		close(done)
	}()

	// Wait for graceful shutdown or force stop after timeout
	select {
	case <-done:
		s.logger.Debug("gRPC server stopped gracefully")
	case <-time.After(timeout):
		s.logger.Warn("gRPC graceful shutdown timeout, forcing stop")
		forceStopFn(s.grpcServer)
	}

	// Close TCP listener
	if s.grpcListener != nil {
		_ = s.grpcListener.Close()
	}

	// Close Unix socket listener and clean up socket file
	if s.grpcUnixListener != nil {
		_ = s.grpcUnixListener.Close()
		if s.config.Server.Unix.Socket != "" {
			_ = os.Remove(s.config.Server.Unix.Socket)
		}
	}
}

// stopIndexes is a no-op. QuicBaaS operates as a BaaS client.
func (s *Server) stopIndexes() error {
	return nil
}

// startMessaging initializes and starts the messaging/push notification subsystem.
func (s *Server) startMessaging() error {
	s.logger.Info("Initializing messaging subsystem...")

	// Determine storage for the messaging service.
	var storAdapter qbstorage.Storage
	// No local pebble storage available in BaaS mode; pass nil for in-memory only.

	// Build service options from config
	var opts []messaging.ServiceOption
	if s.config.Messaging.BufferSize > 0 {
		opts = append(opts, messaging.WithServiceBufferSize(s.config.Messaging.BufferSize))
	}
	if s.config.Messaging.DedupEnabled {
		opts = append(opts, messaging.WithDedup(true))
		if s.config.Messaging.DedupWindow > 0 {
			opts = append(opts, messaging.WithDedupWindow(s.config.Messaging.DedupWindow))
		}
	}

	// Create and start the PushService
	pushService := messaging.NewPushService(s.logger, storAdapter, opts...)
	if err := pushServiceStartFn(pushService, context.Background()); err != nil {
		return api.NewOperationFailedError("start messaging service", err)
	}
	s.messagingService = pushService

	// Set the messaging service on the QuicBaaS facade
	if s.quicBaaSService != nil {
		s.quicBaaSService.SetMessagingService(pushService)
		s.logger.Info("Messaging service attached to QuicBaaS facade")
	}

	s.logger.Info("Messaging service started")

	// Start WatchBridge if enabled
	if s.config.Messaging.WatchBridge.Enabled {
		if err := s.startWatchBridge(); err != nil {
			return err
		}
	}

	return nil
}

// startWatchBridge creates and starts the WatchBridge that connects
// the watch.Manager to the messaging system.
func (s *Server) startWatchBridge() error {
	s.logger.Info("Initializing watch bridge...")

	if s.quicBaaSService == nil {
		return api.NewComponentUnavailableError("QuicBaaS service")
	}

	watchMgr := s.quicBaaSService.WatchManager()
	if watchMgr == nil {
		return api.NewComponentUnavailableError("watch manager")
	}

	// Build key-channel mappings from config
	mappings := make([]watchbridge.KeyChannelMapping, 0, len(s.config.Messaging.WatchBridge.Mappings))
	for _, m := range s.config.Messaging.WatchBridge.Mappings {
		mappings = append(mappings, watchbridge.KeyChannelMapping{
			KeyPrefix:     m.KeyPrefix,
			ChannelPrefix: m.ChannelPrefix,
			TenantID:      m.TenantID,
			Filter: watchbridge.WatchEventFilter{
				NoPut:    m.FilterPut,
				NoDelete: m.FilterDelete,
			},
		})
	}

	// Build bridge options from config
	var opts []watchbridge.WatchBridgeOption
	opts = append(opts, watchbridge.WithLeaderOnly(s.config.Messaging.WatchBridge.LeaderOnly))
	if s.config.Messaging.WatchBridge.BufferSize > 0 {
		opts = append(opts, watchbridge.WithBridgeBufferSize(s.config.Messaging.WatchBridge.BufferSize))
	}
	if s.config.Messaging.WatchBridge.DefaultChannelPrefix != "" {
		opts = append(opts, watchbridge.WithDefaultChannelPrefix(s.config.Messaging.WatchBridge.DefaultChannelPrefix))
	}
	opts = append(opts, watchbridge.WithAutoCreateChannels(s.config.Messaging.WatchBridge.AutoCreateChannels))

	// No Raft node available in BaaS client mode; cluster info is nil.
	var clusterInfo cluster.ClusterInfo

	// Create the WatchBridge
	bridge, err := newWatchBridgeFn(
		s.logger,
		watchMgr,
		s.messagingService,
		clusterInfo,
		mappings,
		opts...,
	)
	if err != nil {
		return api.NewOperationFailedError("create watch bridge", err)
	}

	// Start the bridge
	if err := watchBridgeStartFn(bridge, context.Background()); err != nil {
		return api.NewOperationFailedError("start watch bridge", err)
	}

	s.watchBridge = bridge
	s.logger.Infof("Watch bridge started with %d mappings", len(mappings))

	return nil
}

// keyVersionStore returns the key-version record store the process-global
// xkms service rotates keys through, building it on first use. go-xkms rotates
// a key by creating its next version as a new backend key and recording it as
// current, so rotation needs this store; xkmsd keeps it as its own
// "key-versions" storage, and so does this server: a file store at
// $DATA_DIR/key-versions, or memory when no data directory is configured
// (unit tests), matching how the key storage beside it is chosen.
func (s *Server) keyVersionStore() (*xkmssdk.KeyVersionStore, error) {
	if s.xkmsKeyVersions != nil {
		return s.xkmsKeyVersions, nil
	}
	var backend xkmssdk.StorageBackend
	var err error
	if dataDir := s.config.Storage.DataDir; dataDir != "" {
		backend, err = xkmssdk.NewFileStorageBackend(filepath.Join(dataDir, "key-versions"))
	} else {
		backend, err = xkmssdk.NewMemoryBackend()
	}
	if err != nil {
		return nil, err
	}
	router := newKeyVersionRouter(backend)
	store, err := xkmssdk.NewKeyVersionStore(router)
	if err != nil {
		return nil, err
	}
	s.xkmsKeyVersionRouter = router
	s.xkmsKeyVersions = store
	return store, nil
}
