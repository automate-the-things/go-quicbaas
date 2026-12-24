// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package grpc

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// newUnsealedSecretsMock is a secrets service whose node has no seal.
func newUnsealedSecretsMock() *mockSecretsService {
	refusal := func(op string) error {
		return &errors.QBError{Code: errors.ErrPreconditionFailed, Op: op, Err: secrets.ErrAtRestEncryptionRequired}
	}
	return &mockSecretsService{
		storeSecretFunc: func(_ context.Context, _ *service.StoreSecretRequest) (*service.StoreSecretResponse, error) {
			return nil, refusal("Manager.Store")
		},
		getSecretFunc: func(_ context.Context, _ *service.GetSecretRequest) (*service.GetSecretResponse, error) {
			return nil, refusal("Manager.Get")
		},
		watchSecretsByPrefixFunc: func(_ context.Context, _ *service.WatchSecretsRequest) (<-chan *service.SecretChange, error) {
			return nil, refusal("Manager.List")
		},
	}
}

// TestSecretsServer_SealRequired: a secret refused because the node has no
// seal answers FailedPrecondition (gRPC and the Unix socket) with the message
// naming the setting to change.
func TestSecretsServer_SealRequired(t *testing.T) {
	ctx := context.Background()
	srv := newTestSecretsServerForErrors(t, newUnsealedSecretsMock())

	t.Run("StoreSecret", func(t *testing.T) {
		_, err := srv.StoreSecret(ctx, &pb.StoreSecretRequest{Name: "app/db-password", Data: []byte("v")})
		require.Error(t, err)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.Contains(t, status.Convert(err).Message(), "seal.enabled")
	})

	t.Run("GetSecret", func(t *testing.T) {
		_, err := srv.GetSecret(ctx, &pb.GetSecretRequest{SecretId: "app/db-password"})
		require.Error(t, err)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.Contains(t, status.Convert(err).Message(), "seal.enabled")
	})

	t.Run("WatchSecretsByPrefix", func(t *testing.T) {
		err := srv.WatchSecretsByPrefix(&pb.WatchSecretsRequest{Prefix: "app/"}, &stubWatchSecretsStream{ctx: ctx})
		require.Error(t, err)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.Contains(t, status.Convert(err).Message(), "seal.enabled")
	})
}

// TestSecretsServer_SealRequiredOverUnixSocket: the Unix socket serves gRPC,
// so its caller gets the same FailedPrecondition and message.
func TestSecretsServer_SealRequiredOverUnixSocket(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	server := grpc.NewServer()
	pb.RegisterSecretsManagementServer(server, newTestSecretsServerForErrors(t, newUnsealedSecretsMock()))
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		assert.NoError(t, <-served)
	})

	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	client := pb.NewSecretsManagementClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err = client.StoreSecret(ctx, &pb.StoreSecretRequest{Name: "app/db-password", Data: []byte("v")})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "seal.enabled")

	_, err = client.GetSecret(ctx, &pb.GetSecretRequest{SecretId: "app/db-password"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "seal.enabled")
}
