//go:build rest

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

package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/shards"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// =============================================================================
// Migration Tests
// =============================================================================

// requireOperationRefused checks a not-implemented answer: the error envelope
// names the operation and the body carries no operation id and no status.
func requireOperationRefused(operation string) func(*testing.T, *httptest.ResponseRecorder) {
	return func(t *testing.T, w *httptest.ResponseRecorder) {
		t.Helper()
		var body map[string]interface{}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
		assert.Equal(t, errors.ErrUnimplemented.String(), body["code"])
		assert.Contains(t, body["error"], operation)
		assert.NotContains(t, body, "operation_id")
		assert.NotContains(t, body, "status")
	}
}

func TestHandleStartMigration(t *testing.T) {
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	tests := []struct {
		name           string
		body           interface{}
		expectedStatus int
		checkResponse  func(*testing.T, *httptest.ResponseRecorder)
	}{
		{
			name: "valid migration is refused",
			body: MigrationRequest{
				SourceShardID: 1,
				TargetShardID: 2,
				EntityTypes:   []string{"users"},
			},
			expectedStatus: http.StatusNotImplemented,
			checkResponse:  requireOperationRefused("cluster migration start"),
		},
		{
			name: "missing source_shard_id",
			body: MigrationRequest{
				TargetShardID: 2,
			},
			expectedStatus: http.StatusBadRequest,
		},
		{
			name: "missing target_shard_id",
			body: MigrationRequest{
				SourceShardID: 1,
			},
			expectedStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, _ := json.Marshal(tt.body)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/cluster/migrate", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			server.GetRouter().ServeHTTP(w, req)

			assert.Equal(t, tt.expectedStatus, w.Code)
			if tt.checkResponse != nil {
				tt.checkResponse(t, w)
			}
		})
	}
}

func TestHandleGetMigrationStatus(t *testing.T) {
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	tests := []struct {
		name           string
		operationID    string
		expectedStatus int
		checkResponse  func(*testing.T, *httptest.ResponseRecorder)
	}{
		{
			name:           "valid status request is refused",
			operationID:    "migration-123",
			expectedStatus: http.StatusNotImplemented,
			checkResponse:  requireOperationRefused("cluster migration status"),
		},
		{
			name:           "missing operation_id",
			operationID:    "",
			expectedStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url := "/api/v1/cluster/migrate/status"
			if tt.operationID != "" {
				url += fmt.Sprintf("?operation_id=%s", tt.operationID)
			}

			req := httptest.NewRequest(http.MethodGet, url, nil)
			w := httptest.NewRecorder()

			server.GetRouter().ServeHTTP(w, req)

			assert.Equal(t, tt.expectedStatus, w.Code)
			if tt.checkResponse != nil {
				tt.checkResponse(t, w)
			}
		})
	}
}

func TestHandleCancelMigration(t *testing.T) {
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	tests := []struct {
		name           string
		operationID    string
		expectedStatus int
		checkResponse  func(*testing.T, *httptest.ResponseRecorder)
	}{
		{
			name:           "valid cancel request is refused",
			operationID:    "migration-123",
			expectedStatus: http.StatusNotImplemented,
			checkResponse:  requireOperationRefused("cluster migration cancel"),
		},
		{
			name:           "missing operation_id",
			operationID:    "",
			expectedStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url := "/api/v1/cluster/migrate"
			if tt.operationID != "" {
				url += fmt.Sprintf("?operation_id=%s", tt.operationID)
			}

			req := httptest.NewRequest(http.MethodDelete, url, nil)
			w := httptest.NewRecorder()

			server.GetRouter().ServeHTTP(w, req)

			assert.Equal(t, tt.expectedStatus, w.Code)
			if tt.checkResponse != nil {
				tt.checkResponse(t, w)
			}
		})
	}
}

// =============================================================================
// Upgrade Tests
// =============================================================================

func TestHandleStartUpgrade(t *testing.T) {
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	tests := []struct {
		name           string
		body           interface{}
		expectedStatus int
		checkResponse  func(*testing.T, *httptest.ResponseRecorder)
	}{
		{
			name: "valid upgrade is refused",
			body: UpgradeRequest{
				TargetVersion: "2.0.0",
				NodeID:        0,
			},
			expectedStatus: http.StatusNotImplemented,
			checkResponse:  requireOperationRefused("cluster upgrade start"),
		},
		{
			name:           "missing target_version",
			body:           UpgradeRequest{},
			expectedStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, _ := json.Marshal(tt.body)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			server.GetRouter().ServeHTTP(w, req)

			assert.Equal(t, tt.expectedStatus, w.Code)
			if tt.checkResponse != nil {
				tt.checkResponse(t, w)
			}
		})
	}
}

func TestHandleGetUpgradeStatus(t *testing.T) {
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/cluster/upgrade/status", nil)
	w := httptest.NewRecorder()

	server.GetRouter().ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotImplemented, w.Code)
	requireOperationRefused("cluster upgrade status")(t, w)
}

