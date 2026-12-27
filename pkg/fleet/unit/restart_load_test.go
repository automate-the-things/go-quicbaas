package unit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// loadUnits are four helper units, b started after a and d after c. Each
// sends READY=1, then WATCHDOG=1 and a counter every few milliseconds, with
// some work per tick.
var loadUnits = []struct{ name, after string }{{"a", ""}, {"b", "a"}, {"c", ""}, {"d", "c"}}

// loadNode starts the load units and polls the supervisor from several
// goroutines until the test ends; it returns the supervisor and each unit's
// counter file.
func loadNode(t *testing.T) (*Supervisor, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	counters := make(map[string]string, len(loadUnits))
	var defs []Definition
	for _, lu := range loadUnits {
		counters[lu.name] = filepath.Join(dir, lu.name+".count")
		def := helperUnit(lu.name, "ready", unitHelperTick+"=5", unitHelperCounter+"="+counters[lu.name])
		def.Watchdog = 2 * time.Second
		if lu.after != "" {
			def.After = []string{lu.after}
		}
		defs = append(defs, def)
	}
	s := newSupervisor(t, Config{Units: defs, RestartBudget: 1})
	for _, lu := range loadUnits {
		require.NoError(t, s.Start(testCtx(t), lu.name))
	}

	// Callers of the supervisor that never stop asking about every unit.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for _, lu := range loadUnits {
					_, _ = s.Status(lu.name)
					_, _ = s.PID(lu.name)
				}
			}
		}()
	}
	t.Cleanup(func() { close(stop); wg.Wait() })
	return s, counters
}

func readCount(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(string(b))
	if err != nil {
		return 0
	}
	return n
}

// snapshot returns each unit's pid and counter, requiring every unit to be
// Running.
func snapshot(t *testing.T, s *Supervisor, counters map[string]string) (map[string]int, map[string]int) {
	t.Helper()
	pids, counts := map[string]int{}, map[string]int{}
	for _, lu := range loadUnits {
		state, err := s.Status(lu.name)
		require.NoError(t, err)
		require.Equal(t, Running, state, lu.name)
		pids[lu.name], _ = s.PID(lu.name)
		require.NotZero(t, pids[lu.name], lu.name)
		counts[lu.name] = readCount(counters[lu.name])
	}
	return pids, counts
}

// restartEachInTurn bounces every unit in turn with bounce and checks that
// only that unit got a new process while every other unit kept its process,
// stayed Running and kept counting.
func restartEachInTurn(t *testing.T, bounce func(s *Supervisor, name string) error) {
	s, counters := loadNode(t)
	for _, target := range loadUnits {
		before, counts := snapshot(t, s, counters)
		require.NoError(t, bounce(s, target.name), target.name)

		after, _ := snapshot(t, s, counters)
		assert.NotEqual(t, before[target.name], after[target.name], "%s kept its pid", target.name)
		assert.True(t, processGone(before[target.name]), "%s's old process still runs", target.name)
		for _, other := range loadUnits {
			if other.name == target.name {
				continue
			}
			assert.Equal(t, before[other.name], after[other.name], "%s was restarted with %s", other.name, target.name)
			path, was := counters[other.name], counts[other.name]
			assert.Eventually(t, func() bool { return readCount(path) > was }, 10*time.Second, 5*time.Millisecond,
				"%s stopped counting while %s restarted", other.name, target.name)
		}
		// The new process counts too: its file is written afresh. A unit
		// writes its first count only on its first tick, after READY=1, so
		// one stopped before that tick may have left no file to remove.
		if err := os.Remove(counters[target.name]); !errors.Is(err, os.ErrNotExist) {
			require.NoError(t, err)
		}
		require.Eventually(t, func() bool { return readCount(counters[target.name]) > 0 }, 10*time.Second, 5*time.Millisecond)
	}
	// The supervisor itself never stopped: it still starts units.
	require.NoError(t, s.Start(testCtx(t), "a"))
	_, _ = snapshot(t, s, counters)
}

func TestSupervisor_RestartsEveryUnitInTurnUnderLoad(t *testing.T) {
	restartEachInTurn(t, func(s *Supervisor, name string) error {
		return s.Restart(context.Background(), name)
	})
}

func TestSupervisor_StopAndStartOneUnitLeavesTheOthersRunning(t *testing.T) {
	restartEachInTurn(t, func(s *Supervisor, name string) error {
		if err := s.Stop(context.Background(), name); err != nil {
			return err
		}
		if state, err := s.Status(name); err != nil || state != Stopped {
			return &UnitLaunchError{Unit: name, Cause: err}
		}
		return s.Start(context.Background(), name)
	})
}

// An operator stops a dependency while its dependent stays up: restarting
// the dependent under load neither brings the dependency back nor touches
// the dependent or any other unit; it is refused (#3689).
func TestSupervisor_RestartLeavesADeliberatelyStoppedDependencyDown(t *testing.T) {
	s, counters := loadNode(t)
	require.NoError(t, s.Stop(testCtx(t), "a"))
	before, counts := map[string]int{}, map[string]int{}
	for _, name := range []string{"b", "c", "d"} {
		before[name], _ = s.PID(name)
		require.NotZero(t, before[name], name)
		counts[name] = readCount(counters[name])
	}

	var notReady *DependencyNotReadyError
	require.ErrorAs(t, s.Restart(testCtx(t), "b"), &notReady)
	assert.Equal(t, "a", notReady.Dependency)
	require.ErrorAs(t, s.Start(testCtx(t), "b"), &notReady)

	state, err := s.Status("a")
	require.NoError(t, err)
	assert.Equal(t, Stopped, state, "a stopped dependency was started again")
	pid, _ := s.PID("a")
	assert.Zero(t, pid)
	for _, name := range []string{"b", "c", "d"} {
		pid, _ := s.PID(name)
		assert.Equal(t, before[name], pid, "%s was touched by the refused restart", name)
		path, was := counters[name], counts[name]
		assert.Eventually(t, func() bool { return readCount(path) > was }, 10*time.Second, 5*time.Millisecond,
			"%s stopped counting", name)
	}
}
