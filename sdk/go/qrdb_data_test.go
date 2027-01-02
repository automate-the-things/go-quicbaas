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

package quicbaas

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	qrdbembedded "github.com/jeremyhahn/go-qrdb/sdk/go/transport/embedded"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	qbtransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// recordingKVService is a go-qrdb KV servicer that stores what it is given,
// so a test can see a write made through QRDBData().KV() land in the
// embedded go-qrdb node's servicer.
type recordingKVService struct {
	stubKVService
	mu   sync.Mutex
	data map[string][]byte
}

func (s *recordingKVService) put(key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		s.data = map[string][]byte{}
	}
	s.data[key] = append([]byte(nil), value...)
	return nil
}

func (s *recordingKVService) get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[key]
	if !ok {
		return nil, stubErr
	}
	return v, nil
}

func (s *recordingKVService) Put(_ context.Context, key string, value []byte) error {
	return s.put(key, value)
}

func (s *recordingKVService) PutWithMode(_ context.Context, key string, value []byte, _ qrdbsdk.WriteMode) error {
	return s.put(key, value)
}

func (s *recordingKVService) Get(_ context.Context, key string) ([]byte, error) {
	return s.get(key)
}

func (s *recordingKVService) GetWithConsistency(_ context.Context, key string, _ qrdbsdk.ReadOptions) ([]byte, error) {
	return s.get(key)
}

func (s *recordingKVService) PutIfAbsent(_ context.Context, key string, value []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data[key]; ok {
		return false, nil
	}
	if s.data == nil {
		s.data = map[string][]byte{}
	}
	s.data[key] = append([]byte(nil), value...)
	return true, nil
}

// CompareAndSwap stores a copy of next only when key holds exactly expected.
func (s *recordingKVService) CompareAndSwap(_ context.Context, key string, expected, next []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if stored, ok := s.data[key]; !ok || !bytes.Equal(stored, expected) {
		return false, nil
	}
	s.data[key] = append([]byte(nil), next...)
	return true, nil
}

// CompareAndDelete removes key only when it holds exactly expected.
func (s *recordingKVService) CompareAndDelete(_ context.Context, key string, expected []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if stored, ok := s.data[key]; !ok || !bytes.Equal(stored, expected) {
		return false, nil
	}
	delete(s.data, key)
	return true, nil
}

// TestQRDBData_ReturnsGoQRDBClients proves the six data services are
// go-qrdb's own clients: each accessor of QRDBData() returns exactly what
// the go-qrdb SDK client this QuicBaaS client carries returns.
func TestQRDBData_ReturnsGoQRDBClients(t *testing.T) {
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{
		KV:    &recordingKVService{},
		Admin: stubAdminService{},
	})

	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}
	qrdb, err := c.qrdbClient()
	if err != nil {
		t.Fatalf("qrdbClient(): %v", err)
	}
	if got, ok := data.(*preparedQRDBData); !ok || got.inner != QRDBDataService(qrdb) {
		t.Fatalf("QRDBData() = %T, want the go-qrdb SDK client the QuicBaaS client carries, tenant-guarded", data)
	}

	checks := []struct {
		name string
		got  any
	}{
		{"KV", data.KV()},
		{"Batch", data.Batch()},
		{"Transaction", data.Transaction()},
		{"MVCC", data.MVCC()},
		{"Collections", data.Collections()},
		{"Index", data.Index()},
	}
	for _, ck := range checks {
		if ck.got == nil {
			t.Errorf("QRDBData().%s() is nil", ck.name)
		}
	}
}

// TestQRDBData_KVReachesEmbeddedNode proves a write and a read through
// QRDBData().KV() are served by the embedded go-qrdb node's KV servicer.
func TestQRDBData_KVReachesEmbeddedNode(t *testing.T) {
	kv := &recordingKVService{}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{
		KV:    kv,
		Admin: stubAdminService{},
	})

	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}
	ctx := context.Background()
	if err := data.KV().Put(ctx, "row1652/key", []byte("value")); err != nil {
		t.Fatalf("KV().Put: %v", err)
	}
	if got, err := kv.get("row1652/key"); err != nil || string(got) != "value" {
		t.Fatalf("servicer holds %q (err %v), want %q", got, err, "value")
	}
	got, err := data.KV().Get(ctx, "row1652/key")
	if err != nil {
		t.Fatalf("KV().Get: %v", err)
	}
	if string(got) != "value" {
		t.Fatalf("KV().Get = %q, want %q", got, "value")
	}
}

// TestQRDBData_PropagatesQRDBInitError proves QRDBData reports the go-qrdb
// client's construction error and returns no service: TransportEmbedded
// without WithEmbeddedQRDB cannot build a go-qrdb client.
func TestQRDBData_PropagatesQRDBInitError(t *testing.T) {
	c := &client{opts: defaultOptions(), address: "embedded://local"}
	c.opts.transportType = TransportEmbedded
	c.opts.embeddedQRDB = nil

	data, err := c.QRDBData()
	if err == nil {
		t.Fatal("QRDBData() returned no error for TransportEmbedded without WithEmbeddedQRDB")
	}
	if !sdkerrors.IsInvalidInput(err) || !strings.Contains(err.Error(), "WithEmbeddedQRDB") {
		t.Errorf("QRDBData() error = %v, want the go-qrdb client's WithEmbeddedQRDB construction error", err)
	}
	if data != nil {
		t.Errorf("QRDBData() = %#v alongside error %v, want a nil service", data, err)
	}
}

// The reached* servicers below stand in for the embedded node's data
// services. Each embeds its go-qrdb interface (nil) and overrides only the
// method the probe reaches, so a call landing anywhere else fails loudly
// with a nil-pointer panic.

type reachedBatchService struct {
	qrdbservice.BatchServicer
	reached bool
}

func (s *reachedBatchService) Execute(_ context.Context, ops []qrdbservice.Op) (*qrdbservice.BatchResponse, error) {
	s.reached = true
	return &qrdbservice.BatchResponse{Responses: make([]qrdbservice.OpResponse, len(ops))}, nil
}

func (s *reachedBatchService) ExecuteWithMode(ctx context.Context, ops []qrdbservice.Op, _ qrdbsdk.WriteMode) (*qrdbservice.BatchResponse, error) {
	return s.Execute(ctx, ops)
}

type reachedTransactionService struct {
	qrdbservice.TransactionServicer
	reached bool
}

func (s *reachedTransactionService) Execute(_ context.Context, _ []qrdbservice.Compare, _, _ []qrdbservice.Op) (*qrdbservice.TransactionResponse, error) {
	s.reached = true
	return &qrdbservice.TransactionResponse{Succeeded: true}, nil
}

func (s *reachedTransactionService) ExecuteWithMode(ctx context.Context, compares []qrdbservice.Compare, successOps, failureOps []qrdbservice.Op, _ qrdbsdk.WriteMode) (*qrdbservice.TransactionResponse, error) {
	return s.Execute(ctx, compares, successOps, failureOps)
}

type reachedMVCCService struct {
	qrdbservice.MVCCKVServicer
}

func (reachedMVCCService) CurrentRevision(context.Context) (int64, error) {
	return 1652, nil
}

type reachedCollectionService struct {
	qrdbservice.CollectionServicer
	database string
	tenant   string
}

