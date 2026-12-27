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
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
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

// seedPath returns a pointer to path, for BootstrapConfig.Seed.
func seedPath(path string) *string { return &path }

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
		require.Equal(t, seedPath("/etc/quicbaas/seed.json"), cfg.Bootstrap.Seed)
		require.Equal(t, strings.TrimSpace(keyPEM), strings.TrimSpace(*cfg.Bootstrap.SeedTrust))
		require.NoError(t, cfg.Bootstrap.validate())
		got, err := cfg.Bootstrap.seedTrustKey()
		require.NoError(t, err)
		require.Equal(t, der, got)
	})

	t.Run("an empty block is valid", func(t *testing.T) {
		require.NoError(t, BootstrapConfig{}.validate())
	})

	t.Run("trust pinned with no seed is valid", func(t *testing.T) {
		require.NoError(t, BootstrapConfig{SeedTrust: seedPath(keyPEM)}.validate())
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
			b := BootstrapConfig{Seed: seedPath("/etc/quicbaas/seed.json"), SeedTrust: seedPath(trust)}
			require.ErrorIs(t, b.validate(), errSeedTrustNotPublicKey)
			_, err := b.seedTrustKey()
			require.ErrorIs(t, err, errSeedTrustNotPublicKey)
		})
	}
}

func TestBootstrapConfig_SeedWithoutTrustRefused(t *testing.T) {
	t.Run("loaded from a file", func(t *testing.T) {
		cfg := loadSeedYAML(t, "bootstrap:\n  seed: /etc/quicbaas/seed.json\n")
		require.Equal(t, seedPath("/etc/quicbaas/seed.json"), cfg.Bootstrap.Seed)
		require.Nil(t, cfg.Bootstrap.SeedTrust)
		require.ErrorIs(t, cfg.Bootstrap.validate(), errSeedWithoutTrust)
	})

	t.Run("blank trust", func(t *testing.T) {
		b := BootstrapConfig{Seed: seedPath("/etc/quicbaas/seed.json"), SeedTrust: seedPath("  \n")}
		require.ErrorIs(t, b.validate(), errSeedWithoutTrust)
	})
}

func TestConfigClone_KeepsBootstrap(t *testing.T) {
	keyPEM, _ := seedTrustPEM(t)
	cfg := DefaultConfig()
	cfg.Bootstrap = BootstrapConfig{Seed: seedPath("/etc/quicbaas/seed.json"), SeedTrust: seedPath(keyPEM)}

	clone := cfg.Clone()
	require.Equal(t, cfg.Bootstrap, clone.Bootstrap)

	*clone.Bootstrap.Seed = "/elsewhere/seed.json"
	require.Equal(t, seedPath("/etc/quicbaas/seed.json"), cfg.Bootstrap.Seed, "the clone must not share the original's block")
}

// validatableConfig returns a default config that passes Validate, with its
// storage under a temporary directory.
func validatableConfig(t *testing.T) *Config {
	t.Helper()
	cfg := DefaultConfig()
	dir := t.TempDir()
	cfg.Storage.DataDir = dir
	cfg.Storage.WALDir = filepath.Join(dir, "wal")
	require.NoError(t, Validate(cfg))
	return cfg
}

func TestConfigValidate_RefusesSeedWithoutTrust(t *testing.T) {
	cfg := validatableConfig(t)
	cfg.Bootstrap = BootstrapConfig{Seed: seedPath("/etc/quicbaas/seed.json")}
	require.ErrorIs(t, Validate(cfg), errSeedWithoutTrust)

	keyPEM, _ := seedTrustPEM(t)
	cfg.Bootstrap.SeedTrust = seedPath(keyPEM)
	require.ErrorIs(t, Validate(cfg), errSeedNotApplied,
		"a seed with a pinned public key passes the trust check and is refused until first boot applies it")
}

