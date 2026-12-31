// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

//go:build linux

package containerruntime

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unit"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// unitNotifySocketPath is where a unit's container finds its notify socket.
const unitNotifySocketPath = "/run/quicbaas/notify.sock"

// watchdogPIDEnv names the process a watchdog interval is meant for. It is
// never passed on: the pid it would name is not the unit's.
const watchdogPIDEnv = "WATCHDOG_PID"

// unitVolumeReleaseTimeout bounds the release of an ended unit's volumes, so a
// storage backend that does not answer cannot hold the unit's relaunch forever.
const unitVolumeReleaseTimeout = time.Minute

// ErrUnitUnconfined refuses a container unit whose spec lacks a constraint
// every unit's container runs under.
var ErrUnitUnconfined = errors.New("containerruntime: unit container is not confined")

// UnitExitError is a unit's container whose main process ended with a code
// other than zero. A process ended by a signal has 128 plus the signal's
// number, and -1 is an exit whose code is not known.
type UnitExitError struct {
	ContainerID string
	Code        int
}

func (e *UnitExitError) Error() string {
	return "container " + e.ContainerID + " exited with code " + strconv.Itoa(e.Code)
}

// UnitContainers returns the container a unit runs. It is asked at every
// launch, so a relaunch runs the unit's present container.
type UnitContainers func(ctx context.Context, unitName string) (*orchestration.ContainerSpec, error)

// UnitVolumes attaches the volumes a unit's container claims and releases them
// once the container is gone. orchestration.VolumeRuntime implements it.
type UnitVolumes interface {
	// Launch attaches spec's volumes and calls start with the spec that
	// mounts them. When start fails it releases them, unless start returned
	// the ID of a container that cannot be removed.
	Launch(ctx context.Context, spec *orchestration.ContainerSpec,
		start func(ctx context.Context, resolved *orchestration.ContainerSpec) (string, error)) (string, error)
	// ReleaseContainer releases the volumes held for the removed container
	// that any of keys, its ID and its name, names.
	ReleaseContainer(ctx context.Context, keys ...string) error
}

var _ UnitVolumes = (*orchestration.VolumeRuntime)(nil)

// UnitRunnerOption configures a UnitRunner.
type UnitRunnerOption func(*UnitRunner)

// WithUnitVolumes gives the runner what attaches its units' volumes. Without
// it a unit whose container claims a volume is refused.
func WithUnitVolumes(volumes UnitVolumes) UnitRunnerOption {
	return func(r *UnitRunner) { r.volumes = volumes }
}

// UnitRunner starts container units: it is the unit.Launcher over a
// JobRuntime. The container's cgroup is made inside the unit's leaf, so the
// leaf's limits and its kill cover every process of the container.
//
// A unit's container always runs with no-new-privileges, from an image pinned
// by digest, with every capability dropped and its processes and CPU bounded;
// a spec without one of these is refused with ErrUnitUnconfined. Only the
// broker class may use the host network or add capabilities. What the runtime
// itself cannot honour, it refuses (ErrJobSpecUnsupported,
// ErrNetworkUnsupported). A container that claims volumes gets them attached
// before it is created and released after it is removed; without
// WithUnitVolumes it is refused with orchestration.ErrVolumeUnsupported.
type UnitRunner struct {
	jobs       *JobRuntime
	containers UnitContainers
	volumes    UnitVolumes
}

var _ unit.Launcher = (*UnitRunner)(nil)

