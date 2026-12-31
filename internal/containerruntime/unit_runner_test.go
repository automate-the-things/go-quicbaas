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
	"slices"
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

// fakeUnitVolumes mounts each claimed volume from /staging and records what it
// was asked for.
type fakeUnitVolumes struct {
	launchErr  error
	releaseErr error
	// onRelease, when set, runs at each release.
	onRelease func()

	// startID and startErr are what the last start returned.
	startID  string
	startErr error
	released [][]string
}

func (v *fakeUnitVolumes) Launch(ctx context.Context, spec *orchestration.ContainerSpec,
	start func(context.Context, *orchestration.ContainerSpec) (string, error),
) (string, error) {
	if v.launchErr != nil {
		return "", v.launchErr
	}
	resolved := *spec
	resolved.Volumes = nil
	resolved.Mounts = slices.Clone(spec.Mounts)
	for _, claim := range spec.Volumes {
		if claim.FSType == "" {
			resolved.Devices = append(resolved.Devices, orchestration.ContainerDevice{
				HostPath: os.DevNull, ContainerPath: claim.Target, Permissions: "rw",
			})
			continue
		}
		resolved.Mounts = append(resolved.Mounts, orchestration.ContainerMount{
			Source: "/staging/" + claim.Name, Target: claim.Target, Type: orchestration.MountTypeBind,
		})
	}
	v.startID, v.startErr = start(ctx, &resolved)
	return v.startID, v.startErr
}

func (v *fakeUnitVolumes) ReleaseContainer(_ context.Context, keys ...string) error {
	if v.onRelease != nil {
		v.onRelease()
	}
	v.released = append(v.released, keys)
	return v.releaseErr
}