func (s *reachedCollectionService) ListCollections(ctx context.Context, req *qrdbservice.ListCollectionsRequest) (*qrdbservice.ListCollectionsResponse, error) {
	s.database = req.Database
	s.tenant, _ = qrdbsdk.TenantFromContext(ctx)
	return &qrdbservice.ListCollectionsResponse{}, nil
}

type reachedIndexService struct {
	qrdbservice.IndexServicer
	reached bool
}

func (s *reachedIndexService) ListIndexes(context.Context) ([]string, error) {
	s.reached = true
	return []string{"row1652_idx"}, nil
}

// TestQRDBData_EveryAccessorReachesEmbeddedNode proves that, when the client
// carries the embedded node's own go-qrdb client in
// QRDBEmbeddedServicers.Data, QRDBData() returns it on any transport
// selection, and each of the six data services reaches the node.
func TestQRDBData_EveryAccessorReachesEmbeddedNode(t *testing.T) {
	kv := &recordingKVService{}
	batch := &reachedBatchService{}
	txn := &reachedTransactionService{}
	coll := &reachedCollectionService{}
	idx := &reachedIndexService{}
	tr, err := qrdbembedded.New(kv, stubAdminService{},
		qrdbembedded.WithBatchService(batch),
		qrdbembedded.WithTransactionService(txn),
		qrdbembedded.WithMVCCService(reachedMVCCService{}),
		qrdbembedded.WithCollectionService(coll),
		qrdbembedded.WithIndexService(idx),
	)
	if err != nil {
		t.Fatalf("embedded.New: %v", err)
	}
	node, err := qrdbsdk.NewClient(tr)
	if err != nil {
		t.Fatalf("qrdbsdk.NewClient: %v", err)
	}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{
		KV:    kv,
		Admin: stubAdminService{},
		Data:  node,
	})

	probe := func(t *testing.T) {
		batch.reached, txn.reached, idx.reached, coll.database = false, false, false, ""
		ctx := context.Background()

		data, err := c.QRDBData()
		if err != nil {
			t.Fatalf("QRDBData(): %v", err)
		}
		if got, ok := data.(*preparedQRDBData); !ok || got.inner != QRDBDataService(node) {
			t.Fatalf("QRDBData() = %T, want the embedded node's own client, tenant-guarded", data)
		}

		put := qrdbtransport.Op{Type: qrdbtransport.OpPut, Key: []byte("row1652/k"), Value: []byte("v")}
		if err := data.KV().Put(ctx, "row1652/k", []byte("v")); err != nil {
			t.Errorf("KV().Put: %v", err)
		}
		if _, err := data.Batch().ExecuteBatch(ctx, []qrdbtransport.Op{put}); err != nil || !batch.reached {
			t.Errorf("Batch().ExecuteBatch: err %v, reached node %v", err, batch.reached)
		}
		if _, err := data.Transaction().ExecuteTransaction(ctx, &qrdbtransport.TransactionRequest{SuccessOps: []qrdbtransport.Op{put}}); err != nil || !txn.reached {
			t.Errorf("Transaction().ExecuteTransaction: err %v, reached node %v", err, txn.reached)
		}
		if rev, err := data.MVCC().CurrentRevision(ctx); err != nil || rev != 1652 {
			t.Errorf("MVCC().CurrentRevision = %d, %v, want 1652", rev, err)
		}
		if _, err := data.Collections().ListCollections(ctx, "row1652db"); err != nil || coll.database != "row1652db" {
			t.Errorf("Collections().ListCollections: err %v, node saw database %q", err, coll.database)
		}
		if _, err := data.Index().IndexList(ctx); err != nil || !idx.reached {
			t.Errorf("Index().IndexList: err %v, reached node %v", err, idx.reached)
		}
	}

	t.Run("DefaultTransport", probe)
	t.Run("EmbeddedTransport", func(t *testing.T) {
		c.opts.transportType = TransportEmbedded
		probe(t)
	})
}

// TestQRDBData_CollectionsFailClosedWithoutNodeClient proves that, without
// the node's own client, QRDBData() still returns this client's go-qrdb
// client, whose embedded transport serves KV only: a collection call fails
// instead of reaching an unwired service.
func TestQRDBData_CollectionsFailClosedWithoutNodeClient(t *testing.T) {
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{
		KV:    &recordingKVService{},
		Admin: stubAdminService{},
	})
	c.opts.transportType = TransportEmbedded

	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}
	if _, err := data.Collections().ListCollections(context.Background(), "row1652db"); err == nil {
		t.Fatal("Collections().ListCollections succeeded without the node's client, want an error")
	}
}

// TestQRDBData_EmbeddedRefusesTenantBoundCalls proves the embedded data
// services, which serve the node's system keyspace, refuse a call bound to
// another tenant before it reaches the node, serve the system tenant, and
// leave collections (registry-resolved per tenant) to the node.
func TestQRDBData_EmbeddedRefusesTenantBoundCalls(t *testing.T) {
	kv := &recordingKVService{}
	batch := &reachedBatchService{}
	txn := &reachedTransactionService{}
	coll := &reachedCollectionService{}
	idx := &reachedIndexService{}
	tr, err := qrdbembedded.New(kv, stubAdminService{},
		qrdbembedded.WithBatchService(batch),
		qrdbembedded.WithTransactionService(txn),
		qrdbembedded.WithMVCCService(reachedMVCCService{}),
		qrdbembedded.WithCollectionService(coll),
		qrdbembedded.WithIndexService(idx),
	)
	if err != nil {
		t.Fatalf("embedded.New: %v", err)
	}
	node, err := qrdbsdk.NewClient(tr)
	if err != nil {
		t.Fatalf("qrdbsdk.NewClient: %v", err)
	}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: kv, Admin: stubAdminService{}, Data: node})
	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}

	if err := data.KV().Put(context.Background(), "row1652/sys", []byte("system")); err != nil {
		t.Fatalf("system KV().Put: %v", err)
	}
	ctxSys := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
	if got, err := data.KV().Get(ctxSys, "row1652/sys"); err != nil || string(got) != "system" {
		t.Fatalf("system-bound KV().Get = %q, %v, want %q", got, err, "system")
	}

	ctx := qrdbsdk.ContextWithTenant(context.Background(), "row1652-tenant-b")
	put := qrdbtransport.Op{Type: qrdbtransport.OpPut, Key: []byte("row1652/sys"), Value: []byte("b")}
	refused := func(name string, err error) {
		t.Helper()
		if !sdkerrors.IsForbidden(err) {
			t.Errorf("%s bound to another tenant: err %v, want Forbidden", name, err)
		}
	}
	_, err = data.KV().Get(ctx, "row1652/sys")
	refused("KV().Get", err)
	refused("KV().Put", data.KV().Put(ctx, "row1652/sys", []byte("b")))
	refused("KV().Delete", data.KV().Delete(ctx, "row1652/sys"))
	_, err = data.Batch().ExecuteBatch(ctx, []qrdbtransport.Op{put})
	refused("Batch().ExecuteBatch", err)
	_, err = data.Transaction().ExecuteTransaction(ctx, &qrdbtransport.TransactionRequest{SuccessOps: []qrdbtransport.Op{put}})
	refused("Transaction().ExecuteTransaction", err)
	_, err = data.MVCC().CurrentRevision(ctx)
	refused("MVCC().CurrentRevision", err)
	_, err = data.Index().IndexList(ctx)
	refused("Index().IndexList", err)
	if batch.reached || txn.reached || idx.reached {
		t.Errorf("a refused call reached the node: batch %v, transaction %v, index %v", batch.reached, txn.reached, idx.reached)
	}
	if got, err := kv.get("row1652/sys"); err != nil || string(got) != "system" {
		t.Errorf("system record = %q, %v after refused writes, want %q", got, err, "system")
	}

	if _, err := data.Collections().ListCollections(ctx, "row1652db"); err != nil || coll.database != "row1652db" {
		t.Errorf("tenant-bound Collections().ListCollections: err %v, node saw database %q", err, coll.database)
	}
}

