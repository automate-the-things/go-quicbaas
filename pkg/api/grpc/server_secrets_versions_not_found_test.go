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
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestSecretsServer_ListSecretVersionsOfAMissingSecretIsNotFound drives the
// RPC over the real secrets service and manager.
func TestSecretsServer_ListSecretVersionsOfAMissingSecretIsNotFound(t *testing.T) {
	manager, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend(), AtRestEncrypted: true})
	require.NoError(t, err)
	store := qrdbsdk.NewMemoryKVStore()
	svc, err := service.NewServiceBuilder().
		WithConfig(&service.ServiceConfig{NodeID: 1, RequestTimeout: 5 * time.Second}).
		WithRaftNode(&importRaftNode{}).
		WithSecretsManager(manager).
		WithKVStoreProvider(func(uint64) interface{} { return store }).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, svc.Close()) })
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stderr"})
	require.NoError(t, err)
	srv := NewSecretsServer(svc.Secrets(), log)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	_, err = srv.StoreSecret(ctx, &pb.StoreSecretRequest{Name: "db-password", Data: []byte("v")})
	require.NoError(t, err)
	listed, err := srv.ListSecretVersions(ctx, &pb.ListSecretVersionsRequest{SecretId: "db-password"})
	require.NoError(t, err)
	require.Len(t, listed.Versions, 1)

	resp, err := srv.ListSecretVersions(ctx, &pb.ListSecretVersionsRequest{SecretId: "no-such-secret"})
	require.Nil(t, resp)
	require.Equal(t, codes.NotFound, status.Code(err), "error: %v", err)
}
