package unit

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// childArg is the whole argument list of the child step.
const childArg = "quicbaas-unit-child"

// The descriptors the child step is started with.
const (
	childConfigFD  = 3
	childStatusFD  = 4
	childProgramFD = 5
)

// childStepReady is whether RunChild was called, so that this executable can
// be started again as the child step.
var childStepReady atomic.Bool

// RunChild is the child step of a confined unit. An executable whose
// ExecLauncher starts units with a Confinement calls it first in main: the
// launcher starts the same executable again, and that process confines itself
// here and becomes the unit's program. In any other process RunChild returns
// at once.
func RunChild() {
	childStepReady.Store(true)
	if len(os.Args) != 1 || os.Args[0] != childArg {
		return
	}
	// The rights of a thread are its own, and execve keeps those of the
	// thread that calls it.
	runtime.LockOSThread()
	for _, fd := range []int{childConfigFD, childStatusFD, childProgramFD} {
		unix.CloseOnExec(fd)
	}
	status := os.NewFile(childStatusFD, "status")
	st := &childState{status: status}
	failed := json.NewDecoder(os.NewFile(childConfigFD, "config")).Decode(&st.cfg)
	step := "read the config"
	if failed == nil {
		step, failed = runSteps(childSteps, st)
	}
	// Only a failure comes here: the last step becomes the program.
	report := childStatus{Step: step, Detail: failed.Error()}
	_ = errors.As(failed, &report.Errno)
	if err := json.NewEncoder(status).Encode(report); err != nil {
		fmt.Fprintf(os.Stderr, "unit: confine: %s: %v\n", step, failed)
	}
	os.Exit(127)
}

// childState is what the steps share.
type childState struct {
	cfg    childConfig
	status *os.File
}

// childStep is one step of the confinement.
type childStep struct {
	name string
	run  func(*childState) error
}

// childSteps are the steps between the clone and the unit's program. The
// order matters: the view and the network take the supervisor's rights, which
// the steps after them give up; the bounding set can be lowered only before
// the user changes, the ambient set raised only after; the user's change
// clears the parent-death signal; and the filter, which the unit's policy
// writes, may refuse every call but the last.
var childSteps = []childStep{
	{"network", setUpNetwork},
	{"view", buildView},
	{"file limit", restoreFileLimit},
	{"capability bounding set", lowerBoundingSet},
	{"user and group", becomeUser},
	{"capabilities", setCapabilities},
	{"parent-death signal", followParent},
	{"no new privileges", refuseNewPrivileges},
	{"seccomp filter and program", startProgram},
}

// runSteps runs the steps in order until one fails, and names it.
func runSteps(steps []childStep, st *childState) (string, error) {
	for _, step := range steps {
		if err := step.run(st); err != nil {
			return step.name, err
		}
	}
	return "", errors.New("the last step returned")
}

// restoreFileLimit gives the program the soft limit of open files this
// process was started with, which the Go runtime raised at its start.
// syscall.Exec restores it before it fails for want of a path; the runtime
// tells it to nobody else.
func restoreFileLimit(*childState) error {
	if err := syscall.Exec("", []string{""}, nil); !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("restore the limit of open files: %w", err)
	}
	return nil
}

// followParent has the kernel kill the unit when its supervisor dies.
func followParent(st *childState) error {
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(parentDeathSignal), 0, 0, 0); err != nil {
		return err
	}
	if os.Getppid() != st.cfg.ParentPID {
		return errors.New("the supervisor has ended")
	}
	return nil
}

func refuseNewPrivileges(*childState) error {
	return unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
}

// startProgram installs the filter and becomes the unit's program. Everything
// is made before the filter is on: after it this thread makes no call but
// execve, and the report should that fail, which the filter may refuse. The
// supervisor then sees the unit exit instead.
func startProgram(st *childState) error {
	path, err := unix.BytePtrFromString(st.cfg.Command)
	if err != nil {
		return err
	}
	args, err := syscall.SlicePtrFromStrings(st.cfg.Args)
	if err != nil {
		return fmt.Errorf("arguments: %w", err)
	}
	env, err := syscall.SlicePtrFromStrings(st.cfg.Env)
	if err != nil {
		return fmt.Errorf("environment: %w", err)
	}
	if st.cfg.Filter == nil || len(st.cfg.Filter.Program) == 0 {
		return errors.New("no filter")
	}
	filter := make([]unix.SockFilter, len(st.cfg.Filter.Program))
	for i, ins := range st.cfg.Filter.Program {
		filter[i] = unix.SockFilter{Code: ins.Op, Jt: ins.Jt, Jf: ins.Jf, K: ins.K}
	}
	prog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]} // #nosec G115 -- at most maxFilterLen
	// The error number takes the place of the blanks.
	failed := []byte(`{"Step":"start the program","Errno":    }`)
	digits := failed[len(failed)-5 : len(failed)-1]
	// Nothing of the supervisor's stays open in the program.
	if err := unix.CloseRange(3, ^uint(0)>>1, unix.CLOSE_RANGE_CLOEXEC); err != nil {
		return fmt.Errorf("close descriptors on exec: %w", err)
	}
	if err := json.NewEncoder(st.status).Encode(childStatus{Ready: true}); err != nil {
		return fmt.Errorf("report: %w", err)
	}
	// #nosec G103 -- the pointers are to memory this function holds
	if _, _, errno := unix.RawSyscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER,
		uintptr(st.cfg.Filter.Flags), uintptr(unsafe.Pointer(&prog))); errno != 0 {
		return fmt.Errorf("install the filter: %w", errno)
	}
	// #nosec G103 -- the pointers are to memory this function holds
	_, _, errno := unix.RawSyscall(unix.SYS_EXECVE, uintptr(unsafe.Pointer(path)),
		uintptr(unsafe.Pointer(&args[0])), uintptr(unsafe.Pointer(&env[0])))
	for i, n := len(digits)-1, uintptr(errno); n > 0 && i >= 0; i, n = i-1, n/10 {
		digits[i] = byte('0' + n%10)
	}
	// #nosec G103 -- the pointer is to memory this function holds
	_, _, _ = unix.RawSyscall(unix.SYS_WRITE, childStatusFD, uintptr(unsafe.Pointer(&failed[0])), uintptr(len(failed)))
	for {
		_, _, _ = unix.RawSyscall(unix.SYS_EXIT_GROUP, 127, 0, 0)
	}
}
