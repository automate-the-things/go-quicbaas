// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package fleet

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unitreport"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// Enroller produces an AgentIdentity from a daemon configuration. The
// production implementation lives in pkg/fleet/enrollment.go (Phase 3);
// tests inject a fake to exercise lifecycle transitions without talking
// to the control plane.
type Enroller interface {
	Enroll(ctx context.Context, cfg *Config) (*orchestration.AgentIdentity, error)
}

// HeartbeatSender delivers periodic liveness updates to the control plane
// orchestrator. Phase 4 swaps in the gRPC bidi-stream implementation;
// the skeleton accepts any implementation of this one-shot interface.
type HeartbeatSender interface {
	SendHeartbeat(ctx context.Context, identity *orchestration.AgentIdentity, status HeartbeatStatus) error
}

// HeartbeatStatus captures the state reported on each heartbeat tick.
type HeartbeatStatus struct {
	ActiveSessions int
	SandboxPolicy  orchestration.SandboxPolicy
	Backends       []string
	HasContainerRT bool
	SequenceNumber uint64

	// SigningAgents is the identifier of every control-plane sockets root
	// this daemon can mount a signing socket from (Config.SigningAgents),
	// re-read on every heartbeat. The control plane places a spawn that mounts
	// its signing socket only on a daemon reporting ITS identifier here.
	// Never nil on a heartbeat: an empty list reports "none reachable".
	SigningAgents []string

	// SigningRelay reports whether this daemon serves relayed signing sockets
	// (Runtime.SigningRelayEnabled), re-sent on every heartbeat so the
	// control plane's signing-relay trait follows it (go-quicbaas#1013).
	SigningRelay bool

	// Images are the container images on this host (Runtime.Images), so
	// placement sends a spawn only to a host that has its image. Nil when the
	// host has no runtime that can list them, or the listing failed this
	// time: absent, not empty, so a transient failure hides no image.
	Images []string

	// MaxConcurrentJobs is how many orchestration jobs this host declares it
	// can run at once (Config.MaxConcurrentJobs). Sent on every heartbeat so
	// the control plane's fleet capacity tracks a host being drained or added
	// with nothing to keep in step by hand; zero reports nothing, which is not
	// the same as reporting no slots. See
	// orchestration.FleetNode.MaxConcurrentJobs.
	MaxConcurrentJobs int

	// BindAddr is the daemon's reachable spawn-server address
	// ("host:port"). Sent on every heartbeat so the control plane can repair
	// the registry's Host column after a restart-driven recovery — the
	// recovery path reconstructs the registry entry from the cert
	// (which only carries a hostname) and needs the heartbeat body to
	// supply the port a dispatcher will dial for inference RPCs.
	BindAddr string

	// Devices is the host's accelerator telemetry at this heartbeat
	// (DeviceSampler), nil when the daemon samples none. The control plane
	// files it per node and costs local turns from it.
	Devices []fleetregistry.DeviceSample

	// HostMetrics is the host's CPU, load, memory and disk at this heartbeat
	// (HostMetricsSampler), nil when the daemon samples none. The control
	// plane judges the node's health from it; a node that reports none is
	// unmeasured and so unhealthy.
	HostMetrics *fleetregistry.HostMetrics

	// Units is the report of every unit the daemon supervises
	// (UnitSupervisor.Reports), nil when it supervises none. The heartbeat
	// carries as many as fit its bound, the ones that are down first.
	Units []unitreport.Report
}

// SpawnServer exposes the FleetRuntime gRPC service on the daemon's bind
// address. Phase 4 provides the concrete implementation; the skeleton
// accepts any Start/Stop lifecycle wrapper.
type SpawnServer interface {
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Addr() string
}

// ListenerBinder is a SpawnServer that binds its listener ahead of Start. The
// daemon binds before it enrolls, because the control plane dials the node's
// address while registering it (go-quicbaas#795); connections queue in the
// listen backlog until Start serves them.
type ListenerBinder interface {
	Bind(ctx context.Context) error
}

