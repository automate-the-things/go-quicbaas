package unit

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The unit helper child is this test binary re-executed with
// -test.run=^TestUnitHelperChild$; these variables drive it.
const (
	// unitHelperMode is ready (READY=1, then run until SIGTERM), crash (exit
	// 1 at once), silent (never send READY=1) or deaf (READY=1, then ignore
	// SIGTERM).
	unitHelperMode = "UNIT_HELPER_MODE"
	// unitHelperTick, in milliseconds, is how often a ready helper sends
	// WATCHDOG=1 and advances its counter; zero sends neither.
	unitHelperTick = "UNIT_HELPER_TICK_MS"
	// unitHelperCounter is the file a ready helper writes its counter to.
	unitHelperCounter = "UNIT_HELPER_COUNTER"
)

func TestUnitHelperChild(t *testing.T) {
	mode := os.Getenv(unitHelperMode)
	if mode == "" {
		t.Skip("helper child only")
	}
	terms := make(chan os.Signal, 1)
	signal.Notify(terms, syscall.SIGTERM)
	switch mode {
	case "crash":
		os.Exit(1)
	case "silent":
		<-terms
		os.Exit(0)
	}
	if mode == "fork" || mode == "forkcrash" {
		// A descendant in the unit's process group, which the unit does not
		// stop on its way out; its pid goes to the counter file.
		descendant := exec.Command("sleep", "1000")
		if err := descendant.Start(); err != nil {
			os.Exit(4)
		}
		_ = os.WriteFile(os.Getenv(unitHelperCounter), []byte(strconv.Itoa(descendant.Process.Pid)), 0o600)
	}
	if err := Notify("READY=1"); err != nil {
		os.Exit(3)
	}
	if mode == "forkcrash" {
		time.Sleep(100 * time.Millisecond)
		os.Exit(1)
	}
	if mode == "crashlater" {
		// The first launch crashes after reporting ready; the counter file
		// marks that it happened, so the next launch keeps running.
		marker := os.Getenv(unitHelperCounter)
		if _, err := os.Stat(marker); err != nil {
			_ = os.WriteFile(marker, []byte("crashed"), 0o600)
			time.Sleep(100 * time.Millisecond)
			os.Exit(1)
		}
		mode = "ready"
	}
	tickMS, _ := strconv.Atoi(os.Getenv(unitHelperTick))
	var tick <-chan time.Time
	if tickMS > 0 {
		ticker := time.NewTicker(time.Duration(tickMS) * time.Millisecond)
		defer ticker.Stop()
		tick = ticker.C
	}
	counterFile := os.Getenv(unitHelperCounter)
	work := []byte("unit")
	for n := 0; ; {
		select {
		case <-terms:
			if mode != "deaf" {
				os.Exit(0)
			}
		case <-tick:
			n++
			// Some work per tick, so each unit puts load on the node.
			for i := 0; i < 2000; i++ {
				work = append(work[:0], strconv.Itoa(i*n)...)
			}
			_ = Notify("WATCHDOG=1")
			if counterFile != "" {
				_ = os.WriteFile(counterFile, []byte(strconv.Itoa(n)), 0o600)
			}
		}
	}
}

// helperUnit is a unit that runs the helper child in mode.
func helperUnit(name, mode string, env ...string) Definition {
	return Definition{
		Name:    name,
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestUnitHelperChild$"},
		Env:     append([]string{unitHelperMode + "=" + mode}, env...),
	}
}

// recordingClock is the system clock that records every delay it is asked
// for.
type recordingClock struct {
	mu     sync.Mutex
	delays []time.Duration
}

func (c *recordingClock) Now() time.Time { return time.Now() }

func (c *recordingClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	c.delays = append(c.delays, d)
	c.mu.Unlock()
	return time.After(d)
}

// delaysUpTo returns the recorded delays no longer than limit, in order.
func (c *recordingClock) delaysUpTo(limit time.Duration) []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []time.Duration
	for _, d := range c.delays {
		if d <= limit {
			out = append(out, d)
		}
	}
	return out
}

// manualClock is a clock the test moves by hand; a timer fires when the
// clock is moved to or past it.
type manualClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []manualTimer
	// added is closed and replaced when a timer is set.
	added chan struct{}
}

