package serviceplane

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// leaseGrant is a name grant whose every Grant registers a new lease, as
// the registry does for an expired one. gate, when set, holds the next
// Grant until it is closed.
type leaseGrant struct {
	mu      sync.Mutex
	n       int
	gate    chan struct{}
	entered chan struct{}
	revoked map[string]bool
	// fail, when set, fails every Grant: the registry is unavailable.
	fail error
}

func (g *leaseGrant) setFail(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail = err
}

func (*leaseGrant) Kind() GrantKind { return GrantName }

func (g *leaseGrant) Grant(context.Context, *Manifest, string) (string, error) {
	g.mu.Lock()
	if g.fail != nil {
		err := g.fail
		g.mu.Unlock()
		return "", err
	}
	g.n++
	ref := fmt.Sprintf("lease-%d", g.n)
	gate := g.gate
	g.gate = nil
	g.mu.Unlock()
	if gate != nil {
		close(g.entered)
		<-gate
	}
	return ref, nil
}

func (g *leaseGrant) Revoke(_ context.Context, _ *Manifest, ref string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.revoked[ref] = true
	return nil
}

func (g *leaseGrant) calls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.n
}

func (g *leaseGrant) wasRevoked(ref string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.revoked[ref]
}

func withLeaseGrant(g *leaseGrant) func(*Config) {
	return func(cfg *Config) {
		for i, gr := range cfg.Grants {
			if gr.Kind() == GrantName {
				cfg.Grants[i] = g
			}
		}
	}
}

