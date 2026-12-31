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

package quicbaas

import (
	"sync"

	qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/quic"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

// =============================================================================
// Service Sub-Interfaces
// =============================================================================

// CoreDataService provides access to core key-value data operations
// including batching, transactions, and queries.
type CoreDataService interface {
	KV() KVClient
	Batch() BatchClient
	Transaction() TransactionClient
	Query() QueryClient
}

// ClusterManagementService provides cluster operations including health checks,
// operational tasks, and cache management.
type ClusterManagementService interface {
	Cluster() ClusterClient
	Health() HealthClient
	Operations() OperationsClient
	Cache() CacheClient
	Registry() RegistryClient
	// QRDBCluster returns go-qrdb's cluster membership and rebalance
	// clients. The caller's bearer rides each call over gRPC and Unix;
	// with credentials set, REST, QUIC and MCP get Unimplemented. Rebalance
	// is nil when the transport has no rebalance service (on the embedded
	// transport unless QRDBEmbeddedServicers.Rebalance is set).
	QRDBCluster() (*qrdbcluster.Clients, error)
	Services() ServicesClient
}

// ComputeProvider is implemented by every Client (Client embeds Compute):
// assert a Client to ComputeProvider, or call Compute directly, to reach
// Compute().Services().
type ComputeProvider interface {
	Compute() ComputeService
}

// SecurityService provides security and encryption operations including
// authentication, sealing, key management, secrets, and certificates.
//
// Auth() returns an AuthService composed of the existing AuthClient plus
// the factor-typed sub-services: FIDO2() (the canonical WebAuthn ceremony
// client in go-xkms's verb shape), PIV() (the xkms backend-scoped PIV
// surface), Devices() (client-LOCAL CTAP2 discovery), and Factors()
// (multi-factor enrollment). Code that previously called
// Security().Auth().Login(...) keeps working because AuthService embeds
// AuthClient.
//
// ACME(), Trust(), and CertificateExt() expose M10 primitives sourced
// from go-xkms (ACME, TrustedCA, TCG identity issuance) and re-published
// through the QuicBaaS SDK so consumers never need to import go-xkms
// directly.
type SecurityService interface {
	Auth() AuthService
	KMS() KMSClient
	Secrets() SecretsClient
	Crypto() CryptoClient
	Certificate() CertificateClient
	CertificateExt() CertificateExtensions
	DEK() DEKClient
	DynamicSecrets() DynamicSecretsClient
	RBAC() RBACClient
	SealStore() (QRDBSealStoreClient, error)

	// TenantDEK exposes go-qrdb's per-tenant DEK keyring for the caller's
	// tenant (status, rotate, retire, encrypt, decrypt, rewrap). Key
	// material never leaves the server.
	TenantDEK() (QRDBDEKClient, error)

	// ACME exposes server-side challenge verifiers and the ACME protocol
	// client (RFC 8555 + ARI + cross-sign + TPM enrollment).
	ACME() ACMEService

	// Trust exposes DANE TLSA publication, cross-signed root pools, and
	// AIA-driven root import.
	Trust() TrustService

	// TrustedCA re-exports the go-xkms CAService under go-xkms's own names
	// and types (bundle, CA certificate, CSR signing, issuance, revocation,
	// CRL). It is served by go-xkms's CA on the server (#1330).
	TrustedCA() TrustedCAService

	// TCGCA re-exports the go-xkms TCGCAService (EK and AK certificates,
	// TCG-CSR signing, device enrollment) served by the same CA (#1330).
	TCGCA() TCGCAService

	// Attestation exposes the standalone trusted-computing surface:
	// verification of hardware attestation statements and certificate
	// chains (composed from go-xkms pkg/attestation), the Tier 0 image
	// endorsement check, and the container attestation orchestration
	// seam. It is always non-nil; AttestContainer reports a typed
	// not-configured error until an embedder registers an attestor.
	Attestation() AttestationService

	// TPMPolicy returns the go-xkms TPM-policy client: named policies,
	// their PCR captures and approvals, and the objects assigned to them,
	// served on every transport. It is always non-nil.
	TPMPolicy() XKMSTPMPolicyService

	// SSH exposes SSH key, known-hosts, and authorized-keys management.
	// This is the single canonical SDK entry point for the SSH surface —
	// callers never import go-xkms's SSH client directly.
	SSH() SSHService

	// Barrier exposes the qrdb StorageBarrier lifecycle (initialize,
	// unseal, seal, status, rekey, Shamir share management). This is
	// the single canonical SDK entry point — there is no flat
	// Client.Barrier() shortcut, in keeping with the spec's "one
	// canonical home per capability" rule.
	Barrier() (QRDBBarrierClient, error)

	// Ceremony exposes the qrdb initialization ceremony (Shamir M-of-N
	// share enrollment, officer cert claims, share claims, CSR
	// signing). This is the single canonical SDK entry point — there
	// is no flat Client.BarrierCeremony() shortcut.
	Ceremony() (QRDBCeremonyClient, error)

	// Credentials exposes the qrdb named-credential service:
	// non-versioned (Submit/Strategy/Delete) + versioned-rotation
	// (List/Rotate/RetrieveVersion/ListVersions/GCExpired). Backed by
	// the canonical CredentialClient implementation in qrdb across all
	// six transports (embedded, REST, gRPC, QUIC, MCP, Unix) — no
	// transport returns NotImplementedError.
	Credentials() (QRDBCredentialClient, error)

	// QRDBAudit returns go-qrdb's audit service (EmitAudit / QueryAudit,
	// permissions audit:emit and audit:query), the one audit plane that
	// capability modules emit onto. It is not the quicbaas IAM audit store
	// behind /api/v1/iam/audit. It answers Unavailable when the transport
	// has no audit surface (on the embedded transport, when
	// QRDBEmbeddedServicers.Audit is nil).
	QRDBAudit() (QRDBAuditClient, error)

	// SecretResolver returns the unified secret resolver registry populated
	// during server initialization. It dispatches credential://, kms://, and
	// remote-kms:// resolution in registration order. Returns
	// nil when the client was constructed without WithSecretRegistry (e.g.
	// a pure network client that has no access to the in-process server).
	// go-trusted-platform consumes this as the single canonical entry point
	// for secret resolution — no direct import of pkg/config/secrets needed.
	SecretResolver() *qrdbsecret.ResolverRegistry
}

// IdentityService provides identity and access management operations.
type IdentityService interface {
	IAM() IAMClient
}

// SearchService provides search and analytics operations including
// vector similarity search and time series queries.
type SearchService interface {
	Vector() VectorClient
	TimeSeries() TimeSeriesClient

	// QRDBTimeSeries returns go-qrdb's own time-series client
	// (QRDBTimeSeriesClient, a re-export of go-qrdb's TimeSeriesClient):
	// write, query, aggregate, delete and retention straight against the
	// go-qrdb node, over the transport the client was built with. The
	// go-qrdb client is built lazily on first use; its build error is
	// returned here.
	//
	// Over REST the verbs ride the SDK's own REST transport, so they carry
	// the platform bearer set by WithAuthToken; every other transport, and a
	// client wired WithEmbeddedQRDB, keeps the qrdb sub-client. An embedded
	// client whose time-series servicer implements
	// QRDBTimeSeriesContextReader reads retention and lists metrics through it.
	QRDBTimeSeries() (QRDBTimeSeriesClient, error)

	// QRDBVector returns go-qrdb's own vector and HNSW client
	// (QRDBVectorClient, a re-export of go-qrdb's VectorClient): namespaces,
	// vectors, the four searches and index maintenance straight against the
	// go-qrdb node, over the transport the client was built with. Every
	// call carries the client's platform credentials, and an embedded client
	// needs QRDBEmbeddedServicers.Vector. The go-qrdb client is built lazily
	// on first use; its build error is returned here.
	//
	// Vectors stored through it are not visible to Vector(), QuicBaaS's own
	// vector service, and the other way around.
	QRDBVector() (QRDBVectorClient, error)
}

// StorageService provides object storage, backup, and parameter store operations.
type StorageService interface {
	Backup() BackupClient
	ObjectStorage() ObjectStorageClient
	ObjectStorageAdmin() ObjectStorageAdminClient
	ObjectTransfer() ObjectTransferClient
	ParameterStore() ParameterStoreClient
	// QRDBBackup returns go-qrdb's own backup service (BackupClient),
	// re-exported through the SDK. The QRDB transport is lazily initialized
	// on first call.
	QRDBBackup() (QRDBBackupClient, error)
}

// AsyncService provides asynchronous processing operations including
// job scheduling and pub/sub messaging.
type AsyncService interface {
	Scheduler() SchedulerClient
	Messaging() MessagingClient
}

// AIService provides AI and machine learning operations including
// embedding generation, Ollama integration, and retrieval-augmented generation.
type AIService interface {
	// Embedding returns QuicBaaS's own embedding service client.
	Embedding() EmbeddingClient
	// QRDBEmbedding returns go-qrdb's embedding service client, re-exported
	// through this SDK. It runs in parallel with Embedding until the owner
	// retires QuicBaaS's own service.
	QRDBEmbedding() (QRDBEmbeddingClient, error)
	Ollama() OllamaClient
	RAG() RAGClient
}

// BarrierCeremonyService provides barrier ceremony operations including
// initialization, certificate claims, share distribution, and custodian
// group management via the QRDB transport layer.
type BarrierCeremonyService interface {
	// Ceremony returns the ceremony client for managing the initialization
	// ceremony lifecycle.
	Ceremony() (QRDBCeremonyClient, error)

	// CustodianGroup returns the custodian group client for managing
	// custodian groups used in Shamir secret sharing.
	CustodianGroup() (QRDBCustodianGroupClient, error)

	// Share returns the share client for submitting and tracking
	// Shamir shares.
	Share() (QRDBShareClient, error)
}

// TenantService provides multi-tenant management operations including
// tenant lifecycle and per-tenant barrier management via the QRDB
// transport layer.
type TenantService interface {
	// Tenant returns the tenant client for managing multi-tenant
	// operations and per-tenant barriers.
	Tenant() (QRDBTenantClient, error)
}

// =============================================================================
// Sub-Interface Wrapper Implementations
// =============================================================================

// coreDataService delegates CoreDataService methods to the underlying client.
type coreDataService struct {
	c *client
}

func (s *coreDataService) KV() KVClient                   { return s.c.KV() }
func (s *coreDataService) Batch() BatchClient             { return s.c.Batch() }
func (s *coreDataService) Transaction() TransactionClient { return s.c.Transaction() }
func (s *coreDataService) Query() QueryClient             { return s.c.Query() }

// clusterManagementService delegates ClusterManagementService methods to the underlying client.
type clusterManagementService struct {
	c *client
}

func (s *clusterManagementService) Cluster() ClusterClient       { return s.c.Cluster() }
func (s *clusterManagementService) Health() HealthClient         { return s.c.Health() }
func (s *clusterManagementService) Operations() OperationsClient { return s.c.Operations() }
func (s *clusterManagementService) Cache() CacheClient           { return s.c.Cache() }
func (s *clusterManagementService) Registry() RegistryClient     { return s.c.Registry() }
func (s *clusterManagementService) Services() ServicesClient     { return s.c.Services() }

// QRDBCluster delegates to the client's QRDBCluster.
func (s *clusterManagementService) QRDBCluster() (*qrdbcluster.Clients, error) {
	return s.c.QRDBCluster()
}

// securityService delegates SecurityService methods to the underlying client.
// The new Auth() returns an AuthService that composes the existing AuthClient
// plus FIDO2/PIV/Devices/Factors sub-services. ACME(), Trust(), and
// CertificateExt() expose new M10 primitives.
type securityService struct {
	c *client

	authOnce  sync.Once
	authSvc   AuthService
	acmeOnce  sync.Once
	acmeSvc   ACMEService
	trustOnce sync.Once
	trustSvc  TrustService

	trustedCAOnce sync.Once
	trustedCASvc  TrustedCAService

	tcgCAOnce sync.Once
	tcgCASvc  TCGCAService

	attestationOnce sync.Once
	attestationSvc  AttestationService
	tpmPolicyOnce   sync.Once
	tpmPolicySvc    XKMSTPMPolicyService

	sshOnce     sync.Once
	sshSvc      SSHService
	certExtOnce sync.Once
	certExt     CertificateExtensions
}

func (s *securityService) Auth() AuthService {
	s.authOnce.Do(func() {
		s.authSvc = newAuthService(s.c)
	})
	return s.authSvc
}

func (s *securityService) KMS() KMSClient                       { return s.c.kms() }
func (s *securityService) Secrets() SecretsClient               { return s.c.secrets() }
func (s *securityService) Crypto() CryptoClient                 { return s.c.crypto() }
func (s *securityService) Certificate() CertificateClient       { return s.c.certificate() }
func (s *securityService) DEK() DEKClient                       { return s.c.dek() }
func (s *securityService) DynamicSecrets() DynamicSecretsClient { return s.c.dynamicSecrets() }
func (s *securityService) RBAC() RBACClient                     { return s.c.rbac() }

func (s *securityService) SealStore() (QRDBSealStoreClient, error) {
	return s.c.SealStore()
}

func (s *securityService) ACME() ACMEService {
	s.acmeOnce.Do(func() {
		// ACME is HTTP-native; acmeTransport() routes over REST/embedded
		// regardless of the client's configured main transport.
		s.acmeSvc = newACMEService(s.c.acmeTransport())
	})
	return s.acmeSvc
}

func (s *securityService) Trust() TrustService {
	s.trustOnce.Do(func() {
		s.trustSvc = newTrustService(s.c.transport)
	})
	return s.trustSvc
}

func (s *securityService) TrustedCA() TrustedCAService {
	s.trustedCAOnce.Do(func() {
		s.trustedCASvc = newTrustedCAService(s.c.transport)
	})
	return s.trustedCASvc
}

func (s *securityService) TCGCA() TCGCAService {
	s.tcgCAOnce.Do(func() {
		s.tcgCASvc = newTCGCAService(s.c.transport)
	})
	return s.tcgCASvc
}

// Attestation returns the trusted-computing sub-service. The returned
// client routes over the configured transport, so the same verbs behave
// identically on embedded, REST, gRPC, QUIC, MCP, and Unix.
func (s *securityService) Attestation() AttestationService {
	s.attestationOnce.Do(func() {
		s.attestationSvc = newAttestationService(s.c.transport)
	})
	return s.attestationSvc
}

// SSH returns the SSH sub-service (keys, known hosts, authorized keys).
// The returned client routes over the configured transport, so the same
// verbs behave identically on embedded, REST, gRPC, QUIC, MCP, and Unix.
func (s *securityService) SSH() SSHService {
	s.sshOnce.Do(func() {
		s.sshSvc = newSSHService(s.c.transport)
	})
	return s.sshSvc
}

// Barrier returns the QRDB BarrierClient. The QRDB transport is
// lazily initialized on first call (delegated to client.qrdbClient).
//
// Over REST the barrier verbs ride the SDK's own REST transport, which
// sends the platform bearer set by WithAuthToken on every request; go-qrdb's
// REST sub-client cannot add an Authorization header, so the server's
// default-deny gate refused it with 401 (go-quicbaas#2538). Over MCP the
// barrier verbs likewise ride the SDK's own MCP transport, which sends the
// bearer set by WithMCPAuthToken (or WithAuthToken); go-qrdb's MCP
// sub-client cannot, so the node's /mcp gate refused its initialize with 401
// (go-quicbaas#2556). Every other transport, and a client wired
// WithEmbeddedQRDB (whose qrdb calls always dispatch in-process), keeps the
// qrdb sub-client.
//
// QUIC takes the SDK's REST barrier client too: *quic.Transport embeds
// *rest.Transport, and go-qrdb's REST sub-client (which QUIC clients' qrdb
// calls otherwise ride) follows redirects with net/http's default policy,
// which the SDK cannot reach. A 307/308 to an http:// Location would resend
// an unseal passphrase in plaintext. The SDK's REST transport refuses every
// redirect hop and every non-https hop of a secret-carrying barrier call.
//
// Over the SDK QUIC transport the barrier verbs go through that transport's
// own HTTP/3 client: go-qrdb's REST transport dials TCP, which a node serving
// only its QUIC (UDP) listener refuses (go-quicbaas#2533). An embedded QRDB
// takes precedence over the REST, QUIC and MCP shortcuts.
//
// Over gRPC and Unix the barrier verbs keep go-qrdb's gRPC sub-client, and
// each call carries the platform bearer set by WithAuthToken as outgoing
// authorization metadata, the way the SDK's own gRPC transport sends it.
func (s *securityService) Barrier() (QRDBBarrierClient, error) {
	if s.c.opts == nil || s.c.opts.embeddedQRDB == nil {
		if rt, ok := s.c.transport.(*rest.Transport); ok {
			return rt.Barrier(), nil
		}
		if qt, ok := s.c.transport.(*quic.Transport); ok {
			return qt.Transport.Barrier(), nil
		}
		if mt, ok := s.c.transport.(*mcp.Transport); ok {
			return mt, nil
		}
	}
	qrdbClient, err := s.c.qrdbClient()
	if err != nil {
		return nil, err
	}
	bc := qrdbClient.Barrier()
	if s.c.opts != nil && s.c.opts.embeddedQRDB == nil && s.c.opts.authToken != "" && qrdbSubClientSpeaksGRPC(s.c.opts.transportType) {
		return &qrdbBearerBarrierClient{inner: bc, bearer: "Bearer " + s.c.opts.authToken}, nil
	}
	return bc, nil
}

// Ceremony returns the QRDB CeremonyClient. It rides the SDK transport the
// way Barrier does, so every ceremony call carries the platform bearer set
// by WithAuthToken: over REST and QUIC through the SDK's REST ceremony
// client, over MCP through the SDK MCP transport itself, and over gRPC and
// Unix through go-qrdb's gRPC sub-client with the bearer added as outgoing
// authorization metadata. An embedded QRDB keeps go-qrdb's client.
//
// SealStore, TenantMgmt, CustodianGroup and Share still use
// go-qrdb's sub-client, which carries no platform bearer over REST, QUIC
// and MCP; moving them is tracked on go-quicbaas#2556.
func (s *securityService) Ceremony() (QRDBCeremonyClient, error) {
	return s.c.ceremonyClient()
}

// ceremonyClient selects the ceremony client in the same order as
// securityService.Barrier: an embedded QRDB first, then the SDK's own REST,
// QUIC and MCP transports, then go-qrdb's sub-client, wrapped to send the
// platform bearer when it speaks gRPC.
func (c *client) ceremonyClient() (QRDBCeremonyClient, error) {
	if c.opts == nil || c.opts.embeddedQRDB == nil {
		if rt, ok := c.transport.(*rest.Transport); ok {
			return rt.Ceremony(), nil
		}
		if qt, ok := c.transport.(*quic.Transport); ok {
			return qt.Transport.Ceremony(), nil
		}
		if mt, ok := c.transport.(*mcp.Transport); ok {
			return mt, nil
		}
	}
	qrdbClient, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	cc := qrdbClient.Ceremony()
	if c.opts != nil && c.opts.embeddedQRDB == nil && c.opts.authToken != "" && qrdbSubClientSpeaksGRPC(c.opts.transportType) {
		return &qrdbBearerCeremonyClient{inner: cc, bearer: "Bearer " + c.opts.authToken}, nil
	}
	return cc, nil
}

// Credentials returns the QRDB CredentialClient. It rides the SDK transport
// the way Ceremony does, so every credential call carries the platform
// bearer set by WithAuthToken: over REST and QUIC through the SDK's REST
// credential client, over MCP through the SDK MCP transport's
// qrdb_credential_* tool client, and over gRPC and Unix through go-qrdb's
// gRPC sub-client with the bearer added as outgoing authorization metadata.
// An embedded QRDB keeps go-qrdb's client.
func (s *securityService) Credentials() (QRDBCredentialClient, error) {
	return s.c.credentialClient()
}

// credentialClient selects the credential client in the same order as
// ceremonyClient: an embedded QRDB first, then the SDK's own REST, QUIC and
// MCP transports, then go-qrdb's sub-client, wrapped to send the platform
// bearer when it speaks gRPC.
func (c *client) credentialClient() (QRDBCredentialClient, error) {
	if c.opts == nil || c.opts.embeddedQRDB == nil {
		if rt, ok := c.transport.(*rest.Transport); ok {
			return rt.Credentials(), nil
		}
		if qt, ok := c.transport.(*quic.Transport); ok {
			return qt.Transport.Credentials(), nil
		}
		if mt, ok := c.transport.(*mcp.Transport); ok {
			return mt.QRDBCredentials(), nil
		}
	}
	qrdbClient, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	cc := qrdbClient.Credentials()
	if c.opts != nil && c.opts.embeddedQRDB == nil && c.opts.authToken != "" && qrdbSubClientSpeaksGRPC(c.opts.transportType) {
		return &qrdbBearerCredentialClient{inner: cc, bearer: "Bearer " + c.opts.authToken}, nil
	}
	return cc, nil
}

// QRDBAudit returns go-qrdb's audit service client. See
// SecurityService.QRDBAudit.
func (s *securityService) QRDBAudit() (QRDBAuditClient, error) {
	return s.c.qrdbAudit()
}

// TenantDEK returns the QRDB per-tenant DEK keyring client for the
// caller's tenant. Every call carries the configured bearer, and an
// embedded client binds the tenant named by WithTenant (see
// client.qrdbTenantDEK).
func (s *securityService) TenantDEK() (QRDBDEKClient, error) {
	return s.c.qrdbTenantDEK()
}

// SecretResolver returns the unified secret resolver registry injected via
// WithSecretRegistry. Returns nil when the option was not provided (e.g.
// pure network clients that have no access to the in-process server registry).
func (s *securityService) SecretResolver() *qrdbsecret.ResolverRegistry {
	return s.c.opts.secretRegistry
}

func (s *securityService) CertificateExt() CertificateExtensions {
	s.certExtOnce.Do(func() {
		s.certExt = newCertificateExtensions(s.c.transport)
	})
	return s.certExt
}

// identityService delegates IdentityService methods to the underlying client.
type identityService struct {
	c *client
}

func (s *identityService) IAM() IAMClient { return s.c.iam() }

// searchService delegates SearchService methods to the underlying client.
type searchService struct {
	c *client
}

func (s *searchService) Vector() VectorClient         { return s.c.Vector() }
func (s *searchService) TimeSeries() TimeSeriesClient { return s.c.TimeSeries() }

func (s *searchService) QRDBTimeSeries() (QRDBTimeSeriesClient, error) {
	return s.c.qrdbTimeSeries()
}

func (s *searchService) QRDBVector() (QRDBVectorClient, error) {
	return s.c.qrdbVector()
}

// storageService delegates StorageService methods to the underlying client.
type storageService struct {
	c *client
}

func (s *storageService) Backup() BackupClient               { return s.c.Backup() }
func (s *storageService) ObjectStorage() ObjectStorageClient { return s.c.ObjectStorage() }
func (s *storageService) ObjectStorageAdmin() ObjectStorageAdminClient {
	return s.c.ObjectStorageAdmin()
}
func (s *storageService) ObjectTransfer() ObjectTransferClient { return s.c.ObjectTransfer() }
func (s *storageService) ParameterStore() ParameterStoreClient { return s.c.ParameterStore() }
func (s *storageService) QRDBBackup() (QRDBBackupClient, error) {
	return s.c.QRDBBackup()
}

// asyncService delegates AsyncService methods to the underlying client.
type asyncService struct {
	c *client
}

func (s *asyncService) Scheduler() SchedulerClient { return s.c.Scheduler() }
func (s *asyncService) Messaging() MessagingClient { return s.c.Messaging() }

// aiService delegates AIService methods to the underlying client.
type aiService struct {
	c *client
}

func (s *aiService) Embedding() EmbeddingClient { return s.c.Embedding() }
func (s *aiService) QRDBEmbedding() (QRDBEmbeddingClient, error) {
	return s.c.qrdbEmbedding()
}
func (s *aiService) Ollama() OllamaClient { return s.c.Ollama() }
func (s *aiService) RAG() RAGClient       { return s.c.RAG() }

// barrierCeremonyService delegates BarrierCeremonyService methods to the
// underlying client.
type barrierCeremonyService struct {
	c *client
}

func (s *barrierCeremonyService) Ceremony() (QRDBCeremonyClient, error) {
	return s.c.ceremonyClient()
}

func (s *barrierCeremonyService) CustodianGroup() (QRDBCustodianGroupClient, error) {
	return s.c.CustodianGroup()
}

func (s *barrierCeremonyService) Share() (QRDBShareClient, error) {
	return s.c.Share()
}

// tenantService delegates TenantService methods to the underlying client.
type tenantService struct {
	c *client
}

func (s *tenantService) Tenant() (QRDBTenantClient, error) {
	return s.c.TenantMgmt()
}

// =============================================================================
// Sub-Interface Accessor Methods on client
// =============================================================================

// CoreData returns the CoreDataService sub-interface providing organized
// access to KV, Batch, Transaction, and Query operations.
func (c *client) CoreData() CoreDataService {
	return &coreDataService{c: c}
}

// ClusterMgmt returns the ClusterManagementService sub-interface providing
// organized access to Cluster, Health, Operations, and Cache operations.
func (c *client) ClusterMgmt() ClusterManagementService {
	return &clusterManagementService{c: c}
}

// Services returns the service plane client (Compute().Services()).
func (s *computeService) Services() ServicesClient { return s.c.Services() }

// Security returns the SecurityService sub-interface providing organized
// access to Auth, KMS, Secrets, Crypto, Certificate,
// DynamicSecrets, RBAC, SealStore, ACME, Trust, and CertificateExt operations.
func (c *client) Security() SecurityService {
	return c.securitySvc()
}

// securitySvc returns a lazily-initialized securityService bound to this
// client. Initialization is per-client so the sub-services are stable
// across multiple Security() calls.
func (c *client) securitySvc() *securityService {
	c.securityOnce.Do(func() {
		c.security = &securityService{c: c}
	})
	return c.security
}

// Identity returns the IdentityService sub-interface providing organized
// access to IAM operations.
func (c *client) Identity() IdentityService {
	return &identityService{c: c}
}

// Search returns the SearchService sub-interface providing organized
// access to Vector and TimeSeries operations.
func (c *client) Search() SearchService {
	return &searchService{c: c}
}

// Storage returns the StorageService sub-interface providing organized
// access to Backup, ObjectStorage, ObjectStorageAdmin, ObjectTransfer,
// and ParameterStore operations.
func (c *client) Storage() StorageService {
	return &storageService{c: c}
}

// Async returns the AsyncService sub-interface providing organized
// access to Scheduler and Messaging operations.
func (c *client) Async() AsyncService {
	return &asyncService{c: c}
}

// AI returns the AIService sub-interface providing organized access
// to Embedding, Ollama, and RAG operations.
func (c *client) AI() AIService {
	return &aiService{c: c}
}

// BarrierCeremonyMgmt returns the BarrierCeremonyService sub-interface
// providing organized access to ceremony, custodian group, and share
// operations via the QRDB transport.
func (c *client) BarrierCeremonyMgmt() BarrierCeremonyService {
	return &barrierCeremonyService{c: c}
}

// TenantMgmtService returns the TenantService sub-interface providing
// organized access to tenant lifecycle and per-tenant barrier operations
// via the QRDB transport.
func (c *client) TenantMgmtService() TenantService {
	return &tenantService{c: c}
}

// SealStore returns the QRDB SealStoreClient for managing
// platform-local sealed credentials. The QRDB client is lazily
// initialized on first call.
func (c *client) SealStore() (QRDBSealStoreClient, error) {
	qrdbClient, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	return qrdbClient.SealStore(), nil
}

// TenantMgmt returns the QRDB TenantClient for managing multi-tenant
// operations and per-tenant barriers. The QRDB client is lazily
// initialized on first call.
//
// Over REST and QUIC (*quic.Transport embeds *rest.Transport) the per-tenant
// barrier verbs ride the SDK's own REST transport, and tenant CRUD stays on
// the qrdb sub-client (go-quicbaas#2554). go-qrdb's REST sub-client follows
// redirects with net/http's default policy, which the SDK cannot reach: a
// 307/308 to an http:// Location would resend a tenant unseal key or share
// in plaintext. The SDK's REST transport refuses every redirect hop and
// every non-https hop of a secret-carrying barrier call. A client wired
// WithEmbeddedQRDB (whose qrdb calls always dispatch in-process), and every
// other transport, keeps the qrdb sub-client for every verb.
func (c *client) TenantMgmt() (QRDBTenantClient, error) {
	qrdbClient, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	if c.opts == nil || c.opts.embeddedQRDB == nil {
		if bt, ok := c.transport.(interface {
			Tenants(QRDBTenantClient) *rest.TenantClient
		}); ok {
			return bt.Tenants(qrdbClient.Tenants()), nil
		}
	}
	return qrdbClient.Tenants(), nil
}

// CustodianGroup returns the QRDB CustodianGroupClient for managing
// custodian groups used in Shamir secret sharing. The QRDB client is
// lazily initialized on first call.
func (c *client) CustodianGroup() (QRDBCustodianGroupClient, error) {
	qrdbClient, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	return qrdbClient.CustodianGroups(), nil
}

// Share returns the QRDB ShareClient for submitting and tracking
// Shamir shares. The QRDB client is lazily initialized on first call.
func (c *client) Share() (QRDBShareClient, error) {
	qrdbClient, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	return qrdbClient.Shares(), nil
}

// qrdbTimeSeries returns go-qrdb's TimeSeriesClient for this client.
// Search().QRDBTimeSeries() is its public entry point. Each transport
// authenticates the time-series verbs as follows:
//
//   - REST: the verbs ride the SDK's own REST transport, which sends the
//     platform bearer set by WithAuthToken on every request; go-qrdb's REST
//     sub-client cannot add an Authorization header (go-quicbaas#2500).
//   - QUIC: the embedded REST adapter over HTTP/3, carrying the bearer, as
//     Security().Barrier() does; go-qrdb's REST sub-client would dial TCP
//     without it.
//   - MCP: the verbs call go-qrdb's native qrdb_ts_* tools through the SDK's
//     own MCP session, which carries WithMCPAuthToken or the configured login
//     credentials. No second MCP session is opened.
//   - gRPC and Unix: the verbs use the lazily built go-qrdb sub-client, whose
//     transports install no bearer interceptor; when WithAuthToken is set the
//     client is wrapped so every RPC carries `authorization: Bearer <token>`
//     metadata. client.Close() closes the sub-client.
//   - WithEmbeddedQRDB: qrdb calls dispatch in-process. An embedded client
//     whose time-series servicer implements QRDBTimeSeriesContextReader reads
//     retention and lists metrics through it, in the caller's scope.
//
// Any other selection without its concrete transport (REST, QUIC or MCP
// without one, or no options) is refused with InvalidInput rather than
// dialed through an unauthenticated go-qrdb client.
func (c *client) qrdbTimeSeries() (QRDBTimeSeriesClient, error) {
	if c.qrdb.closed.Load() {
		return nil, errQRDBClientClosed()
	}
	embedded := c.opts != nil && c.opts.embeddedQRDB != nil
	if !embedded {
		switch t := c.transport.(type) {
		case *rest.Transport:
			return t.QRDBTimeSeries(), nil
		case *mcp.Transport:
			return t.QRDBTimeSeries(), nil
		case *quic.Transport:
			return t.Transport.QRDBTimeSeries(), nil
		}
		if c.opts == nil || (c.opts.transportType != TransportGRPC &&
			c.opts.transportType != TransportUnix &&
			c.opts.transportType != TransportEmbedded) {
			return nil, sdkerrors.NewInvalidInput("Search().QRDBTimeSeries",
				"the selected transport has no authenticated time-series adapter")
		}
	}
	qrdbClient, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	ts := qrdbClient.TimeSeries()
	if embedded {
		if scoped, ok := c.opts.embeddedQRDB.TimeSeries.(QRDBTimeSeriesContextReader); ok {
			return &embeddedQRDBTimeSeries{QRDBTimeSeriesClient: ts, scoped: scoped, closed: &c.qrdb.closed}, nil
		}
		return ts, nil
	}
	if c.opts != nil && c.opts.authToken != "" &&
		(c.opts.transportType == TransportGRPC || c.opts.transportType == TransportUnix) {
		return &qrdbTimeSeriesBearer{next: ts, token: c.opts.authToken}, nil
	}
	return ts, nil
}

// qrdbVector returns go-qrdb's VectorClient for this client.
// Search().QRDBVector() is its public entry point. Each transport
// authenticates the vector verbs as qrdbTimeSeries does the time-series ones:
// REST, QUIC and MCP through the SDK's own transport, gRPC and Unix through
// the go-qrdb sub-client with the WithAuthToken bearer on every RPC, and
// WithEmbeddedQRDB in-process. Any other selection, and a transport installed
// by NewClientWithTransport that is not REST, QUIC or MCP, is refused with
// InvalidInput rather than dialed through an unauthenticated go-qrdb client.
//
// An embedded call acts for the tenant its context binds (its go-qrdb
// tenant, its QuicBaaS SDK tenant from transport.ContextWithTenant, or its
// authenticated identity's tenant), else WithTenant's; bindings that
// disagree, or an identity without a tenant, are refused as forbidden, and a
// call with no tenant is refused as invalid input before it reaches go-qrdb.
func (c *client) qrdbVector() (QRDBVectorClient, error) {
	if c.qrdb.closed.Load() {
		return nil, errQRDBClientClosed()
	}
	embedded := c.opts != nil && c.opts.embeddedQRDB != nil
	if !embedded {
		switch t := c.transport.(type) {
		case *rest.Transport:
			return t.QRDBVector(), nil
		case *mcp.Transport:
			return t.QRDBVector(), nil
		case *quic.Transport:
			return t.Transport.QRDBVector(), nil
		}
		// A transport injected by NewClientWithTransport carries no address,
		// so a go-qrdb sub-client dialled on its behalf would bypass the
		// supplied connection and its credentials: refuse it before any
		// sub-client is built.
		if c.transport != nil && c.address == "" {
			return nil, sdkerrors.NewInvalidInput("Search().QRDBVector",
				"the transport installed by NewClientWithTransport has no vector adapter; use REST, QUIC or MCP, or NewClient for gRPC and Unix")
		}
		if c.opts == nil || (c.opts.transportType != TransportGRPC &&
			c.opts.transportType != TransportUnix &&
			c.opts.transportType != TransportEmbedded) {
			return nil, sdkerrors.NewInvalidInput("Search().QRDBVector",
				"the selected transport has no authenticated vector adapter")
		}
	}
	qrdbClient, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	vc := qrdbClient.Vector()
	if embedded {
		return newQRDBVectorEmbedded(vc, c.opts.tenantID, &c.qrdb.closed), nil
	}
	if c.opts.authToken != "" &&
		(c.opts.transportType == TransportGRPC || c.opts.transportType == TransportUnix) {
		return newQRDBVectorBearer(vc, c.opts.authToken), nil
	}
	return vc, nil
}

// =============================================================================
// go-xkms Sub-Interface Re-exports
// =============================================================================
//
// The following type aliases re-export go-xkms service sub-interfaces,
// allowing QuicBaaS SDK users to reference XKMS service contracts
// without importing the go-xkms package directly.

// XKMSKeyService is a re-export of the go-xkms KeyService interface
// for key lifecycle management operations.
type XKMSKeyService = xkmstransport.KeyService

// XKMSCryptoService is a re-export of the go-xkms CryptoService interface
// for cryptographic operations (sign, verify, encrypt, decrypt).
type XKMSCryptoService = xkmstransport.CryptoService

// XKMSCertService is a re-export of the go-xkms CertService interface
// for certificate management operations.
type XKMSCertService = xkmstransport.CertService

// XKMSSealService is a re-export of the go-xkms SealService interface
// for data sealing and unsealing operations.
type XKMSSealService = xkmstransport.SealService

// XKMSBarrierService is a re-export of the go-xkms BarrierService interface
// for cryptographic barrier management.
type XKMSBarrierService = xkmstransport.BarrierService

// XKMSPIVService is a re-export of the go-xkms PIVService interface
// for Personal Identity Verification operations.
type XKMSPIVService = xkmstransport.PIVService

// XKMSTPMPolicyService is a re-export of the go-xkms TPMPolicyService
// interface: named TPM policies, their approvals and the objects bound to
// them.
type XKMSTPMPolicyService = xkmstransport.TPMPolicyService

// XKMSFIDO2Service is a re-export of the go-xkms FIDO2Service interface
// for FIDO2/WebAuthn operations.
type XKMSFIDO2Service = xkmstransport.FIDO2Service

// TrustedCAService is a re-export of the go-xkms CAService interface
// for Certificate Authority operations.
type TrustedCAService = xkmstransport.CAService

// TCGCAService is a re-export of the go-xkms TCGCAService interface (#1330).
type TCGCAService = xkmstransport.TCGCAService

// XKMSPINService is a re-export of the go-xkms PINService interface
// for PIN management operations.
type XKMSPINService = xkmstransport.PINService

// XKMSUserService is a re-export of the go-xkms UserService interface
// for user management operations.
type XKMSUserService = xkmstransport.UserService

// XKMSConnectionService is a re-export of the go-xkms ConnectionService interface
// for connection lifecycle and health checks.
type XKMSConnectionService = xkmstransport.ConnectionService

// XKMSBackendService is a re-export of the go-xkms BackendService interface
// for backend discovery and information.
type XKMSBackendService = xkmstransport.BackendService