type manualTimer struct {
	d  time.Duration
	at time.Time
	c  chan time.Time
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := manualTimer{d: d, at: c.now.Add(d), c: make(chan time.Time, 1)}
	c.timers = append(c.timers, timer)
	if c.added != nil {
		close(c.added)
		c.added = nil
	}
	return timer.c
}

func (c *manualClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	var pending []manualTimer
	for _, timer := range c.timers {
		if timer.at.After(c.now) {
			pending = append(pending, timer)
			continue
		}
		timer.c <- c.now
	}
	c.timers = pending
}

// fire waits until a timer of exactly d is set and moves the clock by d.
func (c *manualClock) fire(t *testing.T, d time.Duration) {
	t.Helper()
	timeout := time.After(30 * time.Second)
	for {
		c.mu.Lock()
		set := slices.ContainsFunc(c.timers, func(timer manualTimer) bool { return timer.d == d })
		if c.added == nil {
			c.added = make(chan struct{})
		}
		added := c.added
		c.mu.Unlock()
		if set {
			c.advance(d)
			return
		}
		select {
		case <-added:
		case <-timeout:
			t.Fatalf("no timer of %s was set", d)
		}
	}
}

// syncBuffer is a log sink that is safe to write from the supervisor while
// the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newSupervisor returns a supervisor over units with short test timings, a
// socket directory short enough for a unix socket path, and a Shutdown at
// cleanup.
func newSupervisor(t *testing.T, cfg Config) *Supervisor {
	t.Helper()
	if cfg.RuntimeDir == "" {
		cfg.RuntimeDir = shortSocketDir(t)
	}
	if cfg.ReadyTimeout == 0 {
		cfg.ReadyTimeout = 20 * time.Second
	}
	if cfg.StopTimeout == 0 {
		cfg.StopTimeout = 5 * time.Second
	}
	if cfg.RestartBackoff == 0 {
		cfg.RestartBackoff = 5 * time.Millisecond
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(&syncBuffer{}, nil))
	}
	s := New(cfg)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
	})
	return s
}

func testCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// processGone reports whether pid no longer names a live process.
func processGone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// awaitRelaunch waits for name to be Running under a pid other than old and
// returns the new pid.
func awaitRelaunch(t *testing.T, s *Supervisor, name string, old int) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		state, _ := s.Status(name)
		pid, _ = s.PID(name)
		return state == Running && pid != 0 && pid != old
	}, 30*time.Second, 5*time.Millisecond, "%s was not relaunched", name)
	return pid
}

func TestConfig_DefaultsAreTheDocumentedOnes(t *testing.T) {
	cfg := Config{}.withDefaults()
	assert.Equal(t, 10*time.Second, DefaultReadyTimeout)
	assert.Equal(t, 10*time.Second, DefaultStopTimeout)
	assert.Equal(t, 500*time.Millisecond, DefaultRestartBackoff)
	assert.Equal(t, 30*time.Second, DefaultRestartBackoffMax)
	assert.Equal(t, 5, DefaultRestartBudget)
	assert.Equal(t, 5*time.Minute, DefaultRestartWindow)
	assert.Equal(t, DefaultReadyTimeout, cfg.ReadyTimeout)
	assert.Equal(t, DefaultStopTimeout, cfg.StopTimeout)
	assert.Equal(t, DefaultRestartBackoff, cfg.RestartBackoff)
	assert.Equal(t, DefaultRestartBackoffMax, cfg.RestartBackoffMax)
	assert.Equal(t, DefaultRestartBudget, cfg.RestartBudget)
	assert.Equal(t, DefaultRestartWindow, cfg.RestartWindow)
	assert.IsType(t, &ExecLauncher{}, cfg.Launcher)
	require.NotNil(t, cfg.Logger)
	require.NotNil(t, cfg.Clock)
	assert.WithinDuration(t, time.Now(), cfg.Clock.Now(), time.Minute)
	select {
	case <-cfg.Clock.After(time.Millisecond):
	case <-time.After(5 * time.Second):
		t.Fatal("the default clock's After never fired")
	}
}

func TestSupervisor_ReadyNotifyIsRecorded(t *testing.T) {
	s := newSupervisor(t, Config{Units: []Definition{helperUnit("a", "ready")}})
	state, err := s.Status("a")
	require.NoError(t, err)
	assert.Equal(t, Stopped, state)
	require.NoError(t, s.Start(testCtx(t), "a"))
	state, err = s.Status("a")
	require.NoError(t, err)
	assert.Equal(t, Running, state)
	pid, err := s.PID("a")
	require.NoError(t, err)
	assert.NotZero(t, pid)
}

