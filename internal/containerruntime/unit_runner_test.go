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

//go:build linux

package containerruntime

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unit"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// confinedSpec is a container with every constraint a unit needs.
func confinedSpec() *orchestration.ContainerSpec {
	return &orchestration.ContainerSpec{
		Name:           "svc",
		Image:          "alpine@" + testImageDigest,
		Command:        []string{"serve"},
		Network:        "none",
		CapDrop:        []string{"ALL"},
		PidsLimit:      64,
		MilliCPU:       500,
		MemoryBytes:    32 << 20,
		ReadOnlyRootfs: true,
		AutoRemove:     true,
	}
}

func newTestUnitRunner(t *testing.T, container *orchestration.ContainerSpec) (*UnitRunner, *testBackends) {
	t.Helper()
	jobs, doubles := newTestJobRuntime(t)
	return NewUnitRunner(jobs, func(_ context.Context, name string) (*orchestration.ContainerSpec, error) {
		assert.Equal(t, "svc", name)
		return container, nil
	}), doubles
}

func unitSpec() unit.Spec {
	return unit.Spec{Definition: unit.Definition{Name: "svc"}, CgroupFD: -1}
}

func TestUnitRunner_ExitIsReported(t *testing.T) {
	t.Run("AFailedExitCarriesItsCode", func(t *testing.T) {
		runner, doubles := newTestUnitRunner(t, confinedSpec())
		child, err := runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err)
		assert.Equal(t, doubles.engine.lastProcess().Pid(), child.PID())
		doubles.engine.lastProcess().exit(3)
		var exit *UnitExitError
		require.ErrorAs(t, child.Wait(), &exit)
		assert.Equal(t, 3, exit.Code)
	})

	t.Run("TheContainerIsGoneOnceWaitReturns", func(t *testing.T) {
		runner, doubles := newTestUnitRunner(t, confinedSpec())
		child, err := runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err)
		doubles.engine.lastProcess().exit(0)
		require.NoError(t, child.Wait())

		left, err := runner.jobs.runtime.ListContainers(t.Context(), true)
		require.NoError(t, err)
		assert.Empty(t, left, "its cgroup would keep the unit's leaf from being removed")
		require.ErrorIs(t, child.Signal(syscall.SIGKILL), os.ErrProcessDone)

		_, err = runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err, "the relaunch reuses the container's name")
	})

	t.Run("AFailedRemovalIsReportedWithTheExit", func(t *testing.T) {
		runner, doubles := newTestUnitRunner(t, confinedSpec())
		child, err := runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err)
		doubles.engine.destroyErr = errTestBackend
		doubles.engine.lastProcess().exit(3)
		err = child.Wait()
		require.ErrorIs(t, err, errTestBackend)
		var exit *UnitExitError
		require.ErrorAs(t, err, &exit)
		doubles.engine.destroyErr = nil
	})

	t.Run("SignalsReachTheMainProcess", func(t *testing.T) {
		runner, doubles := newTestUnitRunner(t, confinedSpec())
		child, err := runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err)
		require.NoError(t, child.Signal(syscall.SIGTERM))
		assert.Equal(t, []os.Signal{syscall.SIGTERM}, doubles.engine.lastProcess().receivedSignals())
		var exit *UnitExitError
		require.ErrorAs(t, child.Wait(), &exit)
		assert.Equal(t, 128+int(syscall.SIGTERM), exit.Code)
	})
}

