package server

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
)

func execProbe(command ...string) *serviceplane.Probe {
	return &serviceplane.Probe{Exec: &serviceplane.ExecProbe{Command: command}}
}

// TestContainerLauncher_AdmitsTheProbesItRuns: the launcher admits the probes
// it can run, and every restart policy. A probe over the network is one only on the
// first port, whose address the node records, and only under a network policy
// that lets the node reach the instance.
func TestContainerLauncher_AdmitsTheProbesItRuns(t *testing.T) {
	httpGet := func(port string) *serviceplane.Probe {
		return &serviceplane.Probe{HTTPGet: &serviceplane.HTTPGetProbe{Path: "/ready", Port: port}}
	}
	tcpSocket := func(port string) *serviceplane.Probe {
		return &serviceplane.Probe{TCPSocket: &serviceplane.TCPSocketProbe{Port: port}}
	}
	l := testLauncher(t, &fakeServiceContainers{})
	for _, tc := range []struct {
		name    string
		network string
		set     func(m *serviceplane.Manifest)
		field   string
	}{
		{"readiness exec", serviceNetworkEgress, func(m *serviceplane.Manifest) { m.Containers[0].ReadinessProbe = execProbe("/bin/ready") }, ""},
		{"startup exec", serviceNetworkEgress, func(m *serviceplane.Manifest) { m.Containers[0].StartupProbe = execProbe("/bin/up") }, ""},
		{"exec without egress", serviceNetworkNone, func(m *serviceplane.Manifest) { m.Containers[0].ReadinessProbe = execProbe("/bin/ready") }, ""},
		{"httpGet on the first port", serviceNetworkEgress, func(m *serviceplane.Manifest) { m.Containers[0].ReadinessProbe = httpGet("http") }, ""},
		{"tcpSocket on the first port", serviceNetworkEgress, func(m *serviceplane.Manifest) { m.Containers[0].StartupProbe = tcpSocket("http") }, ""},
		{"httpGet on the second port", serviceNetworkEgress, func(m *serviceplane.Manifest) { m.Containers[0].ReadinessProbe = httpGet("admin") }, "containers[0].readinessProbe"},
		{"tcpSocket on the second port", serviceNetworkEgress, func(m *serviceplane.Manifest) { m.Containers[1].StartupProbe = tcpSocket("admin") }, "containers[1].startupProbe"},
		{"httpGet without egress", serviceNetworkNone, func(m *serviceplane.Manifest) { m.Containers[1].ReadinessProbe = httpGet("http") }, "containers[1].readinessProbe"},
		{"tcpSocket without egress", serviceNetworkNone, func(m *serviceplane.Manifest) { m.Containers[0].StartupProbe = tcpSocket("http") }, "containers[0].startupProbe"},
		{"liveness exec", serviceNetworkEgress, func(m *serviceplane.Manifest) { m.Containers[1].LivenessProbe = execProbe("/bin/live") }, ""},
		{"liveness on the second port", serviceNetworkEgress, func(m *serviceplane.Manifest) { m.Containers[1].LivenessProbe = tcpSocket("admin") }, "containers[1].livenessProbe"},
		{"restart policy Always", serviceNetworkEgress, func(m *serviceplane.Manifest) { m.RestartPolicy = serviceplane.RestartAlways }, ""},
		{"restart policy OnFailure", serviceNetworkEgress, func(m *serviceplane.Manifest) { m.RestartPolicy = serviceplane.RestartOnFailure }, ""},
		{"restart policy Never", serviceNetworkEgress, func(m *serviceplane.Manifest) { m.RestartPolicy = serviceplane.RestartNever }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := unitService(unitContainer("web", serviceplane.RoleMain), unitContainer("proxy", serviceplane.RoleSidecar))
			m := &svc.Manifest
			m.Ports = append(m.Ports, serviceplane.Port{Name: "admin", Port: 9090, Protocol: "tcp"})
			m.Policy.Network = tc.network
			tc.set(m)
			err := l.AdmitManifest(m)
			if tc.field == "" {
				if err != nil {
					t.Fatalf("AdmitManifest = %v, want nil", err)
				}
				return
			}
			field := ""
			var pe *serviceplane.ProbeError
			if errors.As(err, &pe) {
				field = pe.Field
			}
			if field != tc.field {
				t.Fatalf("AdmitManifest = %v, want a refusal on %s", err, tc.field)
			}
		})
	}
}

