package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/health"
)

// serviceReadinessInterval is how often the node reports an instance's
// readiness to the plane, beside a report at each change: a report that lost
// to a verb, or came before the instance's slot was the active one, is made
// again. Tests shorten it.
var serviceReadinessInterval = 5 * time.Second

// serviceGraceCap bounds each factor of a resumed instance's grace, in
// seconds, so that no manifest holds the first report back without end.
const serviceGraceCap = 3600

// servicePlaneHealth is the part of the service plane the node's probes use.
type servicePlaneHealth interface {
	SetReady(ctx context.Context, tenant, name string, ready bool, reason string) error
	InstanceFailed(ctx context.Context, tenant, name, container, reason string) error
	Get(ctx context.Context, tenant, name string) (*serviceplane.Service, error)
	RunningServices(ctx context.Context) ([]*serviceplane.Service, error)
}

var _ servicePlaneHealth = (*serviceplane.Plane)(nil)

// serviceHealth runs the probes of the instances the node's launcher runs,
// one monitor per instance, and reports each instance's readiness, and a
// failed startup or liveness probe, to the plane, which alone writes the
// record and decides what follows. A nil serviceHealth probes nothing.
type serviceHealth struct {
	logger interfaces.Logger

	// mu guards the fields below. It is not held while a monitor ends.
	mu sync.Mutex
	// plane takes the reports; it is set once the plane is built.
	plane servicePlaneHealth
	// instances holds the running monitors by serviceInstanceName.
	instances map[string]*instanceHealth
	// failures counts the goroutines that report a failed instance. stopping
	// is set while stopAll ends them: no other, and no monitor, starts then.
	failures sync.WaitGroup
	stopping bool
	// reporting is the context of those goroutines; stopAll ends it.
	reporting    context.Context
	endReporting context.CancelFunc
}

func newServiceHealth(logger interfaces.Logger) *serviceHealth {
	h := &serviceHealth{logger: logger, instances: map[string]*instanceHealth{}}
	h.reporting, h.endReporting = context.WithCancel(context.Background())
	return h
}

// setPlane names the plane that takes the reports.
func (h *serviceHealth) setPlane(plane servicePlaneHealth) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.plane = plane
}

// reportsTo answers the plane that takes the reports, nil before setPlane.
func (h *serviceHealth) reportsTo() servicePlaneHealth {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.plane
}

// start probes svc's instance, whose containers run on engine, until it is
// stopped: the monitor outlives the launch that starts it. Within grace an
// instance that has not answered yet is not reported. It answers the monitor
// it started, and nil when the instance has one already, sets no probe, or
// cannot be probed, which is logged.
func (h *serviceHealth) start(svc *serviceplane.Service, engine serviceContainers, grace time.Duration) *instanceHealth {
	if h == nil {
		return nil
	}
	own := *svc
	own.Manifest.Containers = slices.Clone(svc.Manifest.Containers)
	i := &instanceHealth{
		svc: &own, health: h, graceEnds: time.Now().Add(grace),
		states: map[string]containerReadiness{}, wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	live := false
	for _, c := range own.Manifest.Containers {
		if c.ReadinessProbe != nil || c.StartupProbe != nil {
			i.probed = append(i.probed, c.Name)
		}
		live = live || c.LivenessProbe != nil
	}
	if len(i.probed) == 0 && !live {
		return nil
	}
	name := serviceInstanceName(&own)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopping || h.instances[name] != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	i.cancel = cancel
	monitor, err := health.NewMonitor(health.Config{
		Containers: own.Manifest.Containers,
		Execer:     newServiceExecer(&own, engine),
		Address:    func(port string) (string, error) { return serviceProbeAddress(&own, port) },
		Sink:       i,
	})
	if err == nil {
		i.monitor = monitor
		err = monitor.Start(ctx)
	}
	if err != nil {
		cancel()
		h.logger.WithError(err).Warnf("service plane: %s/%s is not probed", own.Tenant, own.Name)
		return nil
	}
	h.instances[name] = i
	go i.report(ctx, h, serviceReadinessInterval)
	return i
}

// stop ends the monitor of the named instance and waits for it.
func (h *serviceHealth) stop(name string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	i := h.instances[name]
	delete(h.instances, name)
	h.mu.Unlock()
	if i != nil {
		i.end()
	}
}

// drop ends i, and leaves a monitor that has since taken its place.
func (h *serviceHealth) drop(name string, i *instanceHealth) {
	h.mu.Lock()
	if h.instances[name] == i {
		delete(h.instances, name)
	}
	h.mu.Unlock()
	i.end()
}

// current reports whether i is its instance's monitor still: it is not once
// the instance was halted, restarted or replaced.
func (h *serviceHealth) current(i *instanceHealth) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.instances[serviceInstanceName(i.svc)] == i
}

