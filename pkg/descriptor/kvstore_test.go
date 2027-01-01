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

package descriptor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	qrdbkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/provenance"
)

// memStore is one tenant's go-qrdb store: a memory store, which has no
// guarded batch, with go-qrdb's guarded batch added. A batch lands whole or
// not at all, under one mutex. It can be made to fail a read and a batch.
type memStore struct {
	*qrdbkvstore.MemoryKVStore

	mu       sync.Mutex
	getErr   error
	batchErr error
	reversed bool // scan in reverse key order, as a store may
}

var _ qrdbkvstore.MultiGuardedBatchKVStore = (*memStore)(nil)

func newMemStore() *memStore {
	return &memStore{MemoryKVStore: qrdbsdk.NewMemoryKVStore()}
}

func (m *memStore) Get(ctx context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return nil, m.getErr
	}
	return m.MemoryKVStore.Get(ctx, key)
}

func (m *memStore) Scan(ctx context.Context, prefix string, fn func(string, []byte) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return m.getErr
	}
	if !m.reversed {
		return m.MemoryKVStore.Scan(ctx, prefix, fn)
	}
	keys, err := m.MemoryKVStore.List(ctx, prefix)
	if err != nil {
		return err
	}
	slices.Sort(keys)
	for _, k := range slices.Backward(keys) {
		v, err := m.MemoryKVStore.Get(ctx, k)
		if err != nil {
			return err
		}
		if err := fn(k, v); err != nil {
			return err
		}
	}
	return nil
}

func (m *memStore) PutAllIfUnchanged(ctx context.Context, guardKey string, guardValue []byte, writes []qrdbkvstore.KV) (bool, error) {
	return m.PutAllIfAllUnchanged(ctx, []qrdbkvstore.Guard{{Key: guardKey, Value: guardValue}}, writes)
}

// PutAllIfAllUnchanged writes every write while every guard holds: a nil
// guard value means the key must be absent, any other the key must hold it.
func (m *memStore) PutAllIfAllUnchanged(ctx context.Context, guards []qrdbkvstore.Guard, writes []qrdbkvstore.KV) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.batchErr != nil {
		return false, m.batchErr
	}
	for _, g := range guards {
		v, err := m.MemoryKVStore.Get(ctx, g.Key)
		if err != nil {
			return false, err
		}
		if (g.Value == nil) != (v == nil) || !bytes.Equal(g.Value, v) {
			return false, nil
		}
	}
	for _, w := range writes {
		if err := m.MemoryKVStore.Put(ctx, w.Key, w.Value); err != nil {
			return false, err
		}
	}
	return true, nil
}

// tenantStores resolves each tenant to its own store, made on first use. It
// can be made to fail a resolve, and counts them.
type tenantStores struct {
	mu       sync.Mutex
	stores   map[string]qrdbsdk.KVStore
	err      error
	resolved int
}

var _ qrdbsdk.TenantStoreResolver = (*tenantStores)(nil)

func (r *tenantStores) Resolve(_ context.Context, tenant string) (qrdbsdk.KVStore, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resolved++
	if r.err != nil {
		return nil, r.err
	}
	return r.storeLocked(tenant), nil
}

func (r *tenantStores) storeLocked(tenant string) qrdbsdk.KVStore {
	if r.stores == nil {
		r.stores = map[string]qrdbsdk.KVStore{}
	}
	st, ok := r.stores[tenant]
	if !ok {
		st = newMemStore()
		r.stores[tenant] = st
	}
	return st
}

// set makes tenant resolve to st from now on.
func (r *tenantStores) set(tenant string, st qrdbsdk.KVStore) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.storeLocked(tenant)
	r.stores[tenant] = st
}

// mem returns the memory store of tenant.
func (r *tenantStores) mem(t *testing.T, tenant string) *memStore {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.storeLocked(tenant).(*memStore)
	if !ok {
		t.Fatalf("tenant %q does not resolve to a memory store", tenant)
	}
	return m
}

