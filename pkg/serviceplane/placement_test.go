package serviceplane

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement/placementtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// nodeLauncher wraps the fixture's launcher and records the node each
// launch was asked to run its instance on.
type nodeLauncher struct {
	*launcher
	mu    sync.Mutex
	nodes []string
}

func (l *nodeLauncher) Launch(ctx context.Context, svc *Service) error {
	l.mu.Lock()
	l.nodes = append(l.nodes, svc.Node)
	l.mu.Unlock()
	return l.launcher.Launch(ctx, svc)
}

// releasePlacer is the real engine with a Release that can be made to
// fail, a Place whose answer can be lost after the engine committed it, and
// a hook that runs once after the next Place the engine commits.
type releasePlacer struct {
	*placement.Placer
	mu         sync.Mutex
	releaseErr error
	placeErr   error
	onPlaced   func()
}

func (p *releasePlacer) Place(ctx context.Context, tenant string, req *placement.PlacementRequest) (*placement.PlaceResult, error) {
	res, err := p.Placer.Place(ctx, tenant, req)
	if err != nil {
		return res, err
	}
	p.mu.Lock()
	hook, perr := p.onPlaced, p.placeErr
	p.onPlaced = nil
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
	if perr != nil {
		return nil, perr
	}
	return res, nil
}

func (p *releasePlacer) Release(ctx context.Context, tenant, workloadID string) error {
	p.mu.Lock()
	err := p.releaseErr
	p.mu.Unlock()
	if err != nil {
		return err
	}
	return p.Placer.Release(ctx, tenant, workloadID)
}

func (p *releasePlacer) failRelease(err error) {
	p.mu.Lock()
	p.releaseErr = err
	p.mu.Unlock()
}

// registerNode registers a node of tenant in zone with room for several
// instances of validManifest.
func registerNode(t *testing.T, p *placement.Placer, tenant, id, zone string) {
	t.Helper()
	_, err := p.RegisterNode(context.Background(), tenant, &placement.NodeFacts{
		NodeID:   id,
		Capacity: map[string]int64{PlacementResourceCPU: 4000, PlacementResourceMemory: 8 << 30},
		Labels:   map[string]string{"zone": zone},
	}, time.Minute)
	if err != nil {
		t.Fatalf("register node %s: %v", id, err)
	}
}

// placedFixture is a fixture whose plane places through the real engine.
func placedFixture(t *testing.T) (*fixture, *releasePlacer, *nodeLauncher) {
	t.Helper()
	placer := &releasePlacer{Placer: placement.New(placementtest.New())}
	var nl *nodeLauncher
	f := newFixture(t, func(c *Config) {
		nl = &nodeLauncher{launcher: c.Launcher.(*launcher)}
		c.Launcher, c.ServicePlacer = nl, placer
	})
	return f, placer, nl
}

func wantNotPlaced(t *testing.T, p *placement.Placer, tenant, workload string) {
	t.Helper()
	_, err := p.GetPlacement(context.Background(), tenant, workload)
	var nf *placement.PlacementNotFoundError
	if !errors.As(err, &nf) {
		t.Fatalf("GetPlacement(%s) = %v, want PlacementNotFoundError", workload, err)
	}
}

// TestDeploy_PlacesTheInstanceBeforeItsFirstLaunch: the plane asks the
// engine for the instance's node with the manifest's placement request and
// launches it on the node the engine names, which the record keeps.
func TestDeploy_PlacesTheInstanceBeforeItsFirstLaunch(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, nl := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-b", "b")
	registerNode(t, placer.Placer, "acme", "n-a", "a")

	svc, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if svc.Node != "n-a" || svc.Placement != "web-0.default" {
		t.Fatalf("record node %q placement %q, want n-a web-0.default", svc.Node, svc.Placement)
	}
	if len(nl.nodes) != 1 || nl.nodes[0] != "n-a" {
		t.Fatalf("launches asked for nodes %v, want [n-a]", nl.nodes)
	}
	got, err := placer.GetPlacement(ctx, "acme", "web-0.default")
	if err != nil {
		t.Fatalf("GetPlacement: %v", err)
	}
	if got.NodeID != "n-a" || got.Group != "web.default" || got.Resources[PlacementResourceCPU] != 500 {
		t.Fatalf("placement = %+v, want node n-a, group web.default, 500 cpu_millis", got)
	}
	stored, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || stored.Node != "n-a" || stored.Placement != "web-0.default" {
		t.Fatalf("stored record = %+v, %v; want node n-a placement web-0.default", stored, err)
	}
}

