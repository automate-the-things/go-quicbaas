package server

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
)

// probeTick is long enough for a probe of period 1s to run and its report to
// land, whatever the phase of the two.
const probeTick = 2500 * time.Millisecond

func execProbe(failures int, command string) *serviceplane.Probe {
	period := 1
	return &serviceplane.Probe{
		Exec:          &serviceplane.ExecProbe{Command: []string{command}},
		PeriodSeconds: &period, FailureThreshold: &failures,
	}
}

// probeRig is a plane over the node's launcher, whose engine has sandboxes,
// with the service acme/web: a main container web with a readiness probe and
// a sidecar proxy with a startup probe.
type probeRig struct {
	t      *testing.T
	rt     *serviceplanetest.Runtime
	engine *sandboxEngine
	l      *containerLauncher
	plane  *serviceplane.Plane
	ctx    context.Context
}

func newProbeRig(t *testing.T) *probeRig {
	t.Helper()
	r := &probeRig{t: t, rt: serviceplanetest.NewRuntime(t), ctx: servicesAPICtx()}
	r.engine = newSandboxEngine(&serviceplane.Service{Tenant: "acme", Name: "web"})
	r.l = testLauncher(t, r.engine)
	r.l.probes = &serviceProbes{node: r.l.node, engineFor: r.l.engineFor}
	r.plane = r.rt.PlaneOn(t, r.l)
	r.l.probes.attach(r.plane)
	t.Cleanup(r.l.probes.close)
	return r
}

func (r *probeRig) manifest() *serviceplane.Manifest {
	m := serviceplanetest.Manifest("acme", "web")
	m.Containers[0].ReadinessProbe = execProbe(1, "/bin/ready")
	proxy := m.Containers[0]
	proxy.Name, proxy.Role = "proxy", serviceplane.RoleSidecar
	proxy.ReadinessProbe, proxy.StartupProbe = nil, execProbe(1000, "/bin/started")
	m.Containers = append(m.Containers, proxy)
	return m
}

func (r *probeRig) deploy(m *serviceplane.Manifest) *serviceplane.Service {
	r.t.Helper()
	sm, err := serviceplane.Sign(m, serviceplanetest.KeyID, r.rt.Key)
	if err != nil {
		r.t.Fatal(err)
	}
	svc, err := r.plane.Deploy(r.ctx, "acme", sm)
	if err != nil {
		r.t.Fatalf("deploy: %v", err)
	}
	return svc
}

// wait lets the probes run and their reports land.
func (r *probeRig) wait() {
	time.Sleep(probeTick)
	synctest.Wait()
}

// want checks whether acme/web holds its name, and why it does not.
func (r *probeRig) want(when string, named bool, reason string) {
	r.t.Helper()
	svc, err := r.plane.Get(r.ctx, "acme", "web")
	if err != nil {
		r.t.Fatal(err)
	}
	if svc.State != serviceplane.StateRunning {
		r.t.Fatalf("%s: state = %s, want running", when, svc.State)
	}
	if got := svc.Grants[serviceplane.GrantName] != ""; got != named {
		r.t.Fatalf("%s: holds its name = %t, want %t (unready %q)", when, got, named, svc.Unready)
	}
	if named != (svc.Unready == "") || !strings.Contains(svc.Unready, reason) {
		r.t.Fatalf("%s: unready = %q, want it to say %q", when, svc.Unready, reason)
	}
}