// content is the whole content of one store.
func content(t *testing.T, st qrdbsdk.KVStore) string {
	t.Helper()
	var b strings.Builder
	scan := st.Scan
	if m, ok := st.(*memStore); ok {
		scan = m.MemoryKVStore.Scan
	}
	if err := scan(context.Background(), "", func(k string, v []byte) error {
		b.WriteString(k + "=" + string(v) + "\n")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// snapshot is the content of every tenant's store.
func (r *tenantStores) snapshot(t *testing.T) string {
	t.Helper()
	r.mu.Lock()
	stores := maps.Clone(r.stores)
	r.mu.Unlock()
	var b strings.Builder
	for _, tn := range slices.Sorted(maps.Keys(stores)) {
		if c := content(t, stores[tn]); c != "" {
			b.WriteString("[" + tn + "]\n" + c)
		}
	}
	return b.String()
}

func TestKVStoreTenantScope(t *testing.T) {
	f := newFixture(t)
	for _, tn := range []string{"", " ", "a/b"} {
		if _, err := f.store.List(f.ctx, tn); !errors.Is(err, ErrTenant) {
			t.Fatalf("list %q: %v", tn, err)
		}
		if _, err := f.app.Apply(f.ctx, tn, "", nil, true); !errors.Is(err, ErrTenant) {
			t.Fatalf("apply %q: %v", tn, err)
		}
	}
	if _, err := f.store.Get(f.ctx, "t1", Ref{Kind: "Service", Name: "a", Namespace: "default"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("absent: %v", err)
	}
	if _, err := NewKVStore(nil); !errors.Is(err, ErrStore) {
		t.Fatalf("unconfigured: %v", err)
	}
}

func TestKVStoreReadFailureWrapped(t *testing.T) {
	f := newFixture(t)
	f.stores.mem(t, "t1").getErr = errors.New("store down")
	if _, err := f.store.Get(f.ctx, "t1", Ref{Kind: "K", Name: "a", Namespace: "default"}); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "store down") {
		t.Fatalf("get: %v", err)
	}
	if _, err := f.store.List(f.ctx, "t1"); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "store down") {
		t.Fatalf("list: %v", err)
	}
}

func TestDecodeObjectKeepsTheCause(t *testing.T) {
	_, err := decodeObject("k", []byte("{"))
	var syntax *json.SyntaxError
	if !errors.Is(err, ErrStore) || !errors.As(err, &syntax) {
		t.Fatalf("want ErrStore and *json.SyntaxError, got %v", err)
	}
}

// docs signs documents of tenant t1.
func (f *fixture) docs(docs ...string) []*provenance.Envelope {
	f.t.Helper()
	var out []*provenance.Envelope
	for _, d := range docs {
		out = append(out, f.sign("t1", d))
	}
	return out
}

// apply applies documents to a set of t1 and returns the plan's operations.
func (f *fixture) apply(set string, prune bool, docs ...string) string {
	f.t.Helper()
	p, err := f.app.Apply(f.ctx, "t1", set, f.docs(docs...), prune)
	if err != nil {
		f.t.Fatal(err)
	}
	return ops(p)
}

// refused applies documents that must be refused with want, and fails when
// the refusal stored or removed anything.
func (f *fixture) refused(want error, set string, docs ...string) error {
	f.t.Helper()
	before := f.stores.snapshot(f.t)
	_, err := f.app.Apply(f.ctx, "t1", set, f.docs(docs...), true)
	if !errors.Is(err, want) {
		f.t.Fatalf("Apply() error = %v, want %v", err, want)
	}
	if after := f.stores.snapshot(f.t); after != before {
		f.t.Fatalf("a refused apply changed the store:\n%s\nwas\n%s", after, before)
	}
	return err
}

func svcRef(name string) Ref {
	return Ref{APIVersion: builtinAV, Kind: "Service", Namespace: DefaultNamespace, Name: name}
}

func TestApplySet_FailureMidCommitLeavesTheWholeSetOrNone(t *testing.T) {
	f := newFixture(t, "t1")
	f.apply("", false, svc("a", "x"), svc("b", "x"))
	store := f.stores.mem(t, "t1")
	store.batchErr = errors.New("commit failed")
	f.refused(store.batchErr, "", svc("a", "y"), svc("c", "x"))
	store.batchErr = nil
	if got := f.apply("", true, svc("a", "y"), svc("c", "x")); got != "update:Service/a.default,create:Service/c.default,prune:Service/b.default" {
		t.Fatalf("the apply after the failure did %q", got)
	}
}

func TestApplySet_InvalidDocumentStoresNothing(t *testing.T) {
	f := newFixture(t, "t1")
	f.refused(ErrUnregisteredKind, "", svc("a", "x"), widget("w", 1))
}

func TestApplySet_OtherWriterClassRefused(t *testing.T) {
	f := newFixture(t, "t1")
	f.put("t1", &Object{Ref: svcRef("b"), Writer: Writer{Class: ClassAPI}, Document: []byte(`{}`)})
	f.refused(ErrWriterClass, "", svc("a", "x"), svc("b", "x"))
}

func TestApplySet_OtherSetRefused(t *testing.T) {
	f := newFixture(t, "t1")
	f.apply("blue", false, svc("a", "x"))
	err := f.refused(ErrOtherSet, "green", svc("b", "x"), svc("a", "x"))
	var other *OtherSetError
	if !errors.As(err, &other) || other.Set != "blue" || other.By != "green" || other.Ref != svcRef("a") {
		t.Fatalf("Apply() error = %#v, want both sets named", err)
	}
	// A pruned object is its set's until its record is gone.
	f.apply("blue", true)
	f.refused(ErrOtherSet, "green", svc("a", "x"))
}

func TestApplySet_BadSetNameRefused(t *testing.T) {
	f := newFixture(t, "t1")
	for _, name := range []string{"A", "a/b", "-a"} {
		if _, err := f.app.Apply(f.ctx, "t1", name, nil, false); err == nil || !strings.Contains(err.Error(), "set") {
			t.Fatalf("set %q: %v", name, err)
		}
	}
}

func TestApplySet_SameSetTwiceChangesNothing(t *testing.T) {
	f := newFixture(t, "t1")
	f.apply("", true, svc("a", "x"), svc("b", "x"))
	f.apply("", true, svc("a", "x"))
	before := f.stores.snapshot(f.t)
	if got := f.apply("", true, svc("a", "x")); got != "unchanged:Service/a.default" {
		t.Fatalf("the second apply did %q", got)
	}
	if f.stores.snapshot(f.t) != before {
		t.Fatal("the second apply wrote to the store")
	}
}

func TestPrune_OnlyDescriptorClassOfThisSet(t *testing.T) {
	f := newFixture(t, "t1")
	f.apply("blue", false, svc("a", "x"))
	f.apply("green", false, svc("b", "x"))
	f.put("t1", &Object{Ref: svcRef("c"), Writer: Writer{Class: ClassAPI}, Document: []byte(`{}`)})
	if got := f.apply("green", true); got != "prune:Service/b.default" {
		t.Fatalf("prune of green did %q", got)
	}
	if got := f.keysOf("t1"); got != "Service/a.default=descriptor,Service/b.default=descriptor(deleting),Service/c.default=api" {
		t.Fatalf("after the prune %q", got)
	}
}

func TestPrune_MarksTheRecordDeletingAndKeepsIt(t *testing.T) {
	f := newFixture(t, "t1")
	f.apply("", false, svc("a", "x"))
	f.apply("", true)
	o, err := f.store.Get(f.ctx, "t1", svcRef("a"))
	if err != nil {
		t.Fatal(err)
	}
	if !o.Deleting || o.Generation != 2 || o.Set != DefaultSet || o.Envelope == nil || !strings.Contains(string(o.Document), `"image":"x"`) {
		t.Fatalf("pruned record = %+v, want the same document marked deleting at generation 2", o)
	}
	// Declaring it again takes the mark off.
	if got := f.apply("", true, svc("a", "x")); got != "update:Service/a.default" {
		t.Fatalf("declaring a pruned object did %q", got)
	}
	if got := f.keysOf("t1"); got != "Service/a.default=descriptor" {
		t.Fatalf("after declaring it again %q", got)
	}
}

// hookVerifier runs hook once, after the set's record is read and before any
// object is.
type hookVerifier struct {
	Verifier
	hook func()
}

func (v *hookVerifier) Verify(ctx context.Context, tenant string, env *provenance.Envelope) ([]byte, error) {
	if h := v.hook; h != nil {
		v.hook = nil
		h()
	}
	return v.Verifier.Verify(ctx, tenant, env)
}

func TestApplySet_ConcurrentAppliesOneWins(t *testing.T) {
	f := newFixture(t, "t1")
	f.apply("", false, svc("a", "x"))
	raced := &Applier{Registry: f.reg, Store: f.store, Verifier: &hookVerifier{Verifier: f.ring, hook: func() {
		f.apply("", true, svc("b", "x"))
	}}}
	_, err := raced.Apply(f.ctx, "t1", "", f.docs(svc("c", "x")), true)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("Apply() error = %v, want ErrConflict", err)
	}
	if got := f.keysOf("t1"); got != "Service/a.default=descriptor(deleting),Service/b.default=descriptor" {
		t.Fatalf("after the race %q, want the winner's set alone", got)
	}
}

func TestApplySet_FailedCompareStoresNothing(t *testing.T) {
	f := newFixture(t, "t1")
	f.apply("", false, svc("a", "x"))
	p, err := f.app.Diff(f.ctx, "t1", "", f.docs(svc("a", "y"), svc("b", "x")), false)
	if err != nil {
		t.Fatal(err)
	}
	// Another writer class takes the name between the read and the write.
	f.put("t1", &Object{Ref: svcRef("b"), Writer: Writer{Class: ClassAPI}, Document: []byte(`{}`)})
	before := f.stores.snapshot(f.t)
	if err := f.store.commit(f.ctx, "t1", p.held, p.writes); !errors.Is(err, ErrConflict) {
		t.Fatalf("commit() error = %v, want ErrConflict", err)
	}
	if f.stores.snapshot(f.t) != before {
		t.Fatal("a failed compare changed the store")
	}
}

// Two tenants that declare the same ref and set name each keep their own
// records, in their own store, at keys that do not name the tenant.
func TestKVStore_TenantsKeepTheirOwnRecords(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	f.apply("blue", false, svc("a", "x"), svc("b", "x"))
	if _, err := f.app.Apply(f.ctx, "t2", "blue", []*provenance.Envelope{f.sign("t2", svc("a", "y"))}, false); err != nil {
		t.Fatal(err)
	}
	for tn, image := range map[string]string{"t1": "x", "t2": "y"} {
		o, err := f.store.Get(f.ctx, tn, svcRef("a"))
		if err != nil {
			t.Fatalf("get of %s: %v", tn, err)
		}
		if want := `"image":"` + image + `"`; !strings.Contains(string(o.Document), want) || o.Set != "blue" {
			t.Fatalf("%s reads %+v, want its own document with %s in set blue", tn, o, want)
		}
	}
	ctx := context.Background()
	for tn, want := range map[string][]string{
		"t1": {objectKey(svcRef("a")), objectKey(svcRef("b")), setKey("blue")},
		"t2": {objectKey(svcRef("a")), setKey("blue")},
	} {
		keys, err := f.stores.mem(t, tn).MemoryKVStore.List(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(keys)
		slices.Sort(want)
		if !slices.Equal(keys, want) {
			t.Fatalf("the store of %s holds %v, want %v", tn, keys, want)
		}
	}
	other, err := f.stores.mem(t, "t2").MemoryKVStore.Get(ctx, objectKey(svcRef("a")))
	if err != nil || strings.Contains(string(other), `"image":"x"`) {
		t.Fatalf("the store of t2 holds %s (%v), want none of t1's document", other, err)
	}
	if got := f.keysOf("t2"); got != "Service/a.default=descriptor" {
		t.Fatalf("t2 lists %q", got)
	}
}

// A sealed tenant's store is an error on every call, never a tenant that
// declares nothing, and nothing is written.
func TestKVStore_SealedTenantIsAnError(t *testing.T) {
	f := newFixture(t, "t1")
	f.apply("", false, svc("a", "x"))
	before := f.stores.snapshot(t)
	f.stores.err = fmt.Errorf("resolve: %w", qrdbsdk.ErrTenantStoreSealed)
	sealed := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, qrdbsdk.ErrTenantStoreSealed) || !errors.Is(err, ErrStore) {
			t.Fatalf("%s: error = %v, want ErrStore and ErrTenantStoreSealed", what, err)
		}
	}
	_, err := f.store.Get(f.ctx, "t1", svcRef("a"))
	sealed("get", err)
	_, err = f.store.List(f.ctx, "t1")
	sealed("list", err)
	_, err = f.app.Diff(f.ctx, "t1", "", nil, true)
	sealed("diff with prune", err)
	_, err = f.app.Apply(f.ctx, "t1", "", f.docs(svc("b", "x")), true)
	sealed("apply", err)
	f.stores.err = nil
	if after := f.stores.snapshot(t); after != before {
		t.Fatalf("a sealed tenant's apply changed the store:\n%s\nwas\n%s", after, before)
	}
}

