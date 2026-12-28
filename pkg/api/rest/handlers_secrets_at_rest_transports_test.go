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
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// atRestTransports serve the REST router the two ways a node does: HTTP over
// TCP, and HTTP/3 over QUIC.
var atRestTransports = []struct {
	name       string
	protoMajor int
	serve      func(t *testing.T, handler http.Handler) (*http.Client, string)
}{
	{"HTTP over TCP", 1, func(t *testing.T, handler http.Handler) (*http.Client, string) {
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		return server.Client(), server.URL
	}},
	{"HTTP/3 over QUIC", 3, serveOverHTTP3},
}

// atRestRequest sends one request and returns the response with its body.
func atRestRequest(t *testing.T, client *http.Client, method, url string, body []byte) (*http.Response, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	answer, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, string(answer)
}

// TestSecretsRoutes_AtRestRefusesEveryValueOperation: through the node's own
// routes, over TCP and over HTTP/3, each operation that reads or writes a
// value answers 412 and names the settings to change.
func TestSecretsRoutes_AtRestRefusesEveryValueOperation(t *testing.T) {
	const secret = "/api/v1/secrets/app/db-password"
	value := mustJSON(t, map[string]interface{}{"data": []byte("v")})
	operations := []struct {
		name   string
		method string
		target string
		body   []byte
		mock   string
	}{
		{"store", http.MethodPost, secret, value, "StoreSecret"},
		{"rotate", http.MethodPost, secret + "?action=rotate", value, "RotateSecret"},
		{"roll back", http.MethodPost, secret + "?action=rollback", mustJSON(t, map[string]uint64{"version": 1}), "RollbackSecret"},
		{"ensure", http.MethodPost, secret + "/ensure", mustJSON(t, map[string]interface{}{"length": 8, "encoding": secrets.EncodingHex}), "EnsureSecret"},
		{"get", http.MethodGet, secret, nil, "GetSecret"},
		{"get version", http.MethodGet, secret + "?version=1", nil, "GetSecret"},
		{"get by prefix", http.MethodGet, "/api/v1/secrets-prefix/app/", nil, "GetSecretsByPrefix"},
		{"list", http.MethodGet, "/api/v1/secrets/", nil, "ListSecrets"},
		{"watch", http.MethodGet, "/api/v1/secrets-watch/app/", nil, "WatchSecretsByPrefix"},
		{"update status", http.MethodPut, secret + "/status", mustJSON(t, map[string]string{"status": "disabled"}), "UpdateSecretStatus"},
		{"enable", http.MethodPost, secret + "/enable", nil, "UpdateSecretStatus"},
		{"disable", http.MethodPost, secret + "/disable", nil, "UpdateSecretStatus"},
	}
	for _, transport := range atRestTransports {
		t.Run(transport.name, func(t *testing.T) {
			server, mockService, cleanup := setupMockServer(t)
			t.Cleanup(cleanup)
			client, baseURL := transport.serve(t, server.router)
			for _, op := range operations {
				t.Run(op.name, func(t *testing.T) {
					refusal := &errors.QBError{Code: errors.ErrPreconditionFailed, Op: "Manager." + op.mock, Err: secrets.ErrAtRestEncryptionRequired}
					mockService.On(op.mock, mock.Anything, mock.Anything).Return(nil, refusal).Once()

					resp, body := atRestRequest(t, client, op.method, baseURL+op.target, op.body)

					assert.Equal(t, transport.protoMajor, resp.ProtoMajor)
					assert.Equal(t, http.StatusPreconditionFailed, resp.StatusCode)
					assert.NotContains(t, resp.Header.Get("Content-Type"), "event-stream")
					assert.Contains(t, body, "precondition_failed")
					assert.Contains(t, body, "seal.enabled")
					assert.Contains(t, body, "seal.strategy")
					mockService.AssertExpectations(t)
				})
			}
		})
	}
}

// TestSecretsRoutes_AtRestCleanupWorks: listing versions, deleting and
// destroying reach the service and answer 200 over TCP and over HTTP/3.
func TestSecretsRoutes_AtRestCleanupWorks(t *testing.T) {
	const (
		id     = "app/db-password"
		secret = "/api/v1/secrets/" + id
	)
	operations := []struct {
		name    string
		method  string
		target  string
		destroy bool
		list    bool
	}{
		{name: "list versions", method: http.MethodGet, target: "/api/v1/secrets-versions/" + id, list: true},
		{name: "list versions by query", method: http.MethodGet, target: secret + "?versions=true", list: true},
		{name: "delete", method: http.MethodDelete, target: secret},
		{name: "destroy", method: http.MethodDelete, target: secret + "?destroy=true", destroy: true},
		{name: "destroy by action", method: http.MethodPost, target: secret + "?action=destroy", destroy: true},
	}
	for _, transport := range atRestTransports {
		t.Run(transport.name, func(t *testing.T) {
			server, mockService, cleanup := setupMockServer(t)
			t.Cleanup(cleanup)
			client, baseURL := transport.serve(t, server.router)
			for _, op := range operations {
				t.Run(op.name, func(t *testing.T) {
					if op.list {
						mockService.On("ListSecretVersions", mock.Anything, mock.MatchedBy(func(req *service.ListSecretVersionsRequest) bool {
							return req.SecretID == id
						})).Return(&service.ListSecretVersionsResponse{Versions: []*service.SecretVersion{{Version: 7}}}, nil).Once()
					} else {
						mockService.On("DeleteSecret", mock.Anything, &service.DeleteSecretRequest{SecretID: id, PermanentlyDelete: op.destroy}).
							Return(&service.DeleteSecretResponse{SecretID: id, Deleted: true}, nil).Once()
					}

					resp, body := atRestRequest(t, client, op.method, baseURL+op.target, nil)

					assert.Equal(t, transport.protoMajor, resp.ProtoMajor)
					assert.Equal(t, http.StatusOK, resp.StatusCode, body)
					if op.list {
						assert.Contains(t, body, `"version":7`)
					} else {
						assert.Contains(t, body, `"deleted":true`)
					}
					mockService.AssertExpectations(t)
				})
			}
		})
	}
}
