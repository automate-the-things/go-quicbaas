package unit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"golang.org/x/sys/unix"
)

// Confinement is everything a unit of class process is given on its node. The
// unit has nothing that is not named here: no other capability, path, network
// or group, and none of the supervisor's environment.
type Confinement struct {
	// Program is the opened file the unit runs. The unit sees it at its
	// Definition's Command and runs this very file, whatever that path has
	// become since the file was opened; a file that has been deleted cannot
	// be mounted, and the launch fails. It stays open while the unit may be
	// launched again.
	Program *os.File
	// Capabilities are the unit's capabilities by name, such as
	// CAP_NET_ADMIN. They are its bounding set too, so it can gain no other.
	Capabilities []string
	// Seccomp is the unit's filter, in the OCI form. It must allow execve,
	// which starts the program.
	Seccomp *specs.LinuxSeccomp
	// Paths are the paths of the node the unit sees, beside its program and
	// its notify socket.
	Paths []ConfinedPath
	// HostNetwork gives the unit the node's network. False gives it a
	// network of its own that holds loopback only.
	HostNetwork bool
}

// ConfinedPath is one path of the node a confined unit sees, with what is
// mounted beneath it. A path that is a device node is that device; beneath
// any other path no device can be opened.
type ConfinedPath struct {
	// Path is absolute and clean, and not the root.
	Path string
	// Writable allows writes. A device or a named pipe has to be writable:
	// the kernel cannot hold one read-only.
	Writable bool
}

// confineTimeout bounds the steps between the clone and the program's start.
const confineTimeout = 30 * time.Second

// childConfig is what the supervisor tells the child step, as JSON on a pipe.
type childConfig struct {
	Command      string
	Args         []string
	Env          []string
	UID, GID     uint32
	Capabilities []int
	Filter       *seccompFilter
	View         []viewMount
	HostNetwork  bool
	// ParentPID is the supervisor's, by which the child sees that it has
	// died before the parent-death signal was set.
	ParentPID int
}