// TestQRDBData_EmbeddedHonoursSDKTenantContext proves the embedded guard
// reads the SDK's own tenant binding (transport.ContextWithTenant) as well as
// go-qrdb's: a tenant-bound call is refused rather than served from the
// system keyspace, collections see the SDK tenant, and conflicting bindings
// are refused.
func TestQRDBData_EmbeddedHonoursSDKTenantContext(t *testing.T) {
	kv := &recordingKVService{}
	batch := &reachedBatchService{}
	txn := &reachedTransactionService{}
	coll := &reachedCollectionService{}
	idx := &reachedIndexService{}
	tr, err := qrdbembedded.New(kv, stubAdminService{},
		qrdbembedded.WithBatchService(batch),
		qrdbembedded.WithTransactionService(txn),
		qrdbembedded.WithMVCCService(reachedMVCCService{}),
		qrdbembedded.WithCollectionService(coll),
		qrdbembedded.WithIndexService(idx),
	)
	if err != nil {
		t.Fatalf("embedded.New: %v", err)
	}
	node, err := qrdbsdk.NewClient(tr)
	if err != nil {
		t.Fatalf("qrdbsdk.NewClient: %v", err)
	}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: kv, Admin: stubAdminService{}, Data: node})
	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}

	if err := data.KV().Put(context.Background(), "row1652/sys", []byte("system")); err != nil {
		t.Fatalf("system KV().Put: %v", err)
	}

	ctx := qbtransport.ContextWithTenant(context.Background(), "row1652-tenant-b")
	put := qrdbtransport.Op{Type: qrdbtransport.OpPut, Key: []byte("row1652/sys"), Value: []byte("b")}
	refused := func(name string, err error) {
		t.Helper()
		if !sdkerrors.IsForbidden(err) {
			t.Errorf("%s bound to another tenant by the SDK: err %v, want Forbidden", name, err)
		}
	}
	_, err = data.KV().Get(ctx, "row1652/sys")
	refused("KV().Get", err)
	refused("KV().Put", data.KV().Put(ctx, "row1652/sys", []byte("b")))
	refused("KV().Delete", data.KV().Delete(ctx, "row1652/sys"))
	_, err = data.Batch().ExecuteBatch(ctx, []qrdbtransport.Op{put})
	refused("Batch().ExecuteBatch", err)
	_, err = data.Transaction().ExecuteTransaction(ctx, &qrdbtransport.TransactionRequest{SuccessOps: []qrdbtransport.Op{put}})
	refused("Transaction().ExecuteTransaction", err)
	_, err = data.MVCC().CurrentRevision(ctx)
	refused("MVCC().CurrentRevision", err)
	_, err = data.Index().IndexList(ctx)
	refused("Index().IndexList", err)
	if batch.reached || txn.reached || idx.reached {
		t.Errorf("a refused call reached the node: batch %v, transaction %v, index %v", batch.reached, txn.reached, idx.reached)
	}
	if got, err := kv.get("row1652/sys"); err != nil || string(got) != "system" {
		t.Errorf("system record = %q, %v after refused writes, want %q", got, err, "system")
	}

	if _, err := data.Collections().ListCollections(ctx, "row1652db"); err != nil || coll.tenant != "row1652-tenant-b" {
		t.Errorf("SDK-tenant-bound Collections().ListCollections: err %v, node saw tenant %q, want %q", err, coll.tenant, "row1652-tenant-b")
	}

	ctxSys := qbtransport.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
	if got, err := data.KV().Get(ctxSys, "row1652/sys"); err != nil || string(got) != "system" {
		t.Errorf("SDK system-bound KV().Get = %q, %v, want %q", got, err, "system")
	}

	conflict := qrdbsdk.ContextWithTenant(qbtransport.ContextWithTenant(context.Background(), "row1652-tenant-b"), "row1652-tenant-c")
	_, err = data.KV().Get(conflict, "row1652/sys")
	if !sdkerrors.IsForbidden(err) {
		t.Errorf("KV().Get with conflicting tenant bindings: err %v, want Forbidden", err)
	}
	_, err = data.Collections().ListCollections(conflict, "row1652db")
	if !sdkerrors.IsForbidden(err) {
		t.Errorf("Collections().ListCollections with conflicting tenant bindings: err %v, want Forbidden", err)
	}
}