// Exec lets the sandbox engine run a unit's exec probes: each succeeds.
func (*sandboxEngine) Exec(context.Context, string, *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	return &orchestration.ExecResult{}, nil
}

// probedEngine is a sandboxEngine whose exec probes answer per container.
// Probes run beside the test, so what it keeps of them has a lock of its own.
type probedEngine struct {
	*sandboxEngine
	mu sync.Mutex
	// codes answers the exit code of a container's probe; a container in
	// silent never answers.
	codes  map[string]int
	silent map[string]bool
	execs  map[string]int
	// stopErr and removeErr fail every Stop and every Remove.
	stopErr, removeErr error
}

func (e *probedEngine) Stop(ctx context.Context, id string) error {
	return errors.Join(e.sandboxEngine.Stop(ctx, id), e.stopErr)
}

func (e *probedEngine) Remove(ctx context.Context, id string) error {
	return errors.Join(e.sandboxEngine.Remove(ctx, id), e.removeErr)
}

func newProbedEngine(svc *serviceplane.Service) *probedEngine {
	return &probedEngine{sandboxEngine: newSandboxEngine(svc), codes: map[string]int{}, silent: map[string]bool{}, execs: map[string]int{}}
}

func (e *probedEngine) Exec(ctx context.Context, id string, spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	e.mu.Lock()
	e.execs[id+" "+strings.Join(spec.Cmd, " ")]++
	code, silent := e.codes[id], e.silent[id]
	e.mu.Unlock()
	if silent {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &orchestration.ExecResult{ExitCode: code, Stderr: "secret output"}, nil
}

func (e *probedEngine) answer(id string, code int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.codes[id] = code
}

func (e *probedEngine) ran() map[string]int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return maps.Clone(e.execs)
}

// readinessReport is one SetReady a healthPlane took.
type readinessReport struct {
	service, slot string
	ready         bool
	reason        string
	at            time.Time
}

// healthPlane is the plane as the node's probes see it.
type healthPlane struct {
	mu      sync.Mutex
	reports []readinessReport
	// refuse is answered, in order, to the first reports that say ready.
	refuse []error
	// running is the list; stored is the record read again after it.
	running []*serviceplane.Service
	stored  *serviceplane.Service
	getErr  error
	listErr error
	// failures are the failed instances reported; onFailed answers the nth,
	// counted from one.
	failures []failureReport
	onFailed func(ctx context.Context, nth int, container string) error
}

// failureReport is one InstanceFailed a healthPlane took.
type failureReport struct {
	service, slot, container, reason string
}

func (p *healthPlane) InstanceFailed(ctx context.Context, tenant, name, container, reason string) error {
	p.mu.Lock()
	p.failures = append(p.failures, failureReport{tenant + "/" + name, serviceplane.SlotOf(ctx), container, reason})
	nth := len(p.failures)
	p.mu.Unlock()
	if p.onFailed == nil {
		return nil
	}
	return p.onFailed(ctx, nth, container)
}

func (p *healthPlane) failed() []failureReport {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]failureReport(nil), p.failures...)
}

func (p *healthPlane) SetReady(ctx context.Context, tenant, name string, ready bool, reason string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reports = append(p.reports, readinessReport{tenant + "/" + name, serviceplane.SlotOf(ctx), ready, reason, time.Now()})
	if ready && len(p.refuse) > 0 {
		err := p.refuse[0]
		p.refuse = p.refuse[1:]
		return err
	}
	return nil
}

func (p *healthPlane) Get(context.Context, string, string) (*serviceplane.Service, error) {
	return p.stored, p.getErr
}

func (p *healthPlane) RunningServices(context.Context) ([]*serviceplane.Service, error) {
	return p.running, p.listErr
}

func (p *healthPlane) taken() []readinessReport {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]readinessReport(nil), p.reports...)
}

// eventually waits until ok holds.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s", what)
		}
	}
}

