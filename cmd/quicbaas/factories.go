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

// Package main provides the QuicBaaS command-line interface.
package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"math"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	accountSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/auth"
	operationsSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/operations"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/page"
	projectSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/project"
	sshSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/ssh"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

// SDKClientFactory is a function type for creating SDK clients.
type SDKClientFactory func() (quicbaas.Client, error)

// sdkClientFactory creates SDK clients. Defaults to createSDKClient.
var sdkClientFactory SDKClientFactory = createSDKClient

// =============================================================================
// Factory Types and Variables
// These factory variables allow dependency injection for testing.
// =============================================================================

// GRPCClientFactory is a function type for creating gRPC clients.
type GRPCClientFactory func() (*grpc.Client, error)

// AuthClientFactory is a function type for creating auth clients.
// Returns the SDK auth.Client directly.
type AuthClientFactory func() (auth.Client, error)

// authClientFactory creates auth clients.
var authClientFactory AuthClientFactory = createSDKAuthClient

// createAuthClient is a convenience function that calls the authClientFactory.
func createAuthClient() (auth.Client, error) {
	return authClientFactory()
}

// CryptoClientFactory is a function type for creating crypto clients.
type CryptoClientFactory func() (CryptoClient, error)

// cryptoClientFactory creates crypto clients.
var cryptoClientFactory CryptoClientFactory = createCryptoClient

// KMSClientFactory is a function type for creating KMS clients.
type KMSClientFactory func() (KMSClient, error)

// kmsClientFactory creates KMS clients.
var kmsClientFactory KMSClientFactory = createKMSClient

// SecretsClientFactory is a function type for creating secrets clients.
type SecretsClientFactory func() (SecretsClient, error)

// secretsClientFactory creates secrets clients.
var secretsClientFactory SecretsClientFactory = createGRPCSecretsClient

// BackendClientFactory is a function type for creating backend clients.
type BackendClientFactory func() (BackendClient, error)

// backendClientFactory creates backend clients.
var backendClientFactory BackendClientFactory = createBackendClient

// SafetyClientFactory is a function type for creating safety clients.
type SafetyClientFactory func() (SafetyClient, error)

// safetyClientFactory creates safety clients.
var safetyClientFactory SafetyClientFactory = createSafetyClient

// BackupClientFactory is a function type for creating backup clients.
type BackupClientFactory func() (BackupClient, error)

// backupClientFactory creates backup clients.
var backupClientFactory BackupClientFactory = createBackupClient

// OrchestratorClientFactory is a function type for creating orchestrator clients.
type OrchestratorClientFactory func() (OrchestratorClient, error)

// orchestratorClientFactory creates orchestrator clients. Defaults to createOrchestratorSDKClient.
var orchestratorClientFactory OrchestratorClientFactory = createOrchestratorSDKClient

// OperationsClientFactory is a function type for creating cluster
// operations clients (data migration, node replacement, rolling
// upgrade). The returned client routes through the active SDK transport
// so the operations verbs work across rest / grpc / quic / mcp / unix /
// embedded rather than being pinned to a hardcoded gRPC connection.
type OperationsClientFactory func() (OperationsClient, error)

// operationsClientFactory creates cluster operations clients. Defaults to
// createSDKOperationsClient.
var operationsClientFactory OperationsClientFactory = createSDKOperationsClient

// ProjectClientFactory is a function type for creating project clients. The
// returned client routes through the active SDK transport so the project verbs
// behave identically to the REST API and the desktop GUI.
type ProjectClientFactory func() (projectSDK.Client, error)

// projectClientFactory creates project clients. Defaults to createSDKProjectClient.
var projectClientFactory ProjectClientFactory = createSDKProjectClient

// SSHClientFactory is a function type for creating SSH clients. The returned
// client routes through the active SDK transport, so `quicbaas ssh ...`
// behaves identically on rest / grpc / quic / mcp / unix / embedded.
type SSHClientFactory func() (sshSDK.Client, error)

// sshClientFactory creates SSH clients. Defaults to createSDKSSHClient.
var sshClientFactory SSHClientFactory = createSDKSSHClient

// AccountClientFactory is a function type for creating pooled provider
// account clients. The returned client routes through the active SDK
// transport, so `quicbaas account ...` behaves identically on rest /
// grpc / quic / mcp / unix / embedded.
type AccountClientFactory func() (accountSDK.Client, error)

// accountClientFactory creates account clients. Defaults to
// createSDKAccountClient.
var accountClientFactory AccountClientFactory = createSDKAccountClient

// =============================================================================
// Interface Definitions
// =============================================================================

