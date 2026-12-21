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

package embedded

import (
	"context"
	"sync/atomic"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/capabilities"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	sdkcapabilities "github.com/jeremyhahn/go-quicbaas/sdk/go/client/capabilities"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// handlerFunc is the function signature for unary request handlers.
type handlerFunc func(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error)

// streamHandlerFunc is the function signature for streaming request handlers.
type streamHandlerFunc func(ctx context.Context, svc service.QuicBaaS, req interface{}, s *stream) error

// Transport implements the transport.Transport interface for embedded in-process access.
type Transport struct {
	service service.QuicBaaS
	closed  atomic.Bool
	// defaultTenant is the tenant an in-process call binds when its context
	// names none (the client's WithTenant). Empty keeps the system tenant.
	defaultTenant string
}

// Option configures a Transport built by New.
type Option func(*Transport)

// WithDefaultTenant makes every in-process call whose context names no
// tenant (neither a bound tenantctx tenant nor transport.ContextWithTenant)
// run as tenantID instead of the system tenant. A tenant the call names
// itself still wins.
func WithDefaultTenant(tenantID string) Option {
	return func(t *Transport) {
		t.defaultTenant = tenantID
	}
}

// callTenant resolves the tenant an embedded call acts for from its four
// tenant carriers: the go-qrdb identity, the go-quicbaas subject, the go-qrdb
// tenant binding and the SDK's tenant metadata (transport.ContextWithTenant).
// An identity that carries no tenant is refused, and so is an authenticated
// subject that carries none unless the call itself binds or names a tenant: neither the
// transport's default tenant nor the platform delegation inProcessTenant
// grants an unbound context stands in for it, and it is never run as the
// system tenant. Any pair of carriers that name different tenants is refused
// too (go-quicbaas#3107): the call is never bound to whichever carrier happens
// to be read first. An identity-only or subject-only call acts for that
// carrier's tenant; a call with no carrier at all falls back to the
// transport's default tenant, before inProcessTenant binds it. The resolved
// tenant is also bound as the SDK's tenant metadata, which the FIDO2 handlers
// read, and under the orchestrator's key (bindResolvedTenant).
func (t *Transport) callTenant(ctx context.Context, op string) (context.Context, error) {
	bound, boundOK := tenantctx.Lookup(ctx)
	named := transport.TenantFromContext(ctx)
	identity := qrdbsdk.IdentityFromContext(ctx)
	subjectTenant := ""
	subject, subjectOK := auth.SubjectFromContext(ctx)
	if subjectOK {
		subjectTenant = subject.TenantID
	}

	// An authenticated caller with no tenant is refused unless the call itself
	// binds one: neither the transport's default tenant nor the platform
	// delegation inProcessTenant grants an unbound context may stand in for
	// the tenant its credential does not name.
	if (identity != nil && identity.TenantID == "") || (subjectOK && subject.Authenticated && subjectTenant == "" && !boundOK && named == "") {
		return nil, &qberrors.QBError{Code: qberrors.ErrForbidden, Op: op,
			Err: &tenantctx.MissingTenantError{Operation: op}}
	}

	sources := make([]string, 0, 4)
	if identity != nil {
		sources = append(sources, identity.TenantID)
	}
	if subjectTenant != "" {
		sources = append(sources, subjectTenant)
	}
	if bound != "" {
		sources = append(sources, bound)
	}
	if named != "" {
		sources = append(sources, named)
	}
	for _, other := range sources[min(1, len(sources)):] {
		if other != sources[0] {
			return nil, &qberrors.QBError{Code: qberrors.ErrForbidden, Op: op,
				Err: &tenantctx.CrossTenantError{Operation: op, CallerTenant: sources[0], TargetTenant: other}}
		}
	}

	switch {
	case boundOK || named != "":
		tenant := named
		if boundOK {
			tenant = bound
		}
		return bindResolvedTenant(ctx, op, tenant)
	case identity != nil:
		return bindResolvedTenant(tenantctx.WithTenant(ctx, identity.TenantID), op, identity.TenantID)
	case subjectTenant != "":
		return bindResolvedTenant(tenantctx.WithTenant(ctx, subjectTenant), op, subjectTenant)
	case t.defaultTenant != "":
		return bindResolvedTenant(transport.ContextWithTenant(ctx, t.defaultTenant), op, t.defaultTenant)
	default:
		if subjectOK && subject.Authenticated && subjectTenant == "" {
			return nil, &qberrors.QBError{Code: qberrors.ErrForbidden, Op: op,
				Err: &tenantctx.MissingTenantError{Operation: op}}
		}
		return ctx, nil
	}
}

// bindOrchestrationTenant binds tenantID, the tenant callTenant resolved,
// under the orchestrator's own key (orchestration.ContextWithTenant), which
// its tenant guard and record scoping read, as the gRPC transport does. A
// context already carrying a different orchestration tenant is refused like
// any other pair of disagreeing carriers.
// bindResolvedTenant binds tenantID, the tenant callTenant resolved, as the
// SDK's tenant metadata (transport.ContextWithTenant) when the call carried
// none, so a handler that reads only that metadata (the FIDO2 handlers) acts
// for the same tenant as every other service, and under the orchestrator's
// key (bindOrchestrationTenant). An empty tenantID (a system binding) binds
// nothing new.
func bindResolvedTenant(ctx context.Context, op, tenantID string) (context.Context, error) {
	if tenantID == "" {
		return ctx, nil
	}
	if transport.TenantFromContext(ctx) == "" {
		ctx = transport.ContextWithTenant(ctx, tenantID)
	}
	return bindOrchestrationTenant(ctx, op, tenantID)
}

func bindOrchestrationTenant(ctx context.Context, op, tenantID string) (context.Context, error) {
	if stamped := orchestration.TenantFromContext(ctx); stamped != "" {
		if stamped != tenantID {
			return nil, &qberrors.QBError{Code: qberrors.ErrForbidden, Op: op,
				Err: &tenantctx.CrossTenantError{Operation: op, CallerTenant: tenantID, TargetTenant: stamped}}
		}
		return ctx, nil
	}
	return orchestration.ContextWithTenant(ctx, tenantID), nil
}

// unaryHandlers maps service/method to handler functions for O(1) dispatch.
var unaryHandlers = map[string]handlerFunc{
	// KV operations
	"quicbaas.KV/Put":             handlePut,
	"quicbaas.KV/Get":             handleGet,
	"quicbaas.KV/Delete":          handleDelete,
	"quicbaas.KV/List":            handleList,
	"quicbaas.KV/ListEntityTypes": handleListEntityTypes,

	// Batch operations
	"quicbaas.Batch/Put":     handleBatchPut,
	"quicbaas.Batch/Get":     handleBatchGet,
	"quicbaas.Batch/Delete":  handleBatchDelete,
	"quicbaas.Batch/Execute": handleBatchExecute,

	// Transaction operations
	"quicbaas.Transaction/Execute": handleTransaction,

	// Capabilities report
	"quicbaas.Capabilities/Get": handleCapabilitiesGet,

	// Query operations (Query and ScanIndex are streams)
	"quicbaas.Query/Execute": handleQueryExecute,

	// Cluster operations
	"quicbaas.Cluster/Status":             handleClusterStatus,
	"quicbaas.Cluster/GetLeader":          handleGetLeader,
	"quicbaas.Cluster/Nodes":              handleClusterNodes,
	"quicbaas.Cluster/AddNode":            handleAddNode,
	"quicbaas.Cluster/RemoveNode":         handleRemoveNode,
	"quicbaas.Cluster/CreateShard":        handleCreateShard,
	"quicbaas.Cluster/Rebalance":          handleRebalanceCluster,
	"quicbaas.Cluster/GetRebalanceStatus": handleGetRebalanceProgress,

	// Backup operations
	"quicbaas.Backup/Create":  handleCreateBackup,
	"quicbaas.Backup/List":    handleListBackups,
	"quicbaas.Backup/Restore": handleRestoreBackup,
	"quicbaas.Backup/Delete":  handleDeleteBackup,
	"quicbaas.Backup/Verify":  handleVerifyBackup,

	// Auth operations
	"quicbaas.Auth/Login":           handleLogin,
	"quicbaas.Auth/Logout":          handleLogout,
	"quicbaas.Auth/RefreshToken":    handleRefreshToken,
	"quicbaas.Auth/IntrospectToken": handleIntrospectToken,
	"quicbaas.Auth/ValidateToken":   handleValidateToken,

	// Unified login ceremony (BeginLogin / FinishLogin) — routes through the
	// LoginCeremony() facade. Embedded path is in-process trusted.
	"quicbaas.Auth/BeginLogin":  handleBeginLogin,
	"quicbaas.Auth/FinishLogin": handleFinishLogin,

	// Federation, provider, session and discovery verbs.
	"quicbaas.Auth/BeginFederatedLogin":     handleBeginFederatedLogin,
	"quicbaas.Auth/HandleFederatedCallback": handleHandleFederatedCallback,
	"quicbaas.Auth/ListProviders":           handleAuthListProviders,
	"quicbaas.Auth/GetProvider":             handleAuthGetProvider,
	"quicbaas.Auth/GetSession":              handleAuthGetSession,
	"quicbaas.Auth/ListSessions":            handleAuthListSessions,
	"quicbaas.Auth/RevokeSession":           handleAuthRevokeSession,
	"quicbaas.Auth/RevokeAllSessions":       handleAuthRevokeAllSessions,
	"quicbaas.Auth/GetJWKS":                 handleAuthGetJWKS,
	"quicbaas.Auth/GetOpenIDConfiguration":  handleAuthGetOpenIDConfiguration,

	// RBAC operations
	"quicbaas.RBAC/CreateRole": handleCreateAuthRole,
	"quicbaas.RBAC/DeleteRole": handleDeleteAuthRole,
	"quicbaas.RBAC/ListRoles":  handleListAuthRoles,
	"quicbaas.RBAC/AssignRole": handleAssignRole,
	"quicbaas.RBAC/RevokeRole": handleRevokeRole,

	// Cache operations
	"quicbaas.Cache/GetCacheStats":     handleGetCacheStats,
	"quicbaas.Cache/ClearCache":        handleClearCache,
	"quicbaas.Cache/GetCacheConfig":    handleGetCacheConfig,
	"quicbaas.Cache/UpdateCacheConfig": handleUpdateCacheConfig,

	// Health operations
	"quicbaas.Health/Check":     handleHealth,
	"quicbaas.Health/Liveness":  handleLiveness,
	"quicbaas.Health/Readiness": handleReadiness,
	"quicbaas.Health/Ping":      handlePing,

	// Secrets operations
	"quicbaas.Secrets/Store":             handleSecretsStore,
	"quicbaas.Secrets/Get":               handleSecretsGet,
	"quicbaas.Secrets/GetData":           handleSecretsGetData,
	"quicbaas.Secrets/List":              handleSecretsList,
	"quicbaas.Secrets/Delete":            handleSecretsDelete,
	"quicbaas.Secrets/Ensure":            handleSecretsEnsure,
	"quicbaas.Secrets/Rotate":            handleSecretsRotate,
	"quicbaas.Secrets/UpdateStatus":      handleSecretsUpdateStatus,
	"quicbaas.Secrets/SetRotationPolicy": handleSecretsSetRotationPolicy,
	"quicbaas.Secrets/GetRotationPolicy": handleSecretsGetRotationPolicy,
	"quicbaas.Secrets/GetVersion":        handleSecretsGetVersion,
	"quicbaas.Secrets/ListVersions":      handleSecretsListVersions,
	"quicbaas.Secrets/Rollback":          handleSecretsRollback,

	// ParameterStore
	"quicbaas.ParameterStore/GetParameter":     handleParameterStoreGetParameter,
	"quicbaas.ParameterStore/SetParameter":     handleParameterStoreSetParameter,
	"quicbaas.ParameterStore/DeleteParameter":  handleParameterStoreDeleteParameter,
	"quicbaas.ParameterStore/GetParameters":    handleParameterStoreGetParameters,
	"quicbaas.ParameterStore/SetParameters":    handleParameterStoreSetParameters,
	"quicbaas.ParameterStore/DeleteParameters": handleParameterStoreDeleteParameters,
	"quicbaas.ParameterStore/ListParameters":   handleParameterStoreListParameters,
	"quicbaas.ParameterStore/SearchByTags":     handleParameterStoreSearchByTags,

	// TimeSeries operations
	"quicbaas.TimeSeries/Aggregate":          handleAggregate,
	"quicbaas.TimeSeries/Write":              handleTSWrite,
	"quicbaas.TimeSeries/WritePoint":         handleWritePoint,
	"quicbaas.TimeSeries/WriteBatch":         handleWriteBatch,
	"quicbaas.TimeSeries/Query":              handleTSQuery,
	"quicbaas.TimeSeries/DeleteSeries":       handleDeleteSeries,
	"quicbaas.TimeSeries/GetRetentionPolicy": handleGetRetentionPolicy,
	"quicbaas.TimeSeries/SetRetentionPolicy": handleSetRetentionPolicy,
	"quicbaas.TimeSeries/ListMetrics":        handleListMetrics,
	"quicbaas.TimeSeries/SetRetention":       handleTSSetRetention,
	"quicbaas.TimeSeries/GetRetention":       handleTSGetRetention,

	// Operations
	"quicbaas.Operations/MigrateData":          handleMigrateData,
	"quicbaas.Operations/GetMigrationProgress": handleGetMigrationProgress,
	"quicbaas.Operations/ReplaceNode":          handleReplaceNode,
	"quicbaas.Operations/UpgradeNode":          handleUpgradeNode,
	"quicbaas.Operations/GetUpgradeStatus":     handleGetUpgradeStatus,

	// Vector operations (re-export of go-qrdb's vector service)
	"quicbaas.Vector/CreateNamespace":       handleVectorCreateNamespace,
	"quicbaas.Vector/DeleteNamespace":       handleVectorDeleteNamespace,
	"quicbaas.Vector/ListNamespaces":        handleVectorListNamespaces,
	"quicbaas.Vector/GetNamespaceInfo":      handleVectorGetNamespaceInfo,
	"quicbaas.Vector/Upsert":                handleVectorUpsert,
	"quicbaas.Vector/BatchUpsert":           handleVectorBatchUpsert,
	"quicbaas.Vector/Get":                   handleVectorGet,
	"quicbaas.Vector/Delete":                handleVectorDelete,
	"quicbaas.Vector/BatchDelete":           handleVectorBatchDelete,
	"quicbaas.Vector/List":                  handleVectorList,
	"quicbaas.Vector/UpdateMetadata":        handleVectorUpdateMetadata,
	"quicbaas.Vector/SearchSimilar":         handleVectorSearchSimilar,
	"quicbaas.Vector/SearchByID":            handleVectorSearchByID,
	"quicbaas.Vector/HybridSearch":          handleVectorHybridSearch,
	"quicbaas.Vector/SearchByMetadata":      handleVectorSearchByMetadata,
	"quicbaas.Vector/RebuildIndex":          handleVectorRebuildIndex,
	"quicbaas.Vector/GetIndexProgress":      handleVectorGetIndexProgress,
	"quicbaas.Vector/Compact":               handleVectorCompact,
	"quicbaas.Vector/GetCompactionProgress": handleVectorGetCompactionProgress,
	"quicbaas.Vector/GetStats":              handleVectorGetStats,
	"quicbaas.Vector/Export":                handleVectorExport,
	"quicbaas.Vector/Import":                handleVectorImport,

	// KMS operations
	"quicbaas.KMS/GenerateKey":             handleKMSGenerateKey,
	"quicbaas.KMS/ImportKey":               handleKMSImportKey,
	"quicbaas.KMS/GetKey":                  handleKMSGetKey,
	"quicbaas.KMS/GetPublicKey":            handleKMSGetPublicKey,
	"quicbaas.KMS/ListKeys":                handleKMSListKeys,
	"quicbaas.KMS/RotateKey":               handleKMSRotateKey,
	"quicbaas.KMS/RevokeKey":               handleKMSRevokeKey,
	"quicbaas.KMS/DeleteKey":               handleKMSDeleteKey,
	"quicbaas.KMS/GetKeyMetadata":          handleKMSGetKeyMetadata,
	"quicbaas.KMS/UpdateKeyMetadata":       handleKMSUpdateKeyMetadata,
	"quicbaas.KMS/UpdateKeyStatus":         handleKMSUpdateKeyStatus,
	"quicbaas.KMS/ListKeyVersions":         handleKMSListKeyVersions,
	"quicbaas.KMS/SetKeyPolicy":            handleKMSSetKeyPolicy,
	"quicbaas.KMS/GetKeyPolicy":            handleKMSGetKeyPolicy,
	"quicbaas.KMS/SetKeyRotationPolicy":    handleKMSSetKeyRotationPolicy,
	"quicbaas.KMS/GetKeyRotationPolicy":    handleKMSGetKeyRotationPolicy,
	"quicbaas.KMS/DeleteKeyRotationPolicy": handleKMSDeleteKeyRotationPolicy,
	"quicbaas.KMS/GetSupportedAlgorithms":  handleKMSGetSupportedAlgorithms,
	"quicbaas.KMS/BackendStatus":           handleKMSBackendStatus,
	"quicbaas.KMS/BackendTest":             handleKMSBackendTest,
	"quicbaas.KMS/ExportKey":               handleKMSExportKey,
	"quicbaas.KMS/UnwrapKey":               handleKMSUnwrapKey,
	"quicbaas.KMS/SetKeySafety":            handleKMSSetKeySafety,
	"quicbaas.KMS/ClearKeySafety":          handleKMSClearKeySafety,
	"quicbaas.KMS/SafetyCheck":             handleKMSSafetyCheck,
	"quicbaas.KMS/SafetyReport":            handleKMSSafetyReport,
	"quicbaas.KMS/CreateDEK":               handleKMSCreateDEK,
	"quicbaas.KMS/GetDEK":                  handleKMSGetDEK,
	"quicbaas.KMS/ListDEKs":                handleKMSListDEKs,
	"quicbaas.KMS/RotateDEK":               handleKMSRotateDEK,
	"quicbaas.KMS/DeleteDEK":               handleKMSDeleteDEK,
	"quicbaas.KMS/GetDEKStatus":            handleKMSGetDEKStatus,
	"quicbaas.KMS/SetDefaultDEK":           handleKMSSetDefaultDEK,
	"quicbaas.KMS/SetDEKSafety":            handleKMSSetDEKSafety,
	"quicbaas.KMS/ClearDEKSafety":          handleKMSClearDEKSafety,
	"quicbaas.KMS/StartReencryption":       handleKMSStartReencryption,
	"quicbaas.KMS/GetReencryptionProgress": handleKMSGetReencryptionProgress,

	// DEK operations — the dek/Client SDK package addresses operations
	// at quicbaas.DEK/* whereas the historical KMS service hosted them
	// under quicbaas.KMS/*. Dispatch both to the same handlers so
	// SDK clients constructed via dek.NewClient / kms.NewClient both
	// resolve correctly through embedded transport.
	"quicbaas.DEK/CreateDEK":               handleKMSCreateDEK,
	"quicbaas.DEK/GetDEK":                  handleKMSGetDEK,
	"quicbaas.DEK/ListDEKs":                handleKMSListDEKs,
	"quicbaas.DEK/RotateDEK":               handleKMSRotateDEK,
	"quicbaas.DEK/DeleteDEK":               handleKMSDeleteDEK,
	"quicbaas.DEK/GetDEKStatus":            handleKMSGetDEKStatus,
	"quicbaas.DEK/SetDefaultDEK":           handleKMSSetDefaultDEK,
	"quicbaas.DEK/SetDEKSafety":            handleKMSSetDEKSafety,
	"quicbaas.DEK/ClearDEKSafety":          handleKMSClearDEKSafety,
	"quicbaas.DEK/StartReencryption":       handleKMSStartReencryption,
	"quicbaas.DEK/GetReencryptionProgress": handleKMSGetReencryptionProgress,

	// Crypto operations
	"quicbaas.Crypto/Encrypt":                handleCryptoEncrypt,
	"quicbaas.Crypto/Decrypt":                handleCryptoDecrypt,
	"quicbaas.Crypto/Rewrap":                 handleCryptoRewrap,
	"quicbaas.Crypto/EncryptBatch":           handleCryptoEncryptBatch,
	"quicbaas.Crypto/DecryptBatch":           handleCryptoDecryptBatch,
	"quicbaas.Crypto/GenerateDataKey":        handleCryptoGenerateDataKey,
	"quicbaas.Crypto/GenerateWrappedDataKey": handleCryptoGenerateWrappedDataKey,
	"quicbaas.Crypto/Sign":                   handleCryptoSign,
	"quicbaas.Crypto/Verify":                 handleCryptoVerify,
	"quicbaas.Crypto/GenerateHMAC":           handleCryptoGenerateHMAC,
	"quicbaas.Crypto/VerifyHMAC":             handleCryptoVerifyHMAC,
	"quicbaas.Crypto/GenerateRandom":         handleCryptoGenerateRandom,
	"quicbaas.Crypto/Hash":                   handleCryptoHash,

	// Certificate operations
	"quicbaas.Certificate/IssueCertificate":  handleCertIssueCertificate,
	"quicbaas.Certificate/SignCSR":           handleCertSignCSR,
	"quicbaas.Certificate/RevokeCertificate": handleCertRevokeCertificate,
	"quicbaas.Certificate/VerifyCertificate": handleCertVerifyCertificate,
	"quicbaas.Certificate/GetCACertificate":  handleCertGetCACertificate,
	"quicbaas.Certificate/GetCABundle":       handleCertGetCABundle,
	"quicbaas.Certificate/GetTLSConfig":      handleCertGetTLSConfig,
	"quicbaas.Certificate/IsInitialized":     handleCertIsInitialized,
	"quicbaas.Certificate/GenerateCRL":       handleCertGenerateCRL,
	"quicbaas.Certificate/IsRevoked":         handleCertIsRevoked,
	"quicbaas.Certificate/CAInfo":            handleCertCAInfo,
	"quicbaas.Certificate/ListCertificates":  handleCertListCertificates,

	// Certificate extensions — Security().CertificateExt(). Cross-signing,
	// AIA chain resolution and TCG device identity issuance, all composed
	// over the xkms TrustedCA / TCGCA (see
	// pkg/server/ca_service_adapter_extensions.go).
	"quicbaas.Certificate/CrossSign":           handleCertCrossSign,
	"quicbaas.Certificate/Chain":               handleCertChain,
	"quicbaas.Certificate/IssueDeviceIdentity": handleCertIssueDeviceIdentity,

	// Trust operations (cross-sign / AIA composition over xkms TrustedCA).
	// SSH operations — composed from the go-xkms SSH SDK via the
	// service-layer SSHService.
	"quicbaas.SSH/GenerateKey":         handleSSHGenerateKey,
	"quicbaas.SSH/ImportKey":           handleSSHImportKey,
	"quicbaas.SSH/GetKey":              handleSSHGetKey,
	"quicbaas.SSH/ListKeys":            handleSSHListKeys,
	"quicbaas.SSH/DeleteKey":           handleSSHDeleteKey,
	"quicbaas.SSH/ExportPublicKey":     handleSSHExportPublicKey,
	"quicbaas.SSH/SignDigest":          handleSSHSignDigest,
	"quicbaas.SSH/AddKnownHost":        handleSSHAddKnownHost,
	"quicbaas.SSH/ListKnownHosts":      handleSSHListKnownHosts,
	"quicbaas.SSH/RemoveKnownHost":     handleSSHRemoveKnownHost,
	"quicbaas.SSH/AddAuthorizedKey":    handleSSHAddAuthorizedKey,
	"quicbaas.SSH/ListAuthorizedKeys":  handleSSHListAuthorizedKeys,
	"quicbaas.SSH/RemoveAuthorizedKey": handleSSHRemoveAuthorizedKey,
	"quicbaas.SSH/EmitAuthorizedKey":   handleSSHEmitAuthorizedKey,

	// Attestation: the go-xkms verifier plus the container attestation
	// orchestration seam (Security().Attestation()).
	"quicbaas.Attestation/Verify":          handleAttestationVerify,
	"quicbaas.Attestation/VerifyChain":     handleAttestationVerifyChain,
	"quicbaas.Attestation/AttestContainer": handleAttestationAttestContainer,

	// The attestation Verifier (handlers_attestation_verifier.go).
	attestationService + "/PutEndorsement":        handleAttestationPutEndorsement,
	attestationService + "/ListEndorsements":      handleAttestationListEndorsements,
	attestationService + "/DeleteEndorsement":     handleAttestationDeleteEndorsement,
	attestationService + "/PutReferenceValues":    handleAttestationPutReferenceValues,
	attestationService + "/GetReferenceValues":    handleAttestationGetReferenceValues,
	attestationService + "/ListReferenceValues":   handleAttestationListReferenceValues,
	attestationService + "/DeleteReferenceValues": handleAttestationDeleteReferenceValues,
	attestationService + "/AppraiseQuote":         handleAttestationAppraiseQuote,

	// Dynamic secrets: lease-backed credential generation
	// (Security().DynamicSecrets()).
	"quicbaas.DynamicSecrets/CreateRole":         handleDynamicSecretsCreateRole,
	"quicbaas.DynamicSecrets/GetRole":            handleDynamicSecretsGetRole,
	"quicbaas.DynamicSecrets/ListRoles":          handleDynamicSecretsListRoles,
	"quicbaas.DynamicSecrets/DeleteRole":         handleDynamicSecretsDeleteRole,
	"quicbaas.DynamicSecrets/GenerateCredential": handleDynamicSecretsGenerateCredential,
	"quicbaas.DynamicSecrets/RenewLease":         handleDynamicSecretsRenewLease,
	"quicbaas.DynamicSecrets/RevokeLease":        handleDynamicSecretsRevokeLease,
	"quicbaas.DynamicSecrets/ListLeases":         handleDynamicSecretsListLeases,

	"quicbaas.Trust/CrossSignedRootPool": handleTrustCrossSignedRootPool,
	"quicbaas.Trust/AutoImportAIA":       handleTrustAutoImportAIA,
	"quicbaas.Trust/PublishDANE":         handleTrustPublishDANE,

	// PIV: the backend-scoped go-xkms PIV surface
	// (Security().Auth().PIV()), xkms wire types verbatim.
	"quicbaas.PIV/ListPIVSlots":         handlePIVListSlots,
	"quicbaas.PIV/GetPIVCertificate":    handlePIVGetCertificate,
	"quicbaas.PIV/StorePIVCertificate":  handlePIVStoreCertificate,
	"quicbaas.PIV/DeletePIVCertificate": handlePIVDeleteCertificate,
	"quicbaas.PIV/GeneratePIVKey":       handlePIVGenerateKey,
	"quicbaas.PIV/ImportPIVCertificate": handlePIVImportCertificate,
	"quicbaas.PIV/ExportPIVCertificate": handlePIVExportCertificate,
	"quicbaas.PIV/GeneratePIVCSR":       handlePIVGenerateCSR,

	// TPMPolicy: Security().TPMPolicy(), answered by the go-xkms
	// TPMPolicyService the node composes.
	"quicbaas.TPMPolicy/TPMPolicyCreate":          tpmPolicyHandler("TPMPolicyCreate"),
	"quicbaas.TPMPolicy/TPMPolicyGet":             tpmPolicyHandler("TPMPolicyGet"),
	"quicbaas.TPMPolicy/TPMPolicyList":            tpmPolicyHandler("TPMPolicyList"),
	"quicbaas.TPMPolicy/TPMPolicyUpdate":          tpmPolicyHandler("TPMPolicyUpdate"),
	"quicbaas.TPMPolicy/TPMPolicyRevoke":          tpmPolicyHandler("TPMPolicyRevoke"),
	"quicbaas.TPMPolicy/TPMPolicyVerify":          tpmPolicyHandler("TPMPolicyVerify"),
	"quicbaas.TPMPolicy/TPMPolicyDelete":          tpmPolicyHandler("TPMPolicyDelete"),
	"quicbaas.TPMPolicy/TPMPolicyObjects":         tpmPolicyHandler("TPMPolicyObjects"),
	"quicbaas.TPMPolicy/TPMPolicySetAutoUnseal":   tpmPolicyHandler("TPMPolicySetAutoUnseal"),
	"quicbaas.TPMPolicy/TPMPolicySetDescription":  tpmPolicyHandler("TPMPolicySetDescription"),
	"quicbaas.TPMPolicy/TPMObjectPolicy":          tpmPolicyHandler("TPMObjectPolicy"),
	"quicbaas.TPMPolicy/TPMPolicyRotateAuthority": tpmPolicyHandler("TPMPolicyRotateAuthority"),
	"quicbaas.TPMPolicy/GetTenantTPMMode":         tpmPolicyHandler("GetTenantTPMMode"),
	"quicbaas.TPMPolicy/SetTenantTPMMode":         tpmPolicyHandler("SetTenantTPMMode"),
	"quicbaas.TPMPolicy/TenantVTPMStatus":         tpmPolicyHandler("TenantVTPMStatus"),
	"quicbaas.TPMPolicy/TenantVTPMStart":          tpmPolicyHandler("TenantVTPMStart"),
	"quicbaas.TPMPolicy/TenantVTPMStop":           tpmPolicyHandler("TenantVTPMStop"),

	// FIDO2: the tenant-scoped WebAuthn ceremony surface
	// (Security().Auth().FIDO2()), xkms wire types verbatim; the tenant
	// rides the context (transport.ContextWithTenant).
	"quicbaas.FIDO2/BeginRegistration":    handleFIDO2BeginRegistration,
	"quicbaas.FIDO2/FinishRegistration":   handleFIDO2FinishRegistration,
	"quicbaas.FIDO2/BeginAddCredential":   handleFIDO2BeginAddCredential,
	"quicbaas.FIDO2/BeginAuthentication":  handleFIDO2BeginAuthentication,
	"quicbaas.FIDO2/FinishAuthentication": handleFIDO2FinishAuthentication,

	// ACME server-side control operations (RFC 8555 composition over the
	// go-xkms ACME server). Only the control verbs round-trip in-process;
	// the protocol-client verbs (NewOrder/FinalizeOrder/Renew) are JWS-signed
	// RFC 8555 exchanges, not transport RPCs, by design.
	"quicbaas.ACME/RegisterChallenge": handleACMERegisterChallenge,
	"quicbaas.ACME/Issue":             handleACMEIssue,
	"quicbaas.ACME/NewOrder":          handleACMENewOrder,
	"quicbaas.ACME/FinalizeOrder":     handleACMEFinalizeOrder,
	"quicbaas.ACME/Renew":             handleACMERenew,

	// Pooled provider accounts (agent credential pool)
	"quicbaas.Account/Create":           handleAccountCreate,
	"quicbaas.Account/Get":              handleAccountGet,
	"quicbaas.Account/List":             handleAccountList,
	"quicbaas.Account/Update":           handleAccountUpdate,
	"quicbaas.Account/Delete":           handleAccountDelete,
	"quicbaas.Account/RotateCredential": handleAccountRotateCredential,
	"quicbaas.Account/Revoke":           handleAccountRevoke,
	"quicbaas.Account/SetDefault":       handleAccountSetDefault,
	"quicbaas.Account/Usage":            handleAccountUsage,
	"quicbaas.Account/Materialize":      handleAccountMaterialize,
	"quicbaas.Account/ReserveSession":   handleAccountReserveSession,
	"quicbaas.Account/ReleaseSession":   handleAccountReleaseSession,

	// Orchestrator — session operations
	"quicbaas.Orchestrator/Inference":              handleOrchestratorInference,
	"quicbaas.Orchestrator/SpawnSession":           handleOrchestratorSpawnSession,
	"quicbaas.Orchestrator/PromptSession":          handleOrchestratorPromptSession,
	"quicbaas.Orchestrator/SessionStatus":          handleOrchestratorSessionStatus,
	"quicbaas.Orchestrator/CloseSession":           handleOrchestratorCloseSession,
	"quicbaas.Orchestrator/RotateSessionAccount":   handleOrchestratorRotateSessionAccount,
	"quicbaas.Orchestrator/ListSessions":           handleOrchestratorListSessions,
	"quicbaas.Orchestrator/GetSessionConversation": handleOrchestratorGetSessionConversation,
	"quicbaas.Orchestrator/GetSpendReport":         handleOrchestratorGetSpendReport,
	"quicbaas.Orchestrator/GetTenantSpendPolicy":   handleOrchestratorGetTenantSpendPolicy,
	"quicbaas.Orchestrator/SetTenantSpendPolicy":   handleOrchestratorSetTenantSpendPolicy,

	// Orchestrator — task operations
	"quicbaas.Orchestrator/CreateTask":   handleOrchestratorCreateTask,
	"quicbaas.Orchestrator/GetTask":      handleOrchestratorGetTask,
	"quicbaas.Orchestrator/ListTasks":    handleOrchestratorListTasks,
	"quicbaas.Orchestrator/ClaimTask":    handleOrchestratorClaimTask,
	"quicbaas.Orchestrator/CompleteTask": handleOrchestratorCompleteTask,
	"quicbaas.Orchestrator/BlockTask":    handleOrchestratorBlockTask,
	"quicbaas.Orchestrator/ReadmitTask":  handleOrchestratorReadmitTask,
	"quicbaas.Orchestrator/DeleteTask":   handleOrchestratorDeleteTask,

	// Orchestrator — the attention inbox
	"quicbaas.Orchestrator/AttentionList":    handleOrchestratorAttentionList,
	"quicbaas.Orchestrator/AttentionResolve": handleOrchestratorAttentionResolve,

	// Orchestrator — task artifact operations
	"quicbaas.Orchestrator/SubmitTaskArtifacts": handleOrchestratorSubmitTaskArtifacts,
	"quicbaas.Orchestrator/GetTaskArtifact":     handleOrchestratorGetTaskArtifact,
	"quicbaas.Orchestrator/ListTaskArtifacts":   handleOrchestratorListTaskArtifacts,

	// Orchestrator — agent registry operations
	"quicbaas.Orchestrator/RegisterFleetNode":  handleFleetRegister,
	"quicbaas.Orchestrator/GetFleetNode":       handleFleetGet,
	"quicbaas.Orchestrator/ListFleetNodes":     handleFleetList,
	"quicbaas.Orchestrator/RemoveFleetNode":    handleFleetRemove,
	"quicbaas.Orchestrator/FleetNodeHeartbeat": handleFleetHeartbeat,

	// Orchestrator — agent admin operations
	"quicbaas.Orchestrator/DisableFleetNode": handleFleetDisable,
	"quicbaas.Orchestrator/EnableFleetNode":  handleFleetEnable,

	// Orchestrator — job operations
	"quicbaas.Orchestrator/StartJob":      handleOrchestratorStartJob,
	"quicbaas.Orchestrator/GetJobStatus":  handleOrchestratorGetJobStatus,
	"quicbaas.Orchestrator/ListJobs":      handleOrchestratorListJobs,
	"quicbaas.Orchestrator/CancelJob":     handleOrchestratorCancelJob,
	"quicbaas.Orchestrator/SpawnChildJob": handleOrchestratorSpawnChildJob,

	// Orchestrator — utility operations
	"quicbaas.Orchestrator/Health":            handleOrchestratorHealth,
	"quicbaas.Orchestrator/ListBackends":      handleOrchestratorListBackends,
	"quicbaas.Orchestrator/ListRunners":       handleOrchestratorListRunners,
	"quicbaas.Orchestrator/ListWorkflows":     handleOrchestratorListWorkflows,
	"quicbaas.Orchestrator/CreateWorkflow":    handleOrchestratorCreateWorkflow,
	"quicbaas.Orchestrator/GetWorkflow":       handleOrchestratorGetWorkflow,
	"quicbaas.Orchestrator/UpdateWorkflow":    handleOrchestratorUpdateWorkflow,
	"quicbaas.Orchestrator/DeleteWorkflow":    handleOrchestratorDeleteWorkflow,
	"quicbaas.Orchestrator/ListBackendModels": handleOrchestratorListBackendModels,
	"quicbaas.Orchestrator/DecomposeTask":     handleOrchestratorDecomposeTask,
	"quicbaas.Orchestrator/GetCostSettings":   handleOrchestratorGetCostSettings,
	"quicbaas.Orchestrator/SetCostSettings":   handleOrchestratorSetCostSettings,

	"quicbaas.Orchestrator/DeclareFleetPlacementSpec":    handleOrchestratorDeclareFleetPlacementSpec,
	"quicbaas.Orchestrator/GetFleetPlacementSpec":        handleOrchestratorGetFleetPlacementSpec,
	"quicbaas.Orchestrator/ListFleetPlacementSpecs":      handleOrchestratorListFleetPlacementSpecs,
	"quicbaas.Orchestrator/WithdrawFleetPlacementSpec":   handleOrchestratorWithdrawFleetPlacementSpec,
	"quicbaas.Orchestrator/GetFleetPlacementDrift":       handleOrchestratorGetFleetPlacementDrift,
	"quicbaas.Orchestrator/ListFleetPlacementConsents":   handleOrchestratorListFleetPlacementConsents,
	"quicbaas.Orchestrator/AnswerFleetPlacementConsent":  handleOrchestratorAnswerFleetPlacementConsent,
	"quicbaas.Orchestrator/ListFleetPlacementActuations": handleOrchestratorListFleetPlacementActuations,

	// Project operations
	"quicbaas.Project/Create":              handleProjectCreate,
	"quicbaas.Project/Get":                 handleProjectGet,
	"quicbaas.Project/GetByName":           handleProjectGetByName,
	"quicbaas.Project/Update":              handleProjectUpdate,
	"quicbaas.Project/Delete":              handleProjectDelete,
	"quicbaas.Project/List":                handleProjectList,
	"quicbaas.Project/GrantFleetNodeRole":  handleProjectGrantFleetNodeRole,
	"quicbaas.Project/RevokeFleetNodeRole": handleProjectRevokeFleetNodeRole,

	// Agents: the tenant AI agent catalog and its failover pools
	agentsService + "/ListAgents":  handleAgentsList,
	agentsService + "/GetAgent":    handleAgentsGet,
	agentsService + "/CreateAgent": handleAgentsCreate,
	agentsService + "/UpdateAgent": handleAgentsUpdate,
	agentsService + "/DeleteAgent": handleAgentsDelete,
	agentsService + "/AgentUsedBy": handleAgentsUsedBy,
	agentsService + "/ListPools":   handleAgentPoolsList,
	agentsService + "/GetPool":     handleAgentPoolsGet,
	agentsService + "/CreatePool":  handleAgentPoolsCreate,
	agentsService + "/UpdatePool":  handleAgentPoolsUpdate,
	agentsService + "/DeletePool":  handleAgentPoolsDelete,
	agentsService + "/PoolUsedBy":  handleAgentPoolsUsedBy,

	// SDLC module: forge bindings and deliveries
	"quicbaas.SDLC/Bind":        handleSDLCBind,
	"quicbaas.SDLC/Unbind":      handleSDLCUnbind,
	"quicbaas.SDLC/Binding":     handleSDLCBinding,
	"quicbaas.SDLC/Delivery":    handleSDLCDelivery,
	"quicbaas.SDLC/ListForges":  handleSDLCForges,
	"quicbaas.SDLC/Onboard":     handleSDLCOnboard,
	"quicbaas.SDLC/OnboardRepo": handleSDLCOnboardRepo,
	"quicbaas.SDLC/Conformance": handleSDLCConformance,
	"quicbaas.SDLC/OpenWork":    handleSDLCOpenWork,

	"quicbaas.SDLC/Reviewer":           handleSDLCReviewer,
	"quicbaas.SDLC/SetReviewer":        handleSDLCSetReviewer,
	"quicbaas.SDLC/AdoptIssue":         handleSDLCAdoptIssue,
	"quicbaas.SDLC/ClearReviewer":      handleSDLCClearReviewer,
	"quicbaas.SDLC/WorkerImageStatus":  handleSDLCWorkerImageStatus,
	"quicbaas.SDLC/RefreshWorkerImage": handleSDLCRefreshWorkerImage,
	"quicbaas.SDLC/FileIssue":          handleSDLCFileIssue,
	"quicbaas.SDLC/Collaborators":      handleSDLCCollaborators,

	// Prompt sets: per-scope overrides of the factory's prompts
	promptsServiceName + "/List":      handlePromptList,
	promptsServiceName + "/Get":       handlePromptGet,
	promptsServiceName + "/Effective": handlePromptEffective,
	promptsServiceName + "/Diff":      handlePromptDiff,
	promptsServiceName + "/History":   handlePromptHistory,
	promptsServiceName + "/Put":       handlePromptPut,
	promptsServiceName + "/Rollback":  handlePromptRollback,
	promptsServiceName + "/Reset":     handlePromptReset,

	// Policy documents
	policydocuments.ServiceName + "/Put": handlePolicyDocumentPut,
	policydocuments.ServiceName + "/Get": handlePolicyDocumentGet,

	// Service registry
	registryService + "/Register":   handleRegistryRegister,
	registryService + "/Renew":      handleRegistryRenew,
	registryService + "/Deregister": handleRegistryDeregister,
	registryService + "/Resolve":    handleRegistryResolve,

	// Service plane (#1687)
	servicesService + "/Deploy":   servicesManifestHandler("Deploy", service.ServicesService.Deploy),
	servicesService + "/Redeploy": handleServicesRedeploy,
	servicesService + "/Undeploy": handleServicesUndeploy,
	servicesService + "/Start":    servicesNameHandler("Start", service.ServicesService.Start),
	servicesService + "/Stop":     servicesNameHandler("Stop", service.ServicesService.Stop),
	servicesService + "/Resume":   servicesNameHandler("Resume", service.ServicesService.Resume),
	servicesService + "/Restart":  servicesNameHandler("Restart", service.ServicesService.Restart),

	// ObjectStorage operations
	"quicbaas.ObjectStorage/PutObject":          handleObjPutObject,
	"quicbaas.ObjectStorage/GetObject":          handleObjGetObject,
	"quicbaas.ObjectStorage/DeleteObject":       handleObjDeleteObject,
	"quicbaas.ObjectStorage/HeadObject":         handleObjHeadObject,
	"quicbaas.ObjectStorage/ListObjects":        handleObjListObjects,
	"quicbaas.ObjectStorage/ListByTag":          handleObjListByTag,
	"quicbaas.ObjectStorage/ListByTenant":       handleObjListByTenant,
	"quicbaas.ObjectStorage/CopyObject":         handleObjCopyObject,
	"quicbaas.ObjectStorage/ReplicateObject":    handleObjReplicateObject,
	"quicbaas.ObjectStorage/MigrateObject":      handleObjMigrateObject,
	"quicbaas.ObjectStorage/ArchiveObject":      handleObjArchiveObject,
	"quicbaas.ObjectStorage/RestoreObject":      handleObjRestoreObject,
	"quicbaas.ObjectStorage/VerifyObject":       handleObjVerifyObject,
	"quicbaas.ObjectStorage/SetObjectPolicy":    handleObjSetObjectPolicy,
	"quicbaas.ObjectStorage/GetObjectPolicy":    handleObjGetObjectPolicy,
	"quicbaas.ObjectStorage/ListBackends":       handleObjListBackends,
	"quicbaas.ObjectStorage/GetBackendHealth":   handleObjGetBackendHealth,
	"quicbaas.ObjectStorage/GetTenantUsage":     handleObjGetTenantUsage,
	"quicbaas.ObjectStorage/GetTenantQuotas":    handleObjGetTenantQuotas,
	"quicbaas.ObjectStorage/SetTenantQuotas":    handleObjSetTenantQuotas,
	"quicbaas.ObjectStorage/BatchPutObjects":    handleObjBatchPutObjects,
	"quicbaas.ObjectStorage/BatchGetObjects":    handleObjBatchGetObjects,
	"quicbaas.ObjectStorage/BatchDeleteObjects": handleObjBatchDeleteObjects,
	"quicbaas.ObjectTransfer/FetchObject":       handleTransferFetchObject,

	// Messaging service handlers
	"quicbaas.Messaging/CreateChannel":   handleMessagingCreateChannel,
	"quicbaas.Messaging/DeleteChannel":   handleMessagingDeleteChannel,
	"quicbaas.Messaging/GetChannel":      handleMessagingGetChannel,
	"quicbaas.Messaging/ListChannels":    handleMessagingListChannels,
	"quicbaas.Messaging/Subscribe":       handleMessagingSubscribe,
	"quicbaas.Messaging/Unsubscribe":     handleMessagingUnsubscribe,
	"quicbaas.Messaging/Publish":         handleMessagingPublish,
	"quicbaas.Messaging/PublishDelta":    handleMessagingPublishDelta,
	"quicbaas.Messaging/WatchChannel":    handleMessagingWatchChannel,
	"quicbaas.Messaging/GetStats":        handleMessagingGetStats,
	"quicbaas.Messaging/GetDedupStats":   handleMessagingGetDedupStats,
	"quicbaas.Messaging/GetChannelStats": handleMessagingGetChannelStats,
}

// streamHandlers maps service/method to stream handler functions for O(1) dispatch.
var streamHandlers = map[string]streamHandlerFunc{
	"quicbaas.KV/List":                           handleListStream,
	"quicbaas.KV/Watch":                          handleWatchStream,
	"quicbaas.Query/Query":                       handleQueryStream,
	"quicbaas.Query/ScanIndex":                   handleScanIndexStream,
	"quicbaas.TimeSeries/Query":                  handleTimeSeriesQueryStream,
	"quicbaas.Orchestrator/SubscribeJobEvents":   handleSubscribeJobEventsStream,
	"quicbaas.Orchestrator/InferenceStream":      handleOrchestratorInferenceStream,
	registryService + "/Watch":                   handleRegistryWatchStream,
	"quicbaas.ObjectStorage/StreamPutObject":     handleObjStreamPutObject,
	"quicbaas.ObjectStorage/StreamGetObject":     handleObjStreamGetObject,
	"quicbaas.ObjectTransfer/StreamFetchObjects": handleTransferStreamFetchObjects,
}

// New creates a new embedded transport with the given service.
func New(svc service.QuicBaaS, opts ...Option) (*Transport, error) {
	if svc == nil {
		return nil, ErrNilService
	}
	t := &Transport{
		service: svc,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(t)
		}
	}
	return t, nil
}

