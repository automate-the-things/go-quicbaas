//go:build !integration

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
	"errors"
	"strings"
	"testing"
	"time"

	qrdbkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// committer is the guarded multi-key commit a project rename discovers by
// assertion.
type committer interface {
	CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (bool, error)
}

// recordingTransactionClient is a go-qrdb TransactionClient double that
// records every transaction it is handed and answers with a scripted result.
type recordingTransactionClient struct {
	requests  []*transport.TransactionRequest
	succeeded bool
	err       error
}

func (c *recordingTransactionClient) ExecuteTransaction(_ context.Context, req *transport.TransactionRequest, _ ...transport.WriteOption) (*transport.TransactionResponse, error) {
	c.requests = append(c.requests, req)
	if c.err != nil {
		return nil, c.err
	}
	return &transport.TransactionResponse{Succeeded: c.succeeded}, nil
}

func TestGuardedSDKKVStore_CommitIfCurrentIsOneTransaction(t *testing.T) {
	client := &recordingTransactionClient{succeeded: true}
	store := &guardedSDKKVStore{tx: client}
	guards := map[string][]byte{"name/new": []byte("hold"), "record/1": []byte("old")}
	puts := map[string][]byte{"name/new": []byte("1"), "record/1": []byte("new")}

	committed, err := store.CommitIfCurrent(context.Background(), guards, puts)
	if err != nil || !committed {
		t.Fatalf("CommitIfCurrent = (%v, %v), want (true, nil)", committed, err)
	}
	if len(client.requests) != 1 {
		t.Fatalf("ExecuteTransaction called %d times, want 1", len(client.requests))
	}
	req := client.requests[0]
	if len(req.Compares) != len(guards) {
		t.Fatalf("got %d compares, want %d", len(req.Compares), len(guards))
	}
	for _, cmp := range req.Compares {
		want, ok := guards[string(cmp.Key)]
		if !ok {
			t.Fatalf("compare on unexpected key %q", cmp.Key)
		}
		if cmp.Target != transport.CompareValue || cmp.Result != transport.CompareEqual || string(cmp.Value) != string(want) {
			t.Errorf("compare on %q = (%v, %v, %q), want value-equal %q", cmp.Key, cmp.Target, cmp.Result, cmp.Value, want)
		}
	}
	if len(req.SuccessOps) != len(puts) {
		t.Fatalf("got %d success ops, want %d", len(req.SuccessOps), len(puts))
	}
	for _, op := range req.SuccessOps {
		want, ok := puts[string(op.Key)]
		if !ok {
			t.Fatalf("success op on unexpected key %q", op.Key)
		}
		if op.Type != transport.OpPut || string(op.Value) != string(want) {
			t.Errorf("success op on %q = (%v, %q), want put %q", op.Key, op.Type, op.Value, want)
		}
	}
	if len(req.FailureOps) != 0 {
		t.Errorf("got %d failure ops, want none", len(req.FailureOps))
	}
}

func TestGuardedSDKKVStore_CommitIfCurrentReportsALostGuard(t *testing.T) {
	store := &guardedSDKKVStore{tx: &recordingTransactionClient{succeeded: false}}

	committed, err := store.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("stale")}, map[string][]byte{"k": []byte("next")})
	if err != nil || committed {
		t.Fatalf("CommitIfCurrent = (%v, %v), want (false, nil)", committed, err)
	}
}

func TestGuardedSDKKVStore_CommitIfCurrentReturnsTheSDKError(t *testing.T) {
	cause := errors.New("not leader")
	store := &guardedSDKKVStore{tx: &recordingTransactionClient{err: cause}}

	committed, err := store.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("v")}, map[string][]byte{"k": []byte("next")})
	if !errors.Is(err, cause) || committed {
		t.Fatalf("CommitIfCurrent = (%v, %v), want (false, the SDK's error)", committed, err)
	}
	if !strings.Contains(err.Error(), "guarded commit") {
		t.Fatalf("CommitIfCurrent error %q does not name the failed operation", err)
	}
}

// nilResponseTransactionClient answers a transaction with neither a response
// nor an error: a broken client, never read as a commit.
type nilResponseTransactionClient struct{}

func (nilResponseTransactionClient) ExecuteTransaction(context.Context, *transport.TransactionRequest, ...transport.WriteOption) (*transport.TransactionResponse, error) {
	return nil, nil
}

