// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package main

import (
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// EmbeddedQRDBWiringError is returned when the CLI cannot construct the
// QRDBEmbeddedServicers payload needed by WithEmbeddedQRDB. The Stage
// field identifies which dependency was missing or which call failed.
type EmbeddedQRDBWiringError struct {
	Stage string
	Cause error
}

// Error implements the error interface.
func (e *EmbeddedQRDBWiringError) Error() string {
	if e.Cause == nil {
		return "embedded qrdb wiring: " + e.Stage + " unavailable"
	}
	return "embedded qrdb wiring: " + e.Stage + ": " + e.Cause.Error()
}

// Unwrap returns the underlying cause for errors.Is/As traversal.
func (e *EmbeddedQRDBWiringError) Unwrap() error {
	return e.Cause
}

// buildEmbeddedQRDBServicers assembles the QRDBEmbeddedServicers value that
// the SDK's WithEmbeddedQRDB option expects.
//
// Node path (qrdbNode is running): KV and Admin come directly from the node's
// service graph via GetQRDBKVServicer/GetQRDBAdminServicer; the node's SDK
// client provides barrier, ceremony, credential, and tenant servicers via
// its embedded transport. This path no longer relies on the former in-process
// transport (deleted) or EmbeddedTransportForShard/BaasKVAdapter/
// BaasAdminAdapter machinery.
//
// The function is safe to call only after the embedded server has been
// started — the caller must hold a valid *embeddedServer reference.
func buildEmbeddedQRDBServicers(es *embeddedServer) (quicbaas.QRDBEmbeddedServicers, error) {
	if es == nil || es.server == nil {
		return quicbaas.QRDBEmbeddedServicers{}, &EmbeddedQRDBWiringError{Stage: "embedded server"}
	}

	// Node path: use the real qrdb engine node's service graph directly.
	// The node's KV and Admin servicers are the canonical service-layer
	// implementations backed by the in-process engine. All barrier/ceremony/
	// credential operations route through the node's SDK client embedded
	// transport, with no intermediate transport layer.
	kv := es.server.GetQRDBKVServicer()
	admin := es.server.GetQRDBAdminServicer()

	if kv == nil || admin == nil {
		return quicbaas.QRDBEmbeddedServicers{}, &EmbeddedQRDBWiringError{Stage: "qrdb node services"}
	}

	servicers := quicbaas.QRDBEmbeddedServicers{
		KV:    kv,
		Admin: admin,
	}

	// QRDBData(): KV, batch, transaction, MVCC and index resolve through
	// the server's data registry for the default database, the keyspace the
	// network data RPCs use; collections resolve through the node's own
	// client. A node client without a data client would split the keyspace
	// again, so that is a wiring error. The data client's embedded transport
	// holds no resources (Close only marks it closed), so nothing closes it.
	// The nil check keeps a nil *Client out of the interface, where it
	// would not compare equal to nil.
	if nc := es.server.GetQRDBNodeClient(); nc != nil {
		dc, err := es.server.QRDBDataClient()
		if err != nil {
			return quicbaas.QRDBEmbeddedServicers{}, &EmbeddedQRDBWiringError{Stage: "qrdb data client", Cause: err}
		}
		servicers.Data = &nodeDataService{data: dc, collections: nc}
	}

	// Wire the user store and the unified-login UserAuthFactor service
	// INSTANCE from the node. Enrollment of user-login factors
	// (Security().Auth().Factors().Add) resolves the caller's subject to a
	// uint64 user id via this user store and writes the factor into THIS
	// UserAuthFactor instance — the exact store the login ceremony resolves
	// against — so an enrolled factor is immediately login-resolvable.
	if userSvc := es.server.GetQRDBUserServicer(); userSvc != nil {
		servicers.User = userSvc
	}
	if svc := es.server.GetQRDBEmbeddingServicer(); svc != nil {
		servicers.Embedding = svc
	}
	if sink := es.server.GetQRDBAuditSink(); sink != nil {
		servicers.Audit = sink
	}
	if svc := es.server.GetQRDBRAGServicer(); svc != nil {
		servicers.RAG = svc
	}
	if uafSvc := es.server.GetQRDBUserAuthFactorServicer(); uafSvc != nil {
		servicers.UserAuthFactor = uafSvc
	}
	// Wire the time-series service behind Search().QRDBTimeSeries(). The
	// server hands out a proxy that resolves the node's servicer per call,
	// so the surface comes online after Unseal instead of being captured
	// as nil here.
	servicers.TimeSeries = es.server.QRDBTimeSeriesServicer()

	// Wire the vector service behind Search().QRDBVector(), through the same
	// kind of per-call proxy.
	servicers.Vector = es.server.QRDBVectorServicer()

	// Wire the node's rebalance service behind QRDBRebalance(), and its
	// lease, watch and MVCC services, which QRDBMembership()'s manager,
	// store and advertiser use. Each is nil while the node is sealed, and
	// the SDK then refuses the accessor rather than calling a nil service.
	if svc := es.server.GetQRDBRebalanceServicer(); svc != nil {
		servicers.Rebalance = svc
	}
	if svc := es.server.GetQRDBLeaseServicer(); svc != nil {
		servicers.Lease = svc
	}
	if svc := es.server.GetQRDBWatchServicer(); svc != nil {
		servicers.Watch = svc
	}
	if svc := es.server.GetQRDBMVCCServicer(); svc != nil {
		servicers.MVCC = svc
	}

	// Wire the server's tenant servicer so the SDK's TenantMgmt() and the
	// per-tenant barrier verbs dispatch against the node's canonical tenant
	// service. The servicer is the hooked unseal router: an embedded tenant
	// unseal tells the unseal observers, which reload the tenant's stored
	// policies, and is refused for a caller that is not bound to that
	// tenant. The node's own SDK client does not register a tenant servicer
	// on its embedded transport, so it must be wired here explicitly.
	if tenantSvc := es.server.GetQRDBTenantServicer(); tenantSvc != nil {
		servicers.Tenant = tenantSvc
	}

	// Wire go-qrdb's per-tenant DEK keyring so Security().TenantDEK() is
	// served in-process by the node's own keyring service, the one its
	// network transports serve. The servicer resolves the node's keyring per
	// call, so a node sealed now serves DEK calls once it is unsealed, and
	// fails closed until then.
	servicers.DEK = es.server.QRDBDEKServicer()

	// Wire ceremony and credential services from the node's bootstrap
	// ceremony stack. These are the real services backed by the qrdb node.
	if ceremonyStack := es.server.GetCeremonyServices(); ceremonyStack != nil {
		servicers.Ceremony = ceremonyStack.Ceremony
		servicers.Credential = ceremonyStack.Credential
	}

	// Wire the REAL data-plane barrier (persistent PebbleDB-backed
	// StorageBarrier). Security().Barrier() must operate on this barrier —
	// NOT the bootstrap ceremony's ephemeral in-memory barrier.
	//
	// On the node path the barrier is exposed via GetCeremonyServices().Barrier
	// (populated from the node's seal subsystem in startService). When seal is
	// disabled, startService populates GetCeremonyServices() with the bootstrap
	// ceremony stack instead, so the embedded transport serves the SAME
	// bootstrap-window barrier as every other transport (Phase 8 parity).
	if dp := es.server.GetDataPlaneBarrierService(); dp != nil {
		servicers.Barrier = dp
	} else if ceremonyStack := es.server.GetCeremonyServices(); ceremonyStack != nil && ceremonyStack.Barrier != nil {
		servicers.Barrier = ceremonyStack.Barrier
	}

	return servicers, nil
}

// nodeDataService is QRDBData() on the embedded node: KV, batch,
// transaction, MVCC and index resolve through the server's data
// registry for the default database, the keyspace the network data
// RPCs use; collections take an explicit database and resolve through
// the node's own client.
type nodeDataService struct {
	data        *qrdbsdk.Client
	collections *qrdbsdk.Client
}

var _ quicbaas.QRDBTenantResolvingData = (*nodeDataService)(nil)

// ResolvesTenantPerCall declares that KV, batch, transaction, MVCC and index
// resolve the call's tenant, through Server.QRDBDataClient's service registry.
func (d *nodeDataService) ResolvesTenantPerCall() {}

// KV returns the data client's KV client.
func (d *nodeDataService) KV() quicbaas.QRDBKVClient { return d.data.KV() }

// Batch returns the data client's batch client.
func (d *nodeDataService) Batch() quicbaas.QRDBBatchClient { return d.data.Batch() }

// Transaction returns the data client's transaction client.
func (d *nodeDataService) Transaction() quicbaas.QRDBTransactionClient {
	return d.data.Transaction()
}

// MVCC returns the data client's MVCC client.
func (d *nodeDataService) MVCC() quicbaas.QRDBMVCCClient { return d.data.MVCC() }

// Collections returns the node client's collection client.
func (d *nodeDataService) Collections() quicbaas.QRDBCollectionClient {
	return d.collections.Collections()
}

// Index returns the data client's index client.
func (d *nodeDataService) Index() quicbaas.QRDBIndexClient { return d.data.Index() }

// embeddedQRDBOption returns the SDK option that wires the in-process qrdb
// sub-client. Returns a wrapped error when buildEmbeddedQRDBServicers
// fails so the caller can surface the wiring failure to the user instead
// of silently dropping back to a no-op qrdb client.
func embeddedQRDBOption(es *embeddedServer) (quicbaas.Option, error) {
	servicers, err := buildEmbeddedQRDBServicers(es)
	if err != nil {
		return nil, errors.Wrapf(err, errors.ErrInternal, "embeddedQRDBOption",
			"failed to build embedded qrdb servicers")
	}
	return quicbaas.WithEmbeddedQRDB(servicers), nil
}

// getServerForEmbeddedWiring is a compile-time assertion that *server.Server
// exposes the accessor surface the CLI needs. This avoids the previous
// dependency on server.NewBaasKVAdapter, server.NewBaasAdminAdapter,
// sharded.EmbeddedTransportForShard, and the legacy in-process transport.
var _ interface {
	GetQRDBKVServicer() quicbaas.QRDBKVServicer
	GetQRDBAdminServicer() quicbaas.QRDBAdminServicer
	GetQRDBUserServicer() quicbaas.QRDBUserServicer
	GetQRDBEmbeddingServicer() qrdbservice.EmbeddingServicer
	GetQRDBAuditSink() quicbaas.QRDBNodeAuditLogger
	GetQRDBRAGServicer() qrdbservice.RAGServicer
	GetQRDBUserAuthFactorServicer() quicbaas.QRDBUserAuthFactorServicer
	GetCeremonyServices() *server.CeremonyServices
	GetDataPlaneBarrierService() server.BaasBarrierService
} = (*server.Server)(nil)
