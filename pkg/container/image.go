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

package container

import (
	"context"
	"strconv"
	"strings"
)

// =============================================================================
// Image lifecycle — build, inspect, tag, push and one-shot runs
// =============================================================================
//
// The sandbox spawns containers FROM images; these operations MAKE them. They
// live on ExecContainerRuntime rather than in a second docker client because
// the engine a worker image is built on has to be the engine the workers are
// spawned on, and this is the one type that already knows which engine that
// is (docker or podman, detected once at startup).
//
// NONE OF THIS IS ON THE ContainerRuntime INTERFACE. The spawn path needs none
// of it, and the one consumer that does — the Software Factory worker image
// refresh (pkg/sdlc/workerimage) — names the narrow interface it needs. A
// remote fleet node's runtime therefore never grows a build surface.
//
// EVERY INVOCATION GOES THROUGH runImageCommand, a field for the same reason
// ExecContainerRuntime.inspect is one: the argv each operation builds and the
// output each one parses are the parts worth proving, and neither needs an
// engine installed to be proved.

// ImageBuildSpec describes one image build.
type ImageBuildSpec struct {
	// Dockerfile is the build definition, handed to the engine on stdin.
	//
	// THE BUILD CONTEXT IS EMPTY. A Dockerfile that COPYs from its context
	// cannot be built this way, and that is the point: the only inputs are the
	// Dockerfile, the build arguments and what its own RUN steps fetch, so the
	// image is a function of exactly what the caller passed.
	Dockerfile []byte

	// Tags are the references the built image is tagged with. At least one is
	// required: an untagged image is garbage the next prune removes.
	Tags []string

	// BuildArgs are passed as --build-arg KEY=VALUE.
	BuildArgs map[string]string

	// Labels are passed as --label KEY=VALUE, on top of any LABEL the
	// Dockerfile declares.
	Labels map[string]string

	// Pull re-resolves the base images (--pull), so a rebuild takes the base
	// image's security updates rather than whatever this host cached.
	Pull bool
}

// ImageInfo is what an inspect reports about one local image.
type ImageInfo struct {
	// ID is the engine's local image ID ("sha256:<hex>"): the identity a
	// container records and the value a gate pins to.
	ID string

	// Labels are the image's configuration labels.
	Labels map[string]string

	// RepoDigests are the "repository@sha256:<hex>" manifest digests the image
	// is known by in registries it was pushed to or pulled from.
	RepoDigests []string
}

// ImageRunSpec is one foreground, auto-removed container run whose output is
// captured. It is how an image is PROBED: the command's exit status and output
// are the answer, so a non-zero exit is reported on the result rather than
// raised as an error.
type ImageRunSpec struct {
	// Image is the reference to run — a tag, or an image ID to pin the run to
	// exactly one build.
	Image string

	// User is the --user uid:gid the command runs as. Empty takes the image's.
	User string

	// Env is the command's environment, written to a private 0600 env file
	// rather than to argv.
	Env map[string]string

	// NetworkNone runs the command with --network none.
	NetworkNone bool

	// Mounts are bind mounts, in the spawn path's own shape.
	Mounts []ContainerMount

	// Command is the argv run in place of the image's command. Required.
	Command []string

	// Security, when set, runs the command under that sandbox policy —
	// rendered by SandboxSecurity.Apply and ContainerSpec.PrivilegeRunArgs,
	// the same two calls a spawn makes — so a probe proves the boundary a
	// worker actually runs under rather than a copy of it.
	Security *SandboxSecurity

	// Stdin is fed to the command's standard input (the run gains -i). Nil
	// runs it with none.
	Stdin []byte
}

// RegistryAuth is the credential a push logs in with.
//
// It is used for one push and nothing else: the login is written to a private
// client configuration directory created for that push and removed after it,
// so the host's own engine configuration never holds it.
type RegistryAuth struct {
	// Username is the registry account.
	Username string

	// Secret is the account's password or token.
	Secret []byte `json:"secret,omitempty"`
}

// RegistryHost is the registry an image reference names: its first path
// component when that looks like a host (it carries a dot or a port, or is
// "localhost"), and Docker Hub otherwise.
func RegistryHost(image string) string {
	repository := ImageRepository(image)
	first, _, found := strings.Cut(repository, "/")
	if found && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return "docker.io"
}

// ImageLister is a container runtime that can list the images on its host.
// An agent reports the list so placement sends a spawn only to a host that
// has the spawn's image.
type ImageLister interface {
	ListImages(ctx context.Context) ([]string, error)
}

// PrivilegeRunArgs returns the run flags that bound what the container may do:
// --pids-limit, --privileged, --cap-add, --cap-drop and --ulimit, in that
// order. It is
// the ONE renderer of those flags — the runtime launches with it, and
// the worker image probes run with it (ImageRunSpec.Security), both under
// `make test-worker-image` and in the refresh gate
// — so the probe cannot certify a boundary the spawn does not use.
//
// Privilege is emitted so the launched container matches the spec
// ContainerConfigDigest measured. Capabilities and ulimits are sorted by the
// same helpers the digest uses: if the two orderings could differ, a spec
// could measure one way and launch another.
func (s *ContainerSpec) PrivilegeRunArgs() []string {
	var args []string
	if s.PidsLimit > 0 {
		args = append(args, "--pids-limit", strconv.FormatInt(s.PidsLimit, 10))
	}
	if s.Privileged {
		args = append(args, "--privileged")
	}
	for _, capability := range sortedCopy(s.CapAdd) {
		args = append(args, "--cap-add", capability)
	}
	for _, capability := range sortedCopy(s.CapDrop) {
		args = append(args, "--cap-drop", capability)
	}
	for _, u := range sortedUlimits(s.Ulimits) {
		args = append(args, "--ulimit", u.RunArg())
	}
	for _, d := range s.Devices {
		args = append(args, "--device", d.RunArg())
	}
	return args
}
