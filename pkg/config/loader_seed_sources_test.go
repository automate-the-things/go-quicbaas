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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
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

// bootstrapField returns the Config field of a bootstrap key, seed or
// seed_trust.
func bootstrapField(cfg *Config, key string) *string {
	if key == "seed_trust" {
		return cfg.Bootstrap.SeedTrust
	}
	return cfg.Bootstrap.Seed
}

// requireBlankRefused asserts the bootstrap key of cfg is present and blank,
// and that Validate refuses it.
func requireBlankRefused(t *testing.T, cfg *Config, key, keyPEM string) {
	t.Helper()
	field := bootstrapField(cfg, key)
	require.NotNil(t, field, "the null key is present")
	require.Empty(t, *field, "the null key is blank")
	full := validatableConfig(t)
	full.Bootstrap = cfg.Bootstrap
	if key == "seed" {
		full.Bootstrap.SeedTrust = &keyPEM
		require.ErrorIs(t, Validate(full), errSeedBlank)
		return
	}
	require.ErrorIs(t, Validate(full), errSeedTrustNotPublicKey)
}

// TestLoader_HostNullMergedAfterMissIsPresent proves a null bootstrap key a
// host merges after a Load that found no file is still blanked by the next
// Load that finds none (#3758 review, loader.go:54): each Load blanks the
// host's layer as it finds it, whatever ran before.
func TestLoader_HostNullMergedAfterMissIsPresent(t *testing.T) {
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
					cfg, err := l.Load(path)
					require.NoError(t, err)
					require.Nil(t, bootstrapField(cfg, key))

					require.NoError(t, l.GetViper().MergeConfigMap(merged))
					cfg, err = l.Load(path)
					require.NoError(t, err)
					requireBlankRefused(t, cfg, key, keyPEM)
				})
			}
		}
	}
}

// TestLoader_HostSetNullSeedIsPresent proves a host's
// GetViper().Set(key, nil) is a present, blank key (#3758 review,
// loader.go:72): viper's lookup passes over a null override, so without the
// blanking a file's or a default's valid value would be decoded instead and
// pass Validate.
func TestLoader_HostSetNullSeedIsPresent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	keyPEM, _ := seedTrustPEM(t)
	values := map[string]string{"seed": "/from/lower.json", "seed_trust": keyPEM}
	for _, key := range []string{"seed", "seed_trust"} {
		t.Run(key+"/over a file", func(t *testing.T) {
			data, err := yaml.Marshal(map[string]any{"bootstrap": map[string]any{key: values[key]}})
			require.NoError(t, err)
			path := filepath.Join(t.TempDir(), "quicbaas.yaml")
			require.NoError(t, os.WriteFile(path, data, 0o600))
			l := NewLoader()
			l.GetViper().Set("bootstrap."+key, nil)
			cfg, err := l.Load(path)
			require.NoError(t, err)
			requireBlankRefused(t, cfg, key, keyPEM)
		})
		t.Run(key+"/over a default", func(t *testing.T) {
			l := NewLoader()
			l.GetViper().SetDefault("bootstrap."+key, values[key])
			l.GetViper().Set("bootstrap."+key, nil)
			cfg, err := l.Load("")
			require.NoError(t, err)
			requireBlankRefused(t, cfg, key, keyPEM)
		})
	}
}

// TestLoader_HostSeedEqualToFileSurvivesMiss proves a seed a host merges
// with the value a file it read held survives a Load that finds no file
// (#3758 review, loader.go:116), while the file's other settings do not.
func TestLoader_HostSeedEqualToFileSurvivesMiss(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	read := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(read, []byte(
		"bootstrap:\n  seed: /same.json\nstorage:\n  data_dir: /from/file\n"), 0o600))
	merges := map[string]func(t *testing.T, l *Loader){
		"MergeConfigMap": func(t *testing.T, l *Loader) {
			require.NoError(t, l.GetViper().MergeConfigMap(map[string]any{
				"bootstrap": map[string]any{"seed": "/same.json"},
			}))
		},
		"MergeConfig": func(t *testing.T, l *Loader) {
			require.NoError(t, l.GetViper().MergeConfig(strings.NewReader("bootstrap:\n  seed: /same.json\n")))
		},
	}
	for merge, apply := range merges {
		for name, missing := range map[string]string{
			"no file":      "",
			"missing file": filepath.Join(t.TempDir(), "missing.yaml"),
		} {
			t.Run(merge+"/"+name, func(t *testing.T) {
				l := NewLoader()
				cfg, err := l.Load(read)
				require.NoError(t, err)
				require.Equal(t, seedPath("/same.json"), cfg.Bootstrap.Seed)
				require.Equal(t, "/from/file", cfg.Storage.DataDir)

				apply(t, l)
				cfg, err = l.Load(missing)
				require.NoError(t, err)
				require.Equal(t, seedPath("/same.json"), cfg.Bootstrap.Seed, "the host's equal seed is kept")
				require.NotEqual(t, "/from/file", cfg.Storage.DataDir, "the file's settings are dropped")
			})
		}
	}
}

