package serviceplane

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
)

// memGuard arbitrates over an in-memory go-qrdb store the way cas.Writer
// does over a node: Create writes an absent key only, Swap the held value only.
type memGuard struct {
	mu sync.Mutex
	kv *kvstore.Store
	// loseSwaps makes every Swap lose, as a racing node's write would.
	loseSwaps bool
	// loseAfter, when positive, makes every Swap lose once that many
	// Swaps have succeeded; swaps counts the successful ones.
	loseAfter int
	// loseOnce, when positive, makes the one Swap that follows that many
	// successful ones lose; later Swaps succeed.
	loseOnce int
	swaps    int
	// failSwaps makes every Swap answer an error, as an unavailable
	// store would.
	failSwaps bool
	// failed counts the Swaps failSwaps refused.
	failed int
	// beforeDelete, when set, runs as a Delete begins, before it compares:
	// a write it makes is a newer holder's, landing between load and delete.
	beforeDelete func(ctx context.Context, key string)
}

// setFailSwaps turns store errors on every Swap on or off.
func (g *memGuard) setFailSwaps(fail bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failSwaps = fail
}

// failedSwaps answers how many Swaps failSwaps refused.
func (g *memGuard) failedSwaps() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.failed
}

func (g *memGuard) Create(ctx context.Context, key string, value []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok, err := g.kv.Exists(ctx, key); err != nil || ok {
		return false, err
	}
	return true, g.kv.Put(ctx, key, value)
}

func (g *memGuard) Swap(ctx context.Context, key string, held, next []byte) (bool, error) {
	// A write on a cancelled request fails, as it does over the network.
	if err := ctx.Err(); err != nil {
		return false, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failSwaps {
		g.failed++
		return false, errors.New("store unavailable")
	}
	if g.loseSwaps || (g.loseAfter > 0 && g.swaps >= g.loseAfter) {
		return false, nil
	}
	if g.loseOnce > 0 && g.swaps >= g.loseOnce {
		g.loseOnce = 0
		return false, nil
	}
	ok, err := g.kv.CompareAndSwap(ctx, key, held, next)
	if ok && err == nil {
		g.swaps++
	}
	return ok, err
}

// Delete removes key while it still holds held, under the lock every guarded
// write takes, so it compares exactly as Swap does.
func (g *memGuard) Delete(ctx context.Context, key string, held []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if g.beforeDelete != nil {
		g.beforeDelete(ctx, key)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failSwaps {
		g.failed++
		return false, errors.New("store unavailable")
	}
	cur, err := g.kv.Get(ctx, key)
	if qberrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.Equal(cur, held) {
		return false, nil
	}
	return true, g.kv.Delete(ctx, key)
}

// setLoseAfter makes Swaps lose once n more have succeeded; 0 turns it off.
func (g *memGuard) setLoseAfter(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.swaps, g.loseAfter = 0, n
}

// setLoseOnce makes the Swap after the next n successful ones lose.
func (g *memGuard) setLoseOnce(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.swaps, g.loseOnce = 0, n
}

type launcher struct {
	mu        sync.Mutex
	calls     []string
	launchErr error
	haltErr   error
	// config is what a Launch that succeeds records as resolved.
	config []ConfigResolution
	// publishes makes a Launch record the instance's https port.
	publishes bool
	// onLaunch, when set, runs in Launch and its error is Launch's.
	onLaunch func(ctx context.Context) error
	// onHalt, when set, runs after a Halt that succeeds.
	onHalt func()
	// live holds the instances launched and not halted since, keyed
	// name@slot.
	live map[string]bool
}

func (l *launcher) Launch(ctx context.Context, svc *Service) error {
	l.mu.Lock()
	l.calls = append(l.calls, "launch "+svc.Name)
	err, hook := l.launchErr, l.onLaunch
	l.mu.Unlock()
	if hook != nil {
		err = hook(ctx)
	}
	if err == nil {
		l.mu.Lock()
		if l.live == nil {
			l.live = map[string]bool{}
		}
		l.live[svc.Name+"@"+svc.Slot] = true
		svc.Config = l.config
		if l.publishes {
			svc.Published = map[string]string{"https": svc.Name + "@" + svc.Slot + ".node.test:1"}
		}
		l.mu.Unlock()
		svc.Endpoint = svc.Name + "@" + svc.Slot + ":8443"
	}
	return err
}

// running answers the live instances, sorted.
func (l *launcher) running() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, 0, len(l.live))
	for k := range l.live {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (g *memGuard) setLoseSwaps(lose bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loseSwaps = lose
}

func (l *launcher) Halt(_ context.Context, svc *Service) error {
	l.mu.Lock()
	l.calls = append(l.calls, "halt "+svc.Name)
	err, hook := l.haltErr, l.onHalt
	if err == nil {
		delete(l.live, svc.Name+"@"+svc.Slot)
	}
	l.mu.Unlock()
	if err == nil && hook != nil {
		hook()
	}
	return err
}

// ledger records every grant and revoke of every kind, in order.
type ledger struct {
	mu     sync.Mutex
	events []string
}

func (l *ledger) add(e string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

func (l *ledger) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.events, ",")
}

// reset clears the ledger.
func (l *ledger) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = nil
}