// newTestVolumeRunner is a runner whose unit claims one volume at /data.
func newTestVolumeRunner(t *testing.T, volumes *fakeUnitVolumes) (*UnitRunner, *testBackends) {
	t.Helper()
	container := confinedSpec()
	container.Volumes = []orchestration.VolumeClaim{{Name: "data", SizeBytes: 1 << 30, FSType: "ext4", Target: "/data"}}
	runner, doubles := newTestUnitRunner(t, container)
	WithUnitVolumes(volumes)(runner)
	return runner, doubles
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
	container.Volumes = []orchestration.VolumeClaim{{Name: "data", SizeBytes: 1 << 30, FSType: "ext4", Target: "/data"}}
	runner, doubles := newTestUnitRunner(t, container)
	WithUnitVolumes(&fakeUnitVolumes{})(runner)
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
	t.Run("Volume", func(t *testing.T) {
		assert.Contains(t, oci.Mounts, ociMount{
			Destination: "/data", Type: "bind", Source: "/staging/data", Options: []string{"rbind"},
		})
	})
	t.Run("NoDevices", func(t *testing.T) {
		assert.Empty(t, oci.Linux.Devices)
		assert.Empty(t, oci.Linux.Resources.Devices)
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
		"WritableRoot":       {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.ReadOnlyRootfs = false }, ErrUnitUnconfined},
		"WritableRootOfABroker": {func(c *orchestration.ContainerSpec, _ *unit.Spec) {
			c.PrivilegeClass = orchestration.PrivilegeClassBroker
			c.ReadOnlyRootfs = false
		}, ErrUnitUnconfined},
		"DeviceOutsideTheBrokerClass": {func(c *orchestration.ContainerSpec, _ *unit.Spec) {
			c.Devices = []orchestration.ContainerDevice{{HostPath: os.DevNull}}
		}, orchestration.ErrDevicePassthroughDenied},
		"BridgeNetwork":     {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.Network = "bridge" }, ErrNetworkUnsupported},
		"PublishedPort":     {func(c *orchestration.ContainerSpec, _ *unit.Spec) { c.Ports = []string{"0:80"} }, ErrNetworkUnsupported},
		"DefinitionCommand": {func(_ *orchestration.ContainerSpec, s *unit.Spec) { s.Definition.Command = "/bin/x" }, ErrJobSpecUnsupported},
		"DefinitionSeccomp": {func(_ *orchestration.ContainerSpec, s *unit.Spec) { s.Definition.Seccomp = &specs.LinuxSeccomp{} }, ErrJobSpecUnsupported},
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

// TestUnitRunner_BrokerDevices checks that a broker gets exactly the devices
// it names, and that what is no device is refused.
func TestUnitRunner_BrokerDevices(t *testing.T) {
	broker := func(devices ...orchestration.ContainerDevice) *orchestration.ContainerSpec {
		container := confinedSpec()
		container.PrivilegeClass = orchestration.PrivilegeClassBroker
		container.Devices = devices
		return container
	}

	t.Run("NodeAndRuleOfEachDevice", func(t *testing.T) {
		runner, doubles := newTestUnitRunner(t, broker(
			orchestration.ContainerDevice{HostPath: "/dev/zero", ContainerPath: "/dev/disk", Permissions: "r"},
			orchestration.ContainerDevice{HostPath: "/dev/full"},
		))
		_, err := runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err)
		linux := doubles.engine.startConfigs[0].Linux
		assert.Equal(t, []ociLinuxDevice{
			{Path: "/dev/disk", Type: "c", Major: 1, Minor: 5},
			{Path: "/dev/full", Type: "c", Major: 1, Minor: 7},
		}, linux.Devices)
		assert.Equal(t, []ociDeviceRule{
			{Allow: true, Type: "c", Major: 1, Minor: 5, Access: "r"},
			{Allow: true, Type: "c", Major: 1, Minor: 7, Access: "rwm"},
		}, linux.Resources.Devices)
	})

	t.Run("NoneAskedForNoneGiven", func(t *testing.T) {
		runner, doubles := newTestUnitRunner(t, broker())
		_, err := runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err)
		linux := doubles.engine.startConfigs[0].Linux
		assert.Empty(t, linux.Devices)
		assert.Empty(t, linux.Resources.Devices)
	})

	t.Run("RawVolume", func(t *testing.T) {
		container := broker()
		container.Volumes = []orchestration.VolumeClaim{{Name: "raw", SizeBytes: 1 << 30, Target: "/dev/raw"}}
		runner, doubles := newTestUnitRunner(t, container)
		WithUnitVolumes(&fakeUnitVolumes{})(runner)
		_, err := runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err)
		assert.Equal(t, []ociDeviceRule{{Allow: true, Type: "c", Major: 1, Minor: 3, Access: "rw"}},
			doubles.engine.startConfigs[0].Linux.Resources.Devices)
	})

	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(os.DevNull, link))
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	for name, devices := range map[string][]orchestration.ContainerDevice{
		"RegularFile":  {{HostPath: file}},
		"Directory":    {{HostPath: dir}},
		"SymbolicLink": {{HostPath: link}},
		"Missing":      {{HostPath: filepath.Join(dir, "missing")}},
		"RelativePath": {{HostPath: "dev/null"}},
		"BadAccess":    {{HostPath: os.DevNull, Permissions: "x"}},
		"SamePath":     {{HostPath: os.DevNull}, {HostPath: "/dev/zero", ContainerPath: os.DevNull}},
	} {
		t.Run(name+"Refused", func(t *testing.T) {
			runner, doubles := newTestUnitRunner(t, broker(devices...))
			_, err := runner.Launch(t.Context(), unitSpec())
			var invalid *orchestration.InputValidationError
			require.ErrorAs(t, err, &invalid)
			assert.Empty(t, doubles.engine.created)
		})
	}
}

