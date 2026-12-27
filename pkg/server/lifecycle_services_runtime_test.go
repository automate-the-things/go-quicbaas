package server

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

type fakeServiceContainers struct {
	pulled  []string
	runs    []*orchestration.ContainerSpec
	stopped []string
	removed []string
	missing bool
	// exited makes IsRunning report the container stopped; inspectErr
	// is its error.
	exited     bool
	inspectErr error
	inspected  []string
	// exitCode is the code ExitCode reports once exited is set.
	exitCode int
}

// Exec runs every command to exit 0 in a container that is there.
func (f *fakeServiceContainers) Exec(_ context.Context, id string, _ *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	if err := f.notFound(id); err != nil {
		return nil, err
	}
	return &orchestration.ExecResult{}, nil
}

func (f *fakeServiceContainers) notFound(id string) error {
	if f.missing {
		return &orchestration.ContainerNotFoundError{ContainerID: id}
	}
	return nil
}

func (f *fakeServiceContainers) Pull(_ context.Context, image string) error {
	f.pulled = append(f.pulled, image)
	return nil
}

func (f *fakeServiceContainers) Run(_ context.Context, spec *orchestration.ContainerSpec) (string, error) {
	f.runs = append(f.runs, spec)
	return spec.Name, nil
}

func (f *fakeServiceContainers) Stop(_ context.Context, id string) error {
	f.stopped = append(f.stopped, id)
	return f.notFound(id)
}

func (f *fakeServiceContainers) Remove(_ context.Context, id string) error {
	f.removed = append(f.removed, id)
	return f.notFound(id)
}

func (f *fakeServiceContainers) IsRunning(_ context.Context, id string) (bool, error) {
	f.inspected = append(f.inspected, id)
	if err := f.notFound(id); err != nil {
		return false, err
	}
	return !f.exited, f.inspectErr
}

func (f *fakeServiceContainers) ExitCode(_ context.Context, id string) (int, bool, error) {
	f.inspected = append(f.inspected, id)
	if err := f.notFound(id); err != nil {
		return 0, false, err
	}
	if !f.exited {
		return 0, false, f.inspectErr
	}
	return f.exitCode, true, f.inspectErr
}

func useFakeServiceContainers(t *testing.T) *fakeServiceContainers {
	t.Helper()
	fake := &fakeServiceContainers{}
	prev := newServiceContainers
	newServiceContainers = func(interfaces.Logger) (serviceContainers, error) { return fake, nil }
	t.Cleanup(func() { newServiceContainers = prev })
	return fake
}

func manifestPublicKey(t *testing.T) crypto.PublicKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key.Public()
}

func TestComposedServicePlaneRuntime_NotComposedIsNil(t *testing.T) {
	srv := grantsTestServer(t)
	rt, err := srv.composedServicePlaneRuntime()
	if err != nil || rt != nil {
		t.Fatalf("no composed service plane: got %v, %v; want nil, nil", rt, err)
	}
}

func TestComposedServicePlaneRuntime_KeepsTheComposerLauncher(t *testing.T) {
	srv := grantsTestServer(t)
	launcher := &containerLauncher{node: "composer"}
	keyring := serviceplane.Keyring{"k1": manifestPublicKey(t)}
	srv.opts.servicePlane = &service.ServicePlaneRuntime{Launcher: launcher, Verifier: keyring}
	rt, err := srv.composedServicePlaneRuntime()
	if err != nil || rt == nil {
		t.Fatalf("got %v, %v; want the composed runtime", rt, err)
	}
	if rt.Launcher != launcher {
		t.Fatalf("launcher = %#v, want the composer's", rt.Launcher)
	}
	if got, ok := rt.Verifier.(serviceplane.Keyring); !ok || got["k1"] == nil {
		t.Fatalf("verifier = %#v, want the composer's keyring", rt.Verifier)
	}
}

