// Copyright 2026 Jeremy Hahn
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package quicbaas

import (
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/metadata"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	qrdbembedded "github.com/jeremyhahn/go-qrdb/sdk/go/transport/embedded"
	qrdbgrpc "github.com/jeremyhahn/go-qrdb/sdk/go/transport/grpc"
	qrdbmcp "github.com/jeremyhahn/go-qrdb/sdk/go/transport/mcp"
	qrdbrest "github.com/jeremyhahn/go-qrdb/sdk/go/transport/rest"
	qrdbunix "github.com/jeremyhahn/go-qrdb/sdk/go/transport/unix"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
	qbtransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	qbmcp "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

// QRDBClient is a re-export of the go-qrdb SDK Client so consumers do not
// need to import go-qrdb/sdk/go directly.
type QRDBClient = qrdbsdk.Client

// =============================================================================
// QRDB SDK Type Re-exports
// =============================================================================
//
// The following type aliases re-export go-qrdb transport interfaces so that
// QuicBaaS SDK consumers can reference QRDB types without importing
// go-qrdb/sdk/go directly.

// QRDBTransport is a re-export of the qrdb Transport interface.
type QRDBTransport = qrdbtransport.Transport

// QRDBKVClient is a re-export of the qrdb KVClient interface.
type QRDBKVClient = qrdbtransport.KVClient

// QRDBGuardedKVClient is a re-export of the qrdb GuardedKVClient interface:
// a KVClient that also offers PutIfAbsent, decided by the store.
type QRDBGuardedKVClient = qrdbtransport.GuardedKVClient

// QRDBCreateIfAbsent writes value under key only when the key is absent and
// reports whether this call wrote it. created is true when this call stored
// the value; false with a nil error means the key already existed and was
// left as it was.
//
// The decision is made atomically by the store (in its state machine), so it
// holds for every client across processes and nodes; it is never emulated by
// Exists then Put. The call takes the kv put permission and passes the same
// tenant guard as Put.
//
// kv is whatever QRDBData().KV() returns: the embedded seam, gRPC and Unix,
// with or without an auth token, all carry the store-decided call. On REST,
// QUIC and MCP the go-quicbaas server does not serve the call yet (issue
// #3064). A kv without the store-decided call yields an Unimplemented error;
// a nil kv or an empty key yields an InvalidInput error. On the embedded
// client, a context that binds conflicting tenants, or a tenant the embedded
// data service does not serve, yields a Forbidden error. All three are
// returned before any request is sent, so the call wrote nothing; only
// another error (a deadline, a cancellation, a transport failure) leaves the
// outcome unknown, and then a read of the key tells whether it holds value.
func QRDBCreateIfAbsent(ctx context.Context, kv QRDBKVClient, key string, value []byte) (created bool, err error) {
	if kv == nil {
		return false, sdkerrors.NewInvalidInput("QRDBCreateIfAbsent", "kv client is nil")
	}
	if key == "" {
		return false, sdkerrors.NewInvalidInput("QRDBCreateIfAbsent", "key is empty")
	}
	guarded, ok := kv.(QRDBGuardedKVClient)
	if !ok {
		return false, sdkerrors.NewUnimplemented("QRDBCreateIfAbsent",
			"kv client does not offer the store-decided PutIfAbsent call")
	}
	return guarded.PutIfAbsent(ctx, key, value)
}

// QRDBAdminClient is a re-export of the qrdb AdminClient interface.
type QRDBAdminClient = qrdbtransport.AdminClient

// QRDBMVCCClient is a re-export of the qrdb MVCCClient interface.
type QRDBMVCCClient = qrdbtransport.MVCCClient

// QRDBTransactionClient is a re-export of the qrdb TransactionClient interface.
type QRDBTransactionClient = qrdbtransport.TransactionClient

// QRDBAuditClient is a re-export of go-qrdb's audit service, the
// AuditClient interface (SPEC row audit-logging, #1659): events emitted
// through it land in go-qrdb's audit sink, not a QuicBaaS parallel store.
type QRDBAuditClient = qrdbtransport.AuditClient

// QRDBAuditEvent is a re-export of the qrdb AuditEvent type.
type QRDBAuditEvent = qrdbtransport.AuditEvent

// QRDBAuditFilter is a re-export of the qrdb AuditFilter type.
type QRDBAuditFilter = qrdbtransport.AuditFilter

// QRDBAuditPage is a re-export of the qrdb AuditPage type.
type QRDBAuditPage = qrdbtransport.AuditPage

// QRDBBatchClient is a re-export of the qrdb BatchClient interface.
type QRDBBatchClient = qrdbtransport.BatchClient

// QRDBWatchClient is a re-export of the qrdb WatchClient interface.
type QRDBWatchClient = qrdbtransport.WatchClient

// QRDBLeaseClient is a re-export of the qrdb LeaseClient interface.
type QRDBLeaseClient = qrdbtransport.LeaseClient

// QRDBTimeSeriesClient is a re-export of the qrdb TimeSeriesClient interface.
type QRDBTimeSeriesClient = qrdbtransport.TimeSeriesClient

// QRDBVectorClient is a re-export of the qrdb VectorClient interface.
type QRDBVectorClient = qrdbtransport.VectorClient

// QRDBUserClient is a re-export of the qrdb UserClient interface.
type QRDBUserClient = qrdbtransport.UserClient

// QRDBUser is a re-export of the qrdb User identity model.
type QRDBUser = qrdbtransport.User

// ComputeSPKIThumbprint is a re-export of qrdb's canonical mTLS identity
// algorithm (SHA-256 over SubjectPublicKeyInfo, base64url without padding).
// Consumers must call it rather than reimplement it.
var ComputeSPKIThumbprint = qrdbsdk.ComputeSPKIThumbprint

// QRDBRoleClient is a re-export of the qrdb RoleClient interface.
type QRDBRoleClient = qrdbtransport.RoleClient

// QRDBCertClient is a re-export of the qrdb CertClient interface.
type QRDBCertClient = qrdbtransport.CertClient

// QRDBBarrierClient is a re-export of the qrdb BarrierClient interface.
type QRDBBarrierClient = qrdbtransport.BarrierClient

// QRDBDatabaseClient is a re-export of the qrdb DatabaseClient interface.
type QRDBDatabaseClient = qrdbtransport.DatabaseClient

// QRDBCeremonyClient is a re-export of the qrdb CeremonyClient interface.
type QRDBCeremonyClient = qrdbtransport.CeremonyClient

// QRDBCollectionClient is a re-export of the qrdb CollectionClient interface.
type QRDBCollectionClient = qrdbtransport.CollectionClient

// QRDBCredentialClient is a re-export of the qrdb CredentialClient interface.
type QRDBCredentialClient = qrdbtransport.CredentialClient

// QRDBBackupClient is a re-export of the qrdb BackupClient interface.
type QRDBBackupClient = qrdbtransport.BackupClient

// QRDBBackupRequest is a re-export of the qrdb BackupRequest type
// (QRDBBackupClient.CreateBackup).
type QRDBBackupRequest = qrdbtransport.BackupRequest

// QRDBBackupInfo is a re-export of the qrdb BackupInfo type.
type QRDBBackupInfo = qrdbtransport.BackupInfo

// QRDBRestoreRequest is a re-export of the qrdb RestoreRequest type
// (QRDBBackupClient.RestoreBackup).
type QRDBRestoreRequest = qrdbtransport.RestoreRequest

// QRDBRestoreResult is a re-export of the qrdb RestoreResult type.
type QRDBRestoreResult = qrdbtransport.RestoreResult

// QRDBVerifyResult is a re-export of the qrdb VerifyResult type
// (QRDBBackupClient.VerifyBackup).
type QRDBVerifyResult = qrdbtransport.VerifyResult

// QRDBRebalanceClient is a re-export of the qrdb RebalanceClient interface.
type QRDBRebalanceClient = qrdbtransport.RebalanceClient

// QRDBSealStoreClient is a re-export of the qrdb SealStoreClient interface.
type QRDBSealStoreClient = qrdbtransport.SealStoreClient

// QRDBCustodianGroupClient is a re-export of the qrdb CustodianGroupClient interface.
type QRDBCustodianGroupClient = qrdbtransport.CustodianGroupClient

// QRDBShareClient is a re-export of the qrdb ShareClient interface.
type QRDBShareClient = qrdbtransport.ShareClient

// QRDBTenantClient is a re-export of the qrdb TenantClient interface.
type QRDBTenantClient = qrdbtransport.TenantClient

// QRDBDEKClient is a re-export of the qrdb DEKClient interface.
type QRDBDEKClient = qrdbtransport.DEKClient

// QRDBEmbeddingClient is a re-export of go-qrdb's EmbeddingClient interface:
// go-qrdb's embedding service (Embed, BatchEmbed, ListEmbeddingModels).
// Reach it through AI().QRDBEmbedding().
type QRDBEmbeddingClient = qrdbtransport.EmbeddingClient

// QRDBEmbedRequest is a re-export of the qrdb EmbedRequest type.
type QRDBEmbedRequest = qrdbtransport.EmbedRequest

// QRDBEmbedResponse is a re-export of the qrdb EmbedResponse type.
type QRDBEmbedResponse = qrdbtransport.EmbedResponse

// QRDBBatchEmbedRequest is a re-export of the qrdb BatchEmbedRequest type.
type QRDBBatchEmbedRequest = qrdbtransport.BatchEmbedRequest

// QRDBBatchEmbedResponse is a re-export of the qrdb BatchEmbedResponse type.
type QRDBBatchEmbedResponse = qrdbtransport.BatchEmbedResponse

// QRDBListEmbeddingModelsResponse is a re-export of the qrdb
// ListEmbeddingModelsResponse type.
type QRDBListEmbeddingModelsResponse = qrdbtransport.ListEmbeddingModelsResponse

// QRDBEmbeddingModelInfo is a re-export of the qrdb EmbeddingModelInfo type.
type QRDBEmbeddingModelInfo = qrdbtransport.EmbeddingModelInfo

// QRDBTenantDEKRequest is a re-export of the qrdb TenantDEKRequest type.
type QRDBTenantDEKRequest = qrdbtransport.TenantDEKRequest

// QRDBTenantDEKRetireRequest is a re-export of the qrdb TenantDEKRetireRequest type.
type QRDBTenantDEKRetireRequest = qrdbtransport.TenantDEKRetireRequest

// QRDBTenantDEKVersion is a re-export of the qrdb TenantDEKVersion type.
type QRDBTenantDEKVersion = qrdbtransport.TenantDEKVersion

// QRDBTenantDEKStatusResponse is a re-export of the qrdb TenantDEKStatusResponse type.
type QRDBTenantDEKStatusResponse = qrdbtransport.TenantDEKStatusResponse

// QRDBTenantDEKEncryptRequest is a re-export of the qrdb TenantDEKEncryptRequest type.
type QRDBTenantDEKEncryptRequest = qrdbtransport.TenantDEKEncryptRequest

// QRDBTenantDEKEncryptResponse is a re-export of the qrdb TenantDEKEncryptResponse type.
type QRDBTenantDEKEncryptResponse = qrdbtransport.TenantDEKEncryptResponse

// QRDBTenantDEKDecryptRequest is a re-export of the qrdb TenantDEKDecryptRequest type.
type QRDBTenantDEKDecryptRequest = qrdbtransport.TenantDEKDecryptRequest

// QRDBTenantDEKDecryptResponse is a re-export of the qrdb TenantDEKDecryptResponse type.
type QRDBTenantDEKDecryptResponse = qrdbtransport.TenantDEKDecryptResponse

// QRDBTenantDEKRewrapRequest is a re-export of the qrdb TenantDEKRewrapRequest type.
type QRDBTenantDEKRewrapRequest = qrdbtransport.TenantDEKRewrapRequest

// QRDBTenantDEKRewrapResponse is a re-export of the qrdb TenantDEKRewrapResponse type.
type QRDBTenantDEKRewrapResponse = qrdbtransport.TenantDEKRewrapResponse

// QRDBIndexClient is a re-export of the qrdb IndexClient interface.
type QRDBIndexClient = qrdbtransport.IndexClient

// QRDBDataService re-exports go-qrdb's data services: KV, batch,
// transaction, MVCC, collection and index. Each accessor returns the go-qrdb
// client itself (by alias), carried on the transport the QuicBaaS client was
// built with; go-quicbaas wraps none of them. The go-qrdb SDK client
// (*QRDBClient) satisfies it.
type QRDBDataService interface {
	KV() QRDBKVClient
	Batch() QRDBBatchClient
	Transaction() QRDBTransactionClient
	MVCC() QRDBMVCCClient
	Collections() QRDBCollectionClient
	Index() QRDBIndexClient
}

// QRDBTenantResolvingData is a QRDBDataService whose KV, batch, transaction,
// MVCC and index services resolve the tenant from the call's go-qrdb context,
// through a go-qrdb service registry (as a go-qrdb embedded transport built
// with WithServiceRegistry and scoped with WithDatabase does). Implement it
// only when that holds: QRDBData then binds the call's tenant as go-qrdb's
// tenant binding instead of refusing a call bound to a non-system tenant.
type QRDBTenantResolvingData interface {
	QRDBDataService
	// ResolvesTenantPerCall is a marker; it is never called.
	ResolvesTenantPerCall()
}

var _ QRDBDataService = (*QRDBClient)(nil)

// =============================================================================
// QRDB Seal Store Request/Response Re-exports
// =============================================================================

// QRDBSealStorePutRequest is a re-export of the qrdb SealStorePutRequest type.
type QRDBSealStorePutRequest = qrdbtransport.SealStorePutRequest

// QRDBSealStoreGetRequest is a re-export of the qrdb SealStoreGetRequest type.
type QRDBSealStoreGetRequest = qrdbtransport.SealStoreGetRequest

// QRDBSealStoreGetResponse is a re-export of the qrdb SealStoreGetResponse type.
type QRDBSealStoreGetResponse = qrdbtransport.SealStoreGetResponse

// QRDBSealStoreDeleteRequest is a re-export of the qrdb SealStoreDeleteRequest type.
type QRDBSealStoreDeleteRequest = qrdbtransport.SealStoreDeleteRequest

// QRDBSealStoreListResponse is a re-export of the qrdb SealStoreListResponse type.
type QRDBSealStoreListResponse = qrdbtransport.SealStoreListResponse

// QRDBSealStoreResealRequest is a re-export of the qrdb SealStoreResealRequest type.
type QRDBSealStoreResealRequest = qrdbtransport.SealStoreResealRequest

// QRDBSealStoreStatusResponse is a re-export of the qrdb SealStoreStatusResponse type.
type QRDBSealStoreStatusResponse = qrdbtransport.SealStoreStatusResponse

// =============================================================================
// QRDB Custodian Group Request/Response Re-exports
// =============================================================================

// QRDBCustodianGroupInfo is a re-export of the qrdb CustodianGroupInfo type.
type QRDBCustodianGroupInfo = qrdbtransport.CustodianGroupInfo

// QRDBCustodianMemberInfo is a re-export of the qrdb CustodianMemberInfo type.
type QRDBCustodianMemberInfo = qrdbtransport.CustodianMemberInfo

// QRDBCreateCustodianGroupRequest is a re-export of the qrdb CreateCustodianGroupRequest type.
type QRDBCreateCustodianGroupRequest = qrdbtransport.CreateCustodianGroupRequest

// QRDBCreateCustodianGroupResponse is a re-export of the qrdb CreateCustodianGroupResponse type.
type QRDBCreateCustodianGroupResponse = qrdbtransport.CreateCustodianGroupResponse

// QRDBGetCustodianGroupResponse is a re-export of the qrdb GetCustodianGroupResponse type.
type QRDBGetCustodianGroupResponse = qrdbtransport.GetCustodianGroupResponse

// QRDBListCustodianGroupsResponse is a re-export of the qrdb ListCustodianGroupsResponse type.
type QRDBListCustodianGroupsResponse = qrdbtransport.ListCustodianGroupsResponse

// QRDBAddCustodianMemberRequest is a re-export of the qrdb AddCustodianMemberRequest type.
type QRDBAddCustodianMemberRequest = qrdbtransport.AddCustodianMemberRequest

// QRDBAddCustodianMemberResponse is a re-export of the qrdb AddCustodianMemberResponse type.
type QRDBAddCustodianMemberResponse = qrdbtransport.AddCustodianMemberResponse

// QRDBRemoveCustodianMemberRequest is a re-export of the qrdb RemoveCustodianMemberRequest type.
type QRDBRemoveCustodianMemberRequest = qrdbtransport.RemoveCustodianMemberRequest

// QRDBDistributeSharesRequest is a re-export of the qrdb DistributeSharesRequest type.
type QRDBDistributeSharesRequest = qrdbtransport.DistributeSharesRequest

// QRDBDistributeSharesResponse is a re-export of the qrdb DistributeSharesResponse type.
type QRDBDistributeSharesResponse = qrdbtransport.DistributeSharesResponse

// =============================================================================
// QRDB Share Request/Response Re-exports
// =============================================================================

// QRDBSubmitShareRequest is a re-export of the qrdb SubmitShareRequest type.
type QRDBSubmitShareRequest = qrdbtransport.SubmitShareRequest

// QRDBSubmitShareResponse is a re-export of the qrdb SubmitShareResponse type.
type QRDBSubmitShareResponse = qrdbtransport.SubmitShareResponse

// QRDBShareInfo is a re-export of the qrdb ShareInfo type.
type QRDBShareInfo = qrdbtransport.ShareInfo

// QRDBListSharesResponse is a re-export of the qrdb ListSharesResponse type.
type QRDBListSharesResponse = qrdbtransport.ListSharesResponse

// QRDBShareCollectionStatus is a re-export of the qrdb ShareCollectionStatus type.
type QRDBShareCollectionStatus = qrdbtransport.ShareCollectionStatus

// =============================================================================
// QRDB Tenant Request/Response Re-exports
// =============================================================================

// QRDBTenantInfo is a re-export of the qrdb TenantInfo type.
type QRDBTenantInfo = qrdbtransport.TenantInfo

// QRDBCreateTenantRequest is a re-export of the qrdb CreateTenantRequest type.
type QRDBCreateTenantRequest = qrdbtransport.CreateTenantRequest

// QRDBCreateTenantResponse is a re-export of the qrdb CreateTenantResponse type.
type QRDBCreateTenantResponse = qrdbtransport.CreateTenantResponse

// QRDBGetTenantResponse is a re-export of the qrdb GetTenantResponse type.
type QRDBGetTenantResponse = qrdbtransport.GetTenantResponse

// QRDBListTenantsResponse is a re-export of the qrdb ListTenantsResponse type.
type QRDBListTenantsResponse = qrdbtransport.ListTenantsResponse

// QRDBTenantBarrierInitRequest is a re-export of the qrdb TenantBarrierInitRequest type.
type QRDBTenantBarrierInitRequest = qrdbtransport.TenantBarrierInitRequest

// QRDBTenantBarrierUnsealRequest is a re-export of the qrdb TenantBarrierUnsealRequest type.
type QRDBTenantBarrierUnsealRequest = qrdbtransport.TenantBarrierUnsealRequest

// QRDBTenantBarrierSealRequest is a re-export of the qrdb TenantBarrierSealRequest type.
type QRDBTenantBarrierSealRequest = qrdbtransport.TenantBarrierSealRequest

// QRDBTenantBarrierStatusRequest is a re-export of the qrdb TenantBarrierStatusRequest type.
type QRDBTenantBarrierStatusRequest = qrdbtransport.TenantBarrierStatusRequest

// QRDBTenantBarrierStatusResponse is a re-export of the qrdb TenantBarrierStatusResponse type.
type QRDBTenantBarrierStatusResponse = qrdbtransport.TenantBarrierStatusResponse

// QRDBTenantBarrierInitResponse is a re-export of the qrdb TenantBarrierInitResponse type.
// For the Shamir strategy it carries the generated M-of-N shares (returned
// exactly once, never persisted) plus the threshold/total.
type QRDBTenantBarrierInitResponse = qrdbtransport.TenantBarrierInitResponse

// QRDBTenantBarrierUnsealShareRequest is a re-export of the qrdb TenantBarrierUnsealShareRequest type.
type QRDBTenantBarrierUnsealShareRequest = qrdbtransport.TenantBarrierUnsealShareRequest

// QRDBTenantBarrierUnsealProgress is a re-export of the qrdb TenantBarrierUnsealProgress type.
type QRDBTenantBarrierUnsealProgress = qrdbtransport.TenantBarrierUnsealProgress

// The rest of the go-qrdb TenantClient surface (#1656): the request and
// response types of every TenantClient method, re-exported so an sdk/go
// caller can drive tenants and per-tenant barriers without importing go-qrdb.
type (
	QRDBUpdateTenantRequest              = qrdbtransport.UpdateTenantRequest
	QRDBUpdateTenantResponse             = qrdbtransport.UpdateTenantResponse
	QRDBUpdateTenantQuotasRequest        = qrdbtransport.UpdateTenantQuotasRequest
	QRDBUpdateTenantQuotasResponse       = qrdbtransport.UpdateTenantQuotasResponse
	QRDBUpdateTenantEntitlementsRequest  = qrdbtransport.UpdateTenantEntitlementsRequest
	QRDBUpdateTenantEntitlementsResponse = qrdbtransport.UpdateTenantEntitlementsResponse
	QRDBTenantQuotas                     = qrdbtransport.TenantQuotas
	QRDBTenantEntitlements               = qrdbtransport.TenantEntitlements
	QRDBListDeletedTenantsRequest        = qrdbtransport.ListDeletedTenantsRequest
	QRDBListDeletedTenantsResponse       = qrdbtransport.ListDeletedTenantsResponse
	QRDBDeletedTenant                    = qrdbtransport.DeletedTenant
	QRDBReconcileDeletedTenantsResponse  = qrdbtransport.ReconcileDeletedTenantsResponse
	QRDBTenantOfficerRegisterRequest     = qrdbtransport.TenantOfficerRegisterRequest
	QRDBTenantOfficerClaimStatusRequest  = qrdbtransport.TenantOfficerClaimStatusRequest
	QRDBTenantShareClaimBeginRequest     = qrdbtransport.TenantShareClaimBeginRequest
	QRDBTenantShareClaimCompleteRequest  = qrdbtransport.TenantShareClaimCompleteRequest
	QRDBTenantShamirSealVoteRequest      = qrdbtransport.TenantShamirSealVoteRequest
	QRDBTenantDatabaseAccessDeniedError  = qrdbtransport.TenantDatabaseAccessDeniedError
)

// =============================================================================
// QRDB Barrier Request/Response Re-exports
// =============================================================================

// QRDBBarrierInitializeRequest is a re-export of the qrdb BarrierInitializeRequest type.
type QRDBBarrierInitializeRequest = qrdbtransport.BarrierInitializeRequest

// QRDBBarrierInitializeShamirRequest is a re-export of the qrdb BarrierInitializeShamirRequest type.
type QRDBBarrierInitializeShamirRequest = qrdbtransport.BarrierInitializeShamirRequest

// QRDBBarrierInitializeShamirResponse is a re-export of the qrdb BarrierInitializeShamirResponse type.
type QRDBBarrierInitializeShamirResponse = qrdbtransport.BarrierInitializeShamirResponse

// QRDBBarrierUnsealRequest is a re-export of the qrdb BarrierUnsealRequest type.
type QRDBBarrierUnsealRequest = qrdbtransport.BarrierUnsealRequest

// QRDBBarrierUnsealShareRequest is a re-export of the qrdb BarrierUnsealShareRequest type.
type QRDBBarrierUnsealShareRequest = qrdbtransport.BarrierUnsealShareRequest

// QRDBBarrierUnsealShareResponse is a re-export of the qrdb BarrierUnsealShareResponse type.
type QRDBBarrierUnsealShareResponse = qrdbtransport.BarrierUnsealShareResponse

// QRDBBarrierStatusResponse is a re-export of the qrdb BarrierStatusResponse type.
type QRDBBarrierStatusResponse = qrdbtransport.BarrierStatusResponse

// QRDBBarrierRekeyRequest is a re-export of the qrdb BarrierRekeyRequest type.
type QRDBBarrierRekeyRequest = qrdbtransport.BarrierRekeyRequest

// QRDBBarrierRekeyResponse is a re-export of the qrdb BarrierRekeyResponse type.
type QRDBBarrierRekeyResponse = qrdbtransport.BarrierRekeyResponse

// QRDBBarrierUnsealSharesRequest is a re-export of the qrdb BarrierUnsealSharesRequest type.
type QRDBBarrierUnsealSharesRequest = qrdbtransport.BarrierUnsealSharesRequest

// QRDBBarrierGenerateRecoveryKeysRequest is a re-export of the qrdb BarrierGenerateRecoveryKeysRequest type.
type QRDBBarrierGenerateRecoveryKeysRequest = qrdbtransport.BarrierGenerateRecoveryKeysRequest

// QRDBBarrierRecoveryKeysResponse is a re-export of the qrdb BarrierRecoveryKeysResponse type.
type QRDBBarrierRecoveryKeysResponse = qrdbtransport.BarrierRecoveryKeysResponse

// QRDBBarrierRecoverWithKeysRequest is a re-export of the qrdb BarrierRecoverWithKeysRequest type.
type QRDBBarrierRecoverWithKeysRequest = qrdbtransport.BarrierRecoverWithKeysRequest

// QRDBBarrierHasRecoveryKeysResponse is a re-export of the qrdb BarrierHasRecoveryKeysResponse type.
type QRDBBarrierHasRecoveryKeysResponse = qrdbtransport.BarrierHasRecoveryKeysResponse

// QRDBBarrierGenerateRootTokenRequest is a re-export of the qrdb BarrierGenerateRootTokenRequest type.
type QRDBBarrierGenerateRootTokenRequest = qrdbtransport.BarrierGenerateRootTokenRequest

// QRDBBarrierRootTokenResponse is a re-export of the qrdb BarrierRootTokenResponse type.
type QRDBBarrierRootTokenResponse = qrdbtransport.BarrierRootTokenResponse

// QRDBBarrierEnableEncryptionRequest is a re-export of the qrdb BarrierEnableEncryptionRequest type.
type QRDBBarrierEnableEncryptionRequest = qrdbtransport.BarrierEnableEncryptionRequest

// QRDBBarrierEnableEncryptionResponse is a re-export of the qrdb BarrierEnableEncryptionResponse type.
type QRDBBarrierEnableEncryptionResponse = qrdbtransport.BarrierEnableEncryptionResponse

// =============================================================================
// QRDB Security Officer / Share-Claim Request/Response Re-exports
// =============================================================================

// QRDBOfficerRegisterRequest is a re-export of the qrdb OfficerRegisterRequest type.
type QRDBOfficerRegisterRequest = qrdbtransport.OfficerRegisterRequest

// QRDBOfficerRegisterResponse is a re-export of the qrdb OfficerRegisterResponse type.
type QRDBOfficerRegisterResponse = qrdbtransport.OfficerRegisterResponse

// QRDBOfficerStatus is a re-export of the qrdb OfficerStatus type.
type QRDBOfficerStatus = qrdbtransport.OfficerStatus

// QRDBShareClaimBeginRequest is a re-export of the qrdb ShareClaimBeginRequest type.
type QRDBShareClaimBeginRequest = qrdbtransport.ShareClaimBeginRequest

// QRDBShareClaimBeginResponse is a re-export of the qrdb ShareClaimBeginResponse type.
type QRDBShareClaimBeginResponse = qrdbtransport.ShareClaimBeginResponse

// QRDBShareClaimCompleteRequest is a re-export of the qrdb ShareClaimCompleteRequest type.
type QRDBShareClaimCompleteRequest = qrdbtransport.ShareClaimCompleteRequest

// QRDBShareClaimCompleteResponse is a re-export of the qrdb ShareClaimCompleteResponse type.
type QRDBShareClaimCompleteResponse = qrdbtransport.ShareClaimCompleteResponse

// QRDBShamirSealVoteRequest is a re-export of the qrdb ShamirSealVoteRequest type.
type QRDBShamirSealVoteRequest = qrdbtransport.ShamirSealVoteRequest

// QRDBShamirSealVoteResponse is a re-export of the qrdb ShamirSealVoteResponse type.
type QRDBShamirSealVoteResponse = qrdbtransport.ShamirSealVoteResponse

// =============================================================================
// QRDB Ceremony Request/Response Re-exports
// =============================================================================

// QRDBCeremonyOfficerRequest is a re-export of the qrdb CeremonyOfficerRequest type.
type QRDBCeremonyOfficerRequest = qrdbtransport.CeremonyOfficerRequest

// QRDBCeremonyInitializeRequest is a re-export of the qrdb CeremonyInitializeRequest type.
type QRDBCeremonyInitializeRequest = qrdbtransport.CeremonyInitializeRequest

// QRDBCeremonyInitializeResponse is a re-export of the qrdb CeremonyInitializeResponse type.
type QRDBCeremonyInitializeResponse = qrdbtransport.CeremonyInitializeResponse

// QRDBCeremonyStatusResponse is a re-export of the qrdb CeremonyStatusResponse type.
type QRDBCeremonyStatusResponse = qrdbtransport.CeremonyStatusResponse

// QRDBClaimCertBeginRequest is a re-export of the qrdb ClaimCertBeginRequest type.
type QRDBClaimCertBeginRequest = qrdbtransport.ClaimCertBeginRequest

// QRDBClaimCertBeginResponse is a re-export of the qrdb ClaimCertBeginResponse type.
type QRDBClaimCertBeginResponse = qrdbtransport.ClaimCertBeginResponse

// QRDBClaimCertCompleteRequest is a re-export of the qrdb ClaimCertCompleteRequest type.
type QRDBClaimCertCompleteRequest = qrdbtransport.ClaimCertCompleteRequest

// QRDBClaimCertCompleteResponse is a re-export of the qrdb ClaimCertCompleteResponse type.
type QRDBClaimCertCompleteResponse = qrdbtransport.ClaimCertCompleteResponse

// QRDBBeginClaimShareRequest is a re-export of the qrdb
// BeginClaimShareRequest type.
type QRDBBeginClaimShareRequest = qrdbtransport.BeginClaimShareRequest

// QRDBBeginClaimShareResponse is a re-export of the qrdb
// BeginClaimShareResponse type.
type QRDBBeginClaimShareResponse = qrdbtransport.BeginClaimShareResponse

// QRDBCompleteClaimShareRequest is a re-export of the qrdb
// CompleteClaimShareRequest type.
type QRDBCompleteClaimShareRequest = qrdbtransport.CompleteClaimShareRequest

// QRDBCompleteClaimShareResponse is a re-export of the qrdb
// CompleteClaimShareResponse type.
type QRDBCompleteClaimShareResponse = qrdbtransport.CompleteClaimShareResponse

// QRDBSignCSRInitRequest is a re-export of the qrdb SignCSRInitRequest type.
type QRDBSignCSRInitRequest = qrdbtransport.SignCSRInitRequest

// QRDBSignCSRInitResponse is a re-export of the qrdb SignCSRInitResponse type.
type QRDBSignCSRInitResponse = qrdbtransport.SignCSRInitResponse

// =============================================================================
// QRDB KVStore Re-exports
// =============================================================================

// QRDBKVStore is a re-export of the qrdb KVStore interface.
type QRDBKVStore = qrdbsdk.KVStore

// =============================================================================
// QRDB DAO Re-exports
// =============================================================================

// QRDBEntity is a re-export of the qrdb Entity interface.
type QRDBEntity = qrdbsdk.Entity

// QRDBGenericDAO is a re-export of the qrdb GenericDAO interface.
type QRDBGenericDAO[E qrdbsdk.Entity] = qrdbsdk.GenericDAO[E]

// QRDBDAOOption is a re-export of the qrdb DAO Option type.
type QRDBDAOOption = qrdbsdk.DAOOption

// QRDBPageQuery is a re-export of the qrdb PageQuery type.
type QRDBPageQuery = qrdbsdk.PageQuery

// QRDBPageResult is a re-export of the qrdb PageResult type.
type QRDBPageResult[E any] = qrdbsdk.PageResult[E]

// NewDAO creates a new GenericDAO backed by the given KVStore.
func NewDAO[E qrdbsdk.Entity](store QRDBKVStore, entityType string, newEntity func() E, opts ...QRDBDAOOption) (QRDBGenericDAO[E], error) {
	return qrdbsdk.NewDAO(store, entityType, newEntity, opts...)
}

// IsDAONotFound returns true if the error indicates an entity was not found.
var IsDAONotFound = qrdbsdk.IsDAONotFound

// =============================================================================
// Database Error Re-exports
// =============================================================================
//
// DatabaseError replaces the legacy QBError name from go-qrdb, providing
// a project-neutral error type for database operations.

// DatabaseError is a structured database error with error code, operation
// context, and optional retry semantics.
type DatabaseError = qrdbsdk.DatabaseError

// DatabaseErrorCode represents a database error classification.
type DatabaseErrorCode = qrdbsdk.ErrorCode

// Database error code constants.
const (
	ErrNotFound    = qrdbsdk.ErrCodeNotFound
	ErrInternal    = qrdbsdk.ErrCodeInternal
	ErrConflict    = qrdbsdk.ErrCodeConflict
	ErrTimeout     = qrdbsdk.ErrCodeTimeout
	ErrUnavailable = qrdbsdk.ErrCodeUnavailable
)

// NewDatabaseError creates a new DatabaseError with the given code and operation.
func NewDatabaseError(code DatabaseErrorCode, op string, message string) *DatabaseError {
	return qrdbsdk.NewError(code, op, message)
}

// IsDatabaseError extracts a DatabaseError from the error chain if present.
func IsDatabaseError(err error, target **DatabaseError) bool {
	return qrdbsdk.AsError(err, target)
}

// IsDatabaseErrorCode checks if the error matches the given database error code.
func IsDatabaseErrorCode(err error, code DatabaseErrorCode) bool {
	return qrdbsdk.IsErrorCode(err, code)
}

// qrdbState holds the lazily-initialized qrdb client and any init error.
type qrdbState struct {
	once   sync.Once
	client *qrdbsdk.Client
	err    error
	// transport is the network transport buildQRDBClient built client
	// over; nil on the embedded path and for an injected client.
	// go-qrdb's Client does not expose its transport, so it is kept here
	// for the bearer client.
	transport qrdbtransport.Transport
	// bearer is a second client over transport, wrapped in
	// qrdbBearerTransport, that the cluster and membership accessors use
	// when a WithAuthToken bearer must ride gRPC metadata. It is built
	// lazily and never closed itself: closing client closes transport.
	bearerOnce sync.Once
	bearer     *qrdbsdk.Client
	bearerErr  error
	// closed is set by Close; every qrdb accessor and the embedded
	// time-series readers refuse once it is.
	closed atomic.Bool
}

// errQRDBClientClosed is the error a qrdb accessor returns after Close: an
// Unavailable error, so callers can retry with a new client.
func errQRDBClientClosed() error {
	return sdkerrors.NewUnavailable("client.Close", "client is closed")
}

// qrdbClient returns the lazily-initialized QRDB SDK client. The transport is
// chosen to match the quicbaas transport type and address. After Close it
// returns errQRDBClientClosed, even when the client was built before.
func (c *client) qrdbClient() (*QRDBClient, error) {
	if c.qrdb.closed.Load() {
		return nil, errQRDBClientClosed()
	}
	c.qrdb.once.Do(func() {
		c.qrdb.client, c.qrdb.err = c.buildQRDBClient()
	})
	if c.qrdb.closed.Load() {
		return nil, errQRDBClientClosed()
	}
	return c.qrdb.client, c.qrdb.err
}

// QRDBBackup returns go-qrdb's own backup service (BackupClient: create,
// list, get, delete, restore and verify backups), re-exported through the
// SDK. The QRDB client is lazily initialized on first call. It returns an
// Unimplemented error when the active QRDB transport carries no backup
// service (on the embedded transport, when QRDBEmbeddedServicers.Backup is
// nil), so a caller never receives a nil client.
//
// Durability limit: over a network transport CreateBackup is refused with
// Unimplemented, because every quicbaas node (standalone or clustered) builds
// go-qrdb's backup service without a backup sink, so a backup would live in
// memory only and not survive a restart. The pinned go-qrdb has a durable
// sink (lifecycle.Infra.BackupSink), but its sdk/go/node builders take no
// option to set it; docs/plans/1668.md tracks the wiring that lifts this
// refusal (#2829). Use the QuicBaaS backup client
// (sdk/go/client/backup) for durable backups. On the embedded transport,
// durability is that of the supplied QRDBEmbeddedServicers.Backup servicer.
//
// Authentication: over gRPC and Unix the WithAuthToken bearer rides every
// call as authorization metadata. go-qrdb's REST, QUIC and MCP backup clients
// cannot carry credentials, so over those transports a client configured with
// credentials gets Unimplemented instead of a client that would fail
// authentication.
//
// Encryption limit: the pinned go-qrdb backup service records an encryption
// type but stores backup data in plaintext and accepts any decryption key.
// Encrypted backups (an encryption type other than none, an encryption key,
// or a decryption key on restore) are refused with Unimplemented until
// go-qrdb encrypts backup data.
func (c *client) QRDBBackup() (QRDBBackupClient, error) {
	network := c.opts.embeddedQRDB == nil
	if network && !qrdbSubClientSpeaksGRPC(c.opts.transportType) &&
		(c.opts.authToken != "" || c.opts.mcpAuthToken != "" || c.opts.mcpUsername != "") {
		return nil, sdkerrors.NewUnimplemented("QRDBBackup",
			"go-qrdb's REST and MCP backup clients send no credentials; use the gRPC or Unix transport for an authenticated QRDBBackup")
	}
	qrdb, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	// The embedded transport implements BackupClient whether or not a
	// backup servicer was supplied, so qrdb.Backup() cannot tell; check the
	// servicer itself.
	if s := c.opts.embeddedQRDB; s != nil && s.Backup == nil {
		return nil, sdkerrors.NewUnimplemented("QRDBBackup",
			"the embedded QRDB transport has no backup service (QRDBEmbeddedServicers.Backup is nil)")
	}
	b := qrdb.Backup()
	if b == nil {
		return nil, sdkerrors.NewUnimplemented("QRDBBackup",
			"the QRDB transport does not provide the backup service")
	}
	if network {
		if c.opts.authToken != "" {
			b = &qrdbBearerBackupClient{inner: b, bearer: "Bearer " + c.opts.authToken}
		}
		return plaintextOnlyBackupClient{QRDBBackupClient: b, noDurableSink: true}, nil
	}
	return plaintextOnlyBackupClient{QRDBBackupClient: b}, nil
}

// QRDBCluster returns go-qrdb's cluster membership and rebalance clients,
// re-exported through the SDK's qrdbcluster package. The QRDB client is
// lazily initialized on first call, and after Close the call returns the
// closed error.
//
// Transport rules:
//   - gRPC and Unix: the WithAuthToken bearer rides every call, WatchMembership
//     polls included, as authorization metadata.
//   - REST and QUIC: the REST transport's QRDBClusterClient, whose requests
//     carry the transport's bearer. MCP: the MCP transport's
//     QRDBClusterClient, whose tool calls carry the MCP token only: a client with
//     a password and no token is refused before anything is sent. Both serve
//     Membership and Rebalance on the transport's own session; their Members carry no APIEndpoints (go-qrdb
//     serves no endpoint registry over REST or MCP), so LeaderEndpoint
//     answers LeaderEndpointUnknownError for an elected leader.
//   - A client with credentials whose transport is none of these (it holds
//     no REST or MCP transport) gets Unimplemented, because go-qrdb's own
//     REST and MCP sub-clients would send the calls without them.
//   - Embedded: Membership uses the supplied Admin servicer. Rebalance is nil
//     unless QRDBEmbeddedServicers.Rebalance is set.
//
// On any transport, Rebalance is nil when the transport has no rebalance
// service.
func (c *client) QRDBCluster() (*qrdbcluster.Clients, error) {
	network := c.opts.embeddedQRDB == nil
	// REST and QUIC (the REST transport) and MCP: the SDK's own cluster
	// client on the transport's authenticated session. It follows the
	// transport the client holds, as qrdbAudit does.
	if network {
		if rt, ok := c.transport.(interface {
			QRDBCluster() *rest.QRDBClusterClient
		}); ok {
			cl := rt.QRDBCluster()
			return &qrdbcluster.Clients{Membership: cl, Rebalance: cl}, nil
		}
		if mt, ok := c.transport.(*qbmcp.Transport); ok {
			cl := mt.QRDBCluster()
			return &qrdbcluster.Clients{Membership: cl, Rebalance: cl}, nil
		}
		if !qrdbSubClientSpeaksGRPC(c.opts.transportType) &&
			(c.opts.authToken != "" || c.opts.mcpAuthToken != "" || c.opts.mcpUsername != "") {
			return nil, sdkerrors.NewUnimplemented("QRDBCluster",
				"the client holds no REST or MCP transport to carry its credentials; go-qrdb's own REST and MCP cluster clients send none")
		}
	}
	qrdb, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	var decorate func(context.Context) context.Context
	if network && c.opts.authToken != "" {
		bearer := "Bearer " + c.opts.authToken
		decorate = func(ctx context.Context) context.Context {
			return metadata.AppendToOutgoingContext(ctx, "authorization", bearer)
		}
	}
	cl, err := qrdbcluster.New(qrdb, decorate)
	if err != nil {
		return nil, err
	}
	if !network && c.opts.embeddedQRDB.Rebalance == nil {
		// The embedded transport implements RebalanceClient, but without
		// QRDBEmbeddedServicers.Rebalance every call would fail with a
		// nil-service error. Report it as absent.
		cl.Rebalance = nil
	}
	return cl, nil
}

// plaintextOnlyBackupClient wraps go-qrdb's BackupClient and refuses the
// encryption options the pinned go-qrdb backup service does not apply: it
// stores backup data in plaintext whatever encryption is requested and
// restores with any non-empty decryption key. With noDurableSink set (every
// network transport) it also refuses CreateBackup outright, because a
// quicbaas node's go-qrdb backup service keeps backups in memory only. The
// other methods pass through.
type plaintextOnlyBackupClient struct {
	QRDBBackupClient
	noDurableSink bool
}

const backupNotDurable = "a quicbaas node's go-qrdb backup service keeps backups in memory only " +
	"(the pinned go-qrdb node takes no backup sink), so the backup would not survive a restart; " +
	"use the QuicBaaS backup client (sdk/go/client/backup) for durable backups"

const backupEncryptionUnsupported = "the pinned go-qrdb backup service does not encrypt backups, " +
	"so encryption and decryption keys are refused"

// CreateBackup refuses a request that asks for encryption before it reaches
// the backup service. A nil request is passed through unchanged.
func (p plaintextOnlyBackupClient) CreateBackup(ctx context.Context, req *QRDBBackupRequest) (*QRDBBackupInfo, error) {
	if p.noDurableSink {
		return nil, sdkerrors.NewUnimplemented("QRDBBackup.CreateBackup", backupNotDurable)
	}
	if req != nil && ((req.Encryption != "" && req.Encryption != qrdbtransport.EncryptionNone) || len(req.EncryptionKey) > 0) {
		return nil, sdkerrors.NewUnimplemented("QRDBBackup.CreateBackup", backupEncryptionUnsupported)
	}
	return p.QRDBBackupClient.CreateBackup(ctx, req)
}

// RestoreBackup refuses a request carrying a decryption key before it
// reaches the backup service. A nil request is passed through unchanged.
func (p plaintextOnlyBackupClient) RestoreBackup(ctx context.Context, req *QRDBRestoreRequest) (*QRDBRestoreResult, error) {
	if req != nil && len(req.DecryptionKey) > 0 {
		return nil, sdkerrors.NewUnimplemented("QRDBBackup.RestoreBackup", backupEncryptionUnsupported)
	}
	return p.QRDBBackupClient.RestoreBackup(ctx, req)
}

// closeQRDB closes the qrdb sub-client this client built, and makes any later
// qrdbClient call fail, so Close and a first QRDBData call cannot race into a
// client that is never closed. The embedded sub-client's transport only marks
// itself closed; the servicers and node the caller passed in stay open. It
// also marks the client closed for the embedded time-series readers.
func (c *client) closeQRDB() error {
	c.qrdb.closed.Store(true)
	c.qrdb.once.Do(func() {
		c.qrdb.err = errQRDBClientClosed()
	})
	if c.qrdb.client == nil {
		return nil
	}
	return c.qrdb.client.Close()
}

// buildQRDBClient constructs the qrdb transport and client from the
// existing clientOptions.
//
// Dispatch order:
//  1. If WithEmbeddedQRDB has installed qrdb servicers, the qrdb sub-client
//     is built over the in-process qrdb embedded transport regardless of
//     the quicbaas transport selection. This is the path quicbaasd takes
//     when it composes itself with WithEmbedded(facade) + WithEmbeddedQRDB:
//     the quicbaas surface talks to the in-process facade, the qrdb surface
//     talks to the in-process qrdb services, and no network listener is
//     required.
//  2. If the quicbaas transport is TransportEmbedded but no qrdb servicers
//     have been installed, the qrdb sub-client cannot fall through to the
//     network (there is no listener) — return an explicit configuration
//     error so callers see the missing wiring immediately.
//  3. Otherwise, the qrdb transport is constructed against the configured
//     address. The transport's Connect method is invoked to perform the
//     underlying handshake; we swallow the QRDB-level Health-RPC mismatch
//     ("health check failed") because QuicBaaS does not export that RPC
//     even though every other RPC works against the same connection.
func (c *client) buildQRDBClient() (*qrdbsdk.Client, error) {
	// Embedded qrdb: dispatch in-process whenever servicers have been
	// supplied, regardless of the quicbaas transport selection.
	if c.opts.embeddedQRDB != nil {
		return c.buildQRDBEmbeddedClient()
	}
	// TransportEmbedded without qrdb servicers cannot dial — fail fast
	// with a helpful error so callers know to add WithEmbeddedQRDB(...).
	if c.opts.transportType == TransportEmbedded {
		return nil, sdkerrors.NewInvalidInput("buildQRDBClient",
			"TransportEmbedded requires WithEmbeddedQRDB(...) — the qrdb sub-client cannot fall through to a network address without an in-process servicer set")
	}

	t, err := c.buildQRDBTransport()
	if err != nil {
		return nil, err
	}
	// QRDB transports are lazy — they construct without dialing. Call
	// Connect now so the underlying gRPC/QUIC client is ready before
	// any qrdbsdk operation (e.g. Barrier/SealStore) tries to use it.
	// Without this, the first call panics with a nil-pointer dereference
	// inside the transport.
	//
	// qrdb's Connect performs a health check via the QRDBService.Health
	// RPC. QuicBaaS does not export that RPC, so the health check fails
	// even though the connection itself is healthy and other RPCs (like
	// BarrierStatus) work. We swallow that one specific error so the SDK
	// stays usable.
	connectCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if connErr := t.Connect(connectCtx); connErr != nil {
		if !strings.Contains(connErr.Error(), "health check failed") {
			return nil, connErr
		}
	}
	qc, err := qrdbsdk.NewClient(t)
	if err != nil {
		return nil, err
	}
	c.qrdb.transport = t
	return qc, nil
}

// qrdbBearerClient returns the qrdb client whose every call carries the
// WithAuthToken bearer as gRPC authorization metadata, built once over the
// main client's transport. Only the gRPC and Unix sub-clients may use it.
func (c *client) qrdbBearerClient(op string) (*QRDBClient, error) {
	if _, err := c.qrdbClient(); err != nil {
		return nil, err
	}
	c.qrdb.bearerOnce.Do(func() {
		if c.qrdb.transport == nil {
			c.qrdb.bearerErr = sdkerrors.NewInvalidInput(op,
				"the qrdb sub-client has no network transport to carry the WithAuthToken bearer")
			return
		}
		c.qrdb.bearer, c.qrdb.bearerErr = qrdbsdk.NewClient(&qrdbBearerTransport{
			inner:  c.qrdb.transport,
			bearer: "Bearer " + c.opts.authToken,
		})
	})
	return c.qrdb.bearer, c.qrdb.bearerErr
}

// buildQRDBTransport constructs the go-qrdb transport that matches the active
// quicbaas transport selection and TLS posture.
//
// The Unix selection has a TLS subtlety: quicbaasd serves its Unix socket
// with the *same* TLS-credentialed gRPC server it uses for TCP (see
// pkg/server/lifecycle.go startUnixSocketListener), so a client must speak
// TLS over the socket. go-qrdb's dedicated unix transport, however, dials
// with insecure credentials by design (Unix sockets give kernel-level
// isolation) — that mismatch produces "error reading server preface: EOF".
//
// To match quicbaasd without weakening the standalone-qrdb unix path, when a
// TLS config is present we route the qrdb unix sub-client through go-qrdb's
// gRPC transport pointed at a "unix://<socket>" target. go-qrdb's gRPC
// transport leaves the unix:// scheme intact for gRPC's unix name resolver
// and dials with TLS credentials whenever a TLSConfig is set — exactly what
// the quicbaas-native unix transport already does. Only when no TLS config is
// available (standalone/dev) do we fall back to go-qrdb's insecure unix
// transport.
//
// The REST and MCP selections have a URL subtlety. Every other qrdb transport
// dials a bare "host:port", but go-qrdb's REST transport concatenates its
// request path straight onto the configured address and its MCP transport
// hands the address to a Streamable HTTP client — both need a
// scheme-qualified URL. Passing the quicbaas address through verbatim made
// every qrdb REST call die in url.Parse before a request was sent
// ("first path segment in URL cannot contain colon", go-quicbaas#405), and
// left MCP dialing an unparseable endpoint. Both selections normalize through
// the same helpers the quicbaas-native REST/MCP transports use, so one
// address spelling works across every transport.
func (c *client) buildQRDBTransport() (qrdbtransport.Transport, error) {
	tlsConfigured := c.opts.tlsEnabled && c.opts.tlsConfig != nil

	buildOpts := func(address string) []qrdbtransport.Option {
		opts := []qrdbtransport.Option{qrdbtransport.WithAddress(address)}
		if tlsConfigured {
			// A clone: go-qrdb's HTTP/2 transports let net/http add "h2"
			// to the config they hold, and the caller's config must not
			// change under the SDK's other transports (go-quicbaas#1734).
			opts = append(opts, qrdbtransport.WithTLSConfig(c.opts.tlsConfig.Clone()))
		}
		if c.opts.timeout > 0 {
			opts = append(opts, qrdbtransport.WithTimeout(c.opts.timeout))
		}
		return opts
	}

	address := qrdbSubClientAddress(c.opts.transportType, c.address, tlsConfigured)

	switch c.opts.transportType {
	case TransportREST, TransportQUIC:
		// quicbaas's QUIC transport is its REST transport over HTTP/3 on
		// the REST port, and the node serves no native qrdb-quic listener:
		// go-qrdb's QUIC transport offers wire.ProtocolV2 and is refused
		// ("tls: no application protocol", go-quicbaas#2533). The QUIC
		// selection reaches the same qrdb REST API at the same origin.
		// Barrier verbs go over HTTP/3 through the SDK transport
		// (Security().Barrier()); the other QRDB verb groups still use
		// go-qrdb's REST transport over TCP until go-qrdb's REST transport
		// accepts an HTTP/3 client (#2533).
		return qrdbrest.New(buildOpts(address)...)
	case TransportUnix:
		return c.buildQRDBUnixTransport()
	case TransportMCP:
		return qrdbmcp.New(buildOpts(address)...)
	default:
		return qrdbgrpc.New(buildOpts(address)...)
	}
}

// qrdbSubClientAddress returns the address the go-qrdb sub-client transport
// dials for the active quicbaas transport selection.
//
// gRPC dials a bare "host:port" and must not be handed a scheme. REST and
// QUIC need a scheme-qualified origin because both use go-qrdb's REST
// transport, which concatenates its request path onto the address: a
// quicbaasd node serves REST and HTTP/3 on its QUIC port and never offers
// go-qrdb's frame-protocol ALPN (go-quicbaas#2554). MCP needs the full
// Streamable HTTP endpoint URL, path included. Unix is resolved separately by
// buildQRDBUnixTransport, which chooses between the gRPC and unix transports
// on TLS posture, so it keeps the socket path verbatim here.
//
// QUIC always uses TLS, even for an explicit http:// address: the leading
// http:// is stripped so the origin is always https://, and a secret-bearing
// call such as BarrierUnseal never goes out as plaintext HTTP.
func qrdbSubClientAddress(transportType TransportType, address string, tlsConfigured bool) string {
	switch transportType {
	case TransportREST:
		return qbtransport.HTTPBaseURL(address, tlsConfigured)
	case TransportQUIC:
		if len(address) >= len("http://") && strings.EqualFold(address[:len("http://")], "http://") {
			address = address[len("http://"):]
		}
		return qbtransport.HTTPBaseURL(address, true)
	case TransportMCP:
		return qbtransport.HTTPEndpoint(address, tlsConfigured, qbmcp.MCPEndpointPath)
	default:
		return address
	}
}

// buildQRDBUnixTransport builds the qrdb sub-client transport for the Unix
// socket. When a TLS config is configured (the quicbaasd case), it dials the
// socket over go-qrdb's gRPC transport with TLS so it matches quicbaasd's TLS
// Unix listener. Without TLS it uses go-qrdb's native insecure unix transport,
// preserving standalone-qrdb behavior.
func (c *client) buildQRDBUnixTransport() (qrdbtransport.Transport, error) {
	socketPath := c.opts.unixSocketPath
	if socketPath == "" {
		socketPath = c.address
	}

	if c.opts.tlsEnabled && c.opts.tlsConfig != nil {
		opts := []qrdbtransport.Option{
			qrdbtransport.WithAddress(unixGRPCTarget(socketPath)),
			qrdbtransport.WithTLSConfig(c.opts.tlsConfig.Clone()),
		}
		if c.opts.timeout > 0 {
			opts = append(opts, qrdbtransport.WithTimeout(c.opts.timeout))
		}
		return qrdbgrpc.New(opts...)
	}

	opts := []qrdbtransport.Option{qrdbtransport.WithAddress(socketPath)}
	if c.opts.timeout > 0 {
		opts = append(opts, qrdbtransport.WithTimeout(c.opts.timeout))
	}
	return qrdbunix.New(opts...)
}

// unixGRPCTarget normalizes a Unix socket path into a gRPC dial target the
// go-qrdb gRPC transport accepts. The transport strips http(s):// schemes but
// leaves unix:// intact for gRPC's unix name resolver, so a "unix://<path>"
// target dials the socket directly. Paths that already carry a unix scheme are
// returned unchanged.
func unixGRPCTarget(socketPath string) string {
	if strings.HasPrefix(socketPath, "unix://") || strings.HasPrefix(socketPath, "unix:") {
		return socketPath
	}
	return "unix://" + socketPath
}

// buildQRDBEmbeddedClient builds the qrdb SDK client over the in-process
// embedded transport using the servicers supplied via WithEmbeddedQRDB.
// Returns a typed configuration error when the option has not been set.
//
// Optional servicers (Barrier, Ceremony, Credential, Tenant, etc.) are
// installed via the qrdb embedded transport's functional options when
// non-nil; calls against an absent servicer return a NilServiceError from
// the qrdb embedded transport itself.
func (c *client) buildQRDBEmbeddedClient() (*qrdbsdk.Client, error) {
	if c.opts.embeddedQRDB == nil {
		return nil, sdkerrors.NewInvalidInput("buildQRDBEmbeddedClient",
			"TransportEmbedded requires WithEmbeddedQRDB(...) — pass qrdb servicers to enable in-process dispatch")
	}
	s := c.opts.embeddedQRDB
	if s.KV == nil || s.Admin == nil {
		return nil, sdkerrors.NewInvalidInput("buildQRDBEmbeddedClient",
			"WithEmbeddedQRDB requires non-nil KV and Admin servicers")
	}

	var embOpts []qrdbembedded.Option
	if s.Barrier != nil {
		embOpts = append(embOpts, qrdbembedded.WithBarrierService(s.Barrier))
	}
	if s.Ceremony != nil {
		embOpts = append(embOpts, qrdbembedded.WithCeremonyService(s.Ceremony))
	}
	if s.CeremonyCA != nil {
		embOpts = append(embOpts, qrdbembedded.WithCeremonyCA(s.CeremonyCA))
	}
	if s.Credential != nil {
		embOpts = append(embOpts, qrdbembedded.WithCredentialService(s.Credential))
	}
	if s.DEK != nil {
		embOpts = append(embOpts, qrdbembedded.WithDEKService(s.DEK))
	}
	if s.Tenant != nil {
		embOpts = append(embOpts, qrdbembedded.WithTenantService(s.Tenant))
	}
	if s.CustodianGroup != nil {
		embOpts = append(embOpts, qrdbembedded.WithCustodianGroupService(s.CustodianGroup))
	}
	if s.Share != nil {
		embOpts = append(embOpts, qrdbembedded.WithShareService(s.Share))
	}
	if s.AuthFactor != nil {
		embOpts = append(embOpts, qrdbembedded.WithAuthFactorService(s.AuthFactor))
	}
	if s.UserAuthFactor != nil {
		embOpts = append(embOpts, qrdbembedded.WithUserAuthFactorService(s.UserAuthFactor))
	}
	if s.User != nil {
		embOpts = append(embOpts, qrdbembedded.WithUserService(s.User))
	}
	if s.Role != nil {
		embOpts = append(embOpts, qrdbembedded.WithRoleService(s.Role))
	}
	if s.Embedding != nil {
		embOpts = append(embOpts, qrdbembedded.WithEmbeddingService(s.Embedding))
	}
	if s.Backup != nil {
		embOpts = append(embOpts, qrdbembedded.WithBackupService(s.Backup))
	}
	if s.RAG != nil {
		embOpts = append(embOpts, qrdbembedded.WithRAGService(s.RAG))
	}
	if s.TimeSeries != nil {
		embOpts = append(embOpts, qrdbembedded.WithTimeSeriesService(s.TimeSeries))
	}
	if s.Vector != nil {
		embOpts = append(embOpts, qrdbembedded.WithVectorService(s.Vector))
	}
	if s.Audit != nil {
		embOpts = append(embOpts, qrdbembedded.WithAuditLogger(s.Audit))
	}
	if s.Rebalance != nil {
		embOpts = append(embOpts, qrdbembedded.WithRebalanceService(s.Rebalance))
	}
	if s.Lease != nil {
		embOpts = append(embOpts, qrdbembedded.WithLeaseService(s.Lease))
	}
	if s.Watch != nil {
		embOpts = append(embOpts, qrdbembedded.WithWatchService(s.Watch))
	}
	if s.MVCC != nil {
		embOpts = append(embOpts, qrdbembedded.WithMVCCService(s.MVCC))
	}

	t, err := qrdbembedded.New(s.KV, s.Admin, embOpts...)
	if err != nil {
		return nil, err
	}
	// Connect is a no-op for the qrdb embedded transport; skip it. The
	// network-transport Connect-with-health-check workaround does not
	// apply here because the embedded transport never dials anything.
	return qrdbsdk.NewClient(t)
}

// DataStore returns a KVStore suitable for constructing DAOs.
// Uses the QRDB transport layer.
func (c *client) DataStore() (QRDBKVStore, error) {
	qrdb, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	return qrdb.KVStore(), nil
}

// qrdbEmbedding returns go-qrdb's embedding service client. Over REST and
// QUIC the quicbaas transport carries the call (QUIC on its HTTP/3 client), so
// the platform bearer is sent; on the other transports it comes from the qrdb sub-client. Over gRPC and Unix the
// configured bearer rides each call as authorization metadata; with no token
// set, go-qrdb's own client is returned. It errors when the qrdb client cannot
// be built, or when the active qrdb transport has no embedding surface.
func (c *client) qrdbEmbedding() (QRDBEmbeddingClient, error) {
	if rt, ok := c.transport.(interface {
		QRDBEmbedding() *rest.QRDBEmbeddingClient
	}); ok && (c.opts == nil || (c.opts.embeddedQRDB == nil && (c.opts.transportType == TransportREST || c.opts.transportType == TransportQUIC))) {
		return rt.QRDBEmbedding(), nil
	}
	if mt, ok := c.transport.(*qbmcp.Transport); ok && (c.opts == nil || (c.opts.embeddedQRDB == nil && c.opts.transportType == TransportMCP)) {
		return mt.QRDBEmbedding(), nil
	}
	qrdb, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	if qrdb == nil {
		return nil, sdkerrors.NewUnavailable("qrdbEmbedding", "the qrdb client is not configured")
	}
	ec := qrdb.Embedding()
	if ec == nil {
		return nil, sdkerrors.NewUnavailable("qrdbEmbedding", "the qrdb transport does not serve the embedding service")
	}
	if c.opts != nil && c.opts.embeddedQRDB == nil && c.opts.authToken != "" && qrdbSubClientSpeaksGRPC(c.opts.transportType) {
		return &qrdbBearerEmbeddingClient{inner: ec, bearer: "Bearer " + c.opts.authToken}, nil
	}
	return ec, nil
}

// qrdbMissingCredentialSeam names the go-qrdb seam whose absence makes
// QRDBData refuse an authenticated REST, QUIC or MCP client: the SDK's
// transport.Config, and the REST, QUIC and MCP transports built from it, take
// no bearer, header or credential. It is a stable substring of that error.
const qrdbMissingCredentialSeam = "no transport credential option"

// qrdbSeamlessTransportVersion is the pinned go-qrdb release whose REST, QUIC
// and MCP SDK transports lack the credential seam.
const qrdbSeamlessTransportVersion = "v0.30.1-alpha"

// QRDBData returns go-qrdb's data services through a go-qrdb SDK client.
//
// Embedded: when the client carries QRDBEmbeddedServicers.Data, it serves
// the calls, so every data service reaches the node; otherwise this client's
// own go-qrdb client does. With the CLI's embedded wiring, an embedded write
// and a network read of the same key meet in one keyspace. The tenant of a
// call comes from go-qrdb's ContextWithTenant, this SDK's
// transport.ContextWithTenant, or the tenant of the authenticated identity
// go-qrdb's WithIdentity carries; a context naming two different tenants, or
// an authenticated identity without a tenant, is refused (Forbidden) on
// every path.
//
//   - A Data service that implements QRDBTenantResolvingData (the CLI's
//     embedded node does: its data services resolve the tenant per call
//     through the node's service registry) serves a KV, batch, transaction,
//     MVCC or index call bound to a tenant from that tenant's keyspace: the
//     tenant is bound as go-qrdb's binding. An unbound call is the system
//     tenant's.
//   - Any other Data service, and this client's own go-qrdb client, cannot be
//     told apart from a system-tenant client, so a KV, batch, transaction,
//     MVCC or index call bound to a non-system tenant is refused (Forbidden)
//     rather than served from the system keyspace.
//   - Collections resolve (tenant, database) through the registry on every
//     path, with a tenant bound by transport.ContextWithTenant or carried by
//     the authenticated identity bound as go-qrdb's binding.
//
// gRPC and Unix: a client configured with WithAuthToken sends the token as
// "authorization: Bearer <token>" metadata on every data call. REST, QUIC
// and MCP: go-qrdb v0.30.1-alpha's SDK transports have no transport
// credential option, so a client with an auth token gets an Unimplemented
// error rather than unauthenticated data calls. MCP: a client configured with
// WithMCPAuthToken or WithMCPCredentials gets the same Unimplemented error.
// These stay refused until go-qrdb's SDK transports take a credential option.
//
// The qrdb connection this opens is released by the parent client's Close;
// after Close, QRDBData returns an error. A caller-supplied node client
// (QRDBEmbeddedServicers.Data) stays the caller's and is not closed.
func (c *client) QRDBData() (QRDBDataService, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return nil, sdkerrors.NewUnavailable("QRDBData", "the client is closed")
	}
	if s := c.opts.embeddedQRDB; s != nil {
		data := s.Data
		if data == nil {
			qrdb, err := c.qrdbClient()
			if err != nil {
				return nil, err
			}
			data = qrdb
		}
		prepare := refuseTenantBoundQRDBCall
		if _, ok := data.(QRDBTenantResolvingData); ok {
			prepare = bindQRDBCallTenant
		}
		return &preparedQRDBData{inner: data, prepare: prepare, prepareCollections: scopeQRDBCollectionsTenant}, nil
	}
	if c.opts.authToken != "" {
		switch c.opts.transportType {
		case TransportREST, TransportQUIC, TransportMCP:
			return nil, sdkerrors.NewUnimplemented("QRDBData",
				"go-qrdb "+qrdbSeamlessTransportVersion+"'s REST, QUIC and MCP SDK transports have "+qrdbMissingCredentialSeam+
					", so the client's bearer token cannot reach the node; the call is refused rather than sent unauthenticated: use the gRPC or Unix transport for authenticated data calls")
		}
	}
	if c.opts.transportType == TransportMCP &&
		(c.opts.mcpAuthToken != "" || c.opts.mcpUsername != "" || c.opts.mcpPassword != "") {
		return nil, sdkerrors.NewUnimplemented("QRDBData",
			"go-qrdb "+qrdbSeamlessTransportVersion+"'s MCP SDK transport has "+qrdbMissingCredentialSeam+
				", so the client's MCP credentials cannot reach the node; the call is refused rather than sent unauthenticated: use the gRPC or Unix transport for authenticated data calls")
	}
	qrdb, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	if c.opts.authToken == "" {
		return qrdb, nil
	}
	bearer := withQRDBBearer(c.opts.authToken)
	return &preparedQRDBData{inner: qrdb, prepare: bearer, prepareCollections: bearer}, nil
}