// TestUnitRunner_ARefusedUnitGetsNoVolume checks that a constraint the node
// cannot enforce is refused before the unit's volume is provisioned.
func TestUnitRunner_ARefusedUnitGetsNoVolume(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(c *orchestration.ContainerSpec)
		want   error
	}{
		"Network": {func(c *orchestration.ContainerSpec) { c.Network = "bridge" }, ErrNetworkUnsupported},
		"Port":    {func(c *orchestration.ContainerSpec) { c.Ports = []string{"0:80"} }, ErrNetworkUnsupported},
		"Device": {func(c *orchestration.ContainerSpec) {
			c.Devices = []orchestration.ContainerDevice{{HostPath: os.DevNull}}
		}, orchestration.ErrDevicePassthroughDenied},
	} {
		t.Run(name, func(t *testing.T) {
			container := confinedSpec()
			container.Volumes = []orchestration.VolumeClaim{{Name: "data", SizeBytes: 1 << 30, FSType: "ext4", Target: "/data"}}
			tc.change(container)
			runner, _ := newTestUnitRunner(t, container)
			WithUnitVolumes(&fakeUnitVolumes{launchErr: errTestBackend})(runner)
			_, err := runner.Launch(t.Context(), unitSpec())
			require.ErrorIs(t, err, tc.want)
			require.NotErrorIs(t, err, errTestBackend, "the volume was asked for")
		})
	}
}

