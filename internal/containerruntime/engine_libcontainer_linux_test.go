// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-trusted-platform.
//
// go-trusted-platform is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

//go:build linux && cgo

package containerruntime

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/opencontainers/runc/libcontainer/configs"
	"github.com/opencontainers/runc/libcontainer/specconv"
	specs "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestLibcontainerEngine_UnknownContainer(t *testing.T) {
	engine := newLibcontainerEngine(t.TempDir())

	_, err := engine.Start("ghost", processSpec{Args: []string{"/bin/true"}})
	require.ErrorIs(t, err, ErrContainerNotFound)
	_, err = engine.Exec("ghost", processSpec{Args: []string{"/bin/true"}})
	require.ErrorIs(t, err, ErrContainerNotFound)
	require.ErrorIs(t, engine.Destroy("ghost"), ErrContainerNotFound)
}

func TestLibcontainerEngine_CreateRefusesSeccompWithoutSupport(t *testing.T) {
	saved := seccompSupported
	seccompSupported = false
	t.Cleanup(func() { seccompSupported = saved })

	engine := newLibcontainerEngine(t.TempDir())
	err := engine.Create("seccomp", &ociConfig{
		OCIVersion: "1.0.2",
		Process:    &ociProcess{Args: []string{"/bin/true"}},
		Root:       &ociRoot{Path: t.TempDir()},
		Linux:      &ociLinux{Seccomp: defaultSeccompProfile(nil, runtime.GOARCH)},
	})
	require.ErrorIs(t, err, ErrSeccompUnsupported)

	_, err = engine.Start("seccomp", processSpec{Args: []string{"/bin/true"}})
	require.ErrorIs(t, err, ErrContainerNotFound, "a refused container is never registered")
}

func TestToRuntimeSpec_SeccompConverts(t *testing.T) {
	spec, err := toRuntimeSpec(&ociConfig{
		OCIVersion: "1.0.2",
		Linux:      &ociLinux{Seccomp: defaultSeccompProfile([]string{"CAP_CHOWN"}, runtime.GOARCH)},
	})
	require.NoError(t, err)
	require.NotNil(t, spec.Linux)
	require.NotNil(t, spec.Linux.Seccomp)
	assert.Equal(t, specs.ActErrno, spec.Linux.Seccomp.DefaultAction)
	require.NotNil(t, spec.Linux.Seccomp.DefaultErrnoRet)
	assert.Equal(t, uint(1), *spec.Linux.Seccomp.DefaultErrnoRet)

	cfg, err := specconv.SetupSeccomp(spec.Linux.Seccomp)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.NotEmpty(t, cfg.Syscalls)
}

func TestToRuntimeSpec_AppArmorConverts(t *testing.T) {
	spec, err := toRuntimeSpec(&ociConfig{
		OCIVersion: "1.0.2",
		Process:    &ociProcess{Args: []string{"/bin/true"}, ApparmorProfile: "quicbaas-sandbox"},
	})
	require.NoError(t, err)
	require.NotNil(t, spec.Process)
	assert.Equal(t, "quicbaas-sandbox", spec.Process.ApparmorProfile)
}

func TestLibcontainerConfig_CarriesTheAppArmorProfile(t *testing.T) {
	tests := []struct {
		name    string
		profile string
	}{
		{name: "profile", profile: "quicbaas-sandbox"},
		{name: "unconfined", profile: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config, err := libcontainerConfig("apparmor", &ociConfig{
				OCIVersion: "1.0.2",
				Process:    &ociProcess{Args: []string{"/bin/true"}, ApparmorProfile: tt.profile},
				Root:       &ociRoot{Path: t.TempDir()},
			})
			require.NoError(t, err)
			assert.Equal(t, tt.profile, config.AppArmorProfile)
		})
	}
}

func TestLibcontainerConfig_CarriesTheCgroupPath(t *testing.T) {
	config, err := libcontainerConfig("cgroup", newTestRuntime(t).generateOCIConfig(&ContainerConfig{
		Image:        "registry.example/unit",
		Command:      []string{"/bin/true"},
		CgroupParent: "/quicbaas/units/registry",
	}, t.TempDir()))
	require.NoError(t, err)
	require.NotNil(t, config.Cgroups)
	assert.Equal(t, "/quicbaas/units/registry/container", config.Cgroups.Path)
}

