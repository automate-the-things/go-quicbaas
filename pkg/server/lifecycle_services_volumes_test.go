package server

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	bscommon "github.com/jeremyhahn/go-blockstore/pkg/common"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

var serviceVolumeNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

func TestServiceVolumeName_IsScopedByTenantServiceAndVolume(t *testing.T) {
	cases := []struct {
		name string
		a, b [3]string
	}{
		{name: "two tenants", a: [3]string{"acme", "web", "data"}, b: [3]string{"globex", "web", "data"}},
		{name: "two services of one tenant", a: [3]string{"acme", "web", "data"}, b: [3]string{"acme", "api", "data"}},
		{name: "two volumes of one service", a: [3]string{"acme", "web", "data"}, b: [3]string{"acme", "web", "logs"}},
		{name: "tenant/service boundary", a: [3]string{"ab", "c", "data"}, b: [3]string{"a", "bc", "data"}},
		{name: "service/volume boundary", a: [3]string{"acme", "ab", "c"}, b: [3]string{"acme", "a", "bc"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := serviceVolumeName(tc.a[0], tc.a[1], tc.a[2])
			y := serviceVolumeName(tc.b[0], tc.b[1], tc.b[2])
			if x == y {
				t.Fatalf("%v and %v share the claim name %q", tc.a, tc.b, x)
			}
			for _, n := range []string{x, y} {
				if !serviceVolumeNamePattern.MatchString(n) || len(n) != 38 {
					t.Fatalf("claim name %q (%d characters) is not a valid volume name", n, len(n))
				}
			}
		})
	}
}

// volumeTestService is a launchable service of acme/web in slot that
// declares the data volume.
func volumeTestService(tenant, name, slot string) *serviceplane.Service {
	m := serviceplane.Manifest{}
	m.Volumes = []serviceplane.Volume{{Name: "data", MountPath: "/var/lib/web", SizeBytes: 1 << 20}}
	svc := identityTestService(m)
	svc.Tenant, svc.Name, svc.Slot = tenant, name, slot
	svc.Manifest.Tenant, svc.Manifest.Name = tenant, name
	return svc
}

// Two slots, and two launches, of one service claim the same volume.
func TestContainerLauncher_VolumeClaimIsStableAcrossSlotsAndLaunches(t *testing.T) {
	fake := &fakeServiceContainers{}
	l := testLauncher(t, fake)
	for _, slot := range []string{"a", "b", "a"} {
		if err := l.Launch(context.Background(), volumeTestService("acme", "web", slot)); err != nil {
			t.Fatalf("Launch slot %s: %v", slot, err)
		}
	}
	want := serviceVolumeName("acme", "web", "data")
	for i, run := range fake.runs {
		if len(run.Volumes) != 1 || run.Volumes[0].Name != want || run.Volumes[0].Target != "/var/lib/web" {
			t.Fatalf("launch %d claims %+v, want %s at /var/lib/web", i, run.Volumes, want)
		}
	}
}

// A manifest that names no tenant or no service cannot scope its volume and
// is refused before the engine is touched.
func TestContainerLauncher_RefusesAnUnscopedVolume(t *testing.T) {
	for _, tc := range []struct{ name, tenant, svc string }{
		{name: "no tenant", svc: "web"},
		{name: "no service name", tenant: "acme"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeServiceContainers{}
			l := testLauncher(t, fake)
			svc := volumeTestService("acme", "web", "a")
			svc.Manifest.Tenant, svc.Manifest.Name = tc.tenant, tc.svc
			if err := l.Launch(context.Background(), svc); !errors.Is(err, errServiceUnenforceable) {
				t.Fatalf("Launch = %v, want errServiceUnenforceable", err)
			}
			if len(fake.pulled) != 0 || len(fake.runs) != 0 || len(fake.removed) != 0 {
				t.Fatalf("the engine was touched: pulled %v runs %d removed %v", fake.pulled, len(fake.runs), fake.removed)
			}
		})
	}
}

// serviceVolumeProvider is an in-memory volume provider that records every
// call as "<op> <volume>" and fails the calls failOn names.
type serviceVolumeProvider struct {
	orchestration.VolumeProvider // nil: only the methods below are used

	sizes  map[string]int64
	calls  []string
	failOn map[string]error
}

