package unit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// proxyLimits are the limits of a unit with both a memory and a cpu limit.
var proxyLimits = Limits{MemoryMax: 256 << 20, CPUMax: "50000 100000"}

func TestCgroupManager_WritesTheUnitLimitsIntoALeaf(t *testing.T) {
	root := t.TempDir()
	manager := &CgroupManager{Root: root, Parent: "units"}

	leaf, err := manager.Prepare("proxy", proxyLimits)
	require.NoError(t, err)
	require.NotNil(t, leaf)
	t.Cleanup(func() { leaf.Close() })

	path := filepath.Join(root, "units", "proxy")
	memory, err := os.ReadFile(filepath.Join(path, "memory.max"))
	require.NoError(t, err)
	assert.Equal(t, strconv.FormatInt(proxyLimits.MemoryMax, 10), string(memory))
	cpu, err := os.ReadFile(filepath.Join(path, "cpu.max"))
	require.NoError(t, err)
	assert.Equal(t, proxyLimits.CPUMax, string(cpu))

	require.NoError(t, leaf.Close())
	// A real cgroup v2 leaf is removed with rmdir while its interface files
	// are still there: they are kernel-provided, not directory entries. On
	// a plain filesystem they are ordinary files, so the fixture clears them
	// before exercising the removal.
	require.NoError(t, os.Remove(filepath.Join(path, "memory.max")))
	require.NoError(t, os.Remove(filepath.Join(path, "cpu.max")))
	require.NoError(t, manager.Remove(context.Background(), "proxy"))
	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err))
	require.NoError(t, manager.Remove(context.Background(), "proxy"), "removing an absent leaf is not an error")
}

// A unit's limits name no swap policy, so Prepare never rewrites
// memory.swap.max: a limit already set on a reused leaf is kept, never
// silently widened to unlimited swap (#3689).
func TestCgroupManager_KeepsAnExistingSwapLimit(t *testing.T) {
	root := t.TempDir()
	manager := &CgroupManager{Root: root, Parent: "units"}
	path := filepath.Join(root, "units", "routing")
	require.NoError(t, os.MkdirAll(path, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(path, "memory.swap.max"), []byte("0"), 0o600))

	leaf, err := manager.Prepare("routing", proxyLimits)
	require.NoError(t, err)
	t.Cleanup(func() { leaf.Close() })

	swap, err := os.ReadFile(filepath.Join(path, "memory.swap.max"))
	require.NoError(t, err)
	assert.Equal(t, "0", string(swap))
}


// A name that is not one path component never reaches the file system, so no
// unit's leaf sits outside Parent or is shared with another unit (#3689).
func TestCgroupManager_RefusesANameThatIsNotOneComponent(t *testing.T) {
	root := t.TempDir()
	manager := &CgroupManager{Root: root, Parent: "units"}
	for _, name := range []string{"..", "../escape", "a/proxy", ".hidden", ""} {
		_, err := manager.Prepare(name, proxyLimits)
		var invalid *InvalidUnitNameError
		require.ErrorAs(t, err, &invalid, name)
		require.ErrorAs(t, manager.Remove(context.Background(), name), &invalid, name)
	}
	_, err := os.Stat(filepath.Join(root, "escape"))
	assert.True(t, os.IsNotExist(err))
}


// Kill ends every process of a leaf, also one outside the unit's process
// group: through cgroup.kill where the kernel has it, else each process of
// cgroup.procs (#3689).
func TestCgroupManager_KillEndsEveryProcessOfTheLeaf(t *testing.T) {
	root := t.TempDir()
	manager := &CgroupManager{Root: root, Parent: "units"}
	require.NoError(t, manager.Kill("absent"), "an absent leaf holds nothing to kill")

	withKill := filepath.Join(root, "units", "proxy")
	require.NoError(t, os.MkdirAll(withKill, 0o750))
	writeLeafFile(t, withKill, "cgroup.kill", "0")
	require.NoError(t, manager.Kill("proxy"))
	written, err := os.ReadFile(filepath.Join(withKill, "cgroup.kill"))
	require.NoError(t, err)
	assert.Equal(t, "1", string(written))

	escaped := exec.Command("sleep", "1000")
	escaped.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	require.NoError(t, escaped.Start())
	exited := make(chan struct{})
	go func() { _ = escaped.Wait(); close(exited) }()
	t.Cleanup(func() { _ = escaped.Process.Kill(); <-exited })
	oldKernel := filepath.Join(root, "units", "routing")
	require.NoError(t, os.MkdirAll(oldKernel, 0o750))
	writeLeafFile(t, oldKernel, "cgroup.procs", strconv.Itoa(escaped.Process.Pid)+"\n")
	require.NoError(t, manager.Kill("routing"))
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("a process listed in cgroup.procs survived Kill")
	}
}

// Without swap accounting the kernel provides no memory.swap.max, and Prepare
// must not try to create one.
func TestCgroupManager_LeavesAnAbsentSwapLimitAbsent(t *testing.T) {
	root := t.TempDir()
	manager := &CgroupManager{Root: root, Parent: "units"}

	leaf, err := manager.Prepare("routing", proxyLimits)
	require.NoError(t, err)
	t.Cleanup(func() { leaf.Close() })

	_, err = os.Stat(filepath.Join(root, "units", "routing", "memory.swap.max"))
	assert.True(t, os.IsNotExist(err), "Prepare created memory.swap.max: %v", err)
}

func TestCgroupManager_DisabledDoesNothing(t *testing.T) {
	var manager *CgroupManager
	assert.False(t, manager.Enabled())
	leaf, err := manager.Prepare("datapath", Limits{})
	require.NoError(t, err)
	assert.Nil(t, leaf)
	require.NoError(t, manager.Remove(context.Background(), "datapath"))
}