type grant struct {
	kind    GrantKind
	ledger  *ledger
	fail    error
	revoked error
	// failRole, when set, fails a Grant for a manifest with that role.
	failRole string
	// revokeDelay makes a Revoke take that long, as a slow issuer would.
	revokeDelay time.Duration
}

func (g *grant) Kind() GrantKind { return g.kind }

func (g *grant) Grant(_ context.Context, m *Manifest, prior string) (string, error) {
	if g.fail != nil {
		return "", g.fail
	}
	if g.failRole != "" && m.Role == g.failRole {
		return "", errors.New("grant refused for role " + m.Role)
	}
	ref := string(g.kind) + ":" + m.Name + ":" + m.Role
	g.ledger.add("grant " + string(g.kind) + " prior=" + prior)
	return ref, nil
}

func (g *grant) Revoke(_ context.Context, _ *Manifest, ref string) error {
	if g.revokeDelay > 0 {
		time.Sleep(g.revokeDelay)
	}
	g.ledger.add("revoke " + ref)
	return g.revoked
}

type fixture struct {
	plane    *Plane
	guard    *memGuard
	launcher *launcher
	ledger   *ledger
	grants   map[GrantKind]*grant
	key      ed25519.PrivateKey
	clockMu  sync.Mutex
	clock    time.Time
}

// advance moves the plane's clock on by d.
func (f *fixture) advance(d time.Duration) {
	f.clockMu.Lock()
	defer f.clockMu.Unlock()
	f.clock = f.clock.Add(d)
}

func (f *fixture) now() time.Time {
	f.clockMu.Lock()
	defer f.clockMu.Unlock()
	return f.clock
}

// newFixture builds a plane over fakes; each opt changes its Config first.
func newFixture(t *testing.T, opts ...func(*Config)) *fixture {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		guard:    &memGuard{kv: kvstore.NewMemory()},
		launcher: &launcher{},
		ledger:   &ledger{},
		grants:   map[GrantKind]*grant{},
		key:      key,
		clock:    time.Unix(1_800_000_000, 0).UTC(),
	}
	store, err := NewStore(f.guard, f.guard.kv)
	if err != nil {
		t.Fatal(err)
	}
	var gs []Grant
	for _, k := range GrantKinds {
		f.grants[k] = &grant{kind: k, ledger: f.ledger}
		gs = append(gs, f.grants[k])
	}
	cfg := Config{
		Store: store, Verifier: Keyring{"k1": pub}, Launcher: f.launcher, Grants: gs,
		Now: f.now,
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	f.plane, err = NewPlane(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) sign(t *testing.T, m *Manifest) *SignedManifest {
	t.Helper()
	sm, err := Sign(m, "k1", f.key)
	if err != nil {
		t.Fatal(err)
	}
	return sm
}

func (f *fixture) deploy(t *testing.T, name string) *Service {
	t.Helper()
	m := validManifest()
	m.Name = name
	svc, err := f.plane.Deploy(apiCtx(), "acme", f.sign(t, m))
	if err != nil {
		t.Fatalf("deploy %s: %v", name, err)
	}
	return svc
}

func validManifest() *Manifest {
	return &Manifest{
		Tenant: "acme",
		Name:   "web",
		Containers: []Container{{
			Name: "web",
			Role: RoleMain,
			Image: Image{
				Reference:  "registry.acme.internal/web",
				Digest:     "sha256:" + strings.Repeat("ab", 32),
				Provenance: "slsa://registry.acme.internal/web/provenance",
			},
		}},
		Policy:    PolicyRefs{Sandbox: "default", Mount: "ro-root", Network: "egress-none"},
		Resources: Resources{MilliCPU: 500, MemoryBytes: 256 << 20},
		Volumes:   []Volume{{Name: "data", MountPath: "/data", SizeBytes: 1 << 30}},
		Ports:     []Port{{Name: "https", Port: 8443, Protocol: "tcp"}},
		Role:      "operator",
		Placement: Placement{Constraints: []placement.Constraint{{Key: "zone", Operator: placement.OperatorIn, Values: []string{"a"}}}},
	}
}

func wantErr(t *testing.T, err, sentinel error) {
	t.Helper()
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want %v", err, sentinel)
	}
}