// probingLauncher is a launcher on engine whose probes report to plane, with
// a short report interval. Every monitor is stopped at the test's end.
func probingLauncher(t *testing.T, engine serviceContainers, plane servicePlaneHealth) *containerLauncher {
	t.Helper()
	before := serviceReadinessInterval
	serviceReadinessInterval = 5 * time.Millisecond
	l := testLauncher(t, engine)
	l.health = newServiceHealth(logger.NewAdapter(buildTestLogger(t)))
	if plane != nil {
		l.health.setPlane(plane)
	}
	t.Cleanup(func() {
		l.health.stopAll()
		serviceReadinessInterval = before
	})
	return l
}

// monitorOf answers the monitor of svc's instance, nil when it has none.
func monitorOf(h *serviceHealth, svc *serviceplane.Service) *instanceHealth {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.instances[serviceInstanceName(svc)]
}

func ended(i *instanceHealth) bool {
	select {
	case <-i.done:
		return true
	default:
		return false
	}
}

// probedOnce is a readiness probe that one failure turns.
func probedOnce() *serviceplane.Probe {
	one := 1
	p := execProbe("/bin/ready", "--now")
	p.PeriodSeconds, p.TimeoutSeconds, p.FailureThreshold = &one, &one, &one
	return p
}

// probedUnit is a unit of two containers, each with a readiness probe.
func probedUnit() *serviceplane.Service {
	web, proxy := unitContainer("web", serviceplane.RoleMain), unitContainer("proxy", serviceplane.RoleSidecar)
	web.ReadinessProbe, proxy.ReadinessProbe = probedOnce(), probedOnce()
	return unitService(web, proxy)
}

