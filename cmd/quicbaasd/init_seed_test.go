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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/internal/bootstrapdecode"
	"github.com/jeremyhahn/go-quicbaas/internal/seedguard"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// initSeedTrustPEM returns a fresh PEM "PUBLIC KEY" block.
func initSeedTrustPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// initSeedPtr returns a pointer to v, for a BootstrapConfig field.
func initSeedPtr(v string) *string { return &v }

// TestInit_RefusesConfiguredSeed proves `quicbaasd init` checks the loaded
// bootstrap block before it creates the data dir or writes state, on every
// barrier strategy (#3736): a well-formed seed is refused until first boot
// applies it, and a seed with a missing or malformed key is refused too. No
// data dir, init-done marker or admin certificate is left behind.
func TestInit_RefusesConfiguredSeed(t *testing.T) {
	prev := cfg
	t.Cleanup(func() { cfg = prev })

	seed := "/etc/quicbaas/seed.json"
	empty := ""
	blocks := map[string]config.BootstrapConfig{
		"seed and key":      {Seed: &seed, SeedTrust: initSeedPtr(initSeedTrustPEM(t))},
		"seed without key":  {Seed: &seed},
		"seed with bad key": {Seed: &seed, SeedTrust: initSeedPtr("not a key")},
		"empty seed":        {Seed: &empty},
	}
	for _, strategy := range []string{"none", "passphrase", barrierStrategyShamir} {
		for name, block := range blocks {
			t.Run(strategy+"/"+name, func(t *testing.T) {
				cfg = config.Default()
				cfg.IAM.SPIFFETrustDomain = "quicbaas.example.test"
				cfg.Bootstrap = block

				dataDir := filepath.Join(t.TempDir(), "not-yet-created")
				f := &inlineInitFlags{
					barrierStrategy:    strategy,
					credentialStrategy: "barrier",
					dataDir:            dataDir,
					shares:             3,
					threshold:          2,
				}

				err := runInlineInit(&cobra.Command{Use: "init"}, f)
				require.Error(t, err, "init must refuse the configured seed")
				assert.Contains(t, err.Error(), "bootstrap")

				assert.NoDirExists(t, dataDir, "init must not create the data dir before the check")
				assert.NoFileExists(t, filepath.Join(dataDir, initDoneMarkerName))
				assert.NoFileExists(t, filepath.Join(dataDir, "admin", "admin.crt"))
			})
		}
	}
}

// TestBuildInitConfig_CarriesBootstrap proves the embedded configuration init
// builds from defaults keeps the operator's bootstrap block, so the embedded
// server's construction guard sees it too (#3736).
func TestBuildInitConfig_CarriesBootstrap(t *testing.T) {
	prev := cfg
	t.Cleanup(func() { cfg = prev })

	seed := "/etc/quicbaas/seed.json"
	operator := config.Default()
	operator.Bootstrap = config.BootstrapConfig{Seed: &seed, SeedTrust: initSeedPtr(initSeedTrustPEM(t))}
	cfg = operator

	got := buildInitConfig(t.TempDir(), &inlineInitFlags{barrierStrategy: "none"}, false)
	require.Equal(t, operator.Bootstrap, got.Bootstrap)
	require.Error(t, seedguard.CheckStartup(got.Bootstrap.Seed, got.Bootstrap.SeedTrust))
}

// withDaemonConfigFile points quicbaasd's config entry point at a file
// holding content and runs initConfig, restoring the globals afterwards.
func withDaemonConfigFile(t *testing.T, content string) {
	t.Helper()
	origCfg, origLog, origCfgFile := cfg, log, cfgFile
	t.Cleanup(func() {
		cfg, log, cfgFile = origCfg, origLog, origCfgFile
		viper.Reset()
	})
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	cfgFile = path
	viper.Reset()
	initConfig()
}