func TestConfigValidate_RefusesBadSeedTrust(t *testing.T) {
	cfg := validatableConfig(t)
	cfg.Bootstrap = BootstrapConfig{Seed: seedPath("/etc/quicbaas/seed.json"), SeedTrust: seedPath("not a key")}
	require.ErrorIs(t, Validate(cfg), errSeedTrustNotPublicKey)

	cfg.Bootstrap = BootstrapConfig{SeedTrust: seedPath("not a key")}
	require.ErrorIs(t, Validate(cfg), errSeedTrustNotPublicKey, "a bad seed_trust is refused without a seed too")
}

func TestBootstrap_RefusesNonKeyPublicKeyBlock(t *testing.T) {
	keyPEM, der := seedTrustPEM(t)
	otherPEM, _ := seedTrustPEM(t)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "seed"}}
	certDER, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)

	publicKeyBlock := func(b []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: b}))
	}
	refused := map[string]string{
		"garbage bytes":             publicKeyBlock([]byte("this is not a SubjectPublicKeyInfo")),
		"certificate as public key": publicKeyBlock(certDER),
		"two keys in one block":     publicKeyBlock(append(append([]byte{}, der...), der...)),
		"two public key blocks":     keyPEM + otherPEM,
	}
	for name, trust := range refused {
		t.Run(name, func(t *testing.T) {
			b := BootstrapConfig{Seed: seedPath("/etc/quicbaas/seed.json"), SeedTrust: seedPath(trust)}
			require.ErrorIs(t, b.validate(), errSeedTrustNotPublicKey)
			_, err := b.seedTrustKey()
			require.ErrorIs(t, err, errSeedTrustNotPublicKey)
		})
	}

	got, err := BootstrapConfig{SeedTrust: seedPath(keyPEM)}.seedTrustKey()
	require.NoError(t, err)
	require.Equal(t, der, got)
}

func TestBootstrap_RefusesWhitespaceSeed(t *testing.T) {
	keyPEM, _ := seedTrustPEM(t)
	for name, b := range map[string]BootstrapConfig{
		"blank seed alone":            {Seed: seedPath("  ")},
		"blank seed with blank trust": {Seed: seedPath(" \t\n"), SeedTrust: seedPath("  \n")},
		"blank seed with a key":       {Seed: seedPath("  "), SeedTrust: seedPath(keyPEM)},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, b.validate(), errSeedBlank)
		})
	}

	t.Run("loaded from a file", func(t *testing.T) {
		cfg := loadSeedYAML(t, "bootstrap:\n  seed: \"  \"\n")
		require.Equal(t, seedPath("  "), cfg.Bootstrap.Seed)
		require.ErrorIs(t, cfg.Bootstrap.validate(), errSeedBlank)
	})

	t.Run("through Validate", func(t *testing.T) {
		cfg := validatableConfig(t)
		cfg.Bootstrap = BootstrapConfig{Seed: seedPath("  "), SeedTrust: seedPath("  ")}
		require.ErrorIs(t, Validate(cfg), errSeedBlank)
	})
}

// TestBootstrap_EmptySeedIsNotOmitted proves an explicitly empty
// bootstrap.seed keeps its presence through decoding and is refused as
// blank, while an omitted key still means "no seed" (#3736).
func TestBootstrap_EmptySeedIsNotOmitted(t *testing.T) {
	keyPEM, _ := seedTrustPEM(t)
	for name, content := range map[string]string{
		"empty string": "bootstrap:\n  seed: \"\"\n",
		"bare key":     "bootstrap:\n  seed:\n",
		"empty with a key": "bootstrap:\n  seed: \"\"\n  seed_trust: |\n" +
			indentYAML(keyPEM, "    ") + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			cfg := loadSeedYAML(t, content)
			require.NotNil(t, cfg.Bootstrap.Seed, "the key's presence survives decoding")
			require.Empty(t, *cfg.Bootstrap.Seed)
			require.ErrorIs(t, cfg.Bootstrap.validate(), errSeedBlank)

			full := validatableConfig(t)
			full.Bootstrap = cfg.Bootstrap
			require.ErrorIs(t, Validate(full), errSeedBlank)
		})
	}

	t.Run("omitted", func(t *testing.T) {
		for _, content := range []string{
			"logging:\n  level: info\n",
			"bootstrap:\n  seed_trust: |\n" + indentYAML(keyPEM, "    ") + "\n",
		} {
			cfg := loadSeedYAML(t, content)
			require.Nil(t, cfg.Bootstrap.Seed)
			require.NoError(t, cfg.Bootstrap.validate())
		}
	})

	t.Run("clone keeps an empty seed", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Bootstrap.Seed = seedPath("")
		clone := cfg.Clone()
		require.NotNil(t, clone.Bootstrap.Seed)
		require.ErrorIs(t, clone.Bootstrap.validate(), errSeedBlank)
	})
}