// TestQRDBData_EmbeddedHonoursIdentityTenant pins that a context carrying only
// a go-qrdb authenticated Identity is a tenant context to the embedded guard,
// as it is to pkg/tenantctx: default-database data calls are refused,
// collections see the identity's tenant, and an identity that disagrees with
// either explicit binding is refused.
func TestQRDBData_EmbeddedHonoursIdentityTenant(t *testing.T) {
	kv := &recordingKVService{}
	batch := &reachedBatchService{}
	txn := &reachedTransactionService{}
	coll := &reachedCollectionService{}
	idx := &reachedIndexService{}
	tr, err := qrdbembedded.New(kv, stubAdminService{},
		qrdbembedded.WithBatchService(batch),
		qrdbembedded.WithTransactionService(txn),
		qrdbembedded.WithMVCCService(reachedMVCCService{}),
		qrdbembedded.WithCollectionService(coll),
		qrdbembedded.WithIndexService(idx),
	)
	if err != nil {
		t.Fatalf("embedded.New: %v", err)
	}
	node, err := qrdbsdk.NewClient(tr)
	if err != nil {
		t.Fatalf("qrdbsdk.NewClient: %v", err)
	}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: kv, Admin: stubAdminService{}, Data: node})
	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}

	if err := data.KV().Put(context.Background(), "row1652/sys", []byte("system")); err != nil {
		t.Fatalf("system KV().Put: %v", err)
	}

	withIdentity := func(ctx context.Context, tenant string) context.Context {
		return qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{TenantID: tenant})
	}
	ctx := withIdentity(context.Background(), "row1652-tenant-b")
	put := qrdbtransport.Op{Type: qrdbtransport.OpPut, Key: []byte("row1652/sys"), Value: []byte("b")}
	refused := func(name string, err error) {
		t.Helper()
		if !sdkerrors.IsForbidden(err) {
			t.Errorf("%s with an identity of another tenant: err %v, want Forbidden", name, err)
		}
	}
	_, err = data.KV().Get(ctx, "row1652/sys")
	refused("KV().Get", err)
	refused("KV().Put", data.KV().Put(ctx, "row1652/sys", []byte("b")))
	refused("KV().Delete", data.KV().Delete(ctx, "row1652/sys"))
	_, err = data.Batch().ExecuteBatch(ctx, []qrdbtransport.Op{put})
	refused("Batch().ExecuteBatch", err)
	_, err = data.Transaction().ExecuteTransaction(ctx, &qrdbtransport.TransactionRequest{SuccessOps: []qrdbtransport.Op{put}})
	refused("Transaction().ExecuteTransaction", err)
	_, err = data.MVCC().CurrentRevision(ctx)
	refused("MVCC().CurrentRevision", err)
	_, err = data.Index().IndexList(ctx)
	refused("Index().IndexList", err)
	if batch.reached || txn.reached || idx.reached {
		t.Errorf("a refused call reached the node: batch %v, transaction %v, index %v", batch.reached, txn.reached, idx.reached)
	}
	if got, err := kv.get("row1652/sys"); err != nil || string(got) != "system" {
		t.Errorf("system record = %q, %v after refused writes, want %q", got, err, "system")
	}

	if _, err := data.Collections().ListCollections(ctx, "row1652db"); err != nil || coll.tenant != "row1652-tenant-b" {
		t.Errorf("identity-only Collections().ListCollections: err %v, node saw tenant %q, want %q", err, coll.tenant, "row1652-tenant-b")
	}

	ctxSys := withIdentity(context.Background(), qrdbsdk.SystemTenantID)
	if got, err := data.KV().Get(ctxSys, "row1652/sys"); err != nil || string(got) != "system" {
		t.Errorf("system-identity KV().Get = %q, %v, want %q", got, err, "system")
	}

	conflicts := map[string]context.Context{
		"go-qrdb binding":      qrdbsdk.ContextWithTenant(withIdentity(context.Background(), "row1652-tenant-b"), "row1652-tenant-c"),
		"QuicBaaS SDK binding": qbtransport.ContextWithTenant(withIdentity(context.Background(), "row1652-tenant-b"), "row1652-tenant-c"),
	}
	for name, conflict := range conflicts {
		_, err = data.KV().Get(conflict, "row1652/sys")
		if !sdkerrors.IsForbidden(err) {
			t.Errorf("KV().Get with identity and %s naming different tenants: err %v, want Forbidden", name, err)
		}
		_, err = data.Collections().ListCollections(conflict, "row1652db")
		if !sdkerrors.IsForbidden(err) {
			t.Errorf("Collections().ListCollections with identity and %s naming different tenants: err %v, want Forbidden", name, err)
		}
	}

	coll.tenant = ""
	agree := qbtransport.ContextWithTenant(withIdentity(context.Background(), "row1652-tenant-b"), "row1652-tenant-b")
	if _, err := data.Collections().ListCollections(agree, "row1652db"); err != nil || coll.tenant != "row1652-tenant-b" {
		t.Errorf("Collections().ListCollections with agreeing identity and SDK binding: err %v, node saw tenant %q, want %q", err, coll.tenant, "row1652-tenant-b")
	}

	t.Run("EmptyTenantIdentity", func(t *testing.T) {
		batch.reached, coll.database, coll.tenant = false, "", ""
		tenantless := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "user", TenantID: ""})
		refusedEmpty := func(name string, err error) {
			t.Helper()
			if !sdkerrors.IsForbidden(err) {
				t.Errorf("%s with an authenticated identity that has no tenant: err %v, want Forbidden", name, err)
			}
		}
		_, err := data.KV().Get(tenantless, "row1652/sys")
		refusedEmpty("KV().Get", err)
		refusedEmpty("KV().Put", data.KV().Put(tenantless, "row1652/sys", []byte("tenantless")))
		_, err = data.Batch().ExecuteBatch(tenantless, []qrdbtransport.Op{put})
		refusedEmpty("Batch().ExecuteBatch", err)
		_, err = data.Collections().ListCollections(tenantless, "row1652db")
		refusedEmpty("Collections().ListCollections", err)
		if batch.reached || coll.database != "" {
			t.Errorf("a refused tenantless call reached the node: batch %v, collections database %q", batch.reached, coll.database)
		}
		if got, err := kv.get("row1652/sys"); err != nil || string(got) != "system" {
			t.Errorf("system record = %q, %v after a refused tenantless write, want %q", got, err, "system")
		}

		bound := qbtransport.ContextWithTenant(tenantless, "acme")
		if _, err := data.Collections().ListCollections(bound, "row1652db"); err != nil || coll.tenant != "acme" {
			t.Errorf("tenantless identity with an explicit SDK binding: err %v, node saw tenant %q, want %q", err, coll.tenant, "acme")
		}
	})
}

// TestQRDBData_EmbeddedKVKeepsGuardedWrites proves QRDBData().KV() keeps the
// embedded client's guarded-write capability, still behind the tenant guard:
// PutIfAbsent writes once, CompareAndSwap replaces only the current value and
// CompareAndDelete removes only the current value, each on the node's servicer.
func TestQRDBData_EmbeddedKVKeepsGuardedWrites(t *testing.T) {
	kv := &recordingKVService{}
	batch := &reachedBatchService{}
	txn := &reachedTransactionService{}
	coll := &reachedCollectionService{}
	idx := &reachedIndexService{}
	tr, err := qrdbembedded.New(kv, stubAdminService{},
		qrdbembedded.WithBatchService(batch),
		qrdbembedded.WithTransactionService(txn),
		qrdbembedded.WithMVCCService(reachedMVCCService{}),
		qrdbembedded.WithCollectionService(coll),
		qrdbembedded.WithIndexService(idx),
	)
	if err != nil {
		t.Fatalf("embedded.New: %v", err)
	}
	node, err := qrdbsdk.NewClient(tr)
	if err != nil {
		t.Fatalf("qrdbsdk.NewClient: %v", err)
	}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: kv, Admin: stubAdminService{}, Data: node})
	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}

	g, ok := data.KV().(qrdbtransport.GuardedKVClient)
	if !ok {
		t.Fatalf("QRDBData().KV() = %T, want a qrdbtransport.GuardedKVClient", data.KV())
	}
	if put, err := g.PutIfAbsent(context.Background(), "row1652/once", []byte("a")); err != nil || !put {
		t.Fatalf("first PutIfAbsent = %v, %v, want true, nil", put, err)
	}
	if put, err := g.PutIfAbsent(context.Background(), "row1652/once", []byte("b")); err != nil || put {
		t.Fatalf("second PutIfAbsent = %v, %v, want false, nil", put, err)
	}
	if got, err := kv.get("row1652/once"); err != nil || string(got) != "a" {
		t.Fatalf("servicer holds %q (err %v), want %q", got, err, "a")
	}
	if swapped, err := g.CompareAndSwap(context.Background(), "row1652/once", []byte("b"), []byte("c")); err != nil || swapped {
		t.Fatalf("CompareAndSwap on a stale value = %v, %v, want false, nil", swapped, err)
	}
	if got, err := kv.get("row1652/once"); err != nil || string(got) != "a" {
		t.Fatalf("servicer holds %q (err %v) after a refused swap, want %q", got, err, "a")
	}
	if swapped, err := g.CompareAndSwap(context.Background(), "row1652/once", []byte("a"), []byte("c")); err != nil || !swapped {
		t.Fatalf("CompareAndSwap on the current value = %v, %v, want true, nil", swapped, err)
	}
	if got, err := kv.get("row1652/once"); err != nil || string(got) != "c" {
		t.Fatalf("servicer holds %q (err %v) after a swap, want %q", got, err, "c")
	}
	if deleted, err := g.CompareAndDelete(context.Background(), "row1652/once", []byte("a")); err != nil || deleted {
		t.Fatalf("CompareAndDelete on a stale value = %v, %v, want false, nil", deleted, err)
	}
	if deleted, err := g.CompareAndDelete(context.Background(), "row1652/once", []byte("c")); err != nil || !deleted {
		t.Fatalf("CompareAndDelete on the current value = %v, %v, want true, nil", deleted, err)
	}
	if got, err := kv.get("row1652/once"); err == nil {
		t.Fatalf("servicer still holds %q after CompareAndDelete, want no record", got)
	}
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "row1652-tenant-b")
	if _, err := g.PutIfAbsent(ctx, "row1652/tenant", []byte("b")); !sdkerrors.IsForbidden(err) {
		t.Errorf("tenant-bound PutIfAbsent: err %v, want Forbidden", err)
	}
	if _, err := g.CompareAndSwap(ctx, "row1652/tenant", []byte("a"), []byte("b")); !sdkerrors.IsForbidden(err) {
		t.Errorf("tenant-bound CompareAndSwap: err %v, want Forbidden", err)
	}
}

