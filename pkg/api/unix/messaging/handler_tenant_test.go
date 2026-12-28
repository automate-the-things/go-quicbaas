//go:build unix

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

package messaging

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/messaging"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage/file"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantOperation is one operation on a channel or a subscription.
type tenantOperation struct {
	opcode  byte
	request func(channel, sub string) interface{}
}

func (op tenantOperation) call(t *testing.T, tenant string, h *Handler, channel, sub string) error {
	t.Helper()
	payload, err := EncodePayload(op.request(channel, sub))
	require.NoError(t, err)
	_, err = h.Handle(messagingTenant(tenant), op.opcode, payload)
	return err
}

// messagingTenant returns the context of a call of tenant; an empty tenant is
// a call that names none.
func messagingTenant(tenant string) context.Context {
	if tenant == "" {
		return context.Background()
	}
	return tenantctx.WithTenant(context.Background(), tenant)
}

// TestMessaging_OtherTenantNotFound_PerProtocol pins that every Unix socket
// call on a channel or subscription of another tenant answers as one on an
// object that does not exist.
func TestMessaging_OtherTenantNotFound_PerProtocol(t *testing.T) {
	const (
		ownedChannel        = "owned-channel"
		missingChannel      = "missing-channel"
		missingSubscription = "sub-999999"
	)
	owner := messagingTenant("tenant-a")
	// fixture serves a service in which tenant-a has a channel with one
	// subscription, and returns the subscription's ID.
	fixture := func(t *testing.T) (*Handler, *messaging.PushService, string) {
		t.Helper()
		log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
		require.NoError(t, err)
		svc := messaging.NewPushService(log, nil)
		require.NoError(t, svc.Start(context.Background()))
		t.Cleanup(func() { assert.NoError(t, svc.Stop(context.Background())) })
		_, err = svc.CreateChannel(owner, ownedChannel)
		require.NoError(t, err)
		sub, err := svc.Subscribe(owner, ownedChannel)
		require.NoError(t, err)
		h, err := NewHandler(svc, newTestLogger())
		require.NoError(t, err)
		return h, svc, sub.ID
	}
	requireOwnerUntouched := func(t *testing.T, svc *messaging.PushService) {
		t.Helper()
		channel, err := svc.GetChannel(owner, ownedChannel)
		require.NoError(t, err)
		assert.EqualValues(t, 1, channel.Subscribers)
		assert.Zero(t, channel.MessagesPublished)
	}

	operations := map[string]tenantOperation{
		"get": {OpPushGetChannel, func(channel, _ string) interface{} {
			return &GetChannelRequest{Name: channel}
		}},
		"delete": {OpPushDeleteChannel, func(channel, _ string) interface{} {
			return &DeleteChannelRequest{Name: channel}
		}},
		"unsubscribe": {OpPushUnsubscribe, func(_, sub string) interface{} {
			return &UnsubscribeRequest{SubscriptionID: sub}
		}},
		"dedup statistics": {OpPushDedupStats, func(channel, _ string) interface{} {
			return &DedupStatsRequest{Channel: channel}
		}},
		"publish": {OpPushPublish, func(channel, _ string) interface{} {
			return &PublishRequest{Channel: channel, Payload: json.RawMessage(`{"id":1}`)}
		}},
		"publish delta": {OpPushPublishDelta, func(channel, _ string) interface{} {
			return &PublishDeltaRequest{Channel: channel,
				OldValue: json.RawMessage(`{"id":1}`), NewValue: json.RawMessage(`{"id":2}`)}
		}},
	}
	subscribe := tenantOperation{OpPushSubscribe, func(channel, _ string) interface{} {
		return &SubscribeRequest{Channel: channel}
	}}
	for name, op := range operations {
		t.Run(name, func(t *testing.T) {
			h, svc, sub := fixture(t)
			owned := op.call(t, "tenant-b", h, ownedChannel, sub)
			missing := op.call(t, "tenant-b", h, missingChannel, missingSubscription)
			require.Error(t, missing)
			require.Error(t, owned)
			assert.IsType(t, missing, owned)
			assert.Equal(t, StatusNotFound, ErrorToStatus(owned))
			plain := strings.NewReplacer(ownedChannel, missingChannel, sub, missingSubscription)
			assert.Equal(t, missing.Error(), plain.Replace(owned.Error()))
			requireOwnerUntouched(t, svc)
		})
	}

	// The service above keeps no duplicates; one that does refuses alike.
	t.Run("dedup statistics with deduplication", func(t *testing.T) {
		log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
		require.NoError(t, err)
		config := file.DefaultConfig()
		config.DataDir = t.TempDir()
		stor, err := file.New(config, log)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, stor.Close()) })
		svc := messaging.NewPushService(log, stor, messaging.WithDedup(true))
		require.NoError(t, svc.Start(context.Background()))
		t.Cleanup(func() { assert.NoError(t, svc.Stop(context.Background())) })
		_, err = svc.CreateChannel(owner, ownedChannel)
		require.NoError(t, err)
		h, err := NewHandler(svc, newTestLogger())
		require.NoError(t, err)

		stats := operations["dedup statistics"]
		require.NoError(t, stats.call(t, "tenant-a", h, ownedChannel, ""))
		assert.Equal(t, StatusNotFound, ErrorToStatus(stats.call(t, "tenant-b", h, ownedChannel, "")))
	})

	// A subscribe to a name nobody has opens a channel of that name, so one to
	// another tenant's channel opens the caller's own.
	t.Run("subscribe", func(t *testing.T) {
		h, svc, _ := fixture(t)
		require.NoError(t, subscribe.call(t, "tenant-b", h, ownedChannel, ""))
		channel, err := svc.GetChannel(messagingTenant("tenant-b"), ownedChannel)
		require.NoError(t, err)
		assert.EqualValues(t, 1, channel.Subscribers)
		requireOwnerUntouched(t, svc)
	})

	t.Run("statistics", func(t *testing.T) {
		h, _, _ := fixture(t)
		payload, err := h.Handle(messagingTenant("tenant-b"), OpPushGetStats, nil)
		require.NoError(t, err)
		var resp GetStatsResponse
		require.NoError(t, DecodePayload(payload, &resp))
		assert.Zero(t, resp.Stats.TotalChannels)
		assert.Zero(t, resp.Stats.TotalSubscriptions)
	})

	t.Run("no tenant", func(t *testing.T) {
		h, svc, sub := fixture(t)
		var missing *tenantctx.MissingTenantError
		for name, op := range operations {
			assert.ErrorAs(t, op.call(t, "", h, ownedChannel, sub), &missing, name)
		}
		_, err := h.Handle(context.Background(), OpPushGetStats, nil)
		assert.ErrorAs(t, err, &missing, "statistics")
		assert.ErrorAs(t, subscribe.call(t, "", h, ownedChannel, ""), &missing, "subscribe")
		requireOwnerUntouched(t, svc)
	})
}
