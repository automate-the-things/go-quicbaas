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

//go:build linux

package fleet

import (
	"context"
	"errors"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unit"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// eventLog is the order in which a daemon's parts started and stopped.
type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *eventLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

// loggedUnit is a unit process that runs until it is signalled, or, when it
// is deaf, until it is killed.
type loggedUnit struct {
	name   string
	log    *eventLog
	deaf   bool
	once   sync.Once
	exited chan struct{}
}

func (u *loggedUnit) PID() int { return os.Getpid() }

func (u *loggedUnit) Wait() error {
	<-u.exited
	return nil
}

func (u *loggedUnit) Signal(sig os.Signal) error {
	select {
	case <-u.exited:
		return os.ErrProcessDone
	default:
	}
	if sig == syscall.SIGKILL || (sig == syscall.SIGTERM && !u.deaf) {
		u.once.Do(func() {
			u.log.add("stop " + u.name)
			close(u.exited)
		})
	}
	return nil
}

// loggingLauncher launches a loggedUnit for every unit but the refused one.
type loggingLauncher struct {
	log     *eventLog
	refused string
	deaf    bool
}

var _ UnitSupervisor = (*unit.Supervisor)(nil)

var errUnitRefused = errors.New("no such image")

func (l *loggingLauncher) Launch(_ context.Context, spec unit.Spec) (unit.Child, error) {
	name := spec.Definition.Name
	if name == l.refused {
		return nil, errUnitRefused
	}
	l.log.add("start " + name)
	return &loggedUnit{name: name, log: l.log, deaf: l.deaf, exited: make(chan struct{})}, nil
}

// loggingSpawnServer logs its stop.
type loggingSpawnServer struct {
	fakeSpawnServer
	log *eventLog
	// onStart, when set, runs as the server starts.
	onStart func()
}

func (s *loggingSpawnServer) Start(ctx context.Context) error {
	if s.onStart != nil {
		s.onStart()
	}
	return s.fakeSpawnServer.Start(ctx)
}

func (s *loggingSpawnServer) Stop(ctx context.Context) error {
	s.log.add("stop spawn server")
	return s.fakeSpawnServer.Stop(ctx)
}

// newUnitDaemon is a daemon that owns the units db, web (after db) and cache,
// each ready as soon as it is started.
func newUnitDaemon(t *testing.T, cfg *Config, launcher *loggingLauncher, server *loggingSpawnServer) (*Daemon, *unit.Supervisor) {
	t.Helper()
	// Not t.TempDir: a notify socket's path has a length limit.
	dir, err := os.MkdirTemp("", "units")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })
	units := unit.New(unit.Config{
		Units: []unit.Definition{
			{Name: "db", Readiness: unit.ReadyOnStart},
			{Name: "web", Readiness: unit.ReadyOnStart, After: []string{"db"}},
			{Name: "cache", Readiness: unit.ReadyOnStart},
		},
		Launcher:       launcher,
		RestartBackoff: time.Millisecond,
		RestartBudget:  1,
		StopTimeout:    200 * time.Millisecond,
		RuntimeDir:     dir,
	})
	server.log = launcher.log
	d, err := NewDaemon(cfg, DaemonDeps{
		Runtime:     newTestRuntime(t),
		Enroller:    &fakeEnroller{identity: &orchestration.AgentIdentity{AgentID: "agent-test", TenantID: cfg.TenantID}},
		SpawnServer: server,
		Logger:      newTestLogger(t),
		Units:       units,
	})
	require.NoError(t, err)
	return d, units
}

func awaitUnit(t *testing.T, units *unit.Supervisor, name string, want unit.State) {
	t.Helper()
	require.Eventually(t, func() bool {
		// The error of a unit that is down is why it is down.
		state, _ := units.Status(name)
		return state == want
	}, 10*time.Second, time.Millisecond, "%s is not %s", name, want)
}

