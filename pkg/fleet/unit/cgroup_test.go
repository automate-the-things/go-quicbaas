package unit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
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

// A restart reuses the leaf: a swap limit left on it from before must not
// reach the successor, whose limits come from its definition alone.
func TestCgroupManager_ARelaunchResetsALeftoverSwapLimit(t *testing.T) {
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
	assert.Equal(t, "max", string(swap))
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
		_, err = manager.Memory(name)
		require.ErrorAs(t, err, &invalid, name)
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

// disabledManagers are the two ways cgroup placement is switched off.
var disabledManagers = map[string]*CgroupManager{
	"nil manager": nil,
	"no parent":   {},
}

// A disabled manager cannot hold a unit to a limit, so it refuses a unit that
// has one, by name, and still accepts a unit that has none.
func TestCgroupManager_DisabledRefusesALimit(t *testing.T) {
	for name, manager := range disabledManagers {
		t.Run(name, func(t *testing.T) {
			for text, limits := range map[string]Limits{
				`memory.max 1048576`:                           {MemoryMax: 1 << 20},
				`cpu.max "50000 100000"`:                       {CPUMax: "50000 100000"},
				`memory.max 268435456, cpu.max "50000 100000"`: proxyLimits,
			} {
				leaf, err := manager.Prepare("proxy", limits)
				assert.Nil(t, leaf)
				var refused *UnenforceableLimitError
				require.ErrorAs(t, err, &refused, text)
				assert.Equal(t, "proxy", refused.Unit)
				assert.Equal(t, limits, refused.Limits)
				assert.Contains(t, err.Error(), `"proxy"`)
				assert.Contains(t, err.Error(), text)
			}

			leaf, err := manager.Prepare("proxy", Limits{})
			require.NoError(t, err)
			assert.Nil(t, leaf)
		})
	}
}

// countingLauncher starts units like ExecLauncher and counts the launches.
type countingLauncher struct {
	ExecLauncher
	launches atomic.Int32
}

func (l *countingLauncher) Launch(ctx context.Context, spec Spec) (Child, error) {
	l.launches.Add(1)
	return l.ExecLauncher.Launch(ctx, spec)
}

// A unit whose limit cannot be enforced is never launched and is left down
// with the reason; a unit without limits runs on the same node.
func TestSupervisor_UnenforceableLimitRefused(t *testing.T) {
	for name, manager := range disabledManagers {
		t.Run(name, func(t *testing.T) {
			limited := helperUnit("limited", "ready")
			limited.Limits = proxyLimits
			launcher := &countingLauncher{}
			s := newSupervisor(t, Config{
				Units:         []Definition{limited, helperUnit("plain", "ready")},
				Launcher:      launcher,
				Cgroups:       manager,
				RestartBudget: 1,
			})

			var refused *UnenforceableLimitError
			require.ErrorAs(t, s.Start(testCtx(t), "limited"), &refused)
			assert.Equal(t, "limited", refused.Unit)
			assert.Zero(t, launcher.launches.Load(), "a refused unit is never launched")
			state, err := s.Status("limited")
			assert.Equal(t, Exhausted, state)
			require.ErrorAs(t, err, &refused)

			require.NoError(t, s.Start(testCtx(t), "plain"))
			assert.Equal(t, int32(1), launcher.launches.Load())
		})
	}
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

func TestCgroupManager_MemoryReadsTheLeafAccounting(t *testing.T) {
	root := t.TempDir()
	manager := &CgroupManager{Root: root, Parent: "units"}
	leaf := filepath.Join(root, "units", "routing")
	require.NoError(t, os.MkdirAll(leaf, 0o750))
	writeLeafFile(t, leaf, "memory.current", "1048576\n")
	writeLeafFile(t, leaf, "memory.peak", "41943040\n")
	writeLeafFile(t, leaf, "memory.events", "low 0\nhigh 0\nmax 12\noom 3\noom_kill 1\noom_group_kill 0\n")

	usage, err := manager.Memory("routing")
	require.NoError(t, err)
	assert.Equal(t, MemoryUsage{Current: 1 << 20, Peak: 40 << 20, HasPeak: true, Max: 12, OOM: 3, OOMKill: 1}, usage)

	// A kernel before 5.19 has no memory.peak: the rest is still read.
	require.NoError(t, os.Remove(filepath.Join(leaf, "memory.peak")))
	usage, err = manager.Memory("routing")
	require.NoError(t, err)
	assert.Equal(t, MemoryUsage{Current: 1 << 20, Max: 12, OOM: 3, OOMKill: 1}, usage)

	var disabled *CgroupManager
	usage, err = disabled.Memory("routing")
	require.NoError(t, err)
	assert.Zero(t, usage, "a disabled manager accounts nothing")
}

func TestCgroupManager_MemoryReportsMissingAndMalformedFiles(t *testing.T) {
	root := t.TempDir()
	manager := &CgroupManager{Root: root, Parent: "units"}
	leaf := filepath.Join(root, "units", "routing")
	require.NoError(t, os.MkdirAll(leaf, 0o750))

	var cgroupErr *CgroupError
	_, err := manager.Memory("routing")
	require.ErrorAs(t, err, &cgroupErr)
	assert.Equal(t, "read", cgroupErr.Op)
	assert.Equal(t, filepath.Join(leaf, "memory.current"), cgroupErr.Path)

	writeLeafFile(t, leaf, "memory.current", "lots\n")
	var format *CgroupFormatError
	_, err = manager.Memory("routing")
	require.ErrorAs(t, err, &format)
	assert.Equal(t, "lots", format.Line)

	writeLeafFile(t, leaf, "memory.current", "4096\n")
	writeLeafFile(t, leaf, "memory.peak", "most\n")
	_, err = manager.Memory("routing")
	require.ErrorAs(t, err, &format)
	assert.Equal(t, filepath.Join(leaf, "memory.peak"), format.Path)

	writeLeafFile(t, leaf, "memory.peak", "8192\n")
	writeLeafFile(t, leaf, "memory.events", "max 0\noom 0\n")
	_, err = manager.Memory("routing")
	require.ErrorAs(t, err, &format)
	assert.Equal(t, filepath.Join(leaf, "memory.events"), format.Path)
	assert.Equal(t, "oom_kill missing", format.Line)

	writeLeafFile(t, leaf, "memory.events", "max 0 0\n")
	_, err = manager.Memory("routing")
	require.ErrorAs(t, err, &format)
	assert.Equal(t, "max 0 0", format.Line)
}
