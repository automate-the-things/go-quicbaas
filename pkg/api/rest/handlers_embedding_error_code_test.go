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

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestHandleEmbedding_KeepsErrorCode runs the real embedding service, whose
// tenant check refuses the call before the manager is used.
func TestHandleEmbedding_KeepsErrorCode(t *testing.T) {
	tests := []struct {
		name string
		ctx  context.Context
		want int
	}{
		{"invalid tenant", tenantctx.WithTenant(context.Background(), "not/a/tenant"), http.StatusBadRequest},
		{"no tenant", context.Background(), http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server, mockService, _, cleanup := setupMockServerWithEmbedding(t)
			defer cleanup()
			mockService.EmbeddingService = service.NewEmbeddingService(struct{ interfaces.EmbeddingManager }{}, nil)

			post := func(handler http.HandlerFunc, path, body string) int {
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(tc.ctx)
				w := httptest.NewRecorder()
				handler(w, req)
				return w.Code
			}
			assert.Equal(t, tc.want, post(server.HandleEmbeddingGenerate,
				"/api/v1/embedding/generate", `{"text":"text","provider":"openai"}`))
			assert.Equal(t, tc.want, post(server.HandleEmbeddingBatchGenerate,
				"/api/v1/embedding/batch", `{"items":[{"id":"1","text":"text"}],"provider":"openai"}`))
		})
	}
}
