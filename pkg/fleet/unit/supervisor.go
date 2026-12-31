package unit

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"
)

// The supervisor's defaults, used for every Config field left zero and, per
// unit, for every Definition field left zero.
const (
	// DefaultReadyTimeout bounds the wait for a unit's READY=1.
	DefaultReadyTimeout = 10 * time.Second
	// DefaultStopTimeout is how long a unit has to exit after SIGTERM before
	// it is killed.
	DefaultStopTimeout = 10 * time.Second
	// DefaultRestartBackoff is the delay before the first restart.
	DefaultRestartBackoff = 500 * time.Millisecond
	// DefaultRestartBackoffMax is the most the restart delay doubles to.
	DefaultRestartBackoffMax = 30 * time.Second
	// DefaultRestartBudget is how many restarts DefaultRestartWindow allows.
	DefaultRestartBudget = 5
	// DefaultRestartWindow is the window the restart budget counts over.
	DefaultRestartWindow = 5 * time.Minute
)

// Clock is the supervisor's time source; tests inject one.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time                         { return time.Now() }
func (systemClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Config configures a Supervisor.
type Config struct {
	// Units are the units the node begins with, in the order they are listed;
	// Add and Remove change them while the supervisor runs.
	Units []Definition
	// ReadyTimeout bounds the wait for a launched unit's READY=1; a unit
	// that does not report ready in time is stopped and counted as a crash.
	// A ReadyOnStart unit is not waited for.
	ReadyTimeout time.Duration
	// StopTimeout is how long a unit has to exit after SIGTERM before it is
	// sent SIGKILL, and how long its exit hook has to return.
	StopTimeout time.Duration
	// RestartBackoff, RestartBackoffMax, RestartBudget and RestartWindow are
	// the defaults of a unit that sets none of its own.
	RestartBackoff, RestartBackoffMax time.Duration
	RestartBudget                     int
	RestartWindow                     time.Duration
	// WatchdogInterval is the watchdog of a unit that sets none of its own;
	// zero means such a unit has no watchdog. It does not apply to a
	// ReadyOnStart unit, which does not notify.
	WatchdogInterval time.Duration
	// Clock is the time source; nil means the system clock.
	Clock Clock
	// Logger receives the supervisor's log; nil means slog.Default().
	Logger *slog.Logger
	// Launcher starts the units that name no class; nil means an
	// ExecLauncher.
	Launcher Launcher
	// Launchers starts the units of each class, by Definition.Class. A unit
	// of a class that has no launcher here is refused with a NoLauncherError.
	Launchers map[string]Launcher
	// ExitHook runs after each launch of a unit has ended, before the unit is
	// launched again; nil means none.
	ExitHook ExitHook
	// Cgroups places each unit in its own leaf; nil disables placement.
	Cgroups *CgroupManager
	// RuntimeDir holds the units' notify sockets; empty means a fresh
	// directory under the system temporary directory.
	RuntimeDir string
}

func (c Config) withDefaults() Config {
	if c.Launcher == nil {
		c.Launcher = &ExecLauncher{}
	}
	c.Launchers = maps.Clone(c.Launchers)
	if c.ReadyTimeout == 0 {
		c.ReadyTimeout = DefaultReadyTimeout
	}
	if c.StopTimeout == 0 {
		c.StopTimeout = DefaultStopTimeout
	}
	if c.RestartBackoff == 0 {
		c.RestartBackoff = DefaultRestartBackoff
	}
	if c.RestartBackoffMax == 0 {
		c.RestartBackoffMax = DefaultRestartBackoffMax
	}
	if c.RestartBudget == 0 {
		c.RestartBudget = DefaultRestartBudget
	}
	if c.RestartWindow == 0 {
		c.RestartWindow = DefaultRestartWindow
	}
	if c.Clock == nil {
		c.Clock = systemClock{}
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	return c
}

// launcher returns the launcher of a unit class, nil when it has none.
func (c Config) launcher(class string) Launcher {
	if class == "" {
		return c.Launcher
	}
	return c.Launchers[class]
}

// order checks defs as the units of one node and returns their names in
// start order (Order).
func (c Config) order(defs []Definition) ([]string, error) {
	if err := validateUnits(defs); err != nil {
		return nil, err
	}
	for _, def := range defs {
		if c.launcher(def.Class) == nil {
			return nil, &NoLauncherError{Unit: def.Name, Class: def.Class}
		}
	}
	return Order(defs)
}

// resolve fills a definition's zero supervision fields from the config. The
// result shares no slice with def, which stays the caller's.
func (c Config) resolve(def Definition) Definition {
	def.Args, def.Env, def.After = slices.Clone(def.Args), slices.Clone(def.Env), slices.Clone(def.After)
	if def.RestartBackoff == 0 {
		def.RestartBackoff = c.RestartBackoff
	}
	if def.RestartBackoffMax == 0 {
		def.RestartBackoffMax = c.RestartBackoffMax
	}
	if def.RestartBackoffMax < def.RestartBackoff {
		def.RestartBackoffMax = def.RestartBackoff
	}
	if def.RestartBudget == 0 {
		def.RestartBudget = c.RestartBudget
	}
	if def.RestartWindow == 0 {
		def.RestartWindow = c.RestartWindow
	}
	if def.Watchdog == 0 && def.Readiness != ReadyOnStart {
		def.Watchdog = c.WatchdogInterval
	}
	return def
}

// State is where a unit is in its life.
type State int

const (
	// Stopped is a unit that is not running and is not to be restarted.
	Stopped State = iota
	// Starting is a unit that is not ready: its process is starting, or its
	// last one is being ended before the next launch.
	Starting
	// Running is a unit that is ready: it has sent READY=1, or its process
	// runs and its Readiness is ReadyOnStart.
	Running
	// Backoff is a unit waiting to be restarted after a crash.
	Backoff
	// Exhausted is a unit that crashed more often than its restart budget
	// allows and is left down.
	Exhausted
	// Failed is a unit whose teardown failed: part of it may still run, so
	// it is left down and not reported stopped. Its next Start clears the
	// leaf first.
	Failed
)

func (s State) String() string {
	switch s {
	case Stopped:
		return "stopped"
	case Starting:
		return "starting"
	case Running:
		return "running"
	case Backoff:
		return "backoff"
	case Exhausted:
		return "exhausted"
	case Failed:
		return "failed"
	}
	return "unknown"
}

// leftDown reports a state the supervisor leaves a unit in after a failure,
// with the failure recorded.
func (s State) leftDown() bool { return s == Exhausted || s == Failed }

// supervised is one unit's supervision state, guarded by Supervisor.mu.
type supervised struct {
	def      Definition
	state    State
	pid      int
	failure  error
	restarts []time.Time
	backoff  time.Duration
	// upSince is when the current process reported ready; zero when down.
	upSince time.Time
	// lastExit is how the last launch ended, nil when none has; relaunches
	// counts the launches the supervisor made by itself, and hookErr is how
	// the last exit hook failed, nil when it did not (Report).
	lastExit   *Exit
	relaunches int
	hookErr    error
	// changed is closed and replaced on every state change, so a Start can
	// wait for the current launch to report ready across the run's
	// automatic restarts; a run is one Start until the next Stop or
	// exhaustion.
	changed chan struct{}
	cancel  context.CancelFunc
	done    chan struct{}
	// stopping is set by Stop on the current run: a Start waits for that run
	// to end and launches a new one instead of joining it.
	stopping bool
	// removing counts the Remove calls in progress; it stays above zero once
	// the unit is removed, so no Start begins a run of it.
	removing int
	// socket is the notify socket of the running process, nil when none.
	socket *NotifySocket
}

// Supervisor runs the units of one node: it starts each in dependency order,
// restarts it with backoff when it crashes or misses its watchdog, leaves it
// down once its restart budget is spent, and adds, removes, stops, starts or
// restarts one unit at a time.
type Supervisor struct {
	cfg Config

	mu sync.Mutex
	// defs are the units in the order they were listed or added; order is
	// their start order, or orderErr why they have none. order is replaced,
	// never changed in place.
	defs     []Definition
	order    []string
	orderErr error
	units    map[string]*supervised
	// hooks are the exit hooks that have not returned, by unit name; each
	// channel is closed when its hook returns.
	hooks    map[string]chan struct{}
	stopped  bool
	dirReady bool
	dirErr   error
}

// New returns a supervisor for cfg.Units. An invalid or repeated unit name
// (ValidateName), a class without a launcher, a dependency cycle or an unknown
// dependency is reported by every Start.
func New(cfg Config) *Supervisor {
	cfg = cfg.withDefaults()
	s := &Supervisor{cfg: cfg, units: make(map[string]*supervised, len(cfg.Units)), hooks: map[string]chan struct{}{}}
	for _, def := range cfg.Units {
		def = cfg.resolve(def)
		s.defs = append(s.defs, def)
		if _, dup := s.units[def.Name]; !dup {
			s.units[def.Name] = &supervised{def: def, changed: make(chan struct{})}
		}
	}
	s.order, s.orderErr = cfg.order(s.defs)
	return s
}

// Add adds one unit to the node, stopped; Start starts it. The start order is
// computed again, and a definition the node cannot take (a name that is
// invalid or in use, a class without a launcher, an unknown dependency or one
// being removed, a dependency cycle) is refused and changes nothing. No other
// unit is touched.
func (s *Supervisor) Add(def Definition) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return &SupervisorStoppedError{}
	}
	def = s.cfg.resolve(def)
	defs := append(slices.Clone(s.defs), def)
	order, err := s.cfg.order(defs)
	if err != nil {
		return err
	}
	for _, dep := range def.After {
		if s.units[dep].removing > 0 {
			return &UnknownUnitError{Unit: dep}
		}
	}
	s.defs, s.order, s.orderErr = defs, order, nil
	s.units[def.Name] = &supervised{def: def, changed: make(chan struct{})}
	return nil
}

