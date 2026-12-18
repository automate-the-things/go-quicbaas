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
	require.NoError(t, v.ReadInConfig())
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
