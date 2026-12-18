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

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestLoader_OverrideDoesNotHideBareSeed proves a bare bootstrap.seed in the
// file is still refused when an embedding host sets bootstrap.seed_trust
// through the Loader's viper (#3742): the override's map shadows the file's
// block on lookup, so presence is read per leaf across the sources.
func TestLoader_OverrideDoesNotHideBareSeed(t *testing.T) {
	keyPEM, _ := seedTrustPEM(t)
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte("bootstrap:\n  seed:\n"), 0o600))

	l := NewLoader()
	l.GetViper().Set("bootstrap.seed_trust", keyPEM)
	cfg, err := l.Load(path)
	require.NoError(t, err)
	require.NotNil(t, cfg.Bootstrap.Seed, "the file's bare seed is not read as no seed")
	require.Empty(t, *cfg.Bootstrap.Seed)
	require.NotNil(t, cfg.Bootstrap.SeedTrust)

	full := validatableConfig(t)
	full.Bootstrap = cfg.Bootstrap
	require.ErrorIs(t, Validate(full), errSeedBlank)
}
