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

package integration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestExportHelperEnv checks the settings test/integration/helpers gets from
// this suite. It needs no server.
func TestExportHelperEnv(t *testing.T) {
	const restAddress = "https://localhost:58080"
	dir := t.TempDir()
	savedDir := certsFixtureDir
	certsFixtureDir = dir
	t.Cleanup(func() { certsFixtureDir = savedDir })

	keys := []string{
		"QUICBAAS_NODE1_URL",
		"QUICBAAS_INTEGRATION_CA_FILE",
		"QUICBAAS_TEST_CERTS_DIR",
		"QUICBAAS_TEST_PIV_CERT",
		"QUICBAAS_TEST_PIV_KEY",
		"QUICBAAS_TEST_PIV_CA",
	}
	clearEnv := func(t *testing.T) {
		t.Helper()
		t.Setenv("QUICBAAS_TEST_CA", "")
		for _, key := range keys {
			t.Setenv(key, "")
		}
	}
	requireEnv := func(t *testing.T, want map[string]string) {
		t.Helper()
		got := make(map[string]string, len(keys))
		for _, key := range keys {
			got[key] = os.Getenv(key)
		}
		require.Equal(t, want, got)
	}
	defaults := func() map[string]string {
		return map[string]string{
			"QUICBAAS_NODE1_URL":           restAddress,
			"QUICBAAS_INTEGRATION_CA_FILE": filepath.Join(dir, "ca.crt"),
			"QUICBAAS_TEST_CERTS_DIR":      dir,
			"QUICBAAS_TEST_PIV_CERT":       filepath.Join(dir, "admin.crt"),
			"QUICBAAS_TEST_PIV_KEY":        filepath.Join(dir, "admin.key"),
			"QUICBAAS_TEST_PIV_CA":         filepath.Join(dir, "ca.crt"),
		}
	}

	t.Run("sets every unset variable", func(t *testing.T) {
		clearEnv(t)
		require.NoError(t, exportHelperEnv(restAddress))
		requireEnv(t, defaults())
	})

	t.Run("uses the overridden server CA", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("QUICBAAS_TEST_CA", "/override/ca.crt")
		require.NoError(t, exportHelperEnv(restAddress))
		want := defaults()
		want["QUICBAAS_INTEGRATION_CA_FILE"] = "/override/ca.crt"
		want["QUICBAAS_TEST_PIV_CA"] = "/override/ca.crt"
		requireEnv(t, want)
	})

	t.Run("keeps a value already set", func(t *testing.T) {
		for _, key := range keys {
			t.Run(key, func(t *testing.T) {
				clearEnv(t)
				t.Setenv(key, "kept")
				require.NoError(t, exportHelperEnv(restAddress))
				want := defaults()
				want[key] = "kept"
				requireEnv(t, want)
			})
		}
	})
}
