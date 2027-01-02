package unit

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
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
// tells it to nobody else. It forgets the limit as it restores it, so the Exec
// in startProgram finds none to set: the limit stays as it is here, and no
// call to set it meets the filter.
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

// startProgram installs the filter and becomes the unit's program. What can be
// made before the filter is on is made before it: the filter may refuse every
// call but execve, and then the report of a failure is lost too.
//
// As read in Go 1.27 (syscall.Exec and the runtime beneath it), the library
// may make these calls of its own on this thread between the filter and
// execve:
//   - none to set the limit of open files: see restoreFileLimit;
//   - futex, sched_yield and nanosleep, where another thread of this process
//     holds a lock of the runtime or is starting a thread, which Exec waits
//     for;
//   - mmap, madvise and prctl (the name of a mapping), where the heap has no
//     room for Exec's copy of the path, the arguments and the environment.
//     The collector, which makes more calls than these, is off by then.
//
// A profile that kills on one of them can end the child step here. The
// program has not started then, and the supervisor sees the unit exit.
func startProgram(st *childState) error {
	// Exec refuses a NUL byte too, but only once the filter is on.
	if _, err := unix.BytePtrFromString(st.cfg.Command); err != nil {
		return err
	}
	if _, err := syscall.SlicePtrFromStrings(st.cfg.Args); err != nil {
		return fmt.Errorf("arguments: %w", err)
	}
	if _, err := syscall.SlicePtrFromStrings(st.cfg.Env); err != nil {
		return fmt.Errorf("environment: %w", err)
	}
	if st.cfg.Filter == nil || len(st.cfg.Filter.Program) == 0 {
		return errors.New("no filter")
	}
	filter := make([]unix.SockFilter, len(st.cfg.Filter.Program))
	for i, ins := range st.cfg.Filter.Program {
		filter[i] = unix.SockFilter{Code: ins.Op, Jt: ins.Jt, Jf: ins.Jf, K: ins.K}
	}
	prog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]} // at most maxFilterLen
	// A childStatus without its error number, and room for the longest one.
	failed := append(make([]byte, 0, 64), `{"Step":"start the program","Errno":`...)
	// The error number that goes there, made here as well.
	var errno syscall.Errno
	// This waits for a collection that runs and starts no other.
	debug.SetGCPercent(-1)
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
	// Exec returns only an error, and that is an error number: what it
	// refuses by itself was refused above.
	_ = errors.As(unix.Exec(st.cfg.Command, st.cfg.Args, st.cfg.Env), &errno)
	failed = append(strconv.AppendUint(failed, uint64(errno), 10), '}')
	_, _ = unix.Write(childStatusFD, failed)
	for {
		unix.Exit(127)
	}
}
