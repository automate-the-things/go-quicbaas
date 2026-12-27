package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/health"
)

const (
	// probeReportRetry is the wait before a readiness report the plane did
	// not take is made again; it doubles up to probeReportRetryMax. The
	// first ready of an instance often comes before its launch settles.
	probeReportRetry    = 250 * time.Millisecond
	probeReportRetryMax = 5 * time.Second
)

// errServiceProbes reports a probe this node cannot run.
var errServiceProbes = errors.New("service probes")

// readinessPlane is the part of the service plane the probes report to and
// are resumed from.
type readinessPlane interface {
	SetReady(ctx context.Context, tenant, name string, ready bool, reason string) error
	Instances(ctx context.Context) ([]*serviceplane.Service, error)
}

var _ readinessPlane = (*serviceplane.Plane)(nil)

// serviceProbes runs the readiness and startup probes of the instances the
// node's launcher runs, one health.Monitor per instance, and reports each
// instance's readiness to the plane. A nil one runs none.
type serviceProbes struct {
	// node and engineFor are the launcher's: the probes reach a unit on the
	// engine its isolation class runs on, and one without an engine is
	// refused.
	node      string
	engineFor func(m *serviceplane.Manifest) (serviceContainers, error)
	log       interfaces.Logger
	// retry and retryMax replace probeReportRetry and probeReportRetryMax
	// when set.
	retry, retryMax time.Duration

	// running counts the instances whose loops have not ended.
	running sync.WaitGroup

	// mu guards the fields below. It is not held while an instance stops.
	mu        sync.Mutex
	plane     readinessPlane
	instances map[string]*instanceProbes
	closed    bool
}

// attach sets the plane the probes report to.
func (p *serviceProbes) attach(plane readinessPlane) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.plane = plane
}

func (p *serviceProbes) attached() readinessPlane {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.plane
}

// prepare builds the probes of svc's instance, whose ports are reached at
// published, without starting them; nil when no container sets one that
// gates its readiness. A probe that cannot run is refused here, before
// anything of the instance starts.
func (p *serviceProbes) prepare(svc *serviceplane.Service, published map[string]string) (*instanceProbes, error) {
	if !svc.Manifest.ReadinessGated() {
		return nil, nil
	}
	plane := p.attached()
	if plane == nil {
		return nil, fmt.Errorf("%w: no service plane to report readiness to", errServiceProbes)
	}
	engine, err := p.engineFor(&svc.Manifest)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errServiceProbes, err)
	}
	_, sandboxed := engine.(serviceSandboxes)
	in := &instanceProbes{
		id:      serviceInstanceName(svc),
		service: svc.Tenant + "/" + svc.Name,
		plane:   plane,
		tenant:  svc.Tenant,
		name:    svc.Name,
		slot:    svc.Slot,
		gen:     svc.Generation,
		log:     p.log,
		retry:   p.retry, retryMax: p.retryMax,
		state:   map[string]string{},
		changed: make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	if in.retry <= 0 {
		in.retry = probeReportRetry
	}
	if in.retryMax <= 0 {
		in.retryMax = probeReportRetryMax
	}
	for i := range svc.Manifest.Containers {
		if c := &svc.Manifest.Containers[i]; c.ReadinessGated() {
			in.gated = append(in.gated, c.Name)
		}
	}
	names := make(map[string]string, len(svc.Manifest.Containers))
	for i := range svc.Manifest.Containers {
		c := svc.Manifest.Containers[i].Name
		names[c] = unitContainerName(svc, c, sandboxed)
	}
	monitor, err := health.NewMonitor(health.Config{
		Containers: slices.Clone(svc.Manifest.Containers),
		Execer:     probeExecer{engine: engine, names: names},
		Address: func(port string) (string, error) {
			if at := published[port]; at != "" {
				return at, nil
			}
			return "", fmt.Errorf("port %q is not published", port)
		},
		Sink: in,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errServiceProbes, err)
	}
	in.monitor = monitor
	return in, nil
}

// start runs in, replacing the probes the instance had. After close it runs
// nothing.
func (p *serviceProbes) start(in *instanceProbes) {
	if p == nil || in == nil {
		return
	}
	p.mu.Lock()
	old := p.instances[in.id]
	p.run(in)
	p.mu.Unlock()
	old.stop()
}

// startAbsent runs in unless the instance's probes already run.
func (p *serviceProbes) startAbsent(in *instanceProbes) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.instances[in.id].live() {
		p.run(in)
	}
}