// TestBootstrap_BlankTrustIsNotOmitted proves a supplied bootstrap.seed_trust
// keeps its presence through the loader and must hold exactly one public key
// even without a seed (#3739): a blank, empty or bare pin is refused, while
// an omitted pin is still "no pin".
func TestBootstrap_BlankTrustIsNotOmitted(t *testing.T) {
	for name, content := range map[string]string{
		"whitespace": "bootstrap:\n  seed_trust: \"  \\n\"\n",
		"empty":      "bootstrap:\n  seed_trust: \"\"\n",
		"bare key":   "bootstrap:\n  seed_trust:\n",
	} {
		t.Run(name, func(t *testing.T) {
			cfg := loadSeedYAML(t, content)
			require.Nil(t, cfg.Bootstrap.Seed)
			require.NotNil(t, cfg.Bootstrap.SeedTrust, "the pin's presence survives decoding")
			require.ErrorIs(t, cfg.Bootstrap.validate(), errSeedTrustNotPublicKey)

			full := validatableConfig(t)
			full.Bootstrap = cfg.Bootstrap
			require.ErrorIs(t, Validate(full), errSeedTrustNotPublicKey)
		})
	}

	t.Run("omitted", func(t *testing.T) {
		cfg := loadSeedYAML(t, "bootstrap: {}\n")
		require.Nil(t, cfg.Bootstrap.SeedTrust)
		require.NoError(t, cfg.Bootstrap.validate())
	})

	t.Run("clone keeps the pin", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Bootstrap.SeedTrust = seedPath(" ")
		clone := cfg.Clone()
		require.Equal(t, cfg.Bootstrap, clone.Bootstrap)
		*cfg.Bootstrap.SeedTrust = "changed"
		require.Equal(t, " ", *clone.Bootstrap.SeedTrust, "the clone does not share the pin")
	})
}

// TestLoader_DiscoveredConfigParseErrorIsReturned proves a config file found
// by its default name, with no explicit path, is not skipped when it fails to
// parse (#3739): a mis-indented bootstrap block would otherwise be dropped and
// the node loaded from defaults. A missing file still means defaults.
func TestLoader_DiscoveredConfigParseErrorIsReturned(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	t.Run("parse error", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "quicbaas.yaml"), []byte("bootstrap:\n  seed: /etc/quicbaas/seed.json\n   seed_trust: not indented right\n"), 0o600))
		t.Chdir(dir)
		cfg, err := NewLoader().Load("")
		require.Error(t, err, "a found file that does not parse is an error")
		require.Nil(t, cfg)
	})

	t.Run("no file", func(t *testing.T) {
		t.Chdir(t.TempDir())
		cfg, err := NewLoader().Load("")
		require.NoError(t, err)
		require.Nil(t, cfg.Bootstrap.Seed)
	})

	t.Run("found file", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "quicbaas.yaml"),
			[]byte("bootstrap:\n  seed: /etc/quicbaas/seed.json\n"), 0o600))
		t.Chdir(dir)
		cfg, err := NewLoader().Load("")
		require.NoError(t, err)
		require.Equal(t, seedPath("/etc/quicbaas/seed.json"), cfg.Bootstrap.Seed)
	})
}

