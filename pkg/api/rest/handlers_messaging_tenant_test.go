//go:build rest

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

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/messaging"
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

// messagingRoute is one messaging handler and how a request names its object.
type messagingRoute struct {
	handler func(*Server) http.HandlerFunc
	param   string // the URL parameter that names the object; empty when the body does
	sub     bool   // the object is a subscription
	body    string // OBJECT stands for the object's name
}

func (rt messagingRoute) serve(ctx context.Context, server *Server, object string) *httptest.ResponseRecorder {
	rctx := chi.NewRouteContext()
	if rt.param != "" {
		rctx.URLParams.Add(rt.param, object)
	}
	body := strings.ReplaceAll(rt.body, "OBJECT", object)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/messaging", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	rt.handler(server)(w, req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx)))
	return w
}

// TestMessaging_OtherTenantNotFound_PerProtocol pins that every REST call on a
// channel or subscription of another tenant answers as one on an object that
// does not exist.
// answerText is a response body without the time it was written.
func answerText(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), "body: %s", w.Body.String())
	delete(body, "timestamp")
	text, err := json.Marshal(body)
	require.NoError(t, err)
	return string(text)
}

func TestMessaging_OtherTenantNotFound_PerProtocol(t *testing.T) {
	routes := map[string]messagingRoute{
		"get": {param: "name",
			handler: func(s *Server) http.HandlerFunc { return s.HandleGetMessagingChannel }},
		"delete": {param: "name",
			handler: func(s *Server) http.HandlerFunc { return s.HandleDeleteMessagingChannel }},
		"unsubscribe": {param: "id", sub: true,
			handler: func(s *Server) http.HandlerFunc { return s.HandleMessagingUnsubscribe }},
		"publish": {param: "channel", body: `{"payload":{"id":1}}`,
			handler: func(s *Server) http.HandlerFunc { return s.HandleMessagingPublish }},
		"publish delta": {param: "channel", body: `{"old":{"id":1},"new":{"id":2}}`,
			handler: func(s *Server) http.HandlerFunc { return s.HandleMessagingPublishDelta }},
		"channel statistics": {param: "channel",
			handler: func(s *Server) http.HandlerFunc { return s.HandleMessagingChannelStats }},
		"dedup statistics": {param: "channel",
			handler: func(s *Server) http.HandlerFunc { return s.HandleMessagingDedupStats }},
	}
	statistics := messagingRoute{handler: func(s *Server) http.HandlerFunc { return s.HandleMessagingStats }}
	subscribe := messagingRoute{body: `{"channel":"OBJECT"}`,
		handler: func(s *Server) http.HandlerFunc { return s.HandleMessagingSubscribe }}
	watch := messagingRoute{body: `{"key_prefix":"OBJECT"}`,
		handler: func(s *Server) http.HandlerFunc { return s.HandleMessagingWatch }}

	newServer := func(t *testing.T, svc messaging.Service) *Server {
		t.Helper()
		server, mock, cleanup := setupMockServer(t)
		t.Cleanup(cleanup)
		mock.On("Messaging").Return(svc)
		return server
	}

	for name, rt := range routes {
		t.Run(name, func(t *testing.T) {
			svc, sub := ownedMessaging(t)
			server := newServer(t, svc)
			object, absent := ownedChannel, missingChannel
			if rt.sub {
				object, absent = sub, missingSubscription
			}

			owned := rt.serve(messagingTenant("tenant-b"), server, object)
			missing := rt.serve(messagingTenant("tenant-b"), server, absent)
			assert.GreaterOrEqual(t, owned.Code, http.StatusBadRequest, "body: %s", owned.Body.String())
			assert.Equal(t, missing.Code, owned.Code)
			assert.Equal(t, answerText(t, missing), strings.ReplaceAll(answerText(t, owned), object, absent))
			requireOwnerUntouched(t, svc)
		})
	}

	// A subscribe to a name nobody has opens a channel of that name, so one to
	// another tenant's channel opens the caller's own.
	t.Run("subscribe", func(t *testing.T) {
		svc, _ := ownedMessaging(t)
		w := subscribe.serve(messagingTenant("tenant-b"), newServer(t, svc), ownedChannel)
		require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
		channel, err := svc.GetChannel(messagingTenant("tenant-b"), ownedChannel)
		require.NoError(t, err)
		assert.EqualValues(t, 1, channel.Subscribers)
		requireOwnerUntouched(t, svc)
	})

	t.Run("watch", func(t *testing.T) {
		svc, _ := ownedMessaging(t)
		server := newServer(t, svc)
		tenants := []string{"tenant-a", "tenant-b"}
		for _, tenant := range tenants {
			w := watch.serve(messagingTenant(tenant), server, "/orders/")
			require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
		}
		for _, tenant := range tenants {
			channel, err := svc.GetChannel(messagingTenant(tenant), "watch:/orders/")
			require.NoError(t, err)
			assert.EqualValues(t, 1, channel.Subscribers, "%s shares its watch", tenant)
		}
	})

	t.Run("statistics", func(t *testing.T) {
		svc, _ := ownedMessaging(t)
		w := statistics.serve(messagingTenant("tenant-b"), newServer(t, svc), "")
		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		var stats map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stats))
		assert.EqualValues(t, 0, stats["total_channels"])
		assert.EqualValues(t, 0, stats["total_subscriptions"])
	})

	t.Run("no tenant", func(t *testing.T) {
		svc, sub := ownedMessaging(t)
		server := newServer(t, svc)
		for name, rt := range routes {
			object := ownedChannel
			if rt.sub {
				object = sub
			}
			w := rt.serve(context.Background(), server, object)
			assert.Equal(t, http.StatusForbidden, w.Code, "%s: %s", name, w.Body.String())
		}
		w := statistics.serve(context.Background(), server, "")
		assert.Equal(t, http.StatusForbidden, w.Code, "statistics: %s", w.Body.String())
		w = subscribe.serve(context.Background(), server, ownedChannel)
		assert.Equal(t, http.StatusForbidden, w.Code, "subscribe: %s", w.Body.String())
		requireOwnerUntouched(t, svc)
	})
}