// TestRenewNames_ConcurrentRenewerNeverTouchesTheRegistry holds one renewer
// inside the name grant and runs a second: the second finds the record
// claimed and neither registers nor revokes a name, and the first stores
// its new lease without anything revoking it.
func TestRenewNames_ConcurrentRenewerNeverTouchesTheRegistry(t *testing.T) {
	c := callertest.APIContext()
	g := &leaseGrant{revoked: map[string]bool{}}
	f := newFixture(t, withLeaseGrant(g))
	f.deploy(t, "web")
	before, err := f.plane.Get(c, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if before.Grants[GrantName] == "" {
		t.Fatal("deploy stored no name")
	}

	release := make(chan struct{})
	g.mu.Lock()
	g.gate, g.entered = release, make(chan struct{})
	entered := g.entered
	g.mu.Unlock()
	type result struct {
		out []*Service
		err error
	}
	first := make(chan result, 1)
	go func() {
		out, err := f.plane.RenewNames(c)
		first <- result{out, err}
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first renewer never reached the name grant")
	}
	calls := g.calls()

	out, err := f.plane.RenewNames(c)
	if err != nil || len(out) != 0 {
		t.Fatalf("second renewer = %+v, %v; want nothing renewed", out, err)
	}
	if got := g.calls(); got != calls {
		t.Fatalf("the second renewer called the name grant (%d calls, want %d)", got, calls)
	}

	close(release)
	r := <-first
	if r.err != nil || len(r.out) != 1 {
		t.Fatalf("first renewer = %+v, %v; want one renewed service", r.out, r.err)
	}
	got, err := f.plane.Get(c, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	live := got.Grants[GrantName]
	if live == before.Grants[GrantName] || live != r.out[0].Grants[GrantName] {
		t.Fatalf("stored name %q, want the first renewer's new lease %q", live, r.out[0].Grants[GrantName])
	}
	if g.wasRevoked(live) {
		t.Fatalf("the live lease %q was revoked", live)
	}
	if got.RenewClaim != nil {
		t.Fatal("the renewal claim was not released")
	}
	if got.State != StateRunning {
		t.Fatalf("state %s, want running", got.State)
	}

	// The released claim lets the next tick renew again.
	if out, err := f.plane.RenewNames(c); err != nil || len(out) != 1 {
		t.Fatalf("renew after release = %+v, %v", out, err)
	}
}

// TestRenewNames_ConcurrentRenewersKeepTheLiveLease races several renewers:
// whatever interleaving the store sees, the lease the record ends with was
// never revoked.
func TestRenewNames_ConcurrentRenewersKeepTheLiveLease(t *testing.T) {
	c := callertest.APIContext()
	g := &leaseGrant{revoked: map[string]bool{}}
	f := newFixture(t, withLeaseGrant(g))
	f.deploy(t, "web")

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = f.plane.RenewNames(c)
		}()
	}
	wg.Wait()
	got, err := f.plane.Get(c, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if g.wasRevoked(got.Grants[GrantName]) {
		t.Fatalf("the live lease %q was revoked by a renewer that lost the record", got.Grants[GrantName])
	}
	if got.RenewClaim != nil {
		t.Fatal("a renewal claim was left on the record")
	}
}

// TestRenewNames_StaleClaimIsTakenOver checks that a renewer that died
// holding the record does not block renewal past the stale-claim window.
func TestRenewNames_StaleClaimIsTakenOver(t *testing.T) {
	c := callertest.APIContext()
	g := &leaseGrant{revoked: map[string]bool{}}
	f := newFixture(t, withLeaseGrant(g))
	f.deploy(t, "web")
	cur, err := f.plane.store.load(c, "test", "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	dead := *cur.svc
	at := f.now()
	dead.RenewClaim = &at
	if _, err := f.plane.store.swap(c, "test", cur, &dead); err != nil {
		t.Fatal(err)
	}
	if out, err := f.plane.RenewNames(c); err != nil || len(out) != 0 {
		t.Fatalf("renew under a live claim = %+v, %v", out, err)
	}
	f.advance(DefaultStaleClaim + time.Second)
	if out, err := f.plane.RenewNames(c); err != nil || len(out) != 1 {
		t.Fatalf("renew past a stale claim = %+v, %v", out, err)
	}
}

// slowGrant wraps a grant whose renewal takes a whole stale-claim window:
// once on is set, each Grant advances the fixture's clock by advance.
type slowGrant struct {
	inner   Grant
	on      atomic.Bool
	advance func()
}

func (g *slowGrant) Kind() GrantKind { return g.inner.Kind() }

func (g *slowGrant) Grant(ctx context.Context, m *Manifest, prior string) (string, error) {
	if g.on.Load() {
		g.advance()
	}
	return g.inner.Grant(ctx, m, prior)
}

func (g *slowGrant) Revoke(ctx context.Context, m *Manifest, ref string) error {
	return g.inner.Revoke(ctx, m, ref)
}

// TestRenewNames_ARenewalRefreshesItsClaimBeforeEachGrant (F14) runs a
// renewal whose RBAC grant takes longer than the stale-claim window, then
// holds it in the name grant: a second renewer still finds a live claim,
// because the first refreshed it before the name grant's work, and never
// touches the registry.
func TestRenewNames_ARenewalRefreshesItsClaimBeforeEachGrant(t *testing.T) {
	c := callertest.APIContext()
	g := &leaseGrant{revoked: map[string]bool{}}
	var slow *slowGrant
	var f *fixture
	f = newFixture(t, withLeaseGrant(g), func(cfg *Config) {
		for i, gr := range cfg.Grants {
			if gr.Kind() == GrantRBAC {
				slow = &slowGrant{inner: gr, advance: func() { f.advance(DefaultStaleClaim + time.Second) }}
				cfg.Grants[i] = slow
			}
		}
	})
	if slow == nil {
		t.Fatal("the fixture has no RBAC grant")
	}
	f.deploy(t, "web")
	slow.on.Store(true)

	release := make(chan struct{})
	g.mu.Lock()
	g.gate, g.entered = release, make(chan struct{})
	entered := g.entered
	g.mu.Unlock()
	first := make(chan error, 1)
	go func() {
		_, err := f.plane.RenewNames(c)
		first <- err
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first renewer never reached the name grant")
	}
	calls := g.calls()
	slow.on.Store(false)

	out, err := f.plane.RenewNames(c)
	if err != nil || len(out) != 0 {
		t.Fatalf("second renewer = %+v, %v; want nothing renewed under the refreshed claim", out, err)
	}
	if got := g.calls(); got != calls {
		t.Fatalf("the second renewer took over a claim the first refreshed (%d name grant calls, want %d)", got, calls)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatalf("first renewer: %v", err)
	}
	got, err := f.plane.Get(c, "acme", "web")
	if err != nil || got.RenewClaim != nil {
		t.Fatalf("after the renewal = %+v, %v; want the claim released", got, err)
	}
}

// TestRenewNames_SkipsAnInstanceWhoseOwnerIsDead (F19): RenewNames renews
// only a record whose owning agent answers that its instance runs. An
// owner the launcher cannot reach, or an exited instance, is not renewed,
// so its name lapses at the lease TTL; an inspect failure is reported.
func TestRenewNames_SkipsAnInstanceWhoseOwnerIsDead(t *testing.T) {
	c := callertest.APIContext()
	g := &leaseGrant{revoked: map[string]bool{}}
	cl := &checkingLauncher{launcher: &launcher{}, exited: map[string]bool{}, errs: map[string]error{}}
	f := newFixture(t, withLeaseGrant(g), func(cfg *Config) { cfg.Launcher = cl })
	for _, name := range []string{"web", "api", "db", "gone"} {
		f.deploy(t, name)
	}
	cl.mu.Lock()
	cl.errs["api"] = fmt.Errorf("owned by node-b, which is down: %w", ErrNodeUnreachable)
	cl.errs["db"] = errors.New("inspect failed")
	cl.exited["gone"] = true
	cl.mu.Unlock()
	calls := g.calls()

	out, err := f.plane.RenewNames(c)
	var check *OwnerCheckError
	if !errors.As(err, &check) || check.Name != "db" {
		t.Fatalf("RenewNames err = %v, want an OwnerCheckError for db", err)
	}
	if len(out) != 1 || out[0].Name != "web" {
		t.Fatalf("renewed %+v, want web only", out)
	}
	if got := g.calls(); got != calls+1 {
		t.Fatalf("name grant calls = %d, want %d: only web's name is renewed", got, calls+1)
	}
}