// Request sends a unary request and returns the response.
func (t *Transport) Request(ctx context.Context, svcName, method string, req interface{}) (interface{}, error) {
	if t.closed.Load() {
		return nil, ErrTransportClosed
	}

	key := svcName + "/" + method
	handler, ok := unaryHandlers[key]
	if !ok {
		return nil, NewUnknownMethodError(svcName, method)
	}
	// A cancelled or expired caller never reaches the service, so no
	// handler reads or writes on its behalf.
	if err := ctx.Err(); err != nil {
		return nil, classifyServiceError(svcName, method, err)
	}

	ctx, err := t.callTenant(ctx, key)
	if err != nil {
		return nil, classifyServiceError(svcName, method, err)
	}
	ctx = inProcessTenant(ctx)
	if keyAuthorizedServices[svcName] {
		ctx = inProcessPrincipal(ctx)
	}
	req, err = orchestratorRequestTenant(ctx, svcName, key, req)
	if err != nil {
		return nil, classifyServiceError(svcName, method, err)
	}
	resp, err := handler(ctx, t.service, req)
	return resp, classifyServiceError(svcName, method, err)
}

// inProcessTenant binds the tenant an embedded call acts for, under go-qrdb's
// central key (pkg/tenantctx), which every service reads.
//
// The embedded transport is the in-process path: there is no wire and no
// authenticator, and the caller is the program that composed the service
// facade. It acts for the tenant it named with transport.ContextWithTenant,
// for a tenant it already bound, and for the tenant of the identity it
// carries. Only a caller with none of these acts for the platform itself — the
// reach it has always had, now stated as an explicit system binding because
// the services no longer read an absent tenant as system (go-quicbaas#1150).
// An identity-only caller never falls through to that system binding: a
// tenant user would otherwise reach every tenant.
func inProcessTenant(ctx context.Context) context.Context {
	if _, ok := tenantctx.Lookup(ctx); ok {
		return ctx
	}
	if tenantID := transport.TenantFromContext(ctx); tenantID != "" {
		return tenantctx.WithTenant(ctx, tenantID)
	}
	if subject, ok := auth.SubjectFromContext(ctx); ok {
		if subject.TenantID == "" {
			// An authenticated subject without a tenant is never the
			// platform caller (callTenant refuses it first).
			return ctx
		}
		return tenantctx.WithTenant(ctx, subject.TenantID)
	}
	// A caller that carries only a go-qrdb identity (qrdbsdk.WithIdentity)
	// is bound to the identity's tenant, the same second source
	// tenantctx.FromContext reads; it never falls through to system.
	if identity := qrdbsdk.IdentityFromContext(ctx); identity != nil && identity.TenantID != "" {
		return tenantctx.WithTenant(ctx, identity.TenantID)
	}
	return withPlatformCaller(tenantctx.WithSystem(ctx))
}