// TestContainerLauncher_ProbesRunPerContainer: a launched unit's probes run
// each in its own container, and the plane hears that the instance is ready
// only once both are, and which one stopped being ready. A report the plane
// refuses for a verb in flight is made again. A halt ends the probes.
func TestContainerLauncher_ProbesRunPerContainer(t *testing.T) {
	svc := probedUnit()
	web, proxy := unitContainerName(svc, "web", true), unitContainerName(svc, "proxy", true)
	engine := newProbedEngine(svc)
	engine.answer(proxy, 1)
	plane := &healthPlane{refuse: []error{serviceplane.ErrTransition}}
	l := probingLauncher(t, engine, plane)
	if err := l.Launch(context.Background(), svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	last := func() readinessReport {
		reports := plane.taken()
		if len(reports) == 0 {
			return readinessReport{}
		}
		return reports[len(reports)-1]
	}
	eventually(t, "both probes and a report on the proxy", func() bool {
		ran := engine.ran()
		return ran[web+" /bin/ready --now"] > 0 && ran[proxy+" /bin/ready --now"] > 0 && strings.Contains(last().reason, `"proxy"`)
	})
	for _, r := range plane.taken() {
		if r.ready || r.service != "acme/web" || r.slot != "a" {
			t.Fatalf("report %+v while the proxy is not ready, want acme/web not ready in slot a", r)
		}
	}
	if n := len(engine.ran()); n != 2 {
		t.Fatalf("probes ran as %v, want one command in each container", engine.ran())
	}

	engine.answer(proxy, 0)
	eventually(t, "the ready report again after the refused one", func() bool {
		ready := 0
		for _, r := range plane.taken() {
			if r.ready {
				ready++
			}
		}
		return ready > 1
	})

	engine.answer(web, 1)
	eventually(t, "the report that web stopped being ready", func() bool { return !last().ready })
	if r := last(); !strings.Contains(r.reason, `"web"`) || strings.Contains(r.reason, "secret") {
		t.Fatalf("reason %q, want the container web and nothing the command wrote", r.reason)
	}

	monitor := monitorOf(l.health, svc)
	if err := l.Halt(context.Background(), svc); err != nil {
		t.Fatalf("Halt: %v", err)
	}
	if !ended(monitor) || monitorOf(l.health, svc) != nil {
		t.Fatal("the monitor outlived the halt")
	}
	ran, reports := engine.ran(), len(plane.taken())
	time.Sleep(50 * time.Millisecond)
	if after := engine.ran(); !maps.Equal(ran, after) || len(plane.taken()) != reports {
		t.Fatalf("after the halt: probes %v, then %v; reports %d, then %d", ran, after, reports, len(plane.taken()))
	}
}

// TestContainerLauncher_MonitorsResumeAtStart: a running instance with no
// monitor gets one, and only one, without a launch.
func TestContainerLauncher_MonitorsResumeAtStart(t *testing.T) {
	ctx := context.Background()
	t.Run("once", func(t *testing.T) {
		svc := probedUnit()
		elsewhere := probedUnit()
		elsewhere.Name, elsewhere.Node = "other", "node-b"
		svc.State = serviceplane.StateRunning
		engine := newProbedEngine(svc)
		plane := &healthPlane{running: []*serviceplane.Service{elsewhere, svc}, stored: svc}
		l := probingLauncher(t, engine, plane)
		if err := l.health.resume(ctx, l); err != nil {
			t.Fatal(err)
		}
		first := monitorOf(l.health, svc)
		if first == nil || monitorOf(l.health, elsewhere) != nil {
			t.Fatalf("monitor %v, another node's %v; want one and none", first, monitorOf(l.health, elsewhere))
		}
		if err := l.health.resume(ctx, l); err != nil {
			t.Fatal(err)
		}
		if monitorOf(l.health, svc) != first {
			t.Fatal("a second resume replaced the monitor")
		}
		eventually(t, "the ready report", func() bool {
			reports := plane.taken()
			return len(reports) > 0 && reports[0].ready
		})
		if len(engine.events) != 0 {
			t.Fatalf("resume touched the engine: %v", engine.events)
		}
		l.health.stopAll()
		if !ended(first) {
			t.Fatal("the monitor outlived stopAll")
		}
		// A stopped registry takes the instance again.
		if err := l.health.resume(ctx, l); err != nil || monitorOf(l.health, svc) == nil {
			t.Fatalf("resume after stopAll = %v, monitor %v", err, monitorOf(l.health, svc))
		}
	})

	halted, moved, running := probedUnit(), probedUnit(), probedUnit()
	halted.State, moved.State, running.State = serviceplane.StateHalted, serviceplane.StateRunning, serviceplane.StateRunning
	moved.Slot = "b"
	unread := errors.New("the shard is away")
	for _, tc := range []struct {
		name   string
		stored *serviceplane.Service
		getErr error
		want   error
	}{
		{"halted since", halted, nil, nil},
		{"switched since", moved, nil, nil},
		{"undeployed since", nil, serviceplane.ErrNotFound, nil},
		{"unreadable", nil, unread, unread},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plane := &healthPlane{running: []*serviceplane.Service{running}, stored: tc.stored, getErr: tc.getErr}
			l := probingLauncher(t, newProbedEngine(running), plane)
			if err := l.health.resume(ctx, l); !errors.Is(err, tc.want) {
				t.Fatalf("resume = %v, want %v", err, tc.want)
			}
			if i := monitorOf(l.health, running); i != nil {
				t.Fatalf("monitor %+v left for an instance that changed", i)
			}
		})
	}

	t.Run("list fails", func(t *testing.T) {
		l := probingLauncher(t, newProbedEngine(running), &healthPlane{listErr: unread})
		if err := l.health.resume(ctx, l); !errors.Is(err, unread) {
			t.Fatalf("resume = %v, want %v", err, unread)
		}
	})
}

