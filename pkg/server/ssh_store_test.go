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

package server

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

func newSSHStoreTestServer(t *testing.T, dataDir string, xkms config.XKMSConfig) *Server {
	t.Helper()
	return &Server{
		config: &config.Config{Storage: config.StorageConfig{DataDir: dataDir}, XKMS: xkms},
		logger: buildTestLogger(t),
	}
}

func TestBuildSSHClient_RemoteXKMSD(t *testing.T) {
	s := newSSHStoreTestServer(t, t.TempDir(), config.XKMSConfig{URL: " https://xkmsd.example.internal:8443 ", Token: "t"})

	client, err := s.buildSSHClient()
	require.NoError(t, err)
	require.NotNil(t, client)
	require.NoError(t, client.Close())
}

// TestBuildSSHClient_UnsealedNodeFailsClosed proves a node with no barrier
// gets no SSH store.
func TestBuildSSHClient_UnsealedNodeFailsClosed(t *testing.T) {
	s := newSSHStoreTestServer(t, t.TempDir(), config.XKMSConfig{})

	client, err := s.buildSSHClient()
	require.NoError(t, err)
	assert.Nil(t, client, "an unsealed node must have no SSH key store")
}

func TestSSHSealedBackend_NoBarrier(t *testing.T) {
	s := newSSHStoreTestServer(t, "", config.XKMSConfig{})

	backend, err := s.sshSealedBackend()
	assert.Nil(t, backend)
	var notSealed *SSHStoreNotSealedError
	require.ErrorAs(t, err, &notSealed)
}

func TestResolveSSHKeyProvider_UnknownBackend(t *testing.T) {
	provider, err := resolveSSHKeyProvider(context.Background(), "no-such-backend")
	assert.Nil(t, provider)
	require.Error(t, err)
}

func TestSSHStoreErrorMessages(t *testing.T) {
	cause := errors.New("boom")
	tests := []struct {
		name  string
		err   error
		want  string
		cause error
	}{
		{name: "not sealed", err: &SSHStoreNotSealedError{}, want: "not barrier-sealed"},
		{name: "build", err: &SSHStoreBuildError{Op: "sealed storage", Err: cause}, want: "sealed storage: boom", cause: cause},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Contains(t, tt.err.Error(), tt.want)
			if tt.cause != nil {
				assert.ErrorIs(t, tt.err, tt.cause)
			}
		})
	}
}
