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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
