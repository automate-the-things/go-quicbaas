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
	"errors"
	"testing"
)

// =============================================================================
// Workspace storage tiers
// =============================================================================
//
// Two properties carry this whole file. The first is INERTNESS: an unconfigured
// project must launch the container it has always launched, byte for byte,
// because the tier decides whether a tenant's work survives a restart. The
// second is that an UNDER-PROVISIONED BUDGET IS REFUSED — tmpfs is memory, so a
// container whose limit is its own scratch space OOM-kills itself partway
// through an attempt, which reads as a flaky build rather than as the
// misconfiguration it is.

const testMB = 1024 * 1024

// TestValidateMemoryBudget_TheUncheckedSpecs documents the two shapes that are
// deliberately not refused, both of which are correct configurations today.
func TestValidateMemoryBudget_TheUncheckedSpecs(t *testing.T) {
	t.Run("NoMemoryLimitHasNoBudgetToExceed", func(t *testing.T) {
		spec := &ContainerSpec{
			Image:  "worker:1",
			Mounts: []ContainerMount{{Target: "/workspace", Type: MountTypeTmpfs, TmpfsSizeBytes: 64 << 30}},
		}
		if err := ValidateMemoryBudget(spec); err != nil {
			t.Fatalf("ValidateMemoryBudget: %v", err)
		}
	})
	t.Run("ALimitedContainerWithNoTmpfsIsNotUnderProvisioned", func(t *testing.T) {
		spec := &ContainerSpec{Image: "sidecar:1", MemoryBytes: 64 * testMB}
		if err := ValidateMemoryBudget(spec); err != nil {
			t.Fatalf("ValidateMemoryBudget: %v", err)
		}
	})
	t.Run("AnUnsizedTmpfsIsBoundedByTheCgroupItself", func(t *testing.T) {
		spec := &ContainerSpec{
			Image:       "worker:1",
			MemoryBytes: 64 * testMB,
			Mounts:      []ContainerMount{{Target: "/workspace", Type: MountTypeTmpfs}},
		}
		if err := ValidateMemoryBudget(spec); err != nil {
			t.Fatalf("ValidateMemoryBudget: %v", err)
		}
	})
	t.Run("NilSpecIsRefused", func(t *testing.T) {
		err := ValidateMemoryBudget(nil)
		var invalid *InputValidationError
		if !errors.As(err, &invalid) || invalid.Field != "spec" {
			t.Fatalf("err = %T %v, want an InputValidationError on spec", err, err)
		}
	})
}

// TestValidateMemoryBudget_EveryTmpfsCounts proves the budget is a property of
// the whole container rather than of the workspace: a second tmpfs mount is
// memory too, and a check that measured only the checkout would approve a
// container whose combined scratch space cannot fit.
func TestValidateMemoryBudget_EveryTmpfsCounts(t *testing.T) {
	spec := &ContainerSpec{
		Image:       "worker:1",
		MemoryBytes: 2560 * testMB,
		Mounts: []ContainerMount{
			{Target: "/workspace", Type: MountTypeTmpfs, TmpfsSizeBytes: 1024 * testMB},
			{Target: "/tmp", Type: MountTypeTmpfs, TmpfsSizeBytes: 1024 * testMB},
		},
	}
	err := ValidateMemoryBudget(spec)
	var budget *MemoryBudgetError
	if !errors.As(err, &budget) {
		t.Fatalf("ValidateMemoryBudget() = %T %v, want a MemoryBudgetError", err, err)
	}
	if budget.TmpfsBytes != 2048*testMB {
		t.Errorf("TmpfsBytes = %d, want both tmpfs mounts summed", budget.TmpfsBytes)
	}
	if budget.ShortfallBytes() != 512*testMB {
		t.Errorf("ShortfallBytes() = %d, want %d", budget.ShortfallBytes(), 512*testMB)
	}
	// Either mount alone fits; only their SUM does not. That is the whole
	// point of measuring the container rather than the checkout.
	spec.Mounts = spec.Mounts[:1]
	if err := ValidateMemoryBudget(spec); err != nil {
		t.Fatalf("one tmpfs mount alone was refused: %v", err)
	}
}

// TestContainerSpecValidate_EnforcesTheMemoryBudget is the fail-closed wiring
// itself: the check lives on the path every launch already takes, so no caller
// can build a spec that skips it. ExecContainerRuntime.Run and RunInteractive
// both call Validate.
func TestContainerSpecValidate_EnforcesTheMemoryBudget(t *testing.T) {
	spec := &ContainerSpec{
		Image:       "worker:1",
		MemoryBytes: 1024 * testMB,
		Mounts: []ContainerMount{
			{Target: "/workspace", Type: MountTypeTmpfs, TmpfsSizeBytes: 1024 * testMB},
		},
	}
	var budget *MemoryBudgetError
	if err := spec.Validate(); !errors.As(err, &budget) {
		t.Fatalf("Validate() = %T %v, want a MemoryBudgetError", err, err)
	}

	spec.MemoryBytes = 1024*testMB + WorkspaceBuildHeadroomBytes
	if err := spec.Validate(); err != nil {
		t.Fatalf("Validate() refused a spec inside its budget: %v", err)
	}
}
