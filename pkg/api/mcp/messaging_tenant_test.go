//go:build mcp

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

package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/messaging"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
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
	svc := newWatchPushService(t)
	owner := messagingTenant("tenant-a")
	_, err := svc.CreateChannel(owner, ownedChannel)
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

// messagingTool is one messaging tool and the argument that names its object.
type messagingTool struct {
	name string
	arg  string
	args map[string]interface{}
}

func (tl messagingTool) call(ctx context.Context, registry *ToolRegistry, object string) error {
	args := map[string]interface{}{tl.arg: object}
	for key, value := range tl.args {
		args[key] = value
	}
	_, err := registry.ExecuteTool(ctx, tl.name, args)
	return err
}

// TestMessaging_OtherTenantNotFound_PerProtocol pins that every messaging tool
// called on a channel or subscription of another tenant answers as one on an
// object that does not exist.
func TestMessaging_OtherTenantNotFound_PerProtocol(t *testing.T) {
	tools := map[string]messagingTool{
		"get":         {name: "quicbaas_msg_get_channel", arg: "name"},
		"delete":      {name: "quicbaas_msg_delete_channel", arg: "name"},
		"unsubscribe": {name: "quicbaas_msg_unsubscribe", arg: "subscription_id"},
		"publish": {name: "quicbaas_msg_publish", arg: "channel",
			args: map[string]interface{}{"payload": `{"id":1}`}},
		"publish delta": {name: "quicbaas_msg_publish_delta", arg: "channel",
			args: map[string]interface{}{"old_state": `{"id":1}`, "new_state": `{"id":2}`}},
		"channel statistics": {name: "quicbaas_msg_channel_stats", arg: "channel"},
		"dedup statistics":   {name: "quicbaas_msg_dedup_stats", arg: "channel"},
	}
	subscribe := messagingTool{name: "quicbaas_msg_subscribe", arg: "channel"}
	objects := func(tl messagingTool, sub string) (object, absent string) {
		if tl.arg == "subscription_id" {
			return sub, missingSubscription
		}
		return ownedChannel, missingChannel
	}

	for name, tl := range tools {
		t.Run(name, func(t *testing.T) {
			svc, sub := ownedMessaging(t)
			registry := newWatchToolRegistry(t, svc)
			object, absent := objects(tl, sub)

			owned := tl.call(messagingTenant("tenant-b"), registry, object)
			missing := tl.call(messagingTenant("tenant-b"), registry, absent)
			require.Error(t, missing)
			require.Error(t, owned)
			assert.IsType(t, missing, owned)
			assert.Contains(t, owned.Error(), "not found")
			result := ToolErrorResult(nil, tl.name, owned)
			assert.Equal(t, mcptransport.ToolError{Code: mcptransport.MCPResourceNotFound}, result.StructuredContent)
			assert.Equal(t, missing.Error(), strings.ReplaceAll(owned.Error(), object, absent))
			requireOwnerUntouched(t, svc)
		})
	}

	// A subscribe to a name nobody has opens a channel of that name, so one to
	// another tenant's channel opens the caller's own.
	t.Run("subscribe", func(t *testing.T) {
		svc, _ := ownedMessaging(t)
		require.NoError(t, subscribe.call(messagingTenant("tenant-b"), newWatchToolRegistry(t, svc), ownedChannel))
		channel, err := svc.GetChannel(messagingTenant("tenant-b"), ownedChannel)
		require.NoError(t, err)
		assert.EqualValues(t, 1, channel.Subscribers)
		requireOwnerUntouched(t, svc)
	})

	t.Run("watch", func(t *testing.T) {
		svc, _ := ownedMessaging(t)
		registry := newWatchToolRegistry(t, svc)
		watch := messagingTool{name: "quicbaas_msg_watch_channel", arg: "key_prefix"}
		tenants := []string{"tenant-a", "tenant-b"}
		for _, tenant := range tenants {
			require.NoError(t, watch.call(messagingTenant(tenant), registry, "/orders/"))
		}
		for _, tenant := range tenants {
			channel, err := svc.GetChannel(messagingTenant(tenant), "watch:/orders/")
			require.NoError(t, err)
			assert.EqualValues(t, 1, channel.Subscribers, "%s shares its watch", tenant)
		}
	})

	t.Run("statistics", func(t *testing.T) {
		svc, _ := ownedMessaging(t)
		result, err := newWatchToolRegistry(t, svc).ExecuteTool(
			messagingTenant("tenant-b"), "quicbaas_msg_stats", map[string]interface{}{})
		require.NoError(t, err)
		stats, ok := result.(map[string]interface{})
		require.True(t, ok, "result is a %T", result)
		assert.EqualValues(t, 0, stats["total_channels"])
		assert.EqualValues(t, 0, stats["total_subscriptions"])
	})

	t.Run("no tenant", func(t *testing.T) {
		svc, sub := ownedMessaging(t)
		registry := newWatchToolRegistry(t, svc)
		var missing *tenantctx.MissingTenantError
		for name, tl := range tools {
			object, _ := objects(tl, sub)
			assert.ErrorAs(t, tl.call(context.Background(), registry, object), &missing, name)
		}
		_, err := registry.ExecuteTool(context.Background(), "quicbaas_msg_stats", map[string]interface{}{})
		assert.ErrorAs(t, err, &missing, "statistics")
		assert.ErrorAs(t, subscribe.call(context.Background(), registry, ownedChannel), &missing, "subscribe")
		requireOwnerUntouched(t, svc)
	})
}
