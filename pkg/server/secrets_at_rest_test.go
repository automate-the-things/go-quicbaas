//go:build !integration

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//   See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//   Contact licensing@automatethethings.com for commercial licensing options.

package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
)

func TestSecretsAtRestEncrypted(t *testing.T) {
	tests := []struct {
		name     string
		enabled  bool
		strategy string
		want     bool
	}{
		{"seal off", false, "passphrase", false},
		{"seal on with passphrase", true, "passphrase", true},
		{"seal on with default strategy", true, "", true},
		{"seal on with strategy none", true, "none", false},
		{"seal off with strategy none", false, "none", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := createTestConfig(t)
			cfg.Seal.Enabled = tt.enabled
			cfg.Seal.Strategy = tt.strategy
			got, err := secretsAtRestEncrypted(cfg)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestStartSecrets_WithoutSealRefuses(t *testing.T) {
	srv := withSecretsTestNode(t, withTempServer(t))
	srv.config.Seal.Enabled = false
	require.NoError(t, srv.startSecrets())

	ctx := context.Background()
	err := srv.secretsManager.Store(ctx, "app/db", map[string][]byte{"password": []byte("v")}, nil)
	require.ErrorIs(t, err, secrets.ErrAtRestEncryptionRequired)

	_, _, err = srv.secretsManager.Get(ctx, "app/db")
	require.ErrorIs(t, err, secrets.ErrAtRestEncryptionRequired)
}

func TestStartSecrets_WithSealStores(t *testing.T) {
	srv := withSecretsTestNode(t, withTempServer(t))
	srv.config.Seal.Enabled = true
	srv.config.Seal.Strategy = "passphrase"
	require.NoError(t, srv.startSecrets())

	ctx := context.Background()
	require.NoError(t, srv.secretsManager.Store(ctx, "app/db", map[string][]byte{"password": []byte("v")}, nil))
	data, _, err := srv.secretsManager.Get(ctx, "app/db")
	require.NoError(t, err)
	assert.Equal(t, []byte("v"), data["password"])
}
