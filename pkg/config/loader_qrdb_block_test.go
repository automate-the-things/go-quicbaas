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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The qrdb: block still loads: its removal is the separate #1617 change,
// with a release note, so a deployment that carries it keeps starting.
func TestLoad_AcceptsTheQRDBBlock(t *testing.T) {
	t.Run("block present", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "quicbaas.yaml")
		require.NoError(t, os.WriteFile(path, []byte("qrdb:\n  transport: embedded\n"), 0o600))

		cfg, err := NewLoader().Load(path)
		require.NoError(t, err)
		assert.Equal(t, QRDBTransportEmbedded, cfg.QRDB.Transport)
		assert.True(t, cfg.QRDB.IsEmbedded())
	})

	t.Run("block absent defaults to embedded", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "quicbaas.yaml")
		require.NoError(t, os.WriteFile(path, []byte("databases:\n  max_per_tenant: 7\n"), 0o600))

		cfg, err := NewLoader().Load(path)
		require.NoError(t, err)
		assert.Equal(t, QRDBTransportEmbedded, cfg.QRDB.Transport)
	})
}
