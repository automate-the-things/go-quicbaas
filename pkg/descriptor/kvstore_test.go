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
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/cas"
	"github.com/jeremyhahn/go-quicbaas/pkg/provenance"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// The shard's qrdb reader is the store's reader in a node.
var _ Reader = serviceplane.QRDBReader(nil)

// fakeShard is one go-qrdb shard: a batch lands whole or not at all.
type fakeShard struct {
	transport.KVClient // the methods cas.Writer.Commit does not call

	data     map[string][]byte
	getErr   error
	batchErr error
}

func (s *fakeShard) Get(_ context.Context, key string, _ ...transport.ReadOption) ([]byte, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	if v, ok := s.data[key]; ok {
		return v, nil
	}
	return nil, &transport.KeyNotFoundError{Key: key}
}

func (s *fakeShard) ExecuteBatch(_ context.Context, ops []transport.Op, _ ...transport.WriteOption) (*transport.BatchResponse, error) {
	if s.batchErr != nil {
		return nil, s.batchErr
	}
	for _, op := range ops {
		if op.Type == transport.OpDelete {
			delete(s.data, string(op.Key))
			continue
		}
		s.data[string(op.Key)] = op.Value
	}
	return &transport.BatchResponse{}, nil
}

// shardReader is the store's view of a fakeShard.
type shardReader struct{ s *fakeShard }

func (r shardReader) Get(ctx context.Context, key string) ([]byte, error) {
	v, err := r.s.Get(ctx, key)
	var missing *transport.KeyNotFoundError
	if errors.As(err, &missing) {
		return nil, nil
	}
	return v, err
}

func (r shardReader) Scan(_ context.Context, prefix string, fn func(string, []byte) error) error {
	if r.s.getErr != nil {
		return r.s.getErr
	}
	for _, k := range slices.Sorted(maps.Keys(r.s.data)) {
		if strings.HasPrefix(k, prefix) {
			if err := fn(k, r.s.data[k]); err != nil {
				return err
			}
		}
	}
	return nil
}

// store returns the store a single node builds over the shard: pkg/cas over
// its local transactor.
func (s *fakeShard) store(t *testing.T) *KVStore {
	t.Helper()
	tx, err := cas.NewLocalTransactor(s, s)
	if err != nil {
		t.Fatal(err)
	}
	guard, err := cas.NewWriter(tx, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := NewKVStore(guard, shardReader{s})
	if err != nil {
		t.Fatal(err)
	}
	return st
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
	if _, err := NewKVStore(nil, nil); !errors.Is(err, ErrStore) {
		t.Fatalf("unconfigured: %v", err)
	}
}

func TestKVStoreReadFailureWrapped(t *testing.T) {
	f := newFixture(t)
	f.shard.getErr = errors.New("shard down")
	if _, err := f.store.Get(f.ctx, "t1", Ref{Kind: "K", Name: "a", Namespace: "default"}); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "shard down") {
		t.Fatalf("get: %v", err)
	}
	if _, err := f.store.List(f.ctx, "t1"); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "shard down") {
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

// snapshot is the shard's whole content.
func (s *fakeShard) snapshot() string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(s.data)) {
		b.WriteString(k + "=" + string(s.data[k]) + "\n")
	}
	return b.String()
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
	before := f.shard.snapshot()
	_, err := f.app.Apply(f.ctx, "t1", set, f.docs(docs...), true)
	if !errors.Is(err, want) {
		f.t.Fatalf("Apply() error = %v, want %v", err, want)
	}
	if after := f.shard.snapshot(); after != before {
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
	f.shard.batchErr = errors.New("commit failed")
	f.refused(f.shard.batchErr, "", svc("a", "y"), svc("c", "x"))
	f.shard.batchErr = nil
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
	before := f.shard.snapshot()
	if got := f.apply("", true, svc("a", "x")); got != "unchanged:Service/a.default" {
		t.Fatalf("the second apply did %q", got)
	}
	if f.shard.snapshot() != before {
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
	before := f.shard.snapshot()
	if err := f.store.commit(f.ctx, "t1", p.held, p.writes); !errors.Is(err, ErrConflict) {
		t.Fatalf("commit() error = %v, want ErrConflict", err)
	}
	if f.shard.snapshot() != before {
		t.Fatal("a failed compare changed the store")
	}
}