// TestDeploy_RefusedWhenTheEngineFindsNoNode: a placement no node
// satisfies refuses the deploy before anything is granted or launched, and
// leaves no record. Nodes of another tenant are never candidates.
func TestDeploy_RefusedWhenTheEngineFindsNoNode(t *testing.T) {
	for name, register := range map[string]func(*placement.Placer){
		"no node in the zone":         func(p *placement.Placer) { registerNode(t, p, "acme", "n-b", "b") },
		"another tenant's node":       func(p *placement.Placer) { registerNode(t, p, "globex", "n-a", "a") },
		"no node registered anywhere": func(*placement.Placer) {},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := callertest.APIContext()
			f, placer, _ := placedFixture(t)
			register(placer.Placer)

			_, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
			wantErr(t, err, ErrPlacement)
			var nf *placement.NoFeasibleNodeError
			if !errors.As(err, &nf) || nf.WorkloadID != "web-0.default" {
				t.Fatalf("deploy error = %v, want NoFeasibleNodeError for web-0.default", err)
			}
			if got := f.ledger.String(); got != "" {
				t.Fatalf("ledger = %q, want nothing granted", got)
			}
			if calls := launcherCalls(f); len(calls) != 0 {
				t.Fatalf("launcher calls = %v, want none", calls)
			}
			_, err = f.plane.Get(ctx, "acme", "web")
			wantErr(t, err, ErrNotFound)
		})
	}
}

// TestDeploy_AGrantFailureReleasesThePlacement: a deploy that granted
// nothing gives the instance's resources back to the node.
func TestDeploy_AGrantFailureReleasesThePlacement(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, _ := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-a", "a")
	f.grants[GrantKinds[0]].fail = errors.New("issuer down")

	_, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
	wantErr(t, err, ErrGrant)
	wantNotPlaced(t, placer.Placer, "acme", "web-0.default")
	_, err = f.plane.Get(ctx, "acme", "web")
	wantErr(t, err, ErrNotFound)
}

// TestDeploy_APlacementWhoseAnswerIsLostIsReleased: a placement the engine
// committed but whose answer the plane never got is released with the
// record, since the record named it before the engine made it.
func TestDeploy_APlacementWhoseAnswerIsLostIsReleased(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, _ := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-a", "a")
	placer.mu.Lock()
	placer.placeErr = errors.New("connection reset after the commit")
	placer.mu.Unlock()

	_, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
	wantErr(t, err, ErrPlacement)
	wantNotPlaced(t, placer.Placer, "acme", "web-0.default")
	_, err = f.plane.Get(ctx, "acme", "web")
	wantErr(t, err, ErrNotFound)
}

// TestDeploy_AFailedReleaseKeepsTheRecordForUndeploy: a deploy that granted
// nothing and cannot release its placement keeps the record, halted and
// marked for cleanup, so an undeploy releases the placement later.
func TestDeploy_AFailedReleaseKeepsTheRecordForUndeploy(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, _ := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-a", "a")
	f.grants[GrantKinds[0]].fail = errors.New("issuer down")
	placer.failRelease(errors.New("engine unavailable"))

	_, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
	wantErr(t, err, ErrGrant)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatalf("get after a failed release: %v, want the record kept", err)
	}
	if svc.State != StateHalted || !svc.Cleanup || svc.Placement != "web-0.default" {
		t.Fatalf("record state %s cleanup %v placement %q; want halted, cleanup, web-0.default", svc.State, svc.Cleanup, svc.Placement)
	}

	placer.failRelease(nil)
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("undeploy: %v", err)
	}
	wantNotPlaced(t, placer.Placer, "acme", "web-0.default")
	_, err = f.plane.Get(ctx, "acme", "web")
	wantErr(t, err, ErrNotFound)
}

// TestDeploy_ALeftoverPlacementIsReplaced: a live placement an earlier
// deployment of the name left is released and placed again with this
// deployment's own request, not reused with the earlier one's resources.
func TestDeploy_ALeftoverPlacementIsReplaced(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, _ := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-a", "a")
	req, err := validManifest().PlacementRequest("web-0.default")
	if err != nil {
		t.Fatal(err)
	}
	req.Resources[PlacementResourceCPU] = 100
	if _, err := placer.Placer.Place(ctx, "acme", req); err != nil {
		t.Fatalf("leftover place: %v", err)
	}

	if _, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest())); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	got, err := placer.GetPlacement(ctx, "acme", "web-0.default")
	if err != nil {
		t.Fatalf("GetPlacement: %v", err)
	}
	if got.Resources[PlacementResourceCPU] != 500 {
		t.Fatalf("placement cpu_millis = %d, want the manifest's 500", got.Resources[PlacementResourceCPU])
	}
}