func newServiceVolumeProvider() *serviceVolumeProvider {
	return &serviceVolumeProvider{sizes: map[string]int64{}, failOn: map[string]error{}}
}

func (p *serviceVolumeProvider) record(op, id string) error {
	key := op + " " + id
	p.calls = append(p.calls, key)
	return p.failOn[key]
}

func (p *serviceVolumeProvider) count(op, id string) int {
	n := 0
	for _, c := range p.calls {
		if c == op+" "+id {
			n++
		}
	}
	return n
}

func (p *serviceVolumeProvider) Provision(_ context.Context, spec bscommon.VolumeSpec) (bscommon.Volume, error) {
	if err := p.record("provision", spec.Name); err != nil {
		return bscommon.Volume{}, err
	}
	p.sizes[spec.Name] = spec.SizeBytes
	return bscommon.Volume{ID: spec.Name, Spec: spec}, nil
}

func (p *serviceVolumeProvider) Status(_ context.Context, id string) (bscommon.VolumeStatus, error) {
	n, ok := p.sizes[id]
	if !ok {
		return bscommon.VolumeStatus{}, bscommon.ErrNotFound
	}
	return bscommon.VolumeStatus{ID: id, SizeBytes: n}, nil
}

func (p *serviceVolumeProvider) Resize(_ context.Context, id string, n int64) error {
	if err := p.record("resize", id); err != nil {
		return err
	}
	p.sizes[id] = n
	return nil
}

func (p *serviceVolumeProvider) Attach(_ context.Context, id string, node bscommon.NodeID) (bscommon.AttachInfo, error) {
	if err := p.record("attach", id); err != nil {
		return bscommon.AttachInfo{}, err
	}
	return bscommon.AttachInfo{DevicePath: "/dev/fake/" + id, Node: node}, nil
}

func (p *serviceVolumeProvider) Detach(_ context.Context, id string, _ bscommon.NodeID) error {
	return p.record("detach", id)
}

func (p *serviceVolumeProvider) Mount(_ context.Context, id, _ string, _ bscommon.MountOptions) error {
	return p.record("mount", id)
}

func (p *serviceVolumeProvider) Unmount(_ context.Context, id, _ string) error {
	return p.record("unmount", id)
}

func (p *serviceVolumeProvider) Delete(_ context.Context, id string) error {
	return p.record("delete", id)
}

// volumeTestEngine is a full container.ContainerRuntime over the
// behaviour of fakeServiceContainers. runErr fails Run, after starting the
// container startedID when that is set.
type volumeTestEngine struct {
	container.ContainerRuntime // nil: only the methods below are used

	fake      *fakeServiceContainers
	runErr    error
	startedID string
}

func newVolumeTestEngine() *volumeTestEngine {
	return &volumeTestEngine{fake: &fakeServiceContainers{}}
}

func (e *volumeTestEngine) Pull(ctx context.Context, image string) error {
	return e.fake.Pull(ctx, image)
}

func (e *volumeTestEngine) Run(ctx context.Context, spec *container.ContainerSpec) (string, error) {
	if e.runErr != nil {
		e.fake.runs = append(e.fake.runs, spec)
		return e.startedID, e.runErr
	}
	return e.fake.Run(ctx, spec)
}

func (e *volumeTestEngine) Stop(ctx context.Context, id string) error {
	return e.fake.Stop(ctx, id)
}

func (e *volumeTestEngine) Remove(ctx context.Context, id string) error {
	return e.fake.Remove(ctx, id)
}

func (e *volumeTestEngine) IsRunning(ctx context.Context, id string) (bool, error) {
	return e.fake.IsRunning(ctx, id)
}

func (e *volumeTestEngine) ExitCode(ctx context.Context, id string) (int, bool, error) {
	return e.fake.ExitCode(ctx, id)
}

// measuringVolumeEngine is a volumeTestEngine that resolves configuration
// after it measures the launch.
type measuringVolumeEngine struct{ *volumeTestEngine }

func (measuringVolumeEngine) ResolvesConfigAfterMeasure() bool { return true }

