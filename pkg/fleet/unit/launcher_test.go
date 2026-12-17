package unit

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"
)

func TestLaunchEnv_ReplacesTheInheritedNotifySocketAndWatchdog(t *testing.T) {
	base := []string{"PATH=/bin", NotifySocketEnv + "=/old.sock", WatchdogUsecEnv + "=1", "HOME=/"}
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
	base := []string{NotifySocketEnv + "=/old.sock", WatchdogUsecEnv + "=1", "A=b"}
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
