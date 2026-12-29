package server

import (
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"reflect"
	"slices"
	"testing"

	"github.com/google/go-tpm/tpm2"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

var errExtendRefused = errors.New("the TPM refused the extend")

// hostRuntime makes a recording engine an orchestration.ContainerRuntime, as
// a host's runtime with sandboxes is. The launcher makes none of these calls.
type hostRuntime struct{ *sandboxEngine }

var errNotAServiceCall = errors.New("not a call the service launcher makes")

func (hostRuntime) RunInteractive(context.Context, *orchestration.ContainerSpec) (*orchestration.InteractiveProcess, error) {
	return nil, errNotAServiceCall
}

func (hostRuntime) Exec(context.Context, string, *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	return nil, errNotAServiceCall
}

func (hostRuntime) Logs(context.Context, string) (io.ReadCloser, error) {
	return nil, errNotAServiceCall
}

func (hostRuntime) IsAvailable() bool { return true }

// plainRuntime hides everything of a runtime but the
// orchestration.ContainerRuntime calls.
type plainRuntime struct{ orchestration.ContainerRuntime }

// exitRuntime is a runtime with exit codes and no sandboxes.
type exitRuntime struct {
	orchestration.ContainerRuntime
	serviceExits
}

// launchTPM is a HostTPM whose sha256 PCRs extend as a TPM's do and whose
// quotes a test attestation key signs. Each extend is recorded in the
// engine's events, so a test sees it in order with the container starts.
type launchTPM struct {
	engine *sandboxEngine
	pcrs   map[int][]byte
	ak     *attestationtest.AttestationKey
	// extends counts the extends asked for; the one numbered refuse, from
	// 1, fails.
	extends int
	refuse  int
}

func (f *launchTPM) value(pcr int) []byte {
	if v, ok := f.pcrs[pcr]; ok {
		return v
	}
	return make([]byte, sha256.Size)
}

func (f *launchTPM) Quote(pcrs []uint, nonce []byte) (xkmssdk.Quote, error) {
	values := make(map[uint32][]byte, len(pcrs))
	for _, i := range pcrs {
		values[uint32(i)] = slices.Clone(f.value(int(i)))
	}
	quote, err := attestationtest.SignQuote(f.ak, values, nonce)
	if err != nil {
		return xkmssdk.Quote{}, err
	}
	return xkmssdk.Quote{Quoted: quote.Attest, Signature: quote.Signature, Nonce: nonce}, nil
}

func (f *launchTPM) ReadPCRs(list []uint) ([]xkmssdk.PCRBank, error) {
	bank := xkmssdk.PCRBank{Algorithm: "sha256"}
	for _, i := range list {
		bank.PCRs = append(bank.PCRs, xkmssdk.PCR{ID: int32(i), Value: slices.Clone(f.value(int(i)))})
	}
	return []xkmssdk.PCRBank{bank}, nil
}

func (f *launchTPM) ExtendPCR(pcr int, _ string, data []byte) error {
	f.extends++
	if f.extends == f.refuse {
		f.engine.record("extend refused")
		return errExtendRefused
	}
	f.engine.record("extend")
	digest := sha256.Sum256(data)
	next := sha256.Sum256(append(slices.Clone(f.value(pcr)), digest[:]...))
	f.pcrs[pcr] = next[:]
	return nil
}

func (f *launchTPM) IAKCertificate() (*x509.Certificate, error) { return f.ak.Certificate, nil }

func (f *launchTPM) IAKAttributes() (*xkmssdk.KeyAttributes, error) {
	return &xkmssdk.KeyAttributes{TPMAttributes: &xkmssdk.TPMAttributes{HashAlg: tpm2.TPMAlgSHA256}}, nil
}

// launchVerifier admits every image and appraises every host as verified:
// the appraisal is pkg/service's concern. It records the tenant and the
// spec each launch was admitted for.
type launchVerifier struct {
	tenants []string
	specs   []*orchestration.ContainerSpec
}

func (*launchVerifier) ReferencePCRs(context.Context, string, crypto.Hash) ([]uint32, error) {
	return []uint32{7}, nil
}

func (*launchVerifier) AppraiseHost(context.Context, *orchestration.HostEvidence) (*orchestration.HostAppraisal, error) {
	return &orchestration.HostAppraisal{Verified: true}, nil
}

func (*launchVerifier) VerifyImageSignature(context.Context, *orchestration.ImageSignature) error {
	return nil
}

func (*launchVerifier) VerifyImageProvenance(context.Context, *orchestration.ContainerSpec) error {
	return nil
}

func (*launchVerifier) CheckRelease(context.Context, *orchestration.ContainerSpec) error { return nil }

func (v *launchVerifier) AllowUnsigned(ctx context.Context, spec *orchestration.ContainerSpec) (string, bool) {
	tenant, _ := tenantctx.Lookup(ctx)
	v.tenants = append(v.tenants, tenant)
	v.specs = append(v.specs, spec)
	return tenant + "/" + spec.TrustLabel, true
}

// measuredNode is a node with measured launch whose host runtime is engine:
// the launcher's engine as composedServicePlaneRuntime builds it, over the
// real TPMAttestingRuntime.
type measuredNode struct {
	launcher *containerLauncher
	engine   serviceContainers
	runtime  *orchestration.TPMAttestingRuntime
	tpm      *launchTPM
	verifier *launchVerifier
}

// newMeasuredNode builds the node over host, whose events are engine's.
func newMeasuredNode(t *testing.T, engine *sandboxEngine, host orchestration.ContainerRuntime) *measuredNode {
	t.Helper()
	akRoot, err := attestationtest.NewAuthority("AK CA")
	if err != nil {
		t.Fatal(err)
	}
	ak, err := attestationtest.IssueAttestationKey(akRoot, true)
	if err != nil {
		t.Fatal(err)
	}
	n := &measuredNode{tpm: &launchTPM{engine: engine, pcrs: map[int][]byte{}, ak: ak}, verifier: &launchVerifier{}}
	cfg := &service.MeasuredLaunchConfig{Runtime: host, ReferenceValues: "golden"}
	n.engine, err = newMeasuredContainers(cfg, noPlainEngine, func() *orchestration.TPMAttestingRuntime { return n.runtime })
	if err != nil {
		t.Fatalf("newMeasuredContainers: %v", err)
	}
	n.runtime, err = orchestration.NewTPMAttestingRuntime(cfg.Runtime, n.tpm, n.verifier, logger.NewAdapter(buildTestLogger(t)),
		orchestration.WithImageVerifier(n.verifier),
		orchestration.WithProvenanceVerifier(n.verifier),
		orchestration.WithClusterManifest(n.verifier),
		orchestration.WithUnsignedImagePolicy(n.verifier))
	if err != nil {
		t.Fatalf("NewTPMAttestingRuntime: %v", err)
	}
	n.launcher = testLauncher(t, n.engine)
	return n
}

// noPlainEngine is the plain engine of a node whose measured launch has a
// runtime of its own.
func noPlainEngine() (serviceContainers, error) {
	return nil, errors.New("the plain engine was asked for")
}

// launchedImages lists the pinned image of each launch entry of the log, in order.
func (n *measuredNode) launchedImages() []string {
	var out []string
	for _, e := range n.runtime.MeasurementLog().Entries() {
		if e.Kind == orchestration.MeasurementLogLaunch {
			out = append(out, e.Image+"@"+e.ImageDigest)
		}
	}
	return out
}

// pinnedDigest is a well-formed digest for the named container's image: a
// measured launch refuses any other.
func pinnedDigest(name string) string {
	sum := sha256.Sum256([]byte(name))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func pinnedImage(name string) string { return "registry.example/" + name + "@" + pinnedDigest(name) }

// pinned gives every container of svc a well-formed image digest.
func pinned(svc *serviceplane.Service) *serviceplane.Service {
	for i, c := range svc.Manifest.Containers {
		svc.Manifest.Containers[i].Image.Digest = pinnedDigest(c.Name)
	}
	return svc
}

// Each container of a unit, init included, is measured before it starts, by
// one extend of the launch register and one entry in the node's log, in
// start order, admitted under the service's tenant and label.
func TestContainerLauncher_EachContainerStartIsOneMeasuredLaunch(t *testing.T) {
	svc := pinned(fullUnit())
	engine := newSandboxEngine(svc)
	n := newMeasuredNode(t, engine, hostRuntime{engine})
	if err := n.launcher.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	want := []string{pinnedImage("migrate"), pinnedImage("seed"), pinnedImage("proxy"), pinnedImage("web")}
	if got := n.launchedImages(); !reflect.DeepEqual(got, want) {
		t.Fatalf("launch entries %v, want %v", got, want)
	}
	if n.tpm.extends != len(want) {
		t.Fatalf("%d extends, want %d", n.tpm.extends, len(want))
	}
	order := []string{"create-sandbox sandbox",
		"extend", "run migrate", "wait migrate", "remove migrate",
		"extend", "run seed", "wait seed", "remove seed",
		"extend", "run proxy", "extend", "run web"}
	if got := engine.events[engine.index(order[0]):]; !reflect.DeepEqual(got, order) {
		t.Fatalf("launch events %v, want %v", got, order)
	}
	for _, name := range []string{"migrate", "seed", "proxy", "web"} {
		if engine.joined[name] != "sb-1" {
			t.Fatalf("%s joined sandbox %q, want sb-1", name, engine.joined[name])
		}
	}
	if !reflect.DeepEqual(n.verifier.tenants, []string{"acme", "acme", "acme", "acme"}) {
		t.Fatalf("launches admitted for tenants %v, want acme's four", n.verifier.tenants)
	}
	for _, spec := range n.verifier.specs {
		if spec.TrustLevel != orchestration.TrustLevelMeasured || spec.TrustLabel != "web" || spec.ReferenceValues != "golden" {
			t.Fatalf("%s launched at %q, label %q, reference values %q", spec.Name, spec.TrustLevel, spec.TrustLabel, spec.ReferenceValues)
		}
	}
}

// A container whose measurement fails does not start, nothing after it
// starts either, and the launch unwinds what it had started.
func TestContainerLauncher_UnmeasuredContainerDoesNotStart(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refuse  int
		started []string
		unwound []string
	}{
		{"first init", 1, nil, nil},
		{"second init", 2, []string{"migrate"}, nil},
		{"sidecar", 3, []string{"migrate", "seed"}, nil},
		{"main", 4, []string{"migrate", "seed", "proxy"}, []string{"proxy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := pinned(fullUnit())
			engine := newSandboxEngine(svc)
			n := newMeasuredNode(t, engine, hostRuntime{engine})
			n.tpm.refuse = tc.refuse
			if err := n.launcher.Launch(context.Background(), svc); !errors.Is(err, errExtendRefused) {
				t.Fatalf("Launch: %v, want the refused extend", err)
			}
			if got := engine.started(); !reflect.DeepEqual(got, tc.started) {
				t.Fatalf("started %v, want %v", got, tc.started)
			}
			if got := n.launchedImages(); len(got) != len(tc.started) {
				t.Fatalf("launch entries %v, want one for each of %v", got, tc.started)
			}
			assertUnwound(t, engine, tc.unwound...)
			if svc.Endpoint != "" {
				t.Fatalf("endpoint %q recorded for a failed launch", svc.Endpoint)
			}
		})
	}
}

// On a runtime without sandboxes a unit of one container is one measured
// launch too. It has no volume: without a sandbox to hold them, no engine of
// the launcher takes a volume claim, measured or not.
func TestContainerLauncher_StandaloneContainerIsOneMeasuredLaunch(t *testing.T) {
	svc := pinned(standaloneUnit())
	svc.Manifest.Volumes = nil
	engine := newSandboxEngine(svc)
	n := newMeasuredNode(t, engine, exitRuntime{plainRuntime{hostRuntime{engine}}, engine})
	if _, ok := n.engine.(serviceSandboxes); ok {
		t.Fatal("a runtime without sandboxes gave an engine with them")
	}
	if err := n.launcher.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if got, want := n.launchedImages(), []string{pinnedImage("web")}; !reflect.DeepEqual(got, want) {
		t.Fatalf("launch entries %v, want %v", got, want)
	}
	if got, want := engine.events[len(engine.events)-2:], []string{"extend", "run-alone sandbox"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("last events %v, want %v", got, want)
	}
}

// A launch that cannot be measured or appraised is refused before the
// engine is touched.
func TestContainerLauncher_UnmeasurableServiceIsRefusedUntouched(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(n *measuredNode, svc *serviceplane.Service)
	}{
		{"no measuring runtime", func(n *measuredNode, _ *serviceplane.Service) { n.runtime = nil }},
		{"no reference values", func(n *measuredNode, _ *serviceplane.Service) {
			n.engine.(*measuredSandboxes).references = ""
		}},
		{"two sets of reference values", func(_ *measuredNode, svc *serviceplane.Service) {
			svc.Release = &serviceplane.Release{ReferenceValues: []string{"r1", "r2"}}
		}},
		{"an empty reference value", func(_ *measuredNode, svc *serviceplane.Service) {
			svc.Release = &serviceplane.Release{ReferenceValues: []string{""}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := pinned(fullUnit())
			engine := newSandboxEngine(svc)
			n := newMeasuredNode(t, engine, hostRuntime{engine})
			tc.edit(n, svc)
			if err := n.launcher.Launch(context.Background(), svc); !errors.Is(err, errServiceUnenforceable) {
				t.Fatalf("Launch: %v, want errServiceUnenforceable", err)
			}
			if len(engine.events) != 0 {
				t.Fatalf("the refused launch touched the engine: %v", engine.events)
			}
		})
	}
}

// The release's reference values go before the node's.
func TestContainerLauncher_ReleaseNamesTheReferenceValues(t *testing.T) {
	svc := pinned(fullUnit())
	svc.Release = &serviceplane.Release{ReferenceValues: []string{"release-1"}}
	engine := newSandboxEngine(svc)
	n := newMeasuredNode(t, engine, hostRuntime{engine})
	if err := n.launcher.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(n.verifier.specs) != 4 {
		t.Fatalf("%d launches admitted, want 4", len(n.verifier.specs))
	}
	for _, spec := range n.verifier.specs {
		if spec.ReferenceValues != "release-1" {
			t.Fatalf("%s appraised against %q, want the release's", spec.Name, spec.ReferenceValues)
		}
	}
}

// Without the measuring runtime every container call is refused: none falls
// back to a runtime that does not measure.
func TestMeasuredContainers_NoRuntimeRefusesEveryCall(t *testing.T) {
	svc := pinned(fullUnit())
	engine := newSandboxEngine(svc)
	n := newMeasuredNode(t, engine, hostRuntime{engine})
	n.runtime = nil
	ctx := context.Background()
	e := n.engine.(*measuredSandboxes)
	calls := map[string]func() error{
		"Pull": func() error { return e.Pull(ctx, "image") },
		"Run":  func() error { _, err := e.Run(ctx, &orchestration.ContainerSpec{}); return err },
		"RunInSandbox": func() error {
			_, err := e.RunInSandbox(ctx, "sb-1", &orchestration.ContainerSpec{})
			return err
		},
		"Stop":      func() error { return e.Stop(ctx, "web") },
		"Remove":    func() error { return e.Remove(ctx, "web") },
		"IsRunning": func() error { _, err := e.IsRunning(ctx, "web"); return err },
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, errServiceUnenforceable) {
			t.Errorf("%s: %v, want errServiceUnenforceable", name, err)
		}
	}
	if len(engine.events) != 0 {
		t.Fatalf("refused calls touched the engine: %v", engine.events)
	}
}