// volumeRig replaces wrapServiceVolumes with a volume runtime over its own
// provider and records the configuration each wrap was asked for.
type volumeRig struct {
	t        *testing.T
	prov     *serviceVolumeProvider
	staging  string
	cfgs     []fleet.VolumeConfig
	workDirs []string
}

func newVolumeRig(t *testing.T) *volumeRig {
	t.Helper()
	r := &volumeRig{t: t, prov: newServiceVolumeProvider(), staging: t.TempDir()}
	prev := wrapServiceVolumes
	wrapServiceVolumes = func(cfg fleet.VolumeConfig, workDir string, inner container.ContainerRuntime) (container.ContainerRuntime, error) {
		r.cfgs = append(r.cfgs, cfg)
		r.workDirs = append(r.workDirs, workDir)
		att, err := orchestration.NewVolumeAttacher(r.prov, "node-1", filepath.Join(cfg.StagingDir, cfg.Provider))
		if err != nil {
			return nil, err
		}
		return orchestration.NewVolumeRuntime(inner, att)
	}
	t.Cleanup(func() { wrapServiceVolumes = prev })
	return r
}

func (r *volumeRig) config() fleet.VolumeConfig {
	return fleet.VolumeConfig{Provider: "fake", StagingDir: r.staging}
}

// engine wraps inner in the service volume runtime on the rig's staging
// dir; the runtime is closed at the end of the test.
func (r *volumeRig) engine(inner serviceContainers) (serviceContainers, *orchestration.VolumeRuntime) {
	r.t.Helper()
	engine, closer, err := serviceVolumeEngine(inner, r.config(), "")
	if err != nil {
		r.t.Fatalf("serviceVolumeEngine: %v", err)
	}
	vr, ok := closer.(*orchestration.VolumeRuntime)
	if !ok {
		r.t.Fatalf("closer = %T, want the volume runtime", closer)
	}
	r.t.Cleanup(func() { _ = vr.Close() })
	return engine, vr
}

var dataClaim = serviceVolumeName("acme", "web", "data")

// A launch attaches the volume: the engine gets no claim, and the volume
// bind-mounted at the manifest's mount path.
func TestServiceVolumes_LaunchAttaches(t *testing.T) {
	rig := newVolumeRig(t)
	inner := newVolumeTestEngine()
	engine, vr := rig.engine(inner)
	if len(rig.workDirs) != 1 || rig.workDirs[0] != "" {
		t.Fatalf("work dirs = %q, want none: service containers carry no owner label", rig.workDirs)
	}
	l := testLauncher(t, engine)
	svc := volumeTestService("acme", "web", "a")
	if err := l.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if rig.prov.count("attach", dataClaim) != 1 || rig.prov.count("mount", dataClaim) != 1 {
		t.Fatalf("calls %v, want the data volume attached and mounted", rig.prov.calls)
	}
	run := inner.fake.runs[0]
	if len(run.Volumes) != 0 {
		t.Fatalf("the engine was handed claims %+v", run.Volumes)
	}
	var mounts []container.ContainerMount
	for _, m := range run.Mounts {
		if m.Target == "/var/lib/web" {
			mounts = append(mounts, m)
		}
	}
	if len(mounts) != 1 || !strings.HasPrefix(mounts[0].Source, rig.staging+string(filepath.Separator)) {
		t.Fatalf("mounts = %+v, want one bind mount of the staged volume at /var/lib/web", run.Mounts)
	}
	if got := vr.Attached(serviceInstanceName(svc)); len(got) != 1 || got[0].Claim.Name != dataClaim {
		t.Fatalf("Attached = %+v, want the data volume", got)
	}
}

// Without a provider the engine is returned as it is, and a claim reaches
// it as a claim, which ContainerSpec.Validate refuses.
func TestServiceVolumes_NoProviderLeavesTheEngine(t *testing.T) {
	rig := newVolumeRig(t)
	inner := newVolumeTestEngine()
	engine, closer, err := serviceVolumeEngine(inner, fleet.VolumeConfig{}, t.TempDir())
	if err != nil || closer != nil || engine != serviceContainers(inner) {
		t.Fatalf("serviceVolumeEngine = %T, %v, %v; want the engine itself and no closer", engine, closer, err)
	}
	if len(rig.cfgs) != 0 {
		t.Fatal("the engine was wrapped without a provider")
	}
	if err := testLauncher(t, engine).Launch(context.Background(), volumeTestService("acme", "web", "a")); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	run := inner.fake.runs[0]
	if len(run.Volumes) != 1 || run.Volumes[0].Name != dataClaim {
		t.Fatalf("volumes = %+v, want the claim", run.Volumes)
	}
	if err := run.Validate(); !errors.Is(err, orchestration.ErrVolumeUnsupported) {
		t.Fatalf("Validate = %v, want the unattached claim refused", err)
	}
}