func TestComposedServicePlaneRuntime_FillsTheNodeLauncherAndAnswersServices(t *testing.T) {
	useFakeServiceContainers(t)
	srv := grantsTestServer(t)
	keyring := serviceplane.Keyring{"k1": manifestPublicKey(t)}
	srv.opts.servicePlane = &service.ServicePlaneRuntime{Verifier: keyring}
	rt, err := srv.composedServicePlaneRuntime()
	if err != nil || rt == nil {
		t.Fatalf("got %v, %v; want a runtime", rt, err)
	}
	if l, ok := rt.Launcher.(*containerLauncher); !ok {
		t.Fatalf("launcher = %#v, want the node's container launcher", rt.Launcher)
	} else if srv.serviceProbes == nil || l.probes != srv.serviceProbes || l.probes.node != l.node {
		t.Fatalf("probes = %+v, want the launcher's own, kept for shutdown", srv.serviceProbes)
	} else if engine, err := l.probes.engineFor(&serviceplane.Manifest{}); err != nil || engine != l.engine {
		t.Fatalf("the probes reach a node unit on %v, %v, want the launcher's engine", engine, err)
	} else if _, err := l.probes.engineFor(&serviceplane.Manifest{IsolationClass: serviceplane.IsolationConfidentialVM}); !errors.Is(err, serviceplane.ErrSandboxProvider) {
		t.Fatalf("the probes' engine for a confidential-vm unit: %v, want the launcher's refusal", err)
	}
	if got, ok := rt.Verifier.(serviceplane.Keyring); !ok || len(got) != 1 || got["k1"] == nil {
		t.Fatalf("verifier = %#v, want the composer's keyring holding k1", rt.Verifier)
	}
	if rt.Appraiser != nil || rt.Domain != "" {
		t.Fatalf("runtime = %+v, want no appraiser and the SPIFFE trust domain default", rt)
	}
	if srv.opts.servicePlane.Launcher != nil {
		t.Fatal("filling the launcher changed the composer's runtime")
	}
	resolve := srv.servicePlaneResolver(*rt)
	if _, err := resolve(context.Background()); !errors.Is(err, errServicePlaneStore) {
		t.Fatalf("resolve: %v, want the plane build to reach the store", err)
	}
	svc := service.NewServicesService(resolve)
	_, err = svc.Start(tenantctx.WithTenant(context.Background(), "acme"), &service.ServiceNameRequest{Name: "web"})
	if err == nil || errors.Is(err, service.ErrServicePlaneNotConfigured) {
		t.Fatalf("Start: %v, want an answer other than not configured", err)
	}
}

func TestContainerLauncher_MapsSpecAndToleratesNotFound(t *testing.T) {
	fake := &fakeServiceContainers{missing: true}
	l := testLauncher(t, fake)
	svc := &serviceplane.Service{Tenant: "acme", Name: "web", Slot: "b"}
	svc.Manifest.Containers = []serviceplane.Container{{Name: "web", Image: serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}}}
	svc.Manifest.Ports = []serviceplane.Port{{Name: "http", Port: 8080, Protocol: "tcp"}, {Name: "dns", Port: 53, Protocol: "UDP"}}
	svc.Manifest.Resources.MemoryBytes = 64 << 20
	svc.Manifest.Resources.MilliCPU = 250
	svc.Manifest.Policy = serviceplane.PolicyRefs{Sandbox: "default", Mount: "rw-root", Network: "egress-allow"}

	if err := l.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if want := []string{"registry.example/web@sha256:abcd"}; !reflect.DeepEqual(fake.pulled, want) {
		t.Fatalf("pulled %v, want %v", fake.pulled, want)
	}
	if len(fake.runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(fake.runs))
	}
	spec := fake.runs[0]
	if spec.Name != serviceInstanceName(svc) || spec.Image != "registry.example/web" || spec.ImageDigest != "sha256:abcd" {
		t.Fatalf("spec name/image = %q %q %q", spec.Name, spec.Image, spec.ImageDigest)
	}
	// Each container port is published at a host port of the instance's own
	// (F9), never port:port.
	if len(spec.Ports) != 2 {
		t.Fatalf("ports %v, want one mapping each for 8080 and 53/udp", spec.Ports)
	}
	published := map[string]string{}
	for _, p := range spec.Ports {
		host, container, ok := strings.Cut(p, ":")
		if !ok {
			t.Fatalf("port mapping %q has no host part", p)
		}
		if n, err := strconv.Atoi(host); err != nil || n <= 0 || n > 65535 {
			t.Fatalf("port mapping %q has no valid host port", p)
		}
		published[container] = host
	}
	if published["8080"] == "" || published["53/udp"] == "" || published["8080"] == published["53/udp"] {
		t.Fatalf("ports %v, want distinct host ports for 8080 and 53/udp", spec.Ports)
	}
	if spec.MemoryBytes != 64<<20 {
		t.Fatalf("memory %d", spec.MemoryBytes)
	}
	wantLabels := map[string]string{"quicbaas.service.tenant": "acme", "quicbaas.service.name": "web", "quicbaas.service.slot": "b"}
	if !reflect.DeepEqual(spec.Labels, wantLabels) {
		t.Fatalf("labels %v, want %v", spec.Labels, wantLabels)
	}

	if err := l.Halt(context.Background(), svc); err != nil {
		t.Fatalf("Halt of a gone container: %v", err)
	}
	if name := serviceInstanceName(svc); fake.stopped[0] != name || fake.removed[len(fake.removed)-1] != name {
		t.Fatalf("halt stopped %v removed %v", fake.stopped, fake.removed)
	}
	if got := serviceInstanceName(&serviceplane.Service{Tenant: "acme", Name: "web"}); !strings.HasPrefix(got, "qbsvc-") || !strings.HasSuffix(got, "-live") {
		t.Fatalf("unslotted name = %q", got)
	}
}

