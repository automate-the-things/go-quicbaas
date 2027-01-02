// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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
	"time"
)

// =============================================================================
// The running reaper
// =============================================================================
//
// The startup sweep (pkg/orchestration/container_sweep.go) removes everything a previous run of
// the daemon left, because at startup nothing can be live. A RUNNING daemon
// needs the narrower question: which of MY containers does no live session of
// mine hold? A container can come loose from its session while the daemon
// keeps running — a Close whose removal failed, a spawn torn down after its
// container started, a session the backend forgot — and a loose sandbox
// container keeps its whole writable layer, gigabytes of it, so a few of them
// fill a node's disk. The reaper is the backstop for all of those.
//
// WHAT MAKES IT SAFE IS THE SESSION LABEL. Every sandbox container carries the
// session ID it was launched for (ContainerSessionLabel), assigned BEFORE the
// launch so the label is never a placeholder. A container whose session the
// daemon's backends still hold is never touched. A container whose session is
// not held is removed only once it is older than the grace period, because a
// spawn launches its container before the handshake that registers the
// session — the grace is what keeps an in-flight spawn from being reaped.

// Labels every sandbox container carries besides ContainerOwnerLabel. They
// are what lets the reaper and an operator map a container back to the
// session, job and tenant it serves.
const (
	// ContainerAgentLabel names the backend type that launched the container.
	ContainerAgentLabel = "quicbaas.agent"

	// ContainerSessionLabel is the ID of the session the container runs.
	ContainerSessionLabel = "quicbaas.session"

	// ContainerJobLabel is the ID of the job that spawned the session. Empty
	// for a session no job spawned.
	ContainerJobLabel = "quicbaas.job"

	// ContainerTenantLabel is the tenant the session belongs to.
	ContainerTenantLabel = "quicbaas.tenant"
)

// OwnedContainer is one container a daemon's owner label claims, as the
// runtime reports it.
type OwnedContainer struct {
	// ID is the runtime's full container ID.
	ID string

	// Name is the container name, without the runtime's leading slash.
	Name string

	// CreatedAt is when the runtime created the container. Zero when the
	// runtime reported a time that could not be read.
	CreatedAt time.Time

	// SessionID, JobID and TenantID are the container's identity labels.
	SessionID string
	JobID     string
	TenantID  string
}

// OwnedContainerLister is a container runtime that can enumerate the
// containers an owner label claims, with their identity, and remove one.
type OwnedContainerLister interface {
	// ListOwned returns every container, running or exited, labelled with
	// owner.
	ListOwned(ctx context.Context, owner string) ([]OwnedContainer, error)

	// Remove force-removes a container.
	Remove(ctx context.Context, containerID string) error
}

// ContainerRemoval records one container a reaper removed and why. It is the
// audit record of the removal.
type ContainerRemoval struct {
	Container OwnedContainer
	Reason    string
}

// =============================================================================
// The orphan sweep
// =============================================================================
//
// A SESSION THAT ENDS RELEASES ITS CONTAINER — see ACPBackend.Close, which
// fires the process cancel that ends `docker run --rm`. What no teardown can
// survive is the process not running any more: a daemon killed between a spawn
// and its close leaves the container it started running, with nothing left
// that knows the session it belonged to (go-quicbaas#750, and the same shape
// as the signing-socket sweep #676).
//
// So startup sweeps. It is the one moment the daemon knows which containers
// could be its own and has none of its own running yet.
//
// WHAT MAKES THE SWEEP EXACT IS THE LABEL. Every container an agent backend
// launches carries ContainerOwnerLabel naming the daemon that launched it, and
// the sweep asks the runtime for exactly that label and removes exactly what
// comes back. A container this daemon did not launch has no such label and is
// never enumerated, let alone removed — the sweep removes only what it
// positively recognises.
//
// THE OWNER IS THE DAEMON'S OWN STATE DIRECTORY, which is what makes "its own"
// well defined across a restart and across co-tenancy. A restarted daemon has
// the same work directory and so recognises its predecessor's containers; two
// daemons on one host have different ones — sharing a work directory would
// already mean sharing the enrollment credentials and the session records under it, and
// is not a supported configuration. This is the invariant the sweep rests on,
// and it is why the label is not simply "quicbaas".

// ContainerOwnerLabel names the daemon that launched a container. Its value is
// that daemon's work directory; see the file comment for why.
const ContainerOwnerLabel = "quicbaas.owner"

// ContainerSweep is what a startup sweep did, for the log line an operator
// reads. Removed is empty on the ordinary startup that found nothing.
type ContainerSweep struct {
	// Owner is the label value the sweep claimed containers by.
	Owner string

	// Removed lists the containers it removed, in the order the runtime
	// reported them.
	Removed []string

	// Removals is the audit record of a running reaper's pass: each removed
	// container with its identity labels and the reason it was removed. The
	// startup sweep leaves it empty — at startup every owned container is an
	// orphan by construction.
	Removals []ContainerRemoval
}

// ContainerOwnerSweeper is a container runtime that can find and remove the
// containers a previous run of this daemon left behind.
//
// It is a separate interface from ContainerRuntime because it is a startup
// concern rather than a session one, and because a runtime that cannot
// enumerate its own containers is still a perfectly good runtime for
// launching them.
type ContainerOwnerSweeper interface {
	// SweepOwned removes every container labelled with owner and reports
	// what it removed.
	SweepOwned(ctx context.Context, owner string) (ContainerSweep, error)
}
