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

package watchbridge

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/messaging"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/watch"
)

// TestWatchBridge_PublishesInTheOwningTenant starts the bridge as the server
// does, under a context with no tenant, over the real messaging service. The
// channel of each mapping is made in the tenant the mapping names, or in the
// system tenant, and its events reach that tenant's subscriber only.
func TestWatchBridge_PublishesInTheOwningTenant(t *testing.T) {
	const channel = "watch:/orders"
	tests := map[string]struct{ mapped, owner, other string }{
		"named tenant":  {mapped: "tenant-a", owner: "tenant-a", other: tenantctx.SystemTenantID},
		"system tenant": {mapped: "", owner: tenantctx.SystemTenantID, other: "tenant-a"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			svc := messaging.NewPushService(testLogger(t), nil)
			require.NoError(t, svc.Start(ctx))
			t.Cleanup(func() { assert.NoError(t, svc.Stop(ctx)) })
			watchMgr := watch.NewManager()
			added := KeyChannelMapping{KeyPrefix: "/items/", TenantID: tc.mapped}
			bridge, err := NewWatchBridge(testLogger(t), watchMgr, svc, nil,
				[]KeyChannelMapping{{KeyPrefix: "/orders/", TenantID: tc.mapped}})
			require.NoError(t, err)
			require.NoError(t, bridge.AddMapping(added))
			require.NoError(t, bridge.Start(ctx))
			t.Cleanup(func() { assert.NoError(t, bridge.Stop(ctx)) })

			owner := tenantctx.WithTenant(ctx, tc.owner)
			other := tenantctx.WithTenant(ctx, tc.other)
			for _, made := range []string{channel, "watch:/items"} {
				_, err = svc.GetChannel(owner, made)
				require.NoError(t, err)
				_, err = svc.GetChannel(other, made)
				require.True(t, messaging.IsChannelNotFound(err), "got %v", err)
			}

			sub, err := svc.Subscribe(owner, channel)
			require.NoError(t, err)
			client, ok := svc.GetSubscriptionClient(owner, sub.ID)
			require.True(t, ok)
			otherSub, err := svc.Subscribe(other, channel)
			require.NoError(t, err)
			otherClient, ok := svc.GetSubscriptionClient(other, otherSub.ID)
			require.True(t, ok)

			watchMgr.NotifyPut([]byte("/orders/1"), nil, []byte("v"), 1, 1)
			select {
			case msg := <-client.Send:
				assert.Contains(t, string(msg.Payload), "/orders/1")
			case <-time.After(5 * time.Second):
				require.FailNow(t, "the event did not arrive")
			}
			assert.Empty(t, otherClient.Send)
			assert.Zero(t, bridge.GetStats().PublishErrors)
		})
	}
}