// A denied-egress, read-only-root manifest reaches the runtime as a spec that
// carries both, with its CPU limit and a dropped capability set.
func TestContainerLauncher_AppliesSignedIsolation(t *testing.T) {
	fake := &fakeServiceContainers{missing: true}
	l := testLauncher(t, fake)
	svc := &serviceplane.Service{Tenant: "acme", Name: "web", Slot: "a"}
	svc.Manifest.Containers = []serviceplane.Container{{Name: "web", Image: serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}}}
	svc.Manifest.Policy = serviceplane.PolicyRefs{Sandbox: "default", Mount: "ro-root", Network: "egress-none"}
	svc.Manifest.Resources = serviceplane.Resources{MilliCPU: 250, MemoryBytes: 64 << 20}

	if err := l.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(fake.runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(fake.runs))
	}
	spec := fake.runs[0]
	if spec.Network != string(orchestration.SandboxNetworkNone) {
		t.Fatalf("network = %q, want none", spec.Network)
	}
	if !spec.ReadOnlyRootfs {
		t.Fatal("root filesystem is writable, want read-only")
	}
	if spec.MilliCPU != 250 {
		t.Fatalf("milli cpu = %d, want 250", spec.MilliCPU)
	}
	if !reflect.DeepEqual(spec.CapDrop, []string{"ALL"}) || spec.PidsLimit <= 0 {
		t.Fatalf("sandbox cap drop %v pids %d", spec.CapDrop, spec.PidsLimit)
	}
}

// A constraint the node cannot enforce refuses the launch before the engine
// is touched, so nothing runs on engine defaults.
func TestContainerLauncher_RefusesUnenforceableConstraint(t *testing.T) {
	base := func() *serviceplane.Service {
		svc := &serviceplane.Service{Tenant: "acme", Name: "web", Slot: "a"}
		svc.Manifest.Containers = []serviceplane.Container{{Name: "web", Image: serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}}}
		svc.Manifest.Policy = serviceplane.PolicyRefs{Sandbox: "default", Mount: "ro-root", Network: "egress-none"}
		svc.Manifest.Resources = serviceplane.Resources{MilliCPU: 250, MemoryBytes: 64 << 20}
		return svc
	}
	cases := map[string]func(*serviceplane.Service){
		"sandbox":  func(s *serviceplane.Service) { s.Manifest.Policy.Sandbox = "gvisor-strict" },
		"mount":    func(s *serviceplane.Service) { s.Manifest.Policy.Mount = "overlay-quota" },
		"network":  func(s *serviceplane.Service) { s.Manifest.Policy.Network = "egress-allowlist" },
		"no cpu":   func(s *serviceplane.Service) { s.Manifest.Resources.MilliCPU = 0 },
		"no other": func(s *serviceplane.Service) { s.Manifest.Policy.Network = "" },
		"secret env reference": func(s *serviceplane.Service) {
			s.Manifest.Env = []serviceplane.EnvVar{{Name: "DB_PASSWORD", ValueFrom: &serviceplane.ValueSource{SecretRef: &serviceplane.SecretRef{Path: "/web/db"}}}}
		},
		"platform env name": func(s *serviceplane.Service) {
			v := "/tmp/forged.pem"
			s.Manifest.Env = []serviceplane.EnvVar{{Name: serviceEnvSVID, Value: &v}}
		},
		"env without value": func(s *serviceplane.Service) {
			s.Manifest.Env = []serviceplane.EnvVar{{Name: "LOG_LEVEL"}}
		},
		"secret volume": func(s *serviceplane.Service) {
			s.Manifest.Volumes = []serviceplane.Volume{{Name: "tls", MountPath: "/etc/tls", Secret: &serviceplane.SecretRef{Path: "/web/tls"}}}
		},
		"liveness probe": func(s *serviceplane.Service) {
			s.Manifest.Containers[0].LivenessProbe = &serviceplane.Probe{Exec: &serviceplane.ExecProbe{Command: []string{"/bin/check"}}}
		},
		"readiness probe with no plane to report to": func(s *serviceplane.Service) {
			s.Manifest.Containers[0].ReadinessProbe = &serviceplane.Probe{Exec: &serviceplane.ExecProbe{Command: []string{"/bin/check"}}}
		},
		"restart policy Always":    func(s *serviceplane.Service) { s.Manifest.RestartPolicy = serviceplane.RestartAlways },
		"restart policy OnFailure": func(s *serviceplane.Service) { s.Manifest.RestartPolicy = serviceplane.RestartOnFailure },
		"restart policy Never":     func(s *serviceplane.Service) { s.Manifest.RestartPolicy = serviceplane.RestartNever },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			fake := &fakeServiceContainers{missing: true}
			l := testLauncher(t, fake)
			svc := base()
			mutate(svc)
			err := l.Launch(context.Background(), svc)
			if !errors.Is(err, errServiceUnenforceable) {
				t.Fatalf("Launch = %v, want errServiceUnenforceable", err)
			}
			if len(fake.pulled) != 0 || len(fake.runs) != 0 || len(fake.removed) != 0 {
				t.Fatalf("engine touched: pulled %v runs %d removed %v", fake.pulled, len(fake.runs), fake.removed)
			}
		})
	}
}