// platformCallerKey marks the context of the in-process platform caller: the
// program that composed the service facade and called with no tenant, no
// identity and no subject at all. It is set only by inProcessTenant's
// fall-through, never from a request, so an authenticated system-tenant
// caller (a bound system tenant, a system identity or a system subject) never
// carries it.
type platformCallerKey struct{}

func withPlatformCaller(ctx context.Context) context.Context {
	return context.WithValue(ctx, platformCallerKey{}, true)
}

// isPlatformCaller reports whether ctx is the in-process platform caller's,
// the one trusted delegation a handler may honour a request-named tenant for.
func isPlatformCaller(ctx context.Context) bool {
	marked, _ := ctx.Value(platformCallerKey{}).(bool)
	return marked
}

// inProcessPrincipalID names the trusted in-process caller to the services'
// authorization checks, so a key policy can allow or deny it like any other
// principal.
const inProcessPrincipalID = "in-process"

// keyAuthorizedServices are the services whose verbs pass the per-key
// authorization gate, which refuses a request without an authenticated
// principal. Only their requests get the in-process principal: other services
// read the subject as a real user, so a synthetic one would mislead them.
var keyAuthorizedServices = map[string]bool{
	"quicbaas.Crypto": true,
	"quicbaas.KMS":    true,
}