// goneRuntime answers that the containers in gone do not exist.
type goneRuntime struct {
	hostRuntime
	gone map[string]bool
	err  error
}

func (r goneRuntime) Remove(ctx context.Context, id string) error {
	if err := r.hostRuntime.Remove(ctx, id); err != nil {
		return err
	}
	if r.gone[id] {
		return &container.ContainerNotFoundError{ContainerID: id}
	}
	return r.err
}

// A halted instance's container is removed by the ID it was measured under,
// so the measuring runtime forgets that launch; its name is removed only
// when that ID was gone.
func TestMeasuredContainers_RemoveByNameUsesTheMeasuredID(t *testing.T) {
	errStuck := errors.New("the container cannot be removed")
	for _, tc := range []struct {
		name    string
		gone    map[string]bool
		err     error
		removed []string
		held    bool
	}{
		{"running", nil, nil, []string{"remove id-1"}, false},
		{"ID gone", map[string]bool{"id-1": true}, nil, []string{"remove id-1", "remove job"}, false},
		{"removal fails", nil, errStuck, []string{"remove id-1"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := pinned(fullUnit())
			engine := newSandboxEngine(svc)
			engine.run["job"] = engineAnswer{id: "id-1"}
			n := newMeasuredNode(t, engine, goneRuntime{hostRuntime{engine}, tc.gone, tc.err})
			ctx := tenantctx.WithTenant(context.Background(), "acme")
			spec := &orchestration.ContainerSpec{Name: "job", Image: pinnedImage("job"), Network: "none",
				TrustLevel: orchestration.TrustLevelMeasured, TrustLabel: "web", ReferenceValues: "golden"}
			e := n.engine.(*measuredSandboxes)
			if id, err := e.RunInSandbox(ctx, "sb-1", spec); err != nil || id != "id-1" {
				t.Fatalf("RunInSandbox: %q, %v", id, err)
			}
			engine.events = nil
			if err := e.Remove(ctx, "job"); !errors.Is(err, tc.err) {
				t.Fatalf("Remove: %v, want %v", err, tc.err)
			}
			if !reflect.DeepEqual(engine.events, tc.removed) {
				t.Fatalf("removals %v, want %v", engine.events, tc.removed)
			}
			if _, held := e.ids["job"]; held != tc.held {
				t.Fatalf("name still mapped = %v, want %v", held, tc.held)
			}
		})
	}
}