// TestLibcontainerConfig_CarriesTheDevices checks that a device reaches the
// engine as a node and one rule, added to the engine's own defaults only.
func TestLibcontainerConfig_CarriesTheDevices(t *testing.T) {
	configured := func(devices ...Device) *configs.Config {
		config, err := libcontainerConfig("devices", newTestRuntime(t).generateOCIConfig(&ContainerConfig{
			Image:   "registry.example/unit",
			Command: []string{"/bin/true"},
			Devices: devices,
		}, t.TempDir()))
		require.NoError(t, err)
		return config
	}
	without := configured()
	with := configured(Device{Path: "/dev/disk", Type: "b", Major: 43, Minor: 7, Access: "rw"})

	rules := with.Cgroups.Resources.Devices
	require.Len(t, rules, len(without.Cgroups.Resources.Devices)+1)
	assert.Equal(t, "b 43:7 rw", rules[0].CgroupString())
	assert.True(t, rules[0].Allow)
	assert.Equal(t, without.Cgroups.Resources.Devices, rules[1:])

	require.Len(t, with.Devices, len(without.Devices)+1)
	node := with.Devices[len(with.Devices)-1]
	assert.Equal(t, "/dev/disk", node.Path)
	assert.Equal(t, "b 43:7", string(node.Type)+" "+strconv.FormatInt(node.Major, 10)+":"+strconv.FormatInt(node.Minor, 10))
}

// TestOccupiedCgroupError checks that a create refused because processes run
// in the container's cgroup is told apart from any other failed create.
func TestOccupiedCgroupError(t *testing.T) {
	origRoot := cgroupRoot
	cgroupRoot = t.TempDir()
	t.Cleanup(func() { cgroupRoot = origRoot })
	for name, events := range map[string]string{
		"occupied":   "populated 1\nfrozen 0\n",
		"empty":      "populated 0\nfrozen 0\n",
		"unreadable": "",
	} {
		dir := filepath.Join(cgroupRoot, name)
		require.NoError(t, os.Mkdir(dir, 0o750))
		if name == "unreadable" {
			require.NoError(t, os.Mkdir(filepath.Join(dir, "cgroup.events"), 0o750))
			continue
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, "cgroup.events"), []byte(events), 0o600))
	}
	for path, exists := range map[string]bool{
		"/occupied": true, "/empty": false, "/unreadable": false, "/missing": false, "": false,
	} {
		err := occupiedCgroupError(&ociConfig{Linux: &ociLinux{CgroupsPath: path}}, errTestBackend)
		require.ErrorIs(t, err, errTestBackend, path)
		assert.Equal(t, exists, errors.Is(err, ErrContainerAlreadyExists), path)
	}
}

// TestLibcontainerEngine_Running checks what is known of a leftover without a
// live init: one without engine state never started, one whose state cannot be
// read is not known to be dead.
func TestLibcontainerEngine_Running(t *testing.T) {
	root := t.TempDir()
	engine := newLibcontainerEngine(root)
	running, err := engine.Running("ghost")
	require.NoError(t, err)
	assert.False(t, running)

	require.NoError(t, os.MkdirAll(filepath.Join(root, "corrupt"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "corrupt", "state.json"), []byte("{"), 0o600))
	_, err = engine.Running("corrupt")
	require.Error(t, err)
}

func TestLibcontainerEngine_CreateRejectsAConfigWithoutRoot(t *testing.T) {
	engine := newLibcontainerEngine(t.TempDir())

	err := engine.Create("no-root", &ociConfig{OCIVersion: "1.0.2", Process: &ociProcess{Args: []string{"/bin/true"}}})
	require.Error(t, err)
	_, err = engine.Start("no-root", processSpec{Args: []string{"/bin/true"}})
	require.ErrorIs(t, err, ErrContainerNotFound)
}

