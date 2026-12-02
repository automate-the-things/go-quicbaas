//go:build rest && quicbaas_stomp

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

package apimodule

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

func stompTestFrame(command string, headers map[string]string, body string) []byte {
	var b strings.Builder
	b.WriteString(command + "\n")
	for k, v := range headers {
		b.WriteString(k + ":" + v + "\n")
	}
	b.WriteString("\n" + body)
	b.WriteByte(0)
	return []byte(b.String())
}

// stompConnect dials url as token and completes the STOMP CONNECT.
func stompConnect(t *testing.T, url, token string) *websocket.Conn {
	t.Helper()
	conn, status, err := dialWebSocket(t, url, []string{"stomp"}, bearer(token))
	require.NoError(t, err)
	require.Equal(t, http.StatusSwitchingProtocols, status)
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "") })
	stompRoundTrip(t, conn, stompTestFrame("CONNECT", map[string]string{"accept-version": "1.2", "host": "localhost"}, ""), "CONNECTED")
	return conn
}

// stompRoundTrip writes frame and requires the reply to start with want.
func stompRoundTrip(t *testing.T, conn *websocket.Conn, frame []byte, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, conn.Write(ctx, websocket.MessageText, frame))
	_, data, err := conn.Read(ctx)
	require.NoError(t, err)
	require.Truef(t, strings.HasPrefix(string(data), want), "got %q, want a %s frame", data, want)
}

// stompSubscribe connects as token and subscribes to destination.
func stompSubscribe(t *testing.T, url, token, destination string) *websocket.Conn {
	t.Helper()
	conn := stompConnect(t, url, token)
	stompRoundTrip(t, conn, stompTestFrame("SUBSCRIBE", map[string]string{"id": "sub-1", "destination": destination, "receipt": "r-sub"}, ""), "RECEIPT")
	return conn
}

// stompPublish connects as token, sends body to destination and requires
// the reply to start with want (RECEIPT or ERROR).
func stompPublish(t *testing.T, url, token, destination, body, want string) {
	t.Helper()
	conn := stompConnect(t, url, token)
	stompRoundTrip(t, conn, stompTestFrame("SEND", map[string]string{"destination": destination, "receipt": "r-send"}, body), want)
}

// readMessage reads one frame from conn within wait.
func readMessage(conn *websocket.Conn, wait time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	_, data, err := conn.Read(ctx)
	return string(data), err
}

func TestWebSocket_PublishNeedsPublishPermission(t *testing.T) {
	url := webSocketURL(t)
	sub := stompSubscribe(t, url, "subscribe-token", "/topic/orders")

	stompPublish(t, url, "subscribe-token", "/topic/orders", "refused-body", "ERROR")
	msg, err := readMessage(sub, 500*time.Millisecond)
	require.Errorf(t, err, "a send without messaging:publish was delivered: %q", msg)
}

func TestWebSocket_PublishWithPublishPermissionIsDelivered(t *testing.T) {
	url := webSocketURL(t)
	sub := stompSubscribe(t, url, "subscribe-token", "/topic/orders")

	stompPublish(t, url, "publish-token", "/topic/orders", "granted-body", "RECEIPT")
	msg, err := readMessage(sub, 5*time.Second)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(msg, "MESSAGE"), "got %q", msg)
	require.Contains(t, msg, "granted-body")
}

func TestWebSocket_TenantsDoNotShareMessages(t *testing.T) {
	url := webSocketURL(t)
	sub := stompSubscribe(t, url, "subscribe-token", "/topic/orders")

	stompPublish(t, url, "tenant-b-token", "/topic/orders", "tenant-b-body", "RECEIPT")
	stompPublish(t, url, "publish-token", "/topic/orders", "tenant-a-body", "RECEIPT")

	msg, err := readMessage(sub, 5*time.Second)
	require.NoError(t, err)
	require.Contains(t, msg, "tenant-a-body", "the first message tenant-a receives must be its own")
	msg, err = readMessage(sub, 500*time.Millisecond)
	require.Errorf(t, err, "tenant-a received a further message: %q", msg)
}
