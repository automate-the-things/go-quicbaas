package serviceplane

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
)

// gatedManifest is validManifest whose container has a readiness probe.
func gatedManifest() *Manifest {
	m := validManifest()
	m.Containers[0].ReadinessProbe = execProbed().Containers[2].ReadinessProbe
	return m
}

func deployManifest(t *testing.T, f *fixture, m *Manifest) *Service {
	t.Helper()
	svc, err := f.plane.Deploy(apiCtx(), "acme", f.sign(t, m))
	if err != nil {
		t.Fatalf("deploy %s: %v", m.Name, err)
	}
	return svc
}

func getWeb(t *testing.T, f *fixture) *Service {
	t.Helper()
	svc, err := f.plane.Get(apiCtx(), "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func setReady(t *testing.T, f *fixture, slot string, ready bool, reason string) {
	t.Helper()
	if err := f.plane.SetReady(WithSlot(apiCtx(), slot), "acme", "web", ready, reason); err != nil {
		t.Fatalf("SetReady(%q, %v): %v", slot, ready, err)
	}
}

// nameGrants counts the name grants in the ledger.
func nameGrants(f *fixture) int {
	return strings.Count(f.ledger.String(), "grant "+string(GrantName)+" ")
}

// switchToSlot fills slot with m and makes it the active one.
func switchToSlot(t *testing.T, f *fixture, slot string, m *Manifest) {
	t.Helper()
	if err := f.plane.FillSlot(apiCtx(), 1, slot, &Release{Kind: ReleaseService, Version: slot, Manifest: *m}); err != nil {
		t.Fatalf("fill slot %s: %v", slot, err)
	}
	if err := f.plane.SwitchSlot(apiCtx(), 1, "acme", "web", slot); err != nil {
		t.Fatalf("switch to slot %s: %v", slot, err)
	}
}

// TestPlane_NameWaitsForFirstReady: a service with a readiness or a startup
// probe runs without its registry name until its first ready report; one
// without a probe is registered at its launch.
func TestPlane_NameWaitsForFirstReady(t *testing.T) {
	startup := validManifest()
	startup.Containers[0].StartupProbe = execProbed().Containers[2].StartupProbe
	for name, m := range map[string]*Manifest{"readiness": gatedManifest(), "startup": startup} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			deployManifest(t, f, m)
			svc := getWeb(t, f)
			if svc.State != StateRunning || svc.Grants[GrantName] != "" || svc.Unready == "" {
				t.Fatalf("deployed: state %s, name %q, unready %q; want running, no name, a reason", svc.State, svc.Grants[GrantName], svc.Unready)
			}
			if n := nameGrants(f); n != 0 {
				t.Fatalf("%d name grants before the first ready report: %s", n, f.ledger)
			}
			setReady(t, f, "", true, "")
			svc = getWeb(t, f)
			if svc.Grants[GrantName] == "" || svc.Unready != "" || svc.RenewClaim != nil {
				t.Fatalf("ready: name %q, unready %q, claim %v; want a name alone", svc.Grants[GrantName], svc.Unready, svc.RenewClaim)
			}
			if n := nameGrants(f); n != 1 {
				t.Fatalf("%d name grants after the first ready report, want 1: %s", n, f.ledger)
			}
			// A second ready report changes nothing.
			setReady(t, f, "", true, "")
			if n := nameGrants(f); n != 1 {
				t.Fatalf("%d name grants after a second ready report, want 1", n)
			}
		})
	}
	t.Run("no probe", func(t *testing.T) {
		f := newFixture(t)
		svc := f.deploy(t, "web")
		if svc.Grants[GrantName] == "" || svc.Unready != "" || nameGrants(f) != 1 {
			t.Fatalf("name %q, unready %q, ledger %s; want it registered at launch", svc.Grants[GrantName], svc.Unready, f.ledger)
		}
	})
	t.Run("restart", func(t *testing.T) {
		f := newFixture(t)
		deployManifest(t, f, gatedManifest())
		setReady(t, f, "", true, "")
		held := getWeb(t, f).Grants[GrantName]
		f.ledger.reset()
		if _, err := f.plane.Restart(apiCtx(), "acme", "web"); err != nil {
			t.Fatal(err)
		}
		svc := getWeb(t, f)
		if svc.Grants[GrantName] != "" || svc.Unready == "" || svc.State != StateRunning {
			t.Fatalf("restarted: state %s, name %q, unready %q; want the new instance to wait", svc.State, svc.Grants[GrantName], svc.Unready)
		}
		if got := f.ledger.String(); !strings.Contains(got, "revoke "+held) || nameGrants(f) != 0 {
			t.Fatalf("ledger %s, want the earlier instance's name revoked", got)
		}
	})
	t.Run("restart with a failing revoke", func(t *testing.T) {
		f := newFixture(t)
		deployManifest(t, f, gatedManifest())
		setReady(t, f, "", true, "")
		held := getWeb(t, f).Grants[GrantName]
		f.grants[GrantName].revoked = errors.New("registry unavailable")
		_, err := f.plane.Restart(apiCtx(), "acme", "web")
		wantErr(t, err, ErrGrant)
		svc := getWeb(t, f)
		if svc.State != StateHalted || svc.Grants[GrantName] != held {
			t.Fatalf("state %s, name %q; want halted with the name %q still on the record", svc.State, svc.Grants[GrantName], held)
		}
		if live := f.launcher.running(); len(live) != 0 {
			t.Fatalf("instances %v left running", live)
		}
	})
}