// CryptoClient defines the interface for cryptographic operations.
type CryptoClient interface {
	KMSEncrypt(ctx context.Context, req *service.EncryptRequest) (*service.EncryptResponse, error)
	KMSDecrypt(ctx context.Context, req *service.DecryptRequest) (*service.DecryptResponse, error)
	KMSSign(ctx context.Context, req *service.SignRequest) (*service.SignResponse, error)
	KMSVerify(ctx context.Context, req *service.VerifyRequest) (*service.VerifyResponse, error)
	KMSHash(ctx context.Context, req *service.HashRequest) (*service.HashResponse, error)
	KMSGenerateHMAC(ctx context.Context, req *service.HMACRequest) (*service.HMACResponse, error)
	KMSVerifyHMAC(ctx context.Context, req *service.VerifyHMACRequest) (*service.VerifyHMACResponse, error)
	KMSRewrap(ctx context.Context, req *service.RewrapRequest) (*service.RewrapResponse, error)
	KMSGenerateDataKey(ctx context.Context, req *service.GenerateDataKeyRequest) (*service.GenerateDataKeyResponse, error)
	KMSGenerateRandom(ctx context.Context, req *service.GenerateRandomRequest) (*service.GenerateRandomResponse, error)
	Close() error
}

// KMSClient defines the interface for key management operations.
type KMSClient interface {
	KMSGenerateKey(ctx context.Context, req *service.GenerateKeyRequest) (*service.GenerateKeyResponse, error)
	KMSImportKey(ctx context.Context, req *service.ImportKeyRequest) (*service.ImportKeyResponse, error)
	KMSGetKey(ctx context.Context, req *service.GetKeyRequest) (*service.GetKeyResponse, error)
	KMSListKeys(ctx context.Context, req *service.ListKeysRequest) (*service.ListKeysResponse, error)
	KMSRotateKey(ctx context.Context, req *service.RotateKeyRequest) (*service.RotateKeyResponse, error)
	KMSDeleteKey(ctx context.Context, req *service.DeleteKeyRequest) (*service.DeleteKeyResponse, error)
	KMSEncrypt(ctx context.Context, req *service.EncryptRequest) (*service.EncryptResponse, error)
	KMSDecrypt(ctx context.Context, req *service.DecryptRequest) (*service.DecryptResponse, error)
	KMSUpdateKeyStatus(ctx context.Context, req *service.UpdateKeyStatusRequest) (*service.UpdateKeyStatusResponse, error)
	KMSListKeyVersions(ctx context.Context, req *service.ListKeyVersionsRequest) (*service.ListKeyVersionsResponse, error)
	KMSExportKey(ctx context.Context, req *service.ExportKeyRequest) (*service.ExportKeyResponse, error)
	KMSUnwrapKey(ctx context.Context, req *service.UnwrapKeyRequest) (*service.UnwrapKeyResponse, error)
	KMSSetKeySafety(ctx context.Context, req *service.SetKeySafetyRequest) (*service.SetKeySafetyResponse, error)
	KMSClearKeySafety(ctx context.Context, req *service.ClearKeySafetyRequest) (*service.ClearKeySafetyResponse, error)
	Close() error
}

// SecretsClient defines the interface for secrets operations.
type SecretsClient interface {
	StoreSecret(ctx context.Context, req *service.StoreSecretRequest) (*service.StoreSecretResponse, error)
	GetSecret(ctx context.Context, req *service.GetSecretRequest) (*service.GetSecretResponse, error)
	ListSecrets(ctx context.Context, req *service.ListSecretsRequest) (*service.ListSecretsResponse, error)
	DeleteSecret(ctx context.Context, req *service.DeleteSecretRequest) (*service.DeleteSecretResponse, error)
	ListSecretVersions(ctx context.Context, req *service.ListSecretVersionsRequest) (*service.ListSecretVersionsResponse, error)
	RollbackSecret(ctx context.Context, req *service.RollbackSecretRequest) (*service.RollbackSecretResponse, error)
	RotateSecret(ctx context.Context, req *service.RotateSecretRequest) (*service.RotateSecretResponse, error)
	UpdateSecretStatus(ctx context.Context, req *service.UpdateSecretStatusRequest) (*service.UpdateSecretStatusResponse, error)
	GetSecretsByPrefix(ctx context.Context, req *service.GetSecretsByPrefixRequest) (*service.GetSecretsByPrefixResponse, error)
	WatchSecretsByPrefix(ctx context.Context, req *service.WatchSecretsRequest) (<-chan *service.SecretChange, error)
	Close() error
}

// BackendClient defines the interface for KMS backend operations.
type BackendClient interface {
	KMSBackendStatus(ctx context.Context) (*service.BackendStatusResponse, error)
	KMSBackendTest(ctx context.Context) (*service.BackendTestResponse, error)
	Close() error
}

