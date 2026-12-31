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

//go:build integration && linux && cgo && containers_image_openpgp && exclude_graphdriver_btrfs

package containerruntime_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/internal/containerruntime"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unit"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

const (
	// unitCgroupParent holds the leaves of the container units under test.
	unitCgroupParent = "container-unit-it"
	unitMemoryLimit  = 64 << 20
	// countScript is a unit that does work until SIGTERM: it counts up in
	// /data/count. Process 1 has no default action for SIGTERM, hence the
	// trap.
	countScript = `trap 'exit 0' TERM
n=0
while :; do
  n=$((n+1))
  echo $n > /data/next
  /bin/busybox mv /data/next /data/count
  /bin/busybox sleep 0.05
done`
)

// containerNode is a supervisor whose units are containers.
type containerNode struct {
	*unit.Supervisor
	data map[string]string
}

// newContainerNode starts names, each a counting container in a leaf of its
// own, and stops them when the test ends. Every leaf is gone after that, or
// the test fails.
func newContainerNode(t *testing.T, names ...string) *containerNode {
	t.Helper()
	ctx := testContext(t)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "policy.json"), []byte(acceptAnythingPolicy), 0o600))
	rt, err := containerruntime.NewRuntime(ctx, leftoverRuntimeConfig(dir, registryHost(t)))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, rt.Close()) })
	image, digest := pushShellImage(t, "containerruntime/unit")

	node := &containerNode{data: map[string]string{}}
	var definitions []unit.Definition
	for _, name := range names {
		node.data[name] = t.TempDir()
		definitions = append(definitions, unit.Definition{
			Name:      name,
			Class:     "container",
			Readiness: unit.ReadyOnStart,
			Limits:    unit.Limits{MemoryMax: unitMemoryLimit},
		})
	}
	runner := containerruntime.NewUnitRunner(containerruntime.NewJobRuntime(rt),
		func(_ context.Context, name string) (*orchestration.ContainerSpec, error) {
			return &orchestration.ContainerSpec{
				Name:           "unit-" + name,
				Image:          strings.TrimSuffix(image, ":latest") + "@" + digest.String(),
				Command:        []string{"/bin/sh", "-c", countScript},
				Network:        "none",
				CapDrop:        []string{"ALL"},
				PidsLimit:      16,
				MilliCPU:       500,
				ReadOnlyRootfs: true,
				Mounts:         []orchestration.ContainerMount{{Source: node.data[name], Target: "/data"}},
			}, nil
		})
	node.Supervisor = unit.New(unit.Config{
		Units:          definitions,
		Launchers:      map[string]unit.Launcher{"container": runner},
		Cgroups:        &unit.CgroupManager{Parent: unitCgroupParent},
		RestartBackoff: 10 * time.Millisecond,
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		assert.NoError(t, node.Shutdown(ctx))
		for _, name := range names {
			assert.NoDirExists(t, unitLeaf(name), "the leaf of %s outlived its unit", name)
		}
		if err := os.Remove(filepath.Join(unit.DefaultCgroupRoot, unitCgroupParent)); !errors.Is(err, os.ErrNotExist) {
			assert.NoError(t, err)
		}
	})
	require.NoError(t, node.StartAll(ctx))
	return node
}

func unitLeaf(name string) string {
	return filepath.Join(unit.DefaultCgroupRoot, unitCgroupParent, name)
}

// pid is the unit's main process, which must run inside the unit's leaf.
func (n *containerNode) pid(t *testing.T, name string) int {
	t.Helper()
	pid, err := n.PID(name)
	require.NoError(t, err)
	require.NotZero(t, pid, "%s has no process", name)
	cgroup, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cgroup"))
	require.NoError(t, err)
	require.Contains(t, string(cgroup), "/"+unitCgroupParent+"/"+name+"/", "%s runs outside its leaf", name)
	return pid
}

// awaitWork waits until the unit has counted on from where it is now.
func (n *containerNode) awaitWork(t *testing.T, name string) {
	t.Helper()
	count := func() string {
		content, err := os.ReadFile(filepath.Join(n.data[name], "count"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			require.NoError(t, err)
		}
		return string(content)
	}
	before := count()
	require.Eventually(t, func() bool { return count() != before }, testTimeout, 10*time.Millisecond, "%s does no work", name)
}

// Every container unit is restarted in turn, by the operator and by a crash,
// while all the others go on working in the process they had.
func TestContainerUnit_RestartEachInTurn(t *testing.T) {
	names := []string{"a", "b", "c"}
	node := newContainerNode(t, names...)
	limit, err := os.ReadFile(filepath.Join(unitLeaf("a"), "memory.max"))
	require.NoError(t, err)
	assert.Equal(t, strconv.Itoa(unitMemoryLimit), strings.TrimSpace(string(limit)))

	replace := map[string]func(name string, pid int){
		"restart": func(name string, _ int) {
			require.NoError(t, node.Restart(testContext(t), name))
		},
		"crash": func(name string, pid int) {
			require.NoError(t, syscall.Kill(pid, syscall.SIGKILL))
			require.Eventually(t, func() bool {
				report, err := node.Report(name)
				return err == nil && report.State == unit.Running && report.Restarts == 1
			}, testTimeout, 10*time.Millisecond, "%s was not started again", name)
			report, err := node.Report(name)
			require.NoError(t, err)
			require.NotNil(t, report.LastExit)
			var exit *containerruntime.UnitExitError
			require.ErrorAs(t, report.LastExit.Cause, &exit)
			assert.Equal(t, 128+int(syscall.SIGKILL), exit.Code)
		},
	}
	for _, how := range []string{"restart", "crash"} {
		for _, target := range names {
			before := map[string]int{}
			for _, name := range names {
				before[name] = node.pid(t, name)
			}
			replace[how](target, before[target])
			for _, name := range names {
				if name == target {
					assert.NotEqual(t, before[name], node.pid(t, name), "%s of %s kept its process", how, name)
				} else {
					assert.Equal(t, before[name], node.pid(t, name), "%s of %s replaced %s", how, target, name)
				}
				node.awaitWork(t, name)
			}
		}
	}
}
