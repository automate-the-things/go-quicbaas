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
	"encoding/json"
	stderrors "errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage/file"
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

// TestGetDedupStats_OtherTenantNotFound pins that the statistics of a channel
// the caller does not have answer as GetChannel does, with deduplication on and
// off.
func TestGetDedupStats_OtherTenantNotFound(t *testing.T) {
	services := map[string]func() *PushService{
		"deduplication off": func() *PushService { return NewPushService(newServiceTestLogger(t), nil) },
		"deduplication on": func() *PushService {
			return NewPushService(newServiceTestLogger(t), newMockStorage(), WithDedup(true))
		},
	}
	for name, newService := range services {
		t.Run(name, func(t *testing.T) {
			ps := newService()
			require.NoError(t, ps.Start(context.Background()))
			t.Cleanup(func() { assert.NoError(t, ps.Stop(context.Background())) })
			ctxA, ctxB := tenantTestContext(testTenantA), tenantTestContext(testTenantB)
			_, err := ps.CreateChannel(ctxA, "orders")
			require.NoError(t, err)

			stats, err := ps.GetDedupStats(ctxA, "orders")
			require.NoError(t, err)
			assert.Equal(t, "orders", stats.Channel)

			for _, channel := range []string{"orders", "nobody-has-this"} {
				_, want := ps.GetChannel(ctxB, channel)
				require.True(t, IsChannelNotFound(want), "got %v", want)
				stats, err = ps.GetDedupStats(ctxB, channel)
				require.True(t, IsChannelNotFound(err), "got %v", err)
				assert.Equal(t, want.Error(), err.Error())
				assert.Nil(t, stats)
			}
		})
	}
}

// startFileDedupService returns a running service that deduplicates in stor.
func startFileDedupService(t *testing.T, stor storage.Storage) *PushService {
	t.Helper()
	ps := NewPushService(newServiceTestLogger(t), stor, WithDedup(true))
	require.NoError(t, ps.Start(context.Background()))
	t.Cleanup(func() { _ = ps.Stop(context.Background()) })
	return ps
}

// newFileStorage returns the file backend, which turns a key into a path.
func newFileStorage(t *testing.T) storage.Storage {
	t.Helper()
	config := file.DefaultConfig()
	config.DataDir = t.TempDir()
	stor, err := file.New(config, newServiceTestLogger(t))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, stor.Close()) })
	return stor
}

// TestDedup_FileBackendKeepsTenantsApart pins that no channel name and no
// deduplication key reaches the record of another tenant through a path.
func TestDedup_FileBackendKeepsTenantsApart(t *testing.T) {
	const victimChannel, victimKey = "orders", "same"
	attacks := map[string]struct{ channel, key string }{
		"dot segment channel":   {"..", testTenantA + "/" + victimChannel + "/" + victimKey},
		"dot segments in key":   {"orders", "../../" + testTenantA + "/" + victimChannel + "/" + victimKey},
		"current directory":     {".", "../" + testTenantA + "/" + victimChannel + "/" + victimKey},
		"same channel and key":  {victimChannel, victimKey},
		"dot segment key alone": {"orders", ".."},
	}
	for name, attack := range attacks {
		t.Run(name, func(t *testing.T) {
			ps := startFileDedupService(t, newFileStorage(t))
			ctxA, ctxB := tenantTestContext(testTenantA), tenantTestContext(testTenantB)
			publish := func(ctx context.Context, channel, key string) bool {
				_, err := ps.CreateChannel(ctx, channel)
				if !IsChannelExists(err) {
					require.NoError(t, err)
				}
				result, err := ps.Publish(ctx, channel, "x", WithDedupKey(key))
				require.NoError(t, err)
				return result.IsDuplicate
			}

			assert.False(t, publish(ctxA, victimChannel, victimKey))
			assert.False(t, publish(ctxB, attack.channel, attack.key))
			assert.True(t, publish(ctxB, attack.channel, attack.key), "the key is recorded for its own tenant")

			stats, err := ps.GetDedupStats(ctxA, victimChannel)
			require.NoError(t, err)
			assert.Equal(t, int64(1), stats.TotalMessages)
			assert.Zero(t, stats.TotalDuplicates)
		})
	}
}