// TestContainerLauncher_ProbesRunPerContainer: each container's own probes
// run in it, and the service holds its name only while every one of them says
// ready.
func TestContainerLauncher_ProbesRunPerContainer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newProbeRig(t)
		r.engine.execAnswers("web", 1, nil)
		r.engine.execAnswers("proxy", 1, nil)
		r.deploy(r.manifest())
		r.wait()
		r.want("both fail", false, `container "web": `)
		ran := r.engine.executed()
		if !slices.Contains(ran, "web: /bin/ready") || !slices.Contains(ran, "proxy: /bin/started") {
			t.Fatalf("commands run = %v, want each container's own", ran)
		}
		if slices.Contains(ran, "web: /bin/started") || slices.Contains(ran, "proxy: /bin/ready") {
			t.Fatalf("commands run = %v, want none in the other container", ran)
		}

		r.engine.execAnswers("web", 0, nil)
		r.wait()
		r.want("the sidecar has not started", false, `container "proxy": not ready yet`)

		r.engine.execAnswers("proxy", 0, nil)
		r.wait()
		r.want("both succeed", true, "")

		r.engine.execAnswers("web", 3, nil)
		r.wait()
		r.want("web fails", false, `container "web": `)
		svc, err := r.plane.Get(r.ctx, "acme", "web")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(svc.Unready, "output of the command") {
			t.Fatalf("unready = %q carries the command's output", svc.Unready)
		}

		r.engine.execAnswers("web", 0, errors.New("the engine is gone"))
		r.wait()
		r.want("the command cannot run", false, `container "web": `)

		r.engine.execAnswers("web", 0, nil)
		r.wait()
		r.want("web recovers", true, "")

		// A halted instance is probed no more.
		if _, err := r.plane.Stop(r.ctx, "acme", "web"); err != nil {
			t.Fatal(err)
		}
		r.engine.executed()
		r.wait()
		if ran := r.engine.executed(); len(ran) != 0 {
			t.Fatalf("commands run after the halt = %v, want none", ran)
		}

		// A new launch waits for its own first ready.
		r.engine.execAnswers("web", 1, nil)
		if _, err := r.plane.Start(r.ctx, "acme", "web"); err != nil {
			t.Fatal(err)
		}
		r.wait()
		r.want("started again", false, `container "web": `)
		r.engine.execAnswers("web", 0, nil)
		r.wait()
		r.want("started again and ready", true, "")
	})
}

// TestContainerLauncher_AFailedStartupProbeStaysUnready: a container whose
// startup probe failed gates the name with the probe's reason.
func TestContainerLauncher_AFailedStartupProbeStaysUnready(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newProbeRig(t)
		m := r.manifest()
		m.Containers[1].StartupProbe = execProbe(2, "/bin/started")
		r.engine.execAnswers("proxy", 1, nil)
		r.deploy(m)
		r.wait()
		r.want("the startup probe failed", false, `container "proxy": startup probe`)
	})
}

// TestContainerLauncher_MonitorsResumeAtStart: a server that starts again
// probes the instances that run, over the record as it stands, and a recovery
// pass ends the probes of an instance that no longer runs.
func TestContainerLauncher_MonitorsResumeAtStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newProbeRig(t)
		r.deploy(r.manifest())
		r.wait()
		r.want("ready", true, "")

		r.l.probes.close()
		r.engine.executed()
		r.wait()
		if ran := r.engine.executed(); len(ran) != 0 {
			t.Fatalf("commands run after the shutdown = %v, want none", ran)
		}
		r.want("the server is down", true, "")

		srv := grantsTestServer(t)
		srv.serviceProbes = &serviceProbes{node: r.l.node, engineFor: r.l.engineFor}
		srv.serviceProbes.attach(r.plane)
		t.Cleanup(srv.serviceProbes.close)
		resolve := func(context.Context) (*serviceplane.Plane, error) { return r.plane, nil }
		// The resume alone, before any probe has run, does not cost the name.
		srv.recoverServicePlane(r.ctx, resolve)
		r.want("resumed", true, "")
		r.wait()
		r.want("resumed and probed", true, "")
		if ran := r.engine.executed(); !slices.Contains(ran, "web: /bin/ready") || !slices.Contains(ran, "proxy: /bin/started") {
			t.Fatalf("commands run after the resume = %v, want both containers' probes", ran)
		}

		// A second pass leaves the probes that run alone.
		held := srv.serviceProbes.held()
		srv.recoverServicePlane(r.ctx, resolve)
		if again := srv.serviceProbes.held(); len(held) != 1 || !reflect.DeepEqual(again, held) {
			t.Fatalf("a second pass holds %d probes, want the %d of the first", len(again), len(held))
		}

		r.engine.execAnswers("web", 1, nil)
		r.wait()
		r.want("web fails after the resume", false, `container "web": `)

		if _, err := r.plane.Stop(r.ctx, "acme", "web"); err != nil {
			t.Fatal(err)
		}
		srv.recoverServicePlane(r.ctx, resolve)
		if left := srv.serviceProbes.held(); len(left) != 0 {
			t.Fatalf("probes held of a stopped service = %d, want none", len(left))
		}
	})
}