// TestQRDBData_UnixCarriesBearerToken proves a client configured with
// WithAuthToken sends the token on QRDBData() calls over the Unix socket
// transport: a server that refuses calls without
// "authorization: Bearer <token>" serves them.
func TestQRDBData_UnixCarriesBearerToken(t *testing.T) {
	const token = "row1652-token"
	var mu sync.Mutex
	var seen []string
	srv := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		md, _ := metadata.FromIncomingContext(stream.Context())
		mu.Lock()
		seen = append(seen, strings.Join(md.Get("authorization"), ","))
		mu.Unlock()
		// The real server serves the connect-time Health probe without a
		// token; every other method needs one.
		if method, _ := grpc.MethodFromServerStream(stream); method == healthMethod {
			var req emptypb.Empty
			if err := stream.RecvMsg(&req); err != nil {
				return err
			}
			return stream.SendMsg(&qrdbv1.HealthResponse{Status: "ok"})
		}
		if got := md.Get("authorization"); len(got) != 1 || got[0] != "Bearer "+token {
			return status.Error(codes.Unauthenticated, "bearer token required")
		}
		var req emptypb.Empty
		if err := stream.RecvMsg(&req); err != nil {
			return err
		}
		return stream.SendMsg(&emptypb.Empty{})
	}))
	dir, err := os.MkdirTemp("", "qb1652")
	if err != nil {
		t.Fatalf("socket dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "q.sock")
	lis, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	newData := func(t *testing.T, opts ...Option) QRDBDataService {
		t.Helper()
		c := &client{opts: defaultOptions(), address: sock}
		c.opts.transportType = TransportUnix
		c.opts.tlsEnabled = false
		for _, o := range opts {
			o(c.opts)
		}
		t.Cleanup(func() { _ = c.Close() })
		data, err := c.QRDBData()
		if err != nil {
			t.Fatalf("QRDBData(): %v", err)
		}
		return data
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := newData(t).KV().Put(ctx, "row1652/k", []byte("v")); err == nil {
		t.Fatal("anonymous KV().Put succeeded against a server that requires a bearer token")
	}
	data := newData(t, WithAuthToken(token))
	if err := data.KV().Put(ctx, "row1652/k", []byte("v")); err != nil {
		t.Fatalf("bearer-authenticated KV().Put: %v (server saw %q)", err, seen)
	}
	if _, err := data.Collections().ListCollections(ctx, "row1652db"); err != nil {
		t.Fatalf("bearer-authenticated Collections().ListCollections: %v (server saw %q)", err, seen)
	}
}

// TestQRDBData_GRPCCarriesBearerToken proves a client configured with
// WithAuthToken sends the token on QRDBData() calls over gRPC: a server that
// refuses calls without "authorization: Bearer <token>" serves them.
func TestQRDBData_GRPCCarriesBearerToken(t *testing.T) {
	const token = "row1652-token"
	var mu sync.Mutex
	var seen []string
	srv := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		md, _ := metadata.FromIncomingContext(stream.Context())
		mu.Lock()
		seen = append(seen, strings.Join(md.Get("authorization"), ","))
		mu.Unlock()
		// The real server serves the connect-time Health probe without a
		// token; every other method needs one.
		if method, _ := grpc.MethodFromServerStream(stream); method == healthMethod {
			var req emptypb.Empty
			if err := stream.RecvMsg(&req); err != nil {
				return err
			}
			return stream.SendMsg(&qrdbv1.HealthResponse{Status: "ok"})
		}
		if got := md.Get("authorization"); len(got) != 1 || got[0] != "Bearer "+token {
			return status.Error(codes.Unauthenticated, "bearer token required")
		}
		var req emptypb.Empty
		if err := stream.RecvMsg(&req); err != nil {
			return err
		}
		return stream.SendMsg(&emptypb.Empty{})
	}))
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	newData := func(t *testing.T, opts ...Option) QRDBDataService {
		t.Helper()
		c := &client{opts: defaultOptions(), address: lis.Addr().String()}
		for _, o := range opts {
			o(c.opts)
		}
		t.Cleanup(func() { _ = c.Close() })
		data, err := c.QRDBData()
		if err != nil {
			t.Fatalf("QRDBData(): %v", err)
		}
		return data
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := newData(t).KV().Put(ctx, "row1652/k", []byte("v")); err == nil {
		t.Fatal("anonymous KV().Put succeeded against a server that requires a bearer token")
	}
	data := newData(t, WithAuthToken(token))
	if err := data.KV().Put(ctx, "row1652/k", []byte("v")); err != nil {
		t.Fatalf("bearer-authenticated KV().Put: %v (server saw %q)", err, seen)
	}
	if _, err := data.Collections().ListCollections(ctx, "row1652db"); err != nil {
		t.Fatalf("bearer-authenticated Collections().ListCollections: %v (server saw %q)", err, seen)
	}
}

// putIfAbsentMethod is the store-decided create-if-absent RPC of go-qrdb.
const putIfAbsentMethod = "/qrdb.v1.QRDBService/PutIfAbsent"

// healthMethod is the probe the go-qrdb client sends when it connects.
const healthMethod = "/qrdb.v1.QRDBService/Health"

// putIfAbsentServer is a gRPC server that serves only PutIfAbsent, keeps
// the keys it stored, and records every method and authorization header it
// is called with.
type putIfAbsentServer struct {
	mu      sync.Mutex
	methods []string
	auths   []string
	stored  map[string][]byte
}

func (s *putIfAbsentServer) handler(token string) grpc.StreamHandler {
	return func(_ any, stream grpc.ServerStream) error {
		method, _ := grpc.MethodFromServerStream(stream)
		md, _ := metadata.FromIncomingContext(stream.Context())
		s.mu.Lock()
		s.methods = append(s.methods, method)
		s.auths = append(s.auths, strings.Join(md.Get("authorization"), ","))
		s.mu.Unlock()
		// The real server serves the connect-time Health probe without a
		// token; every other method needs one.
		if method == healthMethod {
			var req emptypb.Empty
			if err := stream.RecvMsg(&req); err != nil {
				return err
			}
			return stream.SendMsg(&qrdbv1.HealthResponse{Status: "ok"})
		}
		if token != "" {
			if got := md.Get("authorization"); len(got) != 1 || got[0] != "Bearer "+token {
				return status.Error(codes.Unauthenticated, "bearer token required")
			}
		}
		if method != putIfAbsentMethod {
			return status.Errorf(codes.Unimplemented, "method %s not served", method)
		}
		var req qrdbv1.PutIfAbsentRequest
		if err := stream.RecvMsg(&req); err != nil {
			return err
		}
		s.mu.Lock()
		_, exists := s.stored[req.GetKey()]
		if !exists {
			s.stored[req.GetKey()] = append([]byte(nil), req.GetValue()...)
		}
		s.mu.Unlock()
		return stream.SendMsg(&qrdbv1.PutIfAbsentResponse{Stored: !exists})
	}
}