// TestDedup_EarlierRecordsBelongToNobody pins that a record written before
// channels had an owner is neither counted nor matched for a tenant whose name
// is the first part of the old channel name.
func TestDedup_EarlierRecordsBelongToNobody(t *testing.T) {
	stor := newFileStorage(t)
	record, err := json.Marshal(&DedupEntry{Count: 3, FirstSeen: time.Now(), LastSeen: time.Now(), MessageID: "old"})
	require.NoError(t, err)
	require.NoError(t, stor.Set([]byte("_push/dedup/"+testTenantA+"/orders/same"), record))

	ps := startFileDedupService(t, stor)
	ctx := tenantTestContext(testTenantA)
	_, err = ps.CreateChannel(ctx, "orders")
	require.NoError(t, err)
	stats, err := ps.GetDedupStats(ctx, "orders")
	require.NoError(t, err)
	assert.Zero(t, stats.TotalMessages)

	result, err := ps.Publish(ctx, "orders", "x", WithDedupKey("same"))
	require.NoError(t, err)
	assert.False(t, result.IsDuplicate)
}

// TestMessageClone_KeepsItsTenant pins that the clone of a tenant's message
// goes to that tenant's channel and not to one of the same bare name.
func TestMessageClone_KeepsItsTenant(t *testing.T) {
	ps := startTenantTestService(t)
	ctxA, ctxB := tenantTestContext(testTenantA), tenantTestContext(testTenantB)
	clients := make([]*Client, 0, 2)
	for _, ctx := range []context.Context{ctxA, ctxB} {
		sub, err := ps.Subscribe(ctx, "orders")
		require.NoError(t, err)
		client, ok := ps.GetSubscriptionClient(ctx, sub.ID)
		require.True(t, ok)
		clients = append(clients, client)
	}
	_, err := ps.Publish(ctxA, "orders", "x")
	require.NoError(t, err)
	msg := receiveMessage(t, clients[0])

	require.NoError(t, ps.GetHub().Broadcast(msg.Clone()))
	assert.Equal(t, msg.ID, receiveMessage(t, clients[0]).ID)
	assert.Empty(t, clients[1].Send)
}

// TestBroadcast_WithoutChannelSkipsTenantClients pins that a message that names
// no channel reaches the clients that belong to no tenant and none that belongs
// to one, also when the tenant's client has lost its channel or was refused it.
func TestBroadcast_WithoutChannelSkipsTenantClients(t *testing.T) {
	ps := startTenantTestService(t)
	hub := ps.GetHub()
	ctx := tenantTestContext(testTenantA)

	subscribed := mustSubscriptionClient(ctx, t, ps, mustSubscribe(ctx, t, ps, "orders").ID)

	unsubscribed := NewClient("unsubscribed", DefaultBufferSize)
	gone := tenantKey{tenant: testTenantA, name: "gone"}.hubKey()
	require.NoError(t, hub.RegisterAndSubscribe(unsubscribed, gone))
	require.NoError(t, hub.UnsubscribeFromChannel(unsubscribed, gone))

	refused := NewClient("refused", DefaultBufferSize)
	full := tenantKey{tenant: testTenantA, name: "full"}.hubKey()
	_, err := hub.CreateChannel(full, WithMaxSubscribers(1))
	require.NoError(t, err)
	require.NoError(t, hub.RegisterAndSubscribe(NewClient("first", DefaultBufferSize), full))
	require.ErrorIs(t, hub.RegisterAndSubscribe(refused, full), ErrMaxSubscribersReached)

	plain := NewClient("plain", DefaultBufferSize)
	require.NoError(t, hub.RegisterAndSubscribe(plain, "plain-channel"))

	// The hub handles broadcasts in order, so when the second has arrived at
	// the plain client the first was offered to every client.
	for _, payload := range []string{"first", "second"} {
		require.NoError(t, hub.Broadcast(&Message{Type: MessageTypeNotification, Payload: []byte(payload)}))
	}
	assert.Equal(t, "first", string(receiveMessage(t, plain).Payload))
	assert.Equal(t, "second", string(receiveMessage(t, plain).Payload))
	assert.Empty(t, subscribed.Send, "a tenant's subscriber")
	assert.Empty(t, unsubscribed.Send, "a tenant's client with no channel left")
	assert.Empty(t, refused.Send, "a tenant's client that was refused its channel")
}

