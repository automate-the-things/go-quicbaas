// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package health

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// Sink receives a monitor's reports. Only transitions are reported, never
// single runs. The reports of one container come one at a time and in order;
// those of two containers can come at the same time. A container's probes wait
// while the sink handles a report of that container. A sink must not call the
// monitor's Stop from inside a report: Stop waits for the report to return.
type Sink interface {
	// Ready reports that container became ready, with an empty reason, or
	// that it is not ready, with the probe and its last error. A container
	// that has yet to be ready is reported once its readiness probe reaches
	// its failure threshold, so a monitor started over a running instance
	// corrects what an earlier one reported.
	Ready(container string, ready bool, reason string)
	// Failed reports that container's startup or liveness probe failed, with
	// the probe and its last error.
	Failed(container, reason string)
}

// Config is what a Monitor runs with.
type Config struct {
	// Containers are the containers of the instance's manifest. One that sets
	// no probe is not monitored.
	Containers []serviceplane.Container
	// Execer runs the commands of exec probes; required when there is one.
	Execer Execer
	// Address answers the host:port at which the named port of the manifest
	// is reached; required for an httpGet or a tcpSocket probe.
	Address func(port string) (string, error)
	// Sink receives the reports; required.
	Sink Sink
}

// Monitor runs the probes of one service instance, one loop per container
// probe, and reports their transitions to its Sink.
type Monitor struct {
	containers []*container
	loops      sync.WaitGroup

	// mu guards the fields below. It is not held while a loop runs or ends.
	mu      sync.Mutex
	started bool
	stopped bool
	cancel  context.CancelFunc
}

// NewMonitor builds the monitor of one instance and every handler it runs, so
// that a gap is found before anything runs. It answers ErrConfig, with the
// container and the probe, for a probe it cannot run.
func NewMonitor(cfg Config) (*Monitor, error) {
	if cfg.Sink == nil {
		return nil, fmt.Errorf("%w: no Sink", ErrConfig)
	}
	m := &Monitor{}
	for i := range cfg.Containers {
		from := &cfg.Containers[i]
		c := &container{name: from.Name, sink: cfg.Sink, reporting: make(chan struct{}, 1)}
		for _, p := range []struct {
			kind string
			from *serviceplane.Probe
			to   **probe
		}{
			{"startup probe", from.StartupProbe, &c.startup},
			{"liveness probe", from.LivenessProbe, &c.liveness},
			{"readiness probe", from.ReadinessProbe, &c.readiness},
		} {
			if p.from == nil {
				continue
			}
			built, err := newProbe(cfg, from.Name, p.kind, p.from)
			if err != nil {
				return nil, fmt.Errorf("%w: container %q: %s: %w", ErrConfig, from.Name, p.kind, err)
			}
			*p.to = built
		}
		if c.startup != nil || c.liveness != nil || c.readiness != nil {
			m.containers = append(m.containers, c)
		}
	}
	return m, nil
}

// Start starts the loops and returns. They run until Stop is called or ctx
// ends. A monitor starts once: a second Start, or a Start after Stop, answers
// ErrConfig.
func (m *Monitor) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.stopped:
		return fmt.Errorf("%w: the monitor is stopped", ErrConfig)
	case m.started:
		return fmt.Errorf("%w: the monitor is already started", ErrConfig)
	}
	m.started = true
	ctx, m.cancel = context.WithCancel(ctx)
	started := time.Now()
	for _, c := range m.containers {
		m.loops.Go(func() { c.run(ctx, started) })
	}
	return nil
}

// Stop ends every loop, cancels the runs in progress and waits for them; the
// sink is not called after Stop returns. It waits for a sink call in progress,
// so a sink must not call Stop from inside a report. Stop is safe to call
// twice, and before Start.
func (m *Monitor) Stop() {
	m.mu.Lock()
	m.stopped = true
	cancel := m.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.loops.Wait()
}

// container is one monitored container. A probe it does not set is nil.
type container struct {
	name                         string
	sink                         Sink
	startup, liveness, readiness *probe
	// reporting holds one element while the sink handles a report of this
	// container. It is a channel, not a mutex, so that a loop waiting for its
	// turn gives up when the monitor stops.
	reporting chan struct{}
}

// run runs the container's probes until ctx ends or its startup probe fails.
func (c *container) run(ctx context.Context, started time.Time) {
	if c.startup != nil && !c.runStartup(ctx, started) {
		return
	}
	var loops sync.WaitGroup
	if c.liveness != nil {
		loops.Go(func() { c.runLiveness(ctx, started) })
	}
	if c.readiness != nil {
		loops.Go(func() { c.runReadiness(ctx, started) })
	}
	loops.Wait()
}

// runStartup runs the startup probe until it succeeds, fails or ctx ends, and
// answers whether it succeeded. A container without a readiness probe is
// ready once it has started.
func (c *container) runStartup(ctx context.Context, started time.Time) bool {
	p := c.startup
	succeeded := false
	var n tally
	p.loop(ctx, started, func(err error) bool {
		n.add(err)
		switch {
		case n.successes >= p.successThreshold:
			succeeded = true
			if c.readiness == nil {
				c.report(ctx, func() { c.sink.Ready(c.name, true, "") })
			}
			return false
		case n.failures >= p.failureThreshold:
			c.report(ctx, func() { c.sink.Failed(c.name, p.reason(err)) })
			return false
		}
		return true
	})
	return succeeded
}

// runLiveness runs the liveness probe until ctx ends. The container starts as
// live; a failed one can fail again only after it has recovered.
func (c *container) runLiveness(ctx context.Context, started time.Time) {
	p := c.liveness
	live := true
	var n tally
	p.loop(ctx, started, func(err error) bool {
		n.add(err)
		switch {
		case live && n.failures >= p.failureThreshold:
			live = false
			c.report(ctx, func() { c.sink.Failed(c.name, p.reason(err)) })
		case !live && n.successes >= p.successThreshold:
			live = true
		}
		return true
	})
}