// TestUnitRunner_LeftoverInTheWay launches a unit whose container an earlier
// process of the agent left behind.
func TestUnitRunner_LeftoverInTheWay(t *testing.T) {
	// setup leaves the container named left behind and returns its ID and the
	// restarted agent's runner, whose creates fail until that ID is reclaimed.
	setup := func(t *testing.T, left string) (string, *UnitRunner, *fakeEngine) {
		t.Helper()
		jobs, doubles := newTestJobRuntime(t)
		spec := confinedSpec()
		spec.Name = left
		id, err := jobs.Run(t.Context(), spec)
		require.NoError(t, err)
		restarted, engine := restartedJobRuntime(t, jobs, doubles)
		engine.createBlocked = func() error {
			if slices.Contains(engine.reclaimed, id) {
				return nil
			}
			return ErrContainerAlreadyExists
		}
		return id, NewUnitRunner(restarted, func(context.Context, string) (*orchestration.ContainerSpec, error) {
			return confinedSpec(), nil
		}), engine
	}

	t.Run("ADeadOneIsReclaimed", func(t *testing.T) {
		id, runner, engine := setup(t, "svc")
		child, err := runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err)
		assert.Equal(t, []string{id}, engine.reclaimed)
		engine.lastProcess().exit(0)
		require.NoError(t, child.Wait())
	})

	for name, tc := range map[string]struct {
		left string
		arm  func(e *fakeEngine, id string)
		want error
	}{
		"ALiveOneIsNeverKilled": {"svc", func(e *fakeEngine, id string) { e.running = []string{id} }, ErrContainerAlreadyExists},
		"OneOfUnknownStateIsKept": {
			"svc", func(e *fakeEngine, _ string) { e.runningErr = errTestBackend }, errTestBackend,
		},
		"AnotherUnitsIsKept": {"other", func(*fakeEngine, string) {}, ErrContainerAlreadyExists},
	} {
		t.Run(name, func(t *testing.T) {
			id, runner, engine := setup(t, tc.left)
			tc.arm(engine, id)
			_, err := runner.Launch(t.Context(), unitSpec())
			require.ErrorIs(t, err, tc.want)
			assert.Empty(t, engine.reclaimed)
			assert.Empty(t, engine.starts)
		})
	}

	t.Run("AFailedReclaimIsReported", func(t *testing.T) {
		_, runner, engine := setup(t, "svc")
		engine.reclaimErr = errTestBackend
		_, err := runner.Launch(t.Context(), unitSpec())
		require.ErrorIs(t, err, errTestBackend)
		assert.Empty(t, engine.starts)
	})

	t.Run("TriedOnceMoreOnly", func(t *testing.T) {
		_, runner, engine := setup(t, "svc")
		creates := 0
		engine.createBlocked = func() error {
			creates++
			return ErrContainerAlreadyExists
		}
		_, err := runner.Launch(t.Context(), unitSpec())
		require.ErrorIs(t, err, ErrContainerAlreadyExists)
		assert.Equal(t, 2, creates)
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

func TestUnitRunner_Volumes(t *testing.T) {
	t.Run("RefusedWithoutASeam", func(t *testing.T) {
		runner, doubles := newTestVolumeRunner(t, nil)
		runner.volumes = nil
		_, err := runner.Launch(t.Context(), unitSpec())
		require.ErrorIs(t, err, orchestration.ErrVolumeUnsupported)
		assert.Empty(t, doubles.images.pulls, "refused before the image is pulled")
		assert.Empty(t, doubles.engine.created)
	})

	t.Run("MountedAndReleasedAfterTheRemoval", func(t *testing.T) {
		volumes := &fakeUnitVolumes{}
		runner, doubles := newTestVolumeRunner(t, volumes)
		child, err := runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err)
		assert.Contains(t, doubles.engine.startConfigs[0].Mounts, ociMount{
			Destination: "/data", Type: "bind", Source: "/staging/data", Options: []string{"rbind"},
		})
		assert.Empty(t, volumes.released, "the container still runs")

		volumes.onRelease = func() {
			assert.Equal(t, []string{volumes.startID}, doubles.engine.destroyed, "the container is removed first")
		}
		doubles.engine.lastProcess().exit(0)
		require.NoError(t, child.Wait())
		assert.Equal(t, [][]string{{volumes.startID, "svc"}}, volumes.released)
	})

	t.Run("AFailedReleaseIsReportedWithTheExit", func(t *testing.T) {
		runner, doubles := newTestVolumeRunner(t, &fakeUnitVolumes{releaseErr: errTestBackend})
		child, err := runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err)
		doubles.engine.lastProcess().exit(3)
		err = child.Wait()
		require.ErrorIs(t, err, errTestBackend)
		var exit *UnitExitError
		require.ErrorAs(t, err, &exit)
	})

	t.Run("KeptWhenTheRemovalFails", func(t *testing.T) {
		volumes := &fakeUnitVolumes{}
		runner, doubles := newTestVolumeRunner(t, volumes)
		child, err := runner.Launch(t.Context(), unitSpec())
		require.NoError(t, err)
		doubles.engine.destroyErr = errTestBackend
		doubles.engine.lastProcess().exit(0)
		require.ErrorIs(t, child.Wait(), errTestBackend)
		assert.Empty(t, volumes.released, "the container may still use them")
		doubles.engine.destroyErr = nil
	})

	t.Run("AFailedLaunchLeavesNoContainerForTheRelease", func(t *testing.T) {
		volumes := &fakeUnitVolumes{}
		runner, doubles := newTestVolumeRunner(t, volumes)
		doubles.engine.startErr = errTestBackend
		_, err := runner.Launch(t.Context(), unitSpec())
		require.ErrorIs(t, err, errTestBackend)
		require.ErrorIs(t, volumes.startErr, errTestBackend, "the seam releases on this error")
		assert.Empty(t, volumes.startID)
		assert.Empty(t, doubles.engine.created)
	})

	t.Run("AFailedLaunchNamesTheContainerItCouldNotRemove", func(t *testing.T) {
		volumes := &fakeUnitVolumes{}
		runner, doubles := newTestVolumeRunner(t, volumes)
		doubles.engine.startErr = errTestBackend
		doubles.engine.destroyErr = errTestBackend
		_, err := runner.Launch(t.Context(), unitSpec())
		require.ErrorIs(t, err, errTestBackend)
		assert.Contains(t, doubles.engine.created, volumes.startID)
		doubles.engine.destroyErr = nil
	})

	t.Run("AFailedAttachStartsNothing", func(t *testing.T) {
		runner, doubles := newTestVolumeRunner(t, &fakeUnitVolumes{launchErr: errTestBackend})
		_, err := runner.Launch(t.Context(), unitSpec())
		require.ErrorIs(t, err, errTestBackend)
		assert.Empty(t, doubles.engine.created)
	})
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