// launchConfined starts the unit through the child step (RunChild), which
// confines itself and then becomes the unit's program. A step that fails
// starts nothing.
func (l *ExecLauncher) launchConfined(ctx context.Context, spec Spec) (Child, error) {
	cfg, err := confine(spec, l.Env)
	if err != nil {
		return nil, err
	}
	name := spec.Definition.Name
	if missing := missingRights(spec.Definition.Confinement.HostNetwork, cfg.Capabilities); len(missing) > 0 {
		return nil, &ConfinementUnavailableError{Unit: name, Missing: missing}
	}
	program, err := cloneProgram(spec.Definition.Confinement.Program)
	if err != nil {
		return nil, &ConfinementStepError{Unit: name, Step: "open the program", Cause: err}
	}
	defer func() { _ = program.Close() }()
	configR, configW, err := os.Pipe()
	if err != nil {
		return nil, &UnitLaunchError{Unit: name, Cause: err}
	}
	defer func() { _ = configR.Close(); _ = configW.Close() }()
	statusR, statusW, err := os.Pipe()
	if err != nil {
		return nil, &UnitLaunchError{Unit: name, Cause: err}
	}
	defer func() { _ = statusR.Close(); _ = statusW.Close() }()

	cmd := exec.CommandContext(context.WithoutCancel(ctx), "/proc/self/exe")
	cmd.Args = []string{childArg}
	// The child step alone runs with this: a signal of the Go runtime must
	// not reach the thread once its filter is on. The program's own
	// environment is in the config.
	cmd.Env = []string{"GODEBUG=asyncpreemptoff=1"}
	cmd.Stdout, cmd.Stderr = l.output()
	cmd.ExtraFiles = []*os.File{childConfigFD - 3: configR, childStatusFD - 3: statusW, childProgramFD - 3: program}
	cmd.SysProcAttr = sysProcAttr(spec)
	if err := cmd.Start(); err != nil {
		return nil, &UnitLaunchError{Unit: name, Cause: err}
	}
	_ = configR.Close()
	_ = statusW.Close()

	ctx, cancel := context.WithTimeout(ctx, confineTimeout)
	defer cancel()
	// Ending the child ends the reads and writes below.
	stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
	err = sendConfig(configW, cfg)
	if statusErr := readStatus(name, statusR); statusErr != nil {
		err = statusErr // the child's own reason, over a broken pipe
	}
	if !stop() {
		err = &UnitLaunchError{Unit: name, Cause: ctx.Err()}
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	return &execChild{cmd: cmd}, nil
}

// confine checks the unit's confinement and turns it into what the child step
// is told. It needs no right and starts nothing.
func confine(spec Spec, baseEnv []string) (*childConfig, error) {
	def := spec.Definition
	c := def.Confinement
	refuse := func(format string, args ...any) error {
		return &ConfinementInvalidError{Unit: def.Name, Reason: fmt.Sprintf(format, args...)}
	}
	if def.User == nil {
		return nil, refuse("no user")
	}
	if c.Program == nil {
		return nil, refuse("no opened program")
	}
	caps := make([]int, 0, len(c.Capabilities))
	for _, name := range c.Capabilities {
		number, ok := capabilityNumbers[strings.TrimPrefix(name, "CAP_")]
		if !ok {
			return nil, refuse("unknown capability %q", name)
		}
		if !slices.Contains(caps, number) {
			caps = append(caps, number)
		}
	}
	filter, err := compileNativeSeccomp(c.Seccomp)
	if err != nil {
		return nil, fmt.Errorf("unit %q: %w", def.Name, err)
	}
	view, err := planView(def.Command, spec.NotifySocket, c.Paths)
	if err != nil {
		return nil, refuse("%v", err)
	}
	return &childConfig{
		Command:      def.Command,
		Args:         append([]string{def.Command}, def.Args...),
		Env:          lastOfEach(launchEnv(append(slices.Clone(baseEnv), def.Env...), spec)),
		UID:          def.User.UID,
		GID:          def.User.GID,
		Capabilities: caps,
		Filter:       filter,
		View:         view,
		HostNetwork:  c.HostNetwork,
		ParentPID:    os.Getpid(),
	}, nil
}

// lastOfEach is env with only the last entry of each variable, which is the
// one os/exec keeps for a plain unit.
func lastOfEach(env []string) []string {
	seen := make(map[string]bool, len(env))
	var out []string
	for _, kv := range slices.Backward(env) {
		key, _, _ := strings.Cut(kv, "=")
		if !seen[key] {
			seen[key] = true
			out = append(out, kv)
		}
	}
	slices.Reverse(out)
	return out
}

// missingRights names what this process lacks to confine a unit: the rights
// the steps take, and each capability the unit is to have.
func missingRights(hostNetwork bool, unitCaps []int) []string {
	var missing []string
	if !childStepReady.Load() {
		missing = append(missing, "the child step (its main does not call unit.RunChild)")
	}
	need := []int{unix.CAP_SYS_ADMIN, unix.CAP_SETPCAP, unix.CAP_SETUID, unix.CAP_SETGID}
	if !hostNetwork {
		need = append(need, unix.CAP_NET_ADMIN)
	}
	have, err := effectiveCapabilities()
	if err != nil {
		return append(missing, fmt.Sprintf("a reading of its own capabilities (%v)", err))
	}
	need = append(need, unitCaps...)
	slices.Sort(need)
	for _, c := range slices.Compact(need) {
		if have&(1<<c) == 0 {
			missing = append(missing, capabilityName(c))
		}
	}
	return missing
}

// cloneProgram is a mount of the opened program alone, attached nowhere. It
// is made from the descriptor, so it is the file the caller checked.
func cloneProgram(program *os.File) (*os.File, error) {
	info, err := program.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", program.Name())
	}
	fd, err := unix.OpenTree(int(program.Fd()), "", unix.OPEN_TREE_CLONE|unix.OPEN_TREE_CLOEXEC|unix.AT_EMPTY_PATH)
	runtime.KeepAlive(program)
	if err != nil {
		return nil, fmt.Errorf("clone the mount of %s: %w", program.Name(), err)
	}
	return os.NewFile(uintptr(fd), program.Name()), nil
}