// TestPlane_UnreadyInstanceLeavesTheRegistry: a not-ready report revokes the
// name and nothing else, once; a revoke that fails is retried by the next
// report.
func TestPlane_UnreadyInstanceLeavesTheRegistry(t *testing.T) {
	f := newFixture(t)
	deployManifest(t, f, gatedManifest())
	setReady(t, f, "", true, "")
	before := getWeb(t, f)
	held := before.Grants[GrantName]
	f.ledger.reset()
	f.advance(time.Second)

	setReady(t, f, "", false, "container web: exit code 1")
	svc := getWeb(t, f)
	if got := f.ledger.String(); got != "revoke "+held {
		t.Fatalf("ledger %q, want only the name's revoke", got)
	}
	if svc.State != StateRunning || svc.Unready != "container web: exit code 1" || svc.RenewClaim != nil {
		t.Fatalf("state %s, unready %q, claim %v; want running with the reason", svc.State, svc.Unready, svc.RenewClaim)
	}
	if !svc.UpdatedAt.Equal(f.now()) {
		t.Fatalf("updated at %v, want %v", svc.UpdatedAt, f.now())
	}
	for _, k := range GrantKinds {
		want := before.Grants[k]
		if k == GrantName {
			want = ""
		}
		if svc.Grants[k] != want {
			t.Fatalf("%s grant %q, want %q", k, svc.Grants[k], want)
		}
	}

	// The same report again changes nothing.
	f.advance(time.Second)
	setReady(t, f, "", false, "container web: exit code 1")
	if again := getWeb(t, f); f.ledger.String() != "revoke "+held || !again.UpdatedAt.Equal(svc.UpdatedAt) {
		t.Fatalf("a repeated report: ledger %q, updated at %v; want no change", f.ledger, again.UpdatedAt)
	}

	// A revoke that fails keeps the reference for the next report.
	setReady(t, f, "", true, "")
	f.grants[GrantName].revoked = errors.New("registry unavailable")
	err := f.plane.SetReady(apiCtx(), "acme", "web", false, "")
	wantErr(t, err, ErrGrant)
	svc = getWeb(t, f)
	if svc.Grants[GrantName] != held || svc.Unready != "not ready" || svc.RenewClaim != nil {
		t.Fatalf("after a failed revoke: name %q, unready %q, claim %v; want the name kept and no claim", svc.Grants[GrantName], svc.Unready, svc.RenewClaim)
	}
	f.grants[GrantName].revoked = nil
	f.ledger.reset()
	setReady(t, f, "", false, "")
	if svc = getWeb(t, f); svc.Grants[GrantName] != "" || f.ledger.String() != "revoke "+held {
		t.Fatalf("the next report: name %q, ledger %q; want the name revoked", svc.Grants[GrantName], f.ledger)
	}
}