// The engine takes its exit codes and sandboxes from the host's runtime, and
// is refused when that runtime cannot answer exit codes.
func TestNewMeasuredContainers(t *testing.T) {
	engine := newSandboxEngine(fullUnit())
	host := hostRuntime{engine}
	none := func() *orchestration.TPMAttestingRuntime { return nil }

	t.Run("no exit codes", func(t *testing.T) {
		cfg := &service.MeasuredLaunchConfig{Runtime: plainRuntime{host}}
		if got, err := newMeasuredContainers(cfg, noPlainEngine, none); err == nil {
			t.Fatalf("got %#v, want an error", got)
		}
	})
	t.Run("detected runtime", func(t *testing.T) {
		plain := &fakeServiceContainers{exited: true, exitCode: 3}
		cfg := &service.MeasuredLaunchConfig{}
		got, err := newMeasuredContainers(cfg, func() (serviceContainers, error) { return plain, nil }, none)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := got.(serviceSandboxes); ok || cfg.Runtime != nil {
			t.Fatalf("got %#v over runtime %#v, want no sandboxes and the service to detect the runtime", got, cfg.Runtime)
		}
		if code, exited, err := got.ExitCode(context.Background(), "web"); code != 3 || !exited || err != nil {
			t.Fatalf("ExitCode = %d, %v, %v; want the plain engine's", code, exited, err)
		}
	})
	t.Run("no engine", func(t *testing.T) {
		errNoEngine := errors.New("no docker or podman")
		_, err := newMeasuredContainers(&service.MeasuredLaunchConfig{}, func() (serviceContainers, error) { return nil, errNoEngine }, none)
		if !errors.Is(err, errNoEngine) {
			t.Fatalf("got %v, want the engine's error", err)
		}
	})
	t.Run("started again", func(t *testing.T) {
		cfg := &service.MeasuredLaunchConfig{Runtime: host}
		var joiner orchestration.ContainerRuntime
		for range 2 {
			got, err := newMeasuredContainers(cfg, noPlainEngine, none)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := got.(serviceSandboxes); !ok {
				t.Fatalf("got %#v, want an engine with sandboxes", got)
			}
			if joiner != nil && cfg.Runtime != joiner {
				t.Fatal("a second start wrapped the runtime again")
			}
			joiner = cfg.Runtime
		}
		if base, ok := orchestration.RuntimeAs[hostRuntime](cfg.Runtime); !ok || base != host {
			t.Fatal("the host's runtime is not reachable through the joiner")
		}
	})
	t.Run("run outside a sandbox", func(t *testing.T) {
		engine.events = nil
		j := &sandboxJoiner{ContainerRuntime: host, sandboxes: host}
		if _, err := j.Run(context.Background(), &orchestration.ContainerSpec{Name: "job"}); err != nil {
			t.Fatal(err)
		}
		if want := []string{"run-alone job"}; !reflect.DeepEqual(engine.events, want) {
			t.Fatalf("events %v, want %v", engine.events, want)
		}
	})
}