// UnitSupervisor runs the node's units; *unit.Supervisor is the
// implementation. It is an interface because units are supervised on Linux
// only and the daemon builds elsewhere too.
type UnitSupervisor interface {
	// StartAll starts every unit in dependency order.
	StartAll(ctx context.Context) error
	// Start starts one unit and returns once it is ready. It starts no other
	// unit.
	Start(ctx context.Context, name string) error
	// Stop stops one unit and returns once nothing of it runs.
	Stop(ctx context.Context, name string) error
	// Restart stops one unit and starts it again. A ctx that ends in between
	// leaves the unit stopped.
	Restart(ctx context.Context, name string) error
	// Reports returns the report of every unit, sorted by name.
	Reports() []unitreport.Report
	// Shutdown stops every unit in reverse order and refuses later starts.
	Shutdown(ctx context.Context) error
}

// Daemon is the top-level lifecycle manager for the agent runtime. It owns
// the config, the Runtime, identity, and background loops.
type Daemon struct {
	cfg         *Config
	runtime     *Runtime
	enroller    Enroller
	heartbeat   HeartbeatSender
	spawnServer SpawnServer
	units       UnitSupervisor
	devices     DeviceSampler
	hostMetrics HostMetricsSampler
	logger      interfaces.Logger

	identity atomic.Pointer[orchestration.AgentIdentity]
	state    atomic.Int32 // daemonState
	hbSeq    atomic.Uint64

	startOnce sync.Once
	stopOnce  sync.Once
	failOnce  sync.Once
	stopCh    chan struct{}
	wg        sync.WaitGroup
	runErr    atomic.Pointer[error]
}

// daemonState reports the daemon's lifecycle phase. Monotonically
// increasing except on explicit reset via a fresh NewDaemon call.
type daemonState int32

const (
	stateNew daemonState = iota
	stateEnrolling
	stateRunning
	stateDraining
	stateStopped
	stateFailed
)

// State returns a human-readable lifecycle label. Public for diagnostic
// and status endpoints.
func (d *Daemon) State() string {
	switch daemonState(d.state.Load()) {
	case stateNew:
		return "new"
	case stateEnrolling:
		return "enrolling"
	case stateRunning:
		return "running"
	case stateDraining:
		return "draining"
	case stateStopped:
		return "stopped"
	case stateFailed:
		return "failed"
	default:
		return "unknown"
	}
}

// DaemonDeps injects production dependencies into NewDaemon. In tests this
// can be populated with fakes for each interface.
type DaemonDeps struct {
	Runtime     *Runtime
	Enroller    Enroller
	Heartbeat   HeartbeatSender
	SpawnServer SpawnServer
	Logger      interfaces.Logger

	// Units supervises the node's units. The daemon owns it: Start starts
	// its units ahead of the spawn server, and Stop shuts it down after the
	// spawn server. Optional: nil runs no units.
	Units UnitSupervisor

	// Devices samples the host's accelerators on each heartbeat. Optional:
	// nil sends no device telemetry, and the control plane estimates this
	// host's local turns from configured draws.
	Devices DeviceSampler

	// HostMetrics samples the host's CPU, load, memory and disk on each
	// heartbeat. Optional: nil sends none, and the control plane judges this
	// node unmeasured and so unhealthy.
	HostMetrics HostMetricsSampler
}

// NewDaemon constructs a daemon from validated config plus its dependencies.
func NewDaemon(cfg *Config, deps DaemonDeps) (*Daemon, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if deps.Runtime == nil {
		return nil, ErrDaemonNoRuntime
	}
	if deps.Enroller == nil {
		return nil, ErrDaemonNoEnroller
	}
	if deps.SpawnServer == nil {
		return nil, ErrDaemonNoSpawnServer
	}
	if deps.Logger == nil {
		return nil, ErrDaemonNoLogger
	}
	if err := EnsureWorkDir(cfg.WorkDir); err != nil {
		return nil, err
	}
	return &Daemon{
		cfg:         cfg,
		runtime:     deps.Runtime,
		enroller:    deps.Enroller,
		heartbeat:   deps.Heartbeat,
		spawnServer: deps.SpawnServer,
		units:       deps.Units,
		devices:     deps.Devices,
		hostMetrics: deps.HostMetrics,
		logger:      deps.Logger,
		stopCh:      make(chan struct{}),
	}, nil
}