// routeGrant is a name grant that records what each registration saw.
type routeGrant struct {
	*grant
	slot, endpoint, role string
}

func (g *routeGrant) Grant(ctx context.Context, m *Manifest, prior string) (string, error) {
	g.slot, g.endpoint, g.role = SlotOf(ctx), EndpointOf(ctx), m.Role
	return g.grant.Grant(ctx, m, prior)
}

// TestPlane_ReadyInstanceReturns: an instance that is ready again is
// registered at the endpoint, for the slot and with the manifest it runs.
func TestPlane_ReadyInstanceReturns(t *testing.T) {
	g := &routeGrant{}
	f := newFixture(t, func(cfg *Config) {
		for i, gr := range cfg.Grants {
			if gr.Kind() == GrantName {
				g.grant = gr.(*grant)
				cfg.Grants[i] = g
			}
		}
	})
	deployManifest(t, f, gatedManifest())
	check := func(slot, role string) {
		t.Helper()
		*g = routeGrant{grant: g.grant}
		setReady(t, f, slot, true, "")
		svc := getWeb(t, f)
		if svc.Grants[GrantName] == "" || svc.Unready != "" {
			t.Fatalf("name %q, unready %q; want it registered", svc.Grants[GrantName], svc.Unready)
		}
		if g.slot != slot || g.endpoint != svc.Endpoint || g.endpoint == "" || g.role != role {
			t.Fatalf("registered slot %q at %q as %q, want slot %q at %q as %q", g.slot, g.endpoint, g.role, slot, svc.Endpoint, role)
		}
	}
	check("", "operator")
	setReady(t, f, "", false, "down")
	check("", "operator")

	m := gatedManifest()
	m.Role = "user"
	switchToSlot(t, f, "a", m)
	setReady(t, f, "a", false, "down")
	check("a", "user")

	// A registration that fails leaves the service waiting, with no claim.
	setReady(t, f, "a", false, "down")
	f.grants[GrantName].fail = errors.New("registry unavailable")
	wantErr(t, f.plane.SetReady(WithSlot(apiCtx(), "a"), "acme", "web", true, ""), ErrGrant)
	if svc := getWeb(t, f); svc.Unready != "down" || svc.RenewClaim != nil || svc.Grants[GrantName] != "" {
		t.Fatalf("after a failed grant: unready %q, claim %v, name %q", svc.Unready, svc.RenewClaim, svc.Grants[GrantName])
	}
	f.grants[GrantName].fail = nil
	check("a", "user")
}

// TestPlane_SetReadyWithoutANameGrant: a plane without a registry keeps the
// record's readiness and calls no grant.
func TestPlane_SetReadyWithoutANameGrant(t *testing.T) {
	f := newFixture(t)
	delete(f.plane.grants, GrantName)
	deployManifest(t, f, gatedManifest())
	f.ledger.reset()
	setReady(t, f, "", true, "")
	if svc := getWeb(t, f); svc.Unready != "" {
		t.Fatalf("unready %q after a ready report", svc.Unready)
	}
	setReady(t, f, "", false, "down")
	if svc := getWeb(t, f); svc.Unready != "down" {
		t.Fatalf("unready %q after a not-ready report", svc.Unready)
	}
	if got := f.ledger.String(); got != "" {
		t.Fatalf("grants touched: %s", got)
	}
}

// TestPlane_RenewNamesSkipsUnready: the recovery tick renews the other grants
// of a service that is not ready and never its name.
func TestPlane_RenewNamesSkipsUnready(t *testing.T) {
	f := newFixture(t)
	deployManifest(t, f, gatedManifest())
	renew := func() {
		t.Helper()
		f.ledger.reset()
		if _, err := f.plane.RenewNames(apiCtx()); err != nil {
			t.Fatal(err)
		}
		if n := nameGrants(f); n != 0 {
			t.Fatalf("renewed the name of an unready service: %s", f.ledger)
		}
		if got := f.ledger.String(); !strings.Contains(got, "grant "+string(GrantIdentity)) {
			t.Fatalf("ledger %q, want the identity renewed", got)
		}
	}
	renew()
	// Nor when a failed revoke left the reference on the record.
	setReady(t, f, "", true, "")
	f.grants[GrantName].revoked = errors.New("registry unavailable")
	wantErr(t, f.plane.SetReady(apiCtx(), "acme", "web", false, "down"), ErrGrant)
	if getWeb(t, f).Grants[GrantName] == "" {
		t.Fatal("the failed revoke dropped the name: the test needs it held")
	}
	renew()
}

