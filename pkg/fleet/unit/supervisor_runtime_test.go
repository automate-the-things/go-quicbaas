package unit

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The commands a fakeLauncher knows: a notifying unit sends READY=1 when it
// is launched, a silent one sends nothing, and a deaf one notifies and
// outlives every signal until the test ends it.
const (
	fakeNotifies = "notifies"
	fakeSilent   = "silent"
	fakeDeaf     = "deaf"
)

// testBackoff is the first restart delay newSupervisor sets.
const testBackoff = 5 * time.Millisecond

var errFakeCrash = errors.New("exit status 7")

// fakeChild is a unit process that runs until the test ends it or the
// supervisor signals it.
type fakeChild struct {
	deaf   bool
	once   sync.Once
	exited chan struct{}
	err    error
}

func (c *fakeChild) exit(err error) {
	c.once.Do(func() {
		c.err = err
		close(c.exited)
	})
}

func (c *fakeChild) hasExited() bool {
	select {
	case <-c.exited:
		return true
	default:
		return false
	}
}

// PID is the test's own pid, so a READY=1 the test sends is the unit's.
func (c *fakeChild) PID() int { return os.Getpid() }

func (c *fakeChild) Wait() error {
	<-c.exited
	return c.err
}

func (c *fakeChild) Signal(sig os.Signal) error {
	if c.hasExited() {
		return os.ErrProcessDone
	}
	if sig != syscall.Signal(0) && !c.deaf {
		c.exit(errors.New("signal: " + sig.String()))
	}
	return nil
}

// fakeLauncher launches a fakeChild for every unit and hands it to the test
// under the unit's name.
type fakeLauncher struct {
	mu       sync.Mutex
	launched map[string]chan *fakeChild
}

func newFakeLauncher() *fakeLauncher {
	return &fakeLauncher{launched: map[string]chan *fakeChild{}}
}

func (l *fakeLauncher) launches(name string) chan *fakeChild {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.launched[name] == nil {
		l.launched[name] = make(chan *fakeChild, 64)
	}
	return l.launched[name]
}

func (l *fakeLauncher) Launch(_ context.Context, spec Spec) (Child, error) {
	if spec.Definition.Command != fakeSilent {
		conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: spec.NotifySocket, Net: "unixgram"})
		if err != nil {
			return nil, err
		}
		_, err = conn.Write([]byte("READY=1"))
		if err := errors.Join(err, conn.Close()); err != nil {
			return nil, err
		}
	}
	child := &fakeChild{deaf: spec.Definition.Command == fakeDeaf, exited: make(chan struct{})}
	l.launches(spec.Definition.Name) <- child
	return child, nil
}

// next returns the next launch of the unit name.
func (l *fakeLauncher) next(t *testing.T, name string) *fakeChild {
	t.Helper()
	select {
	case child := <-l.launches(name):
		return child
	case <-time.After(30 * time.Second):
		t.Fatalf("%s was not launched", name)
		return nil
	}
}

// notLaunched requires that the unit name has no launch the test has not
// taken yet.
func (l *fakeLauncher) notLaunched(t *testing.T, name string) {
	t.Helper()
	require.Empty(t, l.launches(name), "%s was launched", name)
}

func fakeUnit(name string, after ...string) Definition {
	return Definition{Name: name, Command: fakeNotifies, After: after}
}

// fakeNode is a supervisor whose clock and processes the test drives.
func fakeNode(t *testing.T, cfg Config) (*Supervisor, *manualClock, *fakeLauncher) {
	t.Helper()
	clock := &manualClock{now: time.Unix(1_000_000, 0)}
	launcher := newFakeLauncher()
	cfg.Clock, cfg.Launcher, cfg.RestartBackoff = clock, launcher, testBackoff
	return newSupervisor(t, cfg), clock, launcher
}