func TestCgroupManager_ReportsAnUnwritableTree(t *testing.T) {
	root := t.TempDir()
	blocked := filepath.Join(root, "blocked")
	require.NoError(t, os.WriteFile(blocked, []byte("not a directory"), 0o600))

	manager := &CgroupManager{Root: root, Parent: "blocked"}
	_, err := manager.Prepare("datapath", Limits{MemoryMax: 1})
	var cgroupErr *CgroupError
	require.ErrorAs(t, err, &cgroupErr)
	assert.Equal(t, "create", cgroupErr.Op)
}

func TestCgroupManager_DelegatesControllersDownEveryParentDirectory(t *testing.T) {
	root := t.TempDir()
	manager := &CgroupManager{Root: root, Parent: "units.slice/edge"}

	leaf, err := manager.Prepare("proxy", proxyLimits)
	require.NoError(t, err)
	t.Cleanup(func() { leaf.Close() })

	for _, dir := range []string{"units.slice", filepath.Join("units.slice", "edge")} {
		control, err := os.ReadFile(filepath.Join(root, dir, "cgroup.subtree_control"))
		require.NoError(t, err, dir)
		assert.Equal(t, "+memory +cpu", string(control), dir)
	}
	_, err = os.Stat(filepath.Join(root, "cgroup.subtree_control"))
	assert.True(t, os.IsNotExist(err), "the root's subtree_control belongs to the host")
	_, err = os.Stat(filepath.Join(root, "units.slice", "edge", "proxy", "cgroup.subtree_control"))
	assert.True(t, os.IsNotExist(err), "the leaf holds the process and delegates nothing")

	unlimited, err := manager.Prepare("plain", Limits{})
	require.NoError(t, err)
	t.Cleanup(func() { unlimited.Close() })
	control, err := os.ReadFile(filepath.Join(root, "units.slice", "cgroup.subtree_control"))
	require.NoError(t, err)
	assert.Equal(t, "+memory +cpu", string(control), "a unit without limits enables nothing")
}

func TestCgroupManager_ReportsAControllerItCannotDelegate(t *testing.T) {
	root := t.TempDir()
	// A directory where the interface file should be makes the write fail
	// the way a kernel refusal (EBUSY, EACCES) would.
	control := filepath.Join(root, "units", "cgroup.subtree_control")
	require.NoError(t, os.MkdirAll(control, 0o750))

	manager := &CgroupManager{Root: root, Parent: "units"}
	_, err := manager.Prepare("routing", Limits{MemoryMax: 1 << 20})
	var cgroupErr *CgroupError
	require.ErrorAs(t, err, &cgroupErr)
	assert.Equal(t, "write", cgroupErr.Op)
	assert.Equal(t, control, cgroupErr.Path)
	_, err = os.Stat(filepath.Join(root, "units", "routing", "memory.max"))
	assert.True(t, os.IsNotExist(err), "no limit is written below a parent that refused the controller")
}

// writeLeafFile replaces a fixture interface file in one rename, the way a
// kernel read sees it: never truncated, never half written.
func writeLeafFile(t *testing.T, leaf, name, content string) {
	t.Helper()
	staged := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(staged, []byte(content), 0o600))
	require.NoError(t, os.Rename(staged, filepath.Join(leaf, name)))
}

func TestCgroupManager_RemoveWaitsForTheKernelToEmptyTheLeaf(t *testing.T) {
	root := t.TempDir()
	leaf := filepath.Join(root, "units", "routing")
	require.NoError(t, os.MkdirAll(leaf, 0o750))
	writeLeafFile(t, leaf, "cgroup.events", "populated 1\nfrozen 0\n")

	done := make(chan error, 1)
	go func() { done <- awaitEmpty(context.Background(), leaf) }()
	select {
	case err := <-done:
		t.Fatalf("awaitEmpty returned %v while the leaf was still populated", err)
	default:
	}

	writeLeafFile(t, leaf, "cgroup.events", "populated 0\nfrozen 0\n")
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("awaitEmpty did not return after cgroup.events reported populated 0")
	}

	// An empty leaf needs no wait at all.
	require.NoError(t, awaitEmpty(context.Background(), leaf))
}

func TestCgroupManager_RemoveRefusesALeafThatStaysPopulated(t *testing.T) {
	root := t.TempDir()
	manager := &CgroupManager{Root: root, Parent: "units"}
	leaf := filepath.Join(root, "units", "routing")
	require.NoError(t, os.MkdirAll(leaf, 0o750))
	writeLeafFile(t, leaf, "cgroup.events", "populated 1\nfrozen 0\n")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := manager.Remove(ctx, "routing")
	var cgroupErr *CgroupError
	require.ErrorAs(t, err, &cgroupErr)
	assert.Equal(t, "await empty", cgroupErr.Op)
	assert.ErrorIs(t, err, context.Canceled)
	_, err = os.Stat(leaf)
	assert.NoError(t, err, "a populated leaf is never removed")
}

func TestCgroupManager_RemoveReportsAnUnreadableEventsFile(t *testing.T) {
	root := t.TempDir()
	manager := &CgroupManager{Root: root, Parent: "units"}
	leaf := filepath.Join(root, "units", "routing")
	require.NoError(t, os.MkdirAll(leaf, 0o750))

	writeLeafFile(t, leaf, "cgroup.events", "populated yes\n")
	var format *CgroupFormatError
	require.ErrorAs(t, manager.Remove(context.Background(), "routing"), &format)
	assert.Equal(t, "populated yes", format.Line)

	writeLeafFile(t, leaf, "cgroup.events", "frozen 0\n")
	require.ErrorAs(t, manager.Remove(context.Background(), "routing"), &format)
	assert.Contains(t, format.Error(), "populated missing")
}

