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

package containerruntime

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// withAppArmor makes the host report AppArmor as enabled or not for the
// duration of the test.
func withAppArmor(t *testing.T, enabled bool) {
	t.Helper()
	saved := appArmorEnabled
	appArmorEnabled = func() bool { return enabled }
	t.Cleanup(func() { appArmorEnabled = saved })
}

func TestGenerateOCIConfig_AppArmorProfile(t *testing.T) {
	rt := newTestRuntime(t)
	rt.config.AppArmorProfile = "quicbaas-sandbox"
	withAppArmor(t, true)

	oci := rt.generateOCIConfig(&ContainerConfig{}, "/rootfs")
	assert.Equal(t, "quicbaas-sandbox", oci.Process.ApparmorProfile)
}

func TestGenerateOCIConfig_AppArmorHostWithoutAppArmor(t *testing.T) {
	rt := newTestRuntime(t)
	rt.config.AppArmorProfile = "quicbaas-sandbox"
	withAppArmor(t, false)

	oci := rt.generateOCIConfig(&ContainerConfig{}, "/rootfs")
	assert.Empty(t, oci.Process.ApparmorProfile, "a host without AppArmor applies no profile")
}

func TestGenerateOCIConfig_AppArmorNoProfileConfigured(t *testing.T) {
	rt := newTestRuntime(t)
	rt.config.AppArmorProfile = ""
	withAppArmor(t, true)

	oci := rt.generateOCIConfig(&ContainerConfig{}, "/rootfs")
	assert.Empty(t, oci.Process.ApparmorProfile, "no profile is configured")
}

func TestGenerateOCIConfig_AppArmorPrivilegedGetsNone(t *testing.T) {
	rt := newTestRuntime(t)
	rt.config.AppArmorProfile = "quicbaas-sandbox"
	withAppArmor(t, true)

	oci := rt.generateOCIConfig(&ContainerConfig{Privileged: true}, "/rootfs")
	assert.Empty(t, oci.Process.ApparmorProfile, "a privileged container runs unconfined")
}