// Remove stops one unit as Stop does and takes it off the node. A unit that
// others name in their After is refused with a UnitInUseError and keeps
// running. A unit that could not be stopped, or whose teardown failed, stays
// on the node and its error is returned. No other unit is touched.
func (s *Supervisor) Remove(ctx context.Context, name string) error {
	s.mu.Lock()
	u, ok := s.units[name]
	if !ok {
		s.mu.Unlock()
		return &UnknownUnitError{Unit: name}
	}
	if dependents := s.dependents(name); len(dependents) > 0 {
		s.mu.Unlock()
		return &UnitInUseError{Unit: name, Dependents: dependents}
	}
	u.removing++
	s.mu.Unlock()

	err := s.stop(ctx, u)
	if err == nil {
		// What an earlier teardown that failed left in the leaf goes too.
		if leafErr := s.clearLeaf(name); leafErr != nil {
			err = &UnitTeardownError{Unit: name, Cause: leafErr}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		u.removing--
		return err
	}
	if s.units[name] != u {
		return nil // another Remove of the unit ended first
	}
	delete(s.units, name)
	s.defs = slices.DeleteFunc(s.defs, func(def Definition) bool { return def.Name == name })
	s.order, s.orderErr = s.cfg.order(s.defs)
	return nil
}

// dependents returns the units that name the unit name in their After, other
// than itself; the caller holds s.mu.
func (s *Supervisor) dependents(name string) []string {
	var names []string
	for _, def := range s.defs {
		if def.Name != name && slices.Contains(def.After, name) {
			names = append(names, def.Name)
		}
	}
	return names
}

// refusal is why no run of u may begin, nil when one may; the caller holds
// s.mu.
func (s *Supervisor) refusal(u *supervised) error {
	if s.stopped {
		return &SupervisorStoppedError{}
	}
	if u.removing > 0 {
		return &UnitLaunchError{Unit: u.def.Name, Cause: errors.New("unit is being removed")}
	}
	return nil
}

// runtimeDirMode lets a unit running under its own identity reach its
// socket in the runtime directory without being able to list the directory.
const runtimeDirMode = 0o711

// runtimeDir returns the notify socket directory, creating it once: a fresh
// one with runtimeDirMode, or the configured one, created with that mode
// when it does not exist (an existing one keeps the operator's mode).
func (s *Supervisor) runtimeDir() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirReady || s.dirErr != nil {
		return s.cfg.RuntimeDir, s.dirErr
	}
	dir := s.cfg.RuntimeDir
	if dir == "" {
		created, err := os.MkdirTemp("", "units")
		if err != nil {
			s.dirErr = &SocketDirError{Path: os.TempDir(), Op: "create", Cause: err}
			return "", s.dirErr
		}
		// Traversable by every unit identity, listable by none: a unit
		// reaches its own socket by path and is checked by its pid.
		if err := os.Chmod(created, runtimeDirMode); err != nil { // #nosec G302 -- search-only for others, see above
			s.dirErr = &SocketDirError{Path: created, Op: "chmod", Cause: err}
			return "", s.dirErr
		}
		dir = created
	} else if _, err := os.Stat(dir); os.IsNotExist(err) {
		if err := os.MkdirAll(dir, runtimeDirMode); err != nil { // #nosec G301 -- search-only for others, see above
			s.dirErr = &SocketDirError{Path: dir, Op: "create", Cause: err}
			return "", s.dirErr
		}
		// MkdirAll's mode is masked by the umask.
		if err := os.Chmod(dir, runtimeDirMode); err != nil { // #nosec G302 -- search-only for others, see above
			s.dirErr = &SocketDirError{Path: dir, Op: "chmod", Cause: err}
			return "", s.dirErr
		}
	}
	s.cfg.RuntimeDir, s.dirReady = dir, true
	return dir, nil
}