// TestInitConfig_BareBootstrapKeyIsRefused proves quicbaasd's own config
// decode keeps a bare bootstrap.seed or seed_trust key present, as the
// Loader does (#3739), so `start` and `init` refuse it: Shamir init writes
// no init-done marker and no data dir.
func TestInitConfig_BareBootstrapKeyIsRefused(t *testing.T) {
	for name, block := range map[string]string{
		"bare seed":  "bootstrap:\n  seed:\n",
		"bare trust": "bootstrap:\n  seed_trust:\n",
	} {
		t.Run(name, func(t *testing.T) {
			withDaemonConfigFile(t, "iam:\n  spiffe_trust_domain: quicbaas.example.test\n"+block)
			if name == "bare seed" {
				require.NotNil(t, cfg.Bootstrap.Seed, "a bare seed key is not an omitted seed")
				require.Empty(t, *cfg.Bootstrap.Seed)
			} else {
				require.NotNil(t, cfg.Bootstrap.SeedTrust, "a bare seed_trust key is not an omitted pin")
			}
			require.Error(t, config.Validate(cfg))

			dataDir := filepath.Join(t.TempDir(), "not-yet-created")
			err := runInlineInit(&cobra.Command{Use: "init"}, &inlineInitFlags{
				barrierStrategy:    barrierStrategyShamir,
				credentialStrategy: "barrier",
				dataDir:            dataDir,
				shares:             3,
				threshold:          2,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "bootstrap")
			assert.NoDirExists(t, dataDir)
		})
	}

	t.Run("omitted", func(t *testing.T) {
		withDaemonConfigFile(t, "logging:\n  level: info\n")
		require.Nil(t, cfg.Bootstrap.Seed)
		require.Nil(t, cfg.Bootstrap.SeedTrust)
	})
}

// TestInitConfig_EnvironmentOnlySeed proves quicbaasd's own config decode
// reads a seed and pin supplied only through the environment (#3742), so
// `start` and `init` refuse the seed instead of initialising without it.
func TestInitConfig_EnvironmentOnlySeed(t *testing.T) {
	keyPEM := initSeedTrustPEM(t)
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED", "/etc/quicbaas/seed.json")
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED_TRUST", keyPEM)
	withDaemonConfigFile(t, "iam:\n  spiffe_trust_domain: quicbaas.example.test\n")

	require.NotNil(t, cfg.Bootstrap.Seed, "an environment-only seed is not ignored")
	require.Equal(t, "/etc/quicbaas/seed.json", *cfg.Bootstrap.Seed)
	require.NotNil(t, cfg.Bootstrap.SeedTrust)
	require.Equal(t, keyPEM, *cfg.Bootstrap.SeedTrust)
	require.ErrorIs(t, seedguard.CheckStartup(cfg.Bootstrap.Seed, cfg.Bootstrap.SeedTrust), seedguard.ErrSeedNotApplied)
}

// TestDiscoverConfigFile_ParseErrorIsReturned proves quicbaasd's default-name
// config search, used with no --config path, stops on a file it found but
// cannot parse instead of moving on to the next name or to defaults (#3739).
func TestDiscoverConfigFile_ParseErrorIsReturned(t *testing.T) {
	search := func(t *testing.T, files map[string]string) (*viper.Viper, bool, error) {
		t.Helper()
		dir := t.TempDir()
		for name, content := range files {
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
		}
		v := bootstrapdecode.New()
		v.SetConfigType("yaml")
		v.AddConfigPath(dir)
		found, err := discoverConfigFile(v, []string{"quicbaas", "config"})
		return v, found, err
	}

	t.Run("broken first name", func(t *testing.T) {
		_, found, err := search(t, map[string]string{
			"quicbaas.yaml": "bootstrap:\n  seed: /etc/quicbaas/seed.json\n   seed_trust: not indented right\n",
			"config.yaml":   "logging:\n  level: info\n",
		})
		require.Error(t, err)
		require.False(t, found)
	})

	t.Run("missing first name moves on", func(t *testing.T) {
		v, found, err := search(t, map[string]string{"config.yaml": "bootstrap:\n  seed: /s.json\n"})
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, "/s.json", v.GetString("bootstrap.seed"))
	})

	t.Run("no file", func(t *testing.T) {
		_, found, err := search(t, nil)
		require.NoError(t, err)
		require.False(t, found)
	})
}

// TestRunDaemon_RefusesSeedBeforeAnyWrite proves `quicbaasd start` checks the
// bootstrap block before it prepares the daemon (#3739): a refused seed leaves
// no data or socket directory behind.
func TestRunDaemon_RefusesSeedBeforeAnyWrite(t *testing.T) {
	withDaemonConfigFile(t, "bootstrap:\n  seed: /etc/quicbaas/seed.json\n  seed_trust: |\n"+
		indentInitYAML(initSeedTrustPEM(t), "    ")+"\n")
	require.NotNil(t, cfg.Bootstrap.Seed)

	dir := t.TempDir()
	cfg.Storage.DataDir = filepath.Join(dir, "data")
	cfg.Server.Unix.Enabled = true
	cfg.Server.Unix.Socket = filepath.Join(dir, "sock", "quicbaas.sock")

	err := runDaemon("node")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bootstrap")
	assert.NoDirExists(t, cfg.Storage.DataDir, "the refusal comes before the data dir is created")
	assert.NoDirExists(t, filepath.Join(dir, "sock"), "the refusal comes before the socket dir is created")
}

// indentInitYAML indents every line of s by prefix, for a YAML block scalar.
func indentInitYAML(s, prefix string) string {
	return prefix + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n"+prefix)
}