// SafetyClient defines the interface for KMS safety operations.
type SafetyClient interface {
	KMSSafetyCheck(ctx context.Context, req *service.SafetyCheckRequest) (*service.SafetyCheckResponse, error)
	KMSSafetyReport(ctx context.Context, req *service.SafetyReportRequest) (*service.SafetyReportResponse, error)
	Close() error
}

// BackupClient defines the interface for backup operations.
type BackupClient interface {
	CreateBackup(ctx context.Context, req *BackupCreateRequest) (*cli.BackupCreateResponse, error)
	ListBackups(ctx context.Context, req *BackupListRequest) (*cli.BackupListResponse, error)
	RestoreBackup(ctx context.Context, req *BackupRestoreRequest) (*cli.BackupRestoreResponse, error)
	DeleteBackup(ctx context.Context, req *BackupDeleteRequest) (*cli.BackupDeleteResponse, error)
	VerifyBackup(ctx context.Context, req *BackupVerifyRequest) (*cli.BackupVerifyResponse, error)
	Close() error
}

// OrchestratorClient defines the interface for orchestrator operations.
type OrchestratorClient interface {
	Health(ctx context.Context) (*orchestratorSDK.HealthCheckReport, error)
	ListBackends(ctx context.Context, params ...page.Params) (*orchestratorSDK.ListBackendsResponse, error)
	ListBackendModels(ctx context.Context, req *orchestratorSDK.ListBackendModelsRequest) (*orchestratorSDK.ListBackendModelsResponse, error)
	SpawnSession(ctx context.Context, req *orchestratorSDK.SpawnSessionRequest) (*orchestratorSDK.SpawnSessionResponse, error)
	PromptSession(ctx context.Context, req *orchestratorSDK.PromptSessionRequest) (*orchestratorSDK.PromptSessionResponse, error)
	SessionStatus(ctx context.Context, req *orchestratorSDK.SessionStatusRequest) (*orchestratorSDK.SessionStatusResponse, error)
	CloseSession(ctx context.Context, req *orchestratorSDK.CloseSessionRequest) (*orchestratorSDK.CloseSessionResponse, error)
	RotateSessionAccount(ctx context.Context, req *orchestratorSDK.RotateSessionAccountRequest) (*orchestratorSDK.RotateSessionAccountResponse, error)
	ListSessions(ctx context.Context, req *orchestratorSDK.ListSessionsRequest) (*orchestratorSDK.ListSessionsResponse, error)
	CreateTask(ctx context.Context, req *orchestratorSDK.CreateTaskRequest) (*orchestratorSDK.Task, error)
	GetTask(ctx context.Context, req *orchestratorSDK.GetTaskRequest) (*orchestratorSDK.Task, error)
	ListTasks(ctx context.Context, req *orchestratorSDK.ListTasksRequest) (*orchestratorSDK.ListTasksResponse, error)
	ClaimTask(ctx context.Context, req *orchestratorSDK.ClaimTaskRequest) (*orchestratorSDK.ClaimTaskResponse, error)
	CompleteTask(ctx context.Context, req *orchestratorSDK.CompleteTaskRequest) (*orchestratorSDK.CompleteTaskResponse, error)
	BlockTask(ctx context.Context, req *orchestratorSDK.BlockTaskRequest) (*orchestratorSDK.BlockTaskResponse, error)
	ReadmitTask(ctx context.Context, req *orchestratorSDK.ReadmitTaskRequest) (*orchestratorSDK.ReadmitTaskResponse, error)
	DeleteTask(ctx context.Context, req *orchestratorSDK.DeleteTaskRequest) (*orchestratorSDK.DeleteTaskResponse, error)
	RegisterFleetNode(ctx context.Context, req *orchestratorSDK.RegisterFleetNodeRequest) (*orchestratorSDK.RegisterFleetNodeResponse, error)
	GetFleetNode(ctx context.Context, req *orchestratorSDK.GetFleetNodeRequest) (*orchestratorSDK.FleetNode, error)
	ListFleetNodes(ctx context.Context, req *orchestratorSDK.ListFleetNodesRequest) (*orchestratorSDK.ListFleetNodesResponse, error)
	RemoveFleetNode(ctx context.Context, req *orchestratorSDK.RemoveFleetNodeRequest) (*orchestratorSDK.RemoveFleetNodeResponse, error)
	FleetNodeHeartbeat(ctx context.Context, req *orchestratorSDK.FleetNodeHeartbeatRequest) (*orchestratorSDK.FleetNodeHeartbeatResponse, error)
	DecomposeTask(ctx context.Context, req *orchestratorSDK.DecomposeTaskRequest) (*orchestratorSDK.DecomposeTaskResponse, error)
	CreateWorkflow(ctx context.Context, req *orchestratorSDK.CreateWorkflowRequest) (*orchestratorSDK.WorkflowDefinition, error)
	UpdateWorkflow(ctx context.Context, req *orchestratorSDK.UpdateWorkflowRequest) (*orchestratorSDK.WorkflowDefinition, error)
	GetWorkflow(ctx context.Context, req *orchestratorSDK.GetWorkflowRequest) (*orchestratorSDK.WorkflowDefinition, error)
	StartJob(ctx context.Context, req *orchestratorSDK.StartJobRequest) (*orchestratorSDK.StartJobResponse, error)
	GetJobStatus(ctx context.Context, req *orchestratorSDK.GetJobStatusRequest) (*orchestratorSDK.JobStatus, error)
	ListJobs(ctx context.Context, req *orchestratorSDK.ListJobsRequest) (*orchestratorSDK.ListJobsResponse, error)
	CancelJob(ctx context.Context, req *orchestratorSDK.CancelJobRequest) (*orchestratorSDK.CancelJobResponse, error)
	SubscribeJobEvents(ctx context.Context, req *orchestratorSDK.SubscribeJobEventsRequest) (<-chan *orchestratorSDK.JobEvent, error)
	GetSessionHistory(ctx context.Context, req *orchestratorSDK.GetSessionHistoryRequest) (*orchestratorSDK.GetSessionHistoryResponse, error)
	GetTenantSpendPolicy(ctx context.Context, req *orchestratorSDK.GetTenantSpendPolicyRequest) (*orchestratorSDK.TenantSpendPolicy, error)
	SetTenantSpendPolicy(ctx context.Context, req *orchestratorSDK.SetTenantSpendPolicyRequest) (*orchestratorSDK.TenantSpendPolicy, error)
	SubscribeSessionEvents(ctx context.Context, req *orchestratorSDK.SubscribeSessionEventsRequest) (<-chan *orchestratorSDK.SessionEventEnvelope, error)
	Inference(ctx context.Context, req *orchestratorSDK.InferenceRequest) (*orchestratorSDK.InferenceResponse, error)
	InferenceStream(ctx context.Context, req *orchestratorSDK.InferenceRequest) (<-chan *orchestratorSDK.InferenceChunk, error)
	GetCostSettings(ctx context.Context, req *orchestratorSDK.GetCostSettingsRequest) (*orchestratorSDK.CostSettings, error)
	SetCostSettings(ctx context.Context, req *orchestratorSDK.SetCostSettingsRequest) (*orchestratorSDK.CostSettings, error)
	GetSpendReport(ctx context.Context, req *orchestratorSDK.GetSpendReportRequest) (*orchestratorSDK.GetSpendReportResponse, error)
	Close() error
}