// TestServiceHealth_Grace: a resumed instance that never answers is reported
// not ready only after its grace; one whose startup probe failed is reported
// failed at once.
func TestServiceHealth_Grace(t *testing.T) {
	t.Run("silent", func(t *testing.T) {
		const grace = 300 * time.Millisecond
		svc := probedUnit()
		engine := newProbedEngine(svc)
		engine.silent[unitContainerName(svc, "web", true)] = true
		plane := &healthPlane{}
		l := probingLauncher(t, engine, plane)
		began := time.Now()
		if l.health.start(svc, engine, grace) == nil {
			t.Fatal("no monitor started")
		}
		eventually(t, "a report", func() bool { return len(plane.taken()) > 0 })
		r := plane.taken()[0]
		if r.ready || !strings.Contains(r.reason, `"web"`) || r.at.Sub(began) < grace {
			t.Fatalf("first report %+v after %s, want web not ready after %s", r, r.at.Sub(began), grace)
		}
	})
	t.Run("failed", func(t *testing.T) {
		svc := probedUnit()
		c := &svc.Manifest.Containers[0]
		c.StartupProbe, c.ReadinessProbe = c.ReadinessProbe, nil
		engine := newProbedEngine(svc)
		engine.answer(unitContainerName(svc, "web", true), 1)
		plane := &healthPlane{}
		l := probingLauncher(t, engine, plane)
		l.health.start(svc, engine, time.Hour)
		eventually(t, "a failure", func() bool { return len(plane.failed()) > 0 })
		if f := plane.failed()[0]; f.container != "web" || !strings.Contains(f.reason, "startup") {
			t.Fatalf("first failure %+v, want web's startup probe", f)
		}
	})
	t.Run("length", func(t *testing.T) {
		huge, two, five := 1<<40, 2, 5
		m := &serviceplane.Manifest{Containers: []serviceplane.Container{
			{Name: "web", StartupProbe: &serviceplane.Probe{InitialDelaySeconds: &five, FailureThreshold: &two, PeriodSeconds: &five, TimeoutSeconds: &two}},
			{Name: "proxy", ReadinessProbe: probedOnce()},
			{Name: "plain", LivenessProbe: probedOnce()},
		}}
		if got, want := serviceProbeGrace(m), (5+2*(5+2)+1*(1+1))*time.Second; got != want {
			t.Fatalf("grace = %s, want %s", got, want)
		}
		m.Containers = []serviceplane.Container{{Name: "web", ReadinessProbe: &serviceplane.Probe{
			InitialDelaySeconds: &huge, FailureThreshold: &huge, PeriodSeconds: &huge, TimeoutSeconds: &huge,
		}}}
		if got, want := serviceProbeGrace(m), (3600+3600*(3600+3600))*time.Second; got != want {
			t.Fatalf("capped grace = %s, want %s", got, want)
		}
	})
}

// TestServiceHealth_AResumedMonitorCorrectsTheRecord: a monitor started over
// a running instance whose readiness probe fails reports it not ready at the
// probe's failure threshold, long before its grace ends, so a record that
// says ready is corrected.
func TestServiceHealth_AResumedMonitorCorrectsTheRecord(t *testing.T) {
	svc := probedUnit()
	engine := newProbedEngine(svc)
	engine.answer(unitContainerName(svc, "web", true), 1)
	plane := &healthPlane{}
	l := probingLauncher(t, engine, plane)
	if l.health.start(svc, engine, time.Hour) == nil {
		t.Fatal("no monitor started")
	}
	eventually(t, "a report", func() bool { return len(plane.taken()) > 0 })
	if r := plane.taken()[0]; r.ready || !strings.Contains(r.reason, `"web": `) || strings.Contains(r.reason, "waiting") {
		t.Fatalf("first report %+v, want web not ready with its probe's error", r)
	}
}

// TestServiceProbeAddress: a probe over the network reaches the endpoint the
// plane records, which is the first port's.
func TestServiceProbeAddress(t *testing.T) {
	svc := probedUnit()
	svc.Endpoint = "node-a:31080"
	if got, err := serviceProbeAddress(svc, "http"); err != nil || got != svc.Endpoint {
		t.Fatalf("address of http = %q, %v; want %s", got, err, svc.Endpoint)
	}
	if got, err := serviceProbeAddress(svc, "admin"); err == nil {
		t.Fatalf("address of admin = %q, want an error", got)
	}
}

