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

package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/internal/seedguard"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// serverSeedTrustPEM returns a fresh PEM "PUBLIC KEY" block.
func serverSeedTrustPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// serverSeedPtr returns a pointer to v, for a BootstrapConfig field.
func serverSeedPtr(v string) *string { return &v }

// TestNewServer_RefusesConfiguredSeed proves direct server construction runs
// the bootstrap guard (#3736): a config loaded with config.LoadFromFile,
// which does not validate, cannot reach first boot with a configured seed,
// whether its pinned key is well formed, missing or malformed. Nothing is
// written under the data dir.
func TestNewServer_RefusesConfiguredSeed(t *testing.T) {
	keyPEM := serverSeedTrustPEM(t)
	indented := "    " + strings.ReplaceAll(strings.TrimRight(keyPEM, "\n"), "\n", "\n    ")

	for name, block := range map[string]string{
		"seed and key":      "  seed: /etc/quicbaas/seed.json\n  seed_trust: |\n" + indented + "\n",
		"seed without key":  "  seed: /etc/quicbaas/seed.json\n",
		"seed with bad key": "  seed: /etc/quicbaas/seed.json\n  seed_trust: not a key\n",
		"empty seed":        "  seed: \"\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			dataDir := filepath.Join(dir, "data")
			configFile := filepath.Join(dir, "quicbaas.yaml")
			content := "server:\n  embedded: true\nstorage:\n  data_dir: " + dataDir + "\nbootstrap:\n" + block
			require.NoError(t, os.WriteFile(configFile, []byte(content), 0o600))

			cfg, err := config.LoadFromFile(configFile)
			require.NoError(t, err, "loading does not validate")
			require.NotNil(t, cfg.Bootstrap.Seed)

			srv, err := NewServer(cfg)
			require.Error(t, err)
			require.Nil(t, srv)
			var qbErr *errors.QBError
			require.ErrorAs(t, err, &qbErr)
			require.Equal(t, errors.ErrInvalidInput, qbErr.Code)
			require.Contains(t, err.Error(), "bootstrap.seed")
			require.NoDirExists(t, dataDir, "the refusal comes before any write")
		})
	}
}

// TestNewServer_NoSeedConstructs proves the guard leaves a node without a
// configured seed as it was, a pinned key alone included.
func TestNewServer_NoSeedConstructs(t *testing.T) {
	cfg := createTestConfig(t)
	defer cleanupTestData(t, cfg)
	cfg.Bootstrap = config.BootstrapConfig{SeedTrust: serverSeedPtr(serverSeedTrustPEM(t))}

	srv, err := NewServer(cfg)
	require.NoError(t, err)
	require.NotNil(t, srv)
}

// TestServerStart_RefusesSeedSetAfterConstruction proves Start checks the
// effective bootstrap block before storage starts (#3739): a seed a host sets
// through GetConfig after NewServer is refused, and nothing is written under
// the data dir.
func TestServerStart_RefusesSeedSetAfterConstruction(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	configFile := filepath.Join(dir, "quicbaas.yaml")
	content := "server:\n  embedded: true\nstorage:\n  data_dir: " + dataDir + "\n"
	require.NoError(t, os.WriteFile(configFile, []byte(content), 0o600))
	cfg, err := config.LoadFromFile(configFile)
	require.NoError(t, err)

	srv, err := NewServer(cfg)
	require.NoError(t, err)
	require.NoDirExists(t, dataDir, "construction writes nothing")

	srv.GetConfig().Bootstrap = config.BootstrapConfig{
		Seed:      serverSeedPtr("/etc/quicbaas/seed.json"),
		SeedTrust: serverSeedPtr(serverSeedTrustPEM(t)),
	}
	err = srv.Start()
	require.Error(t, err)
	var qbErr *errors.QBError
	require.ErrorAs(t, err, &qbErr)
	require.Equal(t, errors.ErrInvalidInput, qbErr.Code)
	require.ErrorIs(t, err, seedguard.ErrSeedNotApplied)
	require.NoDirExists(t, dataDir, "the refusal comes before storage starts")
}