func TestConfigValidate_RefusesSeedUntilApplied(t *testing.T) {
	keyPEM, _ := seedTrustPEM(t)

	t.Run("a valid seed and key are refused at start-up", func(t *testing.T) {
		cfg := validatableConfig(t)
		cfg.Bootstrap = BootstrapConfig{Seed: seedPath("/etc/quicbaas/seed.json"), SeedTrust: seedPath(keyPEM)}
		require.NoError(t, cfg.Bootstrap.validate(), "the block itself is well formed")
		err := Validate(cfg)
		require.ErrorIs(t, err, errSeedNotApplied)
		require.Contains(t, err.Error(), "does not apply")
	})

	t.Run("no seed starts as before", func(t *testing.T) {
		cfg := validatableConfig(t)
		require.NoError(t, Validate(cfg))
		cfg.Bootstrap = BootstrapConfig{SeedTrust: seedPath(keyPEM)}
		require.NoError(t, Validate(cfg), "a pinned key without a seed is accepted")
	})
}

// TestConfigValidate_RefusesSeedBeforeStorage proves Validate checks the
// bootstrap block before validateStorage, which creates directories and probes
// them with a write (#3739): a refused seed returns its error alone and the
// data dir is not created.
func TestConfigValidate_RefusesSeedBeforeStorage(t *testing.T) {
	keyPEM, _ := seedTrustPEM(t)
	cfg := validatableConfig(t)
	cfg.Bootstrap = BootstrapConfig{Seed: seedPath("/etc/quicbaas/seed.json"), SeedTrust: seedPath(keyPEM)}
	cfg.Storage.DataDir = filepath.Join(t.TempDir(), "not-yet-created")
	cfg.Server.Mode = "not-a-mode"

	err := Validate(cfg)
	require.ErrorIs(t, err, errSeedNotApplied)
	require.NotContains(t, err.Error(), "server.mode", "no other section runs after the refusal")
	require.NoDirExists(t, cfg.Storage.DataDir, "the refusal comes before storage validation writes")
}

func TestBootstrap_RefusesContentBeforeKey(t *testing.T) {
	keyPEM, der := seedTrustPEM(t)
	refused := map[string]string{
		"text before the key":         "comment\n" + keyPEM,
		"garbage line before the key": "xx -----\n" + keyPEM,
		"other block before the key":  string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})) + keyPEM,
	}
	for name, trust := range refused {
		t.Run(name, func(t *testing.T) {
			b := BootstrapConfig{SeedTrust: seedPath(trust)}
			require.ErrorIs(t, b.validate(), errSeedTrustNotPublicKey)
			_, err := b.seedTrustKey()
			require.ErrorIs(t, err, errSeedTrustNotPublicKey)
		})
	}

	got, err := BootstrapConfig{SeedTrust: seedPath("\n  " + keyPEM + "\n")}.seedTrustKey()
	require.NoError(t, err, "surrounding whitespace is still accepted")
	require.Equal(t, der, got)
}

// TestBootstrap_RefusesMalformedLeadingBlock checks that a broken PUBLIC KEY
// block ahead of a valid one is refused, not skipped over to the next block.
func TestBootstrap_RefusesMalformedLeadingBlock(t *testing.T) {
	keyPEM, _ := seedTrustPEM(t)
	refused := map[string]string{
		"undecodable body before the key":   "-----BEGIN PUBLIC KEY-----\n!!not base64!!\n-----END PUBLIC KEY-----\n" + keyPEM,
		"mismatched end before the key":     "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END CERTIFICATE-----\n" + keyPEM,
		"unterminated block before the key": "-----BEGIN PUBLIC KEY-----\nAAAA\n" + keyPEM,
		"two valid keys":                    keyPEM + keyPEM,
	}
	for name, trust := range refused {
		t.Run(name, func(t *testing.T) {
			b := BootstrapConfig{Seed: seedPath("/etc/quicbaas/seed.json"), SeedTrust: seedPath(trust)}
			require.ErrorIs(t, b.validate(), errSeedTrustNotPublicKey)
			_, err := b.seedTrustKey()
			require.ErrorIs(t, err, errSeedTrustNotPublicKey)
		})
	}
}