var _ serviceplane.ManifestAdmitter = (*containerLauncher)(nil)

// TestContainerLauncher_AdmitManifest: the launcher refuses, before the
// plane stores anything, a liveness probe and each restart policy a manifest
// names, Always too, naming the field; an empty policy, no probe and the
// probes that gate readiness pass.
func TestContainerLauncher_AdmitManifest(t *testing.T) {
	base := func() *serviceplane.Manifest {
		m := &serviceplane.Manifest{Tenant: "acme", Name: "web"}
		m.Containers = []serviceplane.Container{
			{Name: "proxy", Role: serviceplane.RoleSidecar, Image: serviceplane.Image{Reference: "registry.example/proxy", Digest: "sha256:abcd"}},
			{Name: "web", Image: serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}},
		}
		return m
	}
	l := testLauncher(t, &fakeServiceContainers{missing: true})
	live := base()
	live.Containers[1].LivenessProbe = &serviceplane.Probe{Exec: &serviceplane.ExecProbe{Command: []string{"/bin/check"}}}
	var pe *serviceplane.ProbeError
	if err := l.AdmitManifest(live); !errors.As(err, &pe) || pe.Field != "containers[1].livenessProbe" {
		t.Errorf("livenessProbe: AdmitManifest = %v, want a ProbeError on containers[1].livenessProbe", err)
	}
	probes := map[string]func(*serviceplane.Container){
		"readinessProbe": func(c *serviceplane.Container) {
			c.ReadinessProbe = &serviceplane.Probe{HTTPGet: &serviceplane.HTTPGetProbe{Path: "/ready", Port: "http"}}
		},
		"startupProbe": func(c *serviceplane.Container) {
			c.StartupProbe = &serviceplane.Probe{TCPSocket: &serviceplane.TCPSocketProbe{Port: "http"}}
		},
	}
	for name, set := range probes {
		m := base()
		set(&m.Containers[1])
		if err := l.AdmitManifest(m); err != nil {
			t.Errorf("%s: AdmitManifest = %v, want nil", name, err)
		}
	}
	for _, p := range []serviceplane.RestartPolicy{serviceplane.RestartAlways, serviceplane.RestartOnFailure, serviceplane.RestartNever} {
		m := base()
		m.RestartPolicy = p
		var me *serviceplane.ManifestError
		if err := l.AdmitManifest(m); !errors.As(err, &me) || me.Field != "restartPolicy" {
			t.Errorf("policy %s: AdmitManifest = %v, want a ManifestError on restartPolicy", p, err)
		}
	}
	if err := l.AdmitManifest(base()); err != nil {
		t.Errorf("an empty policy and no probe: AdmitManifest = %v, want nil", err)
	}
}

