# Go SDK — API

> **Status: NORMATIVE** · Last verified: 2026-12-23

The Go SDK is the module `github.com/jeremyhahn/go-quicbaas/sdk/go`, package `quicbaas`. This page names every client package under `sdk/go/client`, every option and the types a caller needs.

```go
import quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
```

## Transports

A client is built over one transport, chosen at `NewClient`. Every accessor below exists on every transport; a transport that cannot serve a verb returns an error with `CodeUnimplemented`, or a typed "transport unsupported" error (`AgentsTransportUnsupportedError`, `PromptTransportUnsupportedError`, `SDLCTransportUnsupportedError`).

| Capability | REST | gRPC | QUIC | MCP | Unix | Embedded | Permission |
|---|---|---|---|---|---|---|---|
| Every client accessor below (the accessor exists; a verb the transport does not serve returns `CodeUnimplemented`) | yes | yes | yes | yes | yes | yes | the verb's permission, checked by the server; see the feature's `api.md` |
| `Agents()`, `Prompts()`, `SDLC()`, `PolicyDocuments()` | yes | yes | yes (through REST) | yes | yes | yes | as above |
| `ClusterMgmt().QRDBCluster()`, `QRDBRebalance()` with a bearer (`WithAuthToken` or `WithMCPAuthToken`) | MISSING | yes | MISSING | MISSING | yes | yes, with `WithEmbeddedQRDB` | as above |
| `Security().TenantDEK()` on a client from `NewClientWithTransport` | MISSING | MISSING | MISSING | MISSING | MISSING | MISSING | as above |

`QRDBCluster()` and `QRDBRebalance()` with a bearer token on REST, QUIC or MCP return an invalid-input error that names gRPC and Unix. `QRDBRebalance()` returns `QRDBRebalanceUnsupportedError` when the embedded go-qrdb services have no rebalance service.

| Constant | Transport | Option |
|---|---|---|
| `TransportGRPC` | gRPC (the default) | none |
| `TransportREST` | REST | `WithREST()`, or an `http://` or `https://` address |
| `TransportQUIC` | QUIC | `WithQUIC()` |
| `TransportUnix` | gRPC over a Unix socket | `WithUnix(path)` |
| `TransportMCP` | MCP | `WithMCP()` |
| `TransportEmbedded` | in-process | `WithEmbedded(svc)` |

## Creating a client

```go
func NewClient(address string, opts ...Option) (Client, error)
func NewClientWithTransport(t transport.Transport) Client
```

Address forms:

- `host:port`: TCP.
- `/var/run/quicbaas.sock`: a Unix socket path.
- `unix:///var/run/quicbaas.sock`: a Unix socket, explicit.
- `unix-abstract://quicbaas`: a Linux abstract socket.
- `http://host:8080`, `https://host:8443`: switches a gRPC client to REST.

```go
client, err := quicbaas.NewClient("kms.example.com:50051",
    quicbaas.WithTimeout(10*time.Second),
    quicbaas.WithTLS(quicbaas.TLSConfig{
        CertFile: "/path/to/client.crt",
        KeyFile:  "/path/to/client.key",
        CAFile:   "/path/to/ca.crt",
    }),
)
if err != nil {
    log.Fatal(err)
}
defer client.Close()
```

## Options

Each option is a `func(...) Option`.

