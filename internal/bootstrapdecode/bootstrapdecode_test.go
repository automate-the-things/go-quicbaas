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

package bootstrapdecode

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

type block struct {
	Seed      *string `mapstructure:"seed"`
	SeedTrust *string `mapstructure:"seed_trust"`
}

type node struct {
	Bootstrap block `mapstructure:"bootstrap"`
}

// fileViper returns a viper holding content as its config file layer, set up
// as the Loader and quicbaasd set theirs up for the environment.
func fileViper(t *testing.T, content string) *viper.Viper {
	t.Helper()
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	v := viper.New()
	v.SetEnvPrefix("QUICBAAS")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	v.SetConfigFile(path)
	require.NoError(t, ReadInConfig(v))
	return v
}

func decodeNode(t *testing.T, v *viper.Viper) node {
	t.Helper()
	var n node
	require.NoError(t, Decode(v, &n, &n.Bootstrap.Seed, &n.Bootstrap.SeedTrust))
	return n
}

func TestDecode_BareKeyIsPresent(t *testing.T) {
	n := decodeNode(t, fileViper(t, "bootstrap:\n  seed:\n  seed_trust:\n"))
	require.NotNil(t, n.Bootstrap.Seed)
	require.Empty(t, *n.Bootstrap.Seed)
	require.NotNil(t, n.Bootstrap.SeedTrust)
	require.Empty(t, *n.Bootstrap.SeedTrust)

	n = decodeNode(t, fileViper(t, "logging:\n  level: info\n"))
	require.Nil(t, n.Bootstrap.Seed, "an omitted seed stays absent")
	require.Nil(t, n.Bootstrap.SeedTrust, "an omitted pin stays absent")
}

// TestDecode_SiblingOverrideKeepsBareSeed proves a bare bootstrap.seed in
// the file stays present when bootstrap.seed_trust is set as an override
// (#3742): the override's `bootstrap` map shadows the file's on lookup, so
// presence is read per leaf across the sources.
func TestDecode_SiblingOverrideKeepsBareSeed(t *testing.T) {
	v := fileViper(t, "bootstrap:\n  seed:\n")
	v.Set(SeedTrustKey, "pinned")
	n := decodeNode(t, v)
	require.NotNil(t, n.Bootstrap.Seed, "the file's bare seed is not hidden by the override")
	require.Empty(t, *n.Bootstrap.Seed)
	require.Equal(t, "pinned", *n.Bootstrap.SeedTrust)

	v = fileViper(t, "bootstrap:\n  seed_trust:\n")
	v.Set(SeedKey, "/etc/quicbaas/seed.json")
	n = decodeNode(t, v)
	require.NotNil(t, n.Bootstrap.SeedTrust, "the file's bare pin is not hidden by the override")
	require.Empty(t, *n.Bootstrap.SeedTrust)

	v = fileViper(t, "logging:\n  level: info\n")
	v.Set(SeedTrustKey, "pinned")
	n = decodeNode(t, v)
	require.Nil(t, n.Bootstrap.Seed, "a seed no source names stays absent")
}

// TestDecode_EnvironmentOnlySeed proves a seed and pin supplied only through
// the environment are decoded (#3742): Unmarshal does not enumerate a key
// no other source names, so the decode resolves both keys itself.
func TestDecode_EnvironmentOnlySeed(t *testing.T) {
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED", "/etc/quicbaas/seed.json")
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED_TRUST", "pinned")
	n := decodeNode(t, fileViper(t, "logging:\n  level: info\n"))
	require.NotNil(t, n.Bootstrap.Seed)
	require.Equal(t, "/etc/quicbaas/seed.json", *n.Bootstrap.Seed)
	require.NotNil(t, n.Bootstrap.SeedTrust)
	require.Equal(t, "pinned", *n.Bootstrap.SeedTrust)

	n = decodeNode(t, fileViper(t, "bootstrap:\n  seed: /from/file.json\n"))
	require.Equal(t, "/etc/quicbaas/seed.json", *n.Bootstrap.Seed, "the environment wins over the file")
}