// awaitState waits, without polling, until the unit name is in state want.
func awaitState(t *testing.T, s *Supervisor, name string, want State) {
	t.Helper()
	timeout := time.After(30 * time.Second)
	for {
		s.mu.Lock()
		u := s.units[name]
		state, changed := u.state, u.changed
		s.mu.Unlock()
		if state == want {
			return
		}
		select {
		case <-changed:
		case <-timeout:
			t.Fatalf("%s is %s, want %s", name, state, want)
		}
	}
}

// waitingCtx tells the test when a caller first waits on it.
type waitingCtx struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *waitingCtx) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

// requireRunning requires that every unit in names is Running on the process
// it had.
func requireRunning(t *testing.T, s *Supervisor, children map[string]*fakeChild, names ...string) {
	t.Helper()
	for _, name := range names {
		state, err := s.Status(name)
		require.NoError(t, err)
		require.Equal(t, Running, state, name)
		require.False(t, children[name].hasExited(), "%s was stopped", name)
	}
}

// refusingLauncher launches nothing.
type refusingLauncher struct{}

func (refusingLauncher) Launch(context.Context, Spec) (Child, error) { return nil, errFakeCrash }

// A unit that cannot start keeps down the units that depend on it, and no
// other unit of the node.
func TestSupervisor_StartAllGoesOnPastAFailedUnit(t *testing.T) {
	broken := Definition{Name: "broken", Class: "refused", RestartBudget: 1}
	launcher := newFakeLauncher()
	s := newSupervisor(t, Config{
		Units:          []Definition{broken, fakeUnit("dependent", "broken"), fakeUnit("other")},
		Launcher:       launcher,
		Launchers:      map[string]Launcher{"refused": refusingLauncher{}},
		RestartBackoff: testBackoff,
	})

	err := s.StartAll(testCtx(t))
	require.ErrorIs(t, err, errFakeCrash)
	var exhausted *RestartBudgetExhaustedError
	require.ErrorAs(t, err, &exhausted)
	assert.Equal(t, "broken", exhausted.Unit)
	var notReady *DependencyNotReadyError
	require.ErrorAs(t, err, &notReady)
	assert.Equal(t, "dependent", notReady.Unit)
	launcher.notLaunched(t, "dependent")
	requireRunning(t, s, map[string]*fakeChild{"other": launcher.next(t, "other")}, "other")
}

// One unit is added and removed while the others keep their processes. A unit
// that others depend on is not removed, and a removed one can be added again.
func TestSupervisor_AddAndRemoveOneLeavesOthers(t *testing.T) {
	s, _, launcher := fakeNode(t, Config{Units: []Definition{fakeUnit("db"), fakeUnit("web", "db")}})
	require.NoError(t, s.StartAll(testCtx(t)))
	children := map[string]*fakeChild{"db": launcher.next(t, "db"), "web": launcher.next(t, "web")}

	added := fakeUnit("job", "web")
	require.NoError(t, s.Add(added))
	added.After[0] = "none" // the supervisor keeps its own copy
	state, err := s.Status("job")
	require.NoError(t, err)
	assert.Equal(t, Stopped, state, "Add started the unit")
	require.NoError(t, s.StartAll(testCtx(t)))
	children["job"] = launcher.next(t, "job")
	requireRunning(t, s, children, "db", "web", "job")

	var used *UnitInUseError
	require.ErrorAs(t, s.Remove(testCtx(t), "web"), &used)
	assert.Equal(t, UnitInUseError{Unit: "web", Dependents: []string{"job"}}, *used)
	assert.Contains(t, used.Error(), "job")
	requireRunning(t, s, children, "db", "web", "job")

	require.NoError(t, s.Remove(testCtx(t), "job"))
	assert.True(t, children["job"].hasExited(), "the removed unit still runs")
	requireRunning(t, s, children, "db", "web")
	var unknown *UnknownUnitError
	_, err = s.Status("job")
	require.ErrorAs(t, err, &unknown)
	require.ErrorAs(t, s.Remove(testCtx(t), "job"), &unknown)

	require.NoError(t, s.Add(fakeUnit("job", "db")))
	require.NoError(t, s.Start(testCtx(t), "job"))
	launcher.next(t, "job")
	require.NoError(t, s.Remove(testCtx(t), "web"))
	requireRunning(t, s, children, "db")

	require.NoError(t, s.Shutdown(testCtx(t)))
	var stopped *SupervisorStoppedError
	require.ErrorAs(t, s.Add(fakeUnit("late")), &stopped)
}

