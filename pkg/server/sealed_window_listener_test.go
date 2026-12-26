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

package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/sealedwindow"
)

const (
	sealedGRPCBarrierStatus = "/qrdb.v1.QRDBService/BarrierStatus"
	sealedGRPCBarrierInit   = "/qrdb.v1.QRDBService/BarrierInitialize"
	sealedGRPCKVGet         = "/qrdb.v1.QRDBService/Get"
)

// sealedWindowListeners is a sealed node that serves its sealed-phase
// listeners, and the clients to call them with.
type sealedWindowListeners struct {
	srv  *Server
	rest *http.Client
	base string
	grpc *ggrpc.ClientConn
}

// newSealedWindowListeners boots a sealed node and serves its sealed window
// up to the wait for the unseal, so that a test decides when the window is
// torn down.
func newSealedWindowListeners(t *testing.T) *sealedWindowListeners {
	t.Helper()
	cfg := NewSealedBootTestConfig(t)
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init")
	t.Cleanup(func() { assert.NoError(t, srv.stopQRDBNode(), "stopping the qrdb node") })
	require.True(t, srv.qrdbNode.IsSealed(), "the node must boot sealed")

	issued := httptest.NewTLSServer(http.NotFoundHandler())
	defer issued.Close()
	roots := x509.NewCertPool()
	roots.AddCert(issued.Certificate())
	srv.tlsConfig = &tls.Config{Certificates: issued.TLS.Certificates, MinVersion: tls.VersionTLS13}
	cfg.Security.TLSEnabled = true
	clientTLS := &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS13}

	t.Cleanup(func() { assert.NoError(t, srv.stopSealedTransports(), "stopping the sealed listeners") })
	require.NoError(t, srv.serveSealedWindow())

	conn, err := ggrpc.NewClient("unix://"+cfg.Server.Unix.Socket,
		ggrpc.WithTransportCredentials(credentials.NewTLS(clientTLS.Clone())))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })

	transport := &http.Transport{TLSClientConfig: clientTLS}
	t.Cleanup(transport.CloseIdleConnections)
	return &sealedWindowListeners{
		srv:  srv,
		rest: &http.Client{Transport: transport, Timeout: 30 * time.Second},
		base: "https://" + srv.RESTAddr().String(),
		grpc: conn,
	}
}

// callREST returns the status and body of a REST call.
func (l *sealedWindowListeners) callREST(t *testing.T, method, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, l.base+path, strings.NewReader("{}"))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := l.rest.Do(req)
	require.NoError(t, err, "%s %s", method, path)
	defer func() { assert.NoError(t, resp.Body.Close()) }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// callGRPC invokes method with an empty request.
func (l *sealedWindowListeners) callGRPC(t *testing.T, method string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	return l.grpc.Invoke(ctx, method, &emptypb.Empty{}, &emptypb.Empty{})
}

const sealedRESTEnvelope = `{"error":"barrier sealed","code":"SEALED"}`

// TestSealedWindowListeners_ServeTheSealedNodesBarrier: while the node is
// sealed its listeners report the barrier status and pass a barrier
// initialization on to the barrier service, and refuse a verb outside the
// allowlist.
func TestSealedWindowListeners_ServeTheSealedNodesBarrier(t *testing.T) {
	l := newSealedWindowListeners(t)

	t.Run("REST", func(t *testing.T) {
		code, body := l.callREST(t, http.MethodGet, "/v1/barrier/status")
		assert.Equal(t, http.StatusOK, code, "barrier status: %s", body)
		assert.Contains(t, body, `"sealed":true`)

		// An empty request is not a valid initialization; the barrier service
		// says so, not the gate.
		_, body = l.callREST(t, http.MethodPost, "/v1/barrier/initialize")
		assert.NotContains(t, body, "SEALED", "barrier initialize must reach the barrier service")
		assert.NotContains(t, body, "404 page not found")

		code, body = l.callREST(t, http.MethodGet, "/api/v1/kms/keys")
		assert.Equal(t, http.StatusServiceUnavailable, code)
		assert.Equal(t, sealedRESTEnvelope, body)
	})

	t.Run("gRPC", func(t *testing.T) {
		require.Contains(t, sealedwindow.GRPCFullMethodAllowlist(), sealedGRPCBarrierStatus)
		require.Contains(t, sealedwindow.GRPCFullMethodAllowlist(), sealedGRPCBarrierInit)
		assert.NoError(t, l.callGRPC(t, sealedGRPCBarrierStatus))

		err := l.callGRPC(t, sealedGRPCBarrierInit)
		require.Error(t, err, "an empty initialization is refused by the barrier service")
		assert.NotContains(t, []codes.Code{codes.Unavailable, codes.Unimplemented}, status.Code(err),
			"barrier initialize must reach the barrier service: %v", err)

		assert.Equal(t, codes.Unavailable, status.Code(l.callGRPC(t, sealedGRPCKVGet)))
	})

	assert.True(t, l.srv.qrdbNode.IsSealed(), "the refused initializations leave the barrier sealed")
}

// TestSealedWindowListeners_RefuseEverythingOnceUnsealed: between the unseal
// and the teardown the same listeners refuse every request, the allowlisted
// verbs included: nothing on them authenticates a caller.
func TestSealedWindowListeners_RefuseEverythingOnceUnsealed(t *testing.T) {
	l := newSealedWindowListeners(t)
	code, body := l.callREST(t, http.MethodGet, "/v1/barrier/status")
	require.Equal(t, http.StatusOK, code, "sealed barrier status: %s", body)
	require.NoError(t, l.callGRPC(t, sealedGRPCBarrierStatus))

	driveBarrierInitialize(t, l.srv)
	require.False(t, l.srv.qrdbNode.IsSealed(), "the first-boot ceremony unseals the barrier")

	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/v1/barrier/status"},
		{http.MethodGet, "/api/v1/barrier/status"},
		{http.MethodPost, "/v1/barrier/initialize"},
		{http.MethodPost, "/v1/barrier/unseal"},
		{http.MethodPost, "/api/v1/barrier/unseal"},
		{http.MethodPost, "/v1/barrier/officers"},
		{http.MethodGet, "/api/v1/kms/keys"},
	} {
		code, body := l.callREST(t, r.method, r.path)
		assert.Equal(t, http.StatusServiceUnavailable, code, "%s %s after the unseal: %s", r.method, r.path, body)
	}
	for _, method := range []string{sealedGRPCBarrierStatus, sealedGRPCBarrierInit, sealedGRPCKVGet} {
		assert.Equal(t, codes.Unavailable, status.Code(l.callGRPC(t, method)), "%s after the unseal", method)
	}
}

// TestSealedWindowListeners_UnsealDoesNotWaitForItself: a verb that changes
// the barrier's state takes the window's admission alone; a REST one passes
// the listener's gate and then go-qrdb's own handler, which must not wait for
// the admission the request already holds.
func TestSealedWindowListeners_UnsealDoesNotWaitForItself(t *testing.T) {
	l := newSealedWindowListeners(t)
	for _, path := range []string{
		"/v1/barrier/unseal", "/api/v1/barrier/unseal", "/v1/barrier/initialize",
		"/v1/barrier/quorum/submit", "/v1/barrier/shares/submit",
	} {
		l.callREST(t, http.MethodPost, path)
	}
	code, body := l.callREST(t, http.MethodGet, "/v1/barrier/status")
	assert.Equal(t, http.StatusOK, code, "the window still serves: %s", body)
}