// TestDecode_EmptyEnvironmentIsAbsent proves an empty variable is no seed,
// as viper reads an empty variable as unset.
func TestDecode_EmptyEnvironmentIsAbsent(t *testing.T) {
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED", "")
	n := decodeNode(t, fileViper(t, "logging:\n  level: info\n"))
	require.Nil(t, n.Bootstrap.Seed)
}

// TestDecode_FileNullOutranksDefault proves a bare key in the file is an
// empty value even when a default supplies one (#3748): viper's decoder
// falls through the null file value to the default.
func TestDecode_FileNullOutranksDefault(t *testing.T) {
	v := fileViper(t, "bootstrap:\n  seed:\n  seed_trust:\n")
	v.SetDefault(SeedKey, "/etc/quicbaas/seed.json")
	v.SetDefault(SeedTrustKey, "pinned")
	n := decodeNode(t, v)
	require.NotNil(t, n.Bootstrap.Seed)
	require.Empty(t, *n.Bootstrap.Seed, "the default does not mask the file's blank seed")
	require.NotNil(t, n.Bootstrap.SeedTrust)
	require.Empty(t, *n.Bootstrap.SeedTrust, "the default does not mask the file's blank pin")

	t.Setenv("QUICBAAS_BOOTSTRAP_SEED_TRUST", "from-env")
	n = decodeNode(t, v)
	require.Equal(t, "from-env", *n.Bootstrap.SeedTrust, "the environment still outranks the file")
}

// TestDecode_UnsetBindingIsAbsent proves a key bound to the environment
// whose variable is unset stays nil (#3748): viper lists a bound key whether
// or not its variable is set.
func TestDecode_UnsetBindingIsAbsent(t *testing.T) {
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED", "")
	require.NoError(t, os.Unsetenv("QUICBAAS_BOOTSTRAP_SEED"))
	v := fileViper(t, "logging:\n  level: info\n")
	require.NoError(t, v.BindEnv(SeedKey))
	require.NoError(t, v.BindEnv(SeedTrustKey))
	n := decodeNode(t, v)
	require.Nil(t, n.Bootstrap.Seed, "an unset binding is no seed")
	require.Nil(t, n.Bootstrap.SeedTrust, "an unset binding is no pin")
}

// TestReadInConfig_OneSnapshot proves the key presence and the values come
// from the same read of the file (#3752): a file replaced after viper's own
// read cannot leave the null of one version beside the values of the other.
func TestReadInConfig_OneSnapshot(t *testing.T) {
	swap := func(t *testing.T, content string) {
		t.Helper()
		orig := readFile
		t.Cleanup(func() { readFile = orig })
		readFile = func(string) ([]byte, error) { return []byte(content), nil }
	}

	// Viper reads a seed path, the snapshot a bare seed: the bare seed is
	// kept, so the node refuses to start rather than run unseeded.
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte("bootstrap:\n  seed: /etc/quicbaas/seed.json\n"), 0o600))
	swap(t, "bootstrap:\n  seed:\n")
	v := viper.New()
	v.SetConfigFile(path)
	require.NoError(t, ReadInConfig(v))
	n := decodeNode(t, v)
	require.NotNil(t, n.Bootstrap.Seed)
	require.Empty(t, *n.Bootstrap.Seed, "the snapshot's bare seed is kept")

	// Viper reads a bare seed, the snapshot a seed path: the path is used.
	require.NoError(t, os.WriteFile(path, []byte("bootstrap:\n  seed:\n"), 0o600))
	swap(t, "bootstrap:\n  seed: /etc/quicbaas/seed.json\n")
	v = viper.New()
	v.SetConfigFile(path)
	require.NoError(t, ReadInConfig(v))
	n = decodeNode(t, v)
	require.NotNil(t, n.Bootstrap.Seed)
	require.Equal(t, "/etc/quicbaas/seed.json", *n.Bootstrap.Seed)
}

