package unit

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"golang.org/x/sys/unix"
)

func TestMain(m *testing.M) {
	RunChild()
	os.Exit(m.Run())
}

// inspectEnv names the file to which a re-executed test binary writes what it
// sees of its own confinement.
const inspectEnv = "UNIT_INSPECT_FILE"

// confinement is what a unit sees of its own process.
type confinement struct {
	NoNewPrivs, Seccomp string
	DeathSignal         int32
	MkdirErrno          syscall.Errno
	OpenFDs             []string
	Args                []string
}

// The inspection runs in init, which is on the first thread of the process:
// the parent-death signal is an attribute of a thread.
func init() {
	path := os.Getenv(inspectEnv)
	if path == "" || os.Args[0] == childArg0 {
		return
	}
	var c confinement
	status, _ := os.ReadFile("/proc/thread-self/status")
	for _, line := range strings.Split(string(status), "\n") {
		key, value, _ := strings.Cut(line, ":")
		switch key {
		case "NoNewPrivs":
			c.NoNewPrivs = strings.TrimSpace(value)
		case "Seccomp":
			c.Seccomp = strings.TrimSpace(value)
		}
	}
	_ = unix.Prctl(unix.PR_GET_PDEATHSIG, uintptr(unsafe.Pointer(&c.DeathSignal)), 0, 0, 0)
	_ = errors.As(syscall.Mkdir(path+".dir", 0o700), &c.MkdirErrno)
	for _, fd := range []string{"3", "4"} {
		if target, err := os.Readlink("/proc/self/fd/" + fd); err == nil && (strings.HasPrefix(target, "pipe:") || strings.Contains(target, "unit-child")) {
			c.OpenFDs = append(c.OpenFDs, target)
		}
	}
	c.Args = os.Args
	data, _ := json.Marshal(c)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		os.Exit(5)
	}
	os.Exit(0)
}

