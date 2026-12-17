//go:build !integration

package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// buildPebbleStandaloneNode is buildMemoryStandaloneNode on the Pebble
// engine, the backend a standalone deployment runs on.
func buildPebbleStandaloneNode(t *testing.T, nodeOpts ...qrdbnode.NodeOption) *qrdbnode.Node {
	t.Helper()
	cfg := &config.Config{}
	cfg.Storage.Backend = config.StorageBackendPebble
	cfg.Storage.DataDir = t.TempDir()
	qcfg := mustBuildQRDBConfig(t, cfg, false)
	qcfg.Protocols.REST = false
	qcfg.Protocols.GRPC = false
	qcfg.Protocols.QUIC = false
	qcfg.Protocols.Unix = false
	qcfg.Protocols.MCP = false
	serverOpts, _, err := buildXKMSCryptoOptions(cfg, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildXKMSCryptoOptions() error = %v", err)
	}
	node, err := qrdbnode.NewStandaloneNode(context.Background(), qcfg, serverOpts, nodeOpts...)
	if err != nil {
		t.Fatalf("NewStandaloneNode() error = %v", err)
	}
	return node
}

func standaloneServer(t *testing.T, node *qrdbnode.Node, mode string) *Server {
	t.Helper()
	cfg := &config.Config{}
	cfg.Server.Mode = mode
	return &Server{logger: buildTestLogger(t), config: cfg, qrdbNode: node}
}

