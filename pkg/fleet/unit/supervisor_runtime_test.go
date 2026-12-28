package unit

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The commands a fakeLauncher knows: a notifying unit sends READY=1 when it
// is launched, a silent one sends nothing.
const (
	fakeNotifies = "notifies"
	fakeSilent   = "silent"
)

// testBackoff is the first restart delay newSupervisor sets.
const testBackoff = 5 * time.Millisecond

var errFakeCrash = errors.New("exit status 7")

// fakeChild is a unit process that runs until the test ends it or the
// supervisor signals it.
type fakeChild struct {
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
	if sig != syscall.Signal(0) {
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
	if spec.Definition.Command == fakeNotifies {
		conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: spec.NotifySocket, Net: "unixgram"})
		if err != nil {
			return nil, err
		}
		_, err = conn.Write([]byte("READY=1"))
		if err := errors.Join(err, conn.Close()); err != nil {
			return nil, err
		}
	}
	child := &fakeChild{exited: make(chan struct{})}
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