// qrdbCallTenant reads the tenant a data call's context binds, through
// go-qrdb's ContextWithTenant, this SDK's transport.ContextWithTenant, or the
// tenant of the authenticated identity go-qrdb's WithIdentity carries (the
// same sources pkg/tenantctx.FromContext reads on the server). bound is false
// when none is set. Two sources that name different tenants are refused as
// Forbidden rather than one silently winning; otherwise the first set source
// wins, in the order go-qrdb binding, SDK binding, identity. An authenticated
// identity with no tenant and no explicit binding is refused as Forbidden;
// only a context with no identity is the host process.
func qrdbCallTenant(ctx context.Context) (id string, bound bool, err error) {
	qrdbID, qrdbBound := qrdbsdk.TenantFromContext(ctx)
	if !qrdbBound {
		qrdbID = ""
	}
	sdkID := qbtransport.TenantFromContext(ctx)
	identityID := ""
	if identity := qrdbsdk.IdentityFromContext(ctx); identity != nil {
		identityID = identity.TenantID
	}
	sources := [...]struct{ id, from string }{
		{qrdbID, "go-qrdb binding"},
		{sdkID, "QuicBaaS SDK binding"},
		{identityID, "authenticated identity"},
	}
	first := -1
	for i, s := range sources {
		if s.id == "" {
			continue
		}
		if first < 0 {
			first = i
			continue
		}
		if s.id != sources[first].id {
			return "", false, sdkerrors.NewForbidden("QRDBData",
				"the call's context binds conflicting tenants "+sources[first].id+" ("+sources[first].from+") and "+s.id+" ("+s.from+")")
		}
	}
	if first < 0 {
		if qrdbsdk.IdentityFromContext(ctx) != nil {
			return "", false, sdkerrors.NewForbidden("QRDBData",
				"the call's authenticated identity carries no tenant")
		}
		return "", false, nil
	}
	return sources[first].id, true, nil
}

