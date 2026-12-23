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
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type objectStorageBlock struct {
	Enabled bool          `mapstructure:"enabled"`
	Timeout time.Duration `mapstructure:"timeout"`
	Hosts   []string      `mapstructure:"hosts"`
}

type objectStorageNode struct {
	Bootstrap     block              `mapstructure:"bootstrap"`
	ObjectStorage objectStorageBlock `mapstructure:"object_storage"`
}

func decodeObjectStorage(t *testing.T, content string) (objectStorageNode, error) {
	t.Helper()
	v := fileViper(t, content)
	var n objectStorageNode
	err := Decode(v, &n, &n.Bootstrap.Seed, &n.Bootstrap.SeedTrust)
	return n, err
}

// The words yes, on, no and off, in any case, set a boolean key from the
// environment over the file; a word that is no boolean is still refused.
func TestDecode_BoolWordsFromEnvironment(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{{"yes", true}, {"on", true}, {"YES", true}, {"no", false}, {"off", false}} {
		t.Run(tc.value, func(t *testing.T) {
			file := "object_storage:\n  enabled: false\n"
			if !tc.want {
				file = "object_storage:\n  enabled: true\n"
			}
			t.Setenv("QUICBAAS_OBJECT_STORAGE_ENABLED", tc.value)
			n, err := decodeObjectStorage(t, file)
			require.NoError(t, err)
			require.Equal(t, tc.want, n.ObjectStorage.Enabled)
		})
	}

	t.Run("maybe", func(t *testing.T) {
		t.Setenv("QUICBAAS_OBJECT_STORAGE_ENABLED", "maybe")
		_, err := decodeObjectStorage(t, "object_storage:\n  enabled: false\n")
		require.Error(t, err)
	})
}

// A quoted file value yes or off decodes as a boolean too.
func TestDecode_BoolWordsFromFile(t *testing.T) {
	n, err := decodeObjectStorage(t, "object_storage:\n  enabled: \"yes\"\n")
	require.NoError(t, err)
	require.True(t, n.ObjectStorage.Enabled)

	n, err = decodeObjectStorage(t, "object_storage:\n  enabled: \"off\"\n")
	require.NoError(t, err)
	require.False(t, n.ObjectStorage.Enabled)
}

// The boolean words keep viper's own hooks: a duration and a comma list in
// the environment still decode.
func TestDecode_BoolWordsKeepDurationAndListHooks(t *testing.T) {
	t.Setenv("QUICBAAS_OBJECT_STORAGE_TIMEOUT", "90s")
	t.Setenv("QUICBAAS_OBJECT_STORAGE_HOSTS", "a,b")
	n, err := decodeObjectStorage(t, "object_storage:\n  timeout: 1s\n  hosts: [z]\n")
	require.NoError(t, err)
	require.Equal(t, 90*time.Second, n.ObjectStorage.Timeout)
	require.Equal(t, []string{"a", "b"}, n.ObjectStorage.Hosts)
}
