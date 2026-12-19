package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement/placementtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
)

// placedServiceRuntime is a service plane runtime whose planes place each
// instance through the real placement engine, with nodeID the one node
// registered in tenant acme.
func placedServiceRuntime(t *testing.T, nodeID string) (*serviceplanetest.Runtime, *placement.Placer) {
	t.Helper()
	placer := placement.New(placementtest.New())
	if _, err := placer.RegisterNode(context.Background(), "acme", &placement.NodeFacts{
		NodeID: nodeID,
		Capacity: map[string]int64{
			serviceplane.PlacementResourceCPU:    4000,
			serviceplane.PlacementResourceMemory: 8 << 30,
		},
	}, time.Minute); err != nil {
		t.Fatalf("register node: %v", err)
	}
	rt := serviceplanetest.NewRuntime(t)
	rt.Placer = placer
	return rt, placer
}

func signedServiceManifest(t *testing.T, rt *serviceplanetest.Runtime, tenant, name string) *serviceplane.SignedManifest {
	t.Helper()
	sm, err := serviceplane.Sign(serviceplanetest.Manifest(tenant, name), serviceplanetest.KeyID, rt.Key)
	if err != nil {
		t.Fatal(err)
	}
	return sm
}

// TestServicePlane_LaunchesOnTheNodeTheEngineNames: the engine places the
// instance on this node, and the node's launcher runs it.
func TestServicePlane_LaunchesOnTheNodeTheEngineNames(t *testing.T) {
	fake := &fakeServiceContainers{missing: true}
	rt, placer := placedServiceRuntime(t, testServiceNode)
	plane := rt.PlaneOn(t, testLauncher(t, fake))
	ctx := context.Background()

	svc, err := plane.Deploy(ctx, "acme", signedServiceManifest(t, rt, "acme", "web"))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if svc.Node != testServiceNode || svc.State != serviceplane.StateRunning {
		t.Fatalf("service node %q state %q, want %q running", svc.Node, svc.State, testServiceNode)
	}
	if len(fake.runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(fake.runs))
	}
	if _, err := placer.GetPlacement(ctx, "acme", "web.default-0"); err != nil {
		t.Fatalf("GetPlacement: %v", err)
	}
}

// TestServicePlane_RefusesAnInstanceTheEnginePlacedElsewhere: this node's
// launcher never runs an instance the engine placed on another node; it
// answers ServiceNodeUnreachableError and runs nothing.
func TestServicePlane_RefusesAnInstanceTheEnginePlacedElsewhere(t *testing.T) {
	fake := &fakeServiceContainers{missing: true}
	rt, _ := placedServiceRuntime(t, "node-elsewhere")
	plane := rt.PlaneOn(t, testLauncher(t, fake))

	_, err := plane.Deploy(context.Background(), "acme", signedServiceManifest(t, rt, "acme", "web"))
	var unreachable *ServiceNodeUnreachableError
	if !errors.Is(err, serviceplane.ErrLaunch) || !errors.As(err, &unreachable) || unreachable.Node != "node-elsewhere" {
		t.Fatalf("deploy: %v, want ErrLaunch with ServiceNodeUnreachableError naming node-elsewhere", err)
	}
	if len(fake.runs) != 0 || len(fake.pulled) != 0 {
		t.Fatalf("engine ran %d and pulled %v, want nothing", len(fake.runs), fake.pulled)
	}
}