// scopeQRDBCollectionsTenant binds the tenant qrdbCallTenant resolves (from
// this SDK's transport.ContextWithTenant or the authenticated identity, when
// go-qrdb's ContextWithTenant is not already set) into go-qrdb's
// ContextWithTenant, so the embedded node's collection registry resolves the
// caller's tenant rather than the system tenant. A context binding
// conflicting tenants is refused.
func scopeQRDBCollectionsTenant(ctx context.Context) (context.Context, error) {
	id, bound, err := qrdbCallTenant(ctx)
	if err != nil {
		return nil, err
	}
	if !bound {
		return ctx, nil
	}
	if _, ok := qrdbsdk.TenantFromContext(ctx); ok {
		return ctx, nil
	}
	return qrdbsdk.ContextWithTenant(ctx, id), nil
}

// refuseTenantBoundQRDBCall refuses a data call whose context binds a tenant
// other than the system tenant, through go-qrdb's ContextWithTenant, this
// SDK's transport.ContextWithTenant or the authenticated identity's tenant
// (go-qrdb's WithIdentity): the embedded node's default-database KV,
// batch, transaction, MVCC and index services serve the system keyspace
// whatever the context names, so serving the call would let one tenant read
// and write another's (and the system's) data. Conflicting bindings are
// refused too.
// bindQRDBCallTenant is the KV, batch, transaction, MVCC and index prepare
// hook for a QRDBTenantResolvingData: a context binding conflicting tenants,
// or an authenticated identity without a tenant, is refused (Forbidden); a
// call bound to a tenant carries it as go-qrdb's tenant binding, so the data
// service resolves that tenant's keyspace; an unbound call passes unchanged.
func bindQRDBCallTenant(ctx context.Context) (context.Context, error) {
	id, bound, err := qrdbCallTenant(ctx)
	if err != nil {
		return nil, err
	}
	if !bound {
		return ctx, nil
	}
	return qrdbsdk.ContextWithTenant(ctx, id), nil
}