// TestContainerLauncher_RefusesAUnitItCannotRunWhole: until the unit launch
// runs init, main and sidecar containers in one sandbox, a unit of more
// than one container, of none, or whose one container is not main, is
// refused with errServiceUnenforceable before the engine is touched; a
// unit of one main container, its role named or not, runs that container's
// image.
func TestContainerLauncher_RefusesAUnitItCannotRunWhole(t *testing.T) {
	image := func(name string) serviceplane.Image {
		return serviceplane.Image{Reference: "registry.example/" + name, Digest: "sha256:" + name}
	}
	base := func() *serviceplane.Service {
		svc := &serviceplane.Service{Tenant: "acme", Name: "web", Slot: "a"}
		svc.Manifest.Policy = serviceplane.PolicyRefs{Sandbox: "default", Mount: "ro-root", Network: "egress-none"}
		svc.Manifest.Resources = serviceplane.Resources{MilliCPU: 250, MemoryBytes: 64 << 20}
		return svc
	}
	refused := map[string][]serviceplane.Container{
		"three containers": {
			{Name: "migrate", Role: serviceplane.RoleInit, Image: image("migrate")},
			{Name: "web", Role: serviceplane.RoleMain, Image: image("web")},
			{Name: "proxy", Role: serviceplane.RoleSidecar, Image: image("proxy")},
		},
		"two mains":    {{Name: "web", Image: image("web")}, {Name: "api", Image: image("api")}},
		"none":         nil,
		"only init":    {{Name: "migrate", Role: serviceplane.RoleInit, Image: image("migrate")}},
		"only sidecar": {{Name: "proxy", Role: serviceplane.RoleSidecar, Image: image("proxy")}},
		"unknown role": {{Name: "web", Role: "daemon", Image: image("web")}},
	}
	for name, cs := range refused {
		t.Run(name, func(t *testing.T) {
			fake := &fakeServiceContainers{missing: true}
			l := testLauncher(t, fake)
			svc := base()
			svc.Manifest.Containers = cs
			err := l.Launch(context.Background(), svc)
			if !errors.Is(err, errServiceUnenforceable) {
				t.Fatalf("Launch = %v, want errServiceUnenforceable", err)
			}
			if len(fake.pulled) != 0 || len(fake.runs) != 0 || len(fake.removed) != 0 {
				t.Fatalf("engine touched: pulled %v runs %d removed %v", fake.pulled, len(fake.runs), fake.removed)
			}
		})
	}
	for _, role := range []serviceplane.ContainerRole{"", serviceplane.RoleMain} {
		fake := &fakeServiceContainers{missing: true}
		l := testLauncher(t, fake)
		svc := base()
		svc.Manifest.Containers = []serviceplane.Container{{Name: "web", Role: role, Image: image("web")}}
		if err := l.Launch(context.Background(), svc); err != nil {
			t.Fatalf("role %q: Launch = %v", role, err)
		}
		if len(fake.pulled) != 1 || fake.pulled[0] != "registry.example/web@sha256:web" || len(fake.runs) != 1 ||
			fake.runs[0].Image != "registry.example/web" || fake.runs[0].ImageDigest != "sha256:web" {
			t.Fatalf("role %q: pulled %v runs %+v", role, fake.pulled, fake.runs)
		}
	}
}

// TestServiceContainerName_HyphensDoNotCollide: tenant/name pairs that join
// to the same hyphenated text still name different containers.
func TestServiceContainerName_HyphensDoNotCollide(t *testing.T) {
	a := serviceInstanceName(&serviceplane.Service{Tenant: "a-b", Name: "c", Slot: "a"})
	b := serviceInstanceName(&serviceplane.Service{Tenant: "a", Name: "b-c", Slot: "a"})
	if a == b {
		t.Fatalf("a-b/c and a/b-c share the container name %q", a)
	}
	if again := serviceInstanceName(&serviceplane.Service{Tenant: "a-b", Name: "c", Slot: "a"}); again != a {
		t.Fatalf("the same service named %q then %q", a, again)
	}
}

func TestContainerLauncher_HaltReportsOtherErrors(t *testing.T) {
	l := testLauncher(t, &failingStop{})
	if err := l.Halt(context.Background(), oneContainerService(testServiceNode)); err == nil {
		t.Fatal("Halt hid a stop failure")
	}
}

const testServiceNode = "node-a"

// oneContainerService is acme/web placed on node, a unit of one main
// container named web.
func oneContainerService(node string) *serviceplane.Service {
	svc := &serviceplane.Service{Tenant: "acme", Name: "web", Node: node}
	svc.Manifest.Containers = []serviceplane.Container{{Name: "web"}}
	return svc
}