// OperationsClient defines the cluster operations surface used by the
// `node` and `upgrade` CLI verb trees. It delegates to the
// SDK Operations() client, which routes every call through the active
// transport (rest / grpc / quic / mcp / unix / embedded).
type OperationsClient interface {
	MigrateData(ctx context.Context, req *operationsSDK.MigrateDataRequest) (*operationsSDK.MigrateDataResponse, error)
	GetMigrationProgress(ctx context.Context, req *operationsSDK.GetMigrationProgressRequest) (*operationsSDK.GetMigrationProgressResponse, error)
	ReplaceNode(ctx context.Context, req *operationsSDK.ReplaceNodeRequest) (*operationsSDK.ReplaceNodeResponse, error)
	UpgradeNode(ctx context.Context, req *operationsSDK.UpgradeNodeRequest) (*operationsSDK.UpgradeNodeResponse, error)
	GetUpgradeStatus(ctx context.Context, req *operationsSDK.GetUpgradeStatusRequest) (*operationsSDK.GetUpgradeStatusResponse, error)
}

// =============================================================================
// Backup Request Types
// =============================================================================

// BackupCreateRequest represents a request to create a backup.
type BackupCreateRequest struct {
	Name          string
	BackupType    string
	Compression   string
	Encryption    string
	StoragePath   string
	StorageType   string
	StorageConfig map[string]interface{}
	Tags          map[string]string
}

// BackupListRequest represents a request to list backups.
type BackupListRequest struct {
	Limit         int
	Offset        int
	StoragePath   string
	StorageType   string
	StorageConfig map[string]interface{}
}

// BackupRestoreRequest represents a request to restore a backup.
type BackupRestoreRequest struct {
	BackupID       string
	VerifyChecksum bool
	VerifyFirst    bool
	SkipExisting   bool
	PointInTime    time.Time
	StoragePath    string
	StorageType    string
	StorageConfig  map[string]interface{}
	EncryptionKey  string
}