func refuseTenantBoundQRDBCall(ctx context.Context) (context.Context, error) {
	id, bound, err := qrdbCallTenant(ctx)
	if err != nil {
		return nil, err
	}
	if bound && id != qrdbsdk.SystemTenantID {
		return nil, sdkerrors.NewForbidden("QRDBData",
			"the embedded node's default-database data services serve the system tenant only; refusing a call bound to tenant "+id)
	}
	return ctx, nil
}

// withQRDBBearer returns a prepare hook that adds the client's bearer token
// to a call's outgoing gRPC metadata, the per-call seam go-qrdb's gRPC
// transport forwards.
func withQRDBBearer(token string) func(context.Context) (context.Context, error) {
	return func(ctx context.Context) (context.Context, error) {
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token), nil
	}
}

// preparedQRDBData runs prepare before every KV, batch, transaction, MVCC and
// index call, and prepareCollections (when set) before every collection call.
// A prepare error is returned in place of the call.
type preparedQRDBData struct {
	inner              QRDBDataService
	prepare            func(context.Context) (context.Context, error)
	prepareCollections func(context.Context) (context.Context, error)
}

var _ QRDBDataService = (*preparedQRDBData)(nil)

func (d *preparedQRDBData) KV() QRDBKVClient {
	inner := d.inner.KV()
	kv := preparedKV{inner: inner, prepare: d.prepare}
	if g, ok := inner.(qrdbtransport.GuardedKVClient); ok {
		return preparedGuardedKV{preparedKV: kv, guarded: g}
	}
	return kv
}

