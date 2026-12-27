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

package messaging

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Two tenants, each the caller of its own half of a tenant test.
const (
	testTenantA = "tenant-a"
	testTenantB = "tenant-b"
)

// tenantTestContext returns a context whose caller belongs to tenantID.
func tenantTestContext(tenantID string) context.Context {
	return tenantctx.WithTenant(context.Background(), tenantID)
}

// startTenantTestService returns a running service that stops with the test.
func startTenantTestService(t *testing.T) *PushService {
	t.Helper()
	ps := NewPushService(newServiceTestLogger(t), nil)
	require.NoError(t, ps.Start(context.Background()))
	t.Cleanup(func() { _ = ps.Stop(context.Background()) })
	return ps
}

// receiveMessage returns the next message of client.
func receiveMessage(t *testing.T, client *Client) *Message {
	t.Helper()
	select {
	case msg := <-client.Send:
		return msg
	case <-time.After(5 * time.Second):
		require.FailNow(t, "no message arrived")
		return nil
	}
}

// requireMissingTenant asserts the typed refusal of a call with no tenant.
func requireMissingTenant(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var missing *tenantctx.MissingTenantError
	require.True(t, stderrors.As(err, &missing), "got %v", err)
}

func TestChannels_SameNameInTwoTenants(t *testing.T) {
	ps := startTenantTestService(t)
	ctxA, ctxB := tenantTestContext(testTenantA), tenantTestContext(testTenantB)
	const name = "orders"

	_, err := ps.CreateChannel(ctxA, name, WithMaxHistory(7))
	require.NoError(t, err)
	_, err = ps.CreateChannel(ctxB, name, WithMaxHistory(9))
	require.NoError(t, err, "a name in use in one tenant is free in another")

	subA := mustSubscribe(ctxA, t, ps, name)
	subB := mustSubscribe(ctxB, t, ps, name)

	_, err = ps.Publish(ctxA, name, "from a")
	require.NoError(t, err)
	_, err = ps.Publish(ctxB, name, "from b")
	require.NoError(t, err)

	msgA := receiveMessage(t, mustSubscriptionClient(ctxA, t, ps, subA.ID))
	msgB := receiveMessage(t, mustSubscriptionClient(ctxB, t, ps, subB.ID))
	assert.Equal(t, "from a", string(msgA.Payload))
	assert.Equal(t, "from b", string(msgB.Payload))
	assert.Equal(t, name, msgA.Channel, "a message names its channel as the caller does")
	assert.Equal(t, name, msgB.Channel)

	require.NoError(t, ps.DeleteChannel(ctxA, name))
	kept, err := ps.GetChannel(ctxB, name)
	require.NoError(t, err, "deleting one tenant's channel leaves the other's")
	assert.Equal(t, name, kept.Name)
	assert.Equal(t, 9, kept.MaxHistory)
	assert.Equal(t, int64(1), kept.Subscribers)
	assert.Equal(t, int64(1), kept.MessagesPublished)
}

func TestSubscription_OtherTenantNotFound(t *testing.T) {
	ps := startTenantTestService(t)
	ctxA, ctxB := tenantTestContext(testTenantA), tenantTestContext(testTenantB)

	_, err := ps.CreateChannel(ctxA, "orders")
	require.NoError(t, err)
	sub := mustSubscribe(ctxA, t, ps, "orders")

	// Each refusal is compared with the one for a name nobody has.
	require.True(t, IsSubscriptionNotFound(ps.Unsubscribe(ctxB, sub.ID)))
	assert.Equal(t,
		NewSubscriptionNotFoundError("push.Unsubscribe", sub.ID).Error(),
		ps.Unsubscribe(ctxB, sub.ID).Error())

	_, err = ps.GetChannel(ctxB, "orders")
	require.True(t, IsChannelNotFound(err), "got %v", err)
	assert.Equal(t, NewChannelNotFoundError("push.GetChannel", "orders").Error(), err.Error())

	_, err = ps.Publish(ctxB, "orders", "x")
	require.True(t, IsChannelNotFound(err), "got %v", err)
	assert.Equal(t, NewChannelNotFoundError("push.Publish", "orders").Error(), err.Error())

	other := ps.DeleteChannel(ctxB, "orders")
	absent := ps.DeleteChannel(ctxB, "nobody-has-this")
	require.Error(t, other)
	require.Error(t, absent)
	assert.Equal(t, absent.Error(), other.Error())

	_, found := ps.GetSubscription(ctxB, sub.ID)
	assert.False(t, found)
	_, found = ps.GetSubscriptionClient(ctxB, sub.ID)
	assert.False(t, found)
	_, found = ps.GetSubscriptionClient(context.Background(), sub.ID)
	assert.False(t, found, "a caller with no tenant has no subscription")

	// The owner's subscription is untouched by all of it.
	_, err = ps.Publish(ctxA, "orders", "still here")
	require.NoError(t, err)
	msg := receiveMessage(t, mustSubscriptionClient(ctxA, t, ps, sub.ID))
	assert.Equal(t, "still here", string(msg.Payload))
	require.NoError(t, ps.Unsubscribe(ctxA, sub.ID))
}