// A unit the node cannot take is refused, and the units and their start order
// stay as they were. A unit list that has no start order gets one when the
// unit it lacks is added.
func TestSupervisor_AddedCycleRefused(t *testing.T) {
	s, _, launcher := fakeNode(t, Config{Units: []Definition{fakeUnit("a")}})
	require.NoError(t, s.StartAll(testCtx(t)))
	children := map[string]*fakeChild{"a": launcher.next(t, "a")}

	var cycle *DependencyCycleError
	require.ErrorAs(t, s.Add(fakeUnit("b", "a", "b")), &cycle)
	var unknown *UnknownUnitError
	require.ErrorAs(t, s.Add(fakeUnit("b", "none")), &unknown)
	assert.Equal(t, "none", unknown.Unit)
	var invalid *InvalidUnitNameError
	require.ErrorAs(t, s.Add(fakeUnit("a")), &invalid)
	boxed := fakeUnit("b")
	boxed.Class = "container"
	var missing *NoLauncherError
	require.ErrorAs(t, s.Add(boxed), &missing)
	_, err := s.Status("b")
	require.ErrorAs(t, err, &unknown)
	require.NoError(t, s.StartAll(testCtx(t)))
	requireRunning(t, s, children, "a")
	launcher.notLaunched(t, "a")

	open, _, launcher := fakeNode(t, Config{Units: []Definition{fakeUnit("web", "db")}})
	require.ErrorAs(t, open.StartAll(testCtx(t)), &unknown)
	require.ErrorAs(t, open.Add(fakeUnit("db", "web")), &cycle)
	require.ErrorAs(t, open.StartAll(testCtx(t)), &unknown, "a refused unit changed the node")
	require.NoError(t, open.Add(fakeUnit("db")))
	require.NoError(t, open.StartAll(testCtx(t)))
	launcher.next(t, "db")
	launcher.next(t, "web")
}

// While a unit is being removed no Start launches it and no added unit can
// depend on it. A Remove that gives up leaves the unit on the node.
func TestSupervisor_AUnitBeingRemovedIsNotStarted(t *testing.T) {
	deaf := fakeUnit("a")
	deaf.Command = fakeDeaf
	s, _, launcher := fakeNode(t, Config{Units: []Definition{deaf}})
	require.NoError(t, s.Start(testCtx(t), "a"))
	child := launcher.next(t, "a")

	gone, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, s.Remove(gone, "a"), context.Canceled)
	_, err := s.Status("a")
	require.NoError(t, err)

	ctx := &waitingCtx{Context: testCtx(t), waiting: make(chan struct{})}
	removed := make(chan error, 1)
	go func() { removed <- s.Remove(ctx, "a") }()
	<-ctx.waiting
	var launch *UnitLaunchError
	require.ErrorAs(t, s.Start(testCtx(t), "a"), &launch)
	var unknown *UnknownUnitError
	require.ErrorAs(t, s.Add(fakeUnit("b", "a")), &unknown)
	child.exit(nil)
	require.NoError(t, <-removed)
	_, err = s.Status("a")
	require.ErrorAs(t, err, &unknown)
	launcher.notLaunched(t, "a")
}