// Status returns a unit's state. An exhausted unit's state comes with the
// RestartBudgetExhaustedError that left it down, a failed one's with the
// UnitTeardownError.
func (s *Supervisor) Status(name string) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.units[name]
	if !ok {
		return Stopped, &UnknownUnitError{Unit: name}
	}
	if u.state.leftDown() {
		return u.state, u.failure
	}
	return u.state, nil
}

// PID returns the pid of a unit's running process, zero when none runs.
func (s *Supervisor) PID(name string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.units[name]
	if !ok {
		return 0, &UnknownUnitError{Unit: name}
	}
	return u.pid, nil
}

// Start starts one unit once every unit in its After is ready, and returns
// once the unit is ready (Running). A dependency that is starting or
// restarting is waited for; one that is not started (never started, or
// stopped by an operator) fails the Start with a DependencyNotReadyError:
// Start never starts, stops or restarts another unit. StartAll starts a
// whole node in dependency order. A unit that is already started is waited
// for, not started again. A Start of a unit that was left down (Exhausted or
// Failed) begins with a whole restart budget and the first backoff.
func (s *Supervisor) Start(ctx context.Context, name string) error {
	u, err := s.startable(name)
	if err != nil {
		return err
	}
	for _, dep := range u.def.After {
		if err := s.awaitDependency(ctx, name, dep); err != nil {
			return err
		}
	}
	if _, err := s.runtimeDir(); err != nil {
		return err
	}

	s.mu.Lock()
	for u.cancel != nil && (u.stopping || u.state.leftDown()) {
		// A Stop is tearing the last run down, or the run has left the unit
		// down and is about to end; that run, not the Stop caller, publishes
		// the end, so this Start never joins a dying run.
		done := u.done
		s.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		s.mu.Lock()
	}
	if err := s.refusal(u); err != nil {
		s.mu.Unlock()
		return err
	}
	if u.cancel == nil {
		runCtx, cancel := context.WithCancel(context.Background())
		u.cancel, u.done = cancel, make(chan struct{})
		u.failure, u.restarts, u.backoff = nil, nil, 0
		s.setState(u, Starting)
		go s.run(runCtx, u, u.done)
	}
	done := u.done
	s.mu.Unlock()
	return s.awaitRunning(ctx, u, done)
}

