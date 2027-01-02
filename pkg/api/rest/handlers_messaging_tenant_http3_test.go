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
	"crypto/tls"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/quic-go/quic-go/http3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/messaging"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage/file"
	messagingsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/messaging"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	quictransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/quic"
)

// serveMessagingHTTP3 serves the routes over svc on HTTP/3, each bearer token
// stamped as a principal of the tenant tokens names, and returns a function
// that makes the SDK client of one token over the QUIC transport.
func serveMessagingHTTP3(t *testing.T, svc messaging.Service, tokens map[string]string) func(token string) messagingsdk.Client {
	t.Helper()
	server, mockService, cleanup := setupMockServer(t)
	t.Cleanup(cleanup)
	mockService.On("Messaging").Return(svc)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, err := extractBearerToken(r)
		tenant, known := tokens[token]
		if err != nil || !known || r.ProtoMajor != 3 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		subject := interfaces.Subject{ID: "user-of-" + tenant, TenantID: tenant, Authenticated: true}
		server.router.ServeHTTP(w, r.WithContext(injectPrincipal(r.Context(), subject, nil)))
	})

	packetConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	cert, roots := newHTTP3InteropCertificate(t)
	h3 := &http3.Server{Handler: handler, TLSConfig: http3.ConfigureTLSConfig(&tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
	})}
	served := make(chan error, 1)
	go func() { served <- h3.Serve(packetConn) }()
	t.Cleanup(func() {
		assert.NoError(t, h3.Close())
		assert.ErrorIs(t, <-served, http.ErrServerClosed)
		assert.NoError(t, packetConn.Close())
	})

	return func(token string) messagingsdk.Client {
		tr, err := quictransport.New(&sdktransport.Config{
			Address: packetConn.LocalAddr().String(), Timeout: 10 * time.Second,
			TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots},
		}, quictransport.WithAuthToken(token))
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, tr.Close()) })
		return messagingsdk.NewClient(tr)
	}
}

// ownedMessagingWithDedup is ownedMessaging on a service with deduplication
// on: the statistics route refuses its owner too when it is off.
func ownedMessagingWithDedup(t *testing.T) (*messaging.PushService, string) {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	storeConfig := file.DefaultConfig()
	storeConfig.DataDir = t.TempDir()
	storeConfig.SyncWrites = false
	store, err := file.New(storeConfig, log)
	require.NoError(t, err)
	svc := messaging.NewPushService(log, store, messaging.WithDedup(true))
	require.NoError(t, svc.Start(context.Background()))
	t.Cleanup(func() {
		assert.NoError(t, svc.Stop(context.Background()))
		assert.NoError(t, store.Close())
	})

	owner := messagingTenant("tenant-a")
	_, err = svc.CreateChannel(owner, ownedChannel)
	require.NoError(t, err)
	sub, err := svc.Subscribe(owner, ownedChannel)
	require.NoError(t, err)
	return svc, sub.ID
}

// TestMessaging_TwoTenantsOverHTTP3 pins that over QUIC the tenant of the
// caller decides: a channel's owner reaches it, and a caller of another tenant
// gets not found for the same call.
func TestMessaging_TwoTenantsOverHTTP3(t *testing.T) {
	svc, sub := ownedMessagingWithDedup(t)
	client := serveMessagingHTTP3(t, svc, map[string]string{"token-a": "tenant-a", "token-b": "tenant-b"})
	owner, other := client("token-a"), client("token-b")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	// In the order the owner can make them: the last two remove the objects.
	calls := []struct {
		name string
		call func(c messagingsdk.Client) error
	}{
		{"get", func(c messagingsdk.Client) error {
			_, err := c.GetChannel(ctx, ownedChannel)
			return err
		}},
		{"channel statistics", func(c messagingsdk.Client) error {
			_, err := c.GetChannelStats(ctx, ownedChannel)
			return err
		}},
		{"dedup statistics", func(c messagingsdk.Client) error {
			_, err := c.GetDedupStats(ctx, ownedChannel)
			return err
		}},
		{"publish", func(c messagingsdk.Client) error {
			return c.Publish(ctx, &messagingsdk.PublishRequest{Channel: ownedChannel, Payload: []byte(`{}`)})
		}},
		{"publish delta", func(c messagingsdk.Client) error {
			return c.PublishDelta(ctx, &messagingsdk.PublishDeltaRequest{
				Channel: ownedChannel, Old: map[string]any{"id": 1}, New: map[string]any{"id": 2}})
		}},
		{"unsubscribe", func(c messagingsdk.Client) error { return c.Unsubscribe(ctx, sub) }},
		{"delete", func(c messagingsdk.Client) error { return c.DeleteChannel(ctx, ownedChannel) }},
	}
	for _, c := range calls {
		err := c.call(other)
		assert.True(t, sdkerrors.IsNotFound(err), "%s by the other tenant: %v", c.name, err)
	}
	requireOwnerUntouched(t, svc)
	for _, c := range calls {
		assert.NoError(t, c.call(owner), "%s by the owner", c.name)
	}
}
