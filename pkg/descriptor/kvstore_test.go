package descriptor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/cas"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/provenance"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// The shard's compare-and-swap writer and qrdb reader are the KVStore's
// guard and reader in a node.
var (
	_ Guard  = (*cas.Writer)(nil)
	_ Reader = serviceplane.QRDBReader(nil)
)

// casGuard is the compare-and-swap contract of pkg/cas over a memory KV.
type casGuard struct {
	mu sync.Mutex
	kv *kvstore.Store
}

func (g *casGuard) Create(ctx context.Context, key string, value []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok, err := g.kv.Exists(ctx, key); err != nil || ok {
		return false, err
	}
	return true, g.kv.Put(ctx, key, value)
}

func (g *casGuard) Swap(ctx context.Context, key string, held, next []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.kv.CompareAndSwap(ctx, key, held, next)
}

func (g *casGuard) Delete(ctx context.Context, key string, held []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	cur, err := g.kv.Get(ctx, key)
	if qberrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil || !bytes.Equal(cur, held) {
		return false, err
	}
	return true, g.kv.Delete(ctx, key)
}

func newKVFixture(t *testing.T, tenants ...string) (*fixture, *KVStore, *kvstore.Store) {
	t.Helper()
	f := newFixture(t, tenants...)
	kv := kvstore.NewMemory()
	st, err := NewKVStore(&casGuard{kv: kv}, kv)
	if err != nil {
		t.Fatal(err)
	}
	f.app.Store = st
	return f, st, kv
}

func TestKVStoreApplyDiffPrune(t *testing.T) {
	f, st, _ := newKVFixture(t, "t1", "t2")
	if err := f.reg.Register(pluginKind()); err != nil {
		t.Fatal(err)
	}
	set := []*provenance.Envelope{f.sign("t1", svc("a", "x")), f.sign("t1", widget("w", 1))}
	if _, err := f.app.Apply(f.ctx, "t1", set, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.Apply(f.ctx, "t2", []*provenance.Envelope{f.sign("t2", svc("a", "z"))}, true); err != nil {
		t.Fatal(err)
	}
	p, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", svc("a", "y"))}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := ops(p); got != "update:Service/a.default,prune:Widget/w.tools" {
		t.Fatalf("plan %q", got)
	}
	objs, err := st.List(f.ctx, "t1")
	if err != nil || len(objs) != 1 || !strings.Contains(string(objs[0].Document), `"image":"y"`) || objs[0].Envelope == nil {
		t.Fatalf("t1 state %v %v", objs, err)
	}
	objs, err = st.List(f.ctx, "t2")
	if err != nil || len(objs) != 1 || !strings.Contains(string(objs[0].Document), `"image":"z"`) {
		t.Fatalf("t2 state %v %v", objs, err)
	}
}

func TestKVStoreRefusesARacedWrite(t *testing.T) {
	f, st, _ := newKVFixture(t, "t1")
	if _, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", svc("a", "x"))}, false); err != nil {
		t.Fatal(err)
	}
	ref := Ref{APIVersion: builtinAV, Kind: "Service", Namespace: "default", Name: "a"}
	read, err := st.Get(f.ctx, "t1", ref)
	if err != nil {
		t.Fatal(err)
	}
	// Another writer changes the object after it was read.
	other, _ := st.Get(f.ctx, "t1", ref)
	other.Document = []byte(`{"changed":true}`)
	if err := st.Put(f.ctx, "t1", other); err != nil {
		t.Fatal(err)
	}
	read.Document = []byte(`{"stale":true}`)
	if err := st.Put(f.ctx, "t1", read); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale swap: %v", err)
	}
	if err := st.Delete(f.ctx, "t1", read); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale delete: %v", err)
	}
	// A create of a key that exists is refused.
	if err := st.Put(f.ctx, "t1", &Object{Ref: ref, Writer: Writer{Class: ClassDescriptor}, Document: []byte(`{}`)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("blind create: %v", err)
	}
	if err := st.Delete(f.ctx, "t1", &Object{Ref: ref}); !errors.Is(err, ErrConflict) {
		t.Fatalf("unread delete: %v", err)
	}
	got, err := st.Get(f.ctx, "t1", ref)
	if err != nil || string(got.Document) != `{"changed":true}` {
		t.Fatalf("lost write: %s %v", got.Document, err)
	}
}

func TestKVStoreTenantScope(t *testing.T) {
	_, st, _ := newKVFixture(t)
	ctx := context.Background()
	for _, tn := range []string{"", " ", "a/b"} {
		if _, err := st.List(ctx, tn); !errors.Is(err, ErrTenant) {
			t.Fatalf("list %q: %v", tn, err)
		}
		if err := st.Put(ctx, tn, &Object{}); !errors.Is(err, ErrTenant) {
			t.Fatalf("put %q: %v", tn, err)
		}
	}
	if _, err := st.Get(ctx, "t1", Ref{Kind: "Service", Name: "a", Namespace: "default"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("absent: %v", err)
	}
	if _, err := NewKVStore(nil, nil); !errors.Is(err, ErrStore) {
		t.Fatalf("unconfigured: %v", err)
	}
}

type failingReader struct{}

func (failingReader) Get(context.Context, string) ([]byte, error) {
	return nil, errors.New("shard down")
}
func (failingReader) Scan(context.Context, string, func(string, []byte) error) error {
	return errors.New("shard down")
}

func TestKVStoreReadFailureWrapped(t *testing.T) {
	st, err := NewKVStore(&casGuard{kv: kvstore.NewMemory()}, failingReader{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := st.Get(ctx, "t1", Ref{Kind: "K", Name: "a", Namespace: "default"}); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "shard down") {
		t.Fatalf("get: %v", err)
	}
	if _, err := st.List(ctx, "t1"); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "shard down") {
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