// BackupDeleteRequest represents a request to delete a backup.
type BackupDeleteRequest struct {
	BackupID    string
	StoragePath string
	Force       bool
}

// BackupVerifyRequest represents a request to verify a backup.
type BackupVerifyRequest struct {
	BackupID      string
	StoragePath   string
	StorageType   string
	EncryptionKey string
}

// =============================================================================
// Factory Creation Functions
// =============================================================================

// createGRPCClient creates a new gRPC client with default settings.
// TLS configuration is always included since gRPC requires TLS for all connections.
// When TLS certificate files are provided via CLI flags, mTLS is configured.
// Otherwise, a default TLS configuration is used. It sends the stored
// session's platform bearer on every call (see grpcClientOptions).
//
// extra options are applied after the shared ones.
func createGRPCClient(extra ...grpc.ClientOption) (*grpc.Client, error) {
	return grpc.NewClient(address, append(grpcClientOptions(), extra...)...)
}

// grpcClientOptions returns the options every CLI gRPC client is built with:
// the global timeout, the TLS option, and, when the user has a stored session,
// its platform bearer as "authorization" metadata so calls pass the server's
// default-deny authentication gate. With no session it adds no bearer and the
// server's error tells the user to log in. A non-empty --tenant travels as
// "x-tenant-id" metadata (namedTenantID).
func grpcClientOptions() []grpc.ClientOption {
	opts := []grpc.ClientOption{grpc.WithTimeout(globalTimeout)}
	opts = append(opts, grpcTLSOption()...)
	if token := loadStoredAuthToken(); token != "" {
		opts = append(opts, grpc.WithMetadata("authorization", "Bearer "+token))
	}
	// --tenant names the tenant the call acts for; the server accepts only
	// the caller's own tenant and refuses any other.
	if tenantID := namedTenantID(); tenantID != "" {
		opts = append(opts, grpc.WithMetadata("x-tenant-id", tenantID))
	}
	return opts
}

// namedTenantID returns the tenant the CLI names on the wire (x-tenant-id
// metadata, the SDK's WithTenant, the MCP tenant_id argument): --tenant when
// the user set it. --tenant left at its system default names no tenant, so a
// tenant user's call runs in the caller's own tenant instead of naming the
// system tenant, which the server refuses. An explicit --tenant system is
// still named.
func namedTenantID() string {
	if globalTenantID == qrdbsdk.SystemTenantID {
		if flag := rootCmd.PersistentFlags().Lookup("tenant"); flag == nil || !flag.Changed {
			return ""
		}
	}
	return globalTenantID
}

// grpcTLSOption returns the appropriate TLS client option based on global TLS flags.
// When TLS certificate and key files are provided, full mTLS is configured.
// When only a CA certificate is provided, server-only TLS verification is configured.
// QuicBaaS bans insecure TLS — there is no skip-verify fallback.
// Otherwise, a default TLS configuration with TLS 1.3 minimum is used.
func grpcTLSOption() []grpc.ClientOption {
	if tlsCert != "" && tlsKey != "" {
		return []grpc.ClientOption{grpc.WithTLS(tlsCert, tlsKey, tlsCA)}
	}
	if tlsCA != "" {
		opt, err := grpcCAOnlyTLSOption(tlsCA)
		if err != nil {
			log.Warnf("grpc.tls: %v — falling back to system roots", err)
			return []grpc.ClientOption{grpc.WithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS13})}
		}
		return []grpc.ClientOption{opt}
	}
	return []grpc.ClientOption{grpc.WithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS13})}
}

// createSDKAuthClient creates an SDK client for auth operations.
func createSDKAuthClient() (auth.Client, error) {
	sdk, err := sdkClientFactory()
	if err != nil {
		return nil, err
	}
	return sdk.Security().Auth(), nil
}

// createSDKProjectClient creates an SDK client for project operations.
func createSDKProjectClient() (projectSDK.Client, error) {
	sdk, err := sdkClientFactory()
	if err != nil {
		return nil, err
	}
	return sdk.Project(), nil
}

// createSDKAccountClient creates an SDK client for pooled provider account
// operations.
func createSDKAccountClient() (accountSDK.Client, error) {
	sdk, err := sdkClientFactory()
	if err != nil {
		return nil, err
	}
	return sdk.Account(), nil
}

// createCryptoClient creates a client for cryptographic operations based on transport.
func createCryptoClient() (CryptoClient, error) {
	switch transport {
	case "grpc", "":
		return createGRPCClient()
	case "mcp":
		return createMCPCryptoClient()
	default:
		return createSDKCryptoClient()
	}
}