func (d *preparedQRDBData) Batch() QRDBBatchClient {
	return preparedBatch{inner: d.inner.Batch(), prepare: d.prepare}
}

func (d *preparedQRDBData) Transaction() QRDBTransactionClient {
	return preparedTransaction{inner: d.inner.Transaction(), prepare: d.prepare}
}

func (d *preparedQRDBData) MVCC() QRDBMVCCClient {
	return preparedMVCC{inner: d.inner.MVCC(), prepare: d.prepare}
}

func (d *preparedQRDBData) Collections() QRDBCollectionClient {
	if d.prepareCollections == nil {
		return d.inner.Collections()
	}
	return preparedCollections{inner: d.inner.Collections(), prepare: d.prepareCollections}
}

func (d *preparedQRDBData) Index() QRDBIndexClient {
	return preparedIndex{inner: d.inner.Index(), prepare: d.prepare}
}

type preparedKV struct {
	inner   QRDBKVClient
	prepare func(context.Context) (context.Context, error)
}

func (k preparedKV) Put(ctx context.Context, key string, value []byte, opts ...qrdbtransport.WriteOption) error {
	ctx, err := k.prepare(ctx)
	if err != nil {
		return err
	}
	return k.inner.Put(ctx, key, value, opts...)
}

func (k preparedKV) Get(ctx context.Context, key string, opts ...qrdbtransport.ReadOption) ([]byte, error) {
	ctx, err := k.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return k.inner.Get(ctx, key, opts...)
}