// TestContainerLauncher_AResumedMonitorCorrectsTheRecord: an instance that
// stopped being ready while the server was down loses its name.
func TestContainerLauncher_AResumedMonitorCorrectsTheRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newProbeRig(t)
		r.deploy(r.manifest())
		r.wait()
		r.want("ready", true, "")
		r.l.probes.close()
		r.engine.execAnswers("web", 1, nil)

		probes := &serviceProbes{node: r.l.node, engineFor: r.l.engineFor}
		probes.attach(r.plane)
		t.Cleanup(probes.close)
		if err := probes.resume(r.ctx); err != nil {
			t.Fatal(err)
		}
		r.wait()
		r.want("web failed meanwhile", false, `container "web": `)
	})
}

// TestContainerLauncher_ProbesRunOnTheUnitsProvider: a confidential-vm unit is
// probed through the sandbox provider that runs it, from its launch and when
// the probes are resumed, and never on the node's engine. Without its provider
// the resume says so and probes nothing.
func TestContainerLauncher_ProbesRunOnTheUnitsProvider(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newProbeRig(t)
		provider := &unitProvider{
			sandboxEngine: newSandboxEngine(&serviceplane.Service{Tenant: "acme", Name: "web"}),
			class:         testPlatform,
		}
		r.l.providers = providerRegistry(t, provider)
		r.l.platformClass = func() (string, error) { return testPlatform, nil }
		probedThere := func(when string) {
			t.Helper()
			if ran := provider.executed(); !slices.Contains(ran, "web: /bin/ready") || !slices.Contains(ran, "proxy: /bin/started") {
				t.Fatalf("%s: commands run on the provider = %v, want both containers' probes", when, ran)
			}
			if ran := r.engine.executed(); len(ran) != 0 {
				t.Fatalf("%s: commands run on the node's engine = %v, want none", when, ran)
			}
		}
		m := r.manifest()
		m.IsolationClass = serviceplane.IsolationConfidentialVM
		provider.execAnswers("web", 1, nil)
		r.deploy(m)
		r.wait()
		r.want("the provider's container fails", false, `container "web": `)
		provider.execAnswers("web", 0, nil)
		r.wait()
		r.want("the provider's container is ready", true, "")
		probedThere("launched")

		r.l.probes.close()
		provider.executed()
		resumed := &serviceProbes{node: r.l.node, engineFor: r.l.engineFor}
		resumed.attach(r.plane)
		t.Cleanup(resumed.close)

		r.l.providers = nil
		if err := resumed.resume(r.ctx); !errors.Is(err, serviceplane.ErrSandboxProvider) || !strings.Contains(err.Error(), "acme/web") {
			t.Fatalf("resume without the provider = %v, want ErrSandboxProvider naming acme/web", err)
		}
		r.wait()
		if held, ran := len(resumed.held()), append(provider.executed(), r.engine.executed()...); held != 0 || len(ran) != 0 {
			t.Fatalf("without the provider %d probes are held and ran %v, want none", held, ran)
		}

		r.l.providers = providerRegistry(t, provider)
		if err := resumed.resume(r.ctx); err != nil {
			t.Fatal(err)
		}
		r.wait()
		r.want("resumed", true, "")
		probedThere("resumed")
	})
}

