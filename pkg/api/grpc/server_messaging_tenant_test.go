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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/messaging"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage/file"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Names of the objects of one tenant and of objects nobody has. The refusal
// for the first, asked by another tenant, must read as the one for the second.
const (
	ownedChannel        = "owned-channel"
	missingChannel      = "missing-channel"
	missingSubscription = "sub-999999"
)

// ownedMessaging starts a messaging service in which tenant-a has a channel
// with one subscription, and returns it with the subscription's ID.
func ownedMessaging(t *testing.T) (*messaging.PushService, string) {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	svc := messaging.NewPushService(log, nil)
	require.NoError(t, svc.Start(context.Background()))
	t.Cleanup(func() { assert.NoError(t, svc.Stop(context.Background())) })

	owner := messagingTenant("tenant-a")
	_, err = svc.CreateChannel(owner, ownedChannel)
	require.NoError(t, err)
	sub, err := svc.Subscribe(owner, ownedChannel)
	require.NoError(t, err)
	return svc, sub.ID
}

func messagingTenant(tenant string) context.Context {
	return tenantctx.WithTenant(context.Background(), tenant)
}

// requireOwnerUntouched checks that the calls of the other tenant left the
// owner's channel and subscription as they were.
func requireOwnerUntouched(t *testing.T, svc *messaging.PushService) {
	t.Helper()
	channel, err := svc.GetChannel(messagingTenant("tenant-a"), ownedChannel)
	require.NoError(t, err)
	assert.EqualValues(t, 1, channel.Subscribers)
	assert.Zero(t, channel.MessagesPublished)
}

// lookupHookContext runs hook once, at the value lookup after the first skip
// ones.
type lookupHookContext struct {
	context.Context
	skip    int64
	lookups atomic.Int64
	hook    func()
}

// Value implements context.Context.
func (c *lookupHookContext) Value(key any) any {
	if c.lookups.Add(1) == c.skip+1 && c.hook != nil {
		c.hook()
	}
	return c.Context.Value(key)
}

// TestMessagingServer_GetDedupStats_ChannelDeletedBetweenLookups pins that a
// channel deleted after the handler's own lookup and before the one for the
// statistics is not found. The service reads the caller's tenant from the
// context at the start of each lookup, which is where the test deletes it.
func TestMessagingServer_GetDedupStats_ChannelDeletedBetweenLookups(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	config := file.DefaultConfig()
	config.DataDir = t.TempDir()
	stor, err := file.New(config, log)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, stor.Close()) })
	svc := messaging.NewPushService(log, stor, messaging.WithDedup(true))
	require.NotNil(t, svc.GetDedupStore())
	require.NoError(t, svc.Start(context.Background()))
	t.Cleanup(func() { assert.NoError(t, svc.Stop(context.Background())) })
	owner := messagingTenant("tenant-a")
	_, err = svc.CreateChannel(owner, ownedChannel)
	require.NoError(t, err)

	// The lookups of one GetChannel call are those the handler makes first.
	first := &lookupHookContext{Context: owner}
	_, err = svc.GetChannel(first, ownedChannel)
	require.NoError(t, err)
	require.Positive(t, first.lookups.Load())

	deleted := false
	ctx := &lookupHookContext{Context: owner, skip: first.lookups.Load(), hook: func() {
		deleted = true
		assert.NoError(t, svc.DeleteChannel(owner, ownedChannel))
	}}
	_, err = NewMessagingServer(svc, log).GetDedupStats(ctx, &pb.MessagingGetDedupStatsRequest{Channel: ownedChannel})
	require.True(t, deleted, "the handler made no second lookup")
	assert.Equal(t, codes.NotFound, status.Code(err), "got %v", err)
}

// tenantNotificationStream is a server stream that carries ctx and drops what
// is sent on it.
type tenantNotificationStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *tenantNotificationStream) Context() context.Context { return s.ctx }

func (s *tenantNotificationStream) Send(_ *pb.MessagingNotification) error { return nil }