// TestDeploy_AStalePlacementOnADrainedNodeIsReplaced: a placement an
// earlier deployment of the name left on a draining node is released and
// the instance placed on a node that takes it.
func TestDeploy_AStalePlacementOnADrainedNodeIsReplaced(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, nl := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-1", "a")
	req, err := validManifest().PlacementRequest("web-0.default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := placer.Place(ctx, "acme", req); err != nil {
		t.Fatalf("stale place: %v", err)
	}
	registerNode(t, placer.Placer, "acme", "n-2", "a")
	if _, err := placer.DrainNode(ctx, "acme", "n-1"); err != nil {
		t.Fatalf("drain: %v", err)
	}

	svc, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if svc.Node != "n-2" || len(nl.nodes) != 1 || nl.nodes[0] != "n-2" {
		t.Fatalf("record node %q, launches %v; want n-2", svc.Node, nl.nodes)
	}
}

// TestUndeploy_ReleasesThePlacement: undeploy gives the instance's node
// resources back, and the name deploys again.
func TestUndeploy_ReleasesThePlacement(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, _ := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-a", "a")
	if _, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest())); err != nil {
		t.Fatalf("deploy: %v", err)
	}

	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("undeploy: %v", err)
	}
	wantNotPlaced(t, placer.Placer, "acme", "web-0.default")
	if _, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest())); err != nil {
		t.Fatalf("deploy again: %v", err)
	}
}

// TestUndeploy_AFailedReleaseKeepsTheRecordForARetry: a release the engine
// fails leaves the record (so the name is not freed with the node's
// resources still held), and a retried undeploy releases and removes it.
func TestUndeploy_AFailedReleaseKeepsTheRecordForARetry(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, _ := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-a", "a")
	if _, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest())); err != nil {
		t.Fatalf("deploy: %v", err)
	}

	placer.failRelease(errors.New("engine unavailable"))
	wantErr(t, f.plane.Undeploy(ctx, "acme", "web"), ErrPlacement)
	if _, err := f.plane.Get(ctx, "acme", "web"); err != nil {
		t.Fatalf("get after a failed release: %v, want the record kept", err)
	}
	if _, err := placer.GetPlacement(ctx, "acme", "web-0.default"); err != nil {
		t.Fatalf("GetPlacement after a failed release: %v, want it held", err)
	}

	placer.failRelease(nil)
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("retried undeploy: %v", err)
	}
	wantNotPlaced(t, placer.Placer, "acme", "web-0.default")
	_, err := f.plane.Get(ctx, "acme", "web")
	wantErr(t, err, ErrNotFound)
}

// TestUndeploy_ReleasesThePlacementOfAnInterruptedDeploy: a deploy whose
// record another holder took between the engine's commit and the plane's
// checkpoint leaves the record naming the placement, and an undeploy
// releases it without halting an instance that never launched.
func TestUndeploy_ReleasesThePlacementOfAnInterruptedDeploy(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, _ := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-a", "a")
	placer.mu.Lock()
	placer.onPlaced = func() {
		// Another node's recovery halts the deploy it finds stale.
		f.advance(DefaultStaleClaim + time.Second)
		if _, err := f.plane.MarkHalted(ctx, "acme", "web", "recovered"); err != nil {
			t.Errorf("mark halted: %v", err)
		}
	}
	placer.mu.Unlock()

	_, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
	wantErr(t, err, ErrConflict)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatalf("get after an interrupted deploy: %v, want the record kept", err)
	}
	if svc.Placement != "web-0.default" || svc.Node != "" {
		t.Fatalf("record placement %q node %q; want web-0.default and no node", svc.Placement, svc.Node)
	}
	if _, err := placer.GetPlacement(ctx, "acme", "web-0.default"); err != nil {
		t.Fatalf("GetPlacement after an interrupted deploy: %v, want it held", err)
	}

	// The container launcher refuses to halt a record that names no node.
	f.launcher.mu.Lock()
	f.launcher.haltErr = errors.New("the record names no node")
	f.launcher.mu.Unlock()
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("undeploy: %v", err)
	}
	wantNotPlaced(t, placer.Placer, "acme", "web-0.default")
	_, err = f.plane.Get(ctx, "acme", "web")
	wantErr(t, err, ErrNotFound)
}

// ownedRoller is a Roller whose DeleteOwned fails with err while it is set.
type ownedRoller struct {
	RollerFunc
	err error
}

func (r *ownedRoller) DeleteOwned(context.Context, string, string) error { return r.err }

