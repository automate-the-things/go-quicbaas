package unit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"golang.org/x/sys/unix"
)

// ExecLauncher does not execute a unit's command directly. It re-executes the
// running program under the name childArg0, already in the unit's cgroup leaf
// and under the unit's identity; that process confines itself and then
// executes the command, keeping its pid. RunChild is its entry point.
const childArg0 = "quicbaas-unit-child"

// The descriptors the child step receives. Both are closed when the unit's
// command is executed.
const (
	// childSpecFD holds the childSpec as JSON.
	childSpecFD = 3
	// childReportFD is a pipe on which a step that fails is reported as a
	// childFailure. Its end without one means the command was executed.
	childReportFD = 4
)

// childExitCode is the exit code of a child step that failed.
const childExitCode = 127

// ErrChildStepMissing is the cause of a refused launch in a program whose
// main does not call RunChild: re-executing it would run the program again
// instead of the unit.
var ErrChildStepMissing = errors.New("the program does not call unit.RunChild first in main")

// childStepPresent is set once RunChild has been called.
var childStepPresent atomic.Bool

// childSpec is what the child step does.
type childSpec struct {
	// Path and Args are the unit's command and its argument vector.
	Path string   `json:"path"`
	Args []string `json:"args"`
	// Parent is the supervisor's pid.
	Parent int `json:"parent"`
	// Seccomp is the unit's profile; nil installs no filter.
	Seccomp *specs.LinuxSeccomp `json:"seccomp,omitempty"`
}

// childFailure reports the step that failed.
type childFailure struct {
	Step   string        `json:"step"`
	Detail string        `json:"detail"`
	Errno  syscall.Errno `json:"errno,omitempty"`
}

// RunChild is the re-exec entry point of ExecLauncher. A program that starts
// units with it must call RunChild first thing in main, and in TestMain of a
// test binary. In a re-executed process it confines the process, executes the
// unit's command and never returns; in any other it does nothing.
func RunChild() {
	if len(os.Args) == 0 || os.Args[0] != childArg0 {
		childStepPresent.Store(true)
		return
	}
	// The attributes set below belong to the thread that executes the
	// command.
	runtime.LockOSThread()
	unix.CloseOnExec(childSpecFD)
	unix.CloseOnExec(childReportFD)
	step, err := runChildSteps()
	failure := childFailure{Step: step, Detail: err.Error()}
	_ = errors.As(err, &failure.Errno)
	_ = json.NewEncoder(os.NewFile(childReportFD, "report")).Encode(failure)
	os.Exit(childExitCode)
}

// runChildSteps confines this process and executes the unit's command. It
// returns only when a step fails, with that step's name; the filter is last,
// since a profile may refuse what the other steps need.
func runChildSteps() (string, error) {
	var spec childSpec
	if err := json.NewDecoder(os.NewFile(childSpecFD, "spec")).Decode(&spec); err != nil {
		return "read the launch", err
	}
	// The signal set at clone time belongs to the first thread, which need
	// not be this one.
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(parentDeathSignal), 0, 0, 0); err != nil {
		return "set the parent-death signal", err
	}
	if os.Getppid() != spec.Parent {
		return "set the parent-death signal", errors.New("the supervisor has ended")
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return "set no-new-privileges", err
	}
	if spec.Seccomp != nil {
		if err := installSeccomp(spec.Seccomp); err != nil {
			return "install the seccomp filter", err
		}
	}
	return "execute the command", syscall.Exec(spec.Path, spec.Args, os.Environ()) // #nosec G204 -- the command is the unit's definition
}

// startChild starts cmd through the child step and returns once cmd's command
// is executed. cmd is as exec.Command made it for the unit's command. When a
// step fails, or ctx ends first, nothing of the unit is left running.
//
// A profile that refuses the write of the report as well as the execution
// hides the failure: the unit is then seen to exit at once.
func startChild(ctx context.Context, cmd *exec.Cmd, profile *specs.LinuxSeccomp) error {
	if cmd.Err != nil {
		return cmd.Err
	}
	if !childStepPresent.Load() {
		return ErrChildStepMissing
	}
	if profile != nil {
		if err := checkSeccomp(profile); err != nil {
			return err
		}
	}
	specFile, err := childSpecFile(childSpec{Path: cmd.Path, Args: cmd.Args, Parent: os.Getpid(), Seccomp: profile})
	if err != nil {
		return err
	}
	defer func() { _ = specFile.Close() }()
	report, reportEnd, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = report.Close() }()

	cmd.Path = "/proc/self/exe"
	cmd.Args = []string{childArg0}
	cmd.ExtraFiles = []*os.File{specFile, reportEnd}
	err = cmd.Start()
	_ = reportEnd.Close()
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = report.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()
	data, err := io.ReadAll(report)
	if err == nil && len(data) == 0 {
		return nil
	}
	_ = signalGroup(cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Wait()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	var failure childFailure
	if err := json.Unmarshal(data, &failure); err != nil {
		return err
	}
	stepErr := &ChildStepError{Step: failure.Step, Cause: errors.New(failure.Detail)}
	if failure.Errno != 0 {
		stepErr.Cause = failure.Errno
	}
	return stepErr
}

// childSpecFile is an unnamed in-memory file that holds spec, positioned at
// its start.
func childSpecFile(spec childSpec) (*os.File, error) {
	fd, err := unix.MemfdCreate("unit-child", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, os.NewSyscallError("memfd_create", err)
	}
	file := os.NewFile(uintptr(fd), "unit-child")
	if err := json.NewEncoder(file).Encode(spec); err != nil {
		_ = file.Close()
		return nil, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