| Option | Effect |
|---|---|
| `WithTimeout(d time.Duration)` | Request timeout. Default 30s. |
| `WithKeepalive(time, timeout time.Duration)` | Keepalive. Default: keepalive time 0 (off), timeout 20s. |
| `WithRetry(maxRetries int, backoff time.Duration)` | Retries. Default 3 retries, 100ms backoff. |
| `WithMaxRetryBackoff(d time.Duration)` | Longest backoff between retries. Default 5s. |
| `WithTLS(cfg TLSConfig)` | mTLS from certificate files; see `TLSConfig` below. |
| `WithTLSConfig(cfg *tls.Config)` | A `tls.Config` set directly. |
| `WithInsecure()` | Refused: it returns an invalid-input error. Use `WithTLSConfig` with `RootCAs` set. |
| `WithConnectionPool(minSize, maxSize int)` | Connection pooling. Off by default; sizes default to 5 and 50. |
| `WithPoolMaxAge(d time.Duration)` | Longest life of a pooled connection. Default 1h. |
| `WithPoolHealthInterval(d time.Duration)` | Health check interval of pooled connections. Default 30s. |
| `WithREST()` | REST transport. |
| `WithQUIC()` | QUIC transport. |
| `WithUnix(socketPath string)` | Unix socket transport (gRPC over the socket). An empty path is refused. |
| `WithHostSocket()` | The unit's host socket, from the unit's environment; see [WithHostSocket](#withhostsocket). |
| `WithMCP()` | MCP transport. |
| `WithMCPCredentials(username, password string)` | Not supported: MCP serves no password login, so a request that needs authentication is refused before anything is sent. Use `WithMCPAuthToken`. |
| `WithMCPAuthToken(token string)` | A token for the MCP transport. |
| `WithEmbedded(svc interface{})` | In-process access to a `service.QuicBaaS`. It does not wire the go-qrdb sub-client; add `WithEmbeddedQRDB` for `Security().Barrier()`, `Security().Ceremony()`, `Security().Credentials()` and the other go-qrdb accessors. |
| `WithEmbeddedQRDB(servicers QRDBEmbeddedServicers)` | Runs the go-qrdb sub-client in-process against the given go-qrdb services. |
| `WithAuthToken(token string)` | A bearer token sent with every request on REST, gRPC, QUIC and Unix. MCP sends it too, unless `WithMCPAuthToken` is set, which takes precedence there. The embedded transport ignores it. |
| `WithInsecurePlaintextCredentials()` | Lets REST and MCP send a credential header over plaintext `http`. Off by default: such a request is refused before it is sent. For local development only; no environment variable or configuration key turns it on. |
| `WithTenant(tenantID string)` | Scopes the client's requests to one tenant. A verb whose route is mounted per tenant reads the tenant from it. |
| `WithSecretRegistry(reg *qrdbsecret.ResolverRegistry)` | Makes `Security().SecretResolver()` return the registry, which resolves `credential://`, `kms://` and `remote-kms://` references. A nil registry is accepted. |

`TLSConfig` has `CertFile`, `KeyFile`, `CAFile` and `ServerName`.

`WithVerifiedPeerCert(ctx, cert *x509.Certificate) context.Context` is not an option: it puts a verified peer certificate on a context.

### WithHostSocket

Units and plugins use it to reach the host API under their own identity: the
Unix transport with mutual TLS. The quicbaas transport and the go-qrdb
sub-client both dial the socket with it. It replaces any `WithUnix` or
`WithTLS` given before it.

```go
client, err := quicbaas.NewClient("host", quicbaas.WithHostSocket())
```

| Variable | Holds |
|---|---|
| `QUICBAAS_HOST_SOCKET` (`HostSocketEnv`) | The path of the unit's host socket |
| `QUICBAAS_IDENTITY_CERT` (`IdentityCertEnv`) | The unit's certificate chain (PEM, leaf first) |
| `QUICBAAS_IDENTITY_KEY` (`IdentityKeyEnv`) | The unit's private key (PEM) |
| `QUICBAAS_IDENTITY_CA` (`IdentityCAEnv`) | The trust bundle that verifies the host's certificate (PEM) |
| `QUICBAAS_HOST_SERVER_NAME` (`HostServerNameEnv`) | Optional: the server name the host's certificate is verified for. Unset, it is gRPC's authority for a Unix target, `localhost` |

- The certificate and key are read again on every TLS handshake, so an identity
  that the node agent renews in place is used on the next connection. The trust
  bundle is read once.
- An unset variable, a missing or unreadable file, a socket path that is not a
  socket, a certificate that does not match its key, or a bundle with no
  certificate is a `*HostEnvError`. Its `Variable` names the variable and its
  `Path` is the value.

## Accessors

`Client` groups its clients by area. Each line is a method of `Client` or of the group it returns.

| Group | Methods |
|---|---|
| `Client` | `CoreData()`, `ClusterMgmt()`, `Security()`, `Identity()`, `Search()`, `Storage()`, `Async()`, `AI()`, `BarrierCeremonyMgmt()`, `TenantMgmtService()`, `Compute()`, `KV()`, `Batch()`, `Transaction()`, `Query()`, `Cluster()`, `Health()`, `Operations()`, `Cache()`, `Vector()`, `TimeSeries()`, `Backup()`, `ObjectStorage()`, `ObjectStorageAdmin()`, `ObjectTransfer()`, `ParameterStore()`, `Scheduler()`, `Messaging()`, `Embedding()`, `Ollama()`, `RAG()`, `Project()`, `SDLC()`, `Prompts()`, `PolicyDocuments()`, `Agents()`, `Account()`, `Orchestrator()`, `SealStore()`, `TenantMgmt()`, `CustodianGroup()`, `Share()`, `QRDBMembership()`, `QRDBRebalance()`, `Registry()`, `Services()`, `DataStore()`, `QRDBData()`, `Transport()`, `Close()` |
| `CoreData()` | `KV()`, `Batch()`, `Transaction()`, `Query()` |
| `ClusterMgmt()` | `Cluster()`, `Health()`, `Operations()`, `Cache()`, `Registry()`, `QRDBCluster()`, `Services()` |
| `Security()` | `Auth()`, `KMS()`, `Secrets()`, `Crypto()`, `Certificate()`, `CertificateExt()`, `DEK()`, `DynamicSecrets()`, `RBAC()`, `SealStore()`, `TenantDEK()`, `ACME()`, `Trust()`, `Attestation()`, `TPMPolicy()`, `SSH()`, `Barrier()`, `Ceremony()`, `Credentials()`, `QRDBAudit()`, `SecretResolver()` |
| `Identity()` | `IAM()` |
| `Search()` | `Vector()`, `TimeSeries()`, `QRDBTimeSeries()`, `QRDBVector()` |
| `Storage()` | `Backup()`, `ObjectStorage()`, `ObjectStorageAdmin()`, `ObjectTransfer()`, `ParameterStore()`, `QRDBBackup()` |
| `Async()` | `Scheduler()`, `Messaging()` |
| `AI()` | `Embedding()`, `QRDBEmbedding()`, `Ollama()`, `RAG()` |
| `BarrierCeremonyMgmt()` | `Ceremony()`, `CustodianGroup()`, `Share()` |
| `TenantMgmtService()` | `Tenant()` |
| `Compute()` | `Images()`, `Services()` |

There is no flat `Client.Auth()`, `Client.KMS()`, `Client.Secrets()`, `Client.Crypto()` or `Client.IAM()`: security clients are reached through `Security()`, and IAM through `Identity().IAM()`. An accessor that returns `(X, error)` builds a go-qrdb sub-client on first use.

## Client packages

Each package under `sdk/go/client` holds one area's client. The listings are the package's interfaces; the types they name are the package's own.

### account

`client.Account()`: Pooled provider accounts an agent session can be spawned against.

```go
type Client interface {
    Create(ctx context.Context, req *CreateAccountRequest) (*AccountInfo, error)
    Get(ctx context.Context, tenantID, accountID string) (*AccountInfo, error)
    List(ctx context.Context, req *ListAccountsRequest) (*ListAccountsResponse, error)
    Update(ctx context.Context, req *UpdateAccountRequest) (*AccountInfo, error)
    Delete(ctx context.Context, tenantID, accountID string) (*DeleteAccountResponse, error)
    RotateCredential(ctx context.Context, req *RotateCredentialRequest) (*AccountAckResponse, error)
    Revoke(ctx context.Context, req *RevokeAccountRequest) (*AccountInfo, error)
    SetDefault(ctx context.Context, tenantID, accountID string) (*AccountAckResponse, error)
    Usage(ctx context.Context, tenantID, accountID string) (*UsageReport, error)
    Materialize(ctx context.Context, req *MaterializeCredentialRequest) (*MaterializedCredential, error)
    ReserveSession(ctx context.Context, req *ReserveSessionRequest) (*SessionReservation, error)
    ReleaseSession(ctx context.Context, req *ReleaseSessionRequest) (*SessionReservation, error)
}
```

### acme

`client.Security().ACME()`: Request and response types of the ACME service. `Security().ACME()` returns `ACMEService`, with `Server()` and `Client()`.

### agents

`client.Agents()`: The tenant's AI agent catalog and the pools a role slot fails over along.

```go
type Client interface {
    ListAgents(ctx context.Context, tenantID string) ([]*Agent, error)
    GetAgent(ctx context.Context, tenantID, agentID string) (*Agent, error)
    CreateAgent(ctx context.Context, tenantID string, agent *Agent) (*Agent, error)
    UpdateAgent(ctx context.Context, tenantID, agentID string, agent *Agent) (*Agent, error)
    DeleteAgent(ctx context.Context, tenantID, agentID string) error
    AgentUsedBy(ctx context.Context, tenantID, agentID string) ([]Usage, error)
    ListPools(ctx context.Context, tenantID string) ([]*Pool, error)
    GetPool(ctx context.Context, tenantID, poolID string) (*Pool, error)
    CreatePool(ctx context.Context, tenantID string, pool *Pool) (*Pool, error)
    UpdatePool(ctx context.Context, tenantID, poolID string, pool *Pool) (*Pool, error)
    DeletePool(ctx context.Context, tenantID, poolID string) error
    PoolUsedBy(ctx context.Context, tenantID, poolID string) ([]Usage, error)
}
```

### attestation

`client.Security().Attestation()`: Request and response types of the attestation service. `Security().Attestation()` returns `AttestationService`: `Verify`, `VerifyChain`, `VerifyImageSignature`, `AttestContainer`, `PutEndorsement`, `ListEndorsements`, `DeleteEndorsement`, `PutReferenceValues`, `GetReferenceValues`, `ListReferenceValues`, `DeleteReferenceValues`, `AppraiseQuote`.

### auth

`client.Security().Auth()`: Tokens, federated login, sessions and the OpenID metadata. `Security().Auth()` returns `AuthService`, which adds `FIDO2()`, `PIV()`, `Devices()`, `Factors()`, `AdminFactors()`, `BeginLogin`, `FinishLogin`, `UserByCertificate`, `UserByCertThumbprint` and `PrincipalByCertificate`.

```go
type Client interface {
    Login(ctx context.Context, req *service.ExtendedLoginRequest) (*service.ExtendedLoginResponse, error)
    RefreshToken(ctx context.Context, refreshToken string) (*service.ExtendedRefreshTokenResponse, error)
    ValidateToken(ctx context.Context, accessToken string) (*service.TokenClaims, error)
    Logout(ctx context.Context, accessToken string) error
    BeginFederatedLogin(ctx context.Context, req *service.BeginFederatedLoginRequest) (*service.BeginFederatedLoginResponse, error)
    HandleFederatedCallback(ctx context.Context, req *service.HandleFederatedCallbackRequest) (*service.HandleFederatedCallbackResponse, error)
    ListProviders(ctx context.Context, tenantID string) (*service.AuthListProvidersResponse, error)
    GetProvider(ctx context.Context, tenantID, providerID string) (*service.AuthProvider, error)
    GetSession(ctx context.Context, sessionID string) (*service.AuthSession, error)
    ListSessions(ctx context.Context) (*service.AuthListSessionsResponse, error)
    RevokeSession(ctx context.Context, sessionID string) error
    RevokeAllSessions(ctx context.Context) error
    IntrospectToken(ctx context.Context, token string) (*service.TokenIntrospection, error)
    GetJWKS(ctx context.Context) (*service.JWKS, error)
    GetOpenIDConfiguration(ctx context.Context) (*service.OpenIDConfiguration, error)
}
```

### backup

`client.Backup()`: Backup create, restore and list.

```go
type Client interface {
    Create(ctx context.Context, req *BackupRequest) (*BackupResponse, error)
    Restore(ctx context.Context, req *RestoreRequest) (*RestoreResponse, error)
    List(ctx context.Context) (*ListBackupsResponse, error)
}
```

### batch

`client.Batch()`: Several writes in one call.

```go
type Client interface {
    Execute(ctx context.Context, req *BatchRequest) (*BatchResponse, error)
    Put(ctx context.Context, requests []*service.PutRequest) (*BatchPutResponse, error)
    Get(ctx context.Context, requests []*service.GetRequest) (*BatchGetResponse, error)
    Delete(ctx context.Context, requests []*service.DeleteRequest) (*BatchDeleteResponse, error)
}
```

### cache

`client.Cache()`: The cache.

```go
type Client interface {
    GetCacheStats(ctx context.Context, req *GetCacheStatsRequest) (*GetCacheStatsResponse, error)
    ClearCache(ctx context.Context, req *ClearCacheRequest) (*ClearCacheResponse, error)
    GetCacheConfig(ctx context.Context, req *GetCacheConfigRequest) (*GetCacheConfigResponse, error)
    UpdateCacheConfig(ctx context.Context, req *UpdateCacheConfigRequest) (*UpdateCacheConfigResponse, error)
}
```

### capabilities

`quicbaas.NewCapabilitiesClient(t)`: The server's capability list.

```go
type Client interface {
    Get(ctx context.Context) (*Report, error)
}
```

### certificate

`client.Security().Certificate()`: Certificates.

```go
type Client interface {
    IssueCertificate(ctx context.Context, req *IssueCertificateRequest) (*IssueCertificateResponse, error)
    SignCSR(ctx context.Context, req *SignCSRRequest) (*SignCSRResponse, error)
    RevokeCertificate(ctx context.Context, req *RevokeCertificateRequest) (*RevokeCertificateResponse, error)
    VerifyCertificate(ctx context.Context, req *VerifyCertificateRequest) (*VerifyCertificateResponse, error)
    GetCACertificate(ctx context.Context, req *GetCACertificateRequest) (*GetCACertificateResponse, error)
    GetCABundle(ctx context.Context, req *GetCABundleRequest) (*GetCABundleResponse, error)
    GetTLSConfig(ctx context.Context, req *GetTLSConfigRequest) (*GetTLSConfigResponse, error)
    IsInitialized(ctx context.Context) (bool, error)
    GenerateCRL(ctx context.Context, req *GenerateCRLRequest) (*GenerateCRLResponse, error)
    IsRevoked(ctx context.Context, req *IsRevokedRequest) (*IsRevokedResponse, error)
    CAInfo(ctx context.Context, req *CAInfoRequest) (*CAInfoResponse, error)
    ListCertificates(ctx context.Context, req *ListCertificatesRequest) (*ListCertificatesResponse, error)
}
```

### cluster

`client.Cluster()`: Cluster status and membership.

```go
type Client interface {
    Status(ctx context.Context) (*ClusterStatus, error)
    Nodes(ctx context.Context) (*NodesResponse, error)
    AddNode(ctx context.Context, req *AddNodeRequest) error
    RemoveNode(ctx context.Context, req *RemoveNodeRequest) error
    RebalanceCluster(ctx context.Context, req *RebalanceClusterRequest) (*RebalanceClusterResponse, error)
    GetRebalanceProgress(ctx context.Context, req *GetRebalanceProgressRequest) (*GetRebalanceProgressResponse, error)
}
```

### crypto

`client.Security().Crypto()`: Encryption, decryption, signing and verification as a service.

```go
type Client interface {
    Encrypt(ctx context.Context, req *EncryptRequest) (*EncryptResponse, error)
    Decrypt(ctx context.Context, req *DecryptRequest) (*DecryptResponse, error)
    Sign(ctx context.Context, req *SignRequest) (*SignResponse, error)
    Verify(ctx context.Context, req *VerifyRequest) (*VerifyResponse, error)
    Rewrap(ctx context.Context, req *RewrapRequest) (*RewrapResponse, error)
    EncryptBatch(ctx context.Context, req *EncryptBatchRequest) (*EncryptBatchResponse, error)
    DecryptBatch(ctx context.Context, req *DecryptBatchRequest) (*DecryptBatchResponse, error)
    GenerateDataKey(ctx context.Context, req *GenerateDataKeyRequest) (*GenerateDataKeyResponse, error)
    GenerateWrappedDataKey(ctx context.Context, req *GenerateWrappedDataKeyRequest) (*GenerateWrappedDataKeyResponse, error)
    GenerateHMAC(ctx context.Context, req *GenerateHMACRequest) (*GenerateHMACResponse, error)
    VerifyHMAC(ctx context.Context, req *VerifyHMACRequest) (*VerifyHMACResponse, error)
    GenerateRandom(ctx context.Context, req *GenerateRandomRequest) (*GenerateRandomResponse, error)
    Hash(ctx context.Context, req *HashRequest) (*HashResponse, error)
}
```

### dek

`client.Security().DEK()`: Data encryption keys; see [DEKClient](#dekclient).

```go
type Client interface {
    CreateDEK(ctx context.Context, req *CreateDEKRequest) (*CreateDEKResponse, error)
    GetDEK(ctx context.Context, path string) (*DEKInfo, error)
    ListDEKs(ctx context.Context, req *ListDEKsRequest) (*ListDEKsResponse, error)
    RotateDEK(ctx context.Context, req *RotateDEKRequest) (*RotateDEKResponse, error)
    DeleteDEK(ctx context.Context, req *DeleteDEKRequest) (*DeleteDEKResponse, error)
    GetDEKStatus(ctx context.Context, path string) (*DEKStatusResponse, error)
    SetDefaultDEK(ctx context.Context, path string) (*SetDefaultDEKResponse, error)
    SetDEKSafety(ctx context.Context, req *SetDEKSafetyRequest) error
    ClearDEKSafety(ctx context.Context, path string) error
    StartReencryption(ctx context.Context, req *StartReencryptionRequest) (*StartReencryptionResponse, error)
    GetReencryptionProgress(ctx context.Context, req *GetReencryptionProgressRequest) (*ReencryptionProgressResponse, error)
}
```

### dynamicsecrets

`client.Security().DynamicSecrets()`: Dynamic secrets.

```go
type Client interface {
    CreateRole(ctx context.Context, req *CreateRoleRequest) (*CreateRoleResponse, error)
    GetRole(ctx context.Context, req *GetRoleRequest) (*GetRoleResponse, error)
    ListRoles(ctx context.Context, req *ListRolesRequest) (*ListRolesResponse, error)
    DeleteRole(ctx context.Context, req *DeleteRoleRequest) (*DeleteRoleResponse, error)
    GenerateCredential(ctx context.Context, req *GenerateCredentialRequest) (*GenerateCredentialResponse, error)
    RenewLease(ctx context.Context, req *RenewLeaseRequest) (*RenewLeaseResponse, error)
    RevokeLease(ctx context.Context, req *RevokeLeaseRequest) (*RevokeLeaseResponse, error)
    ListLeases(ctx context.Context, req *ListLeasesRequest) (*ListLeasesResponse, error)
}
```

### embedding

`client.Embedding()`: Embeddings.

```go
type Client interface {
    GenerateEmbedding(ctx context.Context, req *GenerateEmbeddingRequest) (*GenerateEmbeddingResponse, error)
    BatchGenerateEmbeddings(ctx context.Context, req *BatchGenerateEmbeddingsRequest) (*BatchGenerateEmbeddingsResponse, error)
    ListProviders(ctx context.Context, req *ListProvidersRequest) (*ListProvidersResponse, error)
    GetProviderInfo(ctx context.Context, req *GetProviderInfoRequest) (*GetProviderInfoResponse, error)
    SetDefaultProvider(ctx context.Context, req *SetDefaultProviderRequest) (*SetDefaultProviderResponse, error)
    GetCacheStats(ctx context.Context, req *GetEmbeddingCacheStatsRequest) (*GetEmbeddingCacheStatsResponse, error)
    ClearCache(ctx context.Context, req *ClearEmbeddingCacheRequest) (*ClearEmbeddingCacheResponse, error)
}
```

### health

`client.Health()`: Liveness and readiness.

```go
type Client interface {
    Ping(ctx context.Context) error
    Liveness(ctx context.Context) (*HealthResponse, error)
    Readiness(ctx context.Context) (*HealthResponse, error)
}
```

### iam

`client.Identity().IAM()`: Identity and access management: tenants, users, roles, policies, the policy enforcement point, apps, GDPR, audit, admin, sessions, invites and user-role bindings.

```go
type AdminClient interface {
    CreateAssignment(ctx context.Context, req *CreateAdminAssignmentRequest) (*AdminAssignment, error)
    GetAssignment(ctx context.Context, assignmentID string) (*AdminAssignment, error)
    UpdateAssignment(ctx context.Context, assignmentID string, req *UpdateAdminAssignmentRequest) (*AdminAssignment, error)
    DeleteAssignment(ctx context.Context, assignmentID string) error
    ListAssignments(ctx context.Context, req *ListAdminAssignmentsRequest) (*ListAdminAssignmentsResponse, error)
    CheckPermission(ctx context.Context, req *AdminCheckRequest) (*AdminCheckResponse, error)
    StartImpersonation(ctx context.Context, req *ImpersonationRequest) (*ImpersonationSession, error)
    EndImpersonation(ctx context.Context, sessionID string) error
    ListActiveImpersonations(ctx context.Context, adminUserID string) (*ListImpersonationsResponse, error)
}
```

```go
type AppClient interface {
    Register(ctx context.Context, tenantID string, req *RegisterAppRequest) (*Application, error)
    Get(ctx context.Context, tenantID, clientID string) (*Application, error)
    Update(ctx context.Context, tenantID, clientID string, req *UpdateAppRequest) (*Application, error)
    Delete(ctx context.Context, tenantID, clientID string) error
    List(ctx context.Context, tenantID string) (*ListAppsResponse, error)
    RotateSecret(ctx context.Context, tenantID, clientID string) (*RotateSecretResponse, error)
}
```

```go
type AuditClient interface {
    Query(ctx context.Context, filter *AuditFilter) (*AuditQueryResponse, error)
    Get(ctx context.Context, tenantID, eventID string) (*AuditEvent, error)
    Delete(ctx context.Context, req *AuditDeleteRequest) error
    Record(ctx context.Context, event *AuditEvent) (string, error)
    RecordAsync(ctx context.Context, event *AuditEvent) error
}
```

```go
type Client interface {
    Tenant() TenantClient
    User() UserClient
    UserRoleBindings() UserRoleBindingClient
    Role() RoleClient
    Policy() PolicyClient
    PEP() PEPClient
    App() AppClient
    Session() SessionClient
    Audit() AuditClient
    GDPR() GDPRClient
    Admin() AdminClient
    Invite() InviteClient
    CreateProvider(ctx context.Context, opts *cli.CreateProviderOptions) (*cli.Provider, error)
    GetProvider(ctx context.Context, tenantID, providerID string) (*cli.Provider, error)
    UpdateProvider(ctx context.Context, opts *cli.UpdateProviderOptions) (*cli.Provider, error)
    DeleteProvider(ctx context.Context, tenantID, providerID string) error
    ListProviders(ctx context.Context, tenantID string) ([]*cli.Provider, error)
    LinkIdentity(ctx context.Context, opts *cli.LinkIdentityOptions) (*cli.FederatedIdentity, error)
    UnlinkIdentity(ctx context.Context, tenantID, userID, providerID string) error
    ListUserIdentities(ctx context.Context, tenantID, userID string) ([]*cli.FederatedIdentity, error)
    ListWebAuthnCredentials(ctx context.Context, tenantID, userID string) ([]*cli.WebAuthnCredential, error)
    DeleteWebAuthnCredential(ctx context.Context, tenantID, userID, credentialID string) error
    DeleteWebAuthnCredentials(ctx context.Context, tenantID, userID string) (int, error)
    GetMFAStatus(ctx context.Context, tenantID, userID string) (*cli.MFAStatus, error)
    BeginMFAEnrollment(ctx context.Context, tenantID, userID, method string) (*cli.MFAEnrollment, error)
    CompleteMFAEnrollment(ctx context.Context, enrollmentID, code string) error
    DisableMFA(ctx context.Context, tenantID, userID string) error
    GetBackupCodeStatus(ctx context.Context, tenantID, userID string) (*cli.BackupCodeStatus, error)
    GenerateBackupCodes(ctx context.Context, tenantID, userID string) ([]string, error)
    Close() error
}
```

```go
type GDPRClient interface {
    GrantConsent(ctx context.Context, tenantID, userID string, req *GrantConsentRequest) error
    WithdrawConsent(ctx context.Context, tenantID, userID, purpose string) error
    GetConsent(ctx context.Context, tenantID, userID, purpose string) (*Consent, error)
    ListConsents(ctx context.Context, tenantID, userID string) (*ListConsentsResponse, error)
    RequestExport(ctx context.Context, tenantID, userID string, req *ExportRequest) (*DataExportRequest, error)
    GetExportStatus(ctx context.Context, tenantID, userID, exportID string) (*DataExportRequest, error)
    GenerateExport(ctx context.Context, tenantID, userID, exportID string) (*UserDataExport, error)
    RequestDeletion(ctx context.Context, tenantID, userID string, req *DeletionRequest) (*DataDeletionRequest, error)
    CancelDeletion(ctx context.Context, tenantID, userID, deletionID string) error
    GetDeletionStatus(ctx context.Context, tenantID, userID, deletionID string) (*DataDeletionRequest, error)
}
```

```go
type InviteClient interface {
    GetInvite(ctx context.Context, tenantID, token string) (*InviteMetadata, error)
    ActivateFIDO2Begin(ctx context.Context, tenantID, token string) (map[string]interface{}, error)
    ActivateFIDO2Finish(ctx context.Context, tenantID, token string, credential map[string]interface{}) (*ActivationResponse, error)
    ActivatePIV(ctx context.Context, tenantID, token, certPEM string) (*ActivationResponse, error)
}
```

```go
type PEPClient interface {
    Check(ctx context.Context, req *CheckRequest) (*CheckResponse, error)
    CheckBatch(ctx context.Context, req *CheckBatchRequest) (*CheckBatchResponse, error)
}
```

`CheckBatch` decides each request with its own subject, tenant, action and
context. `Results[i]` answers `Requests[i]`. With `StopOnDeny` the results end
with the first denial, so there may be fewer results than requests. A malformed
request, or an answer with the wrong number of results, is an error and returns
no results. A result that carries no decision counts as a denial. Over gRPC and
Unix a batch takes one RPC for each run of consecutive requests that share a
subject, tenant, action and context, so put equal requests next to each other.

```go
type PolicyClient interface {
    Create(ctx context.Context, tenantID string, req *CreatePolicyRequest) (*Policy, error)
    Get(ctx context.Context, tenantID, policyName string) (*Policy, error)
    Update(ctx context.Context, tenantID, policyName string, req *UpdatePolicyRequest) (*Policy, error)
    Delete(ctx context.Context, tenantID, policyName string) error
    List(ctx context.Context, tenantID string, req *ListPoliciesRequest) (*ListPoliciesResponse, error)
    Validate(ctx context.Context, tenantID string, policy *Policy) (*ValidationResult, error)
    Test(ctx context.Context, tenantID string, req *TestPolicyRequest) (*TestPolicyResponse, error)
    Simulate(ctx context.Context, tenantID string, req *SimulateRequest) (*SimulateResponse, error)
    GetEffectivePermissions(ctx context.Context, tenantID string, req *EffectivePermissionsRequest) (*EffectivePermissionsResponse, error)
}
```

```go
type RoleClient interface {
    Create(ctx context.Context, tenantID string, req *CreateRoleRequest) (*Role, error)
    Get(ctx context.Context, tenantID, roleID string) (*Role, error)
    Update(ctx context.Context, tenantID, roleID string, req *UpdateRoleRequest) (*Role, error)
    Delete(ctx context.Context, tenantID, roleID string) error
    List(ctx context.Context, tenantID string, req *ListRolesRequest) (*ListRolesResponse, error)
    Reconcile(ctx context.Context, tenantID string) (*ReconcileRolesResponse, error)
}
```

```go
type SessionClient interface {
    Get(ctx context.Context, sessionID string) (*Session, error)
    List(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error)
    Revoke(ctx context.Context, sessionID string) error
    RevokeAll(ctx context.Context, tenantID, userID string) error
    RevokeOthers(ctx context.Context, tenantID, keepSessionID string) error
    Touch(ctx context.Context, sessionID string) error
}
```

```go
type TenantClient interface {
    Create(ctx context.Context, req *CreateTenantRequest) (*Tenant, error)
    Get(ctx context.Context, tenantID string) (*Tenant, error)
    Update(ctx context.Context, tenantID string, req *UpdateTenantRequest) (*Tenant, error)
    Delete(ctx context.Context, tenantID string) error
    List(ctx context.Context, req *ListTenantsRequest) (*ListTenantsResponse, error)
    Provision(ctx context.Context, req *ProvisionTenantRequest) (*ProvisionTenantResponse, error)
}
```

`Tenant.Provisioning` is nil for a finished tenant. While the creation or the
deletion of a tenant has not finished, `List` returns the tenant with
`Provisioning.State` set to `TenantProvisioningUnfinished` (`unfinished`),
`TenantProvisioningRollingBack` (`rolling-back`) or `TenantProvisioningDeleting`
(`deleting`), on every transport.

```go
type UserClient interface {
    Create(ctx context.Context, tenantID string, req *CreateUserRequest) (*User, error)
    Get(ctx context.Context, tenantID, userID string) (*User, error)
    GetByEmail(ctx context.Context, tenantID, email string) (*User, error)
    FindByUsername(ctx context.Context, tenantID, username string) (*User, error)
    Update(ctx context.Context, tenantID, userID string, req *UpdateUserRequest) (*User, error)
    Delete(ctx context.Context, tenantID, userID string) error
    List(ctx context.Context, tenantID string, req *ListUsersRequest) (*ListUsersResponse, error)
    AssignRole(ctx context.Context, tenantID, userID, roleID string) error
    RevokeRole(ctx context.Context, tenantID, userID, roleID string) error
    Suspend(ctx context.Context, tenantID, userID string) error
    Unsuspend(ctx context.Context, tenantID, userID string) error
    Approve(ctx context.Context, tenantID, userID string) error
    Reject(ctx context.Context, tenantID, userID, reason string) error
}
```

```go
type UserRoleBindingClient interface {
    List(ctx context.Context, tenantID, userID string) ([]RoleBinding, error)
    Add(ctx context.Context, tenantID, userID string, b RoleBinding) error
    Remove(ctx context.Context, tenantID, userID string, b RoleBinding) error
}
```

### images

`client.Compute().Images()`: The OCI image registry. `images.NewClient(baseURL, opts...)` returns a `*images.Client` with `Ping`, `Catalog`, `Tags`, `GetManifest`, `PutManifest`, `DeleteManifest`, `GetBlob`, `PushBlob`, `BlobExists`, `Referrers`, `Challenge`, `Attest` and `Session`; options `WithHTTPClient`, `WithMaxBlobBytes`, `WithSession`.

### kms

`client.Security().KMS()`: Key management.

```go
type Client interface {
    GenerateKey(ctx context.Context, req *GenerateKeyRequest) (*GenerateKeyResponse, error)
    GetKey(ctx context.Context, keyID string) (*KeyInfo, error)
    GetPublicKey(ctx context.Context, keyID string) (*GetPublicKeyResponse, error)
    ListKeys(ctx context.Context) (*ListKeysResponse, error)
    RotateKey(ctx context.Context, keyID string) (*RotateKeyResponse, error)
    DeleteKey(ctx context.Context, keyID string) error
    ImportKey(ctx context.Context, req *ImportKeyRequest) (*ImportKeyResponse, error)
    ExportKey(ctx context.Context, req *ExportKeyRequest) (*ExportKeyResponse, error)
    RevokeKey(ctx context.Context, keyID, reason string) error
    ListKeyVersions(ctx context.Context, keyID string) (*ListKeyVersionsResponse, error)
    UpdateKeyStatus(ctx context.Context, req *UpdateKeyStatusRequest) (*UpdateKeyStatusResponse, error)
    GetKeyMetadata(ctx context.Context, keyID string) (*KeyMetadataResponse, error)
    UpdateKeyMetadata(ctx context.Context, req *UpdateKeyMetadataRequest) (*KeyMetadataResponse, error)
    SetKeyPolicy(ctx context.Context, req *SetKeyPolicyRequest) error
    GetKeyPolicy(ctx context.Context, keyID string) (*KeyPolicy, error)
    SetKeyRotationPolicy(ctx context.Context, req *SetKeyRotationPolicyRequest) (*KeyRotationPolicy, error)
    GetKeyRotationPolicy(ctx context.Context, keyID string) (*KeyRotationPolicy, error)
    DeleteKeyRotationPolicy(ctx context.Context, keyID string) error
    GetSupportedAlgorithms(ctx context.Context) (*SupportedAlgorithmsResponse, error)
    BackendStatus(ctx context.Context) (*BackendStatusResponse, error)
    UnwrapKey(ctx context.Context, req *UnwrapKeyRequest) (*UnwrapKeyResponse, error)
}
```

```go
type PublicKeyVersionGetter interface {
    GetPublicKeyVersion(ctx context.Context, keyID string, version int) (*GetPublicKeyResponse, error)
}
```

### kv

`client.KV()`: Key-value storage, with watches.

```go
type Client interface {
    Put(ctx context.Context, req *service.PutRequest) (*service.PutResponse, error)
    Get(ctx context.Context, req *service.GetRequest) (*service.GetResponse, error)
    Delete(ctx context.Context, req *service.DeleteRequest) (*service.DeleteResponse, error)
    List(ctx context.Context, req *service.ListRequest) (*service.ListResponse, error)
    Watch(ctx context.Context, key string, opts ...WatchOption) (Watcher, error)
    WatchPrefix(ctx context.Context, prefix string, opts ...WatchOption) (Watcher, error)
}
```

```go
type Watcher interface {
    Events() <-chan *WatchEvent
    Err() error
    Close() error
}
```

### messaging

`client.Messaging()`: Messaging.

```go
type Client interface {
    CreateChannel(ctx context.Context, req *CreateChannelRequest) (*Channel, error)
    DeleteChannel(ctx context.Context, name string) error
    GetChannel(ctx context.Context, name string) (*Channel, error)
    ListChannels(ctx context.Context) (*ListChannelsResponse, error)
    Subscribe(ctx context.Context, req *SubscribeRequest) (*Subscription, error)
    Unsubscribe(ctx context.Context, subscriptionID string) error
    Publish(ctx context.Context, req *PublishRequest) error
    PublishDelta(ctx context.Context, req *PublishDeltaRequest) error
    WatchChannel(ctx context.Context, req *WatchChannelRequest) (*Subscription, error)
    GetStats(ctx context.Context) (*Stats, error)
    GetDedupStats(ctx context.Context, channel string) (*DedupStats, error)
    GetChannelStats(ctx context.Context, channel string) (*ChannelStats, error)
}
```

### objectstorage

`client.ObjectStorage()`: Object storage.

```go
type Client interface {
    PutObject(ctx context.Context, req *PutObjectRequest) (*PutObjectResponse, error)
    GetObject(ctx context.Context, req *GetObjectRequest) (*GetObjectResponse, error)
    DeleteObject(ctx context.Context, req *DeleteObjectRequest) (*DeleteObjectResponse, error)
    HeadObject(ctx context.Context, req *HeadObjectRequest) (*HeadObjectResponse, error)
    ListObjects(ctx context.Context, req *ListObjectsRequest) (*ListObjectsResponse, error)
    ListByTag(ctx context.Context, req *ListByTagRequest) (*ListByTagResponse, error)
    ListByTenant(ctx context.Context, req *ListByTenantRequest) (*ListByTenantResponse, error)
    CopyObject(ctx context.Context, req *CopyObjectRequest) (*CopyObjectResponse, error)
    ReplicateObject(ctx context.Context, req *ReplicateObjectRequest) (*ReplicateObjectResponse, error)
    MigrateObject(ctx context.Context, req *MigrateObjectRequest) (*MigrateObjectResponse, error)
    ArchiveObject(ctx context.Context, req *ArchiveObjectRequest) (*ArchiveObjectResponse, error)
    RestoreObject(ctx context.Context, req *RestoreObjectRequest) (*RestoreObjectResponse, error)
    VerifyObject(ctx context.Context, req *VerifyObjectRequest) (*VerifyObjectResponse, error)
    SetObjectPolicy(ctx context.Context, req *SetObjectPolicyRequest) (*SetObjectPolicyResponse, error)
    GetObjectPolicy(ctx context.Context, req *GetObjectPolicyRequest) (*GetObjectPolicyResponse, error)
    ListBackends(ctx context.Context, req *ListBackendsRequest) (*ListBackendsResponse, error)
    GetBackendHealth(ctx context.Context, req *GetBackendHealthRequest) (*GetBackendHealthResponse, error)
    GetTenantUsage(ctx context.Context, req *GetTenantUsageRequest) (*GetTenantUsageResponse, error)
    GetTenantQuotas(ctx context.Context, req *GetTenantQuotasRequest) (*GetTenantQuotasResponse, error)
    SetTenantQuotas(ctx context.Context, req *SetTenantQuotasRequest) (*SetTenantQuotasResponse, error)
    BatchPutObjects(ctx context.Context, req *BatchPutObjectsRequest) (*BatchPutObjectsResponse, error)
    BatchGetObjects(ctx context.Context, req *BatchGetObjectsRequest) (*BatchGetObjectsResponse, error)
    BatchDeleteObjects(ctx context.Context, req *BatchDeleteObjectsRequest) (*BatchDeleteObjectsResponse, error)
    StreamPutObject(ctx context.Context, opts StreamPutOptions) (StreamPutWriter, error)
    StreamGetObject(ctx context.Context, req *GetObjectRequest) (StreamGetReader, error)
}
```

```go
type StreamPutWriter interface {
    Write(p []byte) (n int, err error)
    Close() (*PutObjectResponse, error)
    Abort() error
    BytesWritten() int64
}
```

```go
type StreamGetReader interface {
    Read(p []byte) (n int, err error)
    Close() error
    Metadata() *ObjectMetadata
    ReadMetadata() (*ObjectMetadata, error)
    TotalSize() int64
    BytesRead() int64
}
```

### objectstorageadmin

`client.ObjectStorageAdmin()`: Object storage administration.

```go
type Client interface {
    CreateBackend(ctx context.Context, req *CreateBackendRequest) (*CreateBackendResponse, error)
    UpdateBackend(ctx context.Context, req *UpdateBackendRequest) (*UpdateBackendResponse, error)
    DeleteBackend(ctx context.Context, req *DeleteBackendRequest) (*DeleteBackendResponse, error)
    SetBackendStatus(ctx context.Context, req *SetBackendStatusRequest) (*SetBackendStatusResponse, error)
    GetStorageStats(ctx context.Context, req *GetStorageStatsRequest) (*GetStorageStatsResponse, error)
    RunGarbageCollection(ctx context.Context, req *RunGarbageCollectionRequest) (*RunGarbageCollectionResponse, error)
    GetGarbageCollectionProgress(ctx context.Context, req *GetGarbageCollectionProgressRequest) (*GetGarbageCollectionProgressResponse, error)
    RepairObject(ctx context.Context, req *RepairObjectRequest) (*RepairObjectResponse, error)
    CompactBackend(ctx context.Context, req *CompactBackendRequest) (*CompactBackendResponse, error)
}
```

### objecttransfer

`client.ObjectTransfer()`: Object transfer.

```go
type Client interface {
    FetchObject(ctx context.Context, req *FetchObjectRequest) (*FetchObjectResponse, error)
    StreamFetchObjects(ctx context.Context, req *StreamFetchObjectsRequest) (<-chan *FetchObjectResponse, error)
}
```

### ollama

`client.Ollama()`: Ollama models.

```go
type Client interface {
    Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error)
    EmbedWithModel(ctx context.Context, req *EmbedWithModelRequest) (*EmbedResponse, error)
    EmbedBatch(ctx context.Context, req *EmbedBatchRequest) (*EmbedBatchResponse, error)
    ListModels(ctx context.Context, req *ListModelsRequest) (*ListModelsResponse, error)
    GetModelInfo(ctx context.Context, req *GetModelInfoRequest) (*GetModelInfoResponse, error)
    Health(ctx context.Context, req *HealthRequest) (*HealthResponse, error)
    IsAvailable() bool
}
```

### operations

`client.Operations()`: Data migration, node replacement and upgrades.

```go
type Client interface {
    MigrateData(ctx context.Context, req *MigrateDataRequest) (*MigrateDataResponse, error)
    GetMigrationProgress(ctx context.Context, req *GetMigrationProgressRequest) (*GetMigrationProgressResponse, error)
    ReplaceNode(ctx context.Context, req *ReplaceNodeRequest) (*ReplaceNodeResponse, error)
    UpgradeNode(ctx context.Context, req *UpgradeNodeRequest) (*UpgradeNodeResponse, error)
    GetUpgradeStatus(ctx context.Context, req *GetUpgradeStatusRequest) (*GetUpgradeStatusResponse, error)
}
```

### orchestrator

`client.Orchestrator()`: Fleet management: sessions, tasks, fleet nodes, jobs, placement, spend and cost settings.

```go
type Client interface {
    SpawnSession(ctx context.Context, req *SpawnSessionRequest) (*SpawnSessionResponse, error)
    PromptSession(ctx context.Context, req *PromptSessionRequest) (*PromptSessionResponse, error)
    SessionStatus(ctx context.Context, req *SessionStatusRequest) (*SessionStatusResponse, error)
    CloseSession(ctx context.Context, req *CloseSessionRequest) (*CloseSessionResponse, error)
    ListSessions(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error)
    RotateSessionAccount(ctx context.Context, req *RotateSessionAccountRequest) (*RotateSessionAccountResponse, error)
    CreateTask(ctx context.Context, req *CreateTaskRequest) (*Task, error)
    GetTask(ctx context.Context, req *GetTaskRequest) (*Task, error)
    ListTasks(ctx context.Context, req *ListTasksRequest) (*ListTasksResponse, error)
    ClaimTask(ctx context.Context, req *ClaimTaskRequest) (*ClaimTaskResponse, error)
    CompleteTask(ctx context.Context, req *CompleteTaskRequest) (*CompleteTaskResponse, error)
    BlockTask(ctx context.Context, req *BlockTaskRequest) (*BlockTaskResponse, error)
    ReadmitTask(ctx context.Context, req *ReadmitTaskRequest) (*ReadmitTaskResponse, error)
    AttentionList(ctx context.Context, req *AttentionListRequest) (*AttentionListResponse, error)
    AttentionResolve(ctx context.Context, req *AttentionResolveRequest) (*AttentionItem, error)
    DeleteTask(ctx context.Context, req *DeleteTaskRequest) (*DeleteTaskResponse, error)
    ListBackends(ctx context.Context, params ...page.Params) (*ListBackendsResponse, error)
    ListRunners(ctx context.Context, params ...page.Params) (*ListJobRunnersResponse, error)
    ListBackendModels(ctx context.Context, req *ListBackendModelsRequest) (*ListBackendModelsResponse, error)
    Health(ctx context.Context) (*HealthCheckReport, error)
    RegisterFleetNode(ctx context.Context, req *RegisterFleetNodeRequest) (*RegisterFleetNodeResponse, error)
    GetFleetNode(ctx context.Context, req *GetFleetNodeRequest) (*FleetNode, error)
    ListFleetNodes(ctx context.Context, req *ListFleetNodesRequest) (*ListFleetNodesResponse, error)
    RemoveFleetNode(ctx context.Context, req *RemoveFleetNodeRequest) (*RemoveFleetNodeResponse, error)
    FleetNodeHeartbeat(ctx context.Context, req *FleetNodeHeartbeatRequest) (*FleetNodeHeartbeatResponse, error)
    DecomposeTask(ctx context.Context, req *DecomposeTaskRequest) (*DecomposeTaskResponse, error)
    SpawnChildJob(ctx context.Context, req *SpawnChildJobRequest) (*SpawnChildJobResponse, error)
    StartJob(ctx context.Context, req *StartJobRequest) (*StartJobResponse, error)
    GetJobStatus(ctx context.Context, req *GetJobStatusRequest) (*JobStatus, error)
    ListJobs(ctx context.Context, req *ListJobsRequest) (*ListJobsResponse, error)
    CancelJob(ctx context.Context, req *CancelJobRequest) (*CancelJobResponse, error)
    SubscribeJobEvents(ctx context.Context, req *SubscribeJobEventsRequest) (<-chan *JobEvent, error)
    GetSessionHistory(ctx context.Context, req *GetSessionHistoryRequest) (*GetSessionHistoryResponse, error)
    GetSessionConversation(ctx context.Context, req *GetSessionConversationRequest) (*GetSessionConversationResponse, error)
    GetSpendReport(ctx context.Context, req *GetSpendReportRequest) (*GetSpendReportResponse, error)
    GetTenantSpendPolicy(ctx context.Context, req *GetTenantSpendPolicyRequest) (*TenantSpendPolicy, error)
    SetTenantSpendPolicy(ctx context.Context, req *SetTenantSpendPolicyRequest) (*TenantSpendPolicy, error)
    SubscribeSessionEvents(ctx context.Context, req *SubscribeSessionEventsRequest) (<-chan *SessionEventEnvelope, error)
    Inference(ctx context.Context, req *InferenceRequest) (*InferenceResponse, error)
    InferenceStream(ctx context.Context, req *InferenceRequest) (<-chan *InferenceChunk, error)
    CreateWorkflow(ctx context.Context, req *CreateWorkflowRequest) (*WorkflowDefinition, error)
    ListWorkflows(ctx context.Context, req *ListWorkflowsRequest) (*ListWorkflowsResponse, error)
    GetWorkflow(ctx context.Context, req *GetWorkflowRequest) (*WorkflowDefinition, error)
    UpdateWorkflow(ctx context.Context, req *UpdateWorkflowRequest) (*WorkflowDefinition, error)
    DeleteWorkflow(ctx context.Context, req *DeleteWorkflowRequest) error
    DisableFleetNode(ctx context.Context, req *DisableFleetNodeRequest) (*DisableFleetNodeResponse, error)
    EnableFleetNode(ctx context.Context, req *EnableFleetNodeRequest) (*EnableFleetNodeResponse, error)
    SubmitTaskArtifacts(ctx context.Context, req *SubmitTaskArtifactsRequest) (*SubmitTaskArtifactsResponse, error)
    GetTaskArtifact(ctx context.Context, req *GetTaskArtifactRequest) (*TaskArtifact, error)
    ListTaskArtifacts(ctx context.Context, req *ListTaskArtifactsRequest) (*ListTaskArtifactsResponse, error)
    GetCostSettings(ctx context.Context, req *GetCostSettingsRequest) (*CostSettings, error)
    SetCostSettings(ctx context.Context, req *SetCostSettingsRequest) (*CostSettings, error)
    DeclareFleetPlacementSpec(ctx context.Context, req *DeclareFleetPlacementSpecRequest) (*FleetPlacementSpec, error)
    GetFleetPlacementSpec(ctx context.Context, req *FleetPlacementSpecRequest) (*FleetPlacementSpec, error)
    ListFleetPlacementSpecs(ctx context.Context, req *ListFleetPlacementSpecsRequest) (*ListFleetPlacementSpecsResponse, error)
    WithdrawFleetPlacementSpec(ctx context.Context, req *FleetPlacementSpecRequest) (*WithdrawFleetPlacementSpecResponse, error)
    GetFleetPlacementDrift(ctx context.Context, req *FleetPlacementSpecRequest) (*FleetPlacementDrift, error)
    ListFleetPlacementConsents(ctx context.Context, req *ListFleetPlacementConsentsRequest) (*ListFleetPlacementConsentsResponse, error)
    AnswerFleetPlacementConsent(ctx context.Context, req *AnswerFleetPlacementConsentRequest) (*FleetPlacementConsentRequest, error)
    ListFleetPlacementActuations(ctx context.Context, req *ListFleetPlacementActuationsRequest) (*ListFleetPlacementActuationsResponse, error)
}
```

### page

Shared pagination types: `Params` and `Envelope` (`HasMore()`).

### parameterstore

`client.ParameterStore()`: The parameter store.

```go
type Client interface {
    GetParameter(ctx context.Context, req *GetParameterRequest) (*GetParameterResponse, error)
    SetParameter(ctx context.Context, req *SetParameterRequest) (*SetParameterResponse, error)
    DeleteParameter(ctx context.Context, req *DeleteParameterRequest) (*DeleteParameterResponse, error)
    GetParameters(ctx context.Context, req *GetParametersRequest) (*GetParametersResponse, error)
    SetParameters(ctx context.Context, req *SetParametersRequest) (*SetParametersResponse, error)
    DeleteParameters(ctx context.Context, req *DeleteParametersRequest) (*DeleteParametersResponse, error)
    ListParameters(ctx context.Context, req *ListParametersRequest) (*ListParametersResponse, error)
    SearchByTags(ctx context.Context, req *SearchByTagsRequest) (*SearchByTagsResponse, error)
}
```

### policydocuments

`client.PolicyDocuments()`: A tenant's signed policy documents.

```go
type Client interface {
    Put(ctx context.Context, req *PutRequest) (*Document, error)
    Get(ctx context.Context, req *GetRequest) (*Document, error)
}
```

### project

`client.Project()`: Projects.

```go
type Client interface {
    Create(ctx context.Context, req *CreateProjectRequest) (*ProjectInfo, error)
    Get(ctx context.Context, tenantID, projectID string) (*ProjectInfo, error)
    GetByName(ctx context.Context, tenantID, name string) (*ProjectInfo, error)
    Update(ctx context.Context, req *UpdateProjectRequest) (*ProjectInfo, error)
    Delete(ctx context.Context, tenantID, projectID string) error
    List(ctx context.Context, req *ListProjectsRequest) (*ListProjectsResponse, error)
    GrantFleetNodeRole(ctx context.Context, req *GrantFleetNodeRoleRequest) (*GrantFleetNodeRoleResponse, error)
    RevokeFleetNodeRole(ctx context.Context, req *RevokeFleetNodeRoleRequest) (*RevokeFleetNodeRoleResponse, error)
}
```

### prompt

`client.Prompts()`: A tenant's prompt overrides at the tenant and project scopes.

```go
type Client interface {
    List(ctx context.Context, req *ListRequest) (*ListResponse, error)
    Get(ctx context.Context, req *GetRequest) (*Record, error)
    Effective(ctx context.Context, addr *Address) (*EffectivePrompt, error)
    Diff(ctx context.Context, addr *Address) (*Diff, error)
    History(ctx context.Context, addr *Address) (*History, error)
    Put(ctx context.Context, req *PutRequest) (*Record, error)
    Rollback(ctx context.Context, req *RollbackRequest) (*Record, error)
    Reset(ctx context.Context, req *ResetRequest) (*Record, error)
}
```

### query

`client.Query()`: Queries over stored entities.

```go
type Client interface {
    Execute(ctx context.Context, req *QueryRequest) (*QueryResponse, error)
}
```

### rag

`client.RAG()`: Retrieval-augmented generation.

```go
type Client interface {
    Query(ctx context.Context, req *QueryRequest) (*QueryResponse, error)
    BuildContext(ctx context.Context, req *BuildContextRequest) (*BuildContextResponse, error)
}
```

### rbac

`client.Security().RBAC()`: Role-based access control.

```go
type Client interface {
    CreateRole(ctx context.Context, req *CreateRoleRequest) (*CreateRoleResponse, error)
    DeleteRole(ctx context.Context, req *DeleteRoleRequest) (*DeleteRoleResponse, error)
    ListRoles(ctx context.Context, req *ListRolesRequest) (*ListRolesResponse, error)
    AssignRole(ctx context.Context, req *AssignRoleRequest) (*AssignRoleResponse, error)
    RevokeRole(ctx context.Context, req *RevokeRoleRequest) (*RevokeRoleResponse, error)
}
```

### registry

`client.Registry()`: Lease-based service-instance endpoints: register, renew, deregister, resolve, watch.

```go
type Client interface {
    Register(ctx context.Context, req *RegisterRequest) (*RegisterResponse, error)
    Renew(ctx context.Context, leaseID int64) (*RenewResponse, error)
    Deregister(ctx context.Context, leaseID int64) error
    Resolve(ctx context.Context, service string) (*ResolveResponse, error)
    Watch(ctx context.Context, req *WatchRequest) (<-chan Event, error)
}
```

### scheduler

`client.Scheduler()`: The scheduler.

```go
type Client interface {
    CreateJob(ctx context.Context, req *CreateJobRequest) (*CreateJobResponse, error)
    GetJob(ctx context.Context, jobID uint64) (*JobInfo, error)
    UpdateJob(ctx context.Context, req *UpdateJobRequest) (*JobInfo, error)
    DeleteJob(ctx context.Context, jobID uint64) error
    DeleteJobWithOptions(ctx context.Context, req *DeleteJobRequest) (*DeleteJobResponse, error)
    ListJobs(ctx context.Context, opts *ListJobsOptions) (*ListJobsResponse, error)
    TriggerJob(ctx context.Context, jobID uint64) (*TriggerJobResponse, error)
    PauseJob(ctx context.Context, jobID uint64) (*PauseJobResponse, error)
    ResumeJob(ctx context.Context, jobID uint64) (*ResumeJobResponse, error)
    CancelJob(ctx context.Context, jobID uint64, reason string) (*CancelJobResponse, error)
    GetJobHistory(ctx context.Context, jobID uint64, opts *HistoryOptions) (*JobHistoryResponse, error)
    GetStatus(ctx context.Context) (*SchedulerStatus, error)
    RegisterNode(ctx context.Context, req *RegisterNodeRequest) (*NodeInfo, error)
    RenewNode(ctx context.Context, nodeID string) error
    DeregisterNode(ctx context.Context, nodeID string) error
    GetNode(ctx context.Context, nodeID string) (*NodeInfo, error)
    ListNodes(ctx context.Context) ([]*NodeInfo, error)
    CordonNode(ctx context.Context, nodeID string) (*NodeInfo, error)
    UncordonNode(ctx context.Context, nodeID string) (*NodeInfo, error)
    DrainNode(ctx context.Context, nodeID string) ([]*Placement, error)
    Place(ctx context.Context, req *PlacementRequest) (*PlaceResult, error)
    Release(ctx context.Context, workloadID string) error
    GetPlacement(ctx context.Context, workloadID string) (*Placement, error)
    ListPlacements(ctx context.Context, filter *PlacementFilter) ([]*Placement, error)
}
```

```go
type RemoteRunClient interface {
    ListRemoteRuns(ctx context.Context, handlers []string) ([]*RemoteRun, error)
    CompleteRemoteRun(ctx context.Context, req *CompleteRemoteRunRequest) error
}
```

### sdlc

`client.SDLC()`: SDLC forge bindings and deliveries.

```go
type Client interface {
    Bind(ctx context.Context, req *BindRequest) (*ProjectBinding, error)
    Unbind(ctx context.Context, tenantID, projectID string) error
    Binding(ctx context.Context, tenantID, projectID string) (*ProjectBinding, error)
    Delivery(ctx context.Context, tenantID, taskID string) (*Delivery, error)
    ListForges(ctx context.Context) (*ListForgesResponse, error)
    Onboard(ctx context.Context, tenantID, projectID string) (*OnboardingReport, error)
    OnboardRepo(ctx context.Context, req *RepoOnboardRequest) (*RepoOnboardingReport, error)
    Conformance(ctx context.Context, tenantID, projectID string) (*ConformanceReport, error)
    OpenWork(ctx context.Context, tenantID, projectID string) (*OpenWork, error)
    Reviewer(ctx context.Context, tenantID, projectID string, pullRequest int) (*ReviewerSelection, error)
    SetReviewer(ctx context.Context, req *SetReviewerRequest) (*ReviewerSelection, error)
    ClearReviewer(ctx context.Context, tenantID, projectID string, pullRequest int) (*ReviewerSelection, error)
    FileIssue(ctx context.Context, req *FileIssueRequest) (*ForgeIssue, error)
    Collaborators(ctx context.Context, tenantID, projectID string) (*CollaboratorsResponse, error)
    AdoptIssue(ctx context.Context, req *AdoptIssueRequest) (*Adoption, error)
    WorkerImageStatus(ctx context.Context) (*WorkerImageStatus, error)
    RefreshWorkerImage(ctx context.Context) (*WorkerImageStatus, error)
}
```

### secrets

`client.Security().Secrets()`: Secrets.

```go
type Client interface {
    Store(ctx context.Context, req *StoreSecretRequest) (*StoreSecretResponse, error)
    Get(ctx context.Context, path string, opts ...GetOption) (*Secret, error)
    GetWithBytes(ctx context.Context, path, field string, fn func([]byte) error, opts ...GetOption) error
    List(ctx context.Context, prefix string) (*ListSecretsResponse, error)
    Delete(ctx context.Context, path string) error
    Ensure(ctx context.Context, req *EnsureSecretRequest) (*EnsureSecretResponse, error)
    GetVersion(ctx context.Context, req *GetSecretVersionRequest) (*SecretVersionInfo, error)
    ListVersions(ctx context.Context, secretID string) (*ListSecretVersionsResponse, error)
    Rotate(ctx context.Context, req *RotateSecretRequest) (*RotateSecretResponse, error)
    Rollback(ctx context.Context, req *RollbackSecretRequest) (*RollbackSecretResponse, error)
    UpdateStatus(ctx context.Context, req *UpdateSecretStatusRequest) error
    SetRotationPolicy(ctx context.Context, req *SetRotationPolicyRequest) error
    GetRotationPolicy(ctx context.Context, secretID string) (*RotationPolicy, error)
}
```

### services

`client.Services()`: The service plane: deploy, undeploy, redeploy, start, stop, resume, restart, and reads.

```go
type Client interface {
    Deploy(ctx context.Context, manifest *SignedManifest) (*Record, error)
    Redeploy(ctx context.Context, release *SignedRelease) (*Record, error)
    Undeploy(ctx context.Context, name string) error
    Start(ctx context.Context, name string) (*Record, error)
    Stop(ctx context.Context, name string) (*Record, error)
    Resume(ctx context.Context, name string) (*Record, error)
    Restart(ctx context.Context, name string) (*Record, error)
}
```

### spend

Shared spend-policy types: `AccountPolicy`, `Limits`, `Window`, `BreakerPolicy`.

### ssh

`client.Security().SSH()`: SSH keys, known hosts, authorized keys and sessions. `ssh.Client` is an alias of the go-xkms SSH client; `ssh.NewClient(t)` builds it over a transport.

### timeseries

`client.TimeSeries()`: Time-series writes and queries.

```go
type Client interface {
    Write(ctx context.Context, req *WriteRequest) error
    Query(ctx context.Context, req *QueryRequest) (*QueryResponse, error)
    SetRetention(ctx context.Context, req *SetRetentionRequest) error
    GetRetention(ctx context.Context, req *GetRetentionRequest) (*GetRetentionResponse, error)
}
```

### transaction

`client.Transaction()`: Compare-and-swap transactions.

```go
type Client interface {
    Execute(ctx context.Context, req *TxnRequest) (*TxnResponse, error)
}
```

### trust

`client.Security().Trust()`: Request and response types of the trust service. `Security().Trust()` returns `TrustService`: `PublishDANE`, `CrossSignedRootPool`, `CrossSignedRoots`, `AutoImportAIA`, `Bootstrap()`.

### vector

`client.Vector()`: Vector collections and search.

```go
type Client interface {
    CreateNamespace(ctx context.Context, req *CreateNamespaceRequest) (*CreateNamespaceResponse, error)
    DeleteNamespace(ctx context.Context, req *DeleteNamespaceRequest) (*DeleteNamespaceResponse, error)
    ListNamespaces(ctx context.Context, req *ListNamespacesRequest) (*ListNamespacesResponse, error)
    GetNamespaceInfo(ctx context.Context, req *GetNamespaceInfoRequest) (*GetNamespaceInfoResponse, error)
    Upsert(ctx context.Context, req *UpsertRequest) (*UpsertResponse, error)
    BatchUpsert(ctx context.Context, req *BatchUpsertRequest) (*BatchUpsertResponse, error)
    Get(ctx context.Context, req *GetRequest) (*GetResponse, error)
    Delete(ctx context.Context, req *DeleteRequest) (*DeleteResponse, error)
    BatchDelete(ctx context.Context, req *BatchDeleteRequest) (*BatchDeleteResponse, error)
    List(ctx context.Context, req *ListVectorsRequest) (*ListVectorsResponse, error)
    UpdateMetadata(ctx context.Context, req *UpdateMetadataRequest) (*UpdateMetadataResponse, error)
    SearchSimilar(ctx context.Context, req *SearchSimilarRequest) (*SearchSimilarResponse, error)
    SearchByID(ctx context.Context, req *SearchByIDRequest) (*SearchByIDResponse, error)
    HybridSearch(ctx context.Context, req *HybridSearchRequest) (*HybridSearchResponse, error)
    SearchByMetadata(ctx context.Context, req *SearchByMetadataRequest) (*SearchByMetadataResponse, error)
    RebuildIndex(ctx context.Context, req *RebuildIndexRequest) (*RebuildIndexResponse, error)
    GetIndexProgress(ctx context.Context, req *GetIndexProgressRequest) (*GetIndexProgressResponse, error)
    Export(ctx context.Context, req *ExportRequest) ([]*ExportResponse, error)
    Import(ctx context.Context, batches []*ImportRequest) (*ImportResponse, error)
    Compact(ctx context.Context, req *CompactRequest) (*CompactResponse, error)
    GetCompactionProgress(ctx context.Context, req *GetCompactionProgressRequest) (*GetCompactionProgressResponse, error)
    GetStats(ctx context.Context, req *GetStatsRequest) (*GetStatsResponse, error)
}
```

## Seal and unseal

There is no seal client. Seal, unseal, init, rekey and status go through `Security().Barrier()`, which returns `QRDBBarrierClient`, the re-export of go-qrdb's `BarrierClient`.

## DEKClient

Provides Data Encryption Key (DEK) management: lifecycle, rotation, AEAD
safety limits and re-encryption.

`client.Security().DEK()` returns the client of a connected `Client`. A
consumer that owns its own `quicbaas.Transport` builds the same client with
`quicbaas.NewDEKClient(t)` (nil for a nil transport). Every request and
response type is named from the root package, so no generated `api/proto`
type is needed.

No transport serves these methods any more: over the embedded transport each
answers unknown method. The client is retired next; use
[QRDBDEKClient](#qrdbdekclient). See
[data encryption keys](../data-encryption-keys/api.md).

| Method | Description |
|--------|-------------|
| `CreateDEK(ctx, *CreateDEKSDKRequest) (*CreateDEKSDKResponse, error)` | Creates a DEK at a path |
| `GetDEK(ctx, path string) (*DEKInfo, error)` | Returns a DEK's metadata |
| `ListDEKs(ctx, *ListDEKsSDKRequest) (*ListDEKsSDKResponse, error)` | Lists DEKs under an optional path prefix |
| `RotateDEK(ctx, *RotateDEKSDKRequest) (*RotateDEKSDKResponse, error)` | Creates a new version of a DEK |
| `DeleteDEK(ctx, *DeleteDEKSDKRequest) (*DeleteDEKSDKResponse, error)` | Removes a DEK (force or migration required) |
| `GetDEKStatus(ctx, path string) (*DEKStatusResponse, error)` | Returns a DEK's status, including AEAD usage |
| `SetDefaultDEK(ctx, path string) (*SetDefaultDEKResponse, error)` | Marks a DEK as the default for its path level |
| `SetDEKSafety(ctx, *SetDEKSafetyRequest) error` | Sets a DEK's AEAD safety limits |
| `ClearDEKSafety(ctx, path string) error` | Removes a DEK's custom AEAD safety limits |
| `StartReencryption(ctx, *StartReencryptionRequest) (*StartReencryptionResponse, error)` | Returns a not-implemented error after validating the request; nothing is re-encrypted |
| `GetReencryptionProgress(ctx, *GetReencryptionProgressRequest) (*ReencryptionProgressResponse, error)` | Reports the idle re-encryption state (`ReencryptionProgress`); no operation runs |

**Example:**

```go
// Over a connected client.
deks := client.Security().DEK()

// Or over a transport the consumer owns.
deks = quicbaas.NewDEKClient(t)

resp, err := deks.CreateDEK(ctx, &quicbaas.CreateDEKSDKRequest{
    Path:      "tenants/acme/orders",
    Algorithm: "AES-256-GCM",
})
if err != nil {
    return err
}
err = deks.SetDEKSafety(ctx, &quicbaas.SetDEKSafetyRequest{
    Path:           resp.DEK.Path,
    MaxOperations:  1 << 32,
    WarningPercent: 80,
})
```

## QRDBDEKClient

The re-export of go-qrdb's DEK service (`transport.DEKClient`): the caller's
per-tenant data encryption keyring, a versioned set of AES-256-GCM keys that
never leave the server.

`client.Security().TenantDEK()` returns it on all six transports. gRPC, Unix
and embedded reach the go-qrdb SDK client's `DEK()`; REST, QUIC and MCP reach
the same go-qrdb service through the server. Every call acts on the caller's
own tenant: go-qrdb refuses a request that names another tenant with
`PermissionDenied`, from the system tenant too, and authorizes each verb with
its own `dek` permission. An embedded client binds the tenant named by
`WithTenant` and refuses a call that resolves no tenant. A client built by
`NewClientWithTransport` returns `Unimplemented`.

| Method | Description |
|--------|-------------|
| `TenantDEKStatus(ctx, *QRDBTenantDEKRequest) (*QRDBTenantDEKStatusResponse, error)` | Returns the keyring's versions; never a key |
| `TenantDEKRotate(ctx, *QRDBTenantDEKRequest) (*QRDBTenantDEKStatusResponse, error)` | Adds a key version and makes it current; earlier versions still decrypt |
| `TenantDEKRetire(ctx, *QRDBTenantDEKRetireRequest) (*QRDBTenantDEKStatusResponse, error)` | Destroys an old version's key; refuses the current version |
| `TenantDEKEncrypt(ctx, *QRDBTenantDEKEncryptRequest) (*QRDBTenantDEKEncryptResponse, error)` | Seals plaintext under the current version |
| `TenantDEKDecrypt(ctx, *QRDBTenantDEKDecryptRequest) (*QRDBTenantDEKDecryptResponse, error)` | Opens a ciphertext sealed for the caller's tenant |
| `TenantDEKRewrap(ctx, *QRDBTenantDEKRewrapRequest) (*QRDBTenantDEKRewrapResponse, error)` | Re-seals a ciphertext under the current version without returning its plaintext |

The keyring does not know where ciphertexts are stored: rewrap everything
sealed under a version before retiring it.

```go
dek, err := client.Security().TenantDEK()
if err != nil {
    return err
}
status, err := dek.TenantDEKRotate(ctx, &quicbaas.QRDBTenantDEKRequest{})
```

## Errors

Package `sdk/go/errors` returns `*QBError` (`Code`, `Op`, `Message`, `Err`, `Context`). `Code(err)` returns the `ErrorCode`, and the `Is*` helpers test for one: `IsNotFound`, `IsAlreadyExists`, `IsConflict`, `IsInvalidInput`, `IsUnauthorized`, `IsForbidden`, `IsTimeout`, `IsCanceled`, `IsUnavailable`, `IsUnimplemented`, `IsSealed`, `IsRetryable`, `IsClientError`, `IsServerError`, `IsPasswordLoginUnsupported`, `IsWriterClassRefused`.

```go
import sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"

resp, err := client.KV().Get(ctx, req)
if err != nil {
    switch sdkerrors.Code(err) {
    case sdkerrors.CodeNotFound:
        // not found
    case sdkerrors.CodeTimeout:
        // timed out
    case sdkerrors.CodeUnavailable:
        // server unavailable
    }
}
```

The codes are `CodeUnknown`, `CodeInvalidInput`, `CodeNotFound`, `CodeAlreadyExists`, `CodeConflict`, `CodePreconditionFailed`, `CodeUnauthorized`, `CodeForbidden`, `CodeTimeout`, `CodeCanceled`, `CodeUnavailable`, `CodeRateLimited`, `CodeResourceExhausted`, `CodeConnection`, `CodeTransport`, `CodeConfiguration`, `CodeNotInitialized`, `CodeSealed`, `CodeInternal` and `CodeUnimplemented`.

## Mounting a host ServiceModule

A downstream host that embeds a QuicBaaS node (go-trusted-platform) mounts its
own capability plane on that node as a go-qrdb `ServiceModule`. One
registration is served over gRPC, unix, REST and MCP under the node's single
authorizer, alongside go-quicbaas's own module and go-xkms's.

The stack-owned types are re-exported here, so a module never imports
`go-qrdb`, `go-xkms` or `go-quicbaas/pkg`. Transport-specific **third-party**
types are not re-exported wholesale: `RegisterGRPC` still needs
`google.golang.org/grpc` for the module's generated `pb.Register<X>Server`,
`RegisterMCP` builds tools with `mcp-go`'s own types, and a test that
constructs a capture registrar supplies its own `chi.Router`.

| SDK symbol | Role |
|------------|------|
| `HostModule` | the interface a host implements (`Name`, `RegisterGRPC`, `RegisterHTTP`, `RegisterMCP`, `Start`, `Stop`) |
| `BaseHostModule` | embed for no-op defaults on every hook except `Name` |
| `ModuleHTTPRegistrar` | the permission-recording registrar `RegisterHTTP` receives |
| `NewModuleHTTPRegistrar` | build a capture registrar in module tests |
| `Permission`, `PermissionIdentityGated` | the `resource:action` token declared at each route |
| `ModuleGRPCRegistrar`, `ModuleMCPServer` | the hook argument types for `RegisterGRPC` / `RegisterMCP` |
| `ModuleMCPToolPermissions` | optional: declare each MCP tool's permission |
| `ModuleGRPCPublicMethods` | optional: gRPC/unix counterpart of `HandlePublic` |
| `ModuleAuthFallback`, `ModuleIdentity` | optional: authenticate the module's own session tokens |
| `ServiceModuleName`, `XKMSServiceModuleName` | the two reserved module names |
| `WithModule` | the `ServerOption` that mounts the module |

### Write the module

```go
type deviceModule struct {
    quicbaas.BaseHostModule
}

func (m *deviceModule) Name() string { return "trusted-platform" }

func (m *deviceModule) RegisterHTTP(r *quicbaas.ModuleHTTPRegistrar) {
    // Handle declares the route's permission at the registration site;
    // HandlePublic is reserved for genuine first-contact surfaces. A route
    // registered straight onto the embedded chi.Router bypasses permission
    // recording entirely and is rejected when the module is mounted, with
    // HostModuleUnregisteredRouteError.
    r.Handle(http.MethodGet, "/api/v1/devices", quicbaas.Permission("device:read"), m.listDevices)
    r.HandlePublic(http.MethodGet, "/api/v1/devices/health", m.health)
}

func (m *deviceModule) MCPToolPermissions() map[string]quicbaas.Permission {
    return map[string]quicbaas.Permission{"device_list": "device:read"}
}
```

### Mount it

```go
srv, err := quicbaas.NewServer(cfg, quicbaas.WithModule(&deviceModule{}))
if err != nil {
    return err
}
// BEFORE the Start check — see "Embedded server lifecycle" below.
defer srv.Shutdown(context.Background())

if err := srv.Start(); err != nil {
    return err
}
```

`WithModule` is repeatable — one call per module, mounted in declaration
order after `quicbaas` and `xkms`. This is the **only** supported shape: the
SDK exposes no qrdb server constructor, because building the node (audit sink,
shard router, REST/MCP resolvers, the xkms module, unified TLS) is
go-quicbaas's job as the composer. See
[../composition/architecture.md](../composition/architecture.md) §
*Host module seam* for the reasoning.

### Failure modes

All of these fail construction with a typed error rather than a panic:

| Condition | Error | Raised by |
|-----------|-------|-----------|
| `WithModule(nil)` | `*NilHostModuleError` | `NewServer` |
| `Name()` returns `""` | `*UnnamedHostModuleError` | `NewServer` |
| `Name()` is `quicbaas`, `xkms`, or an earlier host module | `*HostModuleNameConflictError` | `NewServer` |
| The module claims a REST route another mounted module already owns | `*HostModuleRouteConflictError` (names both owners and both spellings) | qrdb node construction |
| The module registers a route straight onto the registrar's embedded `chi.Router` | `*HostModuleUnregisteredRouteError` | qrdb node construction |
| The module claims a route under `/v1` or one of go-qrdb's top-level planes | `*HostModuleReservedRouteError` | qrdb node construction |
| The module's router cannot be enumerated to check for the above | `*HostModuleRouterInspectionError` (fails closed) | qrdb node construction |
| The module registers a pattern chi refuses (no leading `/`, bad regex, unsupported method), or adds router middleware | `*HostModuleInvalidRouteError` | qrdb node construction |

```go
var conflict *quicbaas.HostModuleNameConflictError
if errors.As(err, &conflict) {
    log.Fatalf("module %q is already registered by %s", conflict.Name, conflict.Owner)
}
```

Route comparison runs the patterns through a shadow `chi.Mux` — the same
matcher the live router uses — rather than comparing pattern text. chi matches
a path parameter by position, so `/devices/{id}` and `/devices/{deviceID}` are
one and the same route: registering the second silently replaces the first. A
regex constraint *is* part of the match, so `{id:[0-9]+}` and `{name}` coexist.
Routing the patterns through chi itself means the guard cannot drift from those
rules. (go-qrdb's own registry keys on raw pattern text and misses the renamed
parameter case.)

### No router middleware

A host module mounts **after** `quicbaas` and `xkms`, so the shared router
already holds routes by the time your `RegisterHTTP` runs — and chi refuses any
further router-level middleware at that point (*"all middlewares must be
defined before routes on a mux"*). Calling `r.Use(...)` fails the mount with
`*HostModuleInvalidRouteError`. Wrap your own handlers instead.

### What the guard does not cover

Two residuals belong to go-qrdb, which owns the live registrar:

- **go-qrdb's built-in routes** are not checked — see below.
- **`RegisterHTTP` must be repeatable.** Validating a module's REST surface
  means asking it for that surface, so the seam calls `RegisterHTTP` once
  against a throwaway router and go-qrdb calls it again against the live one.
  Write it as a pure declaration of your route table: a module that mutates
  state, counts calls, or refuses a second registration will not survive that,
  and a module that stashed the live `chi.Router` and added routes later from
  `Start` would not be described by what was validated. This is a requirement
  of mounting through `WithModule`, not of go-qrdb's `ServiceModule` interface;
  `quicbaas`'s module and `xkms`'s both satisfy it, pinned by a test.

### Namespace your routes

On a unified node **modules register before built-ins**, and a built-in whose
`(method, pattern)` a module already claimed yields to the module silently
(go-qrdb `pkg/api/rest` `routeIf`). A host module claiming `GET /kv` would
therefore take over a core endpoint, under *its* authorization contract, with
nothing reporting it.

The mount refuses a host route inside the node's own namespaces, with
`*HostModuleReservedRouteError`:

- **`/v1`** — reserved wholesale. It is the node's API-version namespace
  (`/v1/databases`, `/v1/collections`, `/v1/credentials`, `/v1/tenants`, ...),
  and reserving the whole segment covers every route go-qrdb adds there in
  future rather than a list that goes stale.
- go-qrdb's bare top-level planes: `/kv`, `/admin`, `/ts`, `/vector`, `/users`,
  `/roles`, `/tx`, `/batch`, `/index`, `/lock`, `/lease`, `/certs`,
  `/membership`, `/watch`, `/status`, `/sql`, `/snapshot`, `/permissions`,
  `/peers`, `/metrics`, `/health`, `/drain`, `/capabilities`.

This costs you nothing: `/api/v1/<your-module>/...` — the shape shown above —
never touches either, and the check applies to host modules only. What remains
uncovered is a plane go-qrdb adds under a *new* top-level segment later. **Put every route under a prefix of your own.**

### Transport gaps

`RegisterGRPC`, `RegisterHTTP` and `RegisterMCP` cover **gRPC, unix, REST and
MCP**. Two transports need more:

- **QUIC** — reached only through the module's `RegisterQUIC` hook, which
  `BaseHostModule` leaves a no-op. The QUIC server projects each unary method
  of the gRPC descriptors registered there onto its frames, so a module usually
  delegates to `RegisterGRPC`. Every projected method needs a
  `(qrdb.v1.permission)` option or QUIC server construction panics; methods the
  module lists as public are skipped unless they declare a permission, and
  streaming methods are not projected. quicbaas's own API module registers its
  `RegisterGRPC` services on `RegisterQUIC`.
- **The embedded (in-process) transport** — that surface is each capability
  owner's own SDK. A host calls its module's Go API directly in-process
  instead of routing through the node.

Both are upstream go-qrdb gaps. File them against go-qrdb rather than working
around them downstream.

## Engine profiles

An engine profile gives the orchestration engine one kind of work: its task
sources, validators, job runners, hooks, prompts, workflow definitions and
account providers. It is not the "SDLC profile" of `docs/sdlc`, which is one
project's artifact-chain setting. Implement `quicbaas.Profile` and compose it:

```go
srv, err := quicbaas.NewServer(cfg, quicbaas.WithProfile(opsProfile))
```

`WithProfile` is repeatable. Profiles register before the engine starts, start
after it and before interrupted jobs are recovered, and stop in reverse order.
What `Registrations` returns is added to process-wide registries once, so it
must read the profile's live state and hold none.

The server records a profile's name in the platform store before it starts it.
A server that finds a recorded profile it was not composed with refuses to
start with `*ProfileNotComposedError`: without that profile, a project it uses
would look free to delete. Turn a profile off with its `Enabled` method, and
keep it composed. A profile that is off registers and starts nothing, and its
`InUseChecker` and `Modules` are still served.

A server serves one project-in-use checker. The SDLC module brings one today,
so a server with a node refuses another profile's checker at start.

## Embedded server lifecycle

`Start()` does **not** unwind on failure. It returns at the first component
that fails, and every component started before it stays up: the embedded qrdb
node, an open audit log, the cache-cleanup goroutine, the lease reaper, the
scheduler poll loop.

**A non-nil error from `Start()` MUST be followed by `Shutdown()`.** The
daemon is unaffected — it logs and exits, and process teardown collects
everything — but a host program embedding the SDK has no such backstop and
leaks every one of those resources for the lifetime of its process.

`Shutdown()` is safe on a server that never started, on one that started
fully, and on one that stopped anywhere in between, and it is idempotent. So
the deferred call belongs immediately after `NewServer`, before the `Start`
error check — as in the *Mount it* example above.

## Admin-factor validation (go-qrdb re-export)

Every daemon in the stack parses the first-boot admin factors
(`auth.admin_factors`, `--admin-factor`) through go-qrdb's one parser. A
consumer validates the same setting at config load through the SDK, so its
vocabulary cannot drift from the daemons'. These names are aliases of the
go-qrdb SDK names (`sdk/go/types_admin_factor.go`):

| Name | Purpose |
|---|---|
| `ParseAdminFactors(values []string) (*AdminEnrollmentPlan, error)` | Case and whitespace are normalised, comma lists and repeated values mix, duplicates collapse, mTLS is enrolled first, and an empty list yields the mTLS baseline |
| `AdminEnrollmentPlan` | The ordered plan: `Factors()`, `Includes(f)` |
| `AdminFactor` | One factor name (`mtls`, `fido2`, `piv`) |
| `UnsupportedAdminFactorError` | Returned for a name this build cannot enroll; `Factor` holds the rejected name. Match with `errors.As` |

```go
_, err := quicbaas.ParseAdminFactors(cfg.Auth.AdminFactors)
var unsupported *quicbaas.UnsupportedAdminFactorError
if errors.As(err, &unsupported) {
    // unsupported.Factor is the name the operator wrote; the error text
    // lists the accepted names.
}
```

## Inference provider re-exports (`sdk/go/inference`)

`sdk/go/inference` serves an inference provider adapter that may import only
the quicbaas SDK.

| Package | Re-exports | Upstream |
|---|---|---|
| `sdk/go/inference` | Types: `APIInferenceBackend`, `Factory`, `Registry`, `Role`, `FinishReason`, `Capability`, `Model`, `Message`, `Tool`, `GenerateRequest`, `Usage`, `GenerateResponse`, `GenerateChunk`, `SecretRef`, `Config`, `ProviderNotRegisteredError`, `ProviderAlreadyRegisteredError`, `InvalidProviderConfigError` | go-quicbaas `pkg/inference` |
| `sdk/go/inference` | Constants and errors: `RoleSystem`, `RoleUser`, `RoleAssistant`, `RoleTool`, `FinishReasonStop`, `FinishReasonLength`, `FinishReasonToolUse`, `FinishReasonError`, `CapabilityTools`, `CapabilityVision`, `CapabilityThinking`, `CapabilityStreaming`, `ErrProviderNotRegistered`, `ErrProviderAlreadyRegistered`, `ErrInvalidProviderConfig`, `ErrNilFactory`, `ErrEmptyProvider` | go-quicbaas `pkg/inference` |
| `sdk/go/inference` | Functions and the registry: `NewRegistry`, `Register`, `MustRegister`, `Create`, `Providers`, `Default` | go-quicbaas `pkg/inference` |

`Register` adds an adapter to the same default registry as `pkg/inference`, and
`Create` builds a backend from it. The registry is a library seam only: no
server path looks a provider up in it, so a server that links an adapter does
not use it. quicbaas ships no provider adapter. See
[Inference Backends](../orchestration/engineering.md#inference-backends).

## Tenant context re-exports (`sdk/go/tenantctx`)

`sdk/go/tenantctx` serves a host that may import only the quicbaas SDK. It
adds no behavior, and its test asserts each alias is the upstream symbol.

| Package | Re-exports | Upstream |
|---|---|---|
| `sdk/go/tenantctx` | `WithTenant`, `FromContext`, `Target` | go-quicbaas `pkg/tenantctx` |

It binds and reads the tenant exactly as the server's own services do.
`FromContext` refuses a context with no tenant rather than reading it as the
system tenant. `Target` refuses a request naming any tenant other than the
caller's, the system tenant included. Both refusals carry `ErrForbidden`, so
every transport maps them to 403 / PermissionDenied.

### Which call sets the tenant the IAM and PEP layers read

`tenantctx.WithTenant(ctx, id)` is the one call a host makes before it calls
the IAM or policy (PEP) layer in process. It binds go-qrdb's central tenant
key, the same key `qrdbsdk.ContextWithTenant` writes, so:

- every `pkg/iam` tenant check (`iam.ResolveRequestTenant`, and each service
  that reads `pkg/tenantctx.FromContext`) reads `id` as the caller's tenant;
- a go-qrdb PEP check scoped by the context reads `id`; the host needs no
  separate `qrdbsdk.ContextWithTenant` call.

The binding names the caller's tenant; what that tenant may reach is each
service's own authorization rule, not the binding's. A system-tenant caller
keeps the broader reach a service grants it on purpose: for example, the
delegated-admin assignment calls for a caller (`pkg/iam/admin_assignment_scope.go`)
give a system-tenant caller the unscoped behaviour and confine any other
caller to assignments wholly in its own tenant. A host must not read a
binding as a promise that every service refuses every other tenant.

`transport.ContextWithTenant(ctx, id)` is the SDK's request metadata: the
tenant a call through an `sdk/go` transport names. It never writes go-qrdb's
key itself, so a named tenant cannot overwrite an authenticated one, and a
host calling the IAM or PEP layer directly binds with `tenantctx.WithTenant`.
How far it reaches depends on the transport:

- the embedded transport binds it as the server's tenant on every call, and
  refuses it when it names a tenant other than the caller's authenticated
  one;
- the gRPC transport sends it as `x-tenant-id` metadata on every call, but the
  server reads that metadata only on KV and secrets calls, where it refuses
  any tenant but the caller's own; the orchestrator, FIDO2 and
  federated-login calls also carry it in the request message;
- the REST transport sends it on KV and secrets calls (`X-Tenant-ID` header),
  on the orchestrator's backend and session listings (`tenant_id` query), and
  in the path of RBAC and FIDO2 calls;
- the MCP transport adds it as `tenant_id` to the scheduler, orchestrator,
  FIDO2, KV, secrets and agents tool calls whose arguments name no tenant.

No network transport scopes a PEP call with it. A PEP call over the network
names its tenant in the request. Over gRPC and Unix, each `CheckBatch` request
is decided in its `CheckRequest.TenantID` when that is set, else in its
`CheckRequest.Subject.TenantID`; the MCP transport does the same. The REST
calls, and QUIC, which speaks the REST dialect, read only the subject's. So
still set both `CheckRequest.TenantID` and `CheckRequest.Subject.TenantID`.

## Secret value re-exports (`sdk/go/secret`)

`sdk/go/secret` aliases go-qrdb's `sdk/go/secret`: the resolver, config
processor and error types, and the protected value a resolution produces.

| Name | Purpose |
|---|---|
| `SecretValue` | Resolved plaintext sealed in an enclave, with `Raw` (the reference), `Strategy` and `ExpiresAt`; call `Clear()` when done |
| `NewSecretValue(raw, value, strategy)` | Seals a copy of `value`; the caller's slice is left intact, and an empty value yields a value whose accessors report empty |
| `ResolvedStrategy` | How a value was produced: `StrategyLiteral`, `StrategyCredential`, `StrategyLocalKMS`, `StrategyRemoteKMS`, `StrategyAutoGen` |

## go-xkms re-exports (`sdk/go/xkms/...`)

`sdk/go/xkms` and its sub-packages give a consumer that must not import go-xkms
(go-trusted-platform's layer guard forbids it) the go-xkms surface it needs.
Every name is a type, constant or function **alias** of the go-xkms SDK name,
never a wrapper, so a value crosses the boundary without conversion and
`errors.Is` matches the upstream sentinels. Each package has a
`*_reexport_test.go` that asserts assignability in both directions.

| Package | Re-exports |
|---|---|
| `sdk/go/xkms` | The general go-xkms SDK surface (TPM, key attributes, sealing, PIV, peer attestation, DICE, TPM lifecycle and EK credential challenge, TPM policies and `TPMPolicyPlatform`, the built-in policy every scope has) |
| `sdk/go/xkms/acme` | ACME entities, client and server types, challenge verifiers, the TPM enrollment adapter (`ACMETPMModule`, `ACMEXKMSTPMAdapter`, `NewACMEXKMSTPMAdapter`), and the External Account Binding vocabulary: `EABPurposeAccountBinding`, `EABPurposeEndorse01`, `EABPurposeEnroll01`, `EABStatusActive`, `EABStatusUsed`, `EABStatusRevoked`, `EABStatusExpired`, `EABDeviceInfo` |
| `sdk/go/xkms/acme/http01` | The client-side ACME http-01 challenge responder: `Responder`, `ResponderConfig`, `NewResponder`, the typed errors `ResponderConfigError`, `ResponderBindError`, `ResponderShutdownError`, and the `Default*Timeout` constants. `NewResponder` binds before returning, so a held or privileged port surfaces as `ResponderBindError` at challenge setup |
| `sdk/go/xkms/ca` | TrustedCA types and certificate-profile selection: `ProfileName*` (including `ProfileNameIPsecVTEP` and `ProfileNameX509SVID`), `NewIPsecVTEPProfile`, `NewX509SVIDProfile`, `ProfileProvider`, `ProfileRegistry`, `NewDefaultProfileRegistry`, `NameConstraints`, `SubordinateCARequest`, `SubordinateIssuer`, `DefaultSubordinateLifetime`, `CallerSANProfile`, `LifetimeBoundedProfile`, `TemplateValidator`, `OIDIPsecIKE`, `AttestationEvidence`, `OIDAttestationEvidence`, `CreateAttestationEvidenceExtension`, `ParseAttestationEvidenceExtension`, `ErrCA*` |
| `sdk/go/xkms/evidence` | RFC 9334 evidence primitives: `ParseQuote`, `VerifyQuote`, `ComparePCRs`, AK/EK certificate checks, `ParseEventLog`, `VerifyEventLog`, `VerifyCertify*`, `VerifyIAK`, `VerifyIDevID`, and signed reference values (`VerifySignedCoRIM`, `CoRIMVerifyOptions`, `ReferenceManifest`, `ReferenceValue`, `ErrCoRIM*`). Appraisal is the Verifier's job, not this package's |
| `sdk/go/xkms/signserver` | The node-local, sign-only xkms server a remote-mode PKCS#11 module signs through (`Server`, `Config`, `Slot`, `New`), and KMS key-create with PKCS#11 identity: `ProvisionECKeyPair`, `KeyRequest`, `KeyPairRequest`, `ProvisionConfig`, `NewRemoteStorage` create a key with exactly the `CKA_LABEL` and `CKA_ID` the module exposes |
| `sdk/go/xkms/spiffe` | SPIFFE IDs: `ParseTrustDomain`, `ParseWorkloadID`, `WorkloadIDFromURL`, `BuildURI`, `ParseID`, `TenantFromURIs`, `ID`, `WorkloadID`, `TrustDomain` |
| `sdk/go/xkms/ssh/knownhosts` | The known_hosts store (`Store`, `NewBackendStore`, `Pin`, `PinFromPublicKey`, `ImportKnownHostsFile`) and the OpenSSH fingerprint validator: `ValidateFingerprint` accepts the `SHA256:<base64>` form `ssh-keygen -lf` prints and returns `*InvalidFingerprintError` otherwise |
| `sdk/go/xkms/trust/fetcher` | The SPKI-pinned CA-bundle fetcher's defaults: `DefaultBundlePath` (`/v1/ca/bootstrap`) and `DefaultTimeout`, so the server that serves the bundle and the client that fetches it name one endpoint |
| `sdk/go/xkms/{backend,certstore,fido2,luks,secure,ssh,storage,transport,trust}` | Keystore backends, certificate stores, FIDO2, LUKS, protected memory, SSH, storage, transport and trust bootstrap |

The aliased names behave exactly as go-xkms documents them:
[TPM 2.0](https://github.com/automate-the-things/go-xkms/blob/main/docs/tpm2/api.md),
[TPM Policies](https://github.com/automate-the-things/go-xkms/blob/main/docs/tpm-policies/api.md),
[Certificate Authority](https://github.com/automate-the-things/go-xkms/blob/main/docs/certificate-authority/api.md),
[ACME Issuance](https://github.com/automate-the-things/go-xkms/blob/main/docs/acme-issuance/api.md),
[Attestation Evidence](https://github.com/automate-the-things/go-xkms/blob/main/docs/attestation-evidence/api.md) and
[Trust Bootstrap](https://github.com/automate-the-things/go-xkms/blob/main/docs/trust-bootstrap/api.md).

### Obtaining the PKCS#11 provider module (`libxkms_pkcs11.so`)

The module the `signserver` keys are used through is not a go-xkms release asset: a go-xkms release carries the `xkmsd`, `xkmsctl` and `xkey` binaries and their checksums. Build the module from the go-xkms source at the tag you pin, with go-xkms's own target:

```bash
git clone --branch <go-xkms tag> https://github.com/automate-the-things/go-xkms go-xkms
make -C go-xkms build-pkcs11-module          # CGO_ENABLED=1, -buildmode=c-shared ./cmd/pkcs11-module
# or build-pkcs11-module-fips for libxkms_pkcs11_fips.so
```

Build it against glibc. A musl process cannot `dlopen` a Go c-shared object, so an IKE daemon on musl (strongSwan `charon` on Alpine) loads `p11-kit-client.so`, and a `p11-kit server` running on glibc hosts `libxkms_pkcs11.so`. `p11-kit server` initializes, finalizes and re-initializes the module, so the go-xkms tag you build must support re-initialization after `C_Finalize` and raw `CKM_ECDSA` signing.