// TestHubSubscribe_ChannelOfAnotherTenantRefused pins that a client of one
// tenant gets no channel of another, and keeps what it had.
func TestHubSubscribe_ChannelOfAnotherTenantRefused(t *testing.T) {
	hub := startTenantTestService(t).GetHub()
	own := tenantKey{tenant: testTenantA, name: "orders"}.hubKey()
	foreign := tenantKey{tenant: testTenantB, name: "orders"}.hubKey()
	client := NewClient("client", DefaultBufferSize)
	require.NoError(t, hub.RegisterAndSubscribe(client, own))

	err := hub.RegisterAndSubscribe(client, foreign)
	require.Error(t, err)
	var refusal *errors.QBError
	require.True(t, stderrors.As(err, &refusal), "got %v", err)
	assert.Equal(t, errors.ErrForbidden, refusal.Code)
	assert.Equal(t, "push.handleSubscribe", refusal.Op)
	var cross *tenantctx.CrossTenantError
	require.True(t, stderrors.As(err, &cross), "got %v", err)
	assert.Equal(t, testTenantA, cross.CallerTenant)
	assert.Equal(t, testTenantB, cross.TargetTenant)
	_, found, err := hub.getChannelE(foreign)
	require.NoError(t, err)
	assert.False(t, found, "a refused subscription creates no channel")

	require.NoError(t, hub.RegisterAndSubscribe(client, "plain-channel"), "a channel of no tenant is open to it")
	require.NoError(t, hub.Broadcast(&Message{ID: "kept", Type: MessageTypeNotification, Channel: "orders", hubKey: own}))
	assert.Equal(t, "kept", receiveMessage(t, client).ID)
}

// TestRestart_ForgetsChannels pins that the channels the hub dropped when the
// service stopped are not found after it starts again.
func TestRestart_ForgetsChannels(t *testing.T) {
	ps := startTenantTestService(t)
	ctx := tenantTestContext(testTenantA)
	_, err := ps.CreateChannel(ctx, "orders", WithMaxHistory(7))
	require.NoError(t, err)
	require.NoError(t, ps.Stop(context.Background()))
	require.NoError(t, ps.Start(context.Background()))

	_, err = ps.GetChannel(ctx, "orders")
	assert.True(t, IsChannelNotFound(err), "GetChannel: got %v", err)
	_, err = ps.GetDedupStats(ctx, "orders")
	assert.True(t, IsChannelNotFound(err), "GetDedupStats: got %v", err)
	_, err = ps.Publish(ctx, "orders", "x")
	assert.True(t, IsChannelNotFound(err), "Publish: got %v", err)
}

// TestGetChannel_HubDecidesExistence pins that metadata the service still holds
// does not stand in for a channel the hub no longer has.
func TestGetChannel_HubDecidesExistence(t *testing.T) {
	ps := startTenantTestService(t)
	ctx := tenantTestContext(testTenantA)
	_, err := ps.CreateChannel(ctx, "orders")
	require.NoError(t, err)
	require.NoError(t, ps.GetHub().DeleteChannel(tenantKey{tenant: testTenantA, name: "orders"}.hubKey()))

	_, err = ps.GetChannel(ctx, "orders")
	assert.True(t, IsChannelNotFound(err), "got %v", err)
}

// TestChannel_ReturnedValueIsACopy pins that a caller that changes the channel
// it was given changes nothing the service keeps.
func TestChannel_ReturnedValueIsACopy(t *testing.T) {
	ps := startTenantTestService(t)
	ctx := tenantTestContext(testTenantA)
	created, err := ps.CreateChannel(ctx, "created")
	require.NoError(t, err)
	created.Codec = "changed"
	mustSubscribe(ctx, t, ps, "subscribed")

	for _, name := range []string{"created", "subscribed"} {
		for range 3 {
			channel, err := ps.GetChannel(ctx, name)
			require.NoError(t, err)
			assert.NotEqual(t, "changed", channel.Codec, name)
			channel.Codec = "changed"
		}
	}
}

// TestGetDedupStats_ConcurrentCalls is for the race detector: the counts of a
// channel are not written into a value that another call reads.
func TestGetDedupStats_ConcurrentCalls(t *testing.T) {
	ps := startTenantTestService(t)
	ctx := tenantTestContext(testTenantA)
	_, err := ps.CreateChannel(ctx, "orders")
	require.NoError(t, err)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				_, err := ps.GetDedupStats(ctx, "orders")
				assert.NoError(t, err)
			}
		}()
	}
	wg.Wait()
}

// TestHubChannel_OwnerIsNotExported pins that a holder of a hub channel has no
// field to change its owner through.
func TestHubChannel_OwnerIsNotExported(t *testing.T) {
	hubChannel := reflect.TypeOf(HubChannel{})
	field, ok := hubChannel.FieldByName("tenant")
	require.True(t, ok)
	assert.False(t, field.IsExported())
	_, ok = hubChannel.FieldByName("Tenant")
	assert.False(t, ok)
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