func (k preparedKV) Delete(ctx context.Context, key string, opts ...qrdbtransport.WriteOption) error {
	ctx, err := k.prepare(ctx)
	if err != nil {
		return err
	}
	return k.inner.Delete(ctx, key, opts...)
}

func (k preparedKV) List(ctx context.Context, prefix string, opts ...qrdbtransport.ReadOption) ([]string, error) {
	ctx, err := k.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return k.inner.List(ctx, prefix, opts...)
}

func (k preparedKV) Scan(ctx context.Context, prefix string, opts ...qrdbtransport.ReadOption) (map[string][]byte, error) {
	ctx, err := k.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return k.inner.Scan(ctx, prefix, opts...)
}

func (k preparedKV) Exists(ctx context.Context, key string, opts ...qrdbtransport.ReadOption) (bool, error) {
	ctx, err := k.prepare(ctx)
	if err != nil {
		return false, err
	}
	return k.inner.Exists(ctx, key, opts...)
}

// preparedGuardedKV is preparedKV over an inner client that has go-qrdb's
// guarded writes: it keeps PutIfAbsent, CompareAndDelete and CompareAndSwap,
// each prepared like the plain KV calls. QRDBData's KV returns it only when
// the inner client is a GuardedKVClient, so callers that detect the
// capability by type assertion see exactly what the inner client offers.
type preparedGuardedKV struct {
	preparedKV
	guarded qrdbtransport.GuardedKVClient
}