// A store without go-qrdb's guarded batch, or one whose node refuses it, is
// ErrNotAtomic: the set is never written key by key.
func TestKVStore_NoGuardedBatchIsNotAtomic(t *testing.T) {
	t.Run("store without the batch", func(t *testing.T) {
		f := newFixture(t, "t1")
		f.stores.set("t1", qrdbsdk.NewMemoryKVStore())
		f.refused(ErrNotAtomic, "", svc("a", "x"))
		if got := f.stores.snapshot(t); got != "" {
			t.Fatalf("the store holds %q", got)
		}
	})
	t.Run("node refuses the batch", func(t *testing.T) {
		f := newFixture(t, "t1")
		f.stores.mem(t, "t1").batchErr = &qrdbkvstore.GuardedBatchUnsupportedError{Err: errors.New("no transactions")}
		err := f.refused(ErrNotAtomic, "", svc("a", "x"))
		var unsupported *qrdbkvstore.GuardedBatchUnsupportedError
		if !errors.Is(err, ErrStore) || !errors.As(err, &unsupported) {
			t.Fatalf("Apply() error = %v, want ErrStore with the node's refusal", err)
		}
		if got := f.stores.snapshot(t); got != "" {
			t.Fatalf("the store holds %q", got)
		}
	})
}

// The store resolves the tenant's store on every call: when the resolver
// answers another store, the next read reads that one.
func TestKVStore_ResolvesOnEveryCall(t *testing.T) {
	f := newFixture(t, "t1")
	f.apply("", false, svc("a", "x"))
	first := f.stores.mem(t, "t1")
	f.stores.set("t1", newMemStore())
	if got := f.keysOf("t1"); got != "" {
		t.Fatalf("after the resolver moved on, t1 lists %q from the earlier store", got)
	}
	f.stores.set("t1", first)
	if got := f.keysOf("t1"); got != "Service/a.default=descriptor" {
		t.Fatalf("t1 lists %q", got)
	}
	n := f.stores.resolved
	if _, err := f.store.Get(f.ctx, "t1", svcRef("a")); err != nil {
		t.Fatal(err)
	}
	if f.stores.resolved != n+1 {
		t.Fatalf("a read resolved %d times, want once", f.stores.resolved-n)
	}
}

// List answers in key order, whatever order the tenant's store scans in.
func TestKVStore_ListInKeyOrder(t *testing.T) {
	f := newFixture(t, "t1")
	f.apply("", false, svc("a", "x"), svc("c", "x"), svc("b", "x"))
	f.stores.mem(t, "t1").reversed = true
	if got := f.keysOf("t1"); got != "Service/a.default=descriptor,Service/b.default=descriptor,Service/c.default=descriptor" {
		t.Fatalf("t1 lists %q", got)
	}
}