// A launch records its node as the owner; later verbs go to that owner
// only, and a service another agent owns is refused, never run or halted
// on this node's engine.
func TestContainerLauncher_OwningAgent(t *testing.T) {
	ctx := context.Background()
	fake := &fakeServiceContainers{missing: true}
	l := testLauncher(t, fake)
	svc := &serviceplane.Service{Tenant: "acme", Name: "web"}
	svc.Manifest.Containers = []serviceplane.Container{{Name: "web", Image: serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}}}
	svc.Manifest.Policy = serviceplane.PolicyRefs{Sandbox: "default", Mount: "rw-root", Network: "egress-allow"}
	svc.Manifest.Resources.MemoryBytes, svc.Manifest.Resources.MilliCPU = 64<<20, 250
	if err := l.Launch(ctx, svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if svc.Node != testServiceNode {
		t.Fatalf("owner = %q, want %q", svc.Node, testServiceNode)
	}

	remote := *svc
	remote.Node = "node-b"
	var unreachable *ServiceNodeUnreachableError
	if err := l.Launch(ctx, &remote); !errors.As(err, &unreachable) || unreachable.Node != "node-b" {
		t.Fatalf("Launch of node-b's service: %v, want unreachable", err)
	}
	if err := l.Halt(ctx, &remote); !errors.As(err, &unreachable) {
		t.Fatalf("Halt of node-b's service: %v, want unreachable, not halted", err)
	}
	if len(fake.runs) != 1 || len(fake.stopped) != 0 {
		t.Fatalf("engine saw runs %d stops %v for a remote service", len(fake.runs), fake.stopped)
	}

	unplaced := serviceplane.Service{Tenant: "acme", Name: "api"}
	if err := l.Halt(ctx, &unplaced); !errors.As(err, &unreachable) {
		t.Fatalf("Halt with no owner: %v, want refused", err)
	}
	nameless := &containerLauncher{engine: fake}
	if err := nameless.Launch(ctx, &serviceplane.Service{Tenant: "acme", Name: "api"}); !errors.As(err, &unreachable) {
		t.Fatalf("Launch with no node name: %v, want refused", err)
	}
	if len(fake.stopped) != 0 || len(fake.runs) != 1 {
		t.Fatalf("engine touched by a refused verb: runs %d stops %v", len(fake.runs), fake.stopped)
	}
}

func TestContainerLauncher_RecoverRunningCheck(t *testing.T) {
	ctx := context.Background()
	fake := &fakeServiceContainers{}
	l := testLauncher(t, fake)
	var _ serviceplane.RunningChecker = l
	svc := &serviceplane.Service{Tenant: "acme", Name: "web", Node: testServiceNode}
	svc.Manifest.Containers = []serviceplane.Container{{Name: "web"}}

	if running, err := l.Running(ctx, svc); err != nil || !running {
		t.Fatalf("Running of a live container = %v, %v", running, err)
	}
	if len(fake.inspected) != 1 || fake.inspected[0] != serviceInstanceName(svc) {
		t.Fatalf("inspected %v, want the service's container", fake.inspected)
	}
	fake.exited = true
	if running, err := l.Running(ctx, svc); err != nil || running {
		t.Fatalf("Running of an exited container = %v, %v, want false", running, err)
	}
	fake.exited, fake.missing = false, true
	if running, err := l.Running(ctx, svc); err != nil || running {
		t.Fatalf("Running of a removed container = %v, %v, want false", running, err)
	}
	fake.missing, fake.inspectErr = false, errors.New("engine down")
	if _, err := l.Running(ctx, svc); err == nil || errors.Is(err, serviceplane.ErrNodeUnreachable) {
		t.Fatalf("Running with the engine down = %v, want its error", err)
	}

	// Another node's service, or an unplaced one, is never reported
	// exited: the error matches the plane's unreachable sentinel.
	fake.inspectErr, fake.inspected = nil, nil
	for _, node := range []string{"node-b", ""} {
		remote := *svc
		remote.Node = node
		running, err := l.Running(ctx, &remote)
		var unreachable *ServiceNodeUnreachableError
		if !errors.As(err, &unreachable) || !errors.Is(err, serviceplane.ErrNodeUnreachable) || running {
			t.Fatalf("Running on node %q = %v, %v, want unreachable", node, running, err)
		}
	}
	if len(fake.inspected) != 0 {
		t.Fatalf("engine inspected %v for a service it does not own", fake.inspected)
	}
}

