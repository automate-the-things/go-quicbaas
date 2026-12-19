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
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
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
	v := New()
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

// TestReadInConfig_ReadsOnce proves the bare seed and the values come from
// viper's one read of the configuration (#3753): a configuration piped
// through a file that can be read only once keeps its seed, where a second
// read would see end of file and start the node from defaults.
func TestReadInConfig_ReadsOnce(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads a pipe through /dev/fd")
	}
	for content, want := range map[string]string{
		"bootstrap:\n  seed: /etc/quicbaas/seed.json\n": "/etc/quicbaas/seed.json",
		"bootstrap:\n  seed:\n":                         "",
	} {
		r, w, err := os.Pipe()
		require.NoError(t, err)
		_, err = w.WriteString(content)
		require.NoError(t, err)
		require.NoError(t, w.Close())
		v := New()
		v.SetConfigType("yaml")
		v.SetConfigFile(fmt.Sprintf("/dev/fd/%d", r.Fd()))
		require.NoError(t, v.ReadInConfig())
		require.NoError(t, r.Close())
		n := decodeNode(t, v)
		require.NotNil(t, n.Bootstrap.Seed, "the piped seed is read: %q", content)
		require.Equal(t, want, *n.Bootstrap.Seed)
	}
}

// TestReadInConfig_ConfigTypeWins proves the bare keys are found with the
// format viper decodes, the one SetConfigType selects, not the file's
// extension (#3753): a node.json holding YAML, which the Loader reads as
// YAML, is accepted with and without a bootstrap block.
func TestReadInConfig_ConfigTypeWins(t *testing.T) {
	for _, content := range []string{
		"logging:\n  level: info\n",
		"bootstrap:\n  seed:\n",
	} {
		path := filepath.Join(t.TempDir(), "node.json")
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		v := New()
		v.SetConfigType("yaml")
		v.SetConfigFile(path)
		require.NoError(t, v.ReadInConfig(), "YAML in node.json: %q", content)
		n := decodeNode(t, v)
		if strings.Contains(content, "seed") {
			require.NotNil(t, n.Bootstrap.Seed)
			require.Empty(t, *n.Bootstrap.Seed)
		} else {
			require.Nil(t, n.Bootstrap.Seed)
		}
	}
}

// TestOption_KeepsBareKeyFromReader proves a configuration a host supplies
// through ReadConfig keeps its bare keys too (#3753), in any letter case.
func TestOption_KeepsBareKeyFromReader(t *testing.T) {
	v := New()
	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(strings.NewReader("Bootstrap:\n  Seed:\n")))
	v.SetDefault(SeedKey, "/etc/quicbaas/seed.json")
	n := decodeNode(t, v)
	require.NotNil(t, n.Bootstrap.Seed)
	require.Empty(t, *n.Bootstrap.Seed)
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

// TestConfigLayer_NamesTheFileLayer proves ConfigLayer returns the map a
// ReadConfig installs, which MergeConfigMap merges into and a later read
// replaces, and that SetConfigLayer installs a map viper then reads from
// (#3758). It fails if a viper release renames or retypes its config field.
func TestConfigLayer_NamesTheFileLayer(t *testing.T) {
	v := New()
	v.SetConfigType("yaml")
	require.Empty(t, ConfigLayer(v), "a new viper holds an empty layer")

	require.NoError(t, v.ReadConfig(strings.NewReader("bootstrap:\n  seed:\n")))
	first := ConfigLayer(v)
	require.Equal(t, map[string]any{"bootstrap": map[string]any{"seed": ""}}, first, "the layer holds the blanked map")

	require.NoError(t, v.MergeConfigMap(map[string]any{"logging": map[string]any{"level": "debug"}}))
	require.Contains(t, first, "logging", "a merge writes into the layer")

	require.NoError(t, v.ReadConfig(strings.NewReader("logging:\n  level: info\n")))
	require.NotContains(t, ConfigLayer(v), "bootstrap", "a later read replaces the layer")

	SetConfigLayer(v, first)
	require.Equal(t, "debug", v.GetString("logging.level"), "viper reads the installed layer")
	require.True(t, v.IsSet("bootstrap.seed"))

	SetConfigLayer(v, nil)
	require.Nil(t, ConfigLayer(v))
	require.False(t, v.IsSet("logging.level"), "nil leaves viper with no layer")
}

// TestOverrideLayer_NamesTheSetLayer proves OverrideLayer returns the nested
// map Set writes into, a null included, and that a change to it is what
// viper reads (#3758). It fails if a viper release renames or retypes its
// override field.
func TestOverrideLayer_NamesTheSetLayer(t *testing.T) {
	v := New()
	require.Empty(t, OverrideLayer(v))
	v.Set(SeedKey, nil)
	layer := OverrideLayer(v)
	require.Equal(t, map[string]any{"bootstrap": map[string]any{"seed": nil}}, layer)

	BlankNulls(layer)
	require.True(t, v.IsSet(SeedKey), "a blanked override is a value")
	require.Equal(t, "", v.GetString(SeedKey))
}
