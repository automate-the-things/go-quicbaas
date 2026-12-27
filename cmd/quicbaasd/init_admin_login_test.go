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

package main

import (
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
)

// withAdminLoginConfig loads an operator configuration that names the given
// administrator login settings, for the duration of the test.
func withAdminLoginConfig(t *testing.T, factors []string, device string) {
	t.Helper()
	requireTestTrustDomain(t)
	cfg.Auth.AdminFactors = factors
	cfg.Auth.PasskeyDevice = device
}

// parsedInitCommand returns an init command that parsed args, and its flags.
func parsedInitCommand(t *testing.T, args ...string) (*cobra.Command, *inlineInitFlags) {
	t.Helper()
	f := &inlineInitFlags{}
	cmd := &cobra.Command{Use: "init"}
	wireInlineInitFlags(cmd, f)
	require.NoError(t, cmd.ParseFlags(args))
	var buf safeBuffer
	cmd.SetErr(&buf)
	return cmd, f
}

// TestBuildInitConfig_AdminLoginSettings covers where the administrator's login
// factors and passkey device come from: the flag, else the operator's
// configuration, else the default. Each setting is resolved on its own.
func TestBuildInitConfig_AdminLoginSettings(t *testing.T) {
	defaults := config.Default().Auth

	for _, tc := range []struct {
		name          string
		flagFactors   []string
		flagDevice    string
		configFactors []string
		configDevice  string
		wantFactors   []string
		wantDevice    string
	}{
		{
			name:        "flags only",
			flagFactors: []string{"mtls", "fido2"}, flagDevice: "flag-key",
			wantFactors: []string{"mtls", "fido2"}, wantDevice: "flag-key",
		},
		{
			name:          "configuration only",
			configFactors: []string{"fido2"}, configDevice: "configured-key",
			wantFactors: []string{"fido2"}, wantDevice: "configured-key",
		},
		{
			name:        "flags win over the configuration",
			flagFactors: []string{"piv"}, flagDevice: "flag-key",
			configFactors: []string{"fido2"}, configDevice: "configured-key",
			wantFactors: []string{"piv"}, wantDevice: "flag-key",
		},
		{
			name:          "a factor flag keeps the configured device",
			flagFactors:   []string{"fido2"},
			configFactors: []string{"piv"}, configDevice: "configured-key",
			wantFactors: []string{"fido2"}, wantDevice: "configured-key",
		},
		{
			name:        "neither",
			wantFactors: defaults.AdminFactors, wantDevice: defaults.PasskeyDevice,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withAdminLoginConfig(t, tc.configFactors, tc.configDevice)

			got := buildInitConfig(t.TempDir(), &inlineInitFlags{
				barrierStrategy: "none",
				adminFactors:    tc.flagFactors,
				passkeyDevice:   tc.flagDevice,
			}, false)

			assert.Equal(t, tc.wantFactors, got.Auth.AdminFactors)
			assert.Equal(t, tc.wantDevice, got.Auth.PasskeyDevice)
		})
	}
}

// TestBuildInitConfig_AdminLoginSettingsWithoutConfiguration verifies the
// defaults stay when no configuration is loaded at all.
func TestBuildInitConfig_AdminLoginSettingsWithoutConfiguration(t *testing.T) {
	prev := cfg
	t.Cleanup(func() { cfg = prev })
	cfg = nil

	got := buildInitConfig(t.TempDir(), &inlineInitFlags{barrierStrategy: "none"}, false)
	assert.Equal(t, config.Default().Auth.AdminFactors, got.Auth.AdminFactors)
	assert.Equal(t, config.Default().Auth.PasskeyDevice, got.Auth.PasskeyDevice)
}

// TestBuildInitConfig_ConfiguredFactorsAreCopied verifies the init run cannot
// change the loaded configuration through a shared slice.
func TestBuildInitConfig_ConfiguredFactorsAreCopied(t *testing.T) {
	withAdminLoginConfig(t, []string{"mtls", "piv"}, "")

	got := buildInitConfig(t.TempDir(), &inlineInitFlags{barrierStrategy: "none"}, false)
	require.Len(t, got.Auth.AdminFactors, 2)
	got.Auth.AdminFactors[0] = "changed"
	assert.Equal(t, []string{"mtls", "piv"}, cfg.Auth.AdminFactors)
}

// TestRunInlineInit_RejectsUnknownConfiguredFactor verifies a configured factor
// goes through the flag's validation: refused before the data directory exists,
// with an error that names the setting to correct.
func TestRunInlineInit_RejectsUnknownConfiguredFactor(t *testing.T) {
	withAdminLoginConfig(t, []string{"smartwatch"}, "")
	dir := filepath.Join(t.TempDir(), "data")
	cmd, f := parsedInitCommand(t, "--barrier-strategy=none", "--init-data-dir="+dir)

	err := runInlineInit(cmd, f)

	var typed *InvalidAdminFactorError
	require.ErrorAs(t, err, &typed)
	assert.Contains(t, err.Error(), "auth.admin_factors")
	assert.NotContains(t, err.Error(), "--admin-factor")
	assert.NoDirExists(t, dir, "the refusal comes before any side effect")
}

// TestRunInlineInit_FactorFlagReplacesConfiguredFactors verifies a flag that was
// given wins, also when it is given empty: only the flag's value is validated.
func TestRunInlineInit_FactorFlagReplacesConfiguredFactors(t *testing.T) {
	for _, flag := range []string{"--admin-factor=mtls", "--admin-factor="} {
		t.Run(flag, func(t *testing.T) {
			withAdminLoginConfig(t, []string{"smartwatch"}, "")
			dir := filepath.Join(t.TempDir(), "data")
			// Shamir starts no server, so this ends after validation.
			cmd, f := parsedInitCommand(t, "--barrier-strategy=shamir",
				"--shares=3", "--threshold=2", "--init-data-dir="+dir, flag)

			require.NoError(t, runInlineInit(cmd, f))
			assert.FileExists(t, filepath.Join(dir, initDoneMarkerName))
		})
	}
}

// TestInit_EmptyDeviceFlagClearsConfiguredDevice verifies an empty device given
// on the command line selects "the only one attached", not the configured one.
func TestInit_EmptyDeviceFlagClearsConfiguredDevice(t *testing.T) {
	withAdminLoginConfig(t, nil, "configured-key")

	cmd, f := parsedInitCommand(t, "--barrier-strategy=none", "--passkey-device=")
	f.recordExplicitAdminLogin(cmd)
	assert.Empty(t, buildInitConfig(t.TempDir(), f, false).Auth.PasskeyDevice)

	cmd, f = parsedInitCommand(t, "--barrier-strategy=none")
	f.recordExplicitAdminLogin(cmd)
	assert.Equal(t, "configured-key", buildInitConfig(t.TempDir(), f, false).Auth.PasskeyDevice)
}

// TestRunInlineInit_ConfiguredFactorReachesFirstBoot runs init with a configured
// passkey factor. This process has no authenticator attached, so first boot must
// refuse the factor rather than finish without it.
func TestRunInlineInit_ConfiguredFactorReachesFirstBoot(t *testing.T) {
	withAdminLoginConfig(t, []string{"fido2"}, "")
	dir := filepath.Join(t.TempDir(), "data")
	cmd, f := parsedInitCommand(t, "--barrier-strategy=none", "--init-data-dir="+dir)

	err := runInlineInit(cmd, f)

	var typed *server.AdminFactorPreflightError
	require.ErrorAs(t, err, &typed)
	assert.NoFileExists(t, filepath.Join(dir, initDoneMarkerName))
}