// A container that runs alone, on an engine without sandboxes, keeps the
// instance's name, the name it had before units: after an upgrade the
// launcher still finds, halts and replaces the container an earlier release
// launched, whatever the container is named in the manifest.
func TestContainerLauncher_StandaloneKeepsTheInstanceName(t *testing.T) {
	ctx := context.Background()
	fake := &fakeServiceContainers{}
	l := testLauncher(t, fake)
	svc := &serviceplane.Service{Tenant: "acme", Name: "api", Slot: "a", Node: testServiceNode}
	svc.Manifest.Containers = []serviceplane.Container{{Name: "web", Image: serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}}}
	svc.Manifest.Resources.MilliCPU = 250
	svc.Manifest.Policy = serviceplane.PolicyRefs{Sandbox: "default", Mount: "ro-root", Network: "egress-allow"}
	want := serviceInstanceName(svc)
	every := func(what string, got []string) {
		t.Helper()
		if len(got) == 0 {
			t.Fatalf("%s nothing, want %q", what, want)
		}
		for _, name := range got {
			if name != want {
				t.Fatalf("%s %v, want only the instance's name %q", what, got, want)
			}
		}
	}

	if err := l.Launch(ctx, svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(fake.runs) != 1 || fake.runs[0].Name != want {
		t.Fatalf("launched %d containers, first named %q; want one named %q", len(fake.runs), fake.runs[0].Name, want)
	}
	every("removed before the launch", fake.removed)

	if running, err := l.Running(ctx, svc); err != nil || !running {
		t.Fatalf("Running = %v, %v", running, err)
	}
	every("Running inspected", fake.inspected)

	fake.removed = nil
	if err := l.Halt(ctx, svc); err != nil {
		t.Fatalf("Halt: %v", err)
	}
	every("Halt stopped", fake.stopped)
	every("Halt removed", fake.removed)
	if len(fake.stopped) != 1 || len(fake.removed) != 1 {
		t.Fatalf("Halt stopped %v removed %v, want the instance once each", fake.stopped, fake.removed)
	}

	fake.removed = nil
	if err := l.Launch(ctx, svc); err != nil {
		t.Fatalf("relaunch: %v", err)
	}
	every("removed before the relaunch", fake.removed)
	if len(fake.runs) != 2 || fake.runs[1].Name != want {
		t.Fatalf("relaunch ran %d containers, want the second named %q", len(fake.runs), want)
	}
}

func TestContainerLauncher_WaitExitCode(t *testing.T) {
	ctx := context.Background()
	fake := &fakeServiceContainers{}
	l := testLauncher(t, fake)
	var _ serviceplane.ExitWaiter = l
	svc := &serviceplane.Service{Tenant: "acme", Name: "batch", Node: testServiceNode, Slot: "r-1-0"}

	if st, err := l.Wait(ctx, svc); err != nil || st.Exited {
		t.Fatalf("Wait of a running instance = %+v, %v, want not exited", st, err)
	}
	if len(fake.inspected) != 1 || fake.inspected[0] != serviceInstanceName(svc) {
		t.Fatalf("inspected %v, want the instance's container", fake.inspected)
	}
	fake.exited, fake.exitCode = true, 7
	if st, err := l.Wait(ctx, svc); err != nil || !st.Exited || st.Code != 7 {
		t.Fatalf("Wait of an exited instance = %+v, %v, want exited 7", st, err)
	}
	fake.exitCode = 0
	if st, err := l.Wait(ctx, svc); err != nil || !st.Exited || st.Code != 0 {
		t.Fatalf("Wait of an instance exited zero = %+v, %v, want exited 0", st, err)
	}
	fake.missing = true
	if _, err := l.Wait(ctx, svc); !errors.Is(err, serviceplane.ErrInstanceGone) || !errors.Is(err, orchestration.ErrContainerNotFound) {
		t.Fatalf("Wait of a gone container = %v, want ErrInstanceGone wrapping ErrContainerNotFound", err)
	}
	fake.missing, fake.exited, fake.inspectErr = false, false, errors.New("engine down")
	if _, err := l.Wait(ctx, svc); err == nil || errors.Is(err, serviceplane.ErrInstanceGone) {
		t.Fatalf("Wait with the engine down = %v, want its error, not gone", err)
	}
	fake.inspectErr = nil
	n := len(fake.inspected)
	remote := &serviceplane.Service{Tenant: "acme", Name: "batch", Node: "elsewhere", Slot: "r-1-0"}
	var unreachable *ServiceNodeUnreachableError
	if _, err := l.Wait(ctx, remote); !errors.As(err, &unreachable) {
		t.Fatalf("Wait of another node's instance = %v, want refused", err)
	}
	if len(fake.inspected) != n {
		t.Fatal("the engine was inspected for another node's instance")
	}
}

// rejectedImage starts the container and then reports the pinned-image check
// failing, as orchestration.ExecContainerRuntime.Run does after a detached
// start.
type rejectedImage struct{ fakeServiceContainers }