// startable returns the unit name when a Start of it may go on.
func (s *Supervisor) startable(name string) (*supervised, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.orderErr != nil {
		return nil, s.orderErr
	}
	u, ok := s.units[name]
	if !ok {
		return nil, &UnknownUnitError{Unit: name}
	}
	return u, s.refusal(u)
}

// StartAll starts every unit of the node in dependency order: the node's
// orchestration, and the only call that starts more than one unit. A unit
// that does not start fails the units that depend on it and no other; the
// failures are returned together.
func (s *Supervisor) StartAll(ctx context.Context) error {
	s.mu.Lock()
	order, err := s.order, s.orderErr
	s.mu.Unlock()
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range order {
		if err := s.Start(ctx, name); err != nil {
			errs = append(errs, err)
		}
		if ctx.Err() != nil {
			break
		}
	}
	return errors.Join(errs...)
}

// activeRun returns a unit and the done channel of its current run, nil when
// the unit has none or its run is being stopped.
func (s *Supervisor) activeRun(name string) (*supervised, chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.units[name]
	if d == nil || d.cancel == nil || d.stopping {
		return nil, nil
	}
	return d, d.done
}

// awaitDependency waits for the dependency dep of unit to be running,
// without starting it.
func (s *Supervisor) awaitDependency(ctx context.Context, unit, dep string) error {
	d, done := s.activeRun(dep)
	if done == nil {
		return &DependencyNotReadyError{Unit: unit, Dependency: dep}
	}
	if err := s.awaitRunning(ctx, d, done); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return &DependencyNotReadyError{Unit: unit, Dependency: dep, Cause: err}
	}
	return nil
}

