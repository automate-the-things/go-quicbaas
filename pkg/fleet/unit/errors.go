package unit

import (
	"fmt"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unitreport"
)

// UnknownUnitError names a unit the supervisor does not know.
type UnknownUnitError struct {
	Unit string
}

func (e *UnknownUnitError) Error() string {
	return fmt.Sprintf("unit: unknown unit %q", e.Unit)
}

// Is reports the error's class, unitreport.ErrUnknownUnit.
func (e *UnknownUnitError) Is(target error) bool { return target == unitreport.ErrUnknownUnit }

// UnitTeardownError is a unit whose processes could not all be ended: a
// process outlived SIGKILL of its group, or its cgroup leaf would not empty
// or be removed. Part of the unit may still run.
type UnitTeardownError struct {
	Unit  string
	Cause error
}

func (e *UnitTeardownError) Error() string {
	return fmt.Sprintf("unit: teardown of %q: %v", e.Unit, e.Cause)
}

func (e *UnitTeardownError) Unwrap() error { return e.Cause }

// DependencyNotReadyError is a unit that was not started because a unit in
// its After is not running: single-unit operations never start another
// unit, so the dependency has to be started on its own first (StartAll
// starts a node in order). Cause is why the dependency is not ready, nil
// when it was simply not started.
type DependencyNotReadyError struct {
	Unit       string
	Dependency string
	Cause      error
}

func (e *DependencyNotReadyError) Error() string {
	if e.Cause == nil {
		return fmt.Sprintf("unit: %q waits for %q, which is not started", e.Unit, e.Dependency)
	}
	return fmt.Sprintf("unit: %q waits for %q: %v", e.Unit, e.Dependency, e.Cause)
}

func (e *DependencyNotReadyError) Unwrap() error { return e.Cause }

// Is reports the error's class, unitreport.ErrRefused.
func (e *DependencyNotReadyError) Is(target error) bool { return target == unitreport.ErrRefused }

// InvalidUnitNameError is a unit name that cannot name the unit's own notify
// socket and cgroup leaf, or that another unit of the node already uses.
type InvalidUnitNameError struct {
	Unit   string
	Reason string
}

func (e *InvalidUnitNameError) Error() string {
	return fmt.Sprintf("unit: invalid unit name %q: %s", e.Unit, e.Reason)
}

// UnitInUseError is a unit that was not removed because other units name it
// in their After; Dependents are those units.
type UnitInUseError struct {
	Unit       string
	Dependents []string
}

func (e *UnitInUseError) Error() string {
	return fmt.Sprintf("unit: %q is not removed: %s start after it", e.Unit, strings.Join(e.Dependents, ", "))
}

// NoLauncherError is a unit of a class the supervisor has no launcher for.
type NoLauncherError struct {
	Unit  string
	Class string
}

func (e *NoLauncherError) Error() string {
	return fmt.Sprintf("unit: %q is of class %q, which has no launcher", e.Unit, e.Class)
}

// UnitLaunchError is a unit whose process could not be started.
type UnitLaunchError struct {
	Unit  string
	Cause error
}

func (e *UnitLaunchError) Error() string {
	return fmt.Sprintf("unit: launch %q: %v", e.Unit, e.Cause)
}

func (e *UnitLaunchError) Unwrap() error { return e.Cause }

// ChildStepError is a step of a unit's confinement, or the execution of its
// command, that failed; nothing of the unit ran.
type ChildStepError struct {
	Step  string
	Cause error
}

func (e *ChildStepError) Error() string {
	return fmt.Sprintf("unit: %s: %v", e.Step, e.Cause)
}

func (e *ChildStepError) Unwrap() error { return e.Cause }

// ExitHookError is an exit hook that failed or did not return in time.
type ExitHookError struct {
	Unit  string
	Cause error
}

func (e *ExitHookError) Error() string {
	return fmt.Sprintf("unit: exit hook of %q: %v", e.Unit, e.Cause)
}

func (e *ExitHookError) Unwrap() error { return e.Cause }

// UnitExitedError is a unit whose process exited while the supervisor
// expected it to run; Cause is the wait status, nil for a clean exit.
type UnitExitedError struct {
	Unit  string
	Cause error
}

func (e *UnitExitedError) Error() string {
	if e.Cause == nil {
		return fmt.Sprintf("unit: %q exited", e.Unit)
	}
	return fmt.Sprintf("unit: %q exited: %v", e.Unit, e.Cause)
}