func (f *rejectedImage) Run(_ context.Context, spec *orchestration.ContainerSpec) (string, error) {
	f.runs = append(f.runs, spec)
	return "started-123", errors.New("image digest does not match the pin")
}

func TestContainerLauncher_RemovesContainerWhenImageVerificationFails(t *testing.T) {
	fake := &rejectedImage{}
	l := testLauncher(t, fake)
	svc := &serviceplane.Service{Tenant: "acme", Name: "web", Slot: "a"}
	svc.Manifest.Containers = []serviceplane.Container{{Name: "web", Image: serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}}}
	svc.Manifest.Resources.MemoryBytes = 64 << 20
	svc.Manifest.Resources.MilliCPU = 250
	svc.Manifest.Policy = serviceplane.PolicyRefs{Sandbox: "default", Mount: "rw-root", Network: "egress-allow"}

	err := l.Launch(context.Background(), svc)
	if err == nil {
		t.Fatal("Launch reported success for a rejected image")
	}
	if n := len(fake.removed); n == 0 || fake.removed[n-1] != "started-123" {
		t.Fatalf("Launch: %v; removed %v, want the started container started-123 last", err, fake.removed)
	}
}

// TestLifecycleServicesLauncher_HaltErrorPaths covers Halt on a service
// placed on another node, on a node with no name, on a container already
// gone and with no credential root.
func TestLifecycleServicesLauncher_HaltErrorPaths(t *testing.T) {
	cases := []struct {
		name    string
		node    string
		svcNode string
		missing bool
		noRoot  bool
		wantErr bool
	}{
		{name: "other node", node: testServiceNode, svcNode: "node-elsewhere", wantErr: true},
		{name: "no local node", node: "", svcNode: testServiceNode, wantErr: true},
		{name: "container already gone", node: testServiceNode, svcNode: testServiceNode, missing: true},
		{name: "no credential root", node: testServiceNode, svcNode: testServiceNode, noRoot: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine := &fakeServiceContainers{missing: tc.missing}
			l := testLauncher(t, engine)
			l.node = tc.node
			if tc.noRoot {
				l.credentialRoot = ""
			}
			err := l.Halt(context.Background(), oneContainerService(tc.svcNode))
			if (err != nil) != tc.wantErr {
				t.Fatalf("Halt: err = %v, want error %v", err, tc.wantErr)
			}
			if tc.wantErr {
				var unreachable *ServiceNodeUnreachableError
				if !errors.As(err, &unreachable) {
					t.Fatalf("Halt: err = %v, want ServiceNodeUnreachableError", err)
				}
				if len(engine.stopped) != 0 {
					t.Fatalf("Halt stopped %v on a node that does not own the service", engine.stopped)
				}
			}
		})
	}
}

// TestLifecycleServicesLauncher_RunningErrorPaths covers Running on a
// missing container, an exited one, an inspect failure and a service the
// node does not own.
func TestLifecycleServicesLauncher_RunningErrorPaths(t *testing.T) {
	inspectErr := errors.New("inspect failed")
	cases := []struct {
		name       string
		svcNode    string
		engine     *fakeServiceContainers
		want       bool
		wantErr    error
		wantRefuse bool
	}{
		{name: "running", svcNode: testServiceNode, engine: &fakeServiceContainers{}, want: true},
		{name: "missing container", svcNode: testServiceNode, engine: &fakeServiceContainers{missing: true}},
		{name: "exited", svcNode: testServiceNode, engine: &fakeServiceContainers{exited: true}},
		{name: "inspect failure", svcNode: testServiceNode, engine: &fakeServiceContainers{inspectErr: inspectErr}, wantErr: inspectErr},
		{name: "other node", svcNode: "node-elsewhere", engine: &fakeServiceContainers{}, wantRefuse: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := testLauncher(t, tc.engine)
			got, err := l.Running(context.Background(), oneContainerService(tc.svcNode))
			if tc.wantRefuse {
				var unreachable *ServiceNodeUnreachableError
				if !errors.As(err, &unreachable) {
					t.Fatalf("Running: err = %v, want ServiceNodeUnreachableError", err)
				}
				if len(tc.engine.inspected) != 0 {
					t.Fatalf("Running inspected %v on a node that does not own the service", tc.engine.inspected)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("Running: err = %v, want %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("Running = %v, want %v", got, tc.want)
			}
		})
	}
}

type failingStop struct{ fakeServiceContainers }

func (f *failingStop) Stop(context.Context, string) error { return errors.New("engine down") }