// TestLoader_FileNullOutranksDefaultPin proves a bare seed_trust key in the
// file is a blank pin even when an embedding host set a valid pin as a viper
// default (#3748): viper falls through the null file value to the default,
// which would skip the presence check and let the blank pass.
func TestLoader_FileNullOutranksDefaultPin(t *testing.T) {
	pin, _ := seedTrustPEM(t)
	loader := NewLoader()
	loader.GetViper().SetDefault("bootstrap.seed_trust", pin)
	configFile := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte("bootstrap:\n  seed_trust:\n"), 0o600))

	cfg, err := loader.Load(configFile)
	require.NoError(t, err)
	require.NotNil(t, cfg.Bootstrap.SeedTrust, "the file's blank pin is not masked by the default")
	require.Empty(t, *cfg.Bootstrap.SeedTrust)
	require.ErrorIs(t, cfg.Bootstrap.validate(), errSeedTrustNotPublicKey)

	full := validatableConfig(t)
	full.Bootstrap = cfg.Bootstrap
	require.ErrorIs(t, Validate(full), errSeedTrustNotPublicKey)

	// The default still applies when the file names no pin.
	require.NoError(t, os.WriteFile(configFile, []byte("logging:\n  level: info\n"), 0o600))
	cfg, err = loader.Load(configFile)
	require.NoError(t, err)
	require.NotNil(t, cfg.Bootstrap.SeedTrust)
	require.Equal(t, pin, *cfg.Bootstrap.SeedTrust)
}

// TestLoader_UnsetSeedBindingIsAbsent proves a bootstrap.seed environment
// binding whose variable is unset is no seed (#3748): viper lists a bound
// key whether or not its variable is set, and reading that as presence
// manufactured an empty seed that refused the start.
func TestLoader_UnsetSeedBindingIsAbsent(t *testing.T) {
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED", "")
	require.NoError(t, os.Unsetenv("QUICBAAS_BOOTSTRAP_SEED"))
	loader := NewLoader()
	require.NoError(t, loader.GetViper().BindEnv("bootstrap.seed"))

	configFile := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte("logging:\n  level: info\n"), 0o600))
	cfg, err := loader.Load(configFile)
	require.NoError(t, err)
	require.Nil(t, cfg.Bootstrap.Seed, "an unset binding leaves the seed nil")
	require.NoError(t, cfg.Bootstrap.validate())

	cfg, err = loader.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	require.NoError(t, err)
	require.Nil(t, cfg.Bootstrap.Seed, "an unset binding leaves the seed nil without a file")

	// A set variable is still the seed.
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED", "/etc/quicbaas/seed.json")
	cfg, err = loader.Load(configFile)
	require.NoError(t, err)
	require.NotNil(t, cfg.Bootstrap.Seed)
	require.Equal(t, "/etc/quicbaas/seed.json", *cfg.Bootstrap.Seed)
}

// TestLoader_ReuseMissingFileDropsPreviousSeed proves a Loader reused for a
// missing file does not carry over the seed of the file it read before
// (#3748), while the overrides set on its viper stay.
func TestLoader_ReuseMissingFileDropsPreviousSeed(t *testing.T) {
	pin, _ := seedTrustPEM(t)
	configFile := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte(
		"bootstrap:\n  seed: /etc/quicbaas/seed.json\n  seed_trust: |\n"+indentYAML(pin, "    ")), 0o600))

	loader := NewLoader()
	cfg, err := loader.Load(configFile)
	require.NoError(t, err)
	require.NotNil(t, cfg.Bootstrap.Seed)
	require.NotNil(t, cfg.Bootstrap.SeedTrust)

	loader.GetViper().Set("logging.level", "debug")
	cfg, err = loader.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	require.NoError(t, err)
	require.Nil(t, cfg.Bootstrap.Seed, "the previous file's seed is not carried over")
	require.Nil(t, cfg.Bootstrap.SeedTrust, "the previous file's pin is not carried over")
	require.NoError(t, cfg.Bootstrap.validate())
	require.Equal(t, "debug", cfg.Logging.Level, "an override survives the cleared file layer")
}