// A failed launch, also one that started the container, leaves the volume
// released, and the next launch succeeds.
func TestServiceVolumes_FailedLaunchReleases(t *testing.T) {
	for _, tc := range []struct{ name, started string }{
		{name: "run fails"},
		{name: "run fails after starting", started: "started-123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVolumeRig(t)
			inner := newVolumeTestEngine()
			inner.runErr, inner.startedID = errors.New("image digest does not match the pin"), tc.started
			engine, vr := rig.engine(inner)
			l := testLauncher(t, engine)
			svc := volumeTestService("acme", "web", "a")
			if err := l.Launch(context.Background(), svc); err == nil {
				t.Fatal("Launch succeeded")
			}
			if rig.prov.count("unmount", dataClaim) != 1 || rig.prov.count("detach", dataClaim) != 1 {
				t.Fatalf("calls %v, want the volume unmounted and detached", rig.prov.calls)
			}
			if tc.started != "" && !slices.Contains(inner.fake.removed, tc.started) {
				t.Fatalf("removed %v, want the started container", inner.fake.removed)
			}
			if got := vr.Attached(serviceInstanceName(svc)); len(got) != 0 {
				t.Fatalf("Attached = %+v after a failed launch", got)
			}
			inner.runErr = nil
			if err := l.Launch(context.Background(), svc); err != nil {
				t.Fatalf("Launch after the failure: %v", err)
			}
		})
	}
}

// Halt releases the volume, also when the container is already gone; a
// release that fails is Halt's error.
func TestServiceVolumes_HaltReleases(t *testing.T) {
	for _, tc := range []struct {
		name    string
		missing bool
		fail    bool
	}{
		{name: "running"},
		{name: "already gone", missing: true},
		{name: "release fails", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVolumeRig(t)
			inner := newVolumeTestEngine()
			engine, vr := rig.engine(inner)
			l := testLauncher(t, engine)
			svc := volumeTestService("acme", "web", "a")
			if err := l.Launch(context.Background(), svc); err != nil {
				t.Fatalf("Launch: %v", err)
			}
			inner.fake.missing = tc.missing
			busy := errors.New("target is busy")
			if tc.fail {
				rig.prov.failOn["unmount "+dataClaim] = busy
			}
			err := l.Halt(context.Background(), svc)
			if tc.fail {
				if !errors.Is(err, busy) {
					t.Fatalf("Halt = %v, want the release error", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Halt: %v", err)
			}
			if rig.prov.count("unmount", dataClaim) != 1 || rig.prov.count("detach", dataClaim) != 1 {
				t.Fatalf("calls %v, want the volume unmounted and detached", rig.prov.calls)
			}
			if rig.prov.count("delete", dataClaim) != 0 {
				t.Fatalf("calls %v: a halt deleted the volume", rig.prov.calls)
			}
			if got := vr.Attached(serviceInstanceName(svc)); len(got) != 0 {
				t.Fatalf("Attached = %+v after Halt", got)
			}
		})
	}
}

// A restarted server takes over the volume of a service that kept running:
// a halt then releases it, and a relaunch succeeds.
func TestServiceVolumes_RestartTakesOver(t *testing.T) {
	for _, tc := range []struct {
		name     string
		relaunch bool
	}{
		{name: "halt"},
		{name: "relaunch", relaunch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVolumeRig(t)
			inner := newVolumeTestEngine()
			engine, vr := rig.engine(inner)
			svc := volumeTestService("acme", "web", "a")
			if err := testLauncher(t, engine).Launch(context.Background(), svc); err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if err := vr.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			engine, vr = rig.engine(inner)
			name := serviceInstanceName(svc)
			if got := vr.Attached(name); len(got) != 1 || got[0].Claim.Name != dataClaim {
				t.Fatalf("Attached after restart = %+v, want the data volume", got)
			}
			if rig.prov.count("unmount", dataClaim) != 0 {
				t.Fatalf("calls %v: the restart released the volume", rig.prov.calls)
			}
			l := testLauncher(t, engine)
			if tc.relaunch {
				if err := l.Launch(context.Background(), svc); err != nil {
					t.Fatalf("relaunch after restart: %v", err)
				}
				if got := vr.Attached(name); len(got) != 1 {
					t.Fatalf("Attached after relaunch = %+v", got)
				}
				return
			}
			if err := l.Halt(context.Background(), svc); err != nil {
				t.Fatalf("Halt after restart: %v", err)
			}
			if rig.prov.count("unmount", dataClaim) != 1 || rig.prov.count("detach", dataClaim) != 1 {
				t.Fatalf("calls %v, want the volume released", rig.prov.calls)
			}
		})
	}
}

