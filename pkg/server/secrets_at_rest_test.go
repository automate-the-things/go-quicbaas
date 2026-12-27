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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
)

// stubBarrier answers BarrierStatus with fixed values.
type stubBarrier struct {
	status *qrdbsdk.BarrierStatusInfo
	err    error
}

func (b stubBarrier) BarrierStatus(context.Context) (*qrdbsdk.BarrierStatusInfo, error) {
	return b.status, b.err
}

func TestSecretsAtRestEncrypted(t *testing.T) {
	strategy := func(id string) stubBarrier {
		return stubBarrier{status: &qrdbsdk.BarrierStatusInfo{Strategy: id}}
	}
	tests := []struct {
		name    string
		barrier barrierStatusReader
		want    bool
		wantErr error
	}{
		{name: "no barrier"},
		{name: "status error", barrier: stubBarrier{err: assert.AnError}, wantErr: assert.AnError},
		{name: "nil status", barrier: stubBarrier{}},
		{name: "empty strategy", barrier: strategy("")},
		{name: "strategy none", barrier: strategy(string(qrdbsdk.StrategyNone))},
		{name: "strategy passphrase", barrier: strategy(string(qrdbsdk.StrategyPassphrase)), want: true},
		{name: "another strategy", barrier: strategy("tpm2"), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := secretsAtRestEncrypted(context.Background(), tt.barrier)
			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestNodeBarrier_AbsentIsNil: without a node the barrier is a plain nil and
// not a nil inside an interface. A node that runs without a seal has a barrier
// that says so: go-qrdb gives it service.NewSealDisabledBarrierService, which
// reports strategy none, and that does not count as encryption.
func TestNodeBarrier_AbsentIsNil(t *testing.T) {
	srv := withTempServer(t)
	assert.True(t, srv.nodeBarrier() == nil, "no node")

	withSecretsTestNode(t, srv)
	barrier := srv.nodeBarrier()
	require.NotNil(t, barrier, "a node without a seal")
	status, err := barrier.BarrierStatus(context.Background())
	require.NoError(t, err)
	require.NotNil(t, status)
	assert.Equal(t, string(qrdbsdk.StrategyNone), status.Strategy)

	encrypted, err := secretsAtRestEncrypted(context.Background(), barrier)
	require.NoError(t, err)
	assert.False(t, encrypted, "a node without a seal encrypts nothing")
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

// TestStartSecrets_ConfigCannotClaimASeal: the node runs without a seal, so
// a configuration that says otherwise does not let secrets through.
func TestStartSecrets_ConfigCannotClaimASeal(t *testing.T) {
	srv := withSecretsTestNode(t, withTempServer(t))
	srv.config.Seal.Enabled = true
	srv.config.Seal.Strategy = "passphrase"
	require.NoError(t, srv.startSecrets())

	err := srv.secretsManager.Store(context.Background(), "app/db", map[string][]byte{"password": []byte("v")}, nil)
	require.ErrorIs(t, err, secrets.ErrAtRestEncryptionRequired)
}

// TestStartSecrets_TheNodesSealCounts: the node's barrier encrypts its store,
// so secrets work whatever the configuration says.
func TestStartSecrets_TheNodesSealCounts(t *testing.T) {
	srv := withSealedSecretsTestNode(t)
	srv.config.Seal.Enabled = false
	require.NoError(t, srv.startSecrets())

	ctx := auth.NewSystemContext(context.Background())
	require.NoError(t, srv.secretsManager.Store(ctx, "app/db", map[string][]byte{"password": []byte("v")}, nil))
	data, _, err := srv.secretsManager.Get(ctx, "app/db")
	require.NoError(t, err)
	assert.Equal(t, []byte("v"), data["password"])
}

func TestStartSecrets_WithSealStores(t *testing.T) {
	srv := withSealedSecretsTestNode(t)
	require.NoError(t, srv.startSecrets())

	ctx := auth.NewSystemContext(context.Background())
	require.NoError(t, srv.secretsManager.Store(ctx, "app/db", map[string][]byte{"password": []byte("v")}, nil))
	data, _, err := srv.secretsManager.Get(ctx, "app/db")
	require.NoError(t, err)
	assert.Equal(t, []byte("v"), data["password"])
}