// TestServicePlaneRecovery_ProbesTheNodesInstances: the node's own launcher
// probes through the server's registry; each recovery resumes the monitors,
// and stopping the recovery ends them, whether its loop ran or not.
func TestServicePlaneRecovery_ProbesTheNodesInstances(t *testing.T) {
	useFakeServiceContainers(t)
	srv := grantsTestServer(t)
	srv.opts.servicePlane = &service.ServicePlaneRuntime{Verifier: serviceplane.Keyring{"k1": manifestPublicKey(t)}}
	rt, err := srv.composedServicePlaneRuntime()
	if err != nil {
		t.Fatal(err)
	}
	l, ok := rt.Launcher.(*containerLauncher)
	if !ok || l.health == nil || l.health != srv.serviceHealth || srv.serviceLauncher != l {
		t.Fatalf("launcher %#v, want the node's own on the server's registry", rt.Launcher)
	}
	web := unitContainer("web", serviceplane.RoleMain)
	web.ReadinessProbe = probedOnce()
	svc := unitService(web)
	svc.State, svc.Node = serviceplane.StateRunning, l.node
	srv.serviceHealth.setPlane(&healthPlane{running: []*serviceplane.Service{svc}, stored: svc})
	plane := serviceplanetest.NewRuntime(t).Plane(t)
	srv.recoverServicePlane(context.Background(), func(context.Context) (*serviceplane.Plane, error) { return plane, nil })
	monitor := monitorOf(srv.serviceHealth, svc)
	if monitor == nil {
		t.Fatal("a recovery resumed no monitor")
	}
	srv.stopServicePlaneRecovery()
	if !ended(monitor) || monitorOf(srv.serviceHealth, svc) != nil {
		t.Fatal("the monitor outlived the recovery")
	}
}

// TestServiceHealth_ResumeProbesAFilledSlot: a resume probes the instance of
// a filled slot the service does not run yet, and reports it for that slot,
// which a switch waits for; one whose slot was drained meanwhile is not.
func TestServiceHealth_ResumeProbesAFilledSlot(t *testing.T) {
	svc := probedUnit()
	svc.Slot = "b"
	engine := newProbedEngine(svc)
	plane := &healthPlane{}
	l := probingLauncher(t, engine, plane)
	svc.State, svc.Node = serviceplane.StateRunning, l.node
	stored := *svc
	stored.Slot, stored.Slots = "", map[string]serviceplane.Release{"b": {Manifest: svc.Manifest}}
	plane.running, plane.stored = []*serviceplane.Service{svc}, &stored
	if err := l.health.resume(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if monitorOf(l.health, svc) == nil {
		t.Fatal("the filled slot's instance is not probed")
	}
	eventually(t, "a report", func() bool { return len(plane.taken()) > 0 })
	if r := plane.taken()[0]; r.slot != "b" {
		t.Fatalf("report %+v, want one for slot b", r)
	}
	l.health.stopAll()
	drained := stored
	drained.Slots = nil
	plane.stored = &drained
	if err := l.health.resume(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if monitorOf(l.health, svc) != nil {
		t.Fatal("a drained slot's instance is probed")
	}
}

// execHost is a host runtime that runs commands in its containers.
type execHost struct {
	hostRuntime
	execs []string
}

func (h *execHost) Exec(_ context.Context, id string, spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	h.execs = append(h.execs, id+" "+strings.Join(spec.Cmd, " "))
	return &orchestration.ExecResult{ExitCode: 3}, nil
}

// TestMeasuredContainers_Exec: a command runs through the measuring runtime,
// and not at all without one.
func TestMeasuredContainers_Exec(t *testing.T) {
	engine := newSandboxEngine(fullUnit())
	host := &execHost{hostRuntime: hostRuntime{engine}}
	n := newMeasuredNode(t, engine, host)
	spec := &orchestration.ExecSpec{Cmd: []string{"/bin/ready"}}
	res, err := n.engine.Exec(context.Background(), "web", spec)
	if err != nil || res.ExitCode != 3 || len(host.execs) != 1 || host.execs[0] != "web /bin/ready" {
		t.Fatalf("Exec = %+v, %v; the host ran %v", res, err, host.execs)
	}
	n.runtime = nil
	if _, err := n.engine.Exec(context.Background(), "web", spec); !errors.Is(err, errServiceUnenforceable) {
		t.Fatalf("Exec without a measuring runtime = %v, want errServiceUnenforceable", err)
	}
	if len(host.execs) != 1 {
		t.Fatalf("the host ran %v without a measuring runtime", host.execs)
	}
}
