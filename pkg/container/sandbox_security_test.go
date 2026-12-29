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
	"slices"
	"testing"
)

func TestSandboxSecurity_ZeroValueIsTheSecureDefault(t *testing.T) {
	spec := &ContainerSpec{Image: "worker:1"}
	if err := (SandboxSecurity{}).Apply(spec); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !slices.Equal(spec.CapDrop, []string{"ALL"}) {
		t.Errorf("CapDrop = %v, want [ALL]", spec.CapDrop)
	}
	if want := []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"}; !slices.Equal(spec.CapAdd, want) {
		t.Errorf("CapAdd = %v, want %v", spec.CapAdd, want)
	}
	if spec.PidsLimit != DefaultSandboxPidsLimit {
		t.Errorf("PidsLimit = %d, want %d", spec.PidsLimit, DefaultSandboxPidsLimit)
	}
	wantUlimits := []ContainerUlimit{{Name: UlimitMemlock, Soft: 4 << 30, Hard: 4 << 30}}
	if !slices.Equal(spec.Ulimits, wantUlimits) {
		t.Errorf("Ulimits = %v, want %v", spec.Ulimits, wantUlimits)
	}
	if err := spec.Validate(); err != nil {
		t.Fatalf("the secured spec does not validate: %v", err)
	}
}

// TestSandboxSecurity_OverridesWhatTheSpecCarried: a caller-built spec cannot
// keep --privileged, a wider capability grant, its own pids bound or its own
// ulimits.
func TestSandboxSecurity_OverridesWhatTheSpecCarried(t *testing.T) {
	spec := &ContainerSpec{
		Image:      "worker:1",
		Privileged: true,
		CapAdd:     []string{"SYS_ADMIN", "NET_RAW"},
		CapDrop:    []string{"MKNOD"},
		PidsLimit:  1 << 20,
		Ulimits:    []ContainerUlimit{{Name: UlimitMemlock, Soft: 1 << 40, Hard: 1 << 40}, {Name: "nofile", Soft: 1, Hard: 1}},
	}
	if err := (SandboxSecurity{}).Apply(spec); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if spec.Privileged {
		t.Error("Privileged survived the policy")
	}
	if slices.Contains(spec.CapAdd, "SYS_ADMIN") || slices.Contains(spec.CapAdd, "NET_RAW") {
		t.Errorf("CapAdd = %v kept the caller's grant", spec.CapAdd)
	}
	if !slices.Equal(spec.CapDrop, []string{"ALL"}) {
		t.Errorf("CapDrop = %v, want [ALL]", spec.CapDrop)
	}
	if spec.PidsLimit != DefaultSandboxPidsLimit {
		t.Errorf("PidsLimit = %d, want the policy's %d", spec.PidsLimit, DefaultSandboxPidsLimit)
	}
	if want := (SandboxSecurity{}).EffectiveUlimits(); !slices.Equal(spec.Ulimits, want) {
		t.Errorf("Ulimits = %v, want the policy's %v", spec.Ulimits, want)
	}
}

// TestSandboxSecurity_ConfiguredValuesReplaceTheDefaults: an operator's list
// replaces the default set (normalized, deduplicated, sorted) and an operator's
// pids limit replaces the default bound.
func TestSandboxSecurity_ConfiguredValuesReplaceTheDefaults(t *testing.T) {
	policy := SandboxSecurity{
		CapAdd:    []string{"cap_setuid", "SETGID", "CAP_SETUID", " kill "},
		PidsLimit: 512,
		Ulimits: []ContainerUlimit{
			{Name: "nofile", Soft: 1024, Hard: 4096},
			{Name: UlimitMemlock, Soft: 1 << 30, Hard: 2 << 30},
		},
	}
	if err := policy.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	spec := &ContainerSpec{Image: "worker:1"}
	if err := policy.Apply(spec); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if want := []string{"KILL", "SETGID", "SETUID"}; !slices.Equal(spec.CapAdd, want) {
		t.Errorf("CapAdd = %v, want %v", spec.CapAdd, want)
	}
	if spec.PidsLimit != 512 {
		t.Errorf("PidsLimit = %d, want 512", spec.PidsLimit)
	}
	// A configured memlock replaces the default; any other name is added.
	wantUlimits := []ContainerUlimit{
		{Name: UlimitMemlock, Soft: 1 << 30, Hard: 2 << 30},
		{Name: "nofile", Soft: 1024, Hard: 4096},
	}
	if !slices.Equal(spec.Ulimits, wantUlimits) {
		t.Errorf("Ulimits = %v, want %v", spec.Ulimits, wantUlimits)
	}
}

func TestSandboxSecurity_RefusesAPolicyThatCannotBeApplied(t *testing.T) {
	cases := map[string]SandboxSecurity{
		"NegativePidsLimit": {PidsLimit: -1},
		"AddBackAll":        {CapAdd: []string{"all"}},
		"AddBackCapAll":     {CapAdd: []string{"CAP_ALL"}},
		"EmptyName":         {CapAdd: []string{"SETUID", "  "}},
		"Malformed":         {CapAdd: []string{"NET_RAW;rm"}},
		"UnknownUlimit":     {Ulimits: []ContainerUlimit{{Name: "memlok", Soft: 1, Hard: 1}}},
		"SoftAboveHard":     {Ulimits: []ContainerUlimit{{Name: UlimitMemlock, Soft: 2, Hard: 1}}},
		"UlimitNamedTwice": {Ulimits: []ContainerUlimit{
			{Name: UlimitMemlock, Soft: 1, Hard: 1}, {Name: UlimitMemlock, Soft: 2, Hard: 2},
		}},
	}
	for name, policy := range cases {
		t.Run(name, func(t *testing.T) {
			if err := policy.Validate(); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("Validate() = %v, want ErrInvalidInput", err)
			}
			spec := &ContainerSpec{Image: "worker:1", CapAdd: []string{"UNTOUCHED"}}
			if err := policy.Apply(spec); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("Apply() = %v, want ErrInvalidInput", err)
			}
			if !slices.Equal(spec.CapAdd, []string{"UNTOUCHED"}) || spec.CapDrop != nil || spec.Ulimits != nil {
				t.Fatalf("a refused Apply modified the spec: %+v", spec)
			}
		})
	}
}

func TestSandboxSecurity_ApplyRefusesANilSpec(t *testing.T) {
	if err := (SandboxSecurity{}).Apply(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Apply(nil) = %v, want ErrInvalidInput", err)
	}
}

func TestContainerSpec_RejectsANegativePidsLimit(t *testing.T) {
	spec := &ContainerSpec{Image: "worker:1", PidsLimit: -1}
	if err := spec.Validate(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Validate() = %v, want ErrInvalidInput", err)
	}
}

func TestSandboxSecurity_ClearsBrokerClassAndDevices(t *testing.T) {
	spec := &ContainerSpec{
		Image:          "ghcr.io/example/agent:v1",
		PrivilegeClass: PrivilegeClassBroker,
		Devices:        []ContainerDevice{{HostPath: "/dev/sda"}},
	}
	if err := (SandboxSecurity{}).Apply(spec); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if spec.PrivilegeClass != "" || len(spec.Devices) != 0 {
		t.Errorf("PrivilegeClass = %q, Devices = %+v, want both empty", spec.PrivilegeClass, spec.Devices)
	}
	if args := spec.PrivilegeRunArgs(); slices.Contains(args, "--device") {
		t.Errorf("PrivilegeRunArgs = %v, want no --device", args)
	}
}
