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

//go:build integration && linux && cgo

package unit_test

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unit"
)

// Each unit runs alone in a leaf of its own that carries its own limits, and
// stopping one unit removes its leaf and no other.
func TestUnit_OneLeafEach(t *testing.T) {
	n := newNode(t,
		unit.Definition{Name: "limited", Limits: unit.Limits{MemoryMax: memoryLimit, CPUMax: "50000 100000"}},
		unit.Definition{Name: "smaller", Limits: unit.Limits{MemoryMax: memoryLimit / 2}},
		unit.Definition{Name: "free"},
	)
	for _, name := range []string{"limited", "smaller", "free"} {
		assert.Equal(t, []string{n.pid(t, name)}, strings.Fields(readAttribute(t, name, "cgroup.procs")),
			"the leaf of %s holds its process and nothing else", name)
	}
	assert.Equal(t, strconv.Itoa(memoryLimit), readAttribute(t, "limited", "memory.max"))
	assert.Equal(t, "50000 100000", readAttribute(t, "limited", "cpu.max"))
	assert.Equal(t, strconv.Itoa(memoryLimit/2), readAttribute(t, "smaller", "memory.max"))
	assert.Equal(t, "max", readAttribute(t, "free", "memory.max"))

	smaller, free := n.pid(t, "smaller"), n.pid(t, "free")
	require.NoError(t, n.Stop(testContext(t), "limited"))
	assert.NoDirExists(t, leaf("limited"))
	assert.Equal(t, smaller, n.pid(t, "smaller"))
	assert.Equal(t, free, n.pid(t, "free"))
}

// A unit that goes over its memory limit is killed and started again; the
// other unit answers throughout from the process it had.
func TestUnit_MemoryLimitKillsOnlyThatUnit(t *testing.T) {
	n := newNode(t,
		unit.Definition{Name: "greedy", Limits: unit.Limits{MemoryMax: memoryLimit}},
		unit.Definition{Name: "other", Limits: unit.Limits{MemoryMax: memoryLimit}},
	)
	first := n.pid(t, "greedy")
	halt := n.load(t, "other", n.pid(t, "other"))

	answer, err := n.get(testContext(t), "greedy", "/fill")
	require.Error(t, err, "the unit survived: %s", answer)
	require.NotContains(t, err.Error(), "status", "the unit was not killed")
	require.Eventually(t, func() bool {
		report, err := n.Report("greedy")
		return err == nil && report.State == unit.Running && report.Restarts == 1
	}, testTimeout, 10*time.Millisecond, "the unit was not started again")

	report, err := n.Report("greedy")
	require.NoError(t, err)
	require.NotNil(t, report.LastExit)
	assert.Equal(t, first, strconv.Itoa(report.LastExit.PID))
	var exit *exec.ExitError
	require.ErrorAs(t, report.LastExit.Cause, &exit)
	status, ok := exit.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	assert.Equal(t, syscall.SIGKILL, status.Signal())
	assert.NotEqual(t, first, n.pid(t, "greedy"))

	require.NoError(t, halt(3))
	usage, err := n.cgroups.Memory("other")
	require.NoError(t, err)
	assert.Zero(t, usage.OOMKill)
}

// The row's proof: every unit is restarted in turn while all the others
// answer requests without one failure, each from the process it had.
func TestUnit_RestartEachInTurnUnderLoad(t *testing.T) {
	names := []string{"a", "b", "c", "d"}
	n := newNode(t,
		unit.Definition{Name: "a", Limits: unit.Limits{MemoryMax: memoryLimit}},
		unit.Definition{Name: "b", After: []string{"a"}},
		unit.Definition{Name: "c"},
		unit.Definition{Name: "d", After: []string{"c"}},
	)
	for _, target := range names {
		old := n.pid(t, target)
		halts := map[string]func(int) error{}
		for _, other := range names {
			if other != target {
				halts[other] = n.load(t, other, n.pid(t, other))
			}
		}
		require.NoError(t, n.Restart(testContext(t), target), target)
		assert.NotEqual(t, old, n.pid(t, target), "%s kept its process", target)
		for other, halt := range halts {
			assert.NoError(t, halt(3), "while %s restarted", target)
			report, err := n.Report(other)
			require.NoError(t, err)
			assert.Zero(t, report.Restarts, "%s ended while %s restarted", other, target)
		}
	}
}
