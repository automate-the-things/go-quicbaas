// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-trusted-platform.
//
// go-trusted-platform is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package containerruntime

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// The Runtime drives three in-process backends through the narrow interfaces
// below. In production they are runc libcontainer (containerEngine),
// go.podman.io/image/v5 (imageStore) and go.podman.io/storage (rootfsStore),
// built by newDefaultBackends on linux with cgo. No binary is looked up or
// executed: the engine re-execs the running program as the container's init
// (see RunContainerInit).

// processSpec describes one process to run inside a container: the init
// process at start, or an extra process for exec and attach.
type processSpec struct {
	Args []string
	Env  []string
	Cwd  string
	User ociUser

	// TTY gives the process a pseudo-terminal, read and written through
	// containerProcess.Console. Stdout and Stderr are unused when it is set.
	TTY bool

	// Stdin feeds the process's standard input. Nil leaves it closed. It is
	// unused when TTY is set.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// containerProcess is a process running inside a container.
type containerProcess interface {
	// Pid is the process ID in the host PID namespace.
	Pid() int

	// Wait blocks until the process exits and returns its exit code. A
	// process killed by a signal reports 128 plus the signal number.
	Wait() (int, error)

	// Signal delivers sig to the process.
	Signal(sig os.Signal) error

	// Console is the pseudo-terminal master of a TTY process, nil otherwise.
	Console() io.ReadWriteCloser

	// Release gives up on a process that outlived its kill: it kills what
	// is left of the process's workload and closes the stdio pipes the
	// process owns, so a descendant still holding them can keep neither
	// Wait blocked nor its output flowing into the caller's writers. Wait
	// returns once Release has returned.
	Release() error
}

// containerEngine creates, runs and destroys containers.
type containerEngine interface {
	// Create registers a container from its OCI configuration. Nothing runs
	// until Start. A container that already exists under id, or that still
	// has processes in the cgroup spec names, is ErrContainerAlreadyExists.
	Create(id string, spec *ociConfig) error

	// Start runs the container's init process.
	Start(id string, init processSpec) (containerProcess, error)

	// Exec runs an extra process in a running container.
	Exec(id string, process processSpec) (containerProcess, error)

	// Destroy removes a stopped container's state.
	Destroy(id string) error

	// Reclaim kills and removes a container that an earlier process of the
	// runtime created under the same state directory and never destroyed.
	// Nothing of it is registered in this process. A container the engine
	// no longer knows is already reclaimed.
	Reclaim(id string) error

	// Running reports whether a container that an earlier process of the
	// runtime left has a live init. Reclaim would kill it.
	Running(id string) (bool, error)

	// Adopt takes back a running container that an earlier process of the
	// runtime created under the same state directory: the init recorded
	// as pid, started at startTime (clock ticks since boot), still runs
	// and is the container's init. The container is registered in this
	// process and the returned process is its init, which is not this
	// process's child: Wait reports its exit with no known code (-1).
	// Adopt refuses, with a *UnitAdoptError, a container whose init is
	// gone (ErrUnitGone), whose pid names another process
	// (ErrUnitPidReused), or whose engine state is missing or disagrees
	// with the record (ErrUnitStateUnreadable).
	Adopt(id string, pid int, startTime uint64) (containerProcess, error)
}

// imageRecord is an image held in local storage.
type imageRecord struct {
	ID      string
	Names   []string
	Digests []string
	Size    int64
	Created time.Time

	// Config is what the image's OCI configuration gives a container that
	// leaves it unset.
	Config imageConfig
}

// imageConfig is the part of an image's OCI configuration a container
// inherits when its own configuration leaves it unset.
type imageConfig struct {
	Entrypoint []string
	Cmd        []string
	Env        []string
	WorkingDir string
	User       string
	Labels     map[string]string
}

// imageStore pulls, inspects and removes images in local storage.
type imageStore interface {
	// Pull copies ref from its registry into local storage, honouring the
	// signature policy, and returns the stored image.
	Pull(ctx context.Context, ref string) (imageRecord, error)

	// Inspect returns the stored image ref names, or an error matching
	// ErrImageNotFound.
	Inspect(ctx context.Context, ref string) (imageRecord, error)

	// Remove deletes the stored image ref names. With force, an image that
	// is not stored is not an error.
	Remove(ctx context.Context, ref string, force bool) error

	// Tag gives the stored image source, a reference or a "sha256:" ID,
	// the name target as well, moving the name off any image that held it.
	// A source that is not stored is an error matching ErrImageNotFound.
	Tag(ctx context.Context, source, target string) error

	// Push copies the stored image ref to the registry it names, signing in
	// with auth when it is set, and returns the pushed manifest's digest. An
	// image that is not stored is an error matching ErrImageNotFound.
	Push(ctx context.Context, ref string, auth *orchestration.RegistryAuth) (string, error)
}

// rootfsStore unpacks an image's layers into a container root filesystem.
type rootfsStore interface {
	// Create unpacks imageID into a new read-write layer for containerID,
	// mounts it, and returns the mount point. An empty imageID gives an
	// empty layer, which is what a FROM scratch stage builds on.
	Create(ctx context.Context, containerID, imageID string) (string, error)

	// Remove unmounts and deletes containerID's root filesystem.
	Remove(containerID string) error
}

// layerCommitter stores a build container's filesystem as an image.
type layerCommitter interface {
	// Commit stores containerID's read-write layer as one new layer on top
	// of the image the container was created from (none for an empty
	// layer), with config as the image's configuration and createdBy as
	// the new history entry, and returns the stored image. The container
	// is left as it was: still mounted, still removable by rootfsStore.
	Commit(ctx context.Context, containerID string, config imageConfig, createdBy string) (imageRecord, error)
}

// backends bundles the Runtime's backends with the function that releases
// them on Close.
type backends struct {
	engine containerEngine
	images imageStore
	rootfs rootfsStore
	commit layerCommitter
	close  func() error
}

// withBackends injects backends in place of the defaults NewRuntime builds.
// It is package-internal: tests use it to run the Runtime against in-memory
// doubles.
func withBackends(b *backends) RuntimeOption {
	return func(r *Runtime) {
		r.backends = b
	}
}
