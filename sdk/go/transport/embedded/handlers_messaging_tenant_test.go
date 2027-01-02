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

package embedded

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	messagingSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/messaging"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestMessaging_OtherTenantNotFound_PerProtocol pins that every embedded call
// on a channel or subscription of another tenant answers as one on an object
// that does not exist.
func TestMessaging_OtherTenantNotFound_PerProtocol(t *testing.T) {
	const (
		ownedChannel        = "owned-channel"
		missingChannel      = "missing-channel"
		missingSubscription = "sub-999999"
	)
	tenant := func(name string) context.Context {
		return transport.ContextWithTenant(context.Background(), name)
	}
	// fixture returns a client of a service in which tenant-a has a channel
	// with one subscription, and the subscription's ID.
	fixture := func(t *testing.T) (messagingSDK.Client, string) {
		t.Helper()
		client := messagingSDK.NewClient(newMessagingTransport(t, newPushService(t, true)))
		_, err := client.CreateChannel(tenant("tenant-a"), &messagingSDK.CreateChannelRequest{Name: ownedChannel})
		require.NoError(t, err)
		sub, err := client.Subscribe(tenant("tenant-a"), &messagingSDK.SubscribeRequest{Channel: ownedChannel})
		require.NoError(t, err)
		return client, sub.ID
	}

	calls := map[string]func(ctx context.Context, c messagingSDK.Client, channel, sub string) error{
		"get": func(ctx context.Context, c messagingSDK.Client, channel, _ string) error {
			_, err := c.GetChannel(ctx, channel)
			return err
		},
		"delete": func(ctx context.Context, c messagingSDK.Client, channel, _ string) error {
			return c.DeleteChannel(ctx, channel)
		},
		"unsubscribe": func(ctx context.Context, c messagingSDK.Client, _, sub string) error {
			return c.Unsubscribe(ctx, sub)
		},
		"publish": func(ctx context.Context, c messagingSDK.Client, channel, _ string) error {
			return c.Publish(ctx, &messagingSDK.PublishRequest{Channel: channel, Payload: []byte(`{}`)})
		},
		"publish delta": func(ctx context.Context, c messagingSDK.Client, channel, _ string) error {
			return c.PublishDelta(ctx, &messagingSDK.PublishDeltaRequest{
				Channel: channel, Old: map[string]int{"id": 1}, New: map[string]int{"id": 2}})
		},
		"channel statistics": func(ctx context.Context, c messagingSDK.Client, channel, _ string) error {
			_, err := c.GetChannelStats(ctx, channel)
			return err
		},
		"dedup statistics": func(ctx context.Context, c messagingSDK.Client, channel, _ string) error {
			_, err := c.GetDedupStats(ctx, channel)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			client, sub := fixture(t)
			owned := call(tenant("tenant-b"), client, ownedChannel, sub)
			missing := call(tenant("tenant-b"), client, missingChannel, missingSubscription)
			require.Error(t, missing)
			require.Error(t, owned)
			assert.True(t, errors.IsNotFound(owned), "%v", owned)
			plain := strings.NewReplacer(ownedChannel, missingChannel, sub, missingSubscription)
			assert.Equal(t, missing.Error(), plain.Replace(owned.Error()))

			stats, err := client.GetChannelStats(tenant("tenant-a"), ownedChannel)
			require.NoError(t, err)
			assert.EqualValues(t, 1, stats.Subscribers)
			assert.Zero(t, stats.MessagesPublished)
		})
	}

	// A subscribe to a name nobody has opens a channel of that name, so one to
	// another tenant's channel opens the caller's own.
	t.Run("subscribe", func(t *testing.T) {
		client, _ := fixture(t)
		_, err := client.Subscribe(tenant("tenant-b"), &messagingSDK.SubscribeRequest{Channel: ownedChannel})
		require.NoError(t, err)
		for _, name := range []string{"tenant-a", "tenant-b"} {
			stats, err := client.GetChannelStats(tenant(name), ownedChannel)
			require.NoError(t, err)
			assert.EqualValues(t, 1, stats.Subscribers, name)
		}
	})

	t.Run("watch", func(t *testing.T) {
		client, _ := fixture(t)
		tenants := []string{"tenant-a", "tenant-b"}
		for _, name := range tenants {
			_, err := client.WatchChannel(tenant(name), &messagingSDK.WatchChannelRequest{KeyPrefix: "/orders/"})
			require.NoError(t, err)
		}
		for _, name := range tenants {
			stats, err := client.GetChannelStats(tenant(name), "watch:/orders/")
			require.NoError(t, err)
			assert.EqualValues(t, 1, stats.Subscribers, "%s shares its watch", name)
		}
	})

	t.Run("statistics", func(t *testing.T) {
		client, _ := fixture(t)
		stats, err := client.GetStats(tenant("tenant-b"))
		require.NoError(t, err)
		assert.Zero(t, stats.TotalChannels)
		assert.Zero(t, stats.TotalSubscriptions)
	})
}