// Start brings the daemon online: enroll → start spawn server → launch
// heartbeat loop. Returns once the daemon is running (background loops
// continue until Stop is called).
func (d *Daemon) Start(ctx context.Context) error {
	var startErr error
	d.startOnce.Do(func() {
		d.state.Store(int32(stateEnrolling))
		d.logger.Infof("fleet node daemon enrolling with server=%s tenant=%s",
			d.cfg.ServerAddr, d.cfg.TenantID)

		if binder, ok := d.spawnServer.(ListenerBinder); ok {
			if err := binder.Bind(ctx); err != nil {
				d.state.Store(int32(stateFailed))
				d.recordRunErr(&OpError{Op: "spawn server", Cause: err})
				startErr = err
				return
			}
		}

		identity, err := d.enrollWithRetry(ctx)
		if err != nil {
			d.state.Store(int32(stateFailed))
			d.recordRunErr(&OpError{Op: "enrollment", Cause: err})
			startErr = err
			return
		}
		d.identity.Store(identity)

		// BEFORE THE SPAWN SERVER ACCEPTS ANYTHING. A sweep claims containers
		// by this daemon's owner label, and once this daemon has spawned one
		// of its own the two are indistinguishable — so the one safe moment
		// is while it holds none. A sweep that cannot be completed is a
		// startup failure for the reason go-quicbaas#676 gives: an orphan
		// that survives its sweep accumulates without bound.
		sweep, sweepErr := d.runtime.SweepOrphanContainers(ctx)
		if sweepErr != nil {
			d.state.Store(int32(stateFailed))
			d.recordRunErr(&OpError{Op: "container sweep", Cause: sweepErr})
			startErr = sweepErr
			return
		}
		if len(sweep.Removed) > 0 {
			d.logger.Infof("fleet node daemon: swept %d orphaned worker container(s) left by a previous run",
				len(sweep.Removed))
		}
		// AND, ONCE, THE OWNERS AN EARLIER QUICBAASD RAN CONTAINERS UNDER
		// (Config.LegacyContainerOwners). They are not this daemon's, so a
		// failure is logged and startup goes on.
		d.runtime.SweepLegacyContainers(ctx, d.cfg.LegacyContainerOwners)
		// AND THE RUNNING REAPER, started once the daemon is running: the
		// sweep above covers a daemon that died, the reaper a container that
		// came loose from its session while the daemon kept running.
		reaper, reapErr := d.runtime.ContainerReaper(orchestration.DefaultContainerReapGrace)
		if reapErr != nil {
			d.state.Store(int32(stateFailed))
			d.recordRunErr(&OpError{Op: "container reaper", Cause: reapErr})
			startErr = reapErr
			return
		}
		// AND THEIR SPEC DIRECTORIES, which hold a forge token each and which
		// no Close will release now that their sessions are gone.
		specs, specErr := d.runtime.SweepOrphanWorkspaceSpecs()
		if specErr != nil {
			d.state.Store(int32(stateFailed))
			d.recordRunErr(&OpError{Op: "workspace spec sweep", Cause: specErr})
			startErr = specErr
			return
		}
		if len(specs) > 0 {
			d.logger.Infof("fleet node daemon: removed %d workspace spec(s) a previous run left behind", len(specs))
		}
		// AND THE RELAYED SIGNING SOCKETS a killed predecessor left bound,
		// after refusing a sockets root no socket could be bound under
		// (go-quicbaas#1013). A root that cannot be vouched for is a startup
		// failure, as the control plane's own is.
		relays, relayErr := d.runtime.PrepareSigningRelayRoot()
		if relayErr != nil {
			d.state.Store(int32(stateFailed))
			d.recordRunErr(&OpError{Op: "signing relay sockets root", Cause: relayErr})
			startErr = relayErr
			return
		}
		if len(relays.Removed) > 0 {
			d.logger.Infof("fleet node daemon: swept %d orphaned signing relay socket(s) under %s", len(relays.Removed), relays.Root)
		}

		// WHAT IS LEFT OF THE PREVIOUS RUN'S SESSIONS IS THEIR RECORDS. They are
		// read before the spawn server accepts anything and reported once the
		// connection to the control plane is up. A record that cannot be read
		// costs its own report, not the start.
		lost, lostErr := d.runtime.FindSessionsLostToRestart(ctx)
		if lostErr != nil {
			d.logger.Errorf("fleet node daemon: some session records could not be read: %v", lostErr)
		}
		if lost > 0 {
			d.logger.Infof("fleet node daemon: %d session(s) of a previous run lost their process", lost)
		}

		if d.units != nil {
			d.wg.Add(1)
			go d.startUnits()
		}

		if err := d.spawnServer.Start(ctx); err != nil {
			d.state.Store(int32(stateFailed))
			d.recordRunErr(&OpError{Op: "spawn server", Cause: err})
			// The units would outlive a daemon that never ran. ctx may be
			// what ended the start, so it does not bound their stop.
			startErr = errors.Join(err, d.stopUnits(context.WithoutCancel(ctx)))
			return
		}

		// Image warmup is best-effort: air-gapped deployments can run with
		// pre-loaded images and any pull errors are logged, not fatal.
		if prepErr := d.runtime.PrepareImages(ctx, d.cfg.AutoPull); prepErr != nil {
			d.logger.Warnf("fleet node daemon image prepare: %v", prepErr)
		}

		d.state.Store(int32(stateRunning))
		d.logger.Infof("fleet node daemon running at %s (sandbox policy=%s)",
			d.spawnServer.Addr(), d.runtime.SandboxResolver().Policy().String())

		if d.heartbeat != nil {
			d.wg.Add(1)
			go d.heartbeatLoop()
		}

		if reaper != nil {
			d.wg.Add(1)
			go d.containerReapLoop(reaper)
		}
	})
	return startErr
}