func (k preparedGuardedKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	ctx, err := k.prepare(ctx)
	if err != nil {
		return false, err
	}
	return k.guarded.PutIfAbsent(ctx, key, value)
}

func (k preparedGuardedKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	ctx, err := k.prepare(ctx)
	if err != nil {
		return false, err
	}
	return k.guarded.CompareAndDelete(ctx, key, expected)
}

func (k preparedGuardedKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	ctx, err := k.prepare(ctx)
	if err != nil {
		return false, err
	}
	return k.guarded.CompareAndSwap(ctx, key, expected, next)
}

type preparedBatch struct {
	inner   QRDBBatchClient
	prepare func(context.Context) (context.Context, error)
}

func (b preparedBatch) ExecuteBatch(ctx context.Context, ops []qrdbtransport.Op, opts ...qrdbtransport.WriteOption) (*qrdbtransport.BatchResponse, error) {
	ctx, err := b.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return b.inner.ExecuteBatch(ctx, ops, opts...)
}

func (b preparedBatch) ImportFile(ctx context.Context, filename string, data io.Reader, opts qrdbtransport.ImportOptions) (*qrdbtransport.ImportResult, error) {
	ctx, err := b.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return b.inner.ImportFile(ctx, filename, data, opts)
}

type preparedTransaction struct {
	inner   QRDBTransactionClient
	prepare func(context.Context) (context.Context, error)
}

