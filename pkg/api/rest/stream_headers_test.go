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
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/quic-go/quic-go/http3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// connectionSpecificHeaderFields are the fields that HTTP/2 (RFC 9113
// section 8.2.2) and HTTP/3 (RFC 9114 section 4.2) forbid. A response that
// carries one is malformed.
var connectionSpecificHeaderFields = []string{
	"Connection",
	"Keep-Alive",
	"Proxy-Connection",
	"Transfer-Encoding",
	"Upgrade",
}

func TestSetStreamingResponseHeaders(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
	}{
		{name: "server-sent events", contentType: sseContentType},
		{name: "newline-delimited JSON", contentType: ndjsonContentType},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := http.Header{}
			setStreamingResponseHeaders(h, tt.contentType)

			assert.Equal(t, tt.contentType, h.Get("Content-Type"))
			assert.Equal(t, "no-cache", h.Get("Cache-Control"))
			assert.Equal(t, "no", h.Get("X-Accel-Buffering"))
			for _, field := range connectionSpecificHeaderFields {
				assert.Empty(t, h.Values(field), "%s is forbidden on HTTP/2 and HTTP/3", field)
			}
		})
	}
}

// TestHandleRegistryWatch_OpensOverHTTP3 serves the registry watch with
// quic-go's HTTP/3 server and reads it with quic-go's own HTTP/3 client,
// which is the same client the SDK's QUIC transport uses. The client rejects
// a response that carries a connection-specific header field. A watch that
// sent Connection: keep-alive therefore never opened over QUIC.
func TestHandleRegistryWatch_OpensOverHTTP3(t *testing.T) {
	events := make(chan service.RegistryEvent, 1)
	events <- service.RegistryEvent{Type: service.RegistryEventPut, Instance: service.RegistryServiceInstance{ID: "a", Service: "api", Address: "x:1"}, Revision: 5}
	close(events)
	client, baseURL := serveOverHTTP3(t, registryRouter(t, &stubRegistryService{events: events}))

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/registry/services/api/watch?from_revision=5", nil)
	require.NoError(t, err)
	req.Header.Set("Accept", sseContentType)

	resp, err := client.Do(req)
	require.NoError(t, err, "the HTTP/3 client must accept the watch's response headers")
	defer func() { require.NoError(t, resp.Body.Close()) }()

	assert.Equal(t, 3, resp.ProtoMajor, "response protocol %q is not HTTP/3", resp.Proto)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, sseContentType, resp.Header.Get("Content-Type"))
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), "id: 5\nevent: registry\ndata: {\"type\":\"PUT\"")
}

// serveOverHTTP3 serves handler on a loopback UDP socket with quic-go's
// HTTP/3 server. It uses the posture of the HTTP/3 interop leg (TLS 1.3,
// ALPN "h3"). It returns a client whose RoundTripper is quic-go's HTTP/3
// transport, and the server's base URL.
func serveOverHTTP3(t *testing.T, handler http.Handler) (*http.Client, string) {
	t.Helper()

	packetConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	cert, roots := newHTTP3InteropCertificate(t)
	server := &http3.Server{
		Handler: handler,
		TLSConfig: http3.ConfigureTLSConfig(&tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{cert},
		}),
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(packetConn) }()

	transport := &http3.Transport{TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    roots,
	}}
	t.Cleanup(func() {
		require.NoError(t, transport.Close())
		require.NoError(t, server.Close())
		assert.ErrorIs(t, <-served, http.ErrServerClosed)
		require.NoError(t, packetConn.Close())
	})
	return &http.Client{Transport: transport}, "https://" + packetConn.LocalAddr().String()
}