// TestPlane_SetReadyLosesToAVerbInFlight: a report never changes a record a
// verb or a renewal holds, nor one that runs another instance.
func TestPlane_SetReadyLosesToAVerbInFlight(t *testing.T) {
	ctx := apiCtx()
	refused := func(t *testing.T, f *fixture, c context.Context, want error) {
		t.Helper()
		before := f.ledger.String()
		for _, ready := range []bool{true, false} {
			wantErr(t, f.plane.SetReady(c, "acme", "web", ready, "down"), want)
		}
		if got := f.ledger.String(); got != before {
			t.Fatalf("a refused report touched a grant: %s, before %s", got, before)
		}
	}
	t.Run("transitioning", func(t *testing.T) {
		f := newFixture(t)
		ran := false
		f.launcher.onLaunch = func(context.Context) error {
			ran = true
			refused(t, f, ctx, ErrTransition)
			return nil
		}
		deployManifest(t, f, gatedManifest())
		if !ran {
			t.Fatal("no report was made during the launch")
		}
	})
	t.Run("halted", func(t *testing.T) {
		f := newFixture(t)
		deployManifest(t, f, gatedManifest())
		f.launcher.launchErr = errors.New("engine unavailable")
		_, err := f.plane.Restart(ctx, "acme", "web")
		wantErr(t, err, ErrLaunch)
		if st := getWeb(t, f).State; st != StateHalted {
			t.Fatalf("state %s, want halted", st)
		}
		refused(t, f, ctx, ErrTransition)
	})
	t.Run("another slot", func(t *testing.T) {
		f := newFixture(t)
		deployManifest(t, f, gatedManifest())
		refused(t, f, WithSlot(ctx, "a"), ErrTransition)
	})
	t.Run("not deployed", func(t *testing.T) {
		f := newFixture(t)
		refused(t, f, ctx, ErrNotFound)
	})
	t.Run("a verb claims during the grant", func(t *testing.T) {
		g := &leaseGrant{revoked: map[string]bool{}}
		f := newFixture(t, withLeaseGrant(g))
		deployManifest(t, f, gatedManifest())
		release, entered := holdNextGrant(g)
		done := make(chan error, 1)
		go func() { done <- f.plane.SetReady(ctx, "acme", "web", true, "") }()
		await(t, entered)
		if _, err := f.plane.Stop(ctx, "acme", "web"); err != nil {
			t.Fatalf("stop during a report: %v", err)
		}
		close(release)
		wantErr(t, <-done, ErrConflict)
		if !g.wasRevoked("lease-1") {
			t.Fatal("the name the losing report registered is not revoked")
		}
		if svc := getWeb(t, f); svc.State != StateStopped || svc.Grants[GrantName] != "" {
			t.Fatalf("state %s, name %q; want the verb's record", svc.State, svc.Grants[GrantName])
		}
	})
	t.Run("a live renewal", func(t *testing.T) {
		g := &leaseGrant{revoked: map[string]bool{}}
		f := newFixture(t, withLeaseGrant(g))
		deployManifest(t, f, gatedManifest())
		setReady(t, f, "", true, "")
		release, entered := holdNextGrant(g)
		done := make(chan error, 1)
		go func() {
			_, err := f.plane.RenewNames(ctx)
			done <- err
		}()
		await(t, entered)
		calls := g.calls()
		wantErr(t, f.plane.SetReady(ctx, "acme", "web", false, "down"), ErrConflict)
		if g.wasRevoked("lease-1") || g.calls() != calls {
			t.Fatal("a report under a live renewal touched the name")
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a stale claim is taken over", func(t *testing.T) {
		g := &leaseGrant{revoked: map[string]bool{}}
		f := newFixture(t, withLeaseGrant(g))
		deployManifest(t, f, gatedManifest())
		// The claim lands and the settlement loses.
		f.guard.setLoseOnce(1)
		wantErr(t, f.plane.SetReady(ctx, "acme", "web", true, ""), ErrConflict)
		if !g.wasRevoked("lease-1") {
			t.Fatal("the unrecorded name is not revoked")
		}
		wantErr(t, f.plane.SetReady(ctx, "acme", "web", true, ""), ErrConflict)
		if n := g.calls(); n != 1 {
			t.Fatalf("%d registrations under a live claim, want 1", n)
		}
		f.advance(f.plane.staleClaim)
		setReady(t, f, "", true, "")
		if got := getWeb(t, f).Grants[GrantName]; got != "lease-2" {
			t.Fatalf("name %q, want lease-2", got)
		}
	})
}

// holdNextGrant holds g's next Grant until release is closed; entered is
// closed once it is held.
func holdNextGrant(g *leaseGrant) (release, entered chan struct{}) {
	release, entered = make(chan struct{}), make(chan struct{})
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gate, g.entered = release, entered
	return release, entered
}

func await(t *testing.T, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(10 * time.Second):
		t.Fatal("the name grant was never reached")
	}
}

