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

package fleet

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/internal/pinnedkey"
)

// staticUnitsBase is a config that is valid without a static set.
func staticUnitsBase(t *testing.T) *Config {
	t.Helper()
	return &Config{
		ServerAddr:   "https://127.0.0.1:1",
		TenantID:     "t1",
		BindAddr:     "127.0.0.1:9091",
		WorkDir:      t.TempDir(),
		NodeCertFile: "node.crt",
		NodeKeyFile:  "node.key",
		ServerCAFile: "ca.crt",
	}
}

func publicPEM(t *testing.T, public any) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(public)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func TestConfig_StaticUnits_PathNeedsIDAndTrust(t *testing.T) {
	const dir = "/usr/share/quicbaas/static"
	classicalKey, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	postQuantumKey, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	classical := publicPEM(t, classicalKey)
	pair := classical + publicPEM(t, postQuantumKey.PublicKey())

	for name, set := range map[string]StaticUnitsConfig{
		"one key":     {Path: dir, ID: "node-role", Trust: classical},
		"hybrid pair": {Path: dir, ID: "node-role", Trust: pair},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := staticUnitsBase(t)
			cfg.StaticUnits = set
			require.NoError(t, cfg.Validate())

			err := RefuseStaticUnits(cfg)
			require.ErrorIs(t, err, ErrStaticUnitsNotServed)

			written, err := MarshalConfig(cfg)
			require.NoError(t, err)
			var read Config
			require.NoError(t, DecodeConfig(written, &read))
			require.Equal(t, set, read.StaticUnits)
		})
	}

	for name, tc := range map[string]struct {
		set     StaticUnitsConfig
		setting string
		want    error
	}{
		"path alone":         {StaticUnitsConfig{Path: dir}, "static_units.id", ErrConfigFieldRequired},
		"path and trust":     {StaticUnitsConfig{Path: dir, Trust: classical}, "static_units.id", ErrConfigFieldRequired},
		"path and id":        {StaticUnitsConfig{Path: dir, ID: "node-role"}, "static_units.trust", ErrConfigFieldRequired},
		"blank id":           {StaticUnitsConfig{Path: dir, ID: " ", Trust: classical}, "static_units.id", ErrConfigFieldRequired},
		"blank trust":        {StaticUnitsConfig{Path: dir, ID: "node-role", Trust: "\n"}, "static_units.trust", ErrConfigFieldRequired},
		"no path":            {StaticUnitsConfig{ID: "node-role", Trust: classical}, "static_units.path", ErrConfigFieldRequired},
		"relative path":      {StaticUnitsConfig{Path: "static", ID: "node-role", Trust: classical}, "static_units.path", ErrStaticUnitsPathNotAbsolute},
		"trust is not a key": {StaticUnitsConfig{Path: dir, ID: "node-role", Trust: "key text"}, "static_units.trust", pinnedkey.ErrNotPublicKey},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := staticUnitsBase(t)
			cfg.StaticUnits = tc.set
			err := cfg.Validate()
			require.ErrorIs(t, err, tc.want)
			var refused *StaticUnitsConfigError
			require.ErrorAs(t, err, &refused)
			require.Equal(t, tc.setting, refused.Setting)
			require.Contains(t, err.Error(), tc.setting)
			require.NotContains(t, err.Error(), "key text")
		})
	}
}

// TestConfig_StaticUnits_AbsentIsValid: a node without a static set starts,
// and its written config does not carry a key an older agent would refuse.
func TestConfig_StaticUnits_AbsentIsValid(t *testing.T) {
	cfg := staticUnitsBase(t)
	require.False(t, cfg.StaticUnits.Configured())
	require.NoError(t, cfg.Validate())
	require.NoError(t, RefuseStaticUnits(cfg))

	written, err := MarshalConfig(cfg)
	require.NoError(t, err)
	require.NotContains(t, string(written), "static_units")
}