// createKMSClient creates a client for KMS operations based on transport.
func createKMSClient() (KMSClient, error) {
	switch transport {
	case "grpc", "":
		return createGRPCClient()
	case "mcp":
		return createMCPKMSClient()
	default:
		return createSDKKMSClient()
	}
}

// createGRPCSecretsClient creates a gRPC client for secrets operations.
func createGRPCSecretsClient() (SecretsClient, error) {
	return createGRPCClient()
}

// createBackendClient creates a client for backend operations based on transport.
func createBackendClient() (BackendClient, error) {
	switch transport {
	case "grpc", "":
		return createGRPCClient()
	case "mcp":
		return createMCPBackendClient()
	default:
		return createSDKBackendClient()
	}
}

// createSafetyClient creates a client for safety operations based on transport.
func createSafetyClient() (SafetyClient, error) {
	switch transport {
	case "grpc", "":
		return createGRPCClient()
	case "mcp":
		return createMCPSafetyClient()
	default:
		return createSDKSafetyClient()
	}
}

// createBackupClient creates a client for backup operations based on transport.
func createBackupClient() (BackupClient, error) {
	switch transport {
	case "grpc", "":
		return createGRPCBackupClient()
	case "mcp":
		return createMCPBackupClient()
	default:
		return createSDKBackupClient()
	}
}

// createGRPCBackupClient creates a gRPC-backed backup client. Its calls are
// never repeated: the client's retry also repeats INTERNAL and
// DEADLINE_EXCEEDED, so a slow create or restore would run more than once.
func createGRPCBackupClient() (BackupClient, error) {
	client, err := createGRPCClient(grpc.WithRetry(0, time.Second))
	if err != nil {
		return nil, err
	}
	return NewGRPCBackupClientWrapper(client), nil
}

// =============================================================================
// GRPCBackupClientWrapper
// =============================================================================

// GRPCBackupClientWrapper wraps a BackupClient adapter to implement the BackupClient interface.
type GRPCBackupClientWrapper struct {
	adapter BackupClient
}

// NewGRPCBackupClientWrapper creates a new GRPCBackupClientWrapper.
func NewGRPCBackupClientWrapper(client *grpc.Client) *GRPCBackupClientWrapper {
	return &GRPCBackupClientWrapper{adapter: &grpcBackupAdapter{client: client}}
}

// CreateBackup delegates to the adapter.
func (w *GRPCBackupClientWrapper) CreateBackup(ctx context.Context, req *BackupCreateRequest) (*cli.BackupCreateResponse, error) {
	return w.adapter.CreateBackup(ctx, req)
}

// ListBackups delegates to the adapter.
func (w *GRPCBackupClientWrapper) ListBackups(ctx context.Context, req *BackupListRequest) (*cli.BackupListResponse, error) {
	return w.adapter.ListBackups(ctx, req)
}

// RestoreBackup delegates to the adapter.
func (w *GRPCBackupClientWrapper) RestoreBackup(ctx context.Context, req *BackupRestoreRequest) (*cli.BackupRestoreResponse, error) {
	return w.adapter.RestoreBackup(ctx, req)
}

// DeleteBackup delegates to the adapter.
func (w *GRPCBackupClientWrapper) DeleteBackup(ctx context.Context, req *BackupDeleteRequest) (*cli.BackupDeleteResponse, error) {
	return w.adapter.DeleteBackup(ctx, req)
}

// VerifyBackup delegates to the adapter.
func (w *GRPCBackupClientWrapper) VerifyBackup(ctx context.Context, req *BackupVerifyRequest) (*cli.BackupVerifyResponse, error) {
	return w.adapter.VerifyBackup(ctx, req)
}

// Close delegates to the adapter.
func (w *GRPCBackupClientWrapper) Close() error {
	return w.adapter.Close()
}

// grpcBackupAdapter adapts the gRPC client to the BackupClient interface.
// Every method sends one request to the node and reports what the node
// answered; nothing is filled in from the request.
type grpcBackupAdapter struct {
	client *grpc.Client
}

// restoreSkipExistingRefusal and restorePointInTimeRefusal say why a restore
// option is refused: the node's restore carries out neither.
const (
	restoreSkipExistingRefusal = "--skip-existing is not supported: the node overwrites existing keys and cannot skip them; nothing was restored"
	restorePointInTimeRefusal  = "--point-in-time is not supported: the node restores the whole backup; nothing was restored"
)

// grpcBackupNoAnswer is the error for a call that returned neither an answer
// nor an error: the command cannot tell what the node did.
func grpcBackupNoAnswer(op string) error {
	return &BackupCLIError{Op: op, Message: "the node returned no answer"}
}