// TestMessaging_OtherTenantNotFound_PerProtocol pins that every gRPC call on a
// channel or subscription of another tenant answers as one on an object that
// does not exist.
func TestMessaging_OtherTenantNotFound_PerProtocol(t *testing.T) {
	newServer := func(svc messaging.Service) *MessagingServer {
		log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
		require.NoError(t, err)
		return NewMessagingServer(svc, log)
	}

	calls := map[string]func(ctx context.Context, srv *MessagingServer, channel, sub string) error{
		"get": func(ctx context.Context, srv *MessagingServer, channel, _ string) error {
			_, err := srv.GetChannel(ctx, &pb.MessagingGetChannelRequest{Name: channel})
			return err
		},
		"delete": func(ctx context.Context, srv *MessagingServer, channel, _ string) error {
			_, err := srv.DeleteChannel(ctx, &pb.MessagingDeleteChannelRequest{Name: channel})
			return err
		},
		"unsubscribe": func(ctx context.Context, srv *MessagingServer, _, sub string) error {
			_, err := srv.Unsubscribe(ctx, &pb.MessagingUnsubscribeRequest{SubscriptionId: sub})
			return err
		},
		"publish": func(ctx context.Context, srv *MessagingServer, channel, _ string) error {
			_, err := srv.Publish(ctx, &pb.MessagingPublishRequest{Channel: channel, Payload: []byte(`{}`)})
			return err
		},
		"publish delta": func(ctx context.Context, srv *MessagingServer, channel, _ string) error {
			_, err := srv.PublishDelta(ctx, &pb.MessagingPublishDeltaRequest{
				Channel: channel, OldValue: []byte(`{"id":1}`), NewValue: []byte(`{"id":2}`)})
			return err
		},
		"stream": func(ctx context.Context, srv *MessagingServer, _, sub string) error {
			ctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			return srv.StreamNotifications(&pb.MessagingStreamNotificationsRequest{SubscriptionId: sub},
				&tenantNotificationStream{ctx: ctx})
		},
		"channel statistics": func(ctx context.Context, srv *MessagingServer, channel, _ string) error {
			_, err := srv.GetChannelStats(ctx, &pb.MessagingGetChannelStatsRequest{Name: channel})
			return err
		},
		"dedup statistics": func(ctx context.Context, srv *MessagingServer, channel, _ string) error {
			_, err := srv.GetDedupStats(ctx, &pb.MessagingGetDedupStatsRequest{Channel: channel})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			svc, sub := ownedMessaging(t)
			srv := newServer(svc)
			other := messagingTenant("tenant-b")

			owned := call(other, srv, ownedChannel, sub)
			missing := call(other, srv, missingChannel, missingSubscription)
			require.Error(t, missing)
			require.Error(t, owned)
			assert.Equal(t, codes.NotFound, status.Code(owned))
			assert.Equal(t, status.Code(missing), status.Code(owned))
			plain := strings.NewReplacer(ownedChannel, missingChannel, sub, missingSubscription)
			assert.Equal(t, missing.Error(), plain.Replace(owned.Error()))
			requireOwnerUntouched(t, svc)
		})
	}

	// A subscribe to a name nobody has opens a channel of that name, so one to
	// another tenant's channel opens the caller's own.
	t.Run("subscribe", func(t *testing.T) {
		svc, _ := ownedMessaging(t)
		_, err := newServer(svc).Subscribe(messagingTenant("tenant-b"), &pb.MessagingSubscribeRequest{Channel: ownedChannel})
		require.NoError(t, err)
		channel, err := svc.GetChannel(messagingTenant("tenant-b"), ownedChannel)
		require.NoError(t, err)
		assert.EqualValues(t, 1, channel.Subscribers)
		requireOwnerUntouched(t, svc)
	})

	t.Run("watch", func(t *testing.T) {
		svc, _ := ownedMessaging(t)
		srv := newServer(svc)
		tenants := []string{"tenant-a", "tenant-b"}
		for _, tenant := range tenants {
			_, err := srv.WatchChannel(messagingTenant(tenant), &pb.MessagingWatchChannelRequest{KeyPrefix: "/orders/"})
			require.NoError(t, err)
		}
		for _, tenant := range tenants {
			channel, err := svc.GetChannel(messagingTenant(tenant), "watch:/orders/")
			require.NoError(t, err)
			assert.EqualValues(t, 1, channel.Subscribers, "%s shares its watch", tenant)
		}
	})

	t.Run("statistics", func(t *testing.T) {
		svc, _ := ownedMessaging(t)
		stats, err := newServer(svc).GetStats(messagingTenant("tenant-b"), &pb.MessagingGetStatsRequest{})
		require.NoError(t, err)
		assert.Zero(t, stats.Stats.TotalChannels)
		assert.Zero(t, stats.Stats.TotalSubscriptions)
	})

	t.Run("no tenant", func(t *testing.T) {
		svc, sub := ownedMessaging(t)
		srv := newServer(svc)
		for name, call := range calls {
			err := call(context.Background(), srv, ownedChannel, sub)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s: %v", name, err)
		}
		_, err := srv.GetStats(context.Background(), &pb.MessagingGetStatsRequest{})
		assert.Equal(t, codes.PermissionDenied, status.Code(err), "statistics: %v", err)
		_, err = srv.Subscribe(context.Background(), &pb.MessagingSubscribeRequest{Channel: ownedChannel})
		assert.Equal(t, codes.PermissionDenied, status.Code(err), "subscribe: %v", err)
		requireOwnerUntouched(t, svc)
	})
}