// awaitRunning waits until the current launch of the run done belongs to
// reports ready. A launch that crashes or misses its readiness is not the
// end: the wait goes on through the run's backoff and its next launch, and
// fails only when the run ends (Stop or an exhausted budget) or ctx does.
func (s *Supervisor) awaitRunning(ctx context.Context, u *supervised, done chan struct{}) error {
	for {
		s.mu.Lock()
		if u.done != done {
			state, failure := u.state, u.failure
			s.mu.Unlock()
			if state.leftDown() && failure != nil {
				return failure
			}
			return &UnitLaunchError{Unit: u.def.Name, Cause: errors.New("unit is " + state.String())}
		}
		if u.state == Running {
			s.mu.Unlock()
			return nil
		}
		changed := u.changed
		s.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// setState records a unit's new state and wakes every awaitRunning; the
// caller holds s.mu.
func (s *Supervisor) setState(u *supervised, state State) {
	u.state = state
	close(u.changed)
	u.changed = make(chan struct{})
}

// Stop stops one unit: SIGTERM to its process group, then SIGKILL after
// StopTimeout; every process left in the group and the cgroup leaf is
// killed, the leaf removed and the notify socket closed, and the exit hook
// gets up to StopTimeout to return. Stop reports success only once all of it
// is gone; a teardown that fails is returned as a UnitTeardownError and leaves
// the unit Failed. Stop never acts on another unit, including the units that
// depend on this one.
func (s *Supervisor) Stop(ctx context.Context, name string) error {
	s.mu.Lock()
	u, ok := s.units[name]
	s.mu.Unlock()
	if !ok {
		return &UnknownUnitError{Unit: name}
	}
	return s.stop(ctx, u)
}

// stop is Stop on the unit itself.
func (s *Supervisor) stop(ctx context.Context, u *supervised) error {
	s.mu.Lock()
	cancel, done := u.cancel, u.done
	if cancel != nil {
		u.stopping = true
	}
	s.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	// The run publishes its own end (ended), so a caller whose ctx expires
	// here leaves nothing stale behind.
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.state == Failed && u.done == nil {
		return u.failure
	}
	return nil
}

// Restart stops one unit and starts it again. It acts on that unit alone: a
// unit in its After that is not started fails the Restart with a
// DependencyNotReadyError before the unit is stopped, and is never started
// by it.
func (s *Supervisor) Restart(ctx context.Context, name string) error {
	s.mu.Lock()
	u, ok := s.units[name]
	s.mu.Unlock()
	if !ok {
		return &UnknownUnitError{Unit: name}
	}
	for _, dep := range u.def.After {
		if _, done := s.activeRun(dep); done == nil {
			return &DependencyNotReadyError{Unit: name, Dependency: dep}
		}
	}
	if err := s.Stop(ctx, name); err != nil {
		return err
	}
	return s.Start(ctx, name)
}

// Shutdown stops every unit, dependents before their dependencies, and
// refuses every later Start.
func (s *Supervisor) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.stopped = true
	// Units with no start order (orderErr) have never been started.
	units := make([]*supervised, 0, len(s.order))
	for _, name := range s.order {
		units = append(units, s.units[name])
	}
	s.mu.Unlock()
	var errs []error
	for _, u := range slices.Backward(units) {
		if err := s.stop(ctx, u); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// run supervises one unit until its run context ends or its restart budget
// is spent. It owns the unit's process: every launch, signal and wait of it
// happens here, so a Stop that races a launch or a crash never leaves a
// process behind.
func (s *Supervisor) run(ctx context.Context, u *supervised, done chan struct{}) {
	defer close(done)
	defer s.ended(u, done)
	for relaunch := false; ; relaunch = true {
		if s.awaitExitHook(ctx, u.def.Name) != nil {
			return
		}
		if relaunch {
			s.noteRelaunch(u)
		}
		pid, cause, teardownErr := s.runOnce(ctx, u)
		exit := s.noteExit(ctx, u, pid, cause)
		if teardownErr != nil {
			// Part of the unit may still run: it is neither relaunched nor
			// reported stopped.
			s.mu.Lock()
			u.failure = &UnitTeardownError{Unit: u.def.Name, Cause: teardownErr}
			s.setState(u, Failed)
			s.mu.Unlock()
			s.cfg.Logger.Error("unit supervisor: unit teardown failed, unit left down", slog.Any("error", u.failure))
			return
		}
		s.runExitHook(u, exit)
		if ctx.Err() != nil {
			return
		}
		backoff, exhausted := s.noteRestart(u, cause)
		if exhausted {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-s.cfg.Clock.After(backoff):
		}
	}
}

// ended publishes the end of a unit's run: the launch slot is released and a
// unit that was not left down by its budget is Stopped. The run calls it
// itself, so the state is right whether or not any Stop caller is still
// waiting.
func (s *Supervisor) ended(u *supervised, done chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.done != done {
		return
	}
	u.cancel, u.done, u.stopping = nil, nil, false
	u.pid, u.upSince = 0, time.Time{}
	if u.state.leftDown() {
		s.setState(u, u.state)
	} else {
		s.setState(u, Stopped)
	}
}

// runOnce launches the unit once and watches it until it exits, misses its
// readiness or watchdog, or ctx ends; it returns the process it launched, zero
// when none, and why the launch ended.
func (s *Supervisor) runOnce(ctx context.Context, u *supervised) (pid int, cause, teardownErr error) {
	def := u.def
	// Whatever a previous launch left in the leaf is gone before the next
	// launch: a unit never runs twice side by side.
	if err := s.clearLeaf(def.Name); err != nil {
		return 0, err, err
	}
	sock, err := s.listen(def)
	if err != nil {
		return 0, err, nil
	}
	defer s.closeSocket(u, sock)
	leaf, err := s.cfg.Cgroups.Prepare(def.Name, def.Limits)
	if err != nil {
		return 0, err, nil
	}
	cgroupFD := -1
	if leaf != nil {
		cgroupFD = int(leaf.Fd())
	}
	child, err := s.cfg.launcher(def.Class).Launch(ctx, Spec{Definition: def, CgroupFD: cgroupFD, NotifySocket: sock.Path()})
	if leaf != nil {
		_ = leaf.Close()
	}
	if err != nil {
		return 0, err, s.clearLeaf(def.Name)
	}
	cause = s.watch(ctx, u, sock, child)
	s.clearPid(u)
	return child.PID(), cause, s.teardown(def.Name, child)
}

// watch publishes a launched process and watches it until it exits, misses
// its readiness or watchdog, or ctx ends; it returns why the launch ended,
// once the process is reaped.
func (s *Supervisor) watch(ctx context.Context, u *supervised, sock *NotifySocket, child Child) error {
	def := u.def
	sock.SetPid(child.PID())
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()

	s.mu.Lock()
	u.pid, u.socket = child.PID(), sock
	s.setState(u, Starting)
	s.mu.Unlock()
	if ctx.Err() != nil {
		// A Stop arrived while the launch was in flight: the process is
		// stopped, never published as running.
		s.terminate(child, exited)
		return ctx.Err()
	}

	notified := newNotifySignals()
	go readNotify(sock, notified)

	var readyTimer, watchdog <-chan time.Time
	var readySignal <-chan struct{}
	ready := func() {
		readySignal, readyTimer = nil, nil
		s.mu.Lock()
		u.upSince = s.cfg.Clock.Now()
		s.setState(u, Running)
		s.mu.Unlock()
		if def.Watchdog > 0 {
			watchdog = s.cfg.Clock.After(def.Watchdog)
		}
	}
	if def.Readiness == ReadyOnStart {
		ready()
	} else {
		readySignal, readyTimer = notified.ready, s.cfg.Clock.After(s.cfg.ReadyTimeout)
	}
	for {
		select {
		case <-ctx.Done():
			s.terminate(child, exited)
			return ctx.Err()
		case err := <-exited:
			return &UnitExitedError{Unit: def.Name, Cause: err}
		case <-readySignal:
			ready()
		case <-notified.keepAlive:
			if watchdog != nil {
				watchdog = s.cfg.Clock.After(def.Watchdog)
			}
		case <-readyTimer:
			s.terminate(child, exited)
			return &UnitLaunchError{Unit: def.Name, Cause: errors.New("no READY=1 within " + s.cfg.ReadyTimeout.String())}
		case <-watchdog:
			missed := &WatchdogMissedError{Unit: def.Name, Interval: def.Watchdog}
			s.cfg.Logger.Warn("unit supervisor: watchdog missed, restarting the unit", slog.Any("error", missed))
			s.mu.Lock()
			s.notReady(u)
			s.mu.Unlock()
			s.terminate(child, exited)
			return missed
		}
	}
}

// notifySignals is what one launch's notify socket tells its run. No
// message is queued: READY=1 closes ready, which no later datagram can
// displace, and WATCHDOG=1 coalesces into one pending keep-alive. Status and
// other assignments carry nothing the supervisor acts on and are read and
// discarded, so a burst of them never delays or drops readiness.
type notifySignals struct {
	ready     chan struct{}
	keepAlive chan struct{}
}

func newNotifySignals() notifySignals {
	return notifySignals{ready: make(chan struct{}), keepAlive: make(chan struct{}, 1)}
}

// readNotify turns the socket's messages into signals until the socket is
// closed.
func readNotify(sock *NotifySocket, signals notifySignals) {
	readyOnce := false
	for {
		m, err := sock.Receive(time.Time{})
		if err != nil {
			var se *NotifySocketError
			if errors.As(err, &se) {
				return
			}
			continue // a malformed datagram is dropped
		}
		if m.Ready && !readyOnce {
			readyOnce = true
			close(signals.ready)
		}
		if m.Watchdog {
			select {
			case signals.keepAlive <- struct{}{}:
			default: // one is already pending; keep-alives coalesce
			}
		}
	}
}

// listen binds a fresh notify socket for one launch of a unit. A unit with
// its own identity gets the socket in its group (mode 0660), so it can send
// to it; the sender is still checked by pid.
func (s *Supervisor) listen(def Definition) (*NotifySocket, error) {
	dir, err := s.runtimeDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, def.Name+".sock")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, &NotifySocketError{Path: path, Op: "remove stale", Cause: err}
	}
	gid := -1
	if def.User != nil {
		gid = int(def.User.GID)
	}
	return ListenNotify(path, 0, gid)
}

func (s *Supervisor) closeSocket(u *supervised, sock *NotifySocket) {
	s.mu.Lock()
	if u.socket == sock {
		u.socket = nil
	}
	u.pid = 0
	s.mu.Unlock()
	if err := sock.Close(); err != nil {
		s.cfg.Logger.Warn("unit supervisor: closing a notify socket", slog.Any("error", err))
	}
}

func (s *Supervisor) clearPid(u *supervised) {
	s.mu.Lock()
	u.pid = 0
	s.notReady(u)
	s.mu.Unlock()
}

// notReady marks a Running unit Starting while its launch is being ended,
// so no Start reports a unit that is gone as running; the caller holds
// s.mu. u.upSince is kept: noteRestart reads it.
func (s *Supervisor) notReady(u *supervised) {
	if u.state == Running {
		s.setState(u, Starting)
	}
}

// terminate asks the process to stop with SIGTERM and kills it once
// StopTimeout passes; it returns after the process is reaped.
func (s *Supervisor) terminate(child Child, exited <-chan error) {
	if err := child.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		_ = child.Signal(syscall.SIGKILL)
	}
	select {
	case err := <-exited:
		s.logExit(err)
		return
	case <-s.cfg.Clock.After(s.cfg.StopTimeout):
	}
	_ = child.Signal(syscall.SIGKILL)
	s.logExit(<-exited)
}