// grpcBackupStorageRefusal refuses a storage setting: no backup message has
// a field for one, so the node would use its own store.
func grpcBackupStorageRefusal(op, path, storageType string, config map[string]interface{}) error {
	if path == "" && storageType == "" && len(config) == 0 {
		return nil
	}
	return &BackupCLIError{Op: op, Message: "a storage setting is not supported: " + backupStorageRefusal}
}

// grpcBackupTypeName names a wire backup type; an unset type has no name.
func grpcBackupTypeName(t pb.BackupType) string {
	switch t {
	case pb.BackupType_BACKUP_TYPE_FULL:
		return "full"
	case pb.BackupType_BACKUP_TYPE_INCREMENTAL:
		return "incremental"
	case pb.BackupType_BACKUP_TYPE_SNAPSHOT:
		return "snapshot"
	default:
		return ""
	}
}

// grpcBackupCompressionName names a wire compression; an unset value has no
// name, so it is never shown as "none".
func grpcBackupCompressionName(c pb.CompressionType) string {
	switch c {
	case pb.CompressionType_COMPRESSION_TYPE_NONE:
		return "none"
	case pb.CompressionType_COMPRESSION_TYPE_GZIP:
		return "gzip"
	case pb.CompressionType_COMPRESSION_TYPE_SNAPPY:
		return "snappy"
	case pb.CompressionType_COMPRESSION_TYPE_LZ4:
		return "lz4"
	default:
		return ""
	}
}

// grpcBackupEncryptionName names a wire encryption; an unset value has no
// name, so it is never shown as "none".
func grpcBackupEncryptionName(e pb.EncryptionType) string {
	switch e {
	case pb.EncryptionType_ENCRYPTION_TYPE_NONE:
		return "none"
	case pb.EncryptionType_ENCRYPTION_TYPE_AES256:
		return "aes256"
	default:
		return ""
	}
}

// grpcBackupTime reads a wire timestamp in Unix nanoseconds; zero is unset.
func grpcBackupTime(nanos int64) time.Time {
	if nanos == 0 {
		return time.Time{}
	}
	return time.Unix(0, nanos)
}

// grpcBackupDuration reads a wire duration. The duration field of
// CreateBackupResponse and of RestoreBackupResponse in
// api/proto/quicbaas.proto is in nanoseconds.
func grpcBackupDuration(nanos int64) time.Duration {
	return time.Duration(nanos)
}

// CreateBackup asks the node to create a backup. The answer carries the
// node's id, size, duration and time; the create response has no
// compression or encryption, so both stay empty. A setting the request has
// no field for, or the node does not read, is refused before any call.
func (a *grpcBackupAdapter) CreateBackup(ctx context.Context, req *BackupCreateRequest) (*cli.BackupCreateResponse, error) {
	backupType := pb.BackupType_BACKUP_TYPE_FULL
	if req.BackupType == "incremental" {
		backupType = pb.BackupType_BACKUP_TYPE_INCREMENTAL
	}
	if req.Compression != "" {
		return nil, &BackupCLIError{Op: "create", Message: createCompressionRefusal}
	}
	if req.Encryption != "" {
		return nil, &BackupCLIError{Op: "create", Message: createEncryptionRefusal}
	}
	if err := grpcBackupStorageRefusal("create", req.StoragePath, req.StorageType, req.StorageConfig); err != nil {
		return nil, err
	}
	resp, err := a.client.CreateBackup(ctx, &pb.CreateBackupRequest{
		BackupType: backupType,
		Tags:       req.Tags,
	})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, grpcBackupNoAnswer("create")
	}
	return &cli.BackupCreateResponse{
		BackupID:  resp.GetBackupId(),
		Size:      resp.GetSize(),
		Duration:  grpcBackupDuration(resp.GetDuration()),
		Timestamp: grpcBackupTime(resp.GetTimestamp()),
		Success:   true,
	}, nil
}

// ListBackups asks the node for its backups, up to the request's limit.
func (a *grpcBackupAdapter) ListBackups(ctx context.Context, req *BackupListRequest) (*cli.BackupListResponse, error) {
	if req.Limit < 0 || req.Limit > math.MaxInt32 {
		return nil, &BackupCLIError{Op: "list", Message: fmt.Sprintf("limit out of range: %d", req.Limit)}
	}
	resp, err := a.client.ListBackups(ctx, &pb.ListBackupsRequest{Limit: int32(req.Limit)})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, grpcBackupNoAnswer("list")
	}
	backups := make([]cli.BackupInfo, 0, len(resp.GetBackups()))
	for _, b := range resp.GetBackups() {
		if b == nil {
			continue
		}
		backups = append(backups, cli.BackupInfo{
			ID:          b.GetBackupId(),
			Type:        grpcBackupTypeName(b.GetBackupType()),
			Size:        b.GetSize(),
			Compression: grpcBackupCompressionName(b.GetCompression()),
			Encryption:  grpcBackupEncryptionName(b.GetEncryption()),
			NumShards:   int(b.GetNumShards()),
			Timestamp:   grpcBackupTime(b.GetTimestamp()),
		})
	}
	return &cli.BackupListResponse{
		Backups:     backups,
		TotalCount:  len(backups),
		StoragePath: req.StoragePath,
	}, nil
}