func TestDaemon_StopStopsUnitsInReverseOrder(t *testing.T) {
	t.Parallel()
	log := &eventLog{}
	d, units := newUnitDaemon(t, newTestConfig(t), &loggingLauncher{log: log}, &loggingSpawnServer{})
	require.NoError(t, d.Start(context.Background()))
	for _, name := range []string{"db", "web", "cache"} {
		awaitUnit(t, units, name, unit.Running)
	}
	started := log.all()
	require.Len(t, started, 3)

	require.NoError(t, d.Stop(context.Background()))
	want := []string{"stop spawn server"}
	for i := len(started) - 1; i >= 0; i-- {
		want = append(want, "stop "+started[i][len("start "):])
	}
	assert.Equal(t, want, log.all()[3:])

	var stopped *unit.SupervisorStoppedError
	require.ErrorAs(t, units.Start(context.Background(), "db"), &stopped, "a stopped daemon started a unit")
}

// A unit that cannot start leaves the node reachable and the units that do
// not depend on it running.
func TestDaemon_StartsWithAUnitThatCannotStart(t *testing.T) {
	t.Parallel()
	log := &eventLog{}
	d, units := newUnitDaemon(t, newTestConfig(t), &loggingLauncher{log: log, refused: "db"}, &loggingSpawnServer{})
	require.NoError(t, d.Start(context.Background()))
	assert.Equal(t, "running", d.State())
	awaitUnit(t, units, "db", unit.Exhausted)
	awaitUnit(t, units, "cache", unit.Running)
	state, err := units.Status("web")
	require.NoError(t, err)
	assert.Equal(t, unit.Stopped, state)

	require.NoError(t, d.Stop(context.Background()))
	assert.Equal(t, []string{"start cache", "stop spawn server", "stop cache"}, log.all())
}

// A daemon whose spawn server does not start leaves no unit behind, also when
// the context that ended its start has ended.
func TestDaemon_SpawnServerFailureStopsTheUnits(t *testing.T) {
	t.Parallel()
	log := &eventLog{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refused := errors.New("address in use")
	server := &loggingSpawnServer{fakeSpawnServer: fakeSpawnServer{startErr: refused}}
	d, units := newUnitDaemon(t, newTestConfig(t), &loggingLauncher{log: log}, server)
	server.onStart = func() {
		for _, name := range []string{"db", "web", "cache"} {
			awaitUnit(t, units, name, unit.Running)
		}
		cancel()
	}

	require.ErrorIs(t, d.Start(ctx), refused)
	assert.Equal(t, "failed", d.State())
	for _, name := range []string{"db", "web", "cache"} {
		state, err := units.Status(name)
		require.NoError(t, err)
		assert.Equal(t, unit.Stopped, state, name)
	}
	assert.Len(t, log.all(), 6)
}

// A unit that outlasts the shutdown grace is reported by Stop, beside the
// spawn server's own failure.
func TestDaemon_StopReportsAUnitThatDoesNotStop(t *testing.T) {
	t.Parallel()
	cfg := newTestConfig(t)
	cfg.ShutdownGrace = 20 * time.Millisecond
	refused := errors.New("drain failed")
	server := &loggingSpawnServer{fakeSpawnServer: fakeSpawnServer{stopErr: refused}}
	d, units := newUnitDaemon(t, cfg, &loggingLauncher{log: &eventLog{}, deaf: true}, server)
	require.NoError(t, d.Start(context.Background()))
	for _, name := range []string{"db", "web", "cache"} {
		awaitUnit(t, units, name, unit.Running)
	}

	err := d.Stop(context.Background())
	require.ErrorIs(t, err, refused)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	var op *OpError
	require.ErrorAs(t, err, &op)
	assert.Equal(t, "stop units", op.Op)
	assert.Equal(t, "stopped", d.State())

	// The supervisor still kills them after its own stop timeout.
	require.NoError(t, units.Shutdown(context.Background()))
}
