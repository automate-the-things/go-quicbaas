//go:build rest && !integration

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
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// startedLoginNode is a server booted the way the daemon boots: initialize
// runs the whole lifecycle Start runs, without the daemon's signal handlers; the node serves REST on a loopback listener with the
// operator's TLS, and authorization is enforced. Requests go to that
// listener, so they reach the routes unifiedModuleServerOptions composes,
// behind the node's guard and route exclusions.
type startedLoginNode struct {
	srv    *Server
	root   *x509.Certificate
	client *http.Client
	base   string
}

// startLoginNode boots a server in the production posture. configure edits
// the configuration before Start, as an operator's config file would.
func startLoginNode(t *testing.T, configure ...func(*config.Config)) *startedLoginNode {
	t.Helper()
	cfg := createTestConfig(t)
	certFile, keyFile := writeOperatorPair(t, t.TempDir())
	cfg.Security.TLSEnabled = true
	cfg.Security.TLSClientAuth = false
	cfg.Security.TLSCertFile = certFile
	cfg.Security.TLSKeyFile = keyFile
	cfg.Security.TLSCAFile = certFile
	cfg.Security.RequireAuthz = true
	cfg.CA.KeysDir = filepath.Join(t.TempDir(), "ca-keys")
	cfg.Server.Embedded = false
	cfg.Server.REST.Enabled = true
	cfg.Server.REST.BindAddress = "127.0.0.1"
	cfg.Server.REST.Port = getFreePort(t)
	cfg.Server.GRPC.Enabled = false
	cfg.Server.MCP.Enabled = false
	for _, fn := range configure {
		fn(cfg)
	}

	srv, err := NewServer(cfg)
	require.NoError(t, err)
	// Shutdown is registered before the boot, so a boot that fails half way
	// still releases what it started. initialize is the whole of Start but
	// the daemon's signal handlers, which subscribe the process to SIGINT and
	// SIGTERM for its lifetime and are never unregistered.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		require.NoError(t, srv.Shutdown(ctx), "shutting the node down")
	})
	require.NoError(t, srv.initialize(), "booting the node")
	awaitCond(t, "the node to serve REST with IAM attached", func() bool {
		return srv.IsStarted() && srv.iamReady.Load() && srv.RESTAddr() != nil
	})

	root := diskLeaf(t, certFile)
	roots := x509.NewCertPool()
	roots.AddCert(root)
	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs:    roots,
			ServerName: "localhost",
			MinVersion: tls.VersionTLS13,
		}},
	}
	t.Cleanup(client.CloseIdleConnections)
	base := "https://" + srv.RESTAddr().String()
	if cfg.Security.RequireAuthz {
		status, body := anonymousPermissionRouteStatus(t, client, base)
		require.Equal(t, http.StatusUnauthorized, status, "the node enforces authorization: %s", body)
	}
	return &startedLoginNode{srv: srv, root: root, client: client, base: base}
}

// postJSON posts body (nil for none) to path on the node's REST listener
// with the given headers and returns the status and the response body.
func (n *startedLoginNode) postJSON(t *testing.T, path string, body any, header http.Header) (int, []byte) {
	t.Helper()
	return n.send(t, http.MethodPost, path, body, header)
}

// getWithBearer sends GET path to the node's REST listener with bearer as
// its Authorization and returns the status and the response body.
func (n *startedLoginNode) getWithBearer(t *testing.T, path, bearer string) (int, []byte) {
	t.Helper()
	return n.send(t, http.MethodGet, path, nil, http.Header{"Authorization": {"Bearer " + bearer}})
}

// send sends method path with body (nil for none) and the given headers to
// the node's REST listener and returns the status and the response body.
func (n *startedLoginNode) send(t *testing.T, method, path string, body any, header http.Header) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, n.base+path, reader)
	require.NoError(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := n.client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, data
}

// anonymousPermissionRouteStatus posts the body "x" (valid JSON, not an
// object), unauthenticated, to POST /api/v1/iam/check, a permission route
// (permissions:resolve) the node serves in a build with the rest tag. With
// authorization on the node answers 401; with it off the handler answers 400
// "invalid JSON body".
func anonymousPermissionRouteStatus(t *testing.T, client *http.Client, base string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, base+"/api/v1/iam/check", strings.NewReader(`"x"`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// TestStartLoginNode_AnonymousPermissionRouteRefused checks that the
// fixture's authorization probe tells the two postures apart: with
// authorization required an anonymous call to a permission route is refused
// 401; with it off the same call reaches the handler, which answers 400.
func TestStartLoginNode_AnonymousPermissionRouteRefused(t *testing.T) {
	t.Run("authorization required", func(t *testing.T) {
		n := startLoginNode(t)
		status, body := anonymousPermissionRouteStatus(t, n.client, n.base)
		require.Equal(t, http.StatusUnauthorized, status, body)
	})

	t.Run("authorization off (control)", func(t *testing.T) {
		n := startLoginNode(t, func(cfg *config.Config) { cfg.Security.RequireAuthz = false })
		status, body := anonymousPermissionRouteStatus(t, n.client, n.base)
		require.Equal(t, http.StatusBadRequest, status, body)
		require.Contains(t, body, "invalid JSON body")
	})
}