// TestSwitchSlot_ReadinessFollowsTheSlot: a switch registers the name and
// forgets why the instance it left was not ready; a switch back to the
// active slot of an unready service does not register it.
func TestSwitchSlot_ReadinessFollowsTheSlot(t *testing.T) {
	f := newFixture(t)
	deployManifest(t, f, gatedManifest())
	switchToSlot(t, f, "a", gatedManifest())
	svc := getWeb(t, f)
	if svc.Unready != "" || svc.Grants[GrantName] == "" {
		t.Fatalf("switched: unready %q, name %q; want it registered", svc.Unready, svc.Grants[GrantName])
	}
	setReady(t, f, "a", false, "down")
	f.ledger.reset()
	if err := f.plane.SwitchSlot(apiCtx(), 1, "acme", "web", "a"); err != nil {
		t.Fatalf("switch back: %v", err)
	}
	svc = getWeb(t, f)
	if nameGrants(f) != 0 || svc.Grants[GrantName] != "" || svc.Unready != "down" || svc.State != StateRunning {
		t.Fatalf("switch back: ledger %q, name %q, unready %q, state %s; want no name", f.ledger, svc.Grants[GrantName], svc.Unready, svc.State)
	}
}

// TestPlane_RunningServices: the node reads the running services of every
// tenant, each with the manifest of the instance it runs.
func TestPlane_RunningServices(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.deploy(t, "idle")
	if _, err := f.plane.Stop(apiCtx(), "acme", "idle"); err != nil {
		t.Fatal(err)
	}
	other := validManifest()
	other.Tenant = "globex"
	if _, err := f.plane.Deploy(apiCtx(), "globex", f.sign(t, other)); err != nil {
		t.Fatal(err)
	}
	m := validManifest()
	m.Role = "user"
	switchToSlot(t, f, "a", m)

	got, err := f.plane.RunningServices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, svc := range got {
		roles[svc.Tenant+"/"+svc.Name+"/"+svc.Slot] = svc.Manifest.Role
	}
	if len(got) != 2 || roles["acme/web/a"] != "user" || roles["globex/web/"] != "operator" {
		t.Fatalf("running services %v, want acme/web in slot a as user and globex/web as operator", roles)
	}
}

// cancellingGrant is a leaseGrant that, once armed, runs during and cancels
// its caller's context after it registered the new lease, as a node that
// shuts down mid-renewal does. A Revoke on a cancelled context fails.
type cancellingGrant struct {
	*leaseGrant
	cancel context.CancelFunc
	during func()
}

func (g *cancellingGrant) Grant(ctx context.Context, m *Manifest, prior string) (string, error) {
	ref, err := g.leaseGrant.Grant(ctx, m, prior)
	if cancel := g.cancel; cancel != nil {
		g.cancel = nil
		if g.during != nil {
			g.during()
		}
		cancel()
	}
	return ref, err
}

func (g *cancellingGrant) Revoke(ctx context.Context, m *Manifest, ref string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return g.leaseGrant.Revoke(ctx, m, ref)
}

