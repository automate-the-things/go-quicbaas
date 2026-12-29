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

package orchestration

import (
	"strconv"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// bytesPerMB converts the project record's megabyte-denominated sizes to the
// bytes the container spec and the runtime speak.
const bytesPerMB int64 = 1024 * 1024

// =============================================================================
// Workspace storage tiers — where a sandboxed agent's checkout actually lives
// =============================================================================
//
// A sandboxed agent writes continuously: a clone, a build cache, test
// binaries, and every edit it makes. Bind-mounted from the host, all of it
// lands on the operator's SSD, per attempt, forever. The EPHEMERAL tier moves
// the checkout into a sized tmpfs inside the container instead, so the writes
// never reach a disk at all.
//
// THE THREE TIERS, AND WHICH ONE THIS FILE OWNS:
//
//   - EPHEMERAL (this file): the checkout, on a container-local tmpfs sized by
//     the project record and bounded by the container's own memory cgroup.
//     Nothing survives the container.
//
//   - SHARED PERSISTENT: caches worth keeping across attempts — a module
//     cache, an npm cache, a layer cache. THIS IS ALREADY BUILT AND IS NOT
//     REBUILT HERE: it is SpawnSessionRequest.ExtraMounts, authorized against
//     the operator's MountPolicy before any side effect (pkg/policy/mount). A
//     second mount path for the same job would be a second policy surface to
//     get wrong, and the tmpfs checkout deliberately leaves those mounts
//     untouched — an ephemeral workspace with an ephemeral module cache would
//     invert the goal, because a cold download per attempt costs more than the
//     writes the tmpfs saves.
//
//   - PER-SESSION PERSISTENT: what must outlive the container even though the
//     checkout does not. The transcript is already the daemon's. The WORK is
//     the branch, and it persists BY BEING PUSHED, not by living in a
//     surviving working tree — see JobRun.PushTurn, which publishes after
//     every turn that touched the tree.
//
// EVERY FIELD HERE IS INERT AT ITS ZERO VALUE. An unset tier keeps exactly the
// host bind mount every project has always had, an unset size leaves the
// runtime's own default, and a spec built before this dimension existed
// produces a byte-identical command line and a byte-identical
// ContainerConfigDigest. That is deliberate: the tier changes where a tenant's
// work lives, so it is opted into per project and never arrived at by default.

// WorkspaceTier names the storage tier a project's sandboxed checkout mount
// uses.
type WorkspaceTier string

const (
	// WorkspaceTierUnset is the zero value, and it means what the project
	// meant before the tier existed: the checkout is a host bind mount.
	// Resolving the zero value to the ephemeral tier instead would silently
	// move every existing project's work into RAM and lose anything a turn
	// had not pushed, so "unset" and "persistent" deliberately behave
	// identically rather than the default being the new behaviour.
	WorkspaceTierUnset WorkspaceTier = ""

	// WorkspaceTierPersistent states the historical behaviour explicitly:
	// the checkout is bind-mounted from the host workspace root, on
	// whatever filesystem that root lives on, and survives the container.
	WorkspaceTierPersistent WorkspaceTier = "persistent"

	// WorkspaceTierEphemeral puts the checkout on a container-local tmpfs.
	// The clone, the build and every edit live in the container's memory
	// cgroup and vanish with the container, so no agent write reaches the
	// host's disk.
	//
	// A restart therefore loses committed-but-unpushed work, which is why
	// this tier makes the post-turn push mandatory rather than tidy: see
	// JobRun.PushTurn.
	WorkspaceTierEphemeral WorkspaceTier = "ephemeral"
)

// workspaceTiers is the set of tiers a project record may name. An
// unrecognized tier is refused rather than treated as the zero value: the
// zero value is the WEAKEST reading of an operator's intent, so a typo in
// "ephemeral" would quietly leave the project writing to the disk it was
// configured off.
var workspaceTiers = map[WorkspaceTier]struct{}{
	WorkspaceTierUnset:      {},
	WorkspaceTierPersistent: {},
	WorkspaceTierEphemeral:  {},
}

// ProjectStorage is a project's storage-tier configuration: which tier its
// sandboxed checkout is mounted on, and the two sizes an ephemeral tier needs.
//
// The sizes are megabytes because that is the unit an operator reasons in;
// they are converted once, by Plan.
type ProjectStorage struct {
	// WorkspaceTier selects the tier. Empty is WorkspaceTierUnset, which
	// keeps the host bind mount.
	WorkspaceTier WorkspaceTier `json:"workspace_tier,omitempty" yaml:"workspace_tier,omitempty"`

	// WorkspaceTmpfsMB sizes the ephemeral tier's tmpfs checkout. Zero
	// leaves it unsized, which lets it grow into the whole memory cgroup —
	// the transitional default, not the recommended one.
	WorkspaceTmpfsMB int `json:"workspace_tmpfs_mb,omitempty" yaml:"workspace_tmpfs_mb,omitempty"`

	// ContainerMemoryMB is the container's memory cgroup limit. Zero leaves
	// the runtime's own default, which is usually unbounded. Setting it is
	// what turns the tmpfs from "RAM the host might run out of" into "RAM
	// this one container is allowed" — and what arms the budget check that
	// refuses a limit too small for the tmpfs plus the build.
	ContainerMemoryMB int `json:"container_memory_mb,omitempty" yaml:"container_memory_mb,omitempty"`
}

// Validate refuses a storage configuration that cannot be honoured.
//
// It is deliberately NOT where the memory budget is checked. The budget is a
// property of the assembled container — every tmpfs mount on it, not only the
// workspace — so it belongs to ContainerSpec.Validate, where no spawn path can
// route around it. This checks only what the record itself can be wrong about.
func (s ProjectStorage) Validate() error {
	if _, ok := workspaceTiers[s.WorkspaceTier]; !ok {
		return &InputValidationError{
			Field: "storage.workspace_tier",
			Message: "must be one of: " + string(WorkspaceTierPersistent) + ", " +
				string(WorkspaceTierEphemeral) + " (empty keeps the host bind mount)",
		}
	}
	if s.WorkspaceTmpfsMB < 0 {
		return &InputValidationError{Field: "storage.workspace_tmpfs_mb", Message: "cannot be negative"}
	}
	if s.ContainerMemoryMB < 0 {
		return &InputValidationError{Field: "storage.container_memory_mb", Message: "cannot be negative"}
	}
	// A sized tmpfs on a tier that mounts no tmpfs is an operator who
	// configured the ephemeral tier and forgot to select it. Accepting it
	// would leave the project on disk while its record claims otherwise.
	if s.WorkspaceTier != WorkspaceTierEphemeral && s.WorkspaceTmpfsMB > 0 {
		return &InputValidationError{
			Field:   "storage.workspace_tmpfs_mb",
			Message: "may only be set on the " + string(WorkspaceTierEphemeral) + " workspace tier",
		}
	}
	return nil
}

// Plan resolves the record into the decision one spawn acts on.
func (s ProjectStorage) Plan() WorkspaceStoragePlan {
	return WorkspaceStoragePlan{
		Tier:           s.WorkspaceTier,
		TmpfsSizeBytes: int64(s.WorkspaceTmpfsMB) * bytesPerMB,
		MemoryBytes:    int64(s.ContainerMemoryMB) * bytesPerMB,
	}
}

// WorkspaceStoragePlan is the resolved storage decision for one sandboxed
// spawn: the tier, and the two sizes in the bytes a container spec speaks.
//
// IT IS RESOLVED ONCE, at the orchestrator's pre-side-effect chokepoint, and
// carried to whichever path builds the container — the orchestrator's own
// detached spawn or a backend that launches its own sandbox. Both apply it
// through ApplyWorkspaceStorage, so a project's tier cannot reach one path and
// miss the other.
type WorkspaceStoragePlan struct {
	// Tier is the resolved tier; the zero value keeps the host bind mount.
	Tier WorkspaceTier `json:"tier,omitempty"`

	// TmpfsSizeBytes sizes the ephemeral tier's tmpfs. Zero is unsized.
	TmpfsSizeBytes int64 `json:"tmpfs_size_bytes,omitempty"`

	// MemoryBytes is the container's memory cgroup limit. Zero leaves the
	// runtime's default.
	MemoryBytes int64 `json:"memory_bytes,omitempty"`
}

// Ephemeral reports whether the plan puts the checkout on a tmpfs — the one
// question every caller of this plan actually asks.
func (p WorkspaceStoragePlan) Ephemeral() bool {
	return p.Tier == WorkspaceTierEphemeral
}

// Inert reports whether the plan asks for nothing, which is the state every
// project is in until an operator configures one. An inert plan leaves the
// container spec byte-identical.
func (p WorkspaceStoragePlan) Inert() bool {
	return p == WorkspaceStoragePlan{}
}

// ApplyWorkspaceStorage applies a resolved plan to the container spec a
// sandboxed session will launch in, mounting the checkout on the tier the
// project chose and bounding the container's memory.
//
// IT IS THE SINGLE APPLIER, AND THAT IS THE WHOLE POINT. There are two paths
// that build a sandbox container — agentServiceImpl.spawnSandboxedSession for
// a backend that does not containerize itself, and ACPBackend.sandboxSpec for
// one that does, which is the path every software-factory worker actually
// takes. A tier wired into one of them would be a tier that silently does not
// apply to half the fleet.
//
// target is the container-side path of the checkout: the mount it replaces,
// and the mount it creates when the spec has none. EVERY OTHER MOUNT IS LEFT
// EXACTLY AS IT WAS, which is what keeps the shared-persistent tier — the
// MountPolicy-authorized ExtraMounts a spawn already carries — persistent on
// an ephemeral workspace.
//
// It finishes by validating the assembled budget, so an under-provisioned
// container is refused here, before it is launched and long before it is
// OOM-killed.
func ApplyWorkspaceStorage(spec *container.ContainerSpec, target string, plan WorkspaceStoragePlan) error {
	if spec == nil {
		return &InputValidationError{Field: "spec", Message: "cannot be nil"}
	}
	if plan.Inert() {
		return nil
	}
	if _, ok := workspaceTiers[plan.Tier]; !ok {
		return &InputValidationError{
			Field:   "storage.workspace_tier",
			Message: "unknown tier " + strconv.Quote(string(plan.Tier)),
		}
	}
	if plan.TmpfsSizeBytes < 0 {
		return &InputValidationError{Field: "storage.tmpfs_size_bytes", Message: "cannot be negative"}
	}
	if plan.MemoryBytes < 0 {
		return &InputValidationError{Field: "storage.memory_bytes", Message: "cannot be negative"}
	}

	if plan.MemoryBytes > 0 {
		spec.MemoryBytes = plan.MemoryBytes
	}

	if plan.Ephemeral() {
		if target == "" {
			return &InputValidationError{
				Field:   "target",
				Message: "the container-side checkout path is required for the " + string(WorkspaceTierEphemeral) + " tier",
			}
		}
		mountWorkspaceTmpfs(spec, target, plan.TmpfsSizeBytes)
	}

	return container.ValidateMemoryBudget(spec)
}

// mountWorkspaceTmpfs replaces the spec's mount at target with a sized tmpfs,
// or prepends one when the spec mounts nothing there.
//
// REPLACING RATHER THAN ADDING is what actually removes the host bind mount:
// a tmpfs added beside it would be shadowed by whichever the runtime applied
// last, and the checkout would still be on the operator's disk. Prepending,
// when there was nothing to replace, keeps the checkout the spec's first
// mount, which is the order every reader and every digest already sees.
func mountWorkspaceTmpfs(spec *container.ContainerSpec, target string, sizeBytes int64) {
	workspace := container.ContainerMount{
		Target:         target,
		Type:           container.MountTypeTmpfs,
		TmpfsSizeBytes: sizeBytes,
	}
	for i := range spec.Mounts {
		if spec.Mounts[i].Target == target {
			spec.Mounts[i] = workspace
			return
		}
	}
	spec.Mounts = append([]container.ContainerMount{workspace}, spec.Mounts...)
}