// NewUnitRunner returns a UnitRunner that starts the containers that
// containers names on jobs.
func NewUnitRunner(jobs *JobRuntime, containers UnitContainers, opts ...UnitRunnerOption) *UnitRunner {
	r := &UnitRunner{jobs: jobs, containers: containers}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Launch implements unit.Launcher. It pulls the image if the store lacks it,
// and returns once the container's main process runs.
func (r *UnitRunner) Launch(ctx context.Context, spec unit.Spec) (unit.Child, error) {
	child, err := r.launch(ctx, spec)
	if err != nil {
		return nil, &unit.UnitLaunchError{Unit: spec.Definition.Name, Cause: err}
	}
	return child, nil
}

func (r *UnitRunner) launch(ctx context.Context, spec unit.Spec) (*unitContainer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkContainerDefinition(spec.Definition); err != nil {
		return nil, err
	}
	base, err := r.containers(ctx, spec.Definition.Name)
	if err != nil {
		return nil, fmt.Errorf("read the unit's container: %w", err)
	}
	container, err := unitContainerSpec(base, spec)
	if err != nil {
		return nil, err
	}
	parent, err := unitCgroupParent(spec.CgroupFD)
	if err != nil {
		return nil, err
	}

	if len(container.Volumes) == 0 {
		child, _, err := r.start(ctx, container, parent)
		return child, err
	}
	if r.volumes == nil {
		return nil, fmt.Errorf("%w: the unit claims %d volume(s) and this node attaches none to units",
			orchestration.ErrVolumeUnsupported, len(container.Volumes))
	}
	var child *unitContainer
	if _, err := r.volumes.Launch(ctx, container, func(ctx context.Context, resolved *orchestration.ContainerSpec) (string, error) {
		var id string
		var err error
		child, id, err = r.start(ctx, resolved, parent)
		return id, err
	}); err != nil {
		return nil, err
	}
	child.release = func(ctx context.Context) error {
		return r.volumes.ReleaseContainer(ctx, child.id, container.Name)
	}
	return child, nil
}

// start creates container, whose volumes are attached, inside the cgroup
// parent and starts it. With an error it returns an ID only for a container
// that may still exist.
func (r *UnitRunner) start(ctx context.Context, container *orchestration.ContainerSpec, parent string) (*unitContainer, string, error) {
	var child *unitContainer
	id, err := r.jobs.launch(ctx, container, func(config *ContainerConfig) {
		keepAfterExit(config)
		config.AllowNewPrivileges = false
		config.CgroupParent = parent
	}, func(id string) error {
		if err := r.jobs.runtime.StartContainer(ctx, id); err != nil {
			return err
		}
		var err error
		child, err = newUnitContainer(r.jobs.runtime, id)
		return err
	})
	if err != nil {
		return nil, id, err
	}
	return child, id, nil
}

// checkContainerDefinition refuses the fields of a definition that only a
// process unit has. Dropping one would run the unit without what it asks for.
func checkContainerDefinition(def unit.Definition) error {
	switch {
	case def.Command != "" || len(def.Args) > 0 || len(def.Env) > 0:
		return fmt.Errorf("%w: a container unit's command and environment are in its container spec", ErrJobSpecUnsupported)
	case def.Seccomp != nil:
		return fmt.Errorf("%w: a container unit runs under the runtime's own seccomp profile", ErrJobSpecUnsupported)
	}
	return nil
}

// unitContainerSpec is base, checked, with the unit's identity, its notify
// socket and its watchdog interval. base is not modified.
func unitContainerSpec(base *orchestration.ContainerSpec, spec unit.Spec) (*orchestration.ContainerSpec, error) {
	if err := checkUnitConfinement(base); err != nil {
		return nil, err
	}
	out := *base
	if user := spec.Definition.User; user != nil {
		identity := strconv.FormatUint(uint64(user.UID), 10) + ":" + strconv.FormatUint(uint64(user.GID), 10)
		if base.User != "" && base.User != identity {
			return nil, fmt.Errorf("%w: the container's user %q is not the unit's identity %s", ErrJobSpecUnsupported, base.User, identity)
		}
		out.User = identity
	}

	out.Env = maps.Clone(base.Env)
	if out.Env == nil {
		out.Env = make(map[string]string)
	}
	// The supervisor alone sets these.
	delete(out.Env, unit.NotifySocketEnv)
	delete(out.Env, unit.WatchdogUsecEnv)
	delete(out.Env, watchdogPIDEnv)
	if spec.NotifySocket != "" {
		out.Env[unit.NotifySocketEnv] = unitNotifySocketPath
		out.Mounts = append(slices.Clone(base.Mounts), orchestration.ContainerMount{
			Source: spec.NotifySocket,
			Target: unitNotifySocketPath,
			Type:   orchestration.MountTypeBind,
		})
	}
	if interval := spec.Definition.Watchdog; interval > 0 {
		out.Env[unit.WatchdogUsecEnv] = strconv.FormatInt(interval.Microseconds(), 10)
	}
	return &out, nil
}

// checkUnitConfinement refuses a container that lacks a constraint every
// unit's container runs under.
func checkUnitConfinement(spec *orchestration.ContainerSpec) error {
	if spec == nil {
		return fmt.Errorf("%w: the unit has no container", ErrUnitUnconfined)
	}
	broker := spec.PrivilegeClass == orchestration.PrivilegeClassBroker
	var missing string
	switch {
	case !strings.Contains(spec.PinnedImageReference(), "@sha256:"):
		missing = "its image is not pinned by digest"
	case spec.Privileged:
		missing = "it is privileged"
	case !slices.ContainsFunc(spec.CapDrop, func(c string) bool { return strings.EqualFold(c, "ALL") }):
		missing = "it does not drop every capability"
	case len(spec.CapAdd) > 0 && !broker:
		missing = "it adds capabilities outside the broker class"
	case spec.Network == orchestration.SandboxNetworkHost.String() && !broker:
		missing = "it uses the host network outside the broker class"
	case spec.PidsLimit <= 0:
		missing = "it has no limit on processes"
	case spec.MilliCPU <= 0:
		missing = "it has no CPU limit"
	default:
		return nil
	}
	return fmt.Errorf("%w: %s", ErrUnitUnconfined, missing)
}

// unitCgroupParent is the path of the leaf fd is open on, relative to the
// cgroup hierarchy's root; empty when the unit has no leaf (fd is negative).
// A descriptor on anything outside the hierarchy is refused.
func unitCgroupParent(fd int) (string, error) {
	if fd < 0 {
		return "", nil
	}
	leaf, err := os.Readlink(filepath.Join("/proc/self/fd", strconv.Itoa(fd)))
	if err != nil {
		return "", fmt.Errorf("resolve the unit's cgroup leaf: %w", err)
	}
	if !cgroupInHierarchy(leaf) {
		return "", fmt.Errorf("the unit's cgroup leaf %q is outside %s", leaf, cgroupRoot)
	}
	parent, err := filepath.Rel(cgroupRoot, leaf)
	if err != nil {
		return "", fmt.Errorf("resolve the unit's cgroup leaf: %w", err)
	}
	return parent, nil
}

// unitContainer is a running unit container: the unit.Child of UnitRunner.
type unitContainer struct {
	runtime *Runtime
	id      string
	pid     int
	process containerProcess
	exited  <-chan struct{}

	// release releases the container's volumes; nil when it has none.
	release func(ctx context.Context) error
}

// newUnitContainer holds the started container id. It keeps the main process
// itself, because the runtime forgets the container once it is removed and
// the supervisor signals after that.
func newUnitContainer(runtime *Runtime, id string) (*unitContainer, error) {
	state, err := runtime.lookupContainer(id)
	if err != nil {
		return nil, err
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return &unitContainer{
		runtime: runtime,
		id:      state.ID,
		pid:     state.process.Pid(),
		process: state.process,
		exited:  state.exited,
	}, nil
}

// PID is the main process's id on the host, which the kernel reports to the
// supervisor as the sender of the unit's notify messages.
func (c *unitContainer) PID() int { return c.pid }

// Wait blocks until the container's main process exits, removes the
// container, and returns a UnitExitError unless the code is zero. The
// container is removed first because its cgroup is inside the unit's leaf,
// which the supervisor removes next. Its volumes are released after that, and
// stay attached when the removal fails: the container may still use them.
func (c *unitContainer) Wait() error {
	background := context.Background()
	code, err := c.runtime.WaitContainer(background, c.id)
	if err == nil && code != 0 {
		err = &UnitExitError{ContainerID: c.id, Code: int(code)}
	}
	if rmErr := c.runtime.RemoveContainer(background, c.id, true); rmErr != nil {
		return errors.Join(err, fmt.Errorf("remove the unit's container: %w", rmErr))
	}
	if c.release == nil {
		return err
	}
	ctx, cancel := context.WithTimeout(background, unitVolumeReleaseTimeout)
	defer cancel()
	if relErr := c.release(ctx); relErr != nil {
		err = errors.Join(err, fmt.Errorf("release the unit's volumes: %w", relErr))
	}
	return err
}

// Signal signals the container's main process. It is process 1 of the
// container's own pid namespace, so the kernel ends every other process of
// the container before its exit is reported: once it has exited, none is left.
func (c *unitContainer) Signal(sig os.Signal) error {
	select {
	case <-c.exited:
		return os.ErrProcessDone
	default:
	}
	if _, ok := sig.(syscall.Signal); !ok {
		return errors.New("containerruntime: unsupported signal " + sig.String())
	}
	return c.process.Signal(sig)
}