func (t preparedTransaction) ExecuteTransaction(ctx context.Context, req *qrdbtransport.TransactionRequest, opts ...qrdbtransport.WriteOption) (*qrdbtransport.TransactionResponse, error) {
	ctx, err := t.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return t.inner.ExecuteTransaction(ctx, req, opts...)
}

type preparedMVCC struct {
	inner   QRDBMVCCClient
	prepare func(context.Context) (context.Context, error)
}

func (m preparedMVCC) PutWithLease(ctx context.Context, key string, value []byte, leaseID int64, opts ...qrdbtransport.WriteOption) (*qrdbtransport.MVCCKeyValue, error) {
	ctx, err := m.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return m.inner.PutWithLease(ctx, key, value, leaseID, opts...)
}

func (m preparedMVCC) GetRevision(ctx context.Context, key string, opts ...qrdbtransport.ReadOption) (*qrdbtransport.MVCCKeyValue, error) {
	ctx, err := m.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return m.inner.GetRevision(ctx, key, opts...)
}

func (m preparedMVCC) GetAtRevision(ctx context.Context, key string, revision int64, opts ...qrdbtransport.ReadOption) (*qrdbtransport.MVCCKeyValue, error) {
	ctx, err := m.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return m.inner.GetAtRevision(ctx, key, revision, opts...)
}

func (m preparedMVCC) Range(ctx context.Context, start, end []byte, rangeOpts qrdbtransport.RangeOptions, opts ...qrdbtransport.ReadOption) (*qrdbtransport.RangeResponse, error) {
	ctx, err := m.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return m.inner.Range(ctx, start, end, rangeOpts, opts...)
}

func (m preparedMVCC) Compact(ctx context.Context, revision int64) error {
	ctx, err := m.prepare(ctx)
	if err != nil {
		return err
	}
	return m.inner.Compact(ctx, revision)
}

func (m preparedMVCC) CurrentRevision(ctx context.Context) (int64, error) {
	ctx, err := m.prepare(ctx)
	if err != nil {
		return 0, err
	}
	return m.inner.CurrentRevision(ctx)
}

func (m preparedMVCC) RestoreToRevision(ctx context.Context, req *qrdbtransport.RestoreRevisionRequest) (*qrdbtransport.RestoreRevisionResult, error) {
	ctx, err := m.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return m.inner.RestoreToRevision(ctx, req)
}

type preparedIndex struct {
	inner   QRDBIndexClient
	prepare func(context.Context) (context.Context, error)
}

func (x preparedIndex) IndexCreate(ctx context.Context, name, fieldName string, config qrdbtransport.IndexConfig) error {
	ctx, err := x.prepare(ctx)
	if err != nil {
		return err
	}
	return x.inner.IndexCreate(ctx, name, fieldName, config)
}

func (x preparedIndex) IndexDrop(ctx context.Context, name string) error {
	ctx, err := x.prepare(ctx)
	if err != nil {
		return err
	}
	return x.inner.IndexDrop(ctx, name)
}

func (x preparedIndex) IndexQuery(ctx context.Context, indexName, value string) (*qrdbtransport.IndexQueryResponse, error) {
	ctx, err := x.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return x.inner.IndexQuery(ctx, indexName, value)
}

func (x preparedIndex) IndexScan(ctx context.Context, indexName string, start, end *string) (*qrdbtransport.IndexScanResponse, error) {
	ctx, err := x.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return x.inner.IndexScan(ctx, indexName, start, end)
}

func (x preparedIndex) IndexList(ctx context.Context) (*qrdbtransport.IndexListResponse, error) {
	ctx, err := x.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return x.inner.IndexList(ctx)
}

type preparedCollections struct {
	inner   QRDBCollectionClient
	prepare func(context.Context) (context.Context, error)
}

func (p preparedCollections) CreateCollection(ctx context.Context, req qrdbtransport.CreateCollectionRequest) (*qrdbtransport.CollectionInfo, error) {
	ctx, err := p.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return p.inner.CreateCollection(ctx, req)
}

func (p preparedCollections) GetCollectionInfo(ctx context.Context, database, name string) (*qrdbtransport.CollectionInfo, error) {
	ctx, err := p.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return p.inner.GetCollectionInfo(ctx, database, name)
}

func (p preparedCollections) ListCollections(ctx context.Context, database string) (*qrdbtransport.ListCollectionsResponse, error) {
	ctx, err := p.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return p.inner.ListCollections(ctx, database)
}

func (p preparedCollections) DropCollection(ctx context.Context, database, name string) error {
	ctx, err := p.prepare(ctx)
	if err != nil {
		return err
	}
	return p.inner.DropCollection(ctx, database, name)
}

func (p preparedCollections) InsertDocument(ctx context.Context, req qrdbtransport.InsertDocumentRequest) (*qrdbtransport.InsertDocumentResponse, error) {
	ctx, err := p.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return p.inner.InsertDocument(ctx, req)
}

func (p preparedCollections) GetDocument(ctx context.Context, database, collection string, id uint64) (*qrdbtransport.DocumentResponse, error) {
	ctx, err := p.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return p.inner.GetDocument(ctx, database, collection, id)
}

func (p preparedCollections) UpdateDocument(ctx context.Context, req qrdbtransport.UpdateDocumentRequest) error {
	ctx, err := p.prepare(ctx)
	if err != nil {
		return err
	}
	return p.inner.UpdateDocument(ctx, req)
}

func (p preparedCollections) DeleteDocument(ctx context.Context, database, collection string, id uint64) error {
	ctx, err := p.prepare(ctx)
	if err != nil {
		return err
	}
	return p.inner.DeleteDocument(ctx, database, collection, id)
}

func (p preparedCollections) ListDocuments(ctx context.Context, req qrdbtransport.ListDocumentsRequest) (*qrdbtransport.ListDocumentsResponse, error) {
	ctx, err := p.prepare(ctx)
	if err != nil {
		return nil, err
	}
	return p.inner.ListDocuments(ctx, req)
}

// qrdbAudit returns go-qrdb's audit service client (EmitAudit / QueryAudit)
// from the qrdb sub-client. On the embedded transport it is backed by
// QRDBEmbeddedServicers.Audit and binds the tenant named with
// transport.ContextWithTenant; network transports send the platform bearer:
// REST and QUIC through the REST transport's audit client, MCP through the
// MCP transport's, gRPC and Unix as gRPC metadata. It answers Unavailable
// when the qrdb client is not configured or its transport does not serve the
// audit service.
func (c *client) qrdbAudit() (QRDBAuditClient, error) {
	// The adapter follows the transport the client actually holds, not
	// opts.transportType: NewClientWithTransport leaves transportType at
	// its gRPC default whatever transport it is given. An embedded qrdb
	// override still wins.
	if c.opts == nil || c.opts.embeddedQRDB == nil {
		if rt, ok := c.transport.(interface {
			QRDBAudit() *rest.QRDBAuditClient
		}); ok {
			return rt.QRDBAudit(), nil
		}
		if mt, ok := c.transport.(*qbmcp.Transport); ok {
			return mt.QRDBAudit(), nil
		}
	}
	qrdb, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	if qrdb == nil {
		return nil, sdkerrors.NewUnavailable("qrdbAudit", "the qrdb client is not configured")
	}
	ac := qrdb.Audit()
	if ac == nil {
		return nil, sdkerrors.NewUnavailable("qrdbAudit", "the qrdb transport does not serve the audit service")
	}
	if c.opts != nil && c.opts.embeddedQRDB == nil && c.opts.authToken != "" && qrdbSubClientSpeaksGRPC(c.opts.transportType) {
		return &qrdbBearerAuditClient{inner: ac, bearer: "Bearer " + c.opts.authToken}, nil
	}
	if c.opts != nil && c.opts.embeddedQRDB != nil {
		return &qrdbEmbeddedTenantAuditClient{inner: ac}, nil
	}
	return ac, nil
}