// run files in and starts its loops; p.mu is held.
func (p *serviceProbes) run(in *instanceProbes) {
	if p.closed {
		return
	}
	if p.instances == nil {
		p.instances = map[string]*instanceProbes{}
	}
	p.instances[in.id] = in
	ctx, cancel := context.WithCancel(context.Background())
	in.cancel = cancel
	p.running.Go(func() { in.run(ctx) })
}

// stop ends the probes of the instance named id and waits for them: no
// report of it is made afterwards.
func (p *serviceProbes) stop(id string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	in := p.instances[id]
	delete(p.instances, id)
	p.mu.Unlock()
	in.stop()
}

// close ends the probes of every instance, waits for them and starts none
// again.
func (p *serviceProbes) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	for id, in := range p.instances {
		in.cancel()
		delete(p.instances, id)
	}
	p.mu.Unlock()
	p.running.Wait()
}

// live answers whether the probes of the instance named id run.
func (p *serviceProbes) live(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.instances[id].live()
}

// held lists the probes of every instance.
func (p *serviceProbes) held() []*instanceProbes {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]*instanceProbes, 0, len(p.instances))
	for _, in := range p.instances {
		out = append(out, in)
	}
	return out
}

// drop stops in when it is still the instance's current probes.
func (p *serviceProbes) drop(in *instanceProbes) {
	p.mu.Lock()
	if p.instances[in.id] == in {
		delete(p.instances, in.id)
	}
	p.mu.Unlock()
	in.stop()
}

// resume starts the probes of every instance this node runs that has none,
// as after a restart of the server, and stops those of an instance the
// plane no longer lists. An instance a verb is working on is left to it.
func (p *serviceProbes) resume(ctx context.Context) error {
	plane := p.attached()
	if plane == nil {
		return nil
	}
	// Taken ahead of the listing, so probes a launch starts meanwhile are
	// never taken for those of a halted instance.
	held := p.held()
	instances, err := plane.Instances(ctx)
	if err != nil {
		return fmt.Errorf("list the service instances: %w", err)
	}
	listed, busy := map[string]bool{}, map[string]bool{}
	var errs []error
	for _, svc := range instances {
		if p.node == "" || svc.Node != p.node {
			continue
		}
		id := serviceInstanceName(svc)
		listed[id] = true
		if svc.State == serviceplane.StateTransitioning {
			busy[svc.Tenant+"/"+svc.Name] = true
			continue
		}
		if p.live(id) {
			continue
		}
		in, err := p.prepare(svc, svc.Published)
		if err != nil {
			errs = append(errs, fmt.Errorf("resume the probes of %s/%s slot %q: %w", svc.Tenant, svc.Name, svc.Slot, err))
			continue
		}
		if in == nil {
			continue
		}
		if svc.Unready == "" {
			// The record says ready: it stays so until a probe says
			// otherwise.
			in.seedReady()
		}
		p.startAbsent(in)
	}
	for _, in := range held {
		if !listed[in.id] && !busy[in.service] {
			p.drop(in)
		}
	}
	return errors.Join(errs...)
}

// instanceProbes is the monitor of one instance and the loop that reports its
// readiness: the instance is ready when every container that sets a readiness
// or a startup probe is. It is the monitor's Sink. A report only records the
// container's state; the plane is called from the loop, since a verb that
// halts the instance waits for the monitor while it holds the service.
type instanceProbes struct {
	id, service        string
	plane              readinessPlane
	tenant, name, slot string
	gen                string
	log                interfaces.Logger
	retry, retryMax    time.Duration
	monitor            *health.Monitor
	// gated names the containers that gate readiness, in manifest order.
	gated  []string
	cancel context.CancelFunc
	// changed holds one element while a report has yet to be read.
	changed chan struct{}
	// done is closed when the loop has ended.
	done chan struct{}

	mu sync.Mutex
	// state is why each reported container is not ready, "" when it is.
	state map[string]string
}

var _ health.Sink = (*instanceProbes)(nil)

// Ready records container's readiness (health.Sink).
func (in *instanceProbes) Ready(container string, ready bool, reason string) {
	switch {
	case ready:
		reason = ""
	case reason == "":
		reason = "not ready"
	}
	in.set(container, reason)
}

