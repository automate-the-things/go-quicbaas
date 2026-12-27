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
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The key that encrypts a backend's objects is set by the node's own code
// only: no spelling of it in decoded configuration sets or clears it.
func TestStorageBackendConfig_EncryptionKeyIsNotDecoded(t *testing.T) {
	cfg := &StorageBackendConfig{}
	assert.Empty(t, cfg.EncryptionKey())
	cfg.SetEncryptionKey("k")

	v := viper.New()
	require.NoError(t, v.MergeConfigMap(map[string]any{
		"type":           "local",
		"encryptionKey":  "other",
		"encryptionkey":  "other",
		"encryption_key": "other",
		"-":              "other",
	}))
	require.NoError(t, v.Unmarshal(cfg))
	assert.Equal(t, "local", cfg.Type)
	assert.Equal(t, "k", cfg.EncryptionKey())
}
