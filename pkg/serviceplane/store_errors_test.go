package serviceplane

import (
	"context"
	"errors"
	"testing"
)

// verdictGuard answers every arbitration with ok and err.
type verdictGuard struct {
	ok  bool
	err error
}

func (g verdictGuard) Create(context.Context, string, []byte) (bool, error) { return g.ok, g.err }
func (g verdictGuard) Swap(context.Context, string, []byte, []byte) (bool, error) {
	return g.ok, g.err
}
func (g verdictGuard) Delete(context.Context, string, []byte) (bool, error) { return g.ok, g.err }

func TestStore_AFailedArbitrationIsAStoreError(t *testing.T) {
	boom := errors.New("raft unavailable")
	s, err := NewStore(verdictGuard{err: boom}, qrdbReader{kv: mapKV{}})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{Tenant: "acme", Name: "web"}
	if _, err := s.create(ctx, svc); !errors.Is(err, ErrStore) || !errors.Is(err, boom) {
		t.Fatalf("create = %v, want ErrStore", err)
	}
	cur := &stored{svc: svc, raw: []byte("{}")}
	if _, err := s.swap(ctx, "stop", cur, svc); !errors.Is(err, ErrStore) {
		t.Fatalf("swap = %v, want ErrStore", err)
	}
	if err := s.remove(ctx, "undeploy", cur); !errors.Is(err, ErrStore) {
		t.Fatalf("remove = %v, want ErrStore", err)
	}
}

func TestStore_ALostRemoveIsSuccessOnlyWhenTheRecordIsGone(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	raw, err := f.guard.kv.Get(ctx, serviceKey("acme", "web"))
	if err != nil {
		t.Fatal(err)
	}
	kv := mapKV{serviceKey("acme", "web"): raw}
	s, err := NewStore(verdictGuard{ok: false}, qrdbReader{kv: kv})
	if err != nil {
		t.Fatal(err)
	}
	cur, err := s.load(ctx, "undeploy", "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.remove(ctx, "undeploy", cur); !errors.Is(err, ErrConflict) {
		t.Fatalf("remove under a newer record = %v, want ErrConflict", err)
	}
	delete(kv, serviceKey("acme", "web"))
	if err := s.remove(ctx, "undeploy", cur); err != nil {
		t.Fatalf("remove of a record already gone = %v, want success", err)
	}
	kv[serviceKey("acme", "web")] = []byte("{not json")
	if err := s.remove(ctx, "undeploy", cur); !errors.Is(err, ErrStore) {
		t.Fatalf("remove over a corrupt record = %v, want ErrStore", err)
	}
}

func TestStore_AnUnreadableRecordIsAStoreError(t *testing.T) {
	kv := mapKV{serviceKey("acme", "web"): []byte("{not json")}
	s, err := NewStore(verdictGuard{ok: true}, qrdbReader{kv: kv})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "acme", "web"); !errors.Is(err, ErrStore) {
		t.Fatalf("get = %v, want ErrStore", err)
	}
	if _, err := s.List(ctx, "acme"); !errors.Is(err, ErrStore) {
		t.Fatalf("list = %v, want ErrStore", err)
	}
	if _, err := s.listAll(ctx); !errors.Is(err, ErrStore) {
		t.Fatalf("list all = %v, want ErrStore", err)
	}
	if _, err := s.Get(ctx, "", "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get without a tenant = %v, want ErrNotFound", err)
	}

	boom := errors.New("raft unavailable")
	down, err := NewStore(verdictGuard{ok: true}, qrdbReader{kv: brokenKV{mapKV: mapKV{}, err: boom}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := down.Get(ctx, "acme", "web"); !errors.Is(err, ErrStore) || !errors.Is(err, boom) {
		t.Fatalf("get over a failed read = %v, want ErrStore", err)
	}
	if _, err := down.listAll(ctx); !errors.Is(err, ErrStore) {
		t.Fatalf("list all over a failed read = %v, want ErrStore", err)
	}
}