// startPutIfAbsentServer serves PutIfAbsent on lis; a non-empty token makes
// the server refuse any call without "Bearer <token>".
func startPutIfAbsentServer(t *testing.T, lis net.Listener, token string) *putIfAbsentServer {
	t.Helper()
	s := &putIfAbsentServer{stored: map[string][]byte{}}
	srv := grpc.NewServer(grpc.UnknownServiceHandler(s.handler(token)))
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return s
}

// assertCreateIfAbsentOnce runs QRDBCreateIfAbsent twice on one key and
// checks the server saw only PutIfAbsent, kept the first value, and carried
// wantAuth on every call.
func assertCreateIfAbsentOnce(t *testing.T, kv QRDBKVClient, s *putIfAbsentServer, wantAuth string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if created, err := QRDBCreateIfAbsent(ctx, kv, "issue3064/once", []byte("a")); err != nil || !created {
		t.Fatalf("first QRDBCreateIfAbsent = %v, %v, want true, nil", created, err)
	}
	if created, err := QRDBCreateIfAbsent(ctx, kv, "issue3064/once", []byte("b")); err != nil || created {
		t.Fatalf("second QRDBCreateIfAbsent = %v, %v, want false, nil", created, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if got := string(s.stored["issue3064/once"]); got != "a" {
		t.Errorf("server holds %q, want %q", got, "a")
	}
	// The go-qrdb client probes Health when it connects; every other call
	// must be the store-decided PutIfAbsent, never Put, Exists or Get.
	var guarded int
	for i, m := range s.methods {
		if m == healthMethod {
			continue
		}
		if m != putIfAbsentMethod {
			t.Errorf("call %d reached %q, want only %q", i, m, putIfAbsentMethod)
			continue
		}
		guarded++
		if s.auths[i] != wantAuth {
			t.Errorf("PutIfAbsent call %d carried authorization %q, want %q", i, s.auths[i], wantAuth)
		}
	}
	if guarded != 2 {
		t.Errorf("server saw %d PutIfAbsent calls in %q, want 2", guarded, s.methods)
	}
}

func TestQRDBCreateIfAbsent_EmbeddedWritesOnce(t *testing.T) {
	kv := &recordingKVService{}
	tr, err := qrdbembedded.New(kv, stubAdminService{})
	if err != nil {
		t.Fatalf("embedded.New: %v", err)
	}
	node, err := qrdbsdk.NewClient(tr)
	if err != nil {
		t.Fatalf("qrdbsdk.NewClient: %v", err)
	}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: kv, Admin: stubAdminService{}, Data: node})
	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}
	ctx := context.Background()
	if created, err := QRDBCreateIfAbsent(ctx, data.KV(), "issue3064/once", []byte("a")); err != nil || !created {
		t.Fatalf("first QRDBCreateIfAbsent = %v, %v, want true, nil", created, err)
	}
	if created, err := QRDBCreateIfAbsent(ctx, data.KV(), "issue3064/once", []byte("b")); err != nil || created {
		t.Fatalf("second QRDBCreateIfAbsent = %v, %v, want false, nil", created, err)
	}
	if got, err := kv.get("issue3064/once"); err != nil || string(got) != "a" {
		t.Fatalf("servicer holds %q (err %v), want %q", got, err, "a")
	}
	tctx := qrdbsdk.ContextWithTenant(ctx, "issue3064-tenant-b")
	if _, err := QRDBCreateIfAbsent(tctx, data.KV(), "issue3064/tenant", []byte("b")); !sdkerrors.IsForbidden(err) {
		t.Errorf("tenant-bound QRDBCreateIfAbsent: err %v, want Forbidden", err)
	}
	if got, err := kv.get("issue3064/tenant"); err == nil {
		t.Errorf("servicer holds %q after a refused tenant-bound call, want no record", got)
	}
}

func TestQRDBCreateIfAbsent_GRPCNoToken(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := startPutIfAbsentServer(t, lis, "")
	c := &client{opts: defaultOptions(), address: lis.Addr().String()}
	t.Cleanup(func() { _ = c.Close() })
	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}
	assertCreateIfAbsentOnce(t, data.KV(), s, "")
}

func TestQRDBCreateIfAbsent_GRPCWithToken(t *testing.T) {
	const token = "issue3064-token"
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := startPutIfAbsentServer(t, lis, token)
	c := &client{opts: defaultOptions(), address: lis.Addr().String()}
	WithAuthToken(token)(c.opts)
	t.Cleanup(func() { _ = c.Close() })
	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}
	assertCreateIfAbsentOnce(t, data.KV(), s, "Bearer "+token)
}

