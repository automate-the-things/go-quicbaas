package serviceplane

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// scanFailKV is a Reader whose Scan fails.
type scanFailKV struct {
	Reader
	err error
}

func (s *scanFailKV) Scan(context.Context, string, func(string, []byte) error) error { return s.err }

// TestRecover_SurfacesAFailedScan: when the records cannot be listed, Recover
// answers the failure and recovers nothing.
func TestRecover_SurfacesAFailedScan(t *testing.T) {
	f := newFixture(t)
	boom := errors.New("platform shard down")
	store, err := NewStore(f.guard, &scanFailKV{Reader: f.guard.kv, err: boom})
	if err != nil {
		t.Fatal(err)
	}
	f.plane.store = store
	got, err := f.plane.Recover(callertest.APIContext())
	if !errors.Is(err, boom) || got != nil {
		t.Fatalf("Recover = %v, %v; want the scan failure", got, err)
	}
}

// TestHaltExited_RefusesAMissingOrChangedRecord: an exited instance whose
// record is gone, or changed since the scan, is not halted.
func TestHaltExited_RefusesAMissingOrChangedRecord(t *testing.T) {
	f, _ := checkingFixture(t)
	ctx := callertest.APIContext()
	if _, err := f.plane.haltExited(ctx, &Service{Tenant: "acme", Name: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("haltExited(missing) = %v, want ErrNotFound", err)
	}
	f.deploy(t, "web")
	seen, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	changed := *seen
	changed.UpdatedAt = seen.UpdatedAt.Add(-time.Second)
	if _, err := f.plane.haltExited(ctx, &changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("haltExited(changed) = %v, want ErrConflict", err)
	}
	if svc, err := f.plane.Get(ctx, "acme", "web"); err != nil || svc.State != StateRunning {
		t.Fatalf("web after the refused halts = %+v, %v", svc, err)
	}
	got, err := f.plane.haltExited(ctx, seen)
	if err != nil || got.State != StateHalted || got.Reason != exitedReason {
		t.Fatalf("haltExited(seen) = %+v, %v", got, err)
	}
}