// startUnits starts the node's units in dependency order. The spawn server
// and the heartbeat do not wait for it: a unit that crashes through its
// restart budget would otherwise keep the whole node unreachable meanwhile. A
// unit that does not start is logged and stays with the supervisor.
func (d *Daemon) startUnits() {
	defer d.wg.Done()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-d.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := d.units.StartAll(ctx); err != nil && ctx.Err() == nil {
		d.logger.Errorf("fleet node daemon: start units: %v", err)
	}
}

// stopUnits stops every unit, dependents before their dependencies, and
// refuses any later start. It has a shutdown grace of its own, so a spawn
// server that used all of its grace leaves the units theirs.
func (d *Daemon) stopUnits(ctx context.Context) error {
	if d.units == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, d.cfg.EffectiveShutdownGrace())
	defer cancel()
	if err := d.units.Shutdown(ctx); err != nil {
		d.logger.Errorf("fleet node daemon: stop units: %v", err)
		return &OpError{Op: "stop units", Cause: err}
	}
	return nil
}

// containerReapLoop runs the container reaper on its interval until Stop.
func (d *Daemon) containerReapLoop(reaper *orchestration.ContainerReaper) {
	defer d.wg.Done()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-d.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	ticker := time.NewTicker(orchestration.DefaultContainerReapInterval)
	defer ticker.Stop()
	reaper.Run(ctx, ticker.C, func(sweep orchestration.ContainerSweep, err error) {
		if err != nil && ctx.Err() == nil {
			d.logger.Warnf("fleet node daemon: container reap: %v", err)
		}
		if len(sweep.Removed) > 0 {
			d.logger.Infof("fleet node daemon: reaped %d worker container(s) no live session held", len(sweep.Removed))
		}
	})
}

