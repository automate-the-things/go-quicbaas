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

package grpc

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// A retention-only edit read and written back through the gRPC client, over
// TCP-style gRPC and over a Unix socket, leaves the stored rotation deadline
// exactly as the service scheduled it, nanoseconds included (finding 5 of
// #3126): the service schedules deadlines to the nanosecond, so a
// whole-second wire would move the deadline on every such edit.
func TestSecretRotationPolicy_ReadModifyWriteKeepsTheDeadline(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "qbrot")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	dialers := map[string]func(t *testing.T, srv *grpc.Server) *grpc.ClientConn{
		"grpc": func(t *testing.T, srv *grpc.Server) *grpc.ClientConn {
			lis := bufconn.Listen(secretsBufSize)
			go func() { _ = srv.Serve(lis) }()
			conn, err := grpc.NewClient("passthrough:///bufnet",
				grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
				grpc.WithTransportCredentials(insecure.NewCredentials()))
			require.NoError(t, err)
			return conn
		},
		"unix": func(t *testing.T, srv *grpc.Server) *grpc.ClientConn {
			sock := filepath.Join(dir, "s.sock")
			lis, err := net.Listen("unix", sock)
			require.NoError(t, err)
			go func() { _ = srv.Serve(lis) }()
			conn, err := grpc.NewClient("unix://"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()))
			require.NoError(t, err)
			return conn
		},
	}
	for name, dial := range dialers {
		t.Run(name, func(t *testing.T) {
			deadline := time.Date(2031, 5, 6, 7, 8, 9, 123456789, time.UTC)
			var mu sync.Mutex
			stored := &service.SecretRotationPolicy{
				Enabled: true, Interval: 2 * time.Hour, NextRotation: deadline, RetainVersions: 3,
			}
			svc := &mockSecretsService{
				getRotationPolicyFunc: func(_ context.Context, req *service.GetRotationPolicyRequest) (*service.GetRotationPolicyResponse, error) {
					mu.Lock()
					defer mu.Unlock()
					p := *stored
					return &service.GetRotationPolicyResponse{SecretID: req.SecretID, Policy: &p}, nil
				},
				setRotationPolicyFunc: func(_ context.Context, req *service.SetRotationPolicyRequest) (*service.SetRotationPolicyResponse, error) {
					mu.Lock()
					defer mu.Unlock()
					p := *req.Policy
					stored = &p
					return &service.SetRotationPolicyResponse{SecretID: req.SecretID, Policy: req.Policy}, nil
				},
			}
			log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
			srv := grpc.NewServer()
			pb.RegisterSecretsManagementServer(srv, NewSecretsServer(svc, log))
			t.Cleanup(srv.Stop)
			conn := dial(t, srv)
			t.Cleanup(func() { _ = conn.Close() })
			client := &Client{conn: conn, opts: &clientOptions{timeout: 5 * time.Second, maxRetries: 1,
				retryBackoff: 10 * time.Millisecond, maxRetryBackoff: 100 * time.Millisecond}, connected: true}

			ctx := context.Background()
			got, err := client.GetRotationPolicy(ctx, &service.GetRotationPolicyRequest{SecretID: "app/db"})
			require.NoError(t, err)
			require.True(t, got.Policy.NextRotation.Equal(deadline), "read deadline %v, want %v", got.Policy.NextRotation, deadline)

			edited := *got.Policy
			edited.RetainVersions = 7
			_, err = client.SetRotationPolicy(ctx, &service.SetRotationPolicyRequest{SecretID: "app/db", Policy: &edited})
			require.NoError(t, err)

			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, 7, stored.RetainVersions)
			require.Equal(t, 2*time.Hour, stored.Interval)
			require.True(t, stored.NextRotation.Equal(deadline), "stored deadline %v, want %v", stored.NextRotation, deadline)
		})
	}
}

// The wire carries a sub-second interval and deadline both ways, and an
// unscheduled policy as 0 and 0.
func TestSecretRotationTimes_RoundTrip(t *testing.T) {
	next := time.Unix(1_900_000_000, 987654321)
	p := &pb.SecretRotationPolicy{}
	require.NoError(t, SetSecretRotationTimes(p, next, 90*time.Second+250*time.Millisecond))
	gotNext, gotInterval := SecretRotationTimes(p)
	require.True(t, gotNext.Equal(next), "deadline %v, want %v", gotNext, next)
	require.Equal(t, 90*time.Second+250*time.Millisecond, gotInterval)

	require.NoError(t, SetSecretRotationTimes(p, time.Time{}, time.Hour))
	require.Zero(t, p.GetNextRotation())
	require.Zero(t, p.GetNextRotationNanos())
	gotNext, _ = SecretRotationTimes(p)
	require.True(t, gotNext.IsZero())
}
