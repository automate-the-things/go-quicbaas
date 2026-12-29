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
	"strconv"
)

// bytesPerMB is the number of bytes in a mebibyte.
const bytesPerMB int64 = 1024 * 1024

// WorkspaceBuildHeadroomBytes is the memory a sandboxed worker needs OUTSIDE
// its tmpfs workspace: the agent process, a compiler, a linker, and the test
// binaries it runs. It is the term that makes the memory budget a real check
// rather than an identity — a container whose whole limit is its tmpfs has
// nowhere to run the build the tmpfs exists to hold.
//
// IT IS A CONSTANT, NOT A KNOB, on purpose. An operator who could dial it to
// zero to make a refusal go away would have configured exactly the
// under-provisioned container the check exists to reject, and the refusal is
// the cheap failure: the expensive one is an OOM kill partway through an
// attempt, which reads as a flaky build rather than as a misconfiguration.
//
// 1 GiB is measured against this repository's own worker image, where
// `go build ./...` followed by `go test -race` on a single package is the
// heaviest thing an attempt routinely does.
const WorkspaceBuildHeadroomBytes int64 = 1024 * bytesPerMB

// MemoryBudgetError reports a container whose memory limit cannot hold its own
// tmpfs mounts plus the build that runs in them.
//
// A tmpfs is not disk with a different name: every byte written to it is a
// byte of the container's memory cgroup, shared with the compiler, the linker
// and the test binaries running beside it. A container whose limit equals its
// tmpfs size has no memory to work in, and it does not fail at launch — it
// fails partway through an attempt, as an OOM kill that reads like a flaky
// build. Refusing it at validation is the difference between a configuration
// error an operator can see and a recurring mystery.
type MemoryBudgetError struct {
	// TmpfsBytes is the sum of TmpfsSizeBytes across the spec's tmpfs
	// mounts.
	TmpfsBytes int64

	// HeadroomBytes is the non-tmpfs footprint the check reserves; see
	// WorkspaceBuildHeadroomBytes.
	HeadroomBytes int64

	// MemoryBytes is the limit the spec set.
	MemoryBytes int64
}

// ShortfallBytes is how much more memory the container needs — the number an
// operator raises the limit by, or lowers the tmpfs by.
func (e *MemoryBudgetError) ShortfallBytes() int64 {
	return e.TmpfsBytes + e.HeadroomBytes - e.MemoryBytes
}

// Error names the shortfall and every term that produced it, so the message
// alone is enough to fix the configuration.
func (e *MemoryBudgetError) Error() string {
	return "container memory limit of " + strconv.FormatInt(e.MemoryBytes, 10) +
		" bytes is short by " + strconv.FormatInt(e.ShortfallBytes(), 10) +
		" bytes: " + strconv.FormatInt(e.TmpfsBytes, 10) +
		" bytes of tmpfs mounts plus " + strconv.FormatInt(e.HeadroomBytes, 10) +
		" bytes of build headroom needs " +
		strconv.FormatInt(e.TmpfsBytes+e.HeadroomBytes, 10) + " bytes"
}

// ValidateMemoryBudget checks that a spec's memory limit leaves room to work
// in after its tmpfs mounts are accounted for. ContainerSpec.Validate calls
// it, so every launch path is covered and none can opt out.
//
// TWO SPECS ARE NOT CHECKED, and both are the same judgement:
//
//   - A spec with no memory limit (MemoryBytes <= 0) has no budget to exceed.
//     It is the transitional default — unbounded, as it has always been —
//     and refusing it would reject every container in the fleet today.
//   - A spec with a limit but no sized tmpfs has nothing sharing its memory
//     with a build, so the headroom term does not apply: a 64 MiB helper
//     container is correctly configured, not under-provisioned.
//
// An UNSIZED tmpfs on a limited container is likewise not a shortfall to
// compute — it is bounded by the cgroup itself — so it contributes nothing
// here and is left to the limit to contain.
func ValidateMemoryBudget(spec *ContainerSpec) error {
	if spec == nil {
		return &InputValidationError{Field: "spec", Message: "cannot be nil"}
	}
	if spec.MemoryBytes <= 0 {
		return nil
	}
	var tmpfsTotal int64
	for i := range spec.Mounts {
		if spec.Mounts[i].Type == MountTypeTmpfs {
			tmpfsTotal += spec.Mounts[i].TmpfsSizeBytes
		}
	}
	if tmpfsTotal == 0 {
		return nil
	}
	if tmpfsTotal+WorkspaceBuildHeadroomBytes <= spec.MemoryBytes {
		return nil
	}
	return &MemoryBudgetError{
		TmpfsBytes:    tmpfsTotal,
		HeadroomBytes: WorkspaceBuildHeadroomBytes,
		MemoryBytes:   spec.MemoryBytes,
	}
}