func TestSupervisor_UnknownUnitIsRefused(t *testing.T) {
	s := newSupervisor(t, Config{})
	var unknown *UnknownUnitError
	require.ErrorAs(t, s.Start(testCtx(t), "x"), &unknown)
	_, err := s.Status("x")
	require.ErrorAs(t, err, &unknown)
	require.ErrorAs(t, s.Stop(testCtx(t), "x"), &unknown)
}

func TestSupervisor_ADependencyCycleRefusesEveryStart(t *testing.T) {
	a, b := helperUnit("a", "ready"), helperUnit("b", "ready")
	a.After, b.After = []string{"b"}, []string{"a"}
	s := newSupervisor(t, Config{Units: []Definition{a, b}})
	var cycle *DependencyCycleError
	require.ErrorAs(t, s.Start(testCtx(t), "a"), &cycle)
}

// Every unit name is one path component of its own, used as is for its
// notify socket and its cgroup leaf, so two units never share either: a name
// that is not one, or one listed twice, refuses every Start (#3689).
func TestSupervisor_ANameThatCannotOwnItsSocketAndLeafRefusesEveryStart(t *testing.T) {
	for _, units := range [][]Definition{
		{helperUnit("a/proxy", "ready"), helperUnit("b/proxy", "ready")},
		{helperUnit("..", "ready")},
		{helperUnit("proxy", "ready"), helperUnit("proxy", "ready")},
	} {
		s := newSupervisor(t, Config{Units: units})
		var invalid *InvalidUnitNameError
		require.ErrorAs(t, s.Start(testCtx(t), units[0].Name), &invalid)
		pid, err := s.PID(units[0].Name)
		require.NoError(t, err)
		require.Zero(t, pid, "a refused unit was launched")
	}
}

func TestSupervisor_StartAllStartsTheUnitsInAfterFirst(t *testing.T) {
	db := helperUnit("db", "ready")
	web := helperUnit("web", "ready")
	web.After = []string{"db"}
	s := newSupervisor(t, Config{Units: []Definition{web, db}})
	require.NoError(t, s.StartAll(testCtx(t)))
	for _, name := range []string{"db", "web"} {
		state, err := s.Status(name)
		require.NoError(t, err)
		assert.Equal(t, Running, state, name)
	}
}

// Start acts on its unit alone: a dependency that is not started fails it,
// and is not started by it (#3689).
func TestSupervisor_StartNeverStartsADependency(t *testing.T) {
	db := helperUnit("db", "ready")
	web := helperUnit("web", "ready")
	web.After = []string{"db"}
	s := newSupervisor(t, Config{Units: []Definition{web, db}})
	var notReady *DependencyNotReadyError
	require.ErrorAs(t, s.Start(testCtx(t), "web"), &notReady)
	assert.Equal(t, "db", notReady.Dependency)
	for _, name := range []string{"db", "web"} {
		state, err := s.Status(name)
		require.NoError(t, err)
		assert.Equal(t, Stopped, state, name)
	}
	require.NoError(t, s.Start(testCtx(t), "db"))
	require.NoError(t, s.Start(testCtx(t), "web"))
}

func TestSupervisor_WrongPidNotifyIsDropped(t *testing.T) {
	dir := shortSocketDir(t)
	s := newSupervisor(t, Config{
		Units:         []Definition{helperUnit("a", "silent")},
		RuntimeDir:    dir,
		ReadyTimeout:  time.Second,
		RestartBudget: 100,
	})
	started := make(chan error, 1)
	go func() { started <- s.Start(testCtx(t), "a") }()
	sock := filepath.Join(dir, "a.sock")
	require.Eventually(t, func() bool {
		pid, _ := s.PID("a")
		_, err := os.Stat(sock)
		return pid != 0 && err == nil
	}, 30*time.Second, 5*time.Millisecond)
	t.Setenv(NotifySocketEnv, sock)
	require.NoError(t, Notify("READY=1"))
	time.Sleep(200 * time.Millisecond)
	state, _ := s.Status("a")
	assert.NotEqual(t, Running, state, "a READY=1 from another pid made the unit Running")
	require.NoError(t, s.Stop(testCtx(t), "a"))
	require.Error(t, <-started)
}