// TestLoader_ReuseDiscoveryMissDropsPreviousSeed proves a Loader reused for
// Load("") empties its file layer when the search finds no file (#3752):
// the previous file's seed is not decoded again, while an override stays.
func TestLoader_ReuseDiscoveryMissDropsPreviousSeed(t *testing.T) {
	pin, _ := seedTrustPEM(t)
	configFile := filepath.Join(t.TempDir(), "node.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte(
		"bootstrap:\n  seed: /etc/quicbaas/seed.json\n  seed_trust: |\n"+indentYAML(pin, "    ")), 0o600))

	loader := NewLoader()
	cfg, err := loader.Load(configFile)
	require.NoError(t, err)
	require.NotNil(t, cfg.Bootstrap.Seed)

	// No quicbaas.yaml in the working directory or the home directory.
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	loader.GetViper().Set("logging.level", "debug")
	cfg, err = loader.Load("")
	require.NoError(t, err)
	require.Nil(t, cfg.Bootstrap.Seed, "the previous file's seed is not carried over")
	require.Nil(t, cfg.Bootstrap.SeedTrust, "the previous file's pin is not carried over")
	require.NoError(t, cfg.Bootstrap.validate())
	require.Equal(t, "debug", cfg.Logging.Level, "an override survives the cleared file layer")
}

// TestLoader_BareDottedBootstrapKeys proves a literal top-level
// `bootstrap.seed` or `bootstrap.seed_trust` key with a null value is kept
// present and refused, as the nested form is (#3752).
func TestLoader_BareDottedBootstrapKeys(t *testing.T) {
	cfg := loadSeedYAML(t, "bootstrap.seed:\n")
	require.NotNil(t, cfg.Bootstrap.Seed, "a bare dotted seed is present")
	require.Empty(t, *cfg.Bootstrap.Seed)
	require.Error(t, cfg.Bootstrap.validate())

	cfg = loadSeedYAML(t, "bootstrap.seed_trust:\n")
	require.NotNil(t, cfg.Bootstrap.SeedTrust, "a bare dotted pin is present")
	require.Empty(t, *cfg.Bootstrap.SeedTrust)
	require.ErrorIs(t, cfg.Bootstrap.validate(), errSeedTrustNotPublicKey)
}

// TestLoader_HostOverrideOutranksEnvironment proves the pin an SDK host sets
// through GetViper().Set is the one the Loader returns (#3752): neither the
// environment nor a bare key in the file replaces it.
func TestLoader_HostOverrideOutranksEnvironment(t *testing.T) {
	pin, _ := seedTrustPEM(t)
	other, _ := seedTrustPEM(t)
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED_TRUST", other)
	configFile := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte("bootstrap:\n  seed_trust:\n"), 0o600))

	loader := NewLoader()
	loader.GetViper().Set("bootstrap.seed_trust", pin)
	cfg, err := loader.Load(configFile)
	require.NoError(t, err)
	require.NotNil(t, cfg.Bootstrap.SeedTrust)
	require.Equal(t, pin, *cfg.Bootstrap.SeedTrust, "the host's pin wins")

	require.NoError(t, os.WriteFile(configFile, []byte("bootstrap.seed_trust:\n"), 0o600))
	cfg, err = loader.Load(configFile)
	require.NoError(t, err)
	require.Equal(t, pin, *cfg.Bootstrap.SeedTrust, "the host's pin wins over a bare dotted key")
}