// A second slot beside a running one is refused and the first keeps its
// volume; another tenant's service of the same names launches beside it.
func TestServiceVolumes_SecondSlotRefused(t *testing.T) {
	rig := newVolumeRig(t)
	inner := newVolumeTestEngine()
	engine, vr := rig.engine(inner)
	l := testLauncher(t, engine)
	first := volumeTestService("acme", "web", "a")
	if err := l.Launch(context.Background(), first); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := l.Launch(context.Background(), volumeTestService("acme", "web", "b")); !errors.Is(err, orchestration.ErrVolumeInUse) {
		t.Fatalf("second slot = %v, want ErrVolumeInUse", err)
	}
	if got := vr.Attached(serviceInstanceName(first)); len(got) != 1 || got[0].Claim.Name != dataClaim {
		t.Fatalf("first slot's volumes = %+v, want the data volume", got)
	}
	if rig.prov.count("unmount", dataClaim) != 0 {
		t.Fatalf("calls %v: the refusal released the running slot's volume", rig.prov.calls)
	}
	other := volumeTestService("globex", "web", "a")
	if err := l.Launch(context.Background(), other); err != nil {
		t.Fatalf("other tenant's Launch: %v", err)
	}
	if got := vr.Attached(serviceInstanceName(other)); len(got) != 1 || got[0].Claim.Name != serviceVolumeName("globex", "web", "data") {
		t.Fatalf("other tenant's volumes = %+v", got)
	}
}

// The adapter answers the inner engine's exit code and lets ResolvesConfig
// see whether the engine measures.
func TestServiceVolumes_AdapterExitCodeAndMeasure(t *testing.T) {
	rig := newVolumeRig(t)
	inner := newVolumeTestEngine()
	inner.fake.exited, inner.fake.exitCode = true, 3
	engine, _ := rig.engine(inner)
	if code, exited, err := engine.ExitCode(context.Background(), "x"); err != nil || !exited || code != 3 {
		t.Fatalf("ExitCode = %d, %t, %v; want 3, true, nil", code, exited, err)
	}
	if container.ResolvesConfig(engine) {
		t.Fatal("ResolvesConfig is true for an engine that does not measure")
	}
	rig.staging = t.TempDir()
	measured, _ := rig.engine(measuringVolumeEngine{newVolumeTestEngine()})
	if !container.ResolvesConfig(measured) {
		t.Fatal("ResolvesConfig is false through the adapter for an engine that measures")
	}
}

// useVolumeTestEngine makes the node's service engine a full container
// runtime fake.
func useVolumeTestEngine(t *testing.T) *volumeTestEngine {
	t.Helper()
	inner := newVolumeTestEngine()
	prev := newServiceContainers
	newServiceContainers = func(interfaces.Logger) (serviceContainers, error) { return inner, nil }
	t.Cleanup(func() { newServiceContainers = prev })
	return inner
}