func TestQRDBCreateIfAbsent_Unix(t *testing.T) {
	const token = "issue3064-token"
	dir, err := os.MkdirTemp("", "qb3064")
	if err != nil {
		t.Fatalf("socket dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "q.sock")
	lis, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := startPutIfAbsentServer(t, lis, token)
	c := &client{opts: defaultOptions(), address: sock}
	c.opts.transportType = TransportUnix
	c.opts.tlsEnabled = false
	WithAuthToken(token)(c.opts)
	t.Cleanup(func() { _ = c.Close() })
	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}
	assertCreateIfAbsentOnce(t, data.KV(), s, "Bearer "+token)
}

// unguardedKV is a KV client without the store-decided PutIfAbsent; any
// read or write through it fails the test, so QRDBCreateIfAbsent must not
// fall back to Exists, Get or Put.
type unguardedKV struct {
	QRDBKVClient
	t *testing.T
}

func (u unguardedKV) Put(context.Context, string, []byte, ...qrdbtransport.WriteOption) error {
	u.t.Error("QRDBCreateIfAbsent called Put on an unguarded client")
	return nil
}

func (u unguardedKV) Get(context.Context, string, ...qrdbtransport.ReadOption) ([]byte, error) {
	u.t.Error("QRDBCreateIfAbsent called Get on an unguarded client")
	return nil, nil
}

func (u unguardedKV) Exists(context.Context, string, ...qrdbtransport.ReadOption) (bool, error) {
	u.t.Error("QRDBCreateIfAbsent called Exists on an unguarded client")
	return false, nil
}

func TestQRDBCreateIfAbsent_UnguardedClientIsUnimplemented(t *testing.T) {
	kv := unguardedKV{t: t}
	if _, ok := QRDBKVClient(kv).(QRDBGuardedKVClient); ok {
		t.Fatal("unguardedKV must not be a QRDBGuardedKVClient")
	}
	created, err := QRDBCreateIfAbsent(context.Background(), kv, "issue3064/k", []byte("v"))
	if created || !sdkerrors.IsUnimplemented(err) {
		t.Fatalf("QRDBCreateIfAbsent on an unguarded client = %v, %v, want false, Unimplemented", created, err)
	}
}

func TestQRDBCreateIfAbsent_InvalidInput(t *testing.T) {
	if created, err := QRDBCreateIfAbsent(context.Background(), nil, "issue3064/k", []byte("v")); created || !sdkerrors.IsInvalidInput(err) {
		t.Errorf("nil kv = %v, %v, want false, InvalidInput", created, err)
	}
	kv := unguardedKV{t: t}
	if created, err := QRDBCreateIfAbsent(context.Background(), kv, "", []byte("v")); created || !sdkerrors.IsInvalidInput(err) {
		t.Errorf("empty key = %v, %v, want false, InvalidInput", created, err)
	}
}

// TestQRDBData_RefusesBearerOnTransportsWithoutSeam proves a client with an
// auth token on a transport whose go-qrdb client cannot carry it gets an
// error, not a data service that would call anonymously.
func TestQRDBData_RefusesBearerOnTransportsWithoutSeam(t *testing.T) {
	for _, tt := range []TransportType{TransportREST, TransportQUIC, TransportMCP} {
		c := &client{opts: defaultOptions(), address: "127.0.0.1:1"}
		c.opts.transportType = tt
		WithAuthToken("row1652-token")(c.opts)
		data, err := c.QRDBData()
		if !sdkerrors.IsUnimplemented(err) || data != nil {
			t.Errorf("transport %v: QRDBData() = %v, %v, want a nil service and Unimplemented", tt, data, err)
		}
		_ = c.Close()
	}
}

func TestQRDBData_SeamlessTransportErrorNamesTheMissingSeam(t *testing.T) {
	for _, tt := range []TransportType{TransportREST, TransportQUIC, TransportMCP} {
		c := &client{opts: defaultOptions(), address: "127.0.0.1:1"}
		c.opts.transportType = tt
		WithAuthToken("row1652-token")(c.opts)
		data, err := c.QRDBData()
		if !sdkerrors.IsUnimplemented(err) || data != nil {
			t.Errorf("transport %v: QRDBData() = %v, %v, want a nil service and Unimplemented", tt, data, err)
		}
		if err == nil || !strings.Contains(err.Error(), qrdbMissingCredentialSeam) {
			t.Errorf("transport %v: QRDBData() error %v does not name go-qrdb's missing transport credential option", tt, err)
		}
		_ = c.Close()
	}
}

// TestQRDBData_RefusesMCPCredentials pins that an MCP token or MCP
// username/password, which go-qrdb's MCP client cannot carry, gets an
// Unimplemented error rather than anonymous data calls.
func TestQRDBData_RefusesMCPCredentials(t *testing.T) {
	for name, opt := range map[string]Option{
		"mcp token":       WithMCPAuthToken("row1652-mcp"),
		"mcp credentials": WithMCPCredentials("u1652", "p1652"),
	} {
		c := &client{opts: defaultOptions(), address: "127.0.0.1:1"}
		c.opts.transportType = TransportMCP
		opt(c.opts)
		if c.opts.authToken != "" {
			t.Fatalf("%s: authToken must stay empty", name)
		}
		data, err := c.QRDBData()
		if !sdkerrors.IsUnimplemented(err) || data != nil {
			t.Errorf("%s: QRDBData() = %v, %v, want a nil service and Unimplemented", name, data, err)
		}
		_ = c.Close()
	}
}

// tenantResolvingNode is a node data client that declares, as the CLI's
// embedded wiring does, that its data services resolve the call's tenant.
type tenantResolvingNode struct{ QRDBDataService }

func (tenantResolvingNode) ResolvesTenantPerCall() {}

// tenantStubs are one tenant's KV, batch, transaction and index services.
type tenantStubs struct {
	kv    *recordingKVService
	batch *reachedBatchService
	txn   *reachedTransactionService
	idx   *reachedIndexService
}

// tenantRegistry is a go-qrdb service registry that hands each tenant its
// own data services and records, per service, every tenant it was asked for.
type tenantRegistry struct {
	qrdbservice.Registry
	mu      sync.Mutex
	tenants map[string]*tenantStubs
	asked   map[string][]string
}

func (r *tenantRegistry) stubs(service, tenant string) *tenantStubs {
	r.mu.Lock()
	defer r.mu.Unlock()
	if service != "" {
		r.asked[service] = append(r.asked[service], tenant)
	}
	s, ok := r.tenants[tenant]
	if !ok {
		s = &tenantStubs{
			kv:    &recordingKVService{},
			batch: &reachedBatchService{},
			txn:   &reachedTransactionService{},
			idx:   &reachedIndexService{},
		}
		r.tenants[tenant] = s
	}
	return s
}

// seen returns the distinct tenants the registry was asked for, per service.
func (r *tenantRegistry) seen() map[string][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string][]string, len(r.asked))
	for service, tenants := range r.asked {
		for _, tenant := range tenants {
			found := false
			for _, have := range out[service] {
				found = found || have == tenant
			}
			if !found {
				out[service] = append(out[service], tenant)
			}
		}
	}
	return out
}

func (r *tenantRegistry) forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = map[string][]string{}
}

func (r *tenantRegistry) KVService(tenant, _ string) (qrdbservice.KVServicer, error) {
	return r.stubs("kv", tenant).kv, nil
}

func (r *tenantRegistry) MVCCService(tenant, _ string) (qrdbservice.MVCCKVServicer, error) {
	r.stubs("mvcc", tenant)
	return reachedMVCCService{}, nil
}

func (r *tenantRegistry) IndexService(tenant, _ string) (qrdbservice.IndexServicer, error) {
	return r.stubs("index", tenant).idx, nil
}

func (r *tenantRegistry) TransactionService(tenant, _ string) (qrdbservice.TransactionServicer, error) {
	return r.stubs("transaction", tenant).txn, nil
}

func (r *tenantRegistry) BatchService(tenant, _ string) (qrdbservice.BatchServicer, error) {
	return r.stubs("batch", tenant).batch, nil
}

// newTenantResolvingQRDBData builds QRDBData() over a go-qrdb embedded
// transport that resolves each data call's tenant through reg, as the node's
// Server.QRDBDataClient does, wrapped in a data service that declares it.
func newTenantResolvingQRDBData(t *testing.T) (QRDBDataService, *tenantRegistry) {
	t.Helper()
	reg := &tenantRegistry{tenants: map[string]*tenantStubs{}, asked: map[string][]string{}}
	sys := reg.stubs("", qrdbsdk.SystemTenantID)
	tr, err := qrdbembedded.New(sys.kv, stubAdminService{},
		qrdbembedded.WithBatchService(sys.batch),
		qrdbembedded.WithTransactionService(sys.txn),
		qrdbembedded.WithMVCCService(reachedMVCCService{}),
		qrdbembedded.WithIndexService(sys.idx),
		qrdbembedded.WithServiceRegistry(reg),
	)
	if err != nil {
		t.Fatalf("embedded.New: %v", err)
	}
	scoped, err := tr.WithDatabase("row1652db")
	if err != nil {
		t.Fatalf("WithDatabase: %v", err)
	}
	node, err := qrdbsdk.NewClient(scoped)
	if err != nil {
		t.Fatalf("qrdbsdk.NewClient: %v", err)
	}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: sys.kv, Admin: stubAdminService{}, Data: tenantResolvingNode{node}})
	data, err := c.QRDBData()
	if err != nil {
		t.Fatalf("QRDBData(): %v", err)
	}
	return data, reg
}

