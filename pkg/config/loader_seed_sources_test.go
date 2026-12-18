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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/afero"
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

// TestLoader_EnvironmentOnlySeed proves the Loader decodes a seed and pin
// supplied only through the environment (#3742), with a file that omits the
// bootstrap block, with a missing file and with no file, and Validate
// refuses the seed: a node cannot start without applying it.
func TestLoader_EnvironmentOnlySeed(t *testing.T) {
	keyPEM, _ := seedTrustPEM(t)
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED", "/etc/quicbaas/seed.json")
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED_TRUST", keyPEM)
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())

	omitting := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(omitting, []byte("logging:\n  level: info\n"), 0o600))
	for name, path := range map[string]string{
		"file omits the block": omitting,
		"missing file":         filepath.Join(t.TempDir(), "missing.yaml"),
		"no file":              "",
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := NewLoader().Load(path)
			require.NoError(t, err)
			require.Equal(t, seedPath("/etc/quicbaas/seed.json"), cfg.Bootstrap.Seed)
			require.NotNil(t, cfg.Bootstrap.SeedTrust)
			require.Equal(t, keyPEM, *cfg.Bootstrap.SeedTrust)

			full := validatableConfig(t)
			full.Bootstrap = cfg.Bootstrap
			require.ErrorIs(t, Validate(full), errSeedNotApplied)
		})
	}
}

// TestLoader_KeepsHostSuppliedFileLayer proves a Load that finds no file
// keeps the configuration a host put in the file layer through GetViper
// (#3753), its seed and storage settings included, and still drops the
// settings of a file an earlier Load read.
func TestLoader_KeepsHostSuppliedFileLayer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	for name, path := range map[string]string{
		"no file":      "",
		"missing file": filepath.Join(t.TempDir(), "missing.yaml"),
	} {
		t.Run(name, func(t *testing.T) {
			l := NewLoader()
			require.NoError(t, l.GetViper().MergeConfigMap(map[string]any{
				"bootstrap": map[string]any{"seed": "/etc/quicbaas/seed.json"},
				"storage":   map[string]any{"data_dir": "/srv/quicbaas"},
			}))
			cfg, err := l.Load(path)
			require.NoError(t, err)
			require.Equal(t, seedPath("/etc/quicbaas/seed.json"), cfg.Bootstrap.Seed, "the host's seed is kept")
			require.Equal(t, "/srv/quicbaas", cfg.Storage.DataDir, "the host's storage is kept")

			read := filepath.Join(t.TempDir(), "quicbaas.yaml")
			require.NoError(t, os.WriteFile(read, []byte("bootstrap:\n  seed: /from/file.json\n"), 0o600))
			l = NewLoader()
			cfg, err = l.Load(read)
			require.NoError(t, err)
			require.Equal(t, seedPath("/from/file.json"), cfg.Bootstrap.Seed)
			cfg, err = l.Load(path)
			require.NoError(t, err)
			require.Nil(t, cfg.Bootstrap.Seed, "the earlier Load's file is dropped")
		})
	}
}

// TestLoader_YAMLInJSONNamedFile proves the Loader, which reads YAML, accepts
// a node.json holding YAML with and without a bare seed (#3753): the bare
// keys are found with the format the Loader decodes, not the extension.
func TestLoader_YAMLInJSONNamedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.json")
	require.NoError(t, os.WriteFile(path, []byte("logging:\n  level: info\n"), 0o600))
	cfg, err := NewLoader().Load(path)
	require.NoError(t, err)
	require.Nil(t, cfg.Bootstrap.Seed)

	require.NoError(t, os.WriteFile(path, []byte("bootstrap:\n  seed:\n"), 0o600))
	cfg, err = NewLoader().Load(path)
	require.NoError(t, err)
	require.NotNil(t, cfg.Bootstrap.Seed, "the bare seed is kept")
	require.Empty(t, *cfg.Bootstrap.Seed)
}

// TestLoader_SaveToFileRefusesNonPublicKeyPin proves SaveToFile checks the
// bootstrap.seed_trust pin before it writes (#3758): a signing private key
// supplied as the pin is refused and the group-readable node config it would
// overwrite keeps its bytes, while a public-key pin is saved.
func TestLoader_SaveToFileRefusesNonPublicKeyPin(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	private := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))

	path := filepath.Join(t.TempDir(), "node.yaml")
	original := []byte("logging:\n  level: info\n")
	require.NoError(t, os.WriteFile(path, original, 0o600))
	require.NoError(t, os.Chmod(path, 0o640))

	cfg := Default()
	cfg.Bootstrap.SeedTrust = &private
	require.Error(t, NewLoader().SaveToFile(cfg, path))
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, original, got, "the refused pin leaves the destination untouched")

	keyPEM, _ := seedTrustPEM(t)
	cfg.Bootstrap.SeedTrust = &keyPEM
	require.NoError(t, NewLoader().SaveToFile(cfg, path))
	loaded, err := NewLoader().Load(path)
	require.NoError(t, err)
	require.NotNil(t, loaded.Bootstrap.SeedTrust)
	require.Equal(t, keyPEM, *loaded.Bootstrap.SeedTrust)
}