func TestComposedServicePlaneRuntime_VolumeConfigErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cfg      fleet.VolumeConfig
		fake     bool // the engine is not a container runtime
		realWrap bool
	}{
		{name: "unknown provider", cfg: fleet.VolumeConfig{Provider: "nosuch", NodeID: "n", StagingDir: "/nonexistent/staging"}, realWrap: true},
		{name: "relative staging dir", cfg: fleet.VolumeConfig{Provider: "fake", StagingDir: "rel/staging"}},
		{name: "no data dir and no staging dir", cfg: fleet.VolumeConfig{Provider: "fake"}},
		{name: "engine cannot be wrapped", cfg: fleet.VolumeConfig{Provider: "fake", StagingDir: "/nonexistent/staging"}, fake: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.realWrap {
				newVolumeRig(t)
			}
			if tc.fake {
				useFakeServiceContainers(t)
			} else {
				useVolumeTestEngine(t)
			}
			srv := grantsTestServer(t)
			srv.opts.servicePlane = &service.ServicePlaneRuntime{Verifier: serviceplane.Keyring{"k1": manifestPublicKey(t)}, Volumes: tc.cfg}
			rt, err := srv.composedServicePlaneRuntime()
			if !errors.Is(err, errServicesConfig) || rt != nil {
				t.Fatalf("got %v, %v; want errServicesConfig", rt, err)
			}
			if srv.serviceVolumes != nil {
				t.Fatal("a failed composition kept a volume runtime")
			}
		})
	}
}

func TestComposedServicePlaneRuntime_ComposerLauncherIsNotWrapped(t *testing.T) {
	rig := newVolumeRig(t)
	useVolumeTestEngine(t)
	srv := grantsTestServer(t)
	launcher := &containerLauncher{node: "composer"}
	srv.opts.servicePlane = &service.ServicePlaneRuntime{Launcher: launcher, Volumes: rig.config()}
	rt, err := srv.composedServicePlaneRuntime()
	if err != nil || rt == nil || rt.Launcher != launcher {
		t.Fatalf("got %v, %v; want the composer's launcher", rt, err)
	}
	if len(rig.cfgs) != 0 || srv.serviceVolumes != nil {
		t.Fatal("the composer's launcher was wrapped")
	}
}

// The node's launcher gets the volume engine on <data dir>/services/volumes
// by default; closing it at shutdown lets a second engine open the dir.
func TestComposedServicePlaneRuntime_WrapsAndClosesServiceVolumes(t *testing.T) {
	rig := newVolumeRig(t)
	inner := useVolumeTestEngine(t)
	srv := grantsTestServer(t)
	srv.config.Storage.DataDir = t.TempDir()
	srv.opts.servicePlane = &service.ServicePlaneRuntime{Verifier: serviceplane.Keyring{"k1": manifestPublicKey(t)}, Volumes: fleet.VolumeConfig{Provider: "fake"}}
	rt, err := srv.composedServicePlaneRuntime()
	if err != nil || rt == nil {
		t.Fatalf("got %v, %v; want a runtime", rt, err)
	}
	t.Cleanup(func() { _ = srv.closeServiceVolumes() })
	l, ok := rt.Launcher.(*containerLauncher)
	if !ok {
		t.Fatalf("launcher = %T, want the node's", rt.Launcher)
	}
	if _, ok := l.engine.(*serviceVolumeContainers); !ok {
		t.Fatalf("engine = %T, want the volume adapter", l.engine)
	}
	want := filepath.Join(srv.config.Storage.DataDir, "services", "volumes")
	if len(rig.cfgs) != 1 || rig.cfgs[0].StagingDir != want {
		t.Fatalf("staging dirs = %+v, want %s", rig.cfgs, want)
	}
	if srv.serviceVolumes == nil {
		t.Fatal("no volume runtime kept for shutdown")
	}
	if _, _, err := serviceVolumeEngine(inner, rig.cfgs[0], ""); !errors.Is(err, orchestration.ErrVolumeStateLocked) {
		t.Fatalf("second engine before close = %v, want ErrVolumeStateLocked", err)
	}
	if err := srv.closeServiceVolumes(); err != nil {
		t.Fatalf("closeServiceVolumes: %v", err)
	}
	if srv.serviceVolumes != nil {
		t.Fatal("the closed runtime was kept")
	}
	_, closer, err := serviceVolumeEngine(inner, rig.cfgs[0], "")
	if err != nil {
		t.Fatalf("second engine after close: %v", err)
	}
	_ = closer.Close()
}
