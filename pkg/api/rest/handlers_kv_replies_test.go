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
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestHandleKVPut_BodyNotJSONAnswers400 sends bodies that are not JSON: each
// is answered 400 with the reason, and nothing reaches the store.
func TestHandleKVPut_BodyNotJSONAnswers400(t *testing.T) {
	for name, body := range map[string]string{
		"plain text":       "hello world",
		"truncated object": `{"value":`,
		"two documents":    `{"a":1} {"b":2}`,
		"only spaces":      "  ",
	} {
		t.Run(name, func(t *testing.T) {
			server, mockService, cleanup := setupMockServerWithFuncMock(t)
			defer cleanup()
			puts := 0
			mockService.PutFunc = func(_ context.Context, req *service.PutRequest) (*service.PutResponse, error) {
				puts++
				return &service.PutResponse{ID: req.ID, Version: 1}, nil
			}

			req := httptest.NewRequest(http.MethodPut, "/api/v1/kv/users/alice", strings.NewReader(body))
			rec := httptest.NewRecorder()
			server.GetRouter().ServeHTTP(rec, req)

			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "body is not valid JSON")
			assert.Zero(t, puts, "a refused body reached the store")
		})
	}
}

// TestHandleBatchPut_ReplyDoesNotClaimCreated puts one entity the store
// already holds and one it does not. The store does not report which of them
// is new, so no item of the reply carries the created field.
func TestHandleBatchPut_ReplyDoesNotClaimCreated(t *testing.T) {
	server, mockService, cleanup := setupMockServerWithFuncMock(t)
	defer cleanup()

	stored := map[uint64]string{1: `{"name":"old"}`}
	wrote := time.Now()
	mockService.BatchPutFunc = func(_ context.Context, req *service.BatchPutRequest) (*service.BatchPutResponse, error) {
		resp := &service.BatchPutResponse{Timestamp: wrote.UnixNano()}
		for _, put := range req.Requests {
			stored[put.ID] = string(put.Data)
			resp.Responses = append(resp.Responses, &service.PutResponse{ID: put.ID, Version: 1, Timestamp: wrote.UnixNano()})
		}
		return resp, nil
	}

	body := `{"operations":[{"entity_type":"users","id":1,"data":{"name":"new"}},{"entity_type":"users","id":2,"data":{"name":"Bob"}}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/batch/put", strings.NewReader(body))
	rec := httptest.NewRecorder()
	server.GetRouter().ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, map[uint64]string{1: `{"name":"new"}`, 2: `{"name":"Bob"}`}, stored)

	var reply struct {
		Success   bool                         `json:"success"`
		Responses []map[string]json.RawMessage `json:"responses"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reply))
	assert.True(t, reply.Success)
	require.Len(t, reply.Responses, 2)
	for i, item := range reply.Responses {
		assert.NotContains(t, item, "created")
		assert.JSONEq(t, []string{"1", "2"}[i], string(item["id"]))
		assert.JSONEq(t, `"users"`, string(item["entity_type"]))
		var at time.Time
		require.NoError(t, json.Unmarshal(item["timestamp"], &at))
		assert.True(t, wrote.Equal(at), "item %d carries %s, the write was at %s", i, at, wrote)
	}
}
