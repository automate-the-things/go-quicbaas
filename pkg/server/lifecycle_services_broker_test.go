package server

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// brokerManifest signs a broker-class manifest for tenant/name: the class
// runs on the host network, so its network policy is egress-allow.
func brokerManifest(t *testing.T, rt *serviceplanetest.Runtime, tenant, name string) *serviceplane.SignedManifest {
	t.Helper()
	m := serviceplanetest.Manifest(tenant, name)
	m.Class = serviceplane.ClassBroker
	m.Policy.Network = serviceNetworkEgress
	sm, err := serviceplane.Sign(m, serviceplanetest.KeyID, rt.Key)
	if err != nil {
		t.Fatal(err)
	}
	return sm
}

// TestServicePlane_BrokerClassThroughTheNodeLauncher deploys a broker-class
// manifest through the real deploy path (the plane, the node's launcher and
// the container engine) and checks the container carries the broker class's
// grants and nothing more.
func TestServicePlane_BrokerClassThroughTheNodeLauncher(t *testing.T) {
	fake := &fakeServiceContainers{missing: true}
	rt := serviceplanetest.NewRuntime(t)
	plane := rt.PlaneOn(t, testLauncher(t, fake))
	ctx := context.Background()
	system := tenantctx.SystemTenantID

	svc, err := plane.Deploy(ctx, system, brokerManifest(t, rt, system, "netboot"))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if svc.Manifest.Class != serviceplane.ClassBroker || svc.State != serviceplane.StateRunning {
		t.Fatalf("service class %q state %q, want broker running", svc.Manifest.Class, svc.State)
	}
	if len(fake.runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(fake.runs))
	}
	spec := fake.runs[0]
	if spec.PrivilegeClass != orchestration.PrivilegeClassBroker {
		t.Fatalf("privilege class = %q, want broker", spec.PrivilegeClass)
	}
	if spec.Network != string(orchestration.SandboxNetworkHost) {
		t.Fatalf("network = %q, want host", spec.Network)
	}
	if !reflect.DeepEqual(spec.CapDrop, []string{"ALL"}) {
		t.Fatalf("cap drop = %v, want ALL", spec.CapDrop)
	}
	if !reflect.DeepEqual(spec.CapAdd, []string{"NET_BIND_SERVICE", "NET_RAW"}) {
		t.Fatalf("cap add = %v, want NET_BIND_SERVICE and NET_RAW only", spec.CapAdd)
	}
	if len(spec.Ports) != 0 {
		t.Fatalf("ports = %v, want none remapped on the host network", spec.Ports)
	}
}

// TestServicePlane_BrokerClassRefusedForATenant checks the node's launcher
// keeps the broker class to the system tenant: a tenant's broker manifest is
// refused before the engine runs anything.
func TestServicePlane_BrokerClassRefusedForATenant(t *testing.T) {
	fake := &fakeServiceContainers{missing: true}
	rt := serviceplanetest.NewRuntime(t)
	plane := rt.PlaneOn(t, testLauncher(t, fake))

	_, err := plane.Deploy(context.Background(), "acme", brokerManifest(t, rt, "acme", "netboot"))
	if !errors.Is(err, serviceplane.ErrBrokerClass) {
		t.Fatalf("deploy: %v, want ErrBrokerClass", err)
	}
	if len(fake.runs) != 0 || len(fake.pulled) != 0 {
		t.Fatalf("engine ran %d and pulled %v, want nothing", len(fake.runs), fake.pulled)
	}
}
