package unit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Definition is one unit as the supervisor runs it: what to execute, its
// cgroup limits, the units that must be ready before it starts, and its
// supervision settings. A zero duration or budget takes the supervisor's
// Config default; a zero Watchdog means the unit has no watchdog.
type Definition struct {
	// Name identifies the unit on its node.
	Name string
	// Class is the unit's class, which chooses the launcher that starts it
	// (Config.Launchers). Empty means the supervisor's default launcher,
	// Config.Launcher.
	Class string
	// Command is the executable; Args and Env are its arguments and the
	// variables added to the launcher's environment.
	Command string
	Args    []string
	Env     []string
	// Limits are written into the unit's cgroup leaf.
	Limits Limits
	// User, when set, is the identity the unit runs under. ExecLauncher
	// drops to it, and the unit's notify socket is given its group, so a
	// unit that is not the supervisor's user can still report readiness and
	// keep-alives. Nil runs the unit as the supervisor's own user.
	User *Identity
	// Confinement, when set, makes this a unit of class process: ExecLauncher
	// runs it with exactly the rights Confinement and User name, and starts
	// nothing when it cannot. Nil runs a plain child, which sees the node as
	// the supervisor does.
	Confinement *Confinement
	// After names the units that must be ready before this one starts
	// (supervision.after).
	After []string
	// RestartBackoff and RestartBackoffMax are the first delay before a
	// restart and the most it doubles to (supervision.restartBackoffSeconds).
	RestartBackoff, RestartBackoffMax time.Duration
	// RestartBudget is how many restarts RestartWindow allows before the unit
	// is left down (supervision.restartBudget).
	RestartBudget int
	RestartWindow time.Duration
	// Watchdog is the interval within which the unit must send WATCHDOG=1
	// (supervision.watchdogSeconds); zero disables it.
	Watchdog time.Duration
	// Readiness is how the supervisor learns that the unit is ready; the
	// zero value waits for READY=1.
	Readiness Readiness
}

// Readiness is how the supervisor learns that a launched unit is ready.
type Readiness int

const (
	// ReadyOnNotify is a unit that sends READY=1 on its notify socket.
	ReadyOnNotify Readiness = iota
	// ReadyOnStart is a unit that does not notify: it is ready as soon as
	// its process runs, and Config.WatchdogInterval does not apply to it.
	// A Watchdog set in its own Definition does.
	ReadyOnStart
)

// Identity is a unit's user and group ids.
type Identity struct {
	UID, GID uint32
}

// Spec is one unit launch: the unit's definition, with the supervisor's
// defaults applied, and what the supervisor prepared for it.
type Spec struct {
	// Definition is the unit being launched.
	Definition Definition
	// CgroupFD, when non-negative, is an open cgroup v2 leaf directory the
	// kernel places the process in at clone time (clone3 CLONE_INTO_CGROUP),
	// so the unit is never accounted outside its own limits.
	CgroupFD int
	// NotifySocket, when not empty, is the unit's own sd_notify socket path,
	// passed as NOTIFY_SOCKET in its environment in place of any the
	// supervisor inherited.
	NotifySocket string
}

// childEnv is base without any NOTIFY_SOCKET entry, plus the unit's own when
// notify is not empty. base is not modified.
func childEnv(base []string, notify string) []string {
	env := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if strings.HasPrefix(kv, NotifySocketEnv+"=") {
			continue
		}
		env = append(env, kv)
	}
	if notify != "" {
		env = append(env, NotifySocketEnv+"="+notify)
	}
	return env
}

// WatchdogUsecEnv is the variable that tells a unit its watchdog interval,
// in microseconds, as sd_watchdog_enabled(3) reads it.
const WatchdogUsecEnv = "WATCHDOG_USEC"

// watchdogPidEnv is the variable that names the process a watchdog interval
// is meant for. sd_watchdog_enabled(3) treats the watchdog as not enabled
// when it names another process, and ignores it when it is absent.
const watchdogPidEnv = "WATCHDOG_PID"

// launchEnv is the unit's environment: base with the unit's own
// NOTIFY_SOCKET (childEnv), and WATCHDOG_USEC set to the unit's watchdog
// interval in place of any inherited one, or absent when the interval is
// zero. An inherited WATCHDOG_PID is dropped and none is set: it names the
// supervisor, so a unit that saw it would send no keep-alive, and the unit's
// own pid is not known before the start. WATCHDOG_USEC alone enables the
// watchdog.
func launchEnv(base []string, spec Spec) []string {
	inherited := childEnv(base, spec.NotifySocket)
	env := make([]string, 0, len(inherited)+1)
	for _, kv := range inherited {
		if strings.HasPrefix(kv, WatchdogUsecEnv+"=") || strings.HasPrefix(kv, watchdogPidEnv+"=") {
			continue
		}
		env = append(env, kv)
	}
	if interval := spec.Definition.Watchdog; interval > 0 {
		env = append(env, WatchdogUsecEnv+"="+strconv.FormatInt(interval.Microseconds(), 10))
	}
	return env
}

// Child is a launched unit process the supervisor watches.
type Child interface {
	// PID is the process id.
	PID() int
	// Wait blocks until the process exits and returns its exit error, nil on
	// a clean exit.
	Wait() error
	// Signal sends a signal to every process of the unit (for ExecLauncher,
	// its process group), also after the leader is reaped; signal 0 probes
	// whether any is left. os.ErrProcessDone means none is; a zombie, dead
	// but not reaped, does not count as left.
	Signal(sig os.Signal) error
}