// failed reports to the plane that container of i's instance failed, at once
// and every interval until i is no longer the instance's monitor: a report
// that met a verb, or a restart that failed, is made again. The reports have
// a goroutine of their own, which i's end does not wait for: the restart a
// report leads to ends i.
func (h *serviceHealth) failed(i *instanceHealth, container, reason string, interval time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopping {
		return
	}
	ctx := context.WithValue(serviceplane.WithSlot(h.reporting, i.svc.Slot), failureKey{}, i)
	h.failures.Go(func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for ctx.Err() == nil && h.current(i) {
			if plane := h.reportsTo(); plane != nil {
				err := plane.InstanceFailed(ctx, i.svc.Tenant, i.svc.Name, container, reason)
				if err != nil && ctx.Err() == nil && h.current(i) && !reportAgain(err) {
					h.logger.WithError(err).Warnf("service plane: container %q of %s/%s failed and was not restarted yet",
						container, i.svc.Tenant, i.svc.Name)
				}
			}
			select {
			case <-ctx.Done():
			case <-i.done:
			case <-ticker.C:
			}
		}
	})
}

// reportAgain reports whether the plane refused a report only for now: a verb
// holds the record, or another slot serves.
func reportAgain(err error) bool {
	return errors.Is(err, serviceplane.ErrTransition) || errors.Is(err, serviceplane.ErrConflict) || errors.Is(err, serviceplane.ErrNotFound)
}

// failureKey is the context key under which a report of a failed instance
// carries the monitor that made it.
type failureKey struct{}

// failureFrom answers the monitor whose report ctx belongs to, nil for a
// context of any other caller.
func failureFrom(ctx context.Context) *instanceHealth {
	i, _ := ctx.Value(failureKey{}).(*instanceHealth)
	return i
}

// errStaleFailure refuses a report whose monitor has ended.
var errStaleFailure = errors.New("services: the failed instance was halted or replaced since")

// stopAll ends the reports of failed instances, then every monitor, and waits
// for them. The registry takes new ones afterwards.
func (h *serviceHealth) stopAll() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.stopping = true
	h.endReporting()
	h.mu.Unlock()
	h.failures.Wait()
	h.mu.Lock()
	instances := h.instances
	h.instances = map[string]*instanceHealth{}
	h.mu.Unlock()
	for _, i := range instances {
		i.end()
	}
	h.mu.Lock()
	h.reporting, h.endReporting = context.WithCancel(context.Background())
	h.stopping = false
	h.mu.Unlock()
}