// TestRenewNames_ACancelledRenewalStoresWhatItRenewed: a renewal whose
// context ends after a grant was renewed still stores the new reference and
// releases its claim, and still revokes the name of a record it lost.
func TestRenewNames_ACancelledRenewalStoresWhatItRenewed(t *testing.T) {
	setup := func(t *testing.T) (*fixture, *cancellingGrant, context.Context) {
		t.Helper()
		g := &cancellingGrant{leaseGrant: &leaseGrant{revoked: map[string]bool{}}}
		f := newFixture(t, func(cfg *Config) {
			for i, gr := range cfg.Grants {
				if gr.Kind() == GrantName {
					cfg.Grants[i] = g
				}
			}
		})
		f.deploy(t, "web")
		ctx, cancel := context.WithCancel(apiCtx())
		t.Cleanup(cancel)
		g.cancel = cancel
		return f, g, ctx
	}
	t.Run("stored", func(t *testing.T) {
		f, g, ctx := setup(t)
		_, _ = f.plane.RenewNames(ctx)
		if ctx.Err() == nil {
			t.Fatal("the renewal never reached the name grant")
		}
		svc := getWeb(t, f)
		if svc.Grants[GrantName] != "lease-2" || svc.RenewClaim != nil {
			t.Fatalf("name %q, claim %v; want lease-2 and no claim", svc.Grants[GrantName], svc.RenewClaim)
		}
		if g.wasRevoked("lease-2") {
			t.Fatal("the stored lease was revoked")
		}
	})
	t.Run("lost to a verb", func(t *testing.T) {
		f, g, ctx := setup(t)
		g.during = func() {
			if _, err := f.plane.Stop(apiCtx(), "acme", "web"); err != nil {
				t.Errorf("stop: %v", err)
			}
		}
		_, _ = f.plane.RenewNames(ctx)
		if ctx.Err() == nil {
			t.Fatal("the renewal never reached the name grant")
		}
		if !g.wasRevoked("lease-2") {
			t.Fatal("the lease of a lost renewal stayed registered")
		}
	})
}

// exitLauncher is the package's fake launcher as a plane that runs jobs
// takes it: it reports exits and admits every manifest.
type exitLauncher struct{ *launcher }

func (exitLauncher) Wait(context.Context, *Service) (ExitStatus, error) { return ExitStatus{}, nil }

// filingScheduler is a JobScheduler that files every job.
type filingScheduler struct{}

func (filingScheduler) ScheduleJob(context.Context, *scheduler.Job) error { return nil }

func (filingScheduler) DeleteJob(context.Context, uint64, string, bool) error { return nil }

// TestDeployJob_RefusesProbes: a job's instance is not probed, so a job that
// sets a probe is refused with no job stored and no grant issued, by a
// launcher that would have taken it too.
func TestDeployJob_RefusesProbes(t *testing.T) {
	probe := &Probe{Exec: &ExecProbe{Command: []string{"/bin/true"}}}
	for name, set := range map[string]func(*Container){
		"livenessProbe":  func(c *Container) { c.LivenessProbe = probe },
		"readinessProbe": func(c *Container) { c.ReadinessProbe = probe },
		"startupProbe":   func(c *Container) { c.StartupProbe = probe },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, func(c *Config) {
				c.Launcher = exitLauncher{&launcher{}}
				c.Placer, c.Node, c.Scheduler = noPlacer{}, "n1", filingScheduler{}
			})
			j := validJob()
			set(&j.Containers[0])
			sj, err := SignJob(j, "k1", f.key)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.plane.DeployJob(apiCtx(), "acme", sj)
			wantErr(t, err, ErrInvalidManifest)
			var pe *ProbeError
			if !errors.As(err, &pe) || pe.Field != "containers[0]."+name {
				t.Fatalf("error = %v, want a ProbeError on containers[0].%s", err, name)
			}
			if _, err := f.plane.GetJob(apiCtx(), "acme", j.Name); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetJob after a refused deploy = %v, want ErrNotFound", err)
			}
			if got := f.ledger.String(); got != "" {
				t.Fatalf("a refused job deploy granted: %s", got)
			}
		})
	}
}
