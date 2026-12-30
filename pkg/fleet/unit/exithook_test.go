package unit

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errFakeHook = errors.New("fake hook failure")

// receive returns the next value of c.
func receive[V any](t *testing.T, c <-chan V, what string) V {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(30 * time.Second):
		t.Fatalf("%s did not happen", what)
		panic("unreachable")
	}
}

// async runs call and returns the channel its error arrives on.
func async(call func() error) <-chan error {
	result := make(chan error, 1)
	go func() { result <- call() }()
	return result
}

// The exit hook runs once a launch is gone and before the next one, and also
// after the last launch: the one that spent the budget and the one a Stop
// ended.
func TestSupervisor_ExitHookRunsBeforeTheRelaunch(t *testing.T) {
	exits, release := make(chan Exit), make(chan struct{})
	s, clock, launcher := fakeNode(t, Config{
		Units:         []Definition{fakeUnit("a")},
		RestartBudget: 1,
		ExitHook: func(_ context.Context, exit Exit) error {
			exits <- exit
			<-release
			return nil
		},
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	dir, err := s.runtimeDir()
	require.NoError(t, err)
	socket := filepath.Join(dir, "a.sock")
	child := launcher.next(t, "a")
	require.FileExists(t, socket)

	child.exit(errFakeCrash)
	exit := receive(t, exits, "the exit hook after a crash")
	assert.Equal(t, "a", exit.Unit)
	assert.Equal(t, child.PID(), exit.PID)
	assert.ErrorIs(t, exit.Cause, errFakeCrash)
	assert.NoFileExists(t, socket, "the hook ran before the teardown was done")
	state, err := s.Status("a")
	require.NoError(t, err)
	assert.Equal(t, Starting, state, "the unit went on while its hook ran")
	launcher.notLaunched(t, "a")

	release <- struct{}{}
	clock.fire(t, testBackoff)
	child = launcher.next(t, "a")
	awaitState(t, s, "a", Running)

	child.exit(errFakeCrash)
	exit = receive(t, exits, "the exit hook after the budget was spent")
	assert.ErrorIs(t, exit.Cause, errFakeCrash)
	release <- struct{}{}
	awaitState(t, s, "a", Exhausted)

	require.NoError(t, s.Start(testCtx(t), "a"))
	launcher.next(t, "a")
	stopped := async(func() error { return s.Stop(testCtx(t), "a") })
	exit = receive(t, exits, "the exit hook after a Stop")
	assert.NoError(t, exit.Cause)
	assert.Empty(t, stopped, "the Stop did not wait for the hook")
	release <- struct{}{}
	require.NoError(t, receive(t, stopped, "the end of the Stop"))
}

// A hook that fails is logged and reported and keeps nothing from happening;
// the next hook that succeeds clears the report.
func TestSupervisor_AFailedExitHookIsLoggedAndReported(t *testing.T) {
	results := make(chan error, 2)
	logs := &syncBuffer{}
	s, clock, launcher := fakeNode(t, Config{
		Units:    []Definition{fakeUnit("a")},
		Logger:   slog.New(slog.NewTextHandler(logs, nil)),
		ExitHook: func(context.Context, Exit) error { return <-results },
	})
	require.NoError(t, s.Start(testCtx(t), "a"))

	results <- errFakeHook
	launcher.next(t, "a").exit(errFakeCrash)
	clock.fire(t, testBackoff)
	launcher.next(t, "a")
	awaitState(t, s, "a", Running)
	report, err := s.Report("a")
	require.NoError(t, err)
	var failed *ExitHookError
	require.ErrorAs(t, report.ExitHookError, &failed)
	assert.Equal(t, "a", failed.Unit)
	require.ErrorIs(t, failed, errFakeHook)
	assert.Contains(t, logs.String(), errFakeHook.Error())

	results <- nil
	require.NoError(t, s.Stop(testCtx(t), "a"))
	report, err = s.Report("a")
	require.NoError(t, err)
	assert.NoError(t, report.ExitHookError)
}

// A hook that does not return holds a Stop no longer than StopTimeout, and
// the unit is not launched beside it.
func TestSupervisor_AnExitHookThatHangsDoesNotHoldAStop(t *testing.T) {
	const stopTimeout = 7 * time.Second
	entered, cancelled, release := make(chan struct{}, 2), make(chan struct{}, 2), make(chan struct{})
	launchedBeside := make(chan bool, 2)
	var launcher *fakeLauncher
	s, clock, fake := fakeNode(t, Config{
		Units:       []Definition{fakeUnit("a")},
		StopTimeout: stopTimeout,
		ExitHook: func(ctx context.Context, _ Exit) error {
			entered <- struct{}{}
			<-ctx.Done()
			cancelled <- struct{}{}
			<-release
			launchedBeside <- len(launcher.launches("a")) > 0
			return nil
		},
	})
	launcher = fake
	require.NoError(t, s.Start(testCtx(t), "a"))
	launcher.next(t, "a")

	stopped := async(func() error { return s.Stop(testCtx(t), "a") })
	receive(t, entered, "the exit hook")
	clock.fire(t, stopTimeout)
	require.NoError(t, receive(t, stopped, "the end of the Stop"))
	receive(t, cancelled, "the end of the hook's context")
	report, err := s.Report("a")
	require.NoError(t, err)
	assert.Equal(t, Stopped, report.State)
	var failed *ExitHookError
	require.ErrorAs(t, report.ExitHookError, &failed)

	// A run that waits for the hook can be stopped as well.
	started := async(func() error { return s.Start(testCtx(t), "a") })
	awaitState(t, s, "a", Starting)
	require.NoError(t, s.Stop(testCtx(t), "a"))
	require.Error(t, receive(t, started, "the end of the stopped Start"))

	started = async(func() error { return s.Start(testCtx(t), "a") })
	awaitState(t, s, "a", Starting)
	close(release)
	require.NoError(t, receive(t, started, "the Start after the hook returned"))
	assert.False(t, receive(t, launchedBeside, "the end of the hook"), "the unit was launched beside its hook")

	// Leave the node to its cleanup with nothing running.
	launcher.next(t, "a")
	stopped = async(func() error { return s.Stop(testCtx(t), "a") })
	receive(t, entered, "the exit hook of the last run")
	clock.fire(t, stopTimeout)
	require.NoError(t, receive(t, stopped, "the end of the last Stop"))
}