// enrollWithRetry drives the enrollment attempt loop.
//
// A TRANSIENT failure means the control plane is not reachable yet, which
// is routine when an agent host boots ahead of its server or the server is
// restarting. The daemon waits it out with capped exponential backoff for
// as long as ctx lives, logging every wait so the journal shows a daemon
// that is waiting rather than one that is wedged. There is deliberately no
// attempt budget: a daemon that gave up would only be restarted by its
// supervisor straight back into the same wait, with the backoff reset.
//
// A TERMINAL failure returns immediately so the process exits and the unit
// lands in failed, where monitoring can see it. See enroll_retry.go for
// which failures fall in which class and why.
func (d *Daemon) enrollWithRetry(ctx context.Context) (*orchestration.AgentIdentity, error) {
	backoff := enrollBackoff{
		base: d.cfg.EffectiveEnrollRetryBase(),
		max:  d.cfg.EffectiveEnrollRetryMax(),
	}
	for attempt := 1; ; attempt++ {
		identity, err := d.enroller.Enroll(ctx, d.cfg)
		if err == nil {
			if attempt > 1 {
				d.logger.Infof("fleet node daemon enrolled on attempt %d", attempt)
			}
			return identity, nil
		}

		class, reason := classifyEnrollment(err)
		if class != EnrollmentTransient {
			return nil, &EnrollmentTerminalError{Reason: reason, Cause: err}
		}

		// Check cancellation before arming the timer so an already-dead
		// context ends the loop deterministically rather than racing a
		// short backoff window in the select below.
		select {
		case <-ctx.Done():
			return nil, &EnrollmentAbandonedError{Attempts: attempt, Cause: ctx.Err(), Last: err}
		default:
		}

		wait, jitterErr := backoff.delay(attempt)
		if jitterErr != nil {
			// The schedule still caps and still makes progress; it has
			// only lost the jitter that keeps a whole fleet from
			// retrying in lockstep. Report it and wait the full window.
			d.logger.Warnf("fleet node daemon enrollment backoff: %v; waiting the full window", jitterErr)
		}
		d.logger.Infof(
			"fleet node daemon enrollment attempt %d failed, class=%s (%s); retrying in %s: %v",
			attempt, class, reason, wait, err)

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, &EnrollmentAbandonedError{Attempts: attempt, Cause: ctx.Err(), Last: err}
		case <-timer.C:
		}
	}
}

// Stop drains in-flight work and tears down background loops. Safe to
// call multiple times; only the first invocation performs the teardown.
func (d *Daemon) Stop(ctx context.Context) error {
	var stopErr error
	d.stopOnce.Do(func() {
		if cur := daemonState(d.state.Load()); cur == stateNew {
			d.state.Store(int32(stateStopped))
			return
		}
		d.state.Store(int32(stateDraining))
		// signalReregisterFailure may have already closed stopCh; the
		// failOnce gate makes that a single-shot close, so we only do
		// it here when the loop has not yet been signalled.
		d.failOnce.Do(func() {
			close(d.stopCh)
		})

		drainCtx, cancel := context.WithTimeout(ctx, d.cfg.EffectiveShutdownGrace())
		defer cancel()

		if err := d.spawnServer.Stop(drainCtx); err != nil {
			d.logger.Warnf("fleet node daemon spawn server stop: %v", err)
			stopErr = err
		}
		// After the spawn server, so no request reaches a node whose units
		// are going away.
		stopErr = errors.Join(stopErr, d.stopUnits(ctx))

		d.wg.Wait()
		d.state.Store(int32(stateStopped))
		d.logger.Infof("fleet node daemon stopped")
	})
	return stopErr
}

// Identity returns the current AgentIdentity, or nil before enrollment
// completes. Safe for concurrent callers.
func (d *Daemon) Identity() *orchestration.AgentIdentity {
	return d.identity.Load()
}

// Runtime exposes the internal runtime for wiring (e.g., the spawn server
// calls Daemon.Runtime().Spawn).
func (d *Daemon) Runtime() *Runtime {
	return d.runtime
}

// Config returns the immutable daemon configuration.
func (d *Daemon) Config() *Config {
	return d.cfg
}

// RunError returns the terminal run error, or nil if the daemon is healthy
// or was stopped cleanly.
func (d *Daemon) RunError() error {
	if p := d.runErr.Load(); p != nil {
		return *p
	}
	return nil
}