func TestGuardedSDKKVStore_CommitIfCurrentRefusesANilResponse(t *testing.T) {
	store := &guardedSDKKVStore{tx: nilResponseTransactionClient{}}

	committed, err := store.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("v")}, map[string][]byte{"k": []byte("next")})
	if err == nil || committed {
		t.Fatalf("CommitIfCurrent with no response = (%v, %v), want (false, an error)", committed, err)
	}
}

func TestGuardedSDKKVStore_CommitIfCurrentRefusesWithoutATransactionClient(t *testing.T) {
	store := &guardedSDKKVStore{}

	committed, err := store.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("v")}, map[string][]byte{"k": []byte("next")})
	if !errors.Is(err, kvstore.ErrNoTransaction) || committed {
		t.Fatalf("CommitIfCurrent without a client = (%v, %v), want (false, ErrNoTransaction)", committed, err)
	}
}

// TestSDKKVStore_EmbeddedNodeCommitsIfCurrent runs the commit through
// newSDKKVStore on a real standalone node: the commit applies while every guard
// holds and writes nothing once one has changed.
func TestSDKKVStore_EmbeddedNodeCommitsIfCurrent(t *testing.T) {
	store := createTestSDKKVStore(t)
	kv, ok := store.(committer)
	if !ok {
		t.Fatalf("%T over the embedded transport does not expose CommitIfCurrent", store)
	}
	ctx := context.Background()
	if err := store.Put(ctx, "tx-a", []byte("a1")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := store.Put(ctx, "tx-b", []byte("b1")); err != nil {
		t.Fatalf("Put: %v", err)
	}

	committed, err := kv.CommitIfCurrent(ctx,
		map[string][]byte{"tx-a": []byte("a1"), "tx-b": []byte("b1")},
		map[string][]byte{"tx-a": []byte("a2"), "tx-b": []byte("b2")})
	if err != nil || !committed {
		t.Fatalf("commit on held values = (%v, %v), want (true, nil)", committed, err)
	}
	committed, err = kv.CommitIfCurrent(ctx,
		map[string][]byte{"tx-a": []byte("a2"), "tx-b": []byte("b1")},
		map[string][]byte{"tx-a": []byte("a3"), "tx-b": []byte("b3")})
	if err != nil || committed {
		t.Fatalf("commit on a stale guard = (%v, %v), want (false, nil)", committed, err)
	}
	for key, want := range map[string]string{"tx-a": "a2", "tx-b": "b2"} {
		got, err := store.Get(ctx, key)
		if err != nil || string(got) != want {
			t.Fatalf("Get(%s) = (%q, %v), want (%s, nil)", key, got, err, want)
		}
	}
}

// TestSDKKVStore_BaseStoreDoesNotPromoteTheCommit: a transport without the
// guarded verbs yields a store without a commit, never an emulated one.
func TestSDKKVStore_BaseStoreDoesNotPromoteTheCommit(t *testing.T) {
	if _, ok := any(&sdkKVStore{}).(committer); ok {
		t.Fatal("the unguarded sdkKVStore exposes CommitIfCurrent")
	}
}

// staticTenantResolver resolves every tenant to one store.
type staticTenantResolver struct{ store interfaces.KVStore }

func (r staticTenantResolver) Resolve(context.Context, string) (interfaces.KVStore, error) {
	return r.store, nil
}

func TestTenantRoutingKVStore_CommitIfCurrentForwardsOrRefuses(t *testing.T) {
	client := &recordingTransactionClient{succeeded: true}
	routed := &tenantRoutingKVStore{resolver: staticTenantResolver{store: &guardedSDKKVStore{tx: client}}}
	committed, err := routed.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("v")}, map[string][]byte{"k": []byte("next")})
	if err != nil || !committed || len(client.requests) != 1 {
		t.Fatalf("forwarded commit = (%v, %v) with %d transactions, want (true, nil) with 1", committed, err, len(client.requests))
	}

	bare := &tenantRoutingKVStore{resolver: staticTenantResolver{store: &sdkKVStore{}}}
	committed, err = bare.CommitIfCurrent(context.Background(),
		map[string][]byte{"k": []byte("v")}, map[string][]byte{"k": []byte("next")})
	if !errors.Is(err, kvstore.ErrNoTransaction) || committed {
		t.Fatalf("commit on a store without a transaction = (%v, %v), want (false, ErrNoTransaction)", committed, err)
	}
}

// requireTenantKeyAbsent fails unless key is absent from the store as seen
// by ctx's tenant.
func requireTenantKeyAbsent(t *testing.T, ctx context.Context, store interfaces.KVStore, key string) {
	t.Helper()
	got, err := store.Get(ctx, key)
	if err == nil || !hasErrorCode(err, qberrors.ErrNotFound) {
		t.Fatalf("Get(%q) = (%q, %v), want a not-found error", key, got, err)
	}
}