// logExit logs the error a terminated process exited with; a process ended
// by a signal always has one, so it is no warning.
func (s *Supervisor) logExit(err error) {
	if err != nil {
		s.cfg.Logger.Debug("unit supervisor: terminated process exited", slog.Any("error", err))
	}
}

// teardown ends what is left of a launch once its leader is reaped: it
// kills the leader's process group and waits for it to be gone, then clears
// the cgroup leaf. An error means part of the unit may still run.
func (s *Supervisor) teardown(name string, child Child) error {
	// The leader is reaped; whatever it left in its process group goes too.
	if err := child.Signal(syscall.SIGKILL); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	deadline := time.Now().Add(s.cfg.StopTimeout)
	for {
		err := child.Signal(syscall.Signal(0))
		if errors.Is(err, os.ErrProcessDone) {
			break
		}
		if err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("processes of the unit outlived SIGKILL for " + s.cfg.StopTimeout.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	return s.clearLeaf(name)
}

// clearLeaf kills every process left in the unit's cgroup leaf, including
// one that left the process group, and removes the leaf once the kernel
// reports it empty, bounded by StopTimeout.
func (s *Supervisor) clearLeaf(name string) error {
	if err := s.cfg.Cgroups.Kill(name); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.StopTimeout)
	defer cancel()
	return s.cfg.Cgroups.Remove(ctx, name)
}

// noteRestart records a crash and returns the delay before the next launch,
// or reports that the restart budget is spent; the unit is then left down
// with Status Exhausted and the error logged once.
func (s *Supervisor) noteRestart(u *supervised, cause error) (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	def := u.def
	now := s.cfg.Clock.Now()
	// A unit that stayed up longer than the whole window is not in a crash
	// loop; its history and its backoff start over, so a daily crash never
	// accumulates into a refusal to restart. The reset applies once per
	// down-cycle, not once per attempt.
	if !u.upSince.IsZero() && now.Sub(u.upSince) > def.RestartWindow {
		u.restarts = nil
		u.backoff = 0
	}
	u.upSince = time.Time{}
	u.restarts = append(withinWindow(u.restarts, now, def.RestartWindow), now)
	if len(u.restarts) > def.RestartBudget {
		s.setState(u, Exhausted)
		u.failure = &RestartBudgetExhaustedError{
			Unit:     def.Name,
			Restarts: len(u.restarts),
			Window:   def.RestartWindow,
			Last:     cause,
		}
		s.cfg.Logger.Error("unit supervisor: restart budget exhausted, unit left down", slog.Any("error", u.failure))
		return 0, true
	}
	if u.backoff == 0 {
		u.backoff = def.RestartBackoff
	} else if u.backoff < def.RestartBackoffMax {
		u.backoff = min(u.backoff*2, def.RestartBackoffMax)
	}
	u.failure = cause
	s.setState(u, Backoff)
	s.cfg.Logger.Warn("unit supervisor: unit crashed, restarting", slog.String("unit", def.Name),
		slog.Duration("backoff", u.backoff), slog.Any("error", cause))
	return u.backoff, false
}

// withinWindow keeps the restart times that are inside the window ending at
// now.
func withinWindow(times []time.Time, now time.Time, window time.Duration) []time.Time {
	kept := times[:0]
	for _, t := range times {
		if now.Sub(t) <= window {
			kept = append(kept, t)
		}
	}
	return kept
}