// Launcher starts unit processes. ExecLauncher is the plain one; a unit
// class that needs more (a privilege drop, a sandbox) implements its own and
// is given to the supervisor in Config.Launchers.
//
// The ctx of Launch bounds the start only: once a Child is returned, a
// cancellation of ctx does not touch it, and the supervisor alone signals it.
type Launcher interface {
	Launch(ctx context.Context, spec Spec) (Child, error)
}

// ExecLauncher runs a unit's Command as a plain child of this process, born
// into the unit's cgroup leaf. A unit with a Confinement it starts through the
// child step (RunChild).
type ExecLauncher struct {
	// Env is the base environment; nil means this process's environment.
	// The unit's own Env is appended to it. A confined unit is never given
	// this process's environment.
	Env []string
	// Stdout and Stderr receive the unit's output; nil means this process's
	// own.
	Stdout, Stderr *os.File
}

// Launch implements Launcher. ctx bounds the start only: a ctx that has ended
// starts nothing, and one that ends later leaves the started unit alone.
func (l *ExecLauncher) Launch(ctx context.Context, spec Spec) (Child, error) {
	def := spec.Definition
	if def.Command == "" {
		return nil, &UnitLaunchError{Unit: def.Name, Cause: errors.New("no command")}
	}
	if err := ctx.Err(); err != nil {
		return nil, &UnitLaunchError{Unit: def.Name, Cause: err}
	}
	if def.Confinement != nil {
		return l.launchConfined(ctx, spec)
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), def.Command, def.Args...) // #nosec G204 -- the command is the unit's definition
	base := l.Env
	if base == nil {
		base = os.Environ()
	}
	base = append(append([]string(nil), base...), def.Env...)
	cmd.Env = launchEnv(base, spec)
	cmd.Stdout, cmd.Stderr = l.output()
	cmd.SysProcAttr = sysProcAttr(spec)
	// A later cancellation of ctx does not signal the unit: the supervisor
	// sends SIGTERM once and escalates to SIGKILL after StopTimeout.
	if err := cmd.Start(); err != nil {
		return nil, &UnitLaunchError{Unit: def.Name, Cause: err}
	}
	return &execChild{cmd: cmd}, nil
}

// output is where a unit writes.
func (l *ExecLauncher) output() (stdout, stderr *os.File) {
	stdout, stderr = os.Stdout, os.Stderr
	if l.Stdout != nil {
		stdout = l.Stdout
	}
	if l.Stderr != nil {
		stderr = l.Stderr
	}
	return stdout, stderr
}

// parentDeathSignal is what the kernel sends a unit when its supervisor
// dies, so a supervisor that dies never leaves an unsupervised unit running.
const parentDeathSignal = syscall.SIGKILL

// sysProcAttr builds the unit's clone attributes: its own process group,
// the unit's identity when it has one (with no supplementary groups), the
// cgroup leaf to be born into, and the parent-death signal. A confined unit is
// born into its own mount and network namespaces with the supervisor's
// identity, which the child step gives up for the unit's.
func sysProcAttr(spec Spec) *syscall.SysProcAttr {
	attr := &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: parentDeathSignal,
	}
	if c := spec.Definition.Confinement; c != nil {
		attr.Cloneflags = syscall.CLONE_NEWNS
		if !c.HostNetwork {
			attr.Cloneflags |= syscall.CLONE_NEWNET
		}
	} else if user := spec.Definition.User; user != nil {
		attr.Credential = &syscall.Credential{Uid: user.UID, Gid: user.GID}
	}
	if spec.CgroupFD >= 0 {
		attr.UseCgroupFD = true
		attr.CgroupFD = spec.CgroupFD
	}
	return attr
}

// execChild adapts exec.Cmd to Child.
type execChild struct {
	cmd *exec.Cmd
}

func (c *execChild) PID() int { return c.cmd.Process.Pid }

func (c *execChild) Wait() error { return c.cmd.Wait() }

// Signal signals the unit's whole process group, which the leader leads
// (Setpgid), so descendants are signalled with it, even once the leader is
// reaped. A group with no process left is os.ErrProcessDone.
func (c *execChild) Signal(sig os.Signal) error {
	s, ok := sig.(syscall.Signal)
	if !ok {
		return errors.New("unit: unsupported signal " + sig.String())
	}
	pgid := c.cmd.Process.Pid
	err := signalGroup(pgid, s)
	if s == 0 && err == nil && onlyZombies(pgid) {
		// Where process 1 reaps no orphans, a killed descendant stays a
		// zombie, which the kernel still answers for.
		return os.ErrProcessDone
	}
	return err
}

// onlyZombies reports whether every process of the group pgid that /proc
// shows is dead (state Z or X) and at least one is shown. A process whose
// stat cannot be read or parsed is skipped; when none of the group is seen,
// or /proc cannot be read, it reports false, so a doubt never counts as
// the group having ended.
func onlyZombies(pgid int) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	seen := false
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat") // #nosec G304 -- a numeric /proc entry
		if err != nil {
			continue
		}
		end := strings.LastIndexByte(string(stat), ')')
		if end < 0 {
			continue
		}
		// After the command: state, parent pid, process group.
		fields := strings.Fields(string(stat[end+1:]))
		if len(fields) < 3 {
			continue
		}
		group, err := strconv.Atoi(fields[2])
		if err != nil || group != pgid {
			continue
		}
		seen = true
		if fields[0] != "Z" && fields[0] != "X" {
			return false
		}
	}
	return seen
}

// signalGroup sends sig to the process group pgid.
func signalGroup(pgid int, sig syscall.Signal) error {
	if err := syscall.Kill(-pgid, sig); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}