// TestContainerLauncher_AFailedLaunchLeavesNoProbes: a launch the engine
// fails ends the replaced instance's probes and starts none.
func TestContainerLauncher_AFailedLaunchLeavesNoProbes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newProbeRig(t)
		r.deploy(r.manifest())
		if n := len(r.l.probes.held()); n != 1 {
			t.Fatalf("probes held = %d, want 1", n)
		}
		r.engine.pullErr = errors.New("no such image")
		if _, err := r.plane.Restart(r.ctx, "acme", "web"); err == nil {
			t.Fatal("Restart = nil, want the pull's error")
		}
		if n := len(r.l.probes.held()); n != 0 {
			t.Fatalf("probes held after a failed launch = %d, want 0", n)
		}
	})
}

// TestContainerLauncher_PublishedPorts: a probed instance records where each
// tcp port is reached; an instance without probes records none.
func TestContainerLauncher_PublishedPorts(t *testing.T) {
	launch := func(t *testing.T, change func(*serviceplane.Service)) *serviceplane.Service {
		t.Helper()
		l := testLauncher(t, &fakeServiceContainers{missing: true})
		l.probes = &serviceProbes{node: l.node, engineFor: l.engineFor}
		l.probes.attach(&readyLedger{})
		t.Cleanup(l.probes.close)
		next := 40000
		l.freePort = func(string, int) (int, error) { next++; return next, nil }
		svc := &serviceplane.Service{Tenant: "acme", Name: "web", Manifest: *serviceplanetest.Manifest("acme", "web")}
		svc.Manifest.Ports = []serviceplane.Port{
			{Name: "http", Port: 8080, Protocol: "tcp"},
			{Name: "dns", Port: 53, Protocol: "udp"},
			{Name: "admin", Port: 9090, Protocol: "tcp"},
		}
		svc.Manifest.Containers[0].ReadinessProbe = &serviceplane.Probe{TCPSocket: &serviceplane.TCPSocketProbe{Port: "admin"}}
		change(svc)
		if err := l.Launch(context.Background(), svc); err != nil {
			t.Fatalf("Launch: %v", err)
		}
		return svc
	}
	at := func(port int) string { return testServiceNode + ":" + strconv.Itoa(port) }

	svc := launch(t, func(*serviceplane.Service) {})
	if want := map[string]string{"http": at(40001), "admin": at(40003)}; !reflect.DeepEqual(svc.Published, want) {
		t.Errorf("published = %v, want %v", svc.Published, want)
	}
	svc = launch(t, func(s *serviceplane.Service) {
		s.Manifest.Class, s.Manifest.Policy.Network = serviceplane.ClassBroker, serviceNetworkEgress
	})
	if want := map[string]string{"http": at(8080), "admin": at(9090)}; !reflect.DeepEqual(svc.Published, want) {
		t.Errorf("a broker's published = %v, want %v", svc.Published, want)
	}
	svc = launch(t, func(s *serviceplane.Service) {
		s.Manifest.Containers[0].ReadinessProbe = nil
		s.Published = map[string]string{"http": "stale:1"}
	})
	if svc.Published != nil {
		t.Errorf("published without probes = %v, want none", svc.Published)
	}
}

// readyLedger is a readinessPlane that records the reports it takes. errs
// answers the first calls, in order.
type readyLedger struct {
	mu        sync.Mutex
	errs      []error
	calls     int
	took      []string
	instances []*serviceplane.Service
	listErr   error
}

func (p *readyLedger) SetReady(ctx context.Context, tenant, name string, ready bool, reason string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if len(p.errs) > 0 {
		err := p.errs[0]
		p.errs = p.errs[1:]
		if err != nil {
			return err
		}
	}
	p.took = append(p.took, tenant+"/"+name+"/"+serviceplane.SlotOf(ctx)+" "+strconv.FormatBool(ready)+" "+reason)
	return nil
}

func (p *readyLedger) Instances(context.Context) ([]*serviceplane.Service, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.instances, p.listErr
}

func (p *readyLedger) reports() (int, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, slices.Clone(p.took)
}

// probed is a running instance of acme/name in slot b with a readiness probe.
func probed(name string) *serviceplane.Service {
	svc := &serviceplane.Service{
		Tenant: "acme", Name: name, Slot: "b", Node: testServiceNode, Generation: "g1",
		State: serviceplane.StateRunning, Manifest: *serviceplanetest.Manifest("acme", name),
	}
	svc.Manifest.Containers[0].ReadinessProbe = execProbe(1, "/bin/ready")
	return svc
}

