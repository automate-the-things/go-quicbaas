package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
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

func useFakeServiceContainers(t *testing.T) *fakeServiceContainers {
	t.Helper()
	fake := &fakeServiceContainers{}
	prev := newServiceContainers
	newServiceContainers = func(interfaces.Logger) (serviceContainers, error) { return fake, nil }
	t.Cleanup(func() { newServiceContainers = prev })
	return fake
}

func writeManifestKey(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "manifest.pub")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConfiguredServicePlaneRuntime_DisabledIsNil(t *testing.T) {
	srv := grantsTestServer(t)
	rt, err := srv.configuredServicePlaneRuntime()
	if err != nil || rt != nil {
		t.Fatalf("disabled services: got %v, %v; want nil, nil", rt, err)
	}
}

func TestConfiguredServicePlaneRuntime_BadKeyFails(t *testing.T) {
	useFakeServiceContainers(t)
	bad := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(bad, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, keys := range map[string]map[string]string{
		"not PEM":    {"k1": bad},
		"no file":    {"k1": filepath.Join(t.TempDir(), "absent.pem")},
		"no keys":    {},
		"empty id":   {"": writeManifestKey(t)},
		"one of two": {"k1": writeManifestKey(t), "k2": bad},
	} {
		t.Run(name, func(t *testing.T) {
			srv := grantsTestServer(t)
			srv.config.Services.Enabled = true
			srv.config.Services.ManifestKeys = keys
			rt, err := srv.configuredServicePlaneRuntime()
			if !errors.Is(err, errServicesConfig) || rt != nil {
				t.Fatalf("got %v, %v; want a services config error", rt, err)
			}
		})
	}
}

func TestConfiguredServicePlaneRuntime_EnabledAnswersServices(t *testing.T) {
	useFakeServiceContainers(t)
	srv := grantsTestServer(t)
	srv.config.Services = config.ServicesConfig{
		Enabled:      true,
		ManifestKeys: map[string]string{"k1": writeManifestKey(t)},
		Domain:       "svc.example.test",
	}
	rt, err := srv.configuredServicePlaneRuntime()
	if err != nil || rt == nil {
		t.Fatalf("got %v, %v; want a runtime", rt, err)
	}
	keyring, ok := rt.Verifier.(serviceplane.Keyring)
	if !ok || len(keyring) != 1 || keyring["k1"] == nil {
		t.Fatalf("verifier = %#v, want a keyring holding k1", rt.Verifier)
	}
	if rt.Launcher == nil || rt.Appraiser != nil || rt.Domain != "svc.example.test" {
		t.Fatalf("runtime = %+v, want a launcher, no appraiser and the domain", rt)
	}
	resolve := srv.servicePlaneResolver(*rt)
	if _, err := resolve(context.Background()); !errors.Is(err, errServicePlaneStore) {
		t.Fatalf("resolve: %v, want the plane build to reach the store", err)
	}
	svc := service.NewServicesService(resolve)
	_, err = svc.List(tenantctx.WithTenant(context.Background(), "acme"))
	if err == nil || errors.Is(err, service.ErrServicePlaneNotConfigured) {
		t.Fatalf("List: %v, want an answer other than not configured", err)
	}
}

func TestContainerLauncher_MapsSpecAndToleratesNotFound(t *testing.T) {
	fake := &fakeServiceContainers{missing: true}
	l := testLauncher(t, fake)
	svc := &serviceplane.Service{Tenant: "acme", Name: "web", Slot: "b"}
	svc.Manifest.Image = serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}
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
	if spec.Name != serviceContainerName(svc) || spec.Image != "registry.example/web" || spec.ImageDigest != "sha256:abcd" {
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
	if name := serviceContainerName(svc); fake.stopped[0] != name || fake.removed[len(fake.removed)-1] != name {
		t.Fatalf("halt stopped %v removed %v", fake.stopped, fake.removed)
	}
	if got := serviceContainerName(&serviceplane.Service{Tenant: "acme", Name: "web"}); !strings.HasPrefix(got, "qbsvc-") || !strings.HasSuffix(got, "-live") {
		t.Fatalf("unslotted name = %q", got)
	}
}

// A denied-egress, read-only-root manifest reaches the runtime as a spec that
// carries both, with its CPU limit and a dropped capability set.
func TestContainerLauncher_AppliesSignedIsolation(t *testing.T) {
	fake := &fakeServiceContainers{missing: true}
	l := testLauncher(t, fake)
	svc := &serviceplane.Service{Tenant: "acme", Name: "web", Slot: "a"}
	svc.Manifest.Image = serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}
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
		svc.Manifest.Image = serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}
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

// TestServiceContainerName_HyphensDoNotCollide: tenant/name pairs that join
// to the same hyphenated text still name different containers.
func TestServiceContainerName_HyphensDoNotCollide(t *testing.T) {
	a := serviceContainerName(&serviceplane.Service{Tenant: "a-b", Name: "c", Slot: "a"})
	b := serviceContainerName(&serviceplane.Service{Tenant: "a", Name: "b-c", Slot: "a"})
	if a == b {
		t.Fatalf("a-b/c and a/b-c share the container name %q", a)
	}
	if again := serviceContainerName(&serviceplane.Service{Tenant: "a-b", Name: "c", Slot: "a"}); again != a {
		t.Fatalf("the same service named %q then %q", a, again)
	}
}

func TestContainerLauncher_HaltReportsOtherErrors(t *testing.T) {
	l := testLauncher(t, &failingStop{})
	if err := l.Halt(context.Background(), &serviceplane.Service{Tenant: "acme", Name: "web", Node: testServiceNode}); err == nil {
		t.Fatal("Halt hid a stop failure")
	}
}

const testServiceNode = "node-a"

// A launch records its node as the owner; later verbs go to that owner
// only, and a service another agent owns is refused, never run or halted
// on this node's engine.
func TestContainerLauncher_OwningAgent(t *testing.T) {
	ctx := context.Background()
	fake := &fakeServiceContainers{missing: true}
	l := testLauncher(t, fake)
	svc := &serviceplane.Service{Tenant: "acme", Name: "web"}
	svc.Manifest.Image = serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}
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

	if running, err := l.Running(ctx, svc); err != nil || !running {
		t.Fatalf("Running of a live container = %v, %v", running, err)
	}
	if len(fake.inspected) != 1 || fake.inspected[0] != serviceContainerName(svc) {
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
	svc.Manifest.Image = serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}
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

type failingStop struct{ fakeServiceContainers }

func (f *failingStop) Stop(context.Context, string) error { return errors.New("engine down") }