// catalogRoundTrip puts, reads back and deletes one tenant-scoped catalog
// entry through kv on ctx.
func catalogRoundTrip(t *testing.T, ctx context.Context, kv catalog.KV) {
	t.Helper()
	store, err := catalog.NewKVStorage(kv)
	if err != nil {
		t.Fatalf("NewKVStorage() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	key := "tenant/tenant-a/docs:report.pdf"
	sum := sha256.Sum256([]byte(key))
	entry := catalog.NewCatalogEntry(key, 1024, sum[:])
	entry.PrimaryStore = catalog.StoreLocation{Store: "local", ObjectRef: "/data/" + key}
	entry.TenantID = "tenant-a"
	entry.Status = catalog.StatusActive

	if err := store.PutEntry(ctx, entry); err != nil {
		t.Fatalf("PutEntry() error = %v", err)
	}
	got, err := store.GetEntry(ctx, key)
	if err != nil {
		t.Fatalf("GetEntry() error = %v", err)
	}
	if got.Key != key || got.TenantID != "tenant-a" {
		t.Fatalf("GetEntry() = %q/%q, want %q/tenant-a", got.Key, got.TenantID, key)
	}
	if err := store.DeleteEntry(ctx, key); err != nil {
		t.Fatalf("DeleteEntry() error = %v", err)
	}
	if _, err := store.GetEntry(ctx, key); err == nil {
		t.Fatal("GetEntry() after DeleteEntry() succeeded, want not found")
	}
}

// TestDefaultCatalogKV_StandalonePutGet boots real standalone qrdb nodes and
// commits catalog entries through the KV the server builds for them.
func TestDefaultCatalogKV_StandalonePutGet(t *testing.T) {
	// The nodes carry the service principal and refuse an anonymous call, as
	// production builds them.
	registerQuicbaasServicePrincipalGrant()
	opts := []qrdbnode.NodeOption{
		qrdbnode.WithServicePrincipal(quicbaasServicePrincipal),
		qrdbnode.WithContextBinder(refuseAnonymousCall),
	}
	for name, build := range map[string]func(*testing.T, ...qrdbnode.NodeOption) *qrdbnode.Node{
		"memory": buildMemoryStandaloneNode,
		"pebble": buildPebbleStandaloneNode,
	} {
		t.Run(name, func(t *testing.T) {
			node := build(t, opts...)
			t.Cleanup(func() { closeBindingTestNode(t, node) })
			kv, err := defaultCatalogKV(standaloneServer(t, node, config.ServerModeStandalone))
			if err != nil {
				t.Fatalf("defaultCatalogKV() error = %v", err)
			}
			// The round trip stands in for the catalog task, which runs as
			// the service principal.
			ctx, err := node.ServiceContext(context.Background())
			if err != nil {
				t.Fatalf("ServiceContext() error = %v", err)
			}
			catalogRoundTrip(t, ctx, kv)
		})
	}
}

// deadTransactor is a transaction handle with no servicer behind it.
type deadTransactor struct{ calls int }

var errNoTransactionPlane = errors.New("transaction plane not serviced")

func (d *deadTransactor) ExecuteTransaction(context.Context, *transport.TransactionRequest, ...transport.WriteOption) (*transport.TransactionResponse, error) {
	d.calls++
	return nil, errNoTransactionPlane
}

// TestCatalogTransactor_StandaloneWithoutPlaneCommitsThroughBatch: a
// standalone node whose transaction handle does not answer still gets a
// working catalog, committed atomically through the node's batch plane.
func TestCatalogTransactor_StandaloneWithoutPlaneCommitsThroughBatch(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { closeBindingTestNode(t, node) })
	s := standaloneServer(t, node, config.ServerModeStandalone)
	client := node.Client()

	dead := &deadTransactor{}
	txn, err := s.catalogTransactor(context.Background(), dead, client.Batch(), client.KV())
	if err != nil {
		t.Fatalf("catalogTransactor() error = %v", err)
	}
	if _, ok := txn.(*catalogBatchTransactor); !ok {
		t.Fatalf("catalogTransactor() = %T, want *catalogBatchTransactor", txn)
	}
	callsAfterProbe := dead.calls

	kv, err := catalog.NewQRDBKV(client.KV(), txn, catalog.DefaultQRDBNamespace)
	if err != nil {
		t.Fatalf("NewQRDBKV() error = %v", err)
	}
	catalogRoundTrip(t, context.Background(), kv)
	if dead.calls != callsAfterProbe {
		t.Fatalf("catalog writes reached the dead transaction handle (%d calls after the probe)", dead.calls-callsAfterProbe)
	}
}

// TestCatalogTransactor_StandaloneFallbackSerializesReplacements: on a real
// standalone node with no transaction plane, writers on separate catalog
// storages replace the same entry concurrently. The fallback checks each
// batch's conditions and commits it as one step, so the stored entry is
// indexed exactly once, under its own tenant, and no earlier writer's
// index rows remain.
func TestCatalogTransactor_StandaloneFallbackSerializesReplacements(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { closeBindingTestNode(t, node) })
	s := standaloneServer(t, node, config.ServerModeStandalone)
	client := node.Client()
	ctx := context.Background()

	txn, err := s.catalogTransactor(ctx, &deadTransactor{}, client.Batch(), client.KV())
	if err != nil {
		t.Fatalf("catalogTransactor() error = %v", err)
	}
	const writers = 8
	const rounds = 5
	const key = "ns:race/object"
	tenants := make([]string, writers)
	stores := make([]catalog.Storage, writers)
	for i := range stores {
		kv, err := catalog.NewQRDBKV(client.KV(), txn, "__sys:catalog-race/")
		if err != nil {
			t.Fatalf("NewQRDBKV() error = %v", err)
		}
		st, err := catalog.NewKVStorage(kv)
		if err != nil {
			t.Fatalf("NewKVStorage() error = %v", err)
		}
		stores[i] = st
		tenants[i] = "tenant-" + string(rune('a'+i))
	}

	errs := make(chan error, writers)
	for i := range stores {
		go func(i int) {
			var err error
			for r := 0; r < rounds && err == nil; r++ {
				sum := sha256.Sum256([]byte(tenants[i]))
				e := catalog.NewCatalogEntry(key, 1, sum[:])
				e.TenantID = tenants[i]
				e.PrimaryStore = catalog.StoreLocation{Store: "store-" + tenants[i], ObjectRef: "/o", Status: catalog.LocationStatusActive}
				err = stores[i].PutEntry(ctx, e)
			}
			errs <- err
		}(i)
	}
	for range stores {
		if err := <-errs; err != nil {
			t.Fatalf("PutEntry() error = %v", err)
		}
	}

	got, err := stores[0].GetEntry(ctx, key)
	if err != nil {
		t.Fatalf("GetEntry() error = %v", err)
	}
	var total int64
	for _, tenant := range tenants {
		n, err := stores[0].Indexes().CountByTenant(ctx, tenant)
		if err != nil {
			t.Fatalf("CountByTenant(%s) error = %v", tenant, err)
		}
		want := int64(0)
		if tenant == got.TenantID {
			want = 1
		}
		if n != want {
			t.Errorf("CountByTenant(%s) = %d, want %d (stored tenant %s)", tenant, n, want, got.TenantID)
		}
		total += n
	}
	if total != 1 {
		t.Fatalf("tenant index rows = %d, want 1", total)
	}
}