func sendConfig(w *os.File, cfg *childConfig) error {
	err := json.NewEncoder(w).Encode(cfg)
	return errors.Join(err, w.Close())
}

// childStatus is what the child step reports, as JSON values on a pipe: Ready
// once every step before the last has succeeded, or the step that failed.
type childStatus struct {
	Ready  bool          `json:",omitempty"`
	Step   string        `json:",omitempty"`
	Detail string        `json:",omitempty"`
	Errno  syscall.Errno `json:",omitempty"`
}

// readStatus waits until the child has become the unit's program, which
// closes its end of the pipe, or has failed.
func readStatus(unitName string, r io.Reader) error {
	ready := false
	for dec := json.NewDecoder(r); ; {
		var st childStatus
		err := dec.Decode(&st)
		switch {
		case errors.Is(err, io.EOF) && ready:
			return nil
		case errors.Is(err, io.EOF):
			return &ConfinementStepError{Unit: unitName, Step: "run the child step", Cause: errors.New("it ended before the unit was confined")}
		case err != nil:
			return &ConfinementStepError{Unit: unitName, Step: "run the child step", Cause: fmt.Errorf("read its report: %w", err)}
		case st.Step != "":
			return &ConfinementStepError{Unit: unitName, Step: st.Step, Cause: st.cause()}
		}
		ready = ready || st.Ready
	}
}

// cause is the child's error with its error number, where it has one, still
// matched by errors.Is.
func (st childStatus) cause() error {
	switch {
	case st.Errno == 0:
		return errors.New(st.Detail)
	case st.Detail == "":
		return st.Errno
	}
	return fmt.Errorf("%s: %w", strings.TrimSuffix(st.Detail, ": "+st.Errno.Error()), st.Errno)
}

// viewMount is one mount of a unit's view.
type viewMount struct {
	Path     string
	Writable bool
	// Program marks the mount of the opened program.
	Program bool
	// Create makes the mount point first. It is false beneath another mount
	// of the view: that is the node's own tree, where nothing is created.
	Create bool
}

// planView lists the mounts of a unit's view in the order they are made: a
// path before what lies beneath it, and the program over a path of the policy
// that is the same.
func planView(program, notifySocket string, paths []ConfinedPath) ([]viewMount, error) {
	mounts := make([]viewMount, 0, len(paths)+2)
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		if seen[p.Path] {
			return nil, fmt.Errorf("path %s is named twice", p.Path)
		}
		seen[p.Path] = true
		mounts = append(mounts, viewMount{Path: p.Path, Writable: p.Writable})
	}
	if notifySocket != "" && !seen[notifySocket] {
		mounts = append(mounts, viewMount{Path: notifySocket})
	}
	mounts = append(mounts, viewMount{Path: program, Program: true})
	for _, m := range mounts {
		if !filepath.IsAbs(m.Path) || filepath.Clean(m.Path) != m.Path || m.Path == "/" {
			return nil, fmt.Errorf("path %q is not an absolute, clean path below the root", m.Path)
		}
	}
	slices.SortStableFunc(mounts, func(a, b viewMount) int { return strings.Compare(a.Path, b.Path) })
	for i := range mounts {
		mounts[i].Create = !slices.ContainsFunc(mounts[:i], func(above viewMount) bool {
			return above.Path == mounts[i].Path || strings.HasPrefix(mounts[i].Path, above.Path+"/")
		})
	}
	return mounts, nil
}