// runReadiness runs the readiness probe until ctx ends. The container starts
// as neither ready nor not ready: the first threshold reached is a report.
func (c *container) runReadiness(ctx context.Context, started time.Time) {
	p := c.readiness
	ready, known := false, false
	var n tally
	p.loop(ctx, started, func(err error) bool {
		n.add(err)
		switch {
		case !ready && n.successes >= p.successThreshold:
			ready, known = true, true
			c.report(ctx, func() { c.sink.Ready(c.name, true, "") })
		case (ready || !known) && n.failures >= p.failureThreshold:
			ready, known = false, true
			c.report(ctx, func() { c.sink.Ready(c.name, false, p.reason(err)) })
		}
		return true
	})
}

// report makes one call of the sink, after any other report of the container
// has returned. It makes none once ctx has ended.
func (c *container) report(ctx context.Context, call func()) {
	select {
	case c.reporting <- struct{}{}:
	case <-ctx.Done():
		return
	}
	defer func() { <-c.reporting }()
	if ctx.Err() == nil {
		call()
	}
}

// tally counts the results in a row of one probe.
type tally struct {
	failures, successes int
}

// add counts one result; it ends the row of the other kind.
func (n *tally) add(err error) {
	if err != nil {
		n.failures++
		n.successes = 0
		return
	}
	n.successes++
	n.failures = 0
}

// probe is one probe of a container, built and timed.
type probe struct {
	// kind names the probe in a reason.
	kind                               string
	handler                            Handler
	initialDelay, period, timeout      time.Duration
	failureThreshold, successThreshold int
}

// newProbe builds the probe that from describes, of the container named
// container.
func newProbe(cfg Config, container, kind string, from *serviceplane.Probe) (*probe, error) {
	handler, err := newHandler(cfg, container, from)
	if err != nil {
		return nil, err
	}
	p := &probe{
		kind:             kind,
		handler:          handler,
		initialDelay:     seconds(from.InitialDelayOrDefault()),
		period:           seconds(from.PeriodOrDefault()),
		timeout:          seconds(from.TimeoutOrDefault()),
		failureThreshold: from.FailureThresholdOrDefault(),
		successThreshold: from.SuccessThresholdOrDefault(),
	}
	// A valid manifest has none of these; a ticker panics on such a period.
	if p.initialDelay < 0 || p.period <= 0 || p.timeout <= 0 || p.failureThreshold < 1 || p.successThreshold < 1 {
		return nil, errors.New("a timing is out of range")
	}
	return p, nil
}

// newHandler builds the handler that from sets.
func newHandler(cfg Config, container string, from *serviceplane.Probe) (Handler, error) {
	switch {
	case from.Exec != nil:
		if cfg.Execer == nil {
			return nil, errors.New("exec: no Execer")
		}
		return &ExecHandler{Execer: cfg.Execer, Container: container, Command: slices.Clone(from.Exec.Command)}, nil
	case from.HTTPGet != nil:
		address, err := addressOf(cfg, from.HTTPGet.Port)
		if err != nil {
			return nil, fmt.Errorf("httpGet: %w", err)
		}
		return &HTTPGetHandler{Address: address, Path: from.HTTPGet.Path}, nil
	case from.TCPSocket != nil:
		address, err := addressOf(cfg, from.TCPSocket.Port)
		if err != nil {
			return nil, fmt.Errorf("tcpSocket: %w", err)
		}
		return &TCPSocketHandler{Address: address}, nil
	default:
		return nil, errors.New("no handler is set")
	}
}

// addressOf is the host:port of the port named port.
func addressOf(cfg Config, port string) (string, error) {
	if cfg.Address == nil {
		return "", errors.New("no Address")
	}
	address, err := cfg.Address(port)
	if err != nil {
		return "", fmt.Errorf("the address of port %q: %w", port, err)
	}
	if address == "" {
		return "", fmt.Errorf("port %q has no address", port)
	}
	return address, nil
}

// seconds is n seconds, or the longest duration when n seconds is longer: a
// manifest bounds its timings only from below.
func seconds(n int) time.Duration {
	if int64(n) > int64(math.MaxInt64/time.Second) {
		return math.MaxInt64
	}
	return time.Duration(n) * time.Second
}

// loop runs the probe until ctx ends or observe answers false. The first run
// comes when the initial delay, counted from started, has passed; the later
// ones come every period, and never while one is in progress. observe receives
// the result of each run that the end of ctx did not cut short.
func (p *probe) loop(ctx context.Context, started time.Time, observe func(err error) bool) {
	delay := time.NewTimer(time.Until(started.Add(p.initialDelay)))
	defer delay.Stop()
	select {
	case <-delay.C:
	case <-ctx.Done():
		return
	}
	ticks := time.NewTicker(p.period)
	defer ticks.Stop()
	// A tick and the end of ctx can come together, and select takes either.
	for ctx.Err() == nil {
		err := p.runOnce(ctx)
		if ctx.Err() != nil || !observe(err) {
			return
		}
		select {
		case <-ticks.C:
		case <-ctx.Done():
			return
		}
	}
}

// runOnce runs the handler once, bounded by the timeout. A run that reaches
// the timeout has failed, whatever the handler answered.
func (p *probe) runOnce(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	if err := p.handler.Check(ctx); err != nil {
		return err
	}
	return ctx.Err()
}

// reason is the reason of a report that err, the last failure, led to.
func (p *probe) reason(err error) string {
	return p.kind + ": " + err.Error()
}
