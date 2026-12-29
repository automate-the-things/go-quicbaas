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
	"slices"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// TestRunArgs_UlimitsAreEmittedSortedAndOnlyWhenSet: a spec that never set a
// ulimit launches the command line it always did, and one that did launches
// them in the order the digest measures them.
func TestRunArgs_UlimitsAreEmittedSortedAndOnlyWhenSet(t *testing.T) {
	unset := detachedRunArgs(t, &container.ContainerSpec{Image: "alpine"})
	if slices.Contains(unset, "--ulimit") {
		t.Fatalf("a spec with no ulimits launched with --ulimit: %q", unset)
	}
	spec := &container.ContainerSpec{Image: "alpine", Ulimits: []container.ContainerUlimit{
		{Name: "nofile", Soft: 1024, Hard: 4096},
		{Name: container.UlimitMemlock, Soft: 1 << 30, Hard: 1 << 30},
	}}
	want := []string{"--ulimit", "memlock=1073741824:1073741824", "--ulimit", "nofile=1024:4096"}
	if got := spec.PrivilegeRunArgs(); !slices.Equal(got, want) {
		t.Fatalf("PrivilegeRunArgs() = %q, want %q", got, want)
	}
	if spec.Ulimits[0].Name != "nofile" {
		t.Fatal("rendering sorted the caller's slice in place")
	}
	requireSecureRunArgs(t, detachedRunArgs(t, spec), want)
}