// TestDecode_BareDottedKeyIsPresent proves a literal top-level
// `bootstrap.seed` or `bootstrap.seed_trust` key with a null value, which
// viper accepts, is kept present like the nested form (#3752).
func TestDecode_BareDottedKeyIsPresent(t *testing.T) {
	n := decodeNode(t, fileViper(t, "bootstrap.seed:\nbootstrap.seed_trust:\n"))
	require.NotNil(t, n.Bootstrap.Seed, "a bare dotted seed is present")
	require.Empty(t, *n.Bootstrap.Seed)
	require.NotNil(t, n.Bootstrap.SeedTrust, "a bare dotted pin is present")
	require.Empty(t, *n.Bootstrap.SeedTrust)

	v := fileViper(t, "bootstrap.seed:\n")
	v.SetDefault(SeedKey, "/etc/quicbaas/seed.json")
	n = decodeNode(t, v)
	require.NotNil(t, n.Bootstrap.Seed)
	require.Empty(t, *n.Bootstrap.Seed, "the default does not mask the bare dotted seed")
	require.Nil(t, n.Bootstrap.SeedTrust)
}

// TestDecode_OverrideOutranksEnvironmentAndFile proves the decode keeps
// viper's precedence (#3752): a key an embedding host sets with Set wins
// over the environment and over a bare key in the file.
func TestDecode_OverrideOutranksEnvironmentAndFile(t *testing.T) {
	t.Setenv("QUICBAAS_BOOTSTRAP_SEED_TRUST", "from-env")
	v := fileViper(t, "bootstrap:\n  seed:\n  seed_trust: from-file\n")
	v.Set(SeedTrustKey, "from-host")
	v.Set(SeedKey, "/from/host.json")
	n := decodeNode(t, v)
	require.Equal(t, "from-host", *n.Bootstrap.SeedTrust, "the override wins over the environment")
	require.Equal(t, "/from/host.json", *n.Bootstrap.Seed, "the override wins over the file's bare seed")

	v = fileViper(t, "bootstrap.seed_trust:\n")
	v.Set(SeedTrustKey, "from-host")
	n = decodeNode(t, v)
	require.Equal(t, "from-host", *n.Bootstrap.SeedTrust, "the override wins over a bare dotted key")
}


// A changed bound flag outranks the file's bare key; an unchanged one
// does not mask it with its default.
func TestDecode_ChangedFlagOutranksFile(t *testing.T) {
	for _, content := range []string{"bootstrap:\n  seed:\n  seed_trust:\n", "bootstrap.seed:\nbootstrap.seed_trust:\n"} {
		flags := pflag.NewFlagSet("node", pflag.ContinueOnError)
		flags.String("seed", "/flag/default.json", "")
		flags.String("seed-trust", "flag-default", "")
		require.NoError(t, flags.Parse([]string{"--seed-trust", "from-flag"}))
		v := fileViper(t, content)
		require.NoError(t, v.BindPFlag(SeedKey, flags.Lookup("seed")))
		require.NoError(t, v.BindPFlag(SeedTrustKey, flags.Lookup("seed-trust")))
		n := decodeNode(t, v)
		require.NotNil(t, n.Bootstrap.SeedTrust)
		require.Equal(t, "from-flag", *n.Bootstrap.SeedTrust, "the changed flag wins over the file")
		require.NotNil(t, n.Bootstrap.Seed)
		require.Empty(t, *n.Bootstrap.Seed, "an unchanged flag's default does not mask the file's bare seed")
	}
}

// TestConfigPackage_PublishesNoDecode proves the shared decode is not part of
// pkg/config's exported API (#3742): the seed row asks for no general
// decoding function, so it lives in this internal package.
func TestConfigPackage_PublishesNoDecode(t *testing.T) {
	fset := token.NewFileSet()
	dir := filepath.Join("..", "..", "pkg", "config")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			require.NotEqual(t, "Decode", fn.Name.Name, "pkg/config exports no Decode (%s)", name)
		}
	}
}