// TestLoader_ExplicitPathReadsHostFilesystem proves an explicit config path
// is read through the filesystem a host set with GetViper().SetFs (#3758): a
// seeded file that exists only there is read, its seed refused by Validate
// as not applied, and a path missing from that filesystem still falls back
// to defaults.
func TestLoader_ExplicitPathReadsHostFilesystem(t *testing.T) {
	keyPEM, _ := seedTrustPEM(t)
	memFs := afero.NewMemMapFs()
	path := filepath.Join(t.TempDir(), "only-in-host-fs.yaml")
	content := "bootstrap:\n  seed: /etc/quicbaas/seed.json\n  seed_trust: |\n" + indentYAML(keyPEM, "    ")
	require.NoError(t, afero.WriteFile(memFs, path, []byte(content), 0o600))
	_, statErr := os.Stat(path)
	require.True(t, os.IsNotExist(statErr), "the file exists only in the host's filesystem")

	l := NewLoader()
	l.GetViper().SetFs(memFs)
	cfg, err := l.Load(path)
	require.NoError(t, err)
	require.Equal(t, seedPath("/etc/quicbaas/seed.json"), cfg.Bootstrap.Seed, "the seed is read from the host's filesystem")
	full := validatableConfig(t)
	full.Bootstrap = cfg.Bootstrap
	require.ErrorIs(t, Validate(full), errSeedNotApplied)

	l = NewLoader()
	l.GetViper().SetFs(memFs)
	cfg, err = l.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	require.NoError(t, err)
	require.Nil(t, cfg.Bootstrap.Seed, "a path missing from the host's filesystem is defaults")
}

// TestLoader_ReusedLoaderKeepsHostSeedAfterFileLoad proves one Loader that
// read a file, then had its file layer updated by the host through
// GetViper, keeps the host's seed on a Load that finds no file (#3758),
// while the settings only the file held are dropped.
func TestLoader_ReusedLoaderKeepsHostSeedAfterFileLoad(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	read := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(read, []byte(
		"bootstrap:\n  seed: /from/file.json\nstorage:\n  data_dir: /from/file\n"), 0o600))
	hostUpdates := map[string]func(t *testing.T, l *Loader){
		"ReadConfig replaces the layer": func(t *testing.T, l *Loader) {
			require.NoError(t, l.GetViper().ReadConfig(strings.NewReader("bootstrap:\n  seed: /from/host.json\n")))
		},
		"MergeConfigMap adds a seed": func(t *testing.T, l *Loader) {
			require.NoError(t, l.GetViper().MergeConfigMap(map[string]any{
				"bootstrap": map[string]any{"seed": "/from/host.json"},
			}))
		},
	}
	for update, apply := range hostUpdates {
		for name, missing := range map[string]string{
			"no file":      "",
			"missing file": filepath.Join(t.TempDir(), "missing.yaml"),
		} {
			t.Run(update+"/"+name, func(t *testing.T) {
				l := NewLoader()
				cfg, err := l.Load(read)
				require.NoError(t, err)
				require.Equal(t, seedPath("/from/file.json"), cfg.Bootstrap.Seed)

				apply(t, l)
				cfg, err = l.Load(missing)
				require.NoError(t, err)
				require.Equal(t, seedPath("/from/host.json"), cfg.Bootstrap.Seed, "the host's seed is kept")
				require.NotEqual(t, "/from/file", cfg.Storage.DataDir, "the file's settings are dropped")
			})
		}
	}
}

// TestLoader_HostMergedNullBootstrapKeyIsPresent proves a null
// bootstrap.seed or bootstrap.seed_trust a host merges through
// GetViper().MergeConfigMap reads as the blank a bare key in a file reads as
// (#3758), in the nested and the dotted key form and over a default, so
// Validate refuses it as the equivalent YAML file is refused.
func TestLoader_HostMergedNullBootstrapKeyIsPresent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	keyPEM, _ := seedTrustPEM(t)
	for _, key := range []string{"seed", "seed_trust"} {
		for form, merged := range map[string]map[string]any{
			"nested": {"bootstrap": map[string]any{key: nil}},
			"dotted": {"bootstrap." + key: nil},
		} {
			for name, path := range map[string]string{
				"no file":      "",
				"missing file": filepath.Join(t.TempDir(), "missing.yaml"),
			} {
				t.Run(key+"/"+form+"/"+name, func(t *testing.T) {
					l := NewLoader()
					l.GetViper().SetDefault("bootstrap."+key, "/from/default")
					require.NoError(t, l.GetViper().MergeConfigMap(merged))
					cfg, err := l.Load(path)
					require.NoError(t, err)
					field := cfg.Bootstrap.Seed
					if key == "seed_trust" {
						field = cfg.Bootstrap.SeedTrust
					}
					require.NotNil(t, field, "the merged null is present")
					require.Empty(t, *field, "the merged null outranks the default")

					full := validatableConfig(t)
					full.Bootstrap = cfg.Bootstrap
					if key == "seed" {
						full.Bootstrap.SeedTrust = &keyPEM
						require.ErrorIs(t, Validate(full), errSeedBlank)
					} else {
						require.ErrorIs(t, Validate(full), errSeedTrustNotPublicKey)
					}
				})
			}
		}
	}
}