// inProcessPrincipal binds the in-process caller's authenticated subject when
// ctx carries none. A subject the caller supplied is kept unchanged. The
// caller is a principal, not the system: key policies still apply to it.
func inProcessPrincipal(ctx context.Context) context.Context {
	if _, ok := auth.SubjectFromContext(ctx); ok {
		return ctx
	}
	return auth.SubjectIntoContext(ctx, interfaces.Subject{
		ID:            inProcessPrincipalID,
		Username:      inProcessPrincipalID,
		Authenticated: true,
	})
}

// RequestStream initiates a streaming request.
func (t *Transport) RequestStream(ctx context.Context, svcName, method string, req interface{}) (transport.Stream, error) {
	if t.closed.Load() {
		return nil, ErrTransportClosed
	}

	key := svcName + "/" + method
	handler, ok := streamHandlers[key]
	if !ok {
		return nil, NewStreamNotSupportedError(svcName, method)
	}

	ctx, err := t.callTenant(ctx, key)
	if err != nil {
		return nil, classifyServiceError(svcName, method, err)
	}
	ctx = inProcessTenant(ctx)
	req, err = orchestratorRequestTenant(ctx, svcName, key, req)
	if err != nil {
		return nil, classifyServiceError(svcName, method, err)
	}
	s := newStream(ctx, 100)

	go runStreamHandler(ctx, svcName, method, handler, t.service, req, s)

	return s, nil
}