func (e *UnitExitedError) Unwrap() error { return e.Cause }

// WatchdogMissedError is a unit that sent no WATCHDOG=1 within its interval.
type WatchdogMissedError struct {
	Unit     string
	Interval time.Duration
}

func (e *WatchdogMissedError) Error() string {
	return fmt.Sprintf("unit: %q missed its watchdog (interval %s)", e.Unit, e.Interval)
}

// WatchdogIntervalInvalidError is a watchdog interval that is not positive.
type WatchdogIntervalInvalidError struct {
	Interval time.Duration
}

func (e *WatchdogIntervalInvalidError) Error() string {
	return fmt.Sprintf("unit: watchdog interval %s is not positive", e.Interval)
}

// RestartBudgetExhaustedError is a unit that crashed more often than its
// restart budget allows inside the budget's window; the unit is left down.
type RestartBudgetExhaustedError struct {
	Unit     string
	Restarts int
	Window   time.Duration
	Last     error
}

func (e *RestartBudgetExhaustedError) Error() string {
	return fmt.Sprintf("unit: %q exhausted its restart budget (%d restarts in %s), left down: last exit: %v",
		e.Unit, e.Restarts, e.Window, e.Last)
}

func (e *RestartBudgetExhaustedError) Unwrap() error { return e.Last }

// Is reports the error's class, unitreport.ErrRefused.
func (e *RestartBudgetExhaustedError) Is(target error) bool { return target == unitreport.ErrRefused }

// SupervisorStoppedError is a request made after Shutdown.
type SupervisorStoppedError struct{}

func (e *SupervisorStoppedError) Error() string { return "unit: supervisor is stopped" }

// Is reports the error's class, unitreport.ErrRefused.
func (e *SupervisorStoppedError) Is(target error) bool { return target == unitreport.ErrRefused }

// DependencyCycleError is a set of units whose supervision.after lists form a
// cycle; Units names the units in the cycle, in order.
type DependencyCycleError struct {
	Units []string
}

func (e *DependencyCycleError) Error() string {
	return fmt.Sprintf("unit: dependency cycle: %s", strings.Join(e.Units, " -> "))
}

// Is reports the error's class, unitreport.ErrRefused.
func (e *DependencyCycleError) Is(target error) bool { return target == unitreport.ErrRefused }

// CgroupError is a failed operation on a unit's cgroup.
type CgroupError struct {
	Path  string
	Op    string
	Cause error
}

func (e *CgroupError) Error() string {
	return fmt.Sprintf("unit: cgroup %s %s: %v", e.Op, e.Path, e.Cause)
}

func (e *CgroupError) Unwrap() error { return e.Cause }

// CgroupFormatError is a cgroup interface file whose content does not parse.
type CgroupFormatError struct {
	Path string
	Line string
}

func (e *CgroupFormatError) Error() string {
	return fmt.Sprintf("unit: cgroup file %s: malformed line %q", e.Path, e.Line)
}

// NotifyEmptyError is a notify datagram with no assignment.
type NotifyEmptyError struct{}

func (e *NotifyEmptyError) Error() string { return "unit: empty notify datagram" }

// NotifyMalformedError is a notify datagram line that does not parse.
type NotifyMalformedError struct {
	Line   string
	Reason string
}

func (e *NotifyMalformedError) Error() string {
	return fmt.Sprintf("unit: malformed notify line %q: %s", e.Line, e.Reason)
}

// NotifySocketError is a failed operation on the supervisor's end of a notify
// socket.
type NotifySocketError struct {
	Path  string
	Op    string
	Cause error
}

func (e *NotifySocketError) Error() string {
	return fmt.Sprintf("unit: notify socket %s %s: %v", e.Path, e.Op, e.Cause)
}

func (e *NotifySocketError) Unwrap() error { return e.Cause }

// NotifySendError is a notify datagram a unit could not send.
type NotifySendError struct {
	Socket string
	Cause  error
}

func (e *NotifySendError) Error() string {
	return fmt.Sprintf("unit: notify %s: %v", e.Socket, e.Cause)
}

func (e *NotifySendError) Unwrap() error { return e.Cause }

// SocketDirError is a failed operation on the directory that holds the notify
// sockets.
type SocketDirError struct {
	Path  string
	Op    string
	Cause error
}

func (e *SocketDirError) Error() string {
	return fmt.Sprintf("unit: socket dir %s %s: %v", e.Op, e.Path, e.Cause)
}

func (e *SocketDirError) Unwrap() error { return e.Cause }
