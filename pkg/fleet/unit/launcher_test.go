package unit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestLaunchEnv_ReplacesTheInheritedNotifySocketAndWatchdog(t *testing.T) {
	base := []string{"PATH=/bin", NotifySocketEnv + "=/old.sock", WatchdogUsecEnv + "=1", "HOME=/", watchdogPidEnv + "=1"}
	spec := Spec{
		Definition:   Definition{Name: "a", Watchdog: 1500 * time.Millisecond},
		NotifySocket: "/new.sock",
	}
	got := launchEnv(base, spec)
	want := []string{"PATH=/bin", "HOME=/", NotifySocketEnv + "=/new.sock", WatchdogUsecEnv + "=1500000"}
	if !slices.Equal(got, want) {
		t.Fatalf("launchEnv = %q, want %q", got, want)
	}
	if base[1] != NotifySocketEnv+"=/old.sock" {
		t.Fatal("launchEnv modified its base")
	}
}

func TestLaunchEnv_NoWatchdogAndNoSocketDropBoth(t *testing.T) {
	base := []string{NotifySocketEnv + "=/old.sock", WatchdogUsecEnv + "=1", "A=b", watchdogPidEnv + "=1"}
	got := launchEnv(base, Spec{Definition: Definition{Name: "a"}})
	if !slices.Equal(got, []string{"A=b"}) {
		t.Fatalf("launchEnv = %q, want [A=b]", got)
	}
}

func TestExecLauncher_StartsTheUnitWithItsNotifySocket(t *testing.T) {
	path := shortSocketPath(t)
	s, err := ListenNotify(path, 0, -1)
	if err != nil {
		t.Fatalf("ListenNotify: %v", err)
	}
	defer func() { _ = s.Close() }()

	launcher := &ExecLauncher{}
	child, err := launcher.Launch(context.Background(), Spec{
		Definition: Definition{
			Name:    "helper",
			Command: os.Args[0],
			Args:    []string{"-test.run=^TestNotifyHelperChild$"},
			Env:     []string{notifyHelperEnv + "=READY=1"},
		},
		CgroupFD:     -1,
		NotifySocket: path,
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	s.SetPid(child.PID())
	m, err := s.Receive(time.Now().Add(10 * time.Second))
	if err != nil {
		_ = child.Signal(os.Kill)
		_ = child.Wait()
		t.Fatalf("Receive: %v", err)
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("child: %v", err)
	}
	if !m.Ready || m.Pid != child.PID() {
		t.Fatalf("got %+v, want Ready from pid %d", m, child.PID())
	}
}

// The supervisor alone signals a unit: a program that restores the default
// action after its first SIGTERM would be killed by a second one in the
// middle of its orderly stop.
func TestExecLauncher_CancellingTheContextDoesNotSignalTheUnit(t *testing.T) {
	path := shortSocketPath(t)
	s, err := ListenNotify(path, 0, -1)
	if err != nil {
		t.Fatalf("ListenNotify: %v", err)
	}
	defer func() { _ = s.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	child, err := (&ExecLauncher{}).Launch(ctx, Spec{
		Definition:   helperUnit("a", "ready"),
		CgroupFD:     -1,
		NotifySocket: path,
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	t.Cleanup(func() { _ = child.Signal(syscall.SIGKILL) })
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()

	// Once it is ready, the child handles SIGTERM.
	s.SetPid(child.PID())
	m, err := s.Receive(time.Now().Add(10 * time.Second))
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}
	if !m.Ready {
		t.Fatalf("got %+v, want Ready", m)
	}

	cancel()
	select {
	case err := <-exited:
		t.Fatalf("the unit ended when the context of its launch was cancelled: %v", err)
	case <-time.After(time.Second):
	}

	if err := child.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("Signal: %v", err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("the unit's exit after SIGTERM = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the unit did not end after SIGTERM")
	}
}

func TestExecLauncher_ACancelledContextStartsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	child, err := (&ExecLauncher{}).Launch(ctx, Spec{Definition: helperUnit("a", "ready"), CgroupFD: -1})
	if child != nil {
		_ = child.Signal(syscall.SIGKILL)
		_ = child.Wait()
		t.Fatalf("Launch with a cancelled context started pid %d", child.PID())
	}
	var want *UnitLaunchError
	if !errors.As(err, &want) || want.Unit != "a" {
		t.Fatalf("Launch error = %v, want *UnitLaunchError for a", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Launch error = %v, want it to match context.Canceled", err)
	}
}

func TestExecLauncher_RefusesAUnitWithoutACommand(t *testing.T) {
	_, err := (&ExecLauncher{}).Launch(context.Background(), Spec{Definition: Definition{Name: "a"}, CgroupFD: -1})
	var want *UnitLaunchError
	if !errors.As(err, &want) || want.Unit != "a" {
		t.Fatalf("Launch error = %v, want *UnitLaunchError for a", err)
	}
}

// A unit with an identity is dropped to it, with no supplementary groups.
func TestSysProcAttr_DropsToTheUnitsIdentity(t *testing.T) {
	attr := sysProcAttr(Spec{Definition: Definition{User: &Identity{UID: 1234, GID: 5678}}, CgroupFD: -1})
	if attr.Credential == nil || attr.Credential.Uid != 1234 || attr.Credential.Gid != 5678 || len(attr.Credential.Groups) != 0 {
		t.Fatalf("Credential = %+v", attr.Credential)
	}
	if sysProcAttr(Spec{CgroupFD: -1}).Credential != nil {
		t.Fatal("a unit without an identity was given one")
	}
}

func TestExecLauncher_ACgroupFDThatIsNotACgroupFailsTheLaunch(t *testing.T) {
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = dir.Close() }()
	_, err = (&ExecLauncher{}).Launch(context.Background(), Spec{
		Definition: Definition{Name: "a", Command: os.Args[0], Args: []string{"-test.run=^$"}},
		CgroupFD:   int(dir.Fd()),
	})
	var want *UnitLaunchError
	if !errors.As(err, &want) {
		t.Fatalf("Launch error = %v, want *UnitLaunchError: the unit must not run outside its leaf", err)
	}
}

// A process that is dead but not reaped is not left running: where nothing
// reaps orphans, a killed descendant stays a zombie, and a teardown that
// counted it would never end.
func TestExecChild_AZombieIsNotLeftRunning(t *testing.T) {
	cmd := exec.Command("sleep", "1000")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	child := &execChild{cmd: cmd}
	if err := child.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("Signal(0) on a running process = %v, want nil", err)
	}
	if err := syscall.Kill(cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := child.Signal(syscall.Signal(0))
		if errors.Is(err, os.ErrProcessDone) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Signal(0) on a zombie = %v, want os.ErrProcessDone", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
