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

// TestEntityReplies_NoTimestampWithoutAStoredTime lists and queries entities
// whose service timestamp is the time of the read. That is not the time of
// the last change, so no item carries it, and none carries the year 1.
func TestEntityReplies_NoTimestampWithoutAStoredTime(t *testing.T) {
	entities := func() []*service.Entity {
		return []*service.Entity{
			{EntityType: "users", ID: 1, Data: []byte(`{"age":21}`), Version: 1, Timestamp: time.Now().UnixNano()},
			{EntityType: "users", ID: 2, Data: []byte(`{"age":22}`), Version: 1},
		}
	}

	tests := []struct {
		name, method, path, body, items string
	}{
		{name: "list", method: http.MethodGet, path: "/api/v1/entities/users/", items: "entities"},
		{name: "query", method: http.MethodGet, path: "/api/v1/query/users/age?value=21", items: "results"},
		{
			name: "range query", method: http.MethodPost, path: "/api/v1/query/range", items: "results",
			body: `{"entity_type":"users","index":"age","start":20,"end":30}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, mockService, cleanup := setupMockServerWithFuncMock(t)
			defer cleanup()
			mockService.ListFunc = func(_ context.Context, _ *service.ListRequest, stream chan<- *service.ListResponse) error {
				defer close(stream)
				stream <- &service.ListResponse{Entities: entities(), TotalCount: 2}
				return nil
			}
			mockService.QueryFunc = func(_ context.Context, _ *service.QueryRequest, stream chan<- *service.QueryResponse) error {
				defer close(stream)
				stream <- &service.QueryResponse{Entities: entities()}
				return nil
			}
			mockService.ScanIndexFunc = func(_ context.Context, _ *service.ScanRequest, stream chan<- *service.ScanResponse) error {
				defer close(stream)
				stream <- &service.ScanResponse{Entities: entities()}
				return nil
			}

			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			rec := httptest.NewRecorder()
			server.GetRouter().ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), "0001-01-01", "an item carries the year 1")

			var reply map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reply))
			var items []map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(reply[tt.items], &items))
			require.Len(t, items, 2)
			for _, item := range items {
				assert.NotContains(t, item, "timestamp", "the store reported no time of the last change")
				assert.Contains(t, item, "id")
				assert.Contains(t, item, "data")
			}
		})
	}
}