func TestListChannels_OwnTenantOnly(t *testing.T) {
	ps := startTenantTestService(t)
	ctxA, ctxB := tenantTestContext(testTenantA), tenantTestContext(testTenantB)

	for _, name := range []string{"a-one", "a-two"} {
		_, err := ps.CreateChannel(ctxA, name)
		require.NoError(t, err)
	}
	_, err := ps.CreateChannel(ctxB, "b-one")
	require.NoError(t, err)

	names := func(ctx context.Context) []string {
		channels, err := ps.ListChannels(ctx)
		require.NoError(t, err)
		out := make([]string, 0, len(channels))
		for _, ch := range channels {
			out = append(out, ch.Name)
		}
		return out
	}
	assert.ElementsMatch(t, []string{"a-one", "a-two"}, names(ctxA))
	assert.ElementsMatch(t, []string{"b-one"}, names(ctxB))
	assert.Empty(t, names(tenantTestContext("tenant-c")))
}

func TestGetStats_OwnTenantOnly(t *testing.T) {
	ps := startTenantTestService(t)
	ctxA, ctxB := tenantTestContext(testTenantA), tenantTestContext(testTenantB)

	mustSubscribe(ctxA, t, ps, "one")
	mustSubscribe(ctxA, t, ps, "one")
	mustSubscribe(ctxA, t, ps, "two")
	mustSubscribe(ctxB, t, ps, "one")

	statsA, err := ps.GetStats(ctxA)
	require.NoError(t, err)
	assert.Equal(t, int64(2), statsA.TotalChannels)
	assert.Equal(t, int64(3), statsA.TotalSubscriptions)
	statsB, err := ps.GetStats(ctxB)
	require.NoError(t, err)
	assert.Equal(t, int64(1), statsB.TotalChannels)
	assert.Equal(t, int64(1), statsB.TotalSubscriptions)
}

func TestDedup_KeyedByTenant(t *testing.T) {
	ps := NewPushService(newServiceTestLogger(t), newMockStorage(), WithDedup(true))
	require.NotNil(t, ps.GetDedupStore())
	require.NoError(t, ps.Start(context.Background()))
	t.Cleanup(func() { _ = ps.Stop(context.Background()) })
	ctxA, ctxB := tenantTestContext(testTenantA), tenantTestContext(testTenantB)
	const name = "orders"

	publish := func(ctx context.Context) bool {
		result, err := ps.Publish(ctx, name, "x", WithDedupKey("same"))
		require.NoError(t, err)
		return result.IsDuplicate
	}
	for _, ctx := range []context.Context{ctxA, ctxB} {
		_, err := ps.CreateChannel(ctx, name)
		require.NoError(t, err)
	}
	assert.False(t, publish(ctxA))
	assert.False(t, publish(ctxB), "one tenant's message is no duplicate of another's")
	assert.True(t, publish(ctxA))

	statsA, err := ps.GetDedupStats(ctxA, name)
	require.NoError(t, err)
	assert.Equal(t, name, statsA.Channel)
	assert.Equal(t, int64(1), statsA.TotalDuplicates)
	statsB, err := ps.GetDedupStats(ctxB, name)
	require.NoError(t, err)
	assert.Equal(t, int64(1), statsB.TotalMessages)
	assert.Zero(t, statsB.TotalDuplicates)
}

// TestTenantKey_DedupKeyIsUnambiguous pins that no tenant and channel name
// share a stored key with another pair, and that the key is printable.
func TestTenantKey_DedupKeyIsUnambiguous(t *testing.T) {
	first := tenantKey{tenant: "a", name: "b/c"}.dedupKey()
	second := tenantKey{tenant: "a/b", name: "c"}.dedupKey()
	assert.NotEqual(t, first, second)
	assert.Equal(t, "a/b%2Fc", first)
	assert.Equal(t, "a%2Fb/c", second)
}

func TestService_CallWithoutTenantRefused(t *testing.T) {
	ps := startTenantTestService(t)
	ctx := context.Background()

	calls := map[string]func() error{
		"CreateChannel": func() error { _, err := ps.CreateChannel(ctx, "orders"); return err },
		"DeleteChannel": func() error { return ps.DeleteChannel(ctx, "orders") },
		"GetChannel":    func() error { _, err := ps.GetChannel(ctx, "orders"); return err },
		"ListChannels":  func() error { _, err := ps.ListChannels(ctx); return err },
		"Subscribe":     func() error { _, err := ps.Subscribe(ctx, "orders"); return err },
		"Unsubscribe":   func() error { return ps.Unsubscribe(ctx, "sub-1") },
		"Publish":       func() error { _, err := ps.Publish(ctx, "orders", "x"); return err },
		"PublishDelta":  func() error { _, err := ps.PublishDelta(ctx, "orders", 1, 2); return err },
		"WatchChannel":  func() error { _, err := ps.WatchChannel(ctx, "/orders/"); return err },
		"GetStats":      func() error { _, err := ps.GetStats(ctx); return err },
		"GetDedupStats": func() error { _, err := ps.GetDedupStats(ctx, "orders"); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) { requireMissingTenant(t, call()) })
	}
}

func TestWatchChannel_OwnTenantOnly(t *testing.T) {
	ps := startTenantTestService(t)
	ctxA, ctxB := tenantTestContext(testTenantA), tenantTestContext(testTenantB)
	const prefix = "/orders/"

	subA, err := ps.WatchChannel(ctxA, prefix)
	require.NoError(t, err)
	subB, err := ps.WatchChannel(ctxB, prefix)
	require.NoError(t, err)

	_, err = ps.Publish(ctxA, "watch:"+prefix, "key of a")
	require.NoError(t, err)
	_, err = ps.Publish(ctxB, "watch:"+prefix, "key of b")
	require.NoError(t, err)

	assert.Equal(t, "key of a", string(receiveMessage(t, mustSubscriptionClient(ctxA, t, ps, subA.ID)).Payload))
	assert.Equal(t, "key of b", string(receiveMessage(t, mustSubscriptionClient(ctxB, t, ps, subB.ID)).Payload))
}
