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

//go:build integration && linux && cgo && containers_image_openpgp && exclude_graphdriver_btrfs

package containerruntime_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/internal/containerruntime"
)

// appArmorTestProfile is the profile these tests load. It allows what a
// shell needs and denies creating /forbidden, so that enforcement shows.
const appArmorTestProfile = "quicbaas-integration-confined"

const appArmorTestPolicy = `profile quicbaas-integration-confined flags=(attach_disconnected,mediate_deleted) {
  file,
  capability,
  network,
  signal,
  unix,
  ptrace,
  deny /forbidden w,
}
`

// appArmorProbe prints the process's AppArmor confinement and tries to
// create /forbidden, which the test profile denies.
const appArmorProbe = "/bin/busybox cat /proc/self/attr/apparmor/current; " +
	"/bin/busybox touch /forbidden; echo touch-rc=$?"

// requireAppArmor skips the test on a host without AppArmor and mounts
// securityfs, which a privileged test container lacks, so that the runtime
// sees AppArmor enabled. It is left mounted: runc caches its answer for the
// life of the process.
func requireAppArmor(t *testing.T) {
	t.Helper()
	enabled, err := os.ReadFile("/sys/module/apparmor/parameters/enabled")
	if err != nil || !strings.HasPrefix(string(enabled), "Y") {
		t.Skip("the host does not have AppArmor enabled")
	}
	if _, err := os.Stat("/sys/kernel/security/apparmor"); err != nil {
		require.NoError(t, syscall.Mount("securityfs", "/sys/kernel/security", "securityfs", 0, ""))
	}
}

// loadAppArmorTestProfile loads appArmorTestPolicy into the kernel and
// removes it when the test ends.
func loadAppArmorTestProfile(t *testing.T) {
	t.Helper()
	requireAppArmor(t)
	parser, err := exec.LookPath("apparmor_parser")
	require.NoError(t, err, "apparmor_parser loads the test profile")

	path := filepath.Join(t.TempDir(), appArmorTestProfile)
	require.NoError(t, os.WriteFile(path, []byte(appArmorTestPolicy), 0o600))
	out, err := exec.Command(parser, "--replace", path).CombinedOutput()
	require.NoError(t, err, "%s", out)
	t.Cleanup(func() {
		out, err := exec.Command(parser, "--remove", path).CombinedOutput()
		assert.NoError(t, err, "%s", out)
	})
}

func withAppArmorProfile(profile string) func(*containerruntime.RuntimeConfig) {
	return func(config *containerruntime.RuntimeConfig) {
		config.AppArmorProfile = profile
	}
}

// assertConfined checks a probe's output: the process ran under the test
// profile in enforce mode and the profile denied creating /forbidden.
// AppArmor may stack the test profile with the runner's own label.
var appArmorEnforcedLabel = regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(appArmorTestProfile) + `(//&[^ \t\r\n]+)* \(enforce\)$`)

func TestAppArmorEnforcedLabel(t *testing.T) {
	tests := []struct {
		name  string
		label string
		want  bool
	}{
		{"plain enforce", appArmorTestProfile + " (enforce)", true},
		{"stacked enforce", appArmorTestProfile + "//&unconfined (enforce)", true},
		{"multiple stacked enforce", appArmorTestProfile + "//&unconfined//&runner (enforce)", true},
		{"unconfined", "unconfined", false},
		{"complain", appArmorTestProfile + " (complain)", false},
		{"stacked complain", appArmorTestProfile + "//&unconfined (complain)", false},
		{"longer profile name", appArmorTestProfile + "-other (enforce)", false},
		{"different leading profile", "other//&" + appArmorTestProfile + " (enforce)", false},
		{"empty stacked label", appArmorTestProfile + "//& (enforce)", false},
		{"missing label", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout := tt.label + "\ntouch-rc=1\n"
			assert.Equal(t, tt.want, appArmorEnforcedLabel.MatchString(stdout))
		})
	}
}

func assertConfined(t *testing.T, stdout, stderr string) {
	t.Helper()
	assert.Regexp(t, appArmorEnforcedLabel, stdout)
	assert.Regexp(t, `touch-rc=[1-9]`, stdout)
	assert.NotContains(t, stdout, "touch-rc=0")
	assert.Contains(t, stderr, "Permission denied", "the profile denies the write")
}

func TestContainer_AppArmorConfinesInitAndExec(t *testing.T) {
	loadAppArmorTestProfile(t)
	ctx := testContext(t)
	manager := newTestManager(t, withAppArmorProfile(appArmorTestProfile))
	image, _ := pushShellImage(t, "containerruntime/apparmor")
	require.NoError(t, manager.PullImage(ctx, image))

	// The container's init process.
	container, err := manager.CreateContainer(ctx, &containerruntime.ContainerConfig{
		Name:    "apparmor-init",
		Image:   image,
		Command: []string{"/bin/sh", "-c", appArmorProbe},
	})
	require.NoError(t, err)
	require.NoError(t, manager.StartContainer(ctx, container.ID))
	code, err := manager.WaitContainer(ctx, container.ID)
	require.NoError(t, err)
	assert.Equal(t, 0, code)
	logs, err := manager.GetContainerLogs(ctx, container.ID, false, nil)
	require.NoError(t, err)
	assertConfined(t, string(logs.Stdout), string(logs.Stderr))
	require.NoError(t, manager.RemoveContainer(ctx, container.ID, false))

	// A process executed in a running container.
	running, err := manager.CreateContainer(ctx, &containerruntime.ContainerConfig{
		Name:    "apparmor-exec",
		Image:   image,
		Command: []string{"/bin/sh", "-c", "exec /bin/busybox sleep 600"},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = manager.RemoveContainer(context.Background(), running.ID, true)
	})
	require.NoError(t, manager.StartContainer(ctx, running.ID))
	executor, ok := manager.PodmanManager.(containerruntime.Executor)
	require.True(t, ok)
	res, err := executor.ExecContainer(ctx, running.ID, containerruntime.ExecOptions{
		Command: []string{"/bin/sh", "-c", appArmorProbe},
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	assertConfined(t, string(res.Stdout), string(res.Stderr))
}

func TestContainer_AppArmorProfileNotLoadedFailsTheStart(t *testing.T) {
	requireAppArmor(t)
	ctx := testContext(t)
	manager := newTestManager(t, withAppArmorProfile("quicbaas-integration-not-loaded"))
	image, _ := pushShellImage(t, "containerruntime/apparmor-missing")
	require.NoError(t, manager.PullImage(ctx, image))

	// The probe would print touch-rc=0 were the container to run unconfined.
	container, err := manager.CreateContainer(ctx, &containerruntime.ContainerConfig{
		Name:    "apparmor-missing",
		Image:   image,
		Command: []string{"/bin/sh", "-c", appArmorProbe},
	})
	if err == nil {
		t.Cleanup(func() {
			_ = manager.RemoveContainer(context.Background(), container.ID, true)
		})
		err = manager.StartContainer(ctx, container.ID)
	}
	require.Error(t, err, "a container whose profile is not loaded does not run unconfined")
	assert.Contains(t, strings.ToLower(err.Error()), "apparmor")
}
