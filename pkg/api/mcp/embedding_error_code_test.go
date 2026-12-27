//go:build mcp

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

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestEmbeddingTools_KeepErrorCode runs the real embedding service, whose
// tenant check refuses the call before the manager is used.
func TestEmbeddingTools_KeepErrorCode(t *testing.T) {
	tests := []struct {
		name string
		ctx  context.Context
		want quicbaasErrors.ErrorCode
	}{
		{"invalid tenant", tenantctx.WithTenant(context.Background(), "not/a/tenant"), quicbaasErrors.ErrInvalidInput},
		{"no tenant", context.Background(), quicbaasErrors.ErrForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			registry := newEmbeddingRegistry(t)
			registry.service = &extendedMockService{
				embeddingSvc: service.NewEmbeddingService(struct{ interfaces.EmbeddingManager }{}, nil),
			}

			_, err := registry.ExecuteTool(tc.ctx, "quicbaas_embedding_generate", map[string]interface{}{
				"text": "text", "provider": "openai",
			})
			assert.Equal(t, tc.want, quicbaasErrors.Code(err))

			_, err = registry.ExecuteTool(tc.ctx, "quicbaas_embedding_batch", map[string]interface{}{
				"items": `[{"id":"1","text":"text"}]`, "provider": "openai",
			})
			assert.Equal(t, tc.want, quicbaasErrors.Code(err))
		})
	}
}