// TestCatalogTransactor_LivePlaneIsUsed: when the plane answers, the catalog
// commits atomically through it.
func TestCatalogTransactor_LivePlaneIsUsed(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { closeBindingTestNode(t, node) })
	s := standaloneServer(t, node, config.ServerModeStandalone)
	tx := node.Client().Transaction()
	txn, err := s.catalogTransactor(context.Background(), tx, node.Client().Batch(), node.Client().KV())
	if err != nil {
		t.Fatalf("catalogTransactor() error = %v", err)
	}
	if txn != tx {
		t.Fatalf("catalogTransactor() = %T, want the node's transaction client", txn)
	}
}

// TestCatalogTransactor_ClusterWithoutPlaneRefuses: a cluster-like node must
// not write its catalog outside raft.
func TestCatalogTransactor_ClusterWithoutPlaneRefuses(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { closeBindingTestNode(t, node) })
	s := standaloneServer(t, node, config.ServerModeCluster)
	_, err := s.catalogTransactor(context.Background(), &deadTransactor{}, node.Client().Batch(), node.Client().KV())
	if !errors.Is(err, errNoTransactionPlane) {
		t.Fatalf("catalogTransactor() error = %v, want the plane's error", err)
	}
	if _, err := s.catalogTransactor(context.Background(), nil, node.Client().Batch(), node.Client().KV()); !errors.Is(err, ErrCatalogNeedsQRDB) {
		t.Fatalf("catalogTransactor(nil) error = %v, want ErrCatalogNeedsQRDB", err)
	}
}

// TestCatalogTransactor_StandaloneBatchIsAllOrNothing: on a real standalone
// node, a batch whose second op the node rejects leaves nothing of the first.
func TestCatalogTransactor_StandaloneBatchIsAllOrNothing(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { closeBindingTestNode(t, node) })
	s := standaloneServer(t, node, config.ServerModeStandalone)
	client := node.Client()
	ctx := context.Background()

	txn, err := s.catalogTransactor(ctx, &deadTransactor{}, client.Batch(), client.KV())
	if err != nil {
		t.Fatalf("catalogTransactor() error = %v", err)
	}
	const k1 = "__sys:catalog/atomic-test/k1"
	req := &transport.TransactionRequest{SuccessOps: []transport.Op{
		{Type: transport.OpPut, Key: []byte(k1), Value: []byte("v1")},
		{Type: transport.OpPut, Key: []byte{}, Value: []byte("v2")},
	}}
	resp, err := txn.ExecuteTransaction(ctx, req)
	if err == nil {
		t.Fatalf("ExecuteTransaction() = %+v, want an error for the rejected op", resp)
	}
	_, err = client.KV().Get(ctx, k1)
	var notFound *transport.KeyNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("Get(k1) after a failed batch error = %v, want not found", err)
	}
}