func ledgerProbes(t *testing.T, plane *readyLedger, engine serviceContainers) *serviceProbes {
	t.Helper()
	p := &serviceProbes{node: testServiceNode, engineFor: func(*serviceplane.Manifest) (serviceContainers, error) { return engine, nil }}
	p.attach(plane)
	t.Cleanup(p.close)
	return p
}

// TestServiceProbes_ReportsUntilThePlaneTakesIt: a report the plane refuses
// for now is made again; one it refuses for good ends the probes.
func TestServiceProbes_ReportsUntilThePlaneTakesIt(t *testing.T) {
	for name, tc := range map[string]struct {
		errs []error
		took []string
		live bool
	}{
		"taken":              {nil, []string{"acme/web/b true "}, true},
		"a verb in flight":   {[]error{serviceplane.ErrTransition, serviceplane.ErrConflict}, []string{"acme/web/b true "}, true},
		"the registry fails": {[]error{serviceplane.ErrGrant, errors.New("store")}, []string{"acme/web/b true "}, true},
		"deployed again":     {[]error{serviceplane.ErrFenced}, nil, false},
		"undeployed":         {[]error{serviceplane.ErrNotFound}, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				plane := &readyLedger{errs: tc.errs}
				p := ledgerProbes(t, plane, &fakeServiceContainers{})
				p.log = logger.NewAdapter(grantsTestServer(t).logger)
				in, err := p.prepare(probed("web"), nil)
				if err != nil {
					t.Fatal(err)
				}
				p.start(in)
				time.Sleep(10 * time.Second)
				synctest.Wait()
				calls, took := plane.reports()
				if !slices.Equal(took, tc.took) || calls != len(tc.errs)+len(tc.took) {
					t.Errorf("%d calls, took %q; want %d calls, %q", calls, took, len(tc.errs)+len(tc.took), tc.took)
				}
				if got := p.live(in.id); got != tc.live {
					t.Errorf("live = %t, want %t", got, tc.live)
				}
			})
		})
	}
}

// TestServiceProbes_StopEndsAReportInProgress: a halt does not wait for the
// plane to take a report.
func TestServiceProbes_StopEndsAReportInProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		plane := &readyLedger{errs: slices.Repeat([]error{serviceplane.ErrTransition}, 1000)}
		p := ledgerProbes(t, plane, &fakeServiceContainers{})
		in, err := p.prepare(probed("web"), nil)
		if err != nil {
			t.Fatal(err)
		}
		p.start(in)
		time.Sleep(3 * time.Second)
		p.stop(in.id)
		calls, _ := plane.reports()
		if calls == 0 || p.live(in.id) || in.live() {
			t.Fatalf("calls = %d, live = %t; want a report tried and the probes ended", calls, in.live())
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if after, _ := plane.reports(); after != calls {
			t.Fatalf("reports after the stop = %d, want none", after-calls)
		}
	})
}

