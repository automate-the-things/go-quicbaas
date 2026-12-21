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
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// go-qrdb under go-quicbaas is embedded only (#1648). The old qrdb: block,
// which offered network transports to a remote go-qrdb, is refused by name
// so a deployment that still carries it learns the setting is gone.
func TestLoad_RefusesTheQRDBBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	body := "qrdb:\n  transport: grpc\n  address: qrdb.internal:50051\n  tls_enabled: true\n"
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	_, err := NewLoader().Load(path)
	require.Error(t, err)
	var removed *RemovedKeyError
	require.True(t, errors.As(err, &removed), "%v", err)
	assert.Equal(t, "qrdb", removed.Key)
	assert.True(t, errors.Is(err, ErrRemovedKey))
	assert.Contains(t, err.Error(), "embedded only")
}

// A qrdb: block that names the embedded transport, the only one there
// ever was under go-quicbaas, is refused by name too: the setting is gone,
// not ignored.
func TestLoad_RefusesTheEmbeddedQRDBBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte("qrdb:\n  transport: embedded\n"), 0o600))

	_, err := NewLoader().Load(path)
	require.Error(t, err)
	var removed *RemovedKeyError
	require.True(t, errors.As(err, &removed), "%v", err)
	assert.Equal(t, "qrdb", removed.Key)
	assert.True(t, errors.Is(err, ErrRemovedKey))
}

// A configuration without the qrdb: block loads.
func TestLoad_AcceptsAConfigWithoutTheQRDBBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	body := "databases:\n  max_per_tenant: 7\n"
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	cfg, err := NewLoader().Load(path)
	require.NoError(t, err)
	assert.Equal(t, 7, cfg.Databases.MaxPerTenant)
}

// The environment set the old qrdb: settings one variable each
// (QUICBAAS_QRDB_TRANSPORT for qrdb.transport). IsSet on the qrdb block
// never saw them, so a deployment that still exported one loaded with the
// setting silently ignored while the changelog said it was removed. Every
// variable under the block is refused by name now, an empty one included,
// whether or not a config file is found.
func TestLoad_RefusesAQRDBVariable(t *testing.T) {
	for _, tc := range []struct{ name, value string }{
		{"QUICBAAS_QRDB_TRANSPORT", "grpc"},
		{"QUICBAAS_QRDB_ADDRESS", "qrdb.internal:50051"},
		{"QUICBAAS_QRDB_UNIX_SOCKET_PATH", "/run/qrdb.sock"},
		{"QUICBAAS_QRDB_TLS_ENABLED", "true"},
		{"QUICBAAS_QRDB_TRANSPORT", ""},
	} {
		for _, file := range []string{"present", "missing"} {
			t.Run(tc.name+"="+tc.value+"/"+file, func(t *testing.T) {
				t.Setenv(tc.name, tc.value)
				path := filepath.Join(t.TempDir(), "quicbaas.yaml")
				if file == "present" {
					require.NoError(t, os.WriteFile(path, []byte("databases:\n  max_per_tenant: 7\n"), 0o600))
				}

				_, err := NewLoader().Load(path)
				require.Error(t, err)
				var removed *RemovedKeyError
				require.True(t, errors.As(err, &removed), "%v", err)
				assert.Equal(t, "qrdb", removed.Key)
				assert.Equal(t, tc.name, removed.Variable)
				assert.True(t, errors.Is(err, ErrRemovedKey))
				assert.Contains(t, err.Error(), tc.name)
				assert.Contains(t, err.Error(), "embedded only")
			})
		}
	}
}

// With two qrdb variables set, the refusal names the first in name order,
// so the same environment always gets the same error.
func TestLoad_QRDBVariableRefusalIsDeterministic(t *testing.T) {
	t.Setenv("QUICBAAS_QRDB_TRANSPORT", "grpc")
	t.Setenv("QUICBAAS_QRDB_ADDRESS", "qrdb.internal:50051")
	for i := 0; i < 5; i++ {
		_, err := NewLoader().Load(filepath.Join(t.TempDir(), "absent.yaml"))
		var removed *RemovedKeyError
		require.True(t, errors.As(err, &removed), "%v", err)
		assert.Equal(t, "QUICBAAS_QRDB_ADDRESS", removed.Variable)
	}
}

// Only variables under the block are refused: one whose name merely starts
// with the same letters belongs to some other key and loads.
func TestLoad_AcceptsAVariableOutsideTheQRDBBlock(t *testing.T) {
	t.Setenv("QUICBAAS_QRDBX_TRANSPORT", "grpc")
	_, err := NewLoader().Load(filepath.Join(t.TempDir(), "absent.yaml"))
	require.NoError(t, err)
}

// Every removed block is a removed key, so its refusal has a replacement
// to name.
func TestRemovedEnvBlocksAreRemovedKeys(t *testing.T) {
	require.NotEmpty(t, RemovedEnvBlocks)
	for _, key := range RemovedEnvBlocks {
		_, ok := RemovedKeys[key]
		assert.True(t, ok, "removed env block %q is not in RemovedKeys", key)
	}
}