// =============================================================================
// Integration Tests
// =============================================================================

func TestHandleCryptoDataKeyMissingKeyNameTarget(t *testing.T) {
	t.Parallel()
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	body := `{"context": {"purpose": "encryption"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/crypto/datakey", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	server.HandleCryptoDataKey(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "key name is required")
}

// TestHandleStartMigrationWithInvalidJSONTarget tests start migration with invalid JSON.
func TestHandleStartMigrationWithInvalidJSONTarget(t *testing.T) {
	t.Parallel()
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/cluster/migrate", strings.NewReader("{invalid"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	server.HandleStartMigration(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestHandleStartUpgradeWithInvalidJSONTarget tests start upgrade with invalid JSON.
func TestHandleStartUpgradeWithInvalidJSONTarget(t *testing.T) {
	t.Parallel()
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/cluster/upgrade", strings.NewReader("{invalid"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	server.HandleStartUpgrade(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestHandleReplaceNodeEmptyNodeIDTarget tests node replacement with empty node ID.
func TestHandleReplaceNodeEmptyNodeIDTarget(t *testing.T) {
	t.Parallel()
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("node_id", "")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/cluster/nodes//replace", strings.NewReader(`{"new_address": "192.0.2.100:5000"}`))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	server.HandleReplaceNode(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestHandleReplaceNode proves the REST handler builds the service's
// ReplaceNodeRequest from the URL and body, as the gRPC handler does, and
// answers the service's refusal with 501 and its code, never a success.
func TestHandleReplaceNode(t *testing.T) {
	t.Parallel()

	// The error the service builds for every valid request.
	refused := api.NewUnimplementedOperationError("service.ReplaceNode", "ReplaceNode")

	replace := func(t *testing.T, nodeID, body string) (*httptest.ResponseRecorder, *testutil.MockQuicBaaS, func()) {
		t.Helper()
		server, mockService, cleanup := setupMockServer(t)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("nodeId", nodeID)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/cluster/nodes/"+nodeID+"/replace", strings.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		return w, mockService, func() {
			server.HandleReplaceNode(w, req)
			cleanup()
		}
	}

	t.Run("refused", func(t *testing.T) {
		w, mockService, run := replace(t, "3", `{"replacement_node_id": 7, "replacement_address": "192.0.2.7:5000"}`)
		mockService.On("ReplaceNode", mock.Anything, &service.ReplaceNodeRequest{
			ShardID:    shards.PlatformShardID,
			OldNodeID:  3,
			NewNodeID:  7,
			NewAddress: "192.0.2.7:5000",
		}).Return(nil, refused).Once()
		run()

		require.Equal(t, http.StatusNotImplemented, w.Code)
		var resp struct {
			Code    string `json:"code"`
			Success *bool  `json:"success"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		assert.Equal(t, errors.ErrUnimplemented.String(), resp.Code)
		assert.Nil(t, resp.Success, "a refusal carries no success field")
		mockService.AssertExpectations(t)
	})

	t.Run("identity reaches the service", func(t *testing.T) {
		identity := "spki:" + strings.Repeat("ab", 32)
		w, mockService, run := replace(t, "3", `{"replacement_node_id": 7, "replacement_address": "192.0.2.7:5000", "replacement_identity": "`+identity+`"}`)
		mockService.On("ReplaceNode", mock.Anything, &service.ReplaceNodeRequest{
			ShardID:    shards.PlatformShardID,
			OldNodeID:  3,
			NewNodeID:  7,
			NewAddress: "192.0.2.7:5000",
			Identity:   identity,
		}).Return(nil, refused).Once()
		run()

		require.Equal(t, http.StatusNotImplemented, w.Code)
		mockService.AssertExpectations(t)
	})

	t.Run("a reply without an error is refused too", func(t *testing.T) {
		w, mockService, run := replace(t, "3", `{"replacement_node_id": 7, "replacement_address": "192.0.2.7:5000"}`)
		mockService.On("ReplaceNode", mock.Anything, mock.Anything).
			Return(&service.ReplaceNodeResponse{JobID: "job-1", Status: "started"}, nil).Once()
		run()

		require.Equal(t, http.StatusNotImplemented, w.Code)
		var resp struct {
			Code    string `json:"code"`
			Success *bool  `json:"success"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		assert.Equal(t, errors.ErrUnimplemented.String(), resp.Code)
		assert.Nil(t, resp.Success, "a refusal carries no success field")
		mockService.AssertExpectations(t)
	})

	t.Run("a refusal and a reply without an error answer alike", func(t *testing.T) {
		answer := func(reply *service.ReplaceNodeResponse, err error) (int, string) {
			w, mockService, run := replace(t, "3", `{"replacement_node_id": 7, "replacement_address": "192.0.2.7:5000"}`)
			mockService.On("ReplaceNode", mock.Anything, mock.Anything).Return(reply, err).Once()
			run()
			mockService.AssertExpectations(t)

			var resp struct {
				Code string `json:"code"`
			}
			require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
			return w.Code, resp.Code
		}

		refusedStatus, refusedCode := answer(nil, refused)
		replyStatus, replyCode := answer(&service.ReplaceNodeResponse{JobID: "job-1", Status: "started"}, nil)

		assert.Equal(t, http.StatusNotImplemented, refusedStatus)
		assert.Equal(t, errors.ErrUnimplemented.String(), refusedCode)
		assert.Equal(t, refusedStatus, replyStatus)
		assert.Equal(t, refusedCode, replyCode)
	})

	t.Run("service error", func(t *testing.T) {
		w, mockService, run := replace(t, "3", `{"replacement_node_id": 7, "replacement_address": "192.0.2.7:5000"}`)
		mockService.On("ReplaceNode", mock.Anything, mock.Anything).
			Return(nil, &errors.QBError{Code: errors.ErrInternal, Op: "ReplaceNode"}).Once()
		run()

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		mockService.AssertExpectations(t)
	})

	t.Run("invalid input never reaches the service", func(t *testing.T) {
		for name, tc := range map[string]struct{ nodeID, body string }{
			"bad node id":         {"x", `{"replacement_node_id": 7, "replacement_address": "192.0.2.7:5000"}`},
			"bad json":            {"3", `{`},
			"no replacement id":   {"3", `{"replacement_address": "192.0.2.7:5000"}`},
			"no replacement addr": {"3", `{"replacement_node_id": 7}`},
			"identity no prefix":  {"3", `{"replacement_node_id": 7, "replacement_address": "192.0.2.7:5000", "replacement_identity": "` + strings.Repeat("ab", 32) + `"}`},
			"identity short":      {"3", `{"replacement_node_id": 7, "replacement_address": "192.0.2.7:5000", "replacement_identity": "spki:abab"}`},
			"identity not hex":    {"3", `{"replacement_node_id": 7, "replacement_address": "192.0.2.7:5000", "replacement_identity": "spki:` + strings.Repeat("zz", 32) + `"}`},
		} {
			t.Run(name, func(t *testing.T) {
				w, mockService, run := replace(t, tc.nodeID, tc.body)
				run()

				assert.Equal(t, http.StatusBadRequest, w.Code)
				mockService.AssertNotCalled(t, "ReplaceNode", mock.Anything, mock.Anything)
			})
		}
	})
}

// TestHandleReplaceNode_FullCoverage sends the replace request through the
// router, so the route itself is part of the test.
func TestHandleReplaceNode_FullCoverage(t *testing.T) {
	const validBody = `{"replacement_node_id": 4, "replacement_address": "localhost:5004"}`

	tests := []struct {
		name           string
		nodeID         string
		body           string
		err            error
		callsService   bool
		expectedStatus int
		expectedCode   string
	}{
		{
			name: "not implemented", nodeID: "1", body: validBody, callsService: true,
			err:            api.NewUnimplementedOperationError("service.ReplaceNode", "ReplaceNode"),
			expectedStatus: http.StatusNotImplemented, expectedCode: errors.ErrUnimplemented.String(),
		},
		{name: "invalid node ID", nodeID: "invalid", body: validBody, expectedStatus: http.StatusBadRequest},
		{
			name: "missing replacement node ID", nodeID: "1",
			body: `{"replacement_address": "localhost:5004"}`, expectedStatus: http.StatusBadRequest,
		},
		{
			name: "missing replacement address", nodeID: "1",
			body: `{"replacement_node_id": 4}`, expectedStatus: http.StatusBadRequest,
		},
		{name: "invalid JSON body", nodeID: "1", body: "invalid json", expectedStatus: http.StatusBadRequest},
		{
			name: "service error", nodeID: "1", body: validBody, callsService: true,
			err:            &errors.QBError{Code: errors.ErrInternal, Op: "ReplaceNode"},
			expectedStatus: http.StatusInternalServerError,
		},
		{
			name: "node not found", nodeID: "99", body: validBody, callsService: true,
			err:            &errors.QBError{Code: errors.ErrNotFound, Op: "ReplaceNode"},
			expectedStatus: http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, mockService, cleanup := setupMockServer(t)
			defer cleanup()
			if tt.callsService {
				mockService.On("ReplaceNode", mock.Anything, mock.Anything).Return(nil, tt.err).Once()
			}

			req := httptest.NewRequest(http.MethodPut, "/api/v1/cluster/nodes/"+tt.nodeID+"/replace", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			server.GetRouter().ServeHTTP(w, req)

			assert.Equal(t, tt.expectedStatus, w.Code)
			if tt.expectedCode != "" {
				var resp struct {
					Code string `json:"code"`
				}
				require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
				assert.Equal(t, tt.expectedCode, resp.Code)
			}
			mockService.AssertExpectations(t)
			if !tt.callsService {
				mockService.AssertNotCalled(t, "ReplaceNode", mock.Anything, mock.Anything)
			}
		})
	}
}