// measuringService is a service that built a measuring runtime.
type measuringService struct {
	service.QuicBaaS
	runtime *orchestration.TPMAttestingRuntime
}

func (s *measuringService) MeasuredLaunchRuntime() *orchestration.TPMAttestingRuntime {
	return s.runtime
}

// With WithMeasuredLaunch the composed plane's launcher starts containers
// through the runtime of the service built after it, and refuses until that
// service exists.
func TestComposedServicePlaneRuntime_MeasuredLaunchUsesTheServiceRuntime(t *testing.T) {
	svc := pinned(fullUnit())
	engine := newSandboxEngine(svc)
	n := newMeasuredNode(t, engine, hostRuntime{engine})
	srv := grantsTestServer(t)
	srv.opts.measuredLaunch = &service.MeasuredLaunchConfig{Runtime: hostRuntime{engine}, ReferenceValues: "golden"}
	srv.opts.servicePlane = &service.ServicePlaneRuntime{Verifier: serviceplane.Keyring{"k1": manifestPublicKey(t)}}
	rt, err := srv.composedServicePlaneRuntime()
	if err != nil {
		t.Fatal(err)
	}
	launcher, ok := rt.Launcher.(*containerLauncher)
	if !ok {
		t.Fatalf("launcher = %#v, want the node's container launcher", rt.Launcher)
	}
	e, ok := launcher.engine.(*measuredSandboxes)
	if !ok {
		t.Fatalf("engine = %#v, want the measuring engine", launcher.engine)
	}
	if _, ok := srv.opts.measuredLaunch.Runtime.(*sandboxJoiner); !ok {
		t.Fatalf("the service would build its runtime over %#v, want the joiner", srv.opts.measuredLaunch.Runtime)
	}
	if err := e.Pull(context.Background(), "image"); !errors.Is(err, errServiceUnenforceable) {
		t.Fatalf("Pull before the service exists: %v, want errServiceUnenforceable", err)
	}
	srv.quicBaaSService = &measuringService{runtime: n.runtime}
	if got, err := e.measuring(); err != nil || got != n.runtime {
		t.Fatalf("measuring runtime = %p, %v; want the service's own", got, err)
	}
}

// A host runtime that cannot serve measured services fails the composition.
func TestComposedServicePlaneRuntime_MeasuredLaunchNeedsExitCodes(t *testing.T) {
	srv := grantsTestServer(t)
	srv.opts.measuredLaunch = &service.MeasuredLaunchConfig{Runtime: plainRuntime{hostRuntime{newSandboxEngine(fullUnit())}}}
	srv.opts.servicePlane = &service.ServicePlaneRuntime{Verifier: serviceplane.Keyring{"k1": manifestPublicKey(t)}}
	if _, err := srv.composedServicePlaneRuntime(); !errors.Is(err, errServicesConfig) {
		t.Fatalf("got %v, want errServicesConfig", err)
	}
}