// Failed records a container whose startup probe failed as not ready
// (health.Sink). Its probes have ended, so it stays so until it is launched
// again.
func (in *instanceProbes) Failed(container, reason string) {
	if reason == "" {
		reason = "failed"
	}
	in.set(container, reason)
}

func (in *instanceProbes) set(container, unready string) {
	in.mu.Lock()
	in.state[container] = unready
	in.mu.Unlock()
	select {
	case in.changed <- struct{}{}:
	default:
	}
}

// seedReady records every container as ready without a report.
func (in *instanceProbes) seedReady() {
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, c := range in.gated {
		in.state[c] = ""
	}
}

// readiness answers what to report of the instance: ready when every gated
// container is, and otherwise why, naming a container that failed a probe
// ahead of one whose probes have yet to succeed.
func (in *instanceProbes) readiness() (ready bool, reason string) {
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, c := range in.gated {
		unready, ok := in.state[c]
		if unready != "" {
			return false, fmt.Sprintf("container %q: %s", c, unready)
		}
		if !ok && reason == "" {
			reason = fmt.Sprintf("container %q: not ready yet", c)
		}
	}
	return reason == "", reason
}

// run runs the monitor and reports each change until ctx ends or the service
// is no longer the deployment the instance is of.
func (in *instanceProbes) run(ctx context.Context) {
	defer close(in.done)
	defer in.cancel()
	defer in.monitor.Stop()
	if err := in.monitor.Start(ctx); err != nil {
		in.warn("start the probes", err)
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-in.changed:
		}
		if !in.report(ctx) {
			return
		}
	}
}

// report tells the plane the instance's readiness, again while the plane does
// not take it, and answers false when the loop is over.
func (in *instanceProbes) report(ctx context.Context) bool {
	warned := false
	for wait := in.retry; ; {
		ready, reason := in.readiness()
		rctx := serviceplane.WithSlot(serviceplane.WithGeneration(ctx, in.gen), in.slot)
		err := in.plane.SetReady(rctx, in.tenant, in.name, ready, reason)
		switch {
		case err == nil:
			return true
		case ctx.Err() != nil:
			return false
		case errors.Is(err, serviceplane.ErrFenced), errors.Is(err, serviceplane.ErrNotFound):
			// The service was deployed again or is gone: the instance is
			// not one the plane runs.
			in.warn("the probes end", err)
			return false
		case !warned && !errors.Is(err, serviceplane.ErrTransition) && !errors.Is(err, serviceplane.ErrConflict):
			// A verb or a renewal in flight is expected; it is over soon.
			warned = true
			in.warn("report readiness", err)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-in.changed:
			timer.Stop()
		case <-timer.C:
		}
		wait = min(2*wait, in.retryMax)
	}
}

func (in *instanceProbes) warn(what string, err error) {
	if in.log != nil {
		in.log.WithError(err).Warnf("service plane: probes of %s slot %q: %s", in.service, in.slot, what)
	}
}

// live answers whether in runs.
func (in *instanceProbes) live() bool {
	if in == nil {
		return false
	}
	select {
	case <-in.done:
		return false
	default:
		return true
	}
}

// stop ends the loop and the monitor and waits for both.
func (in *instanceProbes) stop() {
	if in == nil {
		return
	}
	in.cancel()
	<-in.done
}

// probeExecer runs the commands of exec probes in the instance's containers.
type probeExecer struct {
	engine serviceContainers
	// names maps a container of the manifest to its name on the engine.
	names map[string]string
}

var _ health.Execer = probeExecer{}

// Exec runs command in container and answers its exit code. The command's
// output is dropped.
func (e probeExecer) Exec(ctx context.Context, container string, command []string) (int, error) {
	name, ok := e.names[container]
	if !ok {
		return 0, fmt.Errorf("%w: the instance has no container %q", errServiceProbes, container)
	}
	res, err := e.engine.Exec(ctx, name, &orchestration.ExecSpec{Cmd: command})
	if err != nil {
		return 0, err
	}
	return res.ExitCode, nil
}

// publishedPorts maps the name of each tcp port of m to the host:port it is
// reached at, which at answers by the port's index.
func publishedPorts(m *serviceplane.Manifest, at func(i int) string) map[string]string {
	out := make(map[string]string, len(m.Ports))
	for i, p := range m.Ports {
		if proto := strings.ToLower(p.Protocol); proto == "" || proto == "tcp" {
			out[p.Name] = at(i)
		}
	}
	return out
}
