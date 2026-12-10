package unit

import (
	"fmt"
	"strings"
	"time"
)

// ErrUnknownUnit names a unit the supervisor does not know.
type ErrUnknownUnit struct {
	Unit string
}

func (e *ErrUnknownUnit) Error() string {
	return fmt.Sprintf("unit: unknown unit %q", e.Unit)
}

// ErrUnitLaunch is a unit whose process could not be started.
type ErrUnitLaunch struct {
	Unit  string
	Cause error
}

func (e *ErrUnitLaunch) Error() string {
	return fmt.Sprintf("unit: launch %q: %v", e.Unit, e.Cause)
}

func (e *ErrUnitLaunch) Unwrap() error { return e.Cause }

// ErrUnitExited is a unit whose process exited while the supervisor
// expected it to run; Cause is the wait status, nil for a clean exit.
type ErrUnitExited struct {
	Unit  string
	Cause error
}

func (e *ErrUnitExited) Error() string {
	if e.Cause == nil {
		return fmt.Sprintf("unit: %q exited", e.Unit)
	}
	return fmt.Sprintf("unit: %q exited: %v", e.Unit, e.Cause)
}

func (e *ErrUnitExited) Unwrap() error { return e.Cause }

// ErrWatchdogMissed is a unit that sent no WATCHDOG=1 within its interval.
type ErrWatchdogMissed struct {
	Unit     string
	Interval time.Duration
}

func (e *ErrWatchdogMissed) Error() string {
	return fmt.Sprintf("unit: %q missed its watchdog (interval %s)", e.Unit, e.Interval)
}

// ErrWatchdogIntervalInvalid is a watchdog interval that is not positive.
type ErrWatchdogIntervalInvalid struct {
	Interval time.Duration
}

func (e *ErrWatchdogIntervalInvalid) Error() string {
	return fmt.Sprintf("unit: watchdog interval %s is not positive", e.Interval)
}

// ErrRestartBudgetExhausted is a unit that crashed more often than its
// restart budget allows inside the budget's window; the unit is left down.
type ErrRestartBudgetExhausted struct {
	Unit     string
	Restarts int
	Window   time.Duration
	Last     error
}

func (e *ErrRestartBudgetExhausted) Error() string {
	return fmt.Sprintf("unit: %q exhausted its restart budget (%d restarts in %s), left down: last exit: %v",
		e.Unit, e.Restarts, e.Window, e.Last)
}

func (e *ErrRestartBudgetExhausted) Unwrap() error { return e.Last }

// ErrSupervisorStopped is a request made after Shutdown.
type ErrSupervisorStopped struct{}

func (e *ErrSupervisorStopped) Error() string { return "unit: supervisor is stopped" }

// ErrDependencyCycle is a set of units whose supervision.after lists form a
// cycle; Units names the units in the cycle, in order.
type ErrDependencyCycle struct {
	Units []string
}

func (e *ErrDependencyCycle) Error() string {
	return fmt.Sprintf("unit: dependency cycle: %s", strings.Join(e.Units, " -> "))
}

// ErrCgroup is a failed operation on a unit's cgroup.
type ErrCgroup struct {
	Path  string
	Op    string
	Cause error
}

func (e *ErrCgroup) Error() string {
	return fmt.Sprintf("unit: cgroup %s %s: %v", e.Op, e.Path, e.Cause)
}

func (e *ErrCgroup) Unwrap() error { return e.Cause }

// ErrCgroupFormat is a cgroup interface file whose content does not parse.
type ErrCgroupFormat struct {
	Path string
	Line string
}

func (e *ErrCgroupFormat) Error() string {
	return fmt.Sprintf("unit: cgroup file %s: malformed line %q", e.Path, e.Line)
}

// ErrNotifyEmpty is a notify datagram with no assignment.
type ErrNotifyEmpty struct{}

func (e *ErrNotifyEmpty) Error() string { return "unit: empty notify datagram" }

// ErrNotifyMalformed is a notify datagram line that does not parse.
type ErrNotifyMalformed struct {
	Line   string
	Reason string
}

func (e *ErrNotifyMalformed) Error() string {
	return fmt.Sprintf("unit: malformed notify line %q: %s", e.Line, e.Reason)
}

// ErrNotifySocket is a failed operation on the supervisor's end of a notify
// socket.
type ErrNotifySocket struct {
	Path  string
	Op    string
	Cause error
}

func (e *ErrNotifySocket) Error() string {
	return fmt.Sprintf("unit: notify socket %s %s: %v", e.Path, e.Op, e.Cause)
}

func (e *ErrNotifySocket) Unwrap() error { return e.Cause }

// ErrNotifySend is a notify datagram a unit could not send.
type ErrNotifySend struct {
	Socket string
	Cause  error
}

func (e *ErrNotifySend) Error() string {
	return fmt.Sprintf("unit: notify %s: %v", e.Socket, e.Cause)
}

func (e *ErrNotifySend) Unwrap() error { return e.Cause }

// ErrSocketDir is a failed operation on the directory that holds the notify
// sockets.
type ErrSocketDir struct {
	Path  string
	Op    string
	Cause error
}

func (e *ErrSocketDir) Error() string {
	return fmt.Sprintf("unit: socket dir %s %s: %v", e.Op, e.Path, e.Cause)
}

func (e *ErrSocketDir) Unwrap() error { return e.Cause }
