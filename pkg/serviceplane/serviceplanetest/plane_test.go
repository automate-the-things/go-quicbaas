package serviceplanetest

import (
	"bytes"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

func deploy(t *testing.T, rt *Runtime, p *serviceplane.Plane, name string) *serviceplane.Service {
	t.Helper()
	svc, err := p.Deploy(apiCtx(), "acme", rt.Sign(t, "acme", name))
	if err != nil {
		t.Fatalf("deploy %s: %v", name, err)
	}
	return svc
}

func TestRuntime_ThePlaneServesEveryVerbOfASignedManifest(t *testing.T) {
	ctx := apiCtx()
	rt := NewRuntime(t)
	at := time.Unix(1_800_000_000, 0).UTC()
	rt.Now = func() time.Time { return at }
	p := rt.Plane(t)
	deploy(t, rt, p, "web")

	if got := rt.Launcher.Launched(); !slices.Contains(got, "acme/web") {
		t.Fatalf("launched %v, want acme/web", got)
	}
	if _, ok := rt.Launcher.Serving(serviceplane.SlotHost(Manifest("acme", "web"), "")); !ok {
		t.Fatal("the deployed instance is not serving its host")
	}
	if _, ok := rt.Launcher.ServingAt(Endpoint("acme", "web", "")); !ok {
		t.Fatal("the deployed instance is not serving at its endpoint")
	}
	if _, ok := rt.Launcher.ServingAt(Endpoint("acme", "nope", "a")); ok {
		t.Fatal("an endpoint nothing was launched at answers")
	}
	if svc, err := p.Stop(ctx, "acme", "web"); err != nil || svc.State != serviceplane.StateStopped {
		t.Fatalf("stop: %v", err)
	}
	if _, ok := rt.Launcher.Serving(serviceplane.SlotHost(Manifest("acme", "web"), "")); ok {
		t.Fatal("a stopped instance still serves its host")
	}
	if _, err := p.Start(ctx, "acme", "web"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := p.Restart(ctx, "acme", "web"); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if err := p.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("undeploy: %v", err)
	}
	if _, err := p.Get(ctx, "acme", "web"); !errors.Is(err, serviceplane.ErrNotFound) {
		t.Fatalf("get after undeploy: %v, want ErrNotFound", err)
	}
}

// TestRuntime_SignIsolationClassSignsWhatSignRefuses: for a class Sign
// accepts, the result is Sign's own; for an unknown one the signature holds
// and the manifest is what the verifier refuses.
func TestRuntime_SignIsolationClassSignsWhatSignRefuses(t *testing.T) {
	rt := NewRuntime(t)
	m := Manifest("acme", "web")
	m.IsolationClass = serviceplane.IsolationNode
	want, err := serviceplane.Sign(m, KeyID, rt.Key)
	if err != nil {
		t.Fatal(err)
	}
	got := rt.SignIsolationClass(t, "acme", "web", serviceplane.IsolationNode)
	if !bytes.Equal(got.Payload, want.Payload) || got.KeyID != want.KeyID || !bytes.Equal(got.Signature, want.Signature) {
		t.Fatalf("signed %+v, want what Sign signs, %+v", got, want)
	}

	_, err = rt.Verifier.Verify(rt.SignIsolationClass(t, "acme", "web", "vm"))
	var me *serviceplane.ManifestError
	if !errors.As(err, &me) || me.Field != "isolationClass" {
		t.Fatalf("Verify of an unknown class = %v, want a ManifestError on isolationClass", err)
	}
	var se *serviceplane.SignatureError
	if errors.As(err, &se) {
		t.Fatalf("Verify of an unknown class = %v, a signature error", err)
	}
}

func TestRuntime_APlaneWithoutARollerRefusesARedeploy(t *testing.T) {
	rt := NewRuntime(t)
	p := rt.PlaneOn(t, rt.Launcher)
	deploy(t, rt, p, "web")
	_, err := p.Redeploy(apiCtx(), "acme", rt.SignRelease(t, "acme", "web"))
	if !errors.Is(err, serviceplane.ErrConfig) {
		t.Fatalf("redeploy without a roller: %v, want ErrConfig", err)
	}
}

func TestRuntime_TheRollingPlaneMovesTheSlotAndDrainsTheOldOne(t *testing.T) {
	ctx := apiCtx()
	rt := NewRuntime(t)
	resolve := rt.Resolver(t)
	p, err := resolve(ctx)
	if err != nil || p == nil {
		t.Fatalf("resolver: %v", err)
	}
	deploy(t, rt, p, "web")

	svc, err := p.Redeploy(ctx, "acme", rt.SignRelease(t, "acme", "web"))
	if err != nil {
		t.Fatalf("first redeploy: %v", err)
	}
	if svc.Slot != "a" {
		t.Fatalf("slot %q after the first redeploy, want a", svc.Slot)
	}
	if v, ok := rt.Launcher.ServingAt(Endpoint("acme", "web", "a")); !ok || v != "v2" {
		t.Fatalf("slot a serves %q (%v), want v2", v, ok)
	}

	svc, err = p.Redeploy(ctx, "acme", rt.ReleaseOf(t, Manifest("acme", "web")))
	if err != nil {
		t.Fatalf("second redeploy: %v", err)
	}
	if svc.Slot != "b" {
		t.Fatalf("slot %q after the second redeploy, want b", svc.Slot)
	}
	if _, ok := svc.Slots["a"]; ok {
		t.Fatal("the slot the rollout left was not drained")
	}
}

func TestRuntime_TheRollerRefusesAnotherTenantsOrAForeignRelease(t *testing.T) {
	ctx := apiCtx()
	rt := NewRuntime(t)
	p := rt.RollingPlane(t)
	deploy(t, rt, p, "web")

	_, err := p.Redeploy(ctx, "acme", rt.SignRelease(t, "other", "web"))
	if !errors.Is(err, serviceplane.ErrSignature) {
		t.Fatalf("another tenant's release: %v, want ErrSignature", err)
	}
	foreign := NewRuntime(t)
	_, err = p.Redeploy(ctx, "acme", foreign.SignRelease(t, "acme", "web"))
	if !errors.Is(err, serviceplane.ErrSignature) {
		t.Fatalf("a release signed by another key: %v, want ErrSignature", err)
	}
	_, err = p.Redeploy(ctx, "acme", rt.SignRelease(t, "acme", "missing"))
	if !errors.Is(err, serviceplane.ErrNotFound) {
		t.Fatalf("a release of a service never deployed: %v, want ErrNotFound", err)
	}
}

func TestLauncher_FailFailsLaunchAndRefreshUntilFailNil(t *testing.T) {
	ctx := apiCtx()
	rt := NewRuntime(t)
	p := rt.Plane(t)
	boom := errors.New("runtime unavailable")
	svc := &serviceplane.Service{Manifest: *Manifest("acme", "web")}
	svc.Tenant, svc.Name = "acme", "web"

	rt.Launcher.Fail(boom)
	if _, err := p.Deploy(ctx, "acme", rt.Sign(t, "acme", "web")); !errors.Is(err, serviceplane.ErrLaunch) {
		t.Fatalf("deploy while the launcher fails: %v, want ErrLaunch", err)
	}
	if err := rt.Launcher.Launch(ctx, svc); !errors.Is(err, boom) {
		t.Fatalf("launch: %v, want %v", err, boom)
	}
	if err := rt.Launcher.Refresh(ctx, svc); !errors.Is(err, boom) {
		t.Fatalf("refresh: %v, want %v", err, boom)
	}
	if err := rt.Launcher.Halt(ctx, svc); err != nil {
		t.Fatalf("halt: %v", err)
	}

	rt.Launcher.Fail(nil)
	if err := rt.Launcher.Refresh(ctx, svc); err != nil {
		t.Fatalf("refresh after Fail(nil): %v", err)
	}
	if got := rt.Launcher.Refreshed(); !slices.Equal(got, []string{"acme/web"}) {
		t.Fatalf("refreshed %v, want [acme/web]", got)
	}
	svc.Release = &serviceplane.Release{Version: "v3"}
	svc.Slot = "b"
	if err := rt.Launcher.Launch(ctx, svc); err != nil {
		t.Fatalf("launch after Fail(nil): %v", err)
	}
	if svc.Endpoint != Endpoint("acme", "web", "b") {
		t.Fatalf("endpoint %q, want %q", svc.Endpoint, Endpoint("acme", "web", "b"))
	}
	if v, ok := rt.Launcher.ServingAt(svc.Endpoint); !ok || v != "v3" {
		t.Fatalf("serving %q (%v) at the endpoint, want v3", v, ok)
	}
}

func TestLauncher_ReportGatesTheNameOfALaunchedInstance(t *testing.T) {
	ctx := apiCtx()
	rt := NewRuntime(t)
	p := rt.Plane(t)
	m := Manifest("acme", "web")
	m.Containers[0].ReadinessProbe = &serviceplane.Probe{Exec: &serviceplane.ExecProbe{Command: []string{"/bin/ready"}}}
	sm, err := serviceplane.Sign(m, KeyID, rt.Key)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Launcher.Report(ctx, p, "acme", "web", "", true, ""); !errors.Is(err, serviceplane.ErrInstanceGone) {
		t.Fatalf("Report before the launch = %v, want ErrInstanceGone", err)
	}
	if _, err := p.Deploy(ctx, "acme", sm); err != nil {
		t.Fatal(err)
	}
	want := func(named bool, unready string) {
		t.Helper()
		svc, err := p.Get(ctx, "acme", "web")
		if err != nil {
			t.Fatal(err)
		}
		if got := svc.Grants[serviceplane.GrantName] != ""; got != named || (unready != "" && svc.Unready != unready) {
			t.Fatalf("named %t, unready %q; want %t, %q", got, svc.Unready, named, unready)
		}
	}
	want(false, "")
	if err := rt.Launcher.Report(ctx, p, "acme", "web", "", true, ""); err != nil {
		t.Fatal(err)
	}
	want(true, "")
	if err := rt.Launcher.Report(ctx, p, "acme", "web", "", false, "refused"); err != nil {
		t.Fatal(err)
	}
	want(false, "refused")
}

func TestEndpoint_AnEmptySlotIsTheDeployedInstance(t *testing.T) {
	if got, want := Endpoint("acme", "web", ""), "deployed.web.acme.node.test:8443"; got != want {
		t.Fatalf("endpoint %q, want %q", got, want)
	}
	if got, want := Endpoint("acme", "web", "a"), "a.web.acme.node.test:8443"; got != want {
		t.Fatalf("endpoint %q, want %q", got, want)
	}
}

func TestGrants_OnePerKindAnsweringKindTenantName(t *testing.T) {
	ctx := apiCtx()
	gs := Grants()
	if len(gs) != len(serviceplane.GrantKinds) {
		t.Fatalf("%d grants, want %d", len(gs), len(serviceplane.GrantKinds))
	}
	m := Manifest("acme", "web")
	for i, g := range gs {
		if g.Kind() != serviceplane.GrantKinds[i] {
			t.Fatalf("grant %d is %s, want %s", i, g.Kind(), serviceplane.GrantKinds[i])
		}
		ref, err := g.Grant(ctx, m, "")
		if err != nil {
			t.Fatal(err)
		}
		if want := string(g.Kind()) + ":acme/web"; ref != want {
			t.Fatalf("reference %q, want %q", ref, want)
		}
		if err := g.Revoke(ctx, m, ref); err != nil {
			t.Fatalf("revoke %s: %v", g.Kind(), err)
		}
	}
}

func TestRuntime_LoseWritesAfterLosesTheNextSwapsUntilRestored(t *testing.T) {
	ctx := apiCtx()
	rt := NewRuntime(t)
	p := rt.Plane(t)
	deploy(t, rt, p, "web")

	rt.LoseWritesAfter(0)
	if _, err := p.Stop(ctx, "acme", "web"); err == nil {
		t.Fatal("a stop whose writes are lost succeeded")
	}
	if svc, err := p.Get(ctx, "acme", "web"); err != nil || svc.State != serviceplane.StateRunning {
		t.Fatalf("a lost write changed the record: %v", err)
	}

	rt.LoseWritesAfter(-1)
	if _, err := p.Stop(ctx, "acme", "web"); err != nil {
		t.Fatalf("stop after the writes are restored: %v", err)
	}

	rt.LoseWritesAfter(1)
	if !rt.landWrite() {
		t.Fatal("the one write let through did not land")
	}
	if rt.landWrite() {
		t.Fatal("a write past the limit landed")
	}
}

func TestGuard_CreateSwapAndDeleteCompareTheHeldValue(t *testing.T) {
	ctx := apiCtx()
	g := &guard{kv: kvstore.NewMemory()}

	if ok, err := g.Delete(ctx, "k", []byte("v1")); err != nil || ok {
		t.Fatalf("delete of a missing key: %v %v", ok, err)
	}
	if ok, err := g.Create(ctx, "k", []byte("v1")); err != nil || !ok {
		t.Fatalf("create: %v %v", ok, err)
	}
	if ok, err := g.Create(ctx, "k", []byte("v2")); err != nil || ok {
		t.Fatalf("a second create landed: %v %v", ok, err)
	}
	if ok, err := g.Swap(ctx, "k", []byte("v1"), []byte("v2")); err != nil || !ok {
		t.Fatalf("swap: %v %v", ok, err)
	}
	if ok, err := g.Delete(ctx, "k", []byte("v1")); err != nil || ok {
		t.Fatalf("a delete holding a stale value landed: %v %v", ok, err)
	}
	if ok, err := g.Delete(ctx, "k", []byte("v2")); err != nil || !ok {
		t.Fatalf("delete: %v %v", ok, err)
	}

	lost := &guard{kv: kvstore.NewMemory(), land: func() bool { return false }}
	if ok, err := lost.Create(ctx, "k", []byte("v1")); err != nil || !ok {
		t.Fatalf("create on the losing guard: %v %v", ok, err)
	}
	if ok, err := lost.Swap(ctx, "k", []byte("v1"), []byte("v2")); err != nil || ok {
		t.Fatalf("a lost swap landed: %v %v", ok, err)
	}
	if ok, err := lost.Delete(ctx, "k", []byte("v1")); err != nil || ok {
		t.Fatalf("a lost delete landed: %v %v", ok, err)
	}
}