func TestLibcontainerProcess_NotStarted(t *testing.T) {
	console, err := os.CreateTemp(t.TempDir(), "console")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, console.Close()) })
	process := &libcontainerProcess{
		process: toLibcontainerProcess(processSpec{Args: []string{"/bin/true"}}, true),
		console: console,
	}

	assert.Zero(t, process.Pid())
	_, err = process.Wait()
	require.Error(t, err)
	require.Error(t, process.Signal(unix.SIGTERM))
	require.Error(t, killProcess(process.process))
	assert.Same(t, console, process.Console())
}

func TestToRuntimeSpec(t *testing.T) {
	oci := &ociConfig{
		OCIVersion: "1.0.2",
		Hostname:   "box",
		Root:       &ociRoot{Path: "/rootfs", Readonly: true},
		Process: &ociProcess{
			Args: []string{"/app"},
			Env:  []string{"A=b"},
			Cwd:  "/srv",
			User: ociUser{UID: 1000, GID: 2000, AdditionalGids: []uint32{44}},
		},
	}

	spec, err := toRuntimeSpec(oci)
	require.NoError(t, err)
	assert.Equal(t, "box", spec.Hostname)
	assert.Equal(t, "/rootfs", spec.Root.Path)
	assert.True(t, spec.Root.Readonly)
	assert.Equal(t, []string{"/app"}, spec.Process.Args)
	assert.Equal(t, []string{"A=b"}, spec.Process.Env)
	assert.Equal(t, "/srv", spec.Process.Cwd)
	assert.Equal(t, uint32(1000), spec.Process.User.UID)
	assert.Equal(t, uint32(2000), spec.Process.User.GID)
	assert.Equal(t, []uint32{44}, spec.Process.User.AdditionalGids)
}

func TestToRuntimeSpec_Empty(t *testing.T) {
	spec, err := toRuntimeSpec(&ociConfig{})
	require.NoError(t, err)
	assert.Nil(t, spec.Process)
	assert.Nil(t, spec.Root)
}

func TestToLibcontainerProcess(t *testing.T) {
	var stdout, stderr bytes.Buffer
	spec := processSpec{
		Args:   []string{"/app"},
		Env:    []string{"A=b"},
		Cwd:    "/srv",
		User:   ociUser{UID: 1000, GID: 2000, AdditionalGids: []uint32{44, 29}},
		Stdout: &stdout,
		Stderr: &stderr,
	}

	process := toLibcontainerProcess(spec, true)
	assert.Equal(t, []string{"/app"}, process.Args)
	assert.Equal(t, []string{"A=b"}, process.Env)
	assert.Equal(t, "/srv", process.Cwd)
	assert.Equal(t, 1000, process.UID)
	assert.Equal(t, 2000, process.GID)
	assert.Equal(t, []int{44, 29}, process.AdditionalGroups)
	assert.True(t, process.Init)
	assert.Same(t, &stdout, process.Stdout)
	assert.Same(t, &stderr, process.Stderr)
}

func TestToLibcontainerProcess_TTYLeavesTheStreamsToTheConsole(t *testing.T) {
	var stdout bytes.Buffer
	process := toLibcontainerProcess(processSpec{Args: []string{"/bin/sh"}, TTY: true, Stdout: &stdout}, false)

	assert.Nil(t, process.Stdout)
	assert.Nil(t, process.Stderr)
	assert.False(t, process.Init)
	assert.Empty(t, process.AdditionalGroups)
}

func TestLibcontainerRlimits(t *testing.T) {
	rlimits, err := libcontainerRlimits([]specs.POSIXRlimit{
		{Type: "RLIMIT_NOFILE", Soft: 1024, Hard: 2048},
		{Type: "RLIMIT_MEMLOCK", Soft: 4294967296, Hard: 4294967296},
	})
	require.NoError(t, err)
	assert.Equal(t, []configs.Rlimit{
		{Type: unix.RLIMIT_NOFILE, Soft: 1024, Hard: 2048},
		{Type: unix.RLIMIT_MEMLOCK, Soft: 4294967296, Hard: 4294967296},
	}, rlimits)

	_, err = libcontainerRlimits([]specs.POSIXRlimit{{Type: "RLIMIT_BOGUS", Soft: 1, Hard: 1}})
	require.ErrorContains(t, err, "RLIMIT_BOGUS")

	rlimits, err = libcontainerRlimits(nil)
	require.NoError(t, err)
	assert.Empty(t, rlimits)

	// Every ulimit the runtime accepts has a kernel resource.
	for _, name := range ulimitResources {
		_, err := libcontainerRlimits([]specs.POSIXRlimit{{Type: "RLIMIT_" + strings.ToUpper(name)}})
		require.NoError(t, err, name)
	}
}