// TestUnitRunner_AppliesTheServiceConstraints checks each constraint on the
// configuration the engine was given.
func TestUnitRunner_AppliesTheServiceConstraints(t *testing.T) {
	origRoot := cgroupRoot
	cgroupRoot = t.TempDir()
	t.Cleanup(func() { cgroupRoot = origRoot })
	leafPath := filepath.Join(cgroupRoot, "quicbaas", "svc")
	require.NoError(t, os.MkdirAll(leafPath, 0o750))
	leaf, err := os.Open(leafPath)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, leaf.Close()) })

	container := confinedSpec()
	container.Env = map[string]string{"A": "1", "WATCHDOG_PID": "7", "NOTIFY_SOCKET": "/elsewhere"}
	runner, doubles := newTestUnitRunner(t, container)
	spec := unitSpec()
	spec.CgroupFD = int(leaf.Fd())
	spec.NotifySocket = "/run/agent/svc.sock"
	spec.Definition.Watchdog = 2 * time.Second
	spec.Definition.User = &unit.Identity{UID: 1000, GID: 1001}
	child, err := runner.Launch(t.Context(), spec)
	require.NoError(t, err)

	oci := doubles.engine.startConfigs[0]
	t.Run("ImageByDigest", func(t *testing.T) {
		assert.Equal(t, []string{"alpine@" + testImageDigest}, doubles.images.pulls)
	})
	t.Run("NoCapabilities", func(t *testing.T) { assert.Empty(t, oci.Process.Capabilities.Bounding) })
	t.Run("NoNewPrivileges", func(t *testing.T) { assert.True(t, oci.Process.NoNewPrivileges) })
	t.Run("ReadOnlyRoot", func(t *testing.T) { assert.True(t, oci.Root.Readonly) })
	t.Run("Limits", func(t *testing.T) {
		assert.Equal(t, int64(64), oci.Linux.Resources.Pids.Limit)
		assert.Equal(t, int64(50_000), *oci.Linux.Resources.CPU.Quota)
		assert.Equal(t, int64(32<<20), *oci.Linux.Resources.Memory.Limit)
	})
	t.Run("OwnNetwork", func(t *testing.T) {
		assert.Contains(t, oci.Linux.Namespaces, ociNamespace{Type: "network"})
	})
	t.Run("CgroupInsideTheLeaf", func(t *testing.T) {
		assert.Equal(t, "/quicbaas/svc/container", oci.Linux.CgroupsPath)
	})
	t.Run("Identity", func(t *testing.T) {
		user := doubles.engine.lastStart().User
		assert.EqualValues(t, 1000, user.UID)
		assert.EqualValues(t, 1001, user.GID)
	})
	t.Run("NotifySocketAndWatchdog", func(t *testing.T) {
		assert.Contains(t, oci.Mounts, ociMount{
			Destination: unitNotifySocketPath, Type: "bind", Source: "/run/agent/svc.sock", Options: []string{"rbind"},
		})
		assert.Contains(t, oci.Process.Env, "NOTIFY_SOCKET="+unitNotifySocketPath)
		assert.Contains(t, oci.Process.Env, "WATCHDOG_USEC=2000000")
		assert.Contains(t, oci.Process.Env, "A=1")
		assert.NotContains(t, oci.Process.Env, "WATCHDOG_PID=7")
		assert.Equal(t, "/elsewhere", container.Env["NOTIFY_SOCKET"], "the unit's own spec is not changed")
	})
	doubles.engine.lastProcess().exit(0)
	require.NoError(t, child.Wait())
}

func TestUnitRunner_BrokerKeepsItsCapabilitiesAndHostNetwork(t *testing.T) {
	container := confinedSpec()
	container.PrivilegeClass = orchestration.PrivilegeClassBroker
	container.Network = "host"
	container.CapAdd = []string{"NET_ADMIN"}
	runner, doubles := newTestUnitRunner(t, container)
	_, err := runner.Launch(t.Context(), unitSpec())
	require.NoError(t, err)
	oci := doubles.engine.startConfigs[0]
	assert.Equal(t, []string{"CAP_NET_ADMIN"}, oci.Process.Capabilities.Bounding)
	assert.NotContains(t, oci.Linux.Namespaces, ociNamespace{Type: "network"})
}