// inspect launches a unit with profile and returns what it saw.
func inspect(t *testing.T, profile *specs.LinuxSeccomp) confinement {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seen")
	child, err := (&ExecLauncher{}).Launch(context.Background(), Spec{
		Definition: Definition{Name: "a", Command: os.Args[0], Args: []string{"one", "two"}, Env: []string{inspectEnv + "=" + path}, Seccomp: profile},
		CgroupFD:   -1,
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("the unit's exit: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var c confinement
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// refuseMkdir allows every system call but mkdir, which fails with EXDEV, an
// error mkdir never returns by itself.
func refuseMkdir() *specs.LinuxSeccomp {
	errno := uint(syscall.EXDEV)
	return &specs.LinuxSeccomp{
		DefaultAction: specs.ActAllow,
		Syscalls:      []specs.LinuxSyscall{{Names: []string{"mkdir", "mkdirat"}, Action: specs.ActErrno, ErrnoRet: &errno}},
	}
}

func TestExecLauncher_NoNewPrivileges(t *testing.T) {
	c := inspect(t, nil)
	if c.NoNewPrivs != "1" {
		t.Errorf("NoNewPrivs = %q, want 1", c.NoNewPrivs)
	}
	if c.DeathSignal != int32(parentDeathSignal) {
		t.Errorf("parent-death signal = %d, want %d", c.DeathSignal, parentDeathSignal)
	}
	if len(c.OpenFDs) != 0 {
		t.Errorf("the unit inherited the child step's descriptors: %v", c.OpenFDs)
	}
	if want := []string{os.Args[0], "one", "two"}; strings.Join(c.Args, " ") != strings.Join(want, " ") {
		t.Errorf("arguments = %v, want %v", c.Args, want)
	}
	if c.MkdirErrno != 0 {
		t.Errorf("mkdir without a profile = %v, want success", c.MkdirErrno)
	}
}

func TestExecLauncher_SeccompProfileIsApplied(t *testing.T) {
	if !seccompSupported {
		refusedWithoutSeccomp(t)
		return
	}
	c := inspect(t, refuseMkdir())
	if c.Seccomp != "2" {
		t.Errorf("Seccomp mode = %q, want 2 (filter)", c.Seccomp)
	}
	if c.MkdirErrno != syscall.EXDEV {
		t.Errorf("mkdir = %v, want the profile's EXDEV", c.MkdirErrno)
	}
}

// launchRefused launches def and returns the error of its refusal.
func launchRefused(t *testing.T, def Definition) error {
	t.Helper()
	child, err := (&ExecLauncher{}).Launch(context.Background(), Spec{Definition: def, CgroupFD: -1})
	if child != nil {
		_ = child.Signal(syscall.SIGKILL)
		_ = child.Wait()
		t.Fatal("the unit was started")
	}
	var want *UnitLaunchError
	if !errors.As(err, &want) {
		t.Fatalf("Launch error = %v, want *UnitLaunchError", err)
	}
	return err
}

// refusedWithoutSeccomp checks that a build that cannot install a filter
// refuses to launch a unit with a profile.
func refusedWithoutSeccomp(t *testing.T) {
	t.Helper()
	def := helperUnit("a", "ready")
	def.Seccomp = refuseMkdir()
	if err := launchRefused(t, def); !errors.Is(err, ErrSeccompUnsupported) {
		t.Errorf("without seccomp support: %v, want ErrSeccompUnsupported", err)
	}
}

func TestExecLauncher_ProfileThatCannotBeInstalledRefused(t *testing.T) {
	supported := seccompSupported
	t.Cleanup(func() { seccompSupported = supported })

	seccompSupported = false
	refusedWithoutSeccomp(t)

	def := helperUnit("a", "ready")
	seccompSupported = true
	for name, tc := range map[string]struct {
		profile specs.LinuxSeccomp
		want    error
	}{
		"empty":           {specs.LinuxSeccomp{}, ErrSeccompEmpty},
		"listener":        {specs.LinuxSeccomp{DefaultAction: specs.ActAllow, ListenerPath: "/run/x"}, ErrSeccompNotify},
		"default notify":  {specs.LinuxSeccomp{DefaultAction: specs.ActNotify}, ErrSeccompNotify},
		"notify one call": {specs.LinuxSeccomp{DefaultAction: specs.ActAllow, Syscalls: []specs.LinuxSyscall{{Names: []string{"mkdir"}, Action: specs.ActNotify}}}, ErrSeccompNotify},
	} {
		def.Seccomp = &tc.profile
		if err := launchRefused(t, def); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	def.Seccomp = &specs.LinuxSeccomp{DefaultAction: "SCMP_ACT_UNKNOWN"}
	_ = launchRefused(t, def)
}

// A command that cannot be executed is a launch that failed, not a unit that
// exited.
func TestExecLauncher_ACommandThatCannotBeExecutedFailsTheLaunch(t *testing.T) {
	err := launchRefused(t, Definition{Name: "a", Command: filepath.Join(t.TempDir(), "missing")})
	var step *ChildStepError
	if !errors.As(err, &step) || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Launch error = %v, want a *ChildStepError that is fs.ErrNotExist", err)
	}
	if err := launchRefused(t, Definition{Name: "a", Command: "no-such-command-on-the-path"}); err == nil {
		t.Fatal("no error")
	}
}

func TestExecLauncher_AProgramWithoutTheChildStepIsRefused(t *testing.T) {
	childStepPresent.Store(false)
	t.Cleanup(func() { childStepPresent.Store(true) })
	if err := launchRefused(t, helperUnit("a", "ready")); !errors.Is(err, ErrChildStepMissing) {
		t.Fatalf("Launch error = %v, want ErrChildStepMissing", err)
	}
}

// A launch whose context ends while the child step still runs is given up,
// and its process is gone.
func TestExecLauncher_AContextThatEndsDuringTheChildStepStartsNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seen")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), inspectEnv+"="+path)
	cmd.SysProcAttr = sysProcAttr(Spec{CgroupFD: -1})
	if err := startChild(ctx, cmd, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("startChild = %v, want context.Canceled", err)
	}
	if cmd.ProcessState == nil {
		t.Fatal("the child step was not reaped")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the unit's command ran: %v", err)
	}
}