// TestServiceProbes_Resume: only the settled, probed instances of this node
// are resumed, and one that cannot be does not keep the others from it.
func TestServiceProbes_Resume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		elsewhere := probed("elsewhere")
		elsewhere.Node = "node-2"
		busy := probed("busy")
		busy.State = serviceplane.StateTransitioning
		plain := probed("plain")
		plain.Manifest.Containers[0].ReadinessProbe = nil
		unreachable := probed("unreachable")
		unreachable.Manifest.Containers[0].ReadinessProbe = &serviceplane.Probe{TCPSocket: &serviceplane.TCPSocketProbe{Port: "http"}}
		web := probed("web")
		web.Unready = "not ready"
		plane := &readyLedger{instances: []*serviceplane.Service{elsewhere, busy, plain, unreachable, web}}
		p := ledgerProbes(t, plane, &fakeServiceContainers{})

		// The probes of an instance a verb works on are the verb's.
		in, err := p.prepare(busy, nil)
		if err != nil {
			t.Fatal(err)
		}
		in.id = "a-slot-the-verb-has-yet-to-record"
		p.start(in)

		err = p.resume(context.Background())
		if !errors.Is(err, errServiceProbes) || !strings.Contains(err.Error(), "acme/unreachable") {
			t.Errorf("resume = %v, want errServiceProbes naming acme/unreachable", err)
		}
		var ids []string
		for _, in := range p.held() {
			ids = append(ids, in.id)
		}
		slices.Sort(ids)
		if want := []string{in.id, serviceInstanceName(web)}; !slices.Equal(ids, want) {
			t.Errorf("probes held = %v, want %v", ids, want)
		}

		plane.mu.Lock()
		plane.listErr = errors.New("no store")
		plane.mu.Unlock()
		if err := p.resume(context.Background()); !errors.Is(err, plane.listErr) {
			t.Errorf("resume = %v, want the listing's error", err)
		}
		if n := len(p.held()); n != 2 {
			t.Errorf("probes held after a failed listing = %d, want 2", n)
		}
	})
}

// TestServiceProbes_ResumeReplacesEndedProbes: the probes of an instance that
// ended, as when its service was deployed again, are resumed anew.
func TestServiceProbes_ResumeReplacesEndedProbes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		web := probed("web")
		plane := &readyLedger{errs: []error{serviceplane.ErrFenced}, instances: []*serviceplane.Service{web}}
		p := ledgerProbes(t, plane, &fakeServiceContainers{})
		in, err := p.prepare(web, nil)
		if err != nil {
			t.Fatal(err)
		}
		p.start(in)
		time.Sleep(probeTick)
		synctest.Wait()
		if in.live() {
			t.Fatal("the fenced probes still run")
		}
		if err := p.resume(context.Background()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(probeTick)
		synctest.Wait()
		if _, took := plane.reports(); !p.live(in.id) || !slices.Equal(took, []string{"acme/web/b true "}) {
			t.Fatalf("live = %t, reports = %q; want the resumed probes to report ready", p.live(in.id), took)
		}
	})
}

// TestServiceProbes_NoneStartAfterClose: a launch that ends during a shutdown
// starts nothing the shutdown does not wait for.
func TestServiceProbes_NoneStartAfterClose(t *testing.T) {
	p := ledgerProbes(t, &readyLedger{}, &fakeServiceContainers{})
	in, err := p.prepare(probed("web"), nil)
	if err != nil {
		t.Fatal(err)
	}
	p.close()
	p.start(in)
	p.startAbsent(in)
	if n := len(p.held()); n != 0 {
		t.Fatalf("probes held after close = %d, want 0", n)
	}
	// A node with no launcher of its own has no probes to end or resume.
	var none *serviceProbes
	none.stop("web")
	none.close()
	if err := none.resume(context.Background()); err != nil {
		t.Fatalf("resume = %v, want nil", err)
	}
}

// TestProbeExecer_RefusesAContainerTheInstanceLacks: nothing is run for a
// name the manifest does not hold.
func TestProbeExecer_RefusesAContainerTheInstanceLacks(t *testing.T) {
	engine := newSandboxEngine(probed("web"))
	if _, err := (probeExecer{engine: engine}).Exec(context.Background(), "db", []string{"/bin/ready"}); !errors.Is(err, errServiceProbes) {
		t.Fatalf("Exec = %v, want errServiceProbes", err)
	}
	if ran := engine.executed(); len(ran) != 0 {
		t.Fatalf("commands run = %v, want none", ran)
	}
}

// TestMeasuredContainers_ExecNeedsTheMeasuringRuntime: a node that measures
// its launches runs no command without the runtime that does.
func TestMeasuredContainers_ExecNeedsTheMeasuringRuntime(t *testing.T) {
	e := &measuredContainers{}
	if _, err := e.Exec(context.Background(), "web", &orchestration.ExecSpec{Cmd: []string{"/bin/ready"}}); !errors.Is(err, errServiceUnenforceable) {
		t.Fatalf("Exec = %v, want errServiceUnenforceable", err)
	}
}