// resume probes again each running instance of l's node that has no monitor,
// a filled slot's included: one that ran before the node agent started, or
// whose halt failed. It
// launches nothing. An instance that was halted or replaced while its monitor
// started is not probed.
func (h *serviceHealth) resume(ctx context.Context, l *containerLauncher) error {
	if h == nil || l == nil {
		return nil
	}
	plane := h.reportsTo()
	if plane == nil {
		return nil
	}
	running, err := plane.RunningServices(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, svc := range running {
		engine, err := l.owner(svc, false)
		if err != nil {
			continue // another node's instance: that node probes it
		}
		started := h.start(svc, engine, serviceProbeGrace(&svc.Manifest))
		if started == nil {
			continue
		}
		// A verb that halted or replaced the instance after the list was
		// read found no monitor to stop.
		now, err := plane.Get(ctx, svc.Tenant, svc.Name)
		if err == nil && instanceRuns(now, svc.Slot) {
			continue
		}
		h.drop(serviceInstanceName(svc), started)
		if err != nil && !errors.Is(err, serviceplane.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// instanceRuns reports whether the record svc runs an instance in slot: its
// active one, or a filled slot's, which is probed before a switch to it.
func instanceRuns(svc *serviceplane.Service, slot string) bool {
	if svc.State != serviceplane.StateRunning {
		return false
	}
	_, filled := svc.Slots[slot]
	return svc.Slot == slot || filled
}

// serviceProbeGrace is how long a resumed instance may go unanswered before
// it is reported not ready: long enough for each of its probes to fail, so a
// restart of the node agent leaves a healthy service registered.
func serviceProbeGrace(m *serviceplane.Manifest) time.Duration {
	seconds := 0
	for _, c := range m.Containers {
		for _, p := range []*serviceplane.Probe{c.StartupProbe, c.ReadinessProbe} {
			if p == nil {
				continue
			}
			run := min(p.PeriodOrDefault(), serviceGraceCap) + min(p.TimeoutOrDefault(), serviceGraceCap)
			seconds += min(p.InitialDelayOrDefault(), serviceGraceCap) + min(p.FailureThresholdOrDefault(), serviceGraceCap)*run
		}
	}
	return time.Duration(seconds) * time.Second
}

// serviceProbeAddress answers where the node reaches the named port of svc's
// instance. The plane records the address of the first port only.
func serviceProbeAddress(svc *serviceplane.Service, port string) (string, error) {
	if ports := svc.Manifest.Ports; len(ports) == 0 || ports[0].Name != port {
		return "", errProbeAddress
	}
	return svc.Endpoint, nil
}

var errProbeAddress = errors.New("the node records the address of the first port only")

// serviceExecer runs the exec probes of one instance on its engine.
type serviceExecer struct {
	svc       *serviceplane.Service
	engine    serviceContainers
	sandboxed bool
}

func newServiceExecer(svc *serviceplane.Service, engine serviceContainers) *serviceExecer {
	_, sandboxed := engine.(serviceSandboxes)
	return &serviceExecer{svc: svc, engine: engine, sandboxed: sandboxed}
}

// Exec runs command in the instance's container. The command's output stays
// here: a probe's reason reaches the service's record.
func (e *serviceExecer) Exec(ctx context.Context, container string, command []string) (int, error) {
	res, err := e.engine.Exec(ctx, unitContainerName(e.svc, container, e.sandboxed), &orchestration.ExecSpec{Cmd: command})
	if err != nil {
		return 0, err
	}
	return res.ExitCode, nil
}

// containerReadiness is the last report of one container's probes.
type containerReadiness struct {
	ready  bool
	reason string
}

// instanceHealth is the monitor of one instance and what it last reported. It
// is the monitor's health.Sink.
type instanceHealth struct {
	svc    *serviceplane.Service
	health *serviceHealth
	// probed names the containers with a readiness or a startup probe, in
	// manifest order; it is empty for an instance with liveness probes only,
	// whose readiness is not reported.
	probed    []string
	graceEnds time.Time
	monitor   *health.Monitor
	cancel    context.CancelFunc
	// wake holds one element while a change waits to be reported; done is
	// closed when the reporter has ended.
	wake chan struct{}
	done chan struct{}

	// mu guards the fields below. states holds each container that has
	// reported its readiness. failed is set once one failed its startup or
	// liveness probe: the plane then hears of the failure alone.
	mu     sync.Mutex
	states map[string]containerReadiness
	failed bool
}

// end stops the monitor and waits for it and for the reporter.
func (i *instanceHealth) end() {
	i.cancel()
	i.monitor.Stop()
	<-i.done
}

// Ready implements health.Sink.
func (i *instanceHealth) Ready(container string, ready bool, reason string) {
	i.set(container, containerReadiness{ready: ready, reason: reason})
}

// Failed implements health.Sink: the instance has failed with its first
// container whose startup or liveness probe did, and is reported so until the
// plane has dealt with it (serviceHealth.failed).
func (i *instanceHealth) Failed(container, reason string) {
	i.mu.Lock()
	first := !i.failed
	i.failed = true
	i.mu.Unlock()
	if first {
		i.health.failed(i, container, fmt.Sprintf("container %q: %s", container, reason), serviceReadinessInterval)
	}
}

// set stores a container's state and wakes the reporter without waiting for
// it.
func (i *instanceHealth) set(container string, s containerReadiness) {
	i.mu.Lock()
	i.states[container] = s
	i.mu.Unlock()
	select {
	case i.wake <- struct{}{}:
	default:
	}
}

// readiness answers whether every probed container is ready, or the first
// that is not and why. known is false when there is nothing to report: the
// instance has failed, has no such container, or is within its grace and has
// given no answer.
func (i *instanceHealth) readiness() (ready bool, reason string, known bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.failed || len(i.probed) == 0 {
		return false, "", false
	}
	known = !time.Now().Before(i.graceEnds)
	for _, name := range i.probed {
		s, reported := i.states[name]
		if s.ready {
			continue
		}
		if reported {
			known = true
		} else {
			s.reason = "waiting for its probes"
		}
		if reason == "" {
			reason = fmt.Sprintf("container %q: %s", name, s.reason)
		}
	}
	if reason == "" {
		return true, "", true
	}
	return false, reason, known
}

// report tells h's plane the instance's readiness at each change and every
// interval, until ctx ends.
func (i *instanceHealth) report(ctx context.Context, h *serviceHealth, interval time.Duration) {
	defer close(i.done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-i.wake:
		case <-ticker.C:
		}
		plane := h.reportsTo()
		ready, reason, known := i.readiness()
		if plane == nil || !known || ctx.Err() != nil {
			continue
		}
		err := plane.SetReady(serviceplane.WithSlot(ctx, i.svc.Slot), i.svc.Tenant, i.svc.Name, ready, reason)
		switch {
		case err == nil, ctx.Err() != nil:
		case reportAgain(err):
		default:
			h.logger.WithError(err).Warnf("service plane: readiness of %s/%s not recorded", i.svc.Tenant, i.svc.Name)
		}
	}
}