func TestReceiveConsole(t *testing.T) {
	local, remote := socketPair(t)
	console, err := os.CreateTemp(t.TempDir(), "console")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, console.Close()) })

	rights := unix.UnixRights(int(console.Fd()))
	require.NoError(t, unix.Sendmsg(int(remote.Fd()), []byte("/dev/pts/7"), rights, nil, 0))

	received, err := receiveConsole(local)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, received.Close()) })
	assert.Equal(t, "/dev/pts/7", received.Name())
}

func TestReceiveConsole_WithoutAFileDescriptor(t *testing.T) {
	local, remote := socketPair(t)
	require.NoError(t, unix.Sendmsg(int(remote.Fd()), []byte("/dev/pts/7"), nil, nil, 0))

	_, err := receiveConsole(local)
	require.ErrorIs(t, err, ErrConsoleNotReceived)
}

func TestReceiveConsole_WithTwoFileDescriptors(t *testing.T) {
	local, remote := socketPair(t)
	first, err := os.CreateTemp(t.TempDir(), "first")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, first.Close()) })

	rights := unix.UnixRights(int(first.Fd()), int(first.Fd()))
	require.NoError(t, unix.Sendmsg(int(remote.Fd()), []byte("/dev/pts/7"), rights, nil, 0))

	_, err = receiveConsole(local)
	require.ErrorIs(t, err, ErrConsoleNotReceived)
}

func TestReceiveConsole_ClosedSocket(t *testing.T) {
	local, _ := socketPair(t)
	require.NoError(t, local.Close())

	_, err := receiveConsole(local)
	require.Error(t, err)
}

// socketPair returns a connected pair of Unix sockets, closed at cleanup.
func socketPair(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	require.NoError(t, err)
	local := os.NewFile(uintptr(fds[0]), "local")
	remote := os.NewFile(uintptr(fds[1]), "remote")
	t.Cleanup(func() {
		closeQuietly(t, local)
		closeQuietly(t, remote)
	})
	return local, remote
}

// closeQuietly closes f, accepting that the test may have closed it already.
func closeQuietly(t *testing.T, f *os.File) {
	t.Helper()
	if err := f.Close(); err != nil {
		require.ErrorIs(t, err, os.ErrClosed)
	}
}

func TestCloseIfSet(t *testing.T) {
	require.NoError(t, closeIfSet(nil))

	f, err := os.Create(filepath.Join(t.TempDir(), "file"))
	require.NoError(t, err)
	require.NoError(t, closeIfSet(f))
	require.ErrorIs(t, closeIfSet(f), os.ErrClosed)
}

// exitStatusError is an error that carries a process exit code.
type exitStatusError struct{ code int }

func (e *exitStatusError) Error() string { return "exit status" }
func (e *exitStatusError) ExitCode() int { return e.code }

func TestIsExitStatus(t *testing.T) {
	assert.True(t, isExitStatus(&exitStatusError{code: 5}))
	assert.True(t, isExitStatus(errors.Join(errTestBackend, &exitStatusError{code: 1})))
	assert.False(t, isExitStatus(errTestBackend))
	assert.False(t, isExitStatus(nil))
}

func TestIsContainerInit(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		initPipe string
		want     bool
	}{
		{"libcontainer re-exec", []string{"quicbaas", "init"}, "3", true},
		{"init command without a pipe", []string{"quicbaas", "init"}, "", false},
		{"other command", []string{"quicbaas", "serve"}, "3", false},
		{"no command", []string{"quicbaas"}, "3", false},
		{"no args", nil, "3", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isContainerInit(tt.args, tt.initPipe))
		})
	}
}

func TestRunContainerInit_NotAnInitProcess(t *testing.T) {
	t.Setenv(containerInitPipeEnv, "")
	assert.False(t, RunContainerInit())
}