// recordingLauncher records each Spec it launches.
type recordingLauncher struct {
	Launcher
	mu    sync.Mutex
	specs []Spec
}

func (l *recordingLauncher) Launch(ctx context.Context, spec Spec) (Child, error) {
	l.mu.Lock()
	l.specs = append(l.specs, spec)
	l.mu.Unlock()
	return l.Launcher.Launch(ctx, spec)
}

func TestSupervisor_LaunchPassesEachChildItsNotifySocket(t *testing.T) {
	dir := shortSocketDir(t)
	launcher := &recordingLauncher{Launcher: &ExecLauncher{}}
	s := newSupervisor(t, Config{
		Units:      []Definition{helperUnit("a", "ready"), helperUnit("b", "ready")},
		RuntimeDir: dir,
		Launcher:   launcher,
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	require.NoError(t, s.Start(testCtx(t), "b"))
	launcher.mu.Lock()
	defer launcher.mu.Unlock()
	require.Len(t, launcher.specs, 2)
	assert.Equal(t, filepath.Join(dir, "a.sock"), launcher.specs[0].NotifySocket)
	assert.Equal(t, filepath.Join(dir, "b.sock"), launcher.specs[1].NotifySocket)
	assert.Equal(t, -1, launcher.specs[0].CgroupFD, "no cgroup manager means no leaf")
}

func TestSupervisor_StopRemovesTheNotifySocket(t *testing.T) {
	dir := shortSocketDir(t)
	s := newSupervisor(t, Config{Units: []Definition{helperUnit("a", "ready")}, RuntimeDir: dir})
	require.NoError(t, s.Start(testCtx(t), "a"))
	sock := filepath.Join(dir, "a.sock")
	require.FileExists(t, sock)
	pid, _ := s.PID("a")
	require.NoError(t, s.Stop(testCtx(t), "a"))
	assert.NoFileExists(t, sock)
	assert.True(t, processGone(pid), "the stopped unit's process still runs")
	state, err := s.Status("a")
	require.NoError(t, err)
	assert.Equal(t, Stopped, state)
}

func TestStopUnit_KillsAChildThatIgnoresTheGracefulStop(t *testing.T) {
	s := newSupervisor(t, Config{
		Units:       []Definition{helperUnit("a", "deaf")},
		StopTimeout: 300 * time.Millisecond,
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	pid, _ := s.PID("a")
	begin := time.Now()
	require.NoError(t, s.Stop(testCtx(t), "a"))
	assert.Less(t, time.Since(begin), 10*time.Second)
	assert.True(t, processGone(pid), "the unit that ignored SIGTERM was not killed")
}

// A Stop whose caller gives up during the graceful teardown still ends the
// run: the run itself publishes the end, so the unit is Stopped once its
// process is gone, and a later Start launches a new process rather than
// joining the dead run or reporting it running (#3689).
func TestStopThatTimesOut_ALaterStartLaunchesAFreshProcess(t *testing.T) {
	s := newSupervisor(t, Config{
		Units:       []Definition{helperUnit("a", "deaf")},
		StopTimeout: 500 * time.Millisecond,
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	first, _ := s.PID("a")

	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, s.Stop(short, "a"), context.DeadlineExceeded)

	require.NoError(t, s.Start(testCtx(t), "a"))
	second, _ := s.PID("a")
	assert.NotZero(t, second)
	assert.NotEqual(t, first, second, "Start joined the run a timed-out Stop was ending")
	assert.True(t, processGone(first), "the first process outlived its teardown")
	state, err := s.Status("a")
	require.NoError(t, err)
	assert.Equal(t, Running, state)

	// And with no Start after it, the abandoned Stop still leaves the unit
	// Stopped, not Running, once the process is gone.
	short2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	require.ErrorIs(t, s.Stop(short2, "a"), context.DeadlineExceeded)
	require.Eventually(t, func() bool {
		state, _ := s.Status("a")
		pid, _ := s.PID("a")
		return state == Stopped && pid == 0
	}, 10*time.Second, 10*time.Millisecond)
	assert.True(t, processGone(second))
}

// Readiness belongs to one launch: a Start while the unit waits out its
// backoff after a crash does not fail on the crashed launch's old READY=1,
// it waits for the next launch to report ready (#3689).
func TestStartDuringBackoff_WaitsForTheNextLaunchToBeReady(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "crashed")
	s := newSupervisor(t, Config{
		Units:          []Definition{helperUnit("a", "crashlater", unitHelperCounter+"="+marker)},
		RestartBackoff: 300 * time.Millisecond,
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	first, _ := s.PID("a")
	require.Eventually(t, func() bool {
		state, _ := s.Status("a")
		return state == Backoff
	}, 10*time.Second, time.Millisecond)

	require.NoError(t, s.Start(testCtx(t), "a"))
	state, err := s.Status("a")
	require.NoError(t, err)
	assert.Equal(t, Running, state)
	second, _ := s.PID("a")
	assert.NotZero(t, second)
	assert.NotEqual(t, first, second)
}

// descendantPid reads the pid a fork-mode helper wrote.
func descendantPid(t *testing.T, path string) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		pid = readCount(path)
		return pid > 0
	}, 10*time.Second, 5*time.Millisecond)
	return pid
}

// processDead is processGone, or a zombie no longer running.
func processDead(pid int) bool {
	if processGone(pid) {
		return true
	}
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return true
	}
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	return len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X")
}

// Stop ends the whole unit, not only its leader: a descendant left in the
// unit's process group is gone when Stop reports success (#3689).
func TestStop_EndsTheUnitsDescendants(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "descendant")
	s := newSupervisor(t, Config{Units: []Definition{helperUnit("a", "fork", unitHelperCounter+"="+marker)}})
	require.NoError(t, s.Start(testCtx(t), "a"))
	descendant := descendantPid(t, marker)
	require.False(t, processDead(descendant))

	require.NoError(t, s.Stop(testCtx(t), "a"))
	assert.True(t, processDead(descendant), "the unit's descendant outlived Stop")
}

// A leader that crashes leaves no descendant behind: the old workload is
// gone before the unit is relaunched, so two copies never run (#3689).
func TestCrashedLeader_DescendantsAreGoneBeforeTheRelaunch(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "descendant")
	s := newSupervisor(t, Config{
		Units:          []Definition{helperUnit("a", "forkcrash", unitHelperCounter+"="+marker)},
		RestartBackoff: time.Second,
		RestartBudget:  100,
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	first := descendantPid(t, marker)
	require.Eventually(t, func() bool {
		state, _ := s.Status("a")
		return state == Backoff
	}, 10*time.Second, time.Millisecond)
	assert.True(t, processDead(first), "the crashed leader's descendant outlived it into the backoff")
}

// noCgroupLauncher launches without the leaf descriptor, so a fake cgroup
// tree can stand in for the kernel's.
type noCgroupLauncher struct{ ExecLauncher }

func (l *noCgroupLauncher) Launch(ctx context.Context, spec Spec) (Child, error) {
	spec.CgroupFD = -1
	return l.ExecLauncher.Launch(ctx, spec)
}

// A leaf that never empties is a teardown failure: Stop returns it instead
// of reporting success, and the unit is left Failed, not Stopped (#3689).
func TestStop_ReportsALeafThatNeverEmpties(t *testing.T) {
	root := t.TempDir()
	s := newSupervisor(t, Config{
		Units:       []Definition{helperUnit("a", "ready")},
		Launcher:    &noCgroupLauncher{},
		Cgroups:     &CgroupManager{Root: root, Parent: "units"},
		StopTimeout: 200 * time.Millisecond,
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	leaf := filepath.Join(root, "units", "a")
	writeLeafFile(t, leaf, "cgroup.events", "populated 1\nfrozen 0\n")

	var teardown *UnitTeardownError
	require.ErrorAs(t, s.Stop(testCtx(t), "a"), &teardown)
	state, err := s.Status("a")
	assert.Equal(t, Failed, state)
	require.ErrorAs(t, err, &teardown)

	// Once the leaf is gone, the next Start launches again.
	require.NoError(t, os.RemoveAll(leaf))
	require.NoError(t, s.Start(testCtx(t), "a"))
}

// A crashed unit is torn down before its next launch, which can take
// StopTimeout; in that time it is Starting, and a Start waits instead of
// reporting a unit that is gone as running.
func TestCrashedUnit_IsNotRunningWhileItIsTornDown(t *testing.T) {
	root := t.TempDir()
	s := newSupervisor(t, Config{
		Units:       []Definition{helperUnit("a", "ready")},
		Launcher:    &noCgroupLauncher{},
		Cgroups:     &CgroupManager{Root: root, Parent: "units"},
		StopTimeout: 2 * time.Second,
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	writeLeafFile(t, filepath.Join(root, "units", "a"), "cgroup.events", "populated 1\nfrozen 0\n")
	pid, err := s.PID("a")
	require.NoError(t, err)
	require.NoError(t, syscall.Kill(pid, syscall.SIGKILL))

	for {
		pid, err = s.PID("a")
		require.NoError(t, err)
		if pid == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	state, _ := s.Status("a")
	require.Equal(t, Starting, state)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, s.Start(ctx, "a"), context.DeadlineExceeded)

	require.Eventually(t, func() bool {
		state, _ := s.Status("a")
		return state == Failed
	}, 10*time.Second, 10*time.Millisecond)
}

// identityLauncher records the notify socket a unit with its own identity
// is given, then launches it as the test's own user.
type identityLauncher struct {
	ExecLauncher
	mu       sync.Mutex
	gid      int
	sockMode os.FileMode
}

func (l *identityLauncher) Launch(ctx context.Context, spec Spec) (Child, error) {
	info, err := os.Stat(spec.NotifySocket)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.gid, l.sockMode = int(info.Sys().(*syscall.Stat_t).Gid), info.Mode().Perm()
	l.mu.Unlock()
	spec.Definition.User = nil
	return l.ExecLauncher.Launch(ctx, spec)
}

// A unit that runs under its own identity can reach its notify socket: the
// runtime directory is traversable and the socket belongs to the unit's
// group, mode 0660 (#3689).
func TestNotifySocket_ReachableByTheUnitsOwnIdentity(t *testing.T) {
	gid := os.Getegid()
	if groups, err := os.Getgroups(); err == nil {
		for _, g := range groups {
			if g != gid {
				gid = g
				break
			}
		}
	}
	def := helperUnit("a", "ready")
	def.User = &Identity{UID: uint32(os.Geteuid()), GID: uint32(gid)}
	launcher := &identityLauncher{}
	s := newSupervisor(t, Config{Units: []Definition{def}, Launcher: launcher})
	require.NoError(t, s.Start(testCtx(t), "a"))
	launcher.mu.Lock()
	defer launcher.mu.Unlock()
	assert.Equal(t, gid, launcher.gid)
	assert.Equal(t, os.FileMode(0o660), launcher.sockMode)

	fresh := New(Config{})
	dir, err := fresh.runtimeDir()
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	info, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(runtimeDirMode), info.Mode().Perm())

	configured := filepath.Join(t.TempDir(), "run", "units")
	_, err = New(Config{RuntimeDir: configured}).runtimeDir()
	require.NoError(t, err)
	info, err = os.Stat(configured)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(runtimeDirMode), info.Mode().Perm())
}

func TestCrashedUnit_IsRestartedWithGrowingBackoff(t *testing.T) {
	clock := &recordingClock{}
	s := newSupervisor(t, Config{
		Units:             []Definition{helperUnit("a", "crash")},
		Clock:             clock,
		RestartBackoff:    time.Millisecond,
		RestartBackoffMax: 4 * time.Millisecond,
		RestartBudget:     1000,
	})
	go func() { _ = s.Start(testCtx(t), "a") }()
	require.Eventually(t, func() bool { return len(clock.delaysUpTo(4*time.Millisecond)) >= 5 },
		30*time.Second, 5*time.Millisecond)
	got := clock.delaysUpTo(4 * time.Millisecond)[:5]
	ms := time.Millisecond
	assert.Equal(t, []time.Duration{ms, 2 * ms, 4 * ms, 4 * ms, 4 * ms}, got)
}

func TestCrashLoop_StopsAtTheRestartBudget(t *testing.T) {
	s := newSupervisor(t, Config{
		Units:         []Definition{helperUnit("a", "crash")},
		RestartBudget: 2,
	})
	err := s.Start(testCtx(t), "a")
	var exhausted *RestartBudgetExhaustedError
	require.ErrorAs(t, err, &exhausted)
	assert.Equal(t, "a", exhausted.Unit)
	assert.Equal(t, 3, exhausted.Restarts)
	assert.Equal(t, DefaultRestartWindow, exhausted.Window)
	var exited *UnitExitedError
	assert.ErrorAs(t, err, &exited, "the budget error unwraps to the last crash")
	state, err := s.Status("a")
	assert.Equal(t, Exhausted, state)
	require.ErrorAs(t, err, &exhausted)
	pid, _ := s.PID("a")
	assert.Zero(t, pid)
}

func TestSupervisor_ReportBudgetExhausted(t *testing.T) {
	logs := &syncBuffer{}
	s := newSupervisor(t, Config{
		Units:         []Definition{helperUnit("a", "crash")},
		RestartBudget: 1,
		Logger:        slog.New(slog.NewTextHandler(logs, nil)),
	})
	require.Error(t, s.Start(testCtx(t), "a"))
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, 1, strings.Count(logs.String(), "level=ERROR"), logs.String())
	assert.Equal(t, 1, strings.Count(logs.String(), "restart budget exhausted"))
}

func TestSupervisor_LogExitLogsOnlyAnError(t *testing.T) {
	logs := &syncBuffer{}
	s := newSupervisor(t, Config{
		Units:  []Definition{helperUnit("a", "ready")},
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	s.logExit(nil)
	assert.Empty(t, logs.String())
	s.logExit(errors.New("signal: killed"))
	assert.Equal(t, 1, strings.Count(logs.String(), "\n"), logs.String())
	assert.Contains(t, logs.String(), "level=DEBUG")
	assert.Contains(t, logs.String(), "signal: killed")
}

func TestCrashLoop_ExhaustedBudgetClosesTheNotifySocket(t *testing.T) {
	dir := shortSocketDir(t)
	s := newSupervisor(t, Config{
		Units:         []Definition{helperUnit("a", "crash")},
		RuntimeDir:    dir,
		RestartBudget: 1,
	})
	require.Error(t, s.Start(testCtx(t), "a"))
	assert.NoFileExists(t, filepath.Join(dir, "a.sock"))
}

func TestLongUptime_ClearsTheCrashHistory(t *testing.T) {
	clock := &manualClock{now: time.Unix(1_000_000, 0)}
	s := New(Config{
		Units:          []Definition{{Name: "a"}},
		Clock:          clock,
		RestartBudget:  1,
		RestartBackoff: time.Second,
		RestartWindow:  time.Minute,
		Logger:         slog.New(slog.NewTextHandler(&syncBuffer{}, nil)),
	})
	u := s.units["a"]
	crash := errors.New("crash")

	backoff, exhausted := s.noteRestart(u, crash)
	require.False(t, exhausted)
	assert.Equal(t, time.Second, backoff)

	// Up for longer than the window: the earlier crash is forgiven and the
	// backoff starts over.
	u.upSince = clock.Now()
	clock.advance(2 * time.Minute)
	backoff, exhausted = s.noteRestart(u, crash)
	require.False(t, exhausted)
	assert.Equal(t, time.Second, backoff)
	assert.Len(t, u.restarts, 1)

	// A second crash inside the window without a long uptime spends the
	// budget.
	clock.advance(time.Second)
	_, exhausted = s.noteRestart(u, crash)
	require.True(t, exhausted)
	state, err := s.Status("a")
	assert.Equal(t, Exhausted, state)
	var spent *RestartBudgetExhaustedError
	require.ErrorAs(t, err, &spent)
	assert.Equal(t, 2, spent.Restarts)
	assert.ErrorIs(t, err, crash)
}

func TestWatchdog_AMissedKeepAliveRestartsTheUnit(t *testing.T) {
	logs := &syncBuffer{}
	unit := helperUnit("a", "ready")
	unit.Watchdog = 300 * time.Millisecond
	s := newSupervisor(t, Config{
		Units:         []Definition{unit},
		RestartBudget: 100,
		Logger:        slog.New(slog.NewTextHandler(logs, nil)),
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	pid, _ := s.PID("a")
	newPid := awaitRelaunch(t, s, "a", pid)
	assert.NotEqual(t, pid, newPid)
	assert.True(t, processGone(pid) || pid == newPid, "the unit that missed its watchdog still runs")
	assert.Contains(t, logs.String(), "watchdog missed")
}

func TestWatchdog_KeepAlivesKeepTheUnitRunning(t *testing.T) {
	unit := helperUnit("a", "ready", unitHelperTick+"=20")
	unit.Watchdog = 500 * time.Millisecond
	s := newSupervisor(t, Config{Units: []Definition{unit}})
	require.NoError(t, s.Start(testCtx(t), "a"))
	pid, _ := s.PID("a")
	time.Sleep(1500 * time.Millisecond)
	state, err := s.Status("a")
	require.NoError(t, err)
	assert.Equal(t, Running, state)
	now, _ := s.PID("a")
	assert.Equal(t, pid, now, "a unit sending keep-alives was restarted")
}

func TestWatchdog_TheIntervalReachesTheUnit(t *testing.T) {
	launcher := &recordingLauncher{Launcher: &ExecLauncher{}}
	s := newSupervisor(t, Config{
		Units:            []Definition{helperUnit("a", "ready", unitHelperTick+"=20")},
		WatchdogInterval: 2 * time.Second,
		Launcher:         launcher,
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	launcher.mu.Lock()
	defer launcher.mu.Unlock()
	assert.Equal(t, 2*time.Second, launcher.specs[0].Definition.Watchdog, "the config default applies")
	assert.Contains(t, launchEnv(nil, launcher.specs[0]), WatchdogUsecEnv+"=2000000")
}

func TestStopDuringACrash_DoesNotLeaveARestartedOrphan(t *testing.T) {
	s := newSupervisor(t, Config{
		Units:          []Definition{helperUnit("a", "crash")},
		RestartBackoff: 50 * time.Millisecond,
		RestartBudget:  1000,
	})
	go func() { _ = s.Start(testCtx(t), "a") }()
	require.Eventually(t, func() bool {
		state, _ := s.Status("a")
		return state == Backoff
	}, 30*time.Second, time.Millisecond)
	require.NoError(t, s.Stop(testCtx(t), "a"))
	for i := 0; i < 20; i++ {
		pid, _ := s.PID("a")
		require.Zero(t, pid, "a unit stopped during its backoff was relaunched")
		state, _ := s.Status("a")
		require.Equal(t, Stopped, state)
		time.Sleep(10 * time.Millisecond)
	}
}

// gatedLauncher holds each launch until the test releases it, then launches
// with a context of its own, as a launch already past its last cancellation
// check would.
type gatedLauncher struct {
	release chan struct{}
	entered chan struct{}
	mu      sync.Mutex
	pids    []int
}

func (l *gatedLauncher) Launch(_ context.Context, spec Spec) (Child, error) {
	l.entered <- struct{}{}
	<-l.release
	child, err := (&ExecLauncher{}).Launch(context.Background(), spec)
	if err == nil {
		l.mu.Lock()
		l.pids = append(l.pids, child.PID())
		l.mu.Unlock()
	}
	return child, err
}

func TestLaunchRacingAStop_StopsTheChildInsteadOfPublishingIt(t *testing.T) {
	launcher := &gatedLauncher{release: make(chan struct{}), entered: make(chan struct{}, 1)}
	s := newSupervisor(t, Config{Units: []Definition{helperUnit("a", "ready")}, Launcher: launcher})
	started := make(chan error, 1)
	go func() { started <- s.Start(testCtx(t), "a") }()
	<-launcher.entered
	stopped := make(chan error, 1)
	go func() { stopped <- s.Stop(testCtx(t), "a") }()
	time.Sleep(50 * time.Millisecond)
	close(launcher.release)
	require.NoError(t, <-stopped)
	require.Error(t, <-started)
	launcher.mu.Lock()
	pids := launcher.pids
	launcher.mu.Unlock()
	require.Len(t, pids, 1)
	assert.True(t, processGone(pids[0]), "the child launched during a Stop was left running")
	state, _ := s.Status("a")
	assert.Equal(t, Stopped, state)
	pid, _ := s.PID("a")
	assert.Zero(t, pid)
}

func TestShutdown_StopsEveryUnitAndRefusesLaterStarts(t *testing.T) {
	b := helperUnit("b", "ready")
	b.After = []string{"a"}
	s := newSupervisor(t, Config{Units: []Definition{helperUnit("a", "ready"), b}})
	require.NoError(t, s.StartAll(testCtx(t)))
	pa, _ := s.PID("a")
	pb, _ := s.PID("b")
	require.NoError(t, s.Shutdown(testCtx(t)))
	assert.True(t, processGone(pa))
	assert.True(t, processGone(pb))
	var stopped *SupervisorStoppedError
	require.ErrorAs(t, s.Start(testCtx(t), "a"), &stopped)
}