// TestLoader_HostMergeOutranksFile proves a seed a host merges before a Load
// that reads a file is the one decoded, over the file's, as a merge after a
// read is in viper; that the file's other settings are decoded; and that
// the file's settings are not left in viper's layer after the Load.
func TestLoader_HostMergeOutranksFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	read := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(read, []byte(
		"bootstrap:\n  seed: /from/file.json\nstorage:\n  data_dir: /from/file\n"), 0o600))
	l := NewLoader()
	require.NoError(t, l.GetViper().MergeConfigMap(map[string]any{
		"bootstrap": map[string]any{"seed": "/from/host.json"},
	}))
	cfg, err := l.Load(read)
	require.NoError(t, err)
	require.Equal(t, seedPath("/from/host.json"), cfg.Bootstrap.Seed, "the host's merge outranks the file")
	require.Equal(t, "/from/file", cfg.Storage.DataDir, "the file's other settings are decoded")

	require.Equal(t, "/from/host.json", l.GetViper().GetString("bootstrap.seed"), "the host's layer is put back")
	require.Empty(t, l.GetViper().GetString("storage.data_dir"), "the file's settings are not left in the layer")
}

// TestLoader_CopiedLoaderLoads proves a value copy of a Loader, which shares
// its viper, loads a file, and the original after it, in turn (#3758
// review, loader.go:58): neither panics and each reads its own file.
func TestLoader_CopiedLoaderLoads(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.yaml")
	second := filepath.Join(dir, "second.yaml")
	require.NoError(t, os.WriteFile(first, []byte("bootstrap:\n  seed: /first.json\n"), 0o600))
	require.NoError(t, os.WriteFile(second, []byte("bootstrap:\n  seed: /second.json\n"), 0o600))

	loader := NewLoader()
	copied := *loader
	for i, step := range []struct {
		l    *Loader
		path string
		want string
	}{
		{&copied, first, "/first.json"},
		{loader, second, "/second.json"},
		{&copied, second, "/second.json"},
		{loader, first, "/first.json"},
	} {
		cfg, err := step.l.Load(step.path)
		require.NoError(t, err, "step %d", i)
		require.Equal(t, seedPath(step.want), cfg.Bootstrap.Seed, "step %d", i)
	}
}

// TestNewLoader_SetsNoConfigType proves a host reads a TOML file through
// GetViper before the first Load with the decoder its extension selects
// (#3758 review, loader.go:158), and that Load still reads YAML after it.
func TestNewLoader_SetsNoConfigType(t *testing.T) {
	dir := t.TempDir()
	host := filepath.Join(dir, "host.toml")
	require.NoError(t, os.WriteFile(host, []byte("[bootstrap]\nseed = \"/from/toml.json\"\n"), 0o600))
	node := filepath.Join(dir, "quicbaas.yaml")
	require.NoError(t, os.WriteFile(node, []byte("storage:\n  data_dir: /from/yaml\n"), 0o600))

	l := NewLoader()
	l.GetViper().SetConfigFile(host)
	require.NoError(t, l.GetViper().ReadInConfig(), "the TOML file is read as TOML")
	require.Equal(t, "/from/toml.json", l.GetViper().GetString("bootstrap.seed"))

	cfg, err := l.Load(node)
	require.NoError(t, err)
	require.Equal(t, "/from/yaml", cfg.Storage.DataDir, "Load reads its file as YAML")
	require.Equal(t, seedPath("/from/toml.json"), cfg.Bootstrap.Seed, "the host's layer is merged over the file")
}

// TestLoader_HostReadsRetainNoDecodedMaps proves the configurations a host
// reads through GetViper().ReadConfig between Loads are not kept reachable
// from the Loader (#3758 review, loader.go:154): after many reads of a large
// configuration the live heap grows by about one of them, the layer viper
// holds, not by every one read.
func TestLoader_HostReadsRetainNoDecodedMaps(t *testing.T) {
	var b strings.Builder
	b.WriteString("host:\n")
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&b, "  key_%d: value_of_key_number_%d\n", i, i)
	}
	data := b.String()

	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	l := NewLoader()
	_, err := l.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	require.NoError(t, err)
	l.GetViper().SetConfigType("yaml")

	base := heap()
	require.NoError(t, l.GetViper().ReadConfig(strings.NewReader(data)))
	one := int64(heap()) - int64(base)
	require.Positive(t, one, "the layer viper holds is live")
	const reads = 40
	for i := 0; i < reads; i++ {
		require.NoError(t, l.GetViper().ReadConfig(strings.NewReader(data)))
	}
	grown := int64(heap()) - int64(base)
	require.Less(t, grown, 4*one+(1<<20), "one decoded configuration (%d bytes) is retained, not %d", one, reads)
	runtime.KeepAlive(l)
}

// TestLoader_SaveToFileRefusesNilConfig proves SaveToFile refuses a nil
// Config with a NilConfigError, without a panic, and creates no file (#3758
// review, loader.go:529).
func TestLoader_SaveToFileRefusesNilConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	err := NewLoader().SaveToFile(nil, path)
	var nilConfig *api.NilConfigError
	require.True(t, errors.As(err, &nilConfig), "got %v", err)
	require.NoFileExists(t, path)
}