func TestQRDBData_EmbeddedTenantResolvingDataServesTheBoundTenant(t *testing.T) {
	data, reg := newTenantResolvingQRDBData(t)
	ctxA := qrdbsdk.ContextWithTenant(context.Background(), "row1652-tenant-a")
	ctxB := qrdbsdk.ContextWithTenant(context.Background(), "row1652-tenant-b")

	if err := data.KV().Put(ctxA, "row1652/k", []byte("a")); err != nil {
		t.Fatalf("tenant a KV().Put: %v", err)
	}
	if got, err := reg.stubs("", "row1652-tenant-a").kv.get("row1652/k"); err != nil || string(got) != "a" {
		t.Errorf("tenant a's store = %q, %v, want %q", got, err, "a")
	}
	if got, err := reg.stubs("", qrdbsdk.SystemTenantID).kv.get("row1652/k"); err == nil {
		t.Errorf("tenant a's Put landed in the system store: %q", got)
	}
	got, err := data.KV().Get(ctxB, "row1652/k")
	if err == nil || sdkerrors.IsForbidden(err) || string(got) == "a" {
		t.Errorf("tenant b KV().Get of tenant a's key = %q, %v, want tenant b's not-found", got, err)
	}

	put := qrdbtransport.Op{Type: qrdbtransport.OpPut, Key: []byte("row1652/k"), Value: []byte("b")}
	if _, err := data.Batch().ExecuteBatch(ctxB, []qrdbtransport.Op{put}); err != nil {
		t.Errorf("tenant b Batch().ExecuteBatch: %v", err)
	}
	if _, err := data.Transaction().ExecuteTransaction(ctxB, &qrdbtransport.TransactionRequest{SuccessOps: []qrdbtransport.Op{put}}); err != nil {
		t.Errorf("tenant b Transaction().ExecuteTransaction: %v", err)
	}
	if rev, err := data.MVCC().CurrentRevision(ctxB); err != nil || rev != 1652 {
		t.Errorf("tenant b MVCC().CurrentRevision = %d, %v, want 1652", rev, err)
	}
	if _, err := data.Index().IndexList(ctxB); err != nil {
		t.Errorf("tenant b Index().IndexList: %v", err)
	}
	b := reg.stubs("", "row1652-tenant-b")
	if !b.batch.reached || !b.txn.reached || !b.idx.reached {
		t.Errorf("tenant b's stubs not reached: batch %v, transaction %v, index %v", b.batch.reached, b.txn.reached, b.idx.reached)
	}
	for _, tenant := range []string{"row1652-tenant-a", qrdbsdk.SystemTenantID} {
		s := reg.stubs("", tenant)
		if s.batch.reached || s.txn.reached || s.idx.reached {
			t.Errorf("tenant b's calls reached tenant %s's stubs: batch %v, transaction %v, index %v", tenant, s.batch.reached, s.txn.reached, s.idx.reached)
		}
	}

	want := map[string][]string{
		"kv":          {"row1652-tenant-a", "row1652-tenant-b"},
		"batch":       {"row1652-tenant-b"},
		"transaction": {"row1652-tenant-b"},
		"mvcc":        {"row1652-tenant-b"},
		"index":       {"row1652-tenant-b"},
	}
	seen := reg.seen()
	for service, tenants := range want {
		if strings.Join(seen[service], ",") != strings.Join(tenants, ",") {
			t.Errorf("registry %s asked for tenants %v, want %v", service, seen[service], tenants)
		}
	}
	for service := range seen {
		if _, ok := want[service]; !ok {
			t.Errorf("registry %s asked for tenants %v, want none", service, seen[service])
		}
	}
}

func TestQRDBData_EmbeddedTenantResolvingDataHonoursSDKAndIdentityTenant(t *testing.T) {
	data, reg := newTenantResolvingQRDBData(t)

	sdkCtx := qbtransport.ContextWithTenant(context.Background(), "row1652-tenant-a")
	if err := data.KV().Put(sdkCtx, "row1652/k", []byte("sdk")); err != nil {
		t.Fatalf("SDK-bound KV().Put: %v", err)
	}
	if got, err := reg.stubs("", "row1652-tenant-a").kv.get("row1652/k"); err != nil || string(got) != "sdk" {
		t.Errorf("tenant a's store after an SDK-bound Put = %q, %v, want %q", got, err, "sdk")
	}

	idCtx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{TenantID: "row1652-tenant-b"})
	if err := data.KV().Put(idCtx, "row1652/k", []byte("identity")); err != nil {
		t.Fatalf("identity-bound KV().Put: %v", err)
	}
	if got, err := reg.stubs("", "row1652-tenant-b").kv.get("row1652/k"); err != nil || string(got) != "identity" {
		t.Errorf("tenant b's store after an identity-bound Put = %q, %v, want %q", got, err, "identity")
	}

	reg.forget()
	withIdentity := func(tenant string) context.Context {
		return qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "user", TenantID: tenant})
	}
	refused := map[string]context.Context{
		"go-qrdb and SDK bindings":     qbtransport.ContextWithTenant(qrdbsdk.ContextWithTenant(context.Background(), "row1652-tenant-a"), "row1652-tenant-c"),
		"identity and go-qrdb binding": qrdbsdk.ContextWithTenant(withIdentity("row1652-tenant-b"), "row1652-tenant-c"),
		"identity and SDK binding":     qbtransport.ContextWithTenant(withIdentity("row1652-tenant-b"), "row1652-tenant-c"),
		"identity without a tenant":    withIdentity(""),
	}
	put := qrdbtransport.Op{Type: qrdbtransport.OpPut, Key: []byte("row1652/k"), Value: []byte("c")}
	for name, ctx := range refused {
		if err := data.KV().Put(ctx, "row1652/k", []byte("c")); !sdkerrors.IsForbidden(err) {
			t.Errorf("KV().Put with %s: err %v, want Forbidden", name, err)
		}
		if _, err := data.Batch().ExecuteBatch(ctx, []qrdbtransport.Op{put}); !sdkerrors.IsForbidden(err) {
			t.Errorf("Batch().ExecuteBatch with %s: err %v, want Forbidden", name, err)
		}
		if _, err := data.MVCC().CurrentRevision(ctx); !sdkerrors.IsForbidden(err) {
			t.Errorf("MVCC().CurrentRevision with %s: err %v, want Forbidden", name, err)
		}
	}
	if seen := reg.seen(); len(seen) != 0 {
		t.Errorf("refused calls reached the registry: %v", seen)
	}
}

func TestQRDBData_EmbeddedTenantResolvingDataUnboundCallIsSystem(t *testing.T) {
	data, reg := newTenantResolvingQRDBData(t)
	sys := reg.stubs("", qrdbsdk.SystemTenantID)

	if err := data.KV().Put(context.Background(), "row1652/sys", []byte("system")); err != nil {
		t.Fatalf("unbound KV().Put: %v", err)
	}
	if got, err := sys.kv.get("row1652/sys"); err != nil || string(got) != "system" {
		t.Errorf("system store after an unbound Put = %q, %v, want %q", got, err, "system")
	}
	ctxSys := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
	if got, err := data.KV().Get(ctxSys, "row1652/sys"); err != nil || string(got) != "system" {
		t.Errorf("system-bound KV().Get = %q, %v, want %q", got, err, "system")
	}
	if _, err := data.Index().IndexList(context.Background()); err != nil || !sys.idx.reached {
		t.Errorf("unbound Index().IndexList: err %v, system index reached %v", err, sys.idx.reached)
	}
}