// A unit whose teardown fails is not taken off the node: part of it may still
// run. Once its leaf is gone it is removed.
func TestSupervisor_AUnitWhoseTeardownFailsIsNotRemoved(t *testing.T) {
	root := t.TempDir()
	s, _, launcher := fakeNode(t, Config{
		Units:       []Definition{fakeUnit("a")},
		Cgroups:     &CgroupManager{Root: root, Parent: "units"},
		StopTimeout: 50 * time.Millisecond,
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	launcher.next(t, "a")
	leaf := filepath.Join(root, "units", "a")
	writeLeafFile(t, leaf, "cgroup.events", "populated 1\nfrozen 0\n")
	var teardown *UnitTeardownError
	for range 2 {
		require.ErrorAs(t, s.Remove(testCtx(t), "a"), &teardown)
		state, _ := s.Status("a")
		require.Equal(t, Failed, state)
	}
	require.NoError(t, os.RemoveAll(leaf))
	require.NoError(t, s.Remove(testCtx(t), "a"))
}

// Each class has its own launcher, a unit that names none is started by the
// default one, and a class without a launcher is refused.
func TestSupervisor_LauncherIsChosenByClass(t *testing.T) {
	plain, boxed := fakeUnit("plain"), fakeUnit("boxed")
	boxed.Class = "container"
	container := newFakeLauncher()
	launchers := map[string]Launcher{"container": container}
	s, _, standard := fakeNode(t, Config{Units: []Definition{plain, boxed}, Launchers: launchers})
	delete(launchers, "container") // the supervisor keeps its own copy
	require.NoError(t, s.StartAll(testCtx(t)))
	standard.next(t, "plain")
	container.next(t, "boxed")
	standard.notLaunched(t, "boxed")
	container.notLaunched(t, "plain")

	other := fakeUnit("other")
	other.Class = "vm"
	refusing, _, launcher := fakeNode(t, Config{Units: []Definition{other}, Launchers: map[string]Launcher{"vm": nil}})
	var missing *NoLauncherError
	require.ErrorAs(t, refusing.Start(testCtx(t), "other"), &missing)
	assert.Equal(t, NoLauncherError{Unit: "other", Class: "vm"}, *missing)
	assert.Contains(t, missing.Error(), `class "vm"`)
	launcher.notLaunched(t, "other")
}

// A unit whose mode says it does not notify is ready once its process runs,
// and the node's default watchdog does not apply to it; a unit of the default
// mode still has to send READY=1.
func TestSupervisor_UnitWithoutNotifyIsReadyWhenItRuns(t *testing.T) {
	const readyTimeout, watchdog = 20 * time.Second, 3 * time.Second
	quiet, silent := fakeUnit("quiet"), fakeUnit("silent")
	quiet.Command, quiet.Readiness = fakeSilent, ReadyOnStart
	silent.Command = fakeSilent
	s, clock, launcher := fakeNode(t, Config{
		Units:            []Definition{quiet, silent},
		ReadyTimeout:     readyTimeout,
		WatchdogInterval: watchdog,
		RestartBudget:    1,
	})
	require.NoError(t, s.Start(testCtx(t), "quiet"))
	child := launcher.next(t, "quiet")

	started := make(chan error, 1)
	go func() { started <- s.Start(testCtx(t), "silent") }()
	launcher.next(t, "silent")
	clock.fire(t, readyTimeout)
	clock.fire(t, testBackoff)
	launcher.next(t, "silent")
	clock.fire(t, readyTimeout)
	var spent *RestartBudgetExhaustedError
	require.ErrorAs(t, <-started, &spent)
	var launch *UnitLaunchError
	require.ErrorAs(t, spent.Last, &launch, "a unit that must notify was ready without READY=1")

	state, err := s.Status("quiet")
	require.NoError(t, err)
	assert.Equal(t, Running, state)
	assert.False(t, child.hasExited(), "the unit that does not notify was stopped")
	launcher.notLaunched(t, "quiet")
}

// A unit left down by its budget starts again with a whole budget and the
// first backoff.
func TestSupervisor_StartAfterBudgetResets(t *testing.T) {
	s, clock, launcher := fakeNode(t, Config{Units: []Definition{fakeUnit("a")}, RestartBudget: 1})
	for range 2 {
		require.NoError(t, s.Start(testCtx(t), "a"))
		launcher.next(t, "a").exit(errFakeCrash)
		clock.fire(t, testBackoff)
		child := launcher.next(t, "a")
		awaitState(t, s, "a", Running)
		child.exit(errFakeCrash)
		awaitState(t, s, "a", Exhausted)
	}
	_, err := s.Status("a")
	var spent *RestartBudgetExhaustedError
	require.ErrorAs(t, err, &spent)
	assert.Equal(t, 2, spent.Restarts)
}

// Report carries how the last launch ended and how often the supervisor
// launched the unit again; both outlive a relaunch, a Stop and a Start.
func TestSupervisor_ReportCarriesLastExitAndRestartCount(t *testing.T) {
	s, clock, launcher := fakeNode(t, Config{Units: []Definition{fakeUnit("a")}, RestartBudget: 1})
	report, err := s.Report("a")
	require.NoError(t, err)
	assert.Equal(t, Report{State: Stopped}, report)

	require.NoError(t, s.Start(testCtx(t), "a"))
	report, _ = s.Report("a")
	assert.Equal(t, Report{State: Running}, report)

	launcher.next(t, "a").exit(errFakeCrash)
	awaitState(t, s, "a", Backoff)
	report, _ = s.Report("a")
	require.NotNil(t, report.LastExit)
	assert.Equal(t, "a", report.LastExit.Unit)
	assert.Equal(t, os.Getpid(), report.LastExit.PID)
	assert.Equal(t, clock.Now(), report.LastExit.At)
	var exited *UnitExitedError
	require.ErrorAs(t, report.LastExit.Cause, &exited)
	require.ErrorIs(t, exited, errFakeCrash)
	assert.Zero(t, report.Restarts, "a unit waiting for its relaunch was counted")
	report.LastExit.Unit = "changed" // the caller's copy, not the supervisor's

	clock.fire(t, testBackoff)
	child := launcher.next(t, "a")
	awaitState(t, s, "a", Running)
	report, _ = s.Report("a")
	assert.Equal(t, Running, report.State)
	assert.Equal(t, 1, report.Restarts)
	require.NotNil(t, report.LastExit, "the last exit was lost by the relaunch")
	assert.Equal(t, "a", report.LastExit.Unit)

	child.exit(errFakeCrash)
	awaitState(t, s, "a", Exhausted)
	require.NoError(t, s.Start(testCtx(t), "a"))
	launcher.next(t, "a")
	require.NoError(t, s.Stop(testCtx(t), "a"))
	report, _ = s.Report("a")
	assert.Equal(t, Stopped, report.State)
	assert.Equal(t, 1, report.Restarts, "a Start changed the restart count")
	require.NotNil(t, report.LastExit)
	assert.NoError(t, report.LastExit.Cause, "a unit that was asked to stop has no cause")

	var unknown *UnknownUnitError
	_, err = s.Report("x")
	require.ErrorAs(t, err, &unknown)
}

// A Start that arrives while the run that spent the budget is still ending
// launches the unit again; it does not report the spent budget.
func TestSupervisor_StartWhileTheSpentRunEndsLaunchesAgain(t *testing.T) {
	s, _, launcher := fakeNode(t, Config{Units: []Definition{fakeUnit("a")}})
	u := s.units["a"]
	done := make(chan struct{})
	s.mu.Lock()
	u.cancel, u.done = func() {}, done
	u.state, u.failure = Exhausted, &RestartBudgetExhaustedError{Unit: "a", Last: errFakeCrash}
	s.mu.Unlock()

	ctx := &waitingCtx{Context: testCtx(t), waiting: make(chan struct{})}
	started := make(chan error, 1)
	go func() { started <- s.Start(ctx, "a") }()
	<-ctx.waiting
	s.ended(u, done)
	close(done)
	require.NoError(t, <-started)
	launcher.next(t, "a")
	awaitState(t, s, "a", Running)
}
