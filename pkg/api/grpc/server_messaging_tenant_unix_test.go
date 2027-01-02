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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/messaging"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// tokenTenants admits the bearer tokens it lists, each for the tenant it was
// issued to.
type tokenTenants map[string]string

func (a tokenTenants) Authorize(_ context.Context, token, _, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	tenant, ok := a[token]
	if !ok {
		return nil, &platformtoken.InvalidTokenError{Detail: "signature did not verify"}
	}
	return &platformtoken.AuthorizedContext{Subject: "user-of-" + tenant, TenantID: tenant}, nil
}

// serveMessagingUnix serves svc on a Unix socket behind the listener's
// authorization interceptors and returns a client of it.
func serveMessagingUnix(t *testing.T, svc messaging.Service, tokens tokenTenants) pb.MessagingServiceClient {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	server := grpc.NewServer(
		grpc.UnaryInterceptor(UnaryAuthorizationInterceptor(tokens, WithRBACAuthorizer(allowRBAC{}))),
		grpc.StreamInterceptor(StreamAuthorizationInterceptor(tokens, WithRBACAuthorizer(allowRBAC{}))))
	pb.RegisterMessagingServiceServer(server, NewMessagingServer(svc, log))

	// A short directory keeps the socket path inside the sun_path limit.
	dir, err := os.MkdirTemp("", "qbms")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })
	socket := filepath.Join(dir, "s.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		assert.NoError(t, <-served)
	})

	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	return pb.NewMessagingServiceClient(conn)
}

// TestMessaging_TwoTenantsOverUnixSocket pins that over the Unix socket the
// tenant of the caller's token decides: a channel's owner reaches it, and a
// caller of another tenant gets not found for the same call.
func TestMessaging_TwoTenantsOverUnixSocket(t *testing.T) {
	svc, sub := ownedMessaging(t)
	client := serveMessagingUnix(t, svc, tokenTenants{"token-a": "tenant-a", "token-b": "tenant-b"})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	owner := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer token-a")
	other := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer token-b")

	// In the order the owner can make them: the last two remove the objects.
	calls := []struct {
		name string
		call func(ctx context.Context) error
	}{
		{"get", func(ctx context.Context) error {
			_, err := client.GetChannel(ctx, &pb.MessagingGetChannelRequest{Name: ownedChannel})
			return err
		}},
		{"channel statistics", func(ctx context.Context) error {
			_, err := client.GetChannelStats(ctx, &pb.MessagingGetChannelStatsRequest{Name: ownedChannel})
			return err
		}},
		{"dedup statistics", func(ctx context.Context) error {
			_, err := client.GetDedupStats(ctx, &pb.MessagingGetDedupStatsRequest{Channel: ownedChannel})
			return err
		}},
		{"publish", func(ctx context.Context) error {
			_, err := client.Publish(ctx, &pb.MessagingPublishRequest{Channel: ownedChannel, Payload: []byte(`{}`)})
			return err
		}},
		{"publish delta", func(ctx context.Context) error {
			_, err := client.PublishDelta(ctx, &pb.MessagingPublishDeltaRequest{
				Channel: ownedChannel, OldValue: []byte(`{"id":1}`), NewValue: []byte(`{"id":2}`)})
			return err
		}},
		{"stream", func(ctx context.Context) error {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			stream, err := client.StreamNotifications(ctx, &pb.MessagingStreamNotificationsRequest{SubscriptionId: sub})
			if err != nil {
				return err
			}
			_, err = stream.Recv()
			return err
		}},
		{"unsubscribe", func(ctx context.Context) error {
			_, err := client.Unsubscribe(ctx, &pb.MessagingUnsubscribeRequest{SubscriptionId: sub})
			return err
		}},
		{"delete", func(ctx context.Context) error {
			_, err := client.DeleteChannel(ctx, &pb.MessagingDeleteChannelRequest{Name: ownedChannel})
			return err
		}},
	}
	for _, c := range calls {
		err := c.call(other)
		assert.Equal(t, codes.NotFound, status.Code(err), "%s by the other tenant: %v", c.name, err)
	}
	requireOwnerUntouched(t, svc)
	for _, c := range calls {
		assert.NoError(t, c.call(owner), "%s by the owner", c.name)
	}
}
