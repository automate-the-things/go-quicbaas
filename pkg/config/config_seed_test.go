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

package config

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
)

// seedTrustPEM returns a fresh PEM "PUBLIC KEY" block and its DER bytes.
func seedTrustPEM(t *testing.T) (string, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), der
}

// loadSeedYAML writes content to a temporary config file and loads it
// through the production loader.
func loadSeedYAML(t *testing.T, content string) *Config {
	t.Helper()
	configFile := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte(content), 0o600))
	cfg, err := NewLoader().Load(configFile)
	require.NoError(t, err)
	return cfg
}

// indentYAML indents every line of s by prefix, for a YAML block scalar.
func indentYAML(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

func TestBootstrapConfig_SeedTrust(t *testing.T) {
	keyPEM, der := seedTrustPEM(t)

	t.Run("loads from the top-level bootstrap block", func(t *testing.T) {
		cfg := loadSeedYAML(t, "bootstrap:\n  seed: /etc/quicbaas/seed.json\n  seed_trust: |\n"+
			indentYAML(keyPEM, "    ")+"\n")
		require.Equal(t, "/etc/quicbaas/seed.json", cfg.Bootstrap.Seed)
		require.Equal(t, strings.TrimSpace(keyPEM), strings.TrimSpace(cfg.Bootstrap.SeedTrust))
		require.NoError(t, cfg.Bootstrap.validate())
		got, err := cfg.Bootstrap.seedTrustKey()
		require.NoError(t, err)
		require.Equal(t, der, got)
	})

	t.Run("an empty block is valid", func(t *testing.T) {
		require.NoError(t, BootstrapConfig{}.validate())
	})

	t.Run("trust pinned with no seed is valid", func(t *testing.T) {
		require.NoError(t, BootstrapConfig{SeedTrust: keyPEM}.validate())
	})

	privDER := []byte{0x30, 0x03, 0x02, 0x01, 0x00}
	refused := map[string]string{
		"not PEM":        "not a key",
		"private key":    string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})),
		"ec private key": string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: privDER})),
		"certificate":    string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		"two blocks":     keyPEM + keyPEM,
		"empty block":    string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY"})),
		"headers": string(pem.EncodeToMemory(&pem.Block{
			Type: "PUBLIC KEY", Headers: map[string]string{"Proc-Type": "4,ENCRYPTED"}, Bytes: der,
		})),
	}
	for name, trust := range refused {
		t.Run("refuses "+name, func(t *testing.T) {
			b := BootstrapConfig{Seed: "/etc/quicbaas/seed.json", SeedTrust: trust}
			require.ErrorIs(t, b.validate(), errSeedTrustNotPublicKey)
			_, err := b.seedTrustKey()
			require.ErrorIs(t, err, errSeedTrustNotPublicKey)
		})
	}
}

func TestBootstrapConfig_SeedWithoutTrustRefused(t *testing.T) {
	t.Run("loaded from a file", func(t *testing.T) {
		cfg := loadSeedYAML(t, "bootstrap:\n  seed: /etc/quicbaas/seed.json\n")
		require.Equal(t, "/etc/quicbaas/seed.json", cfg.Bootstrap.Seed)
		require.Empty(t, cfg.Bootstrap.SeedTrust)
		require.ErrorIs(t, cfg.Bootstrap.validate(), errSeedWithoutTrust)
	})

	t.Run("blank trust", func(t *testing.T) {
		b := BootstrapConfig{Seed: "/etc/quicbaas/seed.json", SeedTrust: "  \n"}
		require.ErrorIs(t, b.validate(), errSeedWithoutTrust)
	})
}