// requireTenantKey fails unless key holds want in the store as seen by ctx's
// tenant.
func requireTenantKey(t *testing.T, ctx context.Context, store interfaces.KVStore, key, want string) {
	t.Helper()
	got, err := store.Get(ctx, key)
	if err != nil || string(got) != want {
		t.Fatalf("Get(%q) = (%q, %v), want (%q, nil)", key, got, err, want)
	}
}

// The tenant-routed store over a real node commits a guarded multi-key write
// through the tenant store's guarded batch: every put lands while the guards
// hold, nothing lands when one guard is stale or names an absent key, and the
// writes stay inside the tenant.
func TestTenantRoutingKVStore_CommitIfCurrentOnNodeStore(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { _ = node.Close() })
	store := (&Server{logger: buildTestLogger(t), qrdbNode: node}).tenantRoutedKVStore()
	routed, ok := store.(committer)
	if !ok {
		t.Fatalf("the tenant-routed store %T has no CommitIfCurrent", store)
	}
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	if err := store.Put(ctx, "commit/guard", []byte("v1")); err != nil {
		t.Fatalf("seed the guard key: %v", err)
	}

	committed, err := routed.CommitIfCurrent(ctx,
		map[string][]byte{"commit/guard": []byte("v1")},
		map[string][]byte{"commit/guard": []byte("v2"), "commit/other": []byte("w")})
	if err != nil || !committed {
		t.Fatalf("commit under current guards = (%v, %v), want (true, nil)", committed, err)
	}
	requireTenantKey(t, ctx, store, "commit/guard", "v2")
	requireTenantKey(t, ctx, store, "commit/other", "w")

	committed, err = routed.CommitIfCurrent(ctx,
		map[string][]byte{"commit/guard": []byte("v1")},
		map[string][]byte{"commit/guard": []byte("v3"), "commit/stale": []byte("x")})
	if err != nil || committed {
		t.Fatalf("commit under a stale guard = (%v, %v), want (false, nil)", committed, err)
	}
	requireTenantKey(t, ctx, store, "commit/guard", "v2")
	requireTenantKeyAbsent(t, ctx, store, "commit/stale")

	for name, value := range map[string][]byte{"nil": nil, "empty": {}} {
		committed, err = routed.CommitIfCurrent(ctx,
			map[string][]byte{"commit/absent": value},
			map[string][]byte{"commit/absent-write": []byte("z")})
		if err != nil || committed {
			t.Fatalf("commit under a %s guard on an absent key = (%v, %v), want (false, nil)", name, committed, err)
		}
		requireTenantKeyAbsent(t, ctx, store, "commit/absent-write")
	}

	other := tenantctx.WithTenant(context.Background(), "globex")
	requireTenantKeyAbsent(t, other, store, "commit/guard")
	requireTenantKeyAbsent(t, other, store, "commit/other")
}

// fakeMultiGuardedStore is a go-qrdb store that offers only the multi-guarded
// batch: it records the batch it is handed and answers with a scripted result.
type fakeMultiGuardedStore struct {
	qrdbkvstore.MultiGuardedBatchKVStore
	guards  []qrdbkvstore.Guard
	writes  []qrdbkvstore.KV
	applied bool
	err     error
}

func (f *fakeMultiGuardedStore) PutAllIfAllUnchanged(_ context.Context, guards []qrdbkvstore.Guard, writes []qrdbkvstore.KV) (bool, error) {
	f.guards, f.writes = guards, writes
	return f.applied, f.err
}

