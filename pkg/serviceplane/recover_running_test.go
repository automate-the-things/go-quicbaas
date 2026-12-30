package serviceplane

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// checkingLauncher is a launcher that answers RunningChecker: exited names
// the services whose instance has exited, errs the services it cannot
// inspect.
type checkingLauncher struct {
	*launcher
	mu     sync.Mutex
	exited map[string]bool
	errs   map[string]error
	asked  []string
}

func (c *checkingLauncher) Running(_ context.Context, svc *Service) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, svc.Name)
	if err := c.errs[svc.Name]; err != nil {
		return false, err
	}
	return !c.exited[svc.Name], nil
}

func checkingFixture(t *testing.T) (*fixture, *checkingLauncher) {
	t.Helper()
	cl := &checkingLauncher{launcher: &launcher{}, exited: map[string]bool{}, errs: map[string]error{}}
	f := newFixture(t, func(cfg *Config) { cfg.Launcher = cl })
	return f, cl
}

func TestRecover_MarkHaltedExitedInstance(t *testing.T) {
	f, cl := checkingFixture(t)
	for _, name := range []string{"web", "api", "db", "ok"} {
		f.deploy(t, name)
	}
	cl.mu.Lock()
	cl.exited["web"] = true
	cl.errs["api"] = fmt.Errorf("owned by node-b: %w", ErrNodeUnreachable)
	cl.errs["db"] = errors.New("engine down")
	cl.mu.Unlock()

	got, err := f.plane.Recover(ctx)
	if err == nil || errors.Is(err, ErrNodeUnreachable) {
		t.Fatalf("Recover error = %v, want the engine failure and not the unreachable owner", err)
	}
	if len(got) != 1 || got[0].Name != "web" || got[0].State != StateHalted || got[0].Reason != exitedReason {
		t.Fatalf("Recover = %+v, want web halted as exited", got)
	}
	for _, name := range []string{"api", "db", "ok"} {
		svc, err := f.plane.Get(ctx, "acme", name)
		if err != nil || svc.State != StateRunning {
			t.Fatalf("%s after Recover = %+v, %v: a record not found exited stays running", name, svc, err)
		}
	}
	// The halted record is no longer renewed, and its owner can resume it.
	renewed, _ := f.plane.RenewNames(ctx)
	for _, svc := range renewed {
		if svc.Name == "web" {
			t.Fatalf("RenewNames renewed the exited web: %+v", svc)
		}
	}
	cl.mu.Lock()
	cl.exited["web"] = false
	cl.mu.Unlock()
	if svc, err := f.plane.Resume(ctx, "acme", "web"); err != nil || svc.State != StateRunning {
		t.Fatalf("resume = %+v, %v", svc, err)
	}
}

func TestRecover_WithoutRunningCheckerHaltsNothing(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	got, err := f.plane.Recover(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("Recover = %+v, %v; want nothing recovered", got, err)
	}
	if svc, err := f.plane.Get(ctx, "acme", "web"); err != nil || svc.State != StateRunning {
		t.Fatalf("web = %+v, %v", svc, err)
	}
}

func TestRecover_MarkHaltedSkipsARecordChangedSinceTheScan(t *testing.T) {
	f, _ := checkingFixture(t)
	f.deploy(t, "web")
	seen, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	f.advance(time.Second)
	if _, err := f.plane.Restart(ctx, "acme", "web"); err != nil {
		t.Fatalf("restart: %v", err)
	}
	_, err = f.plane.haltExited(ctx, seen)
	wantErr(t, err, ErrConflict)
	if svc, err := f.plane.Get(ctx, "acme", "web"); err != nil || svc.State != StateRunning {
		t.Fatalf("restarted web = %+v, %v: a new instance is not halted for the old one", svc, err)
	}
}

// One container of a unit that exited leaves the others running with their
// credentials: Recover halts what remains of the instance before it marks
// the record halted.
func TestRecover_HaltsThePartialInstance(t *testing.T) {
	f, cl := checkingFixture(t)
	f.deploy(t, "web")
	cl.mu.Lock()
	cl.exited["web"] = true
	cl.mu.Unlock()
	if _, err := f.plane.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	cl.launcher.mu.Lock()
	calls := append([]string(nil), cl.launcher.calls...)
	cl.launcher.mu.Unlock()
	if len(calls) == 0 || calls[len(calls)-1] != "halt web" {
		t.Fatalf("launcher calls %v, want them to end with halt web", calls)
	}
	for _, inst := range cl.launcher.running() {
		if strings.HasPrefix(inst, "web@") {
			t.Fatalf("live instances %v, want no web", cl.launcher.running())
		}
	}
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateHalted || svc.Reason != exitedReason || svc.Verb != "" {
		t.Fatalf("web after Recover = %+v, %v; want halted as exited, no verb", svc, err)
	}
}

// A halt that fails leaves the record running, so the next pass finds the
// instance not running again and halts it then.
func TestRecover_FailedHaltIsRetried(t *testing.T) {
	f, cl := checkingFixture(t)
	f.deploy(t, "web")
	haltErr := errors.New("engine refused the stop")
	cl.mu.Lock()
	cl.exited["web"] = true
	cl.mu.Unlock()
	cl.launcher.mu.Lock()
	cl.launcher.haltErr = haltErr
	cl.launcher.mu.Unlock()
	if _, err := f.plane.Recover(ctx); !errors.Is(err, haltErr) {
		t.Fatalf("Recover = %v, want the halt's error", err)
	}
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateRunning || svc.Verb != "" {
		t.Fatalf("web after a failed halt = %+v, %v; want running with no verb", svc, err)
	}
	cl.launcher.mu.Lock()
	cl.launcher.haltErr = nil
	cl.launcher.mu.Unlock()
	f.advance(time.Second)
	got, err := f.plane.Recover(ctx)
	if err != nil || len(got) != 1 || got[0].Name != "web" || got[0].State != StateHalted {
		t.Fatalf("second Recover = %+v, %v; want web halted", got, err)
	}
}

// A recovery pass that loses its claim on the record halts nothing.
func TestRecover_LostClaimHaltsNothing(t *testing.T) {
	f, cl := checkingFixture(t)
	f.deploy(t, "web")
	seen, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	f.guard.setLoseSwaps(true)
	_, err = f.plane.haltExited(ctx, seen)
	wantErr(t, err, ErrConflict)
	cl.launcher.mu.Lock()
	defer cl.launcher.mu.Unlock()
	if slices.Contains(cl.launcher.calls, "halt web") {
		t.Fatalf("launcher calls %v: a lost claim halted web", cl.launcher.calls)
	}
}