func TestUnitRunner_UnenforceableConstraintRefused(t *testing.T) {
	type change func(c *orchestration.ContainerSpec, s *unit.Spec)
	for name, tc := range map[string]struct {
		change change
		want   error
	}{
		"ImageNotPinned":     {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.Image = "alpine:latest" }, ErrUnitUnconfined},
		"Privileged":         {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.Privileged = true }, ErrUnitUnconfined},
		"CapabilitiesKept":   {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.CapDrop = []string{"KILL"} }, ErrUnitUnconfined},
		"CapabilityAdded":    {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.CapAdd = []string{"NET_ADMIN"} }, ErrUnitUnconfined},
		"HostNetwork":        {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.Network = "host" }, ErrUnitUnconfined},
		"ProcessesUnbounded": {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.PidsLimit = 0 }, ErrUnitUnconfined},
		"CPUUnbounded":       {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.MilliCPU = 0 }, ErrUnitUnconfined},
		"BridgeNetwork":      {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.Network = "bridge" }, ErrNetworkUnsupported},
		"PublishedPort":      {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.Ports = []string{"0:80"} }, ErrNetworkUnsupported},
		"DefinitionCommand":  {func(_ *orchestration.ContainerSpec, s *unit.Spec) { s.Definition.Command = "/bin/x" }, ErrJobSpecUnsupported},
		"DefinitionSeccomp":  {func(_ *orchestration.ContainerSpec, s *unit.Spec) { s.Definition.Seccomp = &specs.LinuxSeccomp{} }, ErrJobSpecUnsupported},
		"AnotherUser": {func(c *orchestration.ContainerSpec, s *unit.Spec) {
			c.User = "5:5"
			s.Definition.User = &unit.Identity{UID: 6, GID: 6}
		}, ErrJobSpecUnsupported},
		"DescriptorIsNoLeaf":  {func(_ *orchestration.ContainerSpec, s *unit.Spec) { s.CgroupFD = devNull(t) }, nil},
		"DescriptorIsNotOpen": {func(_ *orchestration.ContainerSpec, s *unit.Spec) { s.CgroupFD = 1 << 20 }, os.ErrNotExist},
	} {
		t.Run(name, func(t *testing.T) {
			container, spec := confinedSpec(), unitSpec()
			tc.change(container, &spec)
			runner, doubles := newTestUnitRunner(t, container)
			_, err := runner.Launch(t.Context(), spec)
			var launchErr *unit.UnitLaunchError
			require.ErrorAs(t, err, &launchErr)
			assert.Equal(t, "svc", launchErr.Unit)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			}
			assert.Empty(t, doubles.engine.created, "nothing is created for a refused unit")
		})
	}

	t.Run("NoContainer", func(t *testing.T) {
		runner, _ := newTestUnitRunner(t, nil)
		_, err := runner.Launch(t.Context(), unitSpec())
		require.ErrorIs(t, err, ErrUnitUnconfined)
	})
	t.Run("ContainerLookupFails", func(t *testing.T) {
		jobs, _ := newTestJobRuntime(t)
		runner := NewUnitRunner(jobs, func(context.Context, string) (*orchestration.ContainerSpec, error) {
			return nil, errTestBackend
		})
		_, err := runner.Launch(t.Context(), unitSpec())
		require.ErrorIs(t, err, errTestBackend)
	})
	t.Run("EndedContext", func(t *testing.T) {
		runner, doubles := newTestUnitRunner(t, confinedSpec())
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := runner.Launch(ctx, unitSpec())
		require.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, doubles.engine.created)
	})
}

// devNull is an open descriptor that is not on a cgroup directory.
func devNull(t *testing.T) int {
	t.Helper()
	f, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, f.Close()) })
	return int(f.Fd())
}

// TestUnitRunner_UnderTheSupervisor runs a container unit under the
// supervisor that runs process units: it is relaunched after a crash and
// stopped by Stop.
func TestUnitRunner_UnderTheSupervisor(t *testing.T) {
	runner, doubles := newTestUnitRunner(t, confinedSpec())
	supervisor := unit.New(unit.Config{
		Units:          []unit.Definition{{Name: "svc", Class: "container", Readiness: unit.ReadyOnStart}},
		Launchers:      map[string]unit.Launcher{"container": runner},
		RestartBackoff: time.Millisecond, RestartBackoffMax: time.Millisecond,
		StopTimeout: 5 * time.Second,
		RuntimeDir:  t.TempDir(),
	})
	require.NoError(t, supervisor.Start(t.Context(), "svc"))

	first := doubles.engine.lastProcess()
	first.exit(1)
	require.Eventually(t, func() bool { return doubles.engine.lastProcess() != first }, 10*time.Second, 5*time.Millisecond)

	require.NoError(t, supervisor.Stop(t.Context(), "svc"))
	left, err := runner.jobs.runtime.ListContainers(t.Context(), true)
	require.NoError(t, err)
	assert.Empty(t, left)
}