// A tenant store without CommitIfCurrent commits through its multi-guarded
// batch: guards and writes arrive in key order with non-nil guard values, a
// node that refuses the batch is ErrNoTransaction, and any other error is
// wrapped with its cause kept.
func TestTenantRoutingKVStore_CommitIfCurrentGuardedBatch(t *testing.T) {
	ctx := context.Background()
	fake := &fakeMultiGuardedStore{applied: true}
	routed := &tenantRoutingKVStore{resolver: staticTenantResolver{store: fake}}

	committed, err := routed.CommitIfCurrent(ctx,
		map[string][]byte{"g/b": []byte("2"), "g/a": nil, "g/c": {}},
		map[string][]byte{"w/z": []byte("26"), "w/a": []byte("1")})
	if err != nil || !committed {
		t.Fatalf("commit = (%v, %v), want (true, nil)", committed, err)
	}
	wantGuards := []string{"g/a", "g/b", "g/c"}
	if len(fake.guards) != len(wantGuards) {
		t.Fatalf("guards = %v, want keys %v", fake.guards, wantGuards)
	}
	for i, guard := range fake.guards {
		if guard.Key != wantGuards[i] || guard.Value == nil {
			t.Fatalf("guard %d = {%q, %v}, want key %q with a non-nil value", i, guard.Key, guard.Value, wantGuards[i])
		}
	}
	if string(fake.guards[1].Value) != "2" {
		t.Fatalf("guard g/b value = %q, want 2", fake.guards[1].Value)
	}
	if len(fake.writes) != 2 || fake.writes[0].Key != "w/a" || string(fake.writes[0].Value) != "1" ||
		fake.writes[1].Key != "w/z" || string(fake.writes[1].Value) != "26" {
		t.Fatalf("writes = %v, want w/a=1 then w/z=26", fake.writes)
	}

	fake.applied = false
	committed, err = routed.CommitIfCurrent(ctx, map[string][]byte{"g": []byte("1")}, map[string][]byte{"w": []byte("1")})
	if err != nil || committed {
		t.Fatalf("commit under a lost guard = (%v, %v), want (false, nil)", committed, err)
	}

	fake.err = &qrdbkvstore.GuardedBatchUnsupportedError{Err: errors.New("no transaction subsystem")}
	committed, err = routed.CommitIfCurrent(ctx, map[string][]byte{"g": []byte("1")}, map[string][]byte{"w": []byte("1")})
	if !errors.Is(err, kvstore.ErrNoTransaction) || committed {
		t.Fatalf("commit on a node without guarded batches = (%v, %v), want (false, ErrNoTransaction)", committed, err)
	}

	cause := errors.New("proposal timed out")
	fake.err = cause
	committed, err = routed.CommitIfCurrent(ctx, map[string][]byte{"g": []byte("1")}, map[string][]byte{"w": []byte("1")})
	if !errors.Is(err, cause) || committed {
		t.Fatalf("commit on a failing store = (%v, %v), want (false, the wrapped cause)", committed, err)
	}
	if errors.Is(err, kvstore.ErrNoTransaction) {
		t.Fatalf("a failed commit must not read as a missing transaction: %v", err)
	}
}

// A project rename runs on the tenant-routed store of a real node: the
// renamed project reads back by ID and by its new name, and the old name is
// free for another project.
func TestProjectRename_OnTenantRoutedStore(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { _ = node.Close() })
	kv := (&Server{logger: buildTestLogger(t), qrdbNode: node}).tenantRoutedKVStore()
	projects := orchestration.NewProjectStore(kv)
	ctx := writerclass.WithWriter(tenantctx.WithTenant(context.Background(), "acme"),
		writerclass.Record{Class: writerclass.ClassAPI})

	project := &orchestration.Project{
		ID: "project-1", TenantID: "acme", Name: "alpha",
		Workspace: orchestration.ProjectWorkspace{FleetNodeID: "agent-1", Path: "/workspace/alpha"},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := projects.Create(ctx, project); err != nil {
		t.Fatalf("create alpha: %v", err)
	}
	renamed := *project
	renamed.Name = "beta"
	renamed.UpdatedAt = time.Now().UTC()
	if err := projects.Update(ctx, &renamed); err != nil {
		t.Fatalf("rename alpha to beta: %v", err)
	}

	byID, err := projects.Get(ctx, "acme", "project-1")
	if err != nil || byID.Name != "beta" {
		t.Fatalf("Get by ID = (%+v, %v), want the project named beta", byID, err)
	}
	byName, err := projects.GetByName(ctx, "acme", "beta")
	if err != nil || byName.ID != "project-1" {
		t.Fatalf("GetByName(beta) = (%+v, %v), want project-1", byName, err)
	}

	again := &orchestration.Project{
		ID: "project-2", TenantID: "acme", Name: "alpha",
		Workspace: orchestration.ProjectWorkspace{FleetNodeID: "agent-1", Path: "/workspace/alpha2"},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := projects.Create(ctx, again); err != nil {
		t.Fatalf("create a project under the released name alpha: %v", err)
	}
	byName, err = projects.GetByName(ctx, "acme", "alpha")
	if err != nil || byName.ID != "project-2" {
		t.Fatalf("GetByName(alpha) = (%+v, %v), want project-2", byName, err)
	}
}