// RestoreBackup asks the node to restore a backup. The node overwrites
// existing keys and restores the whole backup, so a request to skip existing
// keys or to restore to a point in time is refused before any call.
func (a *grpcBackupAdapter) RestoreBackup(ctx context.Context, req *BackupRestoreRequest) (*cli.BackupRestoreResponse, error) {
	if req.SkipExisting {
		return nil, &BackupCLIError{Op: "restore", Message: restoreSkipExistingRefusal}
	}
	if !req.PointInTime.IsZero() {
		return nil, &BackupCLIError{Op: "restore", Message: restorePointInTimeRefusal}
	}
	if req.EncryptionKey != "" {
		return nil, &BackupCLIError{Op: "restore", Message: restoreEncryptKeyRefusal}
	}
	if err := grpcBackupStorageRefusal("restore", req.StoragePath, req.StorageType, req.StorageConfig); err != nil {
		return nil, err
	}
	resp, err := a.client.RestoreBackup(ctx, &pb.RestoreBackupRequest{
		BackupId:       req.BackupID,
		VerifyChecksum: req.VerifyChecksum,
	})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, grpcBackupNoAnswer("restore")
	}
	backupID := resp.GetBackupId()
	if backupID == "" {
		backupID = req.BackupID
	}
	return &cli.BackupRestoreResponse{
		BackupID:     backupID,
		KeysRestored: resp.GetKeysRestored(),
		Duration:     grpcBackupDuration(resp.GetDuration()),
		Timestamp:    grpcBackupTime(resp.GetTimestamp()),
		Success:      true,
	}, nil
}

// DeleteBackup asks the node to delete a backup; Deleted is the node's answer.
func (a *grpcBackupAdapter) DeleteBackup(ctx context.Context, req *BackupDeleteRequest) (*cli.BackupDeleteResponse, error) {
	resp, err := a.client.DeleteBackup(ctx, &pb.DeleteBackupRequest{BackupId: req.BackupID})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, grpcBackupNoAnswer("delete")
	}
	return &cli.BackupDeleteResponse{
		BackupID:  req.BackupID,
		Deleted:   resp.GetSuccess(),
		Timestamp: time.Now(),
	}, nil
}

// VerifyBackup asks the node to verify a backup. The node's message is an
// issue only when the node found the backup invalid.
func (a *grpcBackupAdapter) VerifyBackup(ctx context.Context, req *BackupVerifyRequest) (*cli.BackupVerifyResponse, error) {
	resp, err := a.client.VerifyBackup(ctx, &pb.VerifyBackupRequest{BackupId: req.BackupID})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, grpcBackupNoAnswer("verify")
	}
	var issues []string
	if !resp.GetValid() && resp.GetMessage() != "" {
		issues = []string{resp.GetMessage()}
	}
	return &cli.BackupVerifyResponse{
		BackupID:      req.BackupID,
		Valid:         resp.GetValid(),
		ChecksumValid: resp.GetChecksumValid(),
		Issues:        issues,
		Timestamp:     time.Now(),
	}, nil
}

// Close closes the underlying gRPC client.
func (a *grpcBackupAdapter) Close() error {
	return a.client.Close()
}

// =============================================================================
// Factory Reset
// =============================================================================

// resetFactories restores all factory variables to their default implementations.
func resetFactories() {
	sdkClientFactory = createSDKClient
	cryptoClientFactory = createCryptoClient
	kmsClientFactory = createKMSClient
	secretsClientFactory = createGRPCSecretsClient
	timeSeriesClientFactory = createTimeSeriesClient
	authClientFactory = createSDKAuthClient
	backendClientFactory = createBackendClient
	safetyClientFactory = createSafetyClient
	backupClientFactory = createBackupClient
	orchestratorClientFactory = createOrchestratorSDKClient
	projectClientFactory = createSDKProjectClient
	accountClientFactory = createSDKAccountClient
	registryClientFactory = createSDKRegistryClient
	attestationClientFactory = createSDKAttestationClient
	mcpCallerFactory = createSDKMCPCaller
	dynamicSecretsClientFactory = createSDKDynamicSecretsClient
	trustClientFactory = createSDKTrustClient
	acmeServerClientFactory = createSDKACMEServerClient
	acmeProtocolClientFactory = createSDKACMEProtocolClient
}