// TestUndeploy_AFailedOwnedDeleteKeepsThePlacement: an undeploy whose owned
// records cannot be deleted keeps the record and its placement, and a
// retried undeploy finishes both.
func TestUndeploy_AFailedOwnedDeleteKeepsThePlacement(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, _ := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-a", "a")
	if _, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest())); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	roller := &ownedRoller{err: errors.New("store unavailable")}
	f.plane.SetRoller(roller)

	wantErr(t, f.plane.Undeploy(ctx, "acme", "web"), ErrStore)
	if _, err := f.plane.Get(ctx, "acme", "web"); err != nil {
		t.Fatalf("get after a failed owned delete: %v, want the record kept", err)
	}
	if _, err := placer.GetPlacement(ctx, "acme", "web-0.default"); err != nil {
		t.Fatalf("GetPlacement after a failed owned delete: %v, want it held", err)
	}

	roller.err = nil
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("retried undeploy: %v", err)
	}
	wantNotPlaced(t, placer.Placer, "acme", "web-0.default")
}

// TestUndeploy_APlacementWithoutAPlacerIsRefused: a record that holds a
// placement is never removed by a plane that cannot release it.
func TestUndeploy_APlacementWithoutAPlacerIsRefused(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, _ := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-a", "a")
	if _, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest())); err != nil {
		t.Fatalf("deploy: %v", err)
	}

	f.plane.servicePlacer = nil
	err := f.plane.Undeploy(ctx, "acme", "web")
	wantErr(t, err, ErrPlacement)
	wantErr(t, err, ErrConfig)
	if _, err := f.plane.Get(ctx, "acme", "web"); err != nil {
		t.Fatalf("get: %v, want the record kept", err)
	}
}

// TestDeploy_WithoutAPlacerTheLauncherChoosesTheNode: a plane with no
// placer records no placement and leaves the node to the launcher.
func TestDeploy_WithoutAPlacerTheLauncherChoosesTheNode(t *testing.T) {
	f := newFixture(t)
	svc := f.deploy(t, "web")
	if svc.Placement != "" || svc.Node != "" {
		t.Fatalf("record node %q placement %q, want both empty", svc.Node, svc.Placement)
	}
}

// TestDeploy_AFailedLaunchKeepsThePlacement: a deploy whose launch fails
// leaves the service halted on the node the engine named, its placement
// held; a resume launches it there, and an undeploy releases the placement.
func TestDeploy_AFailedLaunchKeepsThePlacement(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, nl := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-a", "a")
	boom := errors.New("engine down")
	nl.launcher.mu.Lock()
	nl.launcher.launchErr = boom
	nl.launcher.mu.Unlock()

	_, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
	wantErr(t, err, ErrLaunch)
	got, err := placer.GetPlacement(ctx, "acme", "web-0.default")
	if err != nil || got.NodeID != "n-a" {
		t.Fatalf("GetPlacement = %+v, %v; want web-0.default held on n-a", got, err)
	}
	stored, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || stored.State != StateHalted || stored.Node != "n-a" || stored.Placement != "web-0.default" {
		t.Fatalf("stored record = %+v, %v; want halted on n-a placing web-0.default", stored, err)
	}

	nl.launcher.mu.Lock()
	nl.launcher.launchErr = nil
	nl.launcher.mu.Unlock()
	svc, err := f.plane.Resume(ctx, "acme", "web")
	if err != nil || svc.State != StateRunning || svc.Node != "n-a" {
		t.Fatalf("resume = %+v, %v; want running on n-a", svc, err)
	}
	if len(nl.nodes) != 2 || nl.nodes[0] != "n-a" || nl.nodes[1] != "n-a" {
		t.Fatalf("launches asked for nodes %v, want [n-a n-a]", nl.nodes)
	}
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("undeploy: %v", err)
	}
	wantNotPlaced(t, placer.Placer, "acme", "web-0.default")
}

// TestFillSlot_ASlotInstanceRunsOnThePlacedNode: a rollout's slot instance
// launches on the node the engine named for the service, and the engine
// holds the one placement of the service's instance.
func TestFillSlot_ASlotInstanceRunsOnThePlacedNode(t *testing.T) {
	ctx := callertest.APIContext()
	f, placer, nl := placedFixture(t)
	registerNode(t, placer.Placer, "acme", "n-a", "a")
	registerNode(t, placer.Placer, "acme", "n-b", "b")
	if _, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest())); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if err := f.plane.FillSlot(ctx, 1, "a", fillRelease("a")); err != nil {
		t.Fatalf("fill: %v", err)
	}
	if len(nl.nodes) != 2 || nl.nodes[0] != "n-a" || nl.nodes[1] != "n-a" {
		t.Fatalf("launches asked for nodes %v, want [n-a n-a]", nl.nodes)
	}
	if got, err := placer.GetPlacement(ctx, "acme", "web-0.default"); err != nil || got.NodeID != "n-a" {
		t.Fatalf("GetPlacement = %+v, %v; want web-0.default on n-a", got, err)
	}
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("undeploy: %v", err)
	}
	wantNotPlaced(t, placer.Placer, "acme", "web-0.default")
}