// heartbeatLoop delivers periodic liveness updates. Exits when stopCh is
// closed. Transient send failures are logged and retried on the next tick.
func (d *Daemon) heartbeatLoop() {
	defer d.wg.Done()
	interval := d.cfg.EffectiveHeartbeat()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-d.stopCh:
			return
		case <-ticker.C:
			d.sendHeartbeat(context.Background())
		}
	}
}

func (d *Daemon) sendHeartbeat(ctx context.Context) {
	identity := d.identity.Load()
	if identity == nil {
		return
	}
	status := HeartbeatStatus{
		SandboxPolicy:     d.runtime.SandboxResolver().Policy(),
		Backends:          d.runtime.Backends(),
		HasContainerRT:    d.runtime.SandboxResolver().HasContainerRuntime(),
		MaxConcurrentJobs: d.cfg.MaxConcurrentJobs,
		SigningAgents:     d.cfg.SigningAgents(),
		SigningRelay:      d.runtime.SigningRelayEnabled(),
		Images:            d.runtime.Images(ctx),
		SequenceNumber:    d.hbSeq.Add(1),
		BindAddr:          d.dialAddr(),
	}
	if d.devices != nil {
		status.Devices = d.devices.Sample(ctx)
	}
	if d.hostMetrics != nil {
		status.HostMetrics = d.hostMetrics.Sample(ctx)
	}
	if d.units != nil {
		status.Units = d.units.Reports()
	}
	if err := d.heartbeat.SendHeartbeat(ctx, identity, status); err != nil {
		d.logger.Warnf("fleet node daemon heartbeat (seq=%d): %v", status.SequenceNumber, err)
		// Terminal re-register failure → record + signal the loop to
		// exit so systemd restarts the unit from a fresh process state.
		// All other errors are transient; the next tick retries.
		if errors.Is(err, ErrNodeReRegisterFailed) {
			d.signalReregisterFailure(err)
		}
	}
}

// dialAddr is the address the heartbeat reports for the control plane to
// dial: the advertised address when one is configured, which a control plane
// that lost its registry re-publishes the node under, else the bound one.
func (d *Daemon) dialAddr() string {
	if advertise := strings.TrimSpace(d.cfg.AdvertiseAddr); advertise != "" {
		return advertise
	}
	return d.spawnServer.Addr()
}

// signalReregisterFailure asks the heartbeatLoop to exit cleanly. Uses
// a dedicated sync.Once so the close-of-stopCh is idempotent, and so a
// follow-up Stop() call still gets to run the spawn-server teardown
// (Stop's own stopOnce stays intact). State transitions to "failed"
// for diagnostic visibility — operators see the daemon entered the
// terminal state from the run-error path, not a clean stop.
func (d *Daemon) signalReregisterFailure(err error) {
	signalled := false
	d.failOnce.Do(func() {
		// The failed state goes in before the run error (#2327): a
		// reader that sees RunError() non-nil must read State()=="failed".
		d.state.Store(int32(stateFailed))
		d.recordRunErr(err)
		close(d.stopCh)
		signalled = true
	})
	if !signalled {
		// Stop already closed stopCh; keep the error visible in RunError.
		d.recordRunErr(err)
	}
}

func (d *Daemon) recordRunErr(err error) {
	d.runErr.Store(&err)
}

// EnsureWorkDir creates the daemon's work directory tree with 0700
// permissions. Existing directories are left alone.
func EnsureWorkDir(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return &OpError{Op: "agent: resolve work dir", Cause: err}
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return &OpError{Op: "agent: create work dir", Cause: err}
	}
	return nil
}

// Daemon error sentinels.
var (
	ErrDaemonNoRuntime     = errors.New("agent: daemon requires a Runtime")
	ErrDaemonNoEnroller    = errors.New("agent: daemon requires an Enroller")
	ErrDaemonNoSpawnServer = errors.New("agent: daemon requires a SpawnServer")
	ErrDaemonNoLogger      = errors.New("agent: daemon requires a logger")
)