// runStreamHandler runs handler to completion, delivers its error (if any),
// classified like a unary error, as the stream's last message, and then closes the stream. The error is
// delivered with a blocking send so a full buffer does not drop it; the
// caller's Close unblocks that send.
func runStreamHandler(ctx context.Context, svcName, method string, handler streamHandlerFunc, svc service.QuicBaaS, req interface{}, s *stream) {
	if err := handler(ctx, svc, req, s); err != nil {
		// A closed stream has no reader left to take the error.
		_ = s.deliver(classifyServiceError(svcName, method, err))
	}
	_ = s.Close()
}

// Conn returns the underlying connection (the service instance for embedded transport).
func (t *Transport) Conn() interface{} {
	return t.service
}

// Close closes the transport.
func (t *Transport) Close() error {
	t.closed.Store(true)
	return nil
}

// Healthy returns true if the transport is healthy.
func (t *Transport) Healthy() bool {
	return !t.closed.Load() && t.service != nil
}

// Service returns the underlying QuicBaaS service for direct access.
func (t *Transport) Service() service.QuicBaaS {
	return t.service
}

// Factory implements transport.Factory for embedded transport.
type Factory struct {
	service service.QuicBaaS
}

// NewFactory creates a new embedded transport factory.
func NewFactory(svc service.QuicBaaS) *Factory {
	return &Factory{service: svc}
}

// handleCapabilitiesGet answers quicbaas.Capabilities/Get with the report
// capabilities.Build makes from the embedded service, the same report every
// network transport serves. This transport always compiles its time series
// handlers and has no RAG handlers and no object transfer handlers. Its CA
// probe is the check the embedded certificate handlers make: the facade's
// Certificate service is wired.
func handleCapabilitiesGet(_ context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	if _, ok := req.(*sdkcapabilities.GetRequest); !ok {
		return nil, NewInvalidRequestTypeError(sdkcapabilities.ServiceName, sdkcapabilities.MethodGet, "*capabilities.GetRequest", typeNameOf(req))
	}
	report := capabilities.Build(svc, capabilities.Probes{
		TimeSeriesServed:     true,
		CertificateAuthority: func() bool { return svc.Certificate() != nil },
	})
	return &report, nil
}

// Create creates a new embedded transport.
func (f *Factory) Create(cfg *transport.Config) (transport.Transport, error) {
	return New(f.service)
}
