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

package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestServer_Embedding_KeepsErrorCode runs the real embedding service, whose
// tenant check refuses the call before the manager is used.
func TestServer_Embedding_KeepsErrorCode(t *testing.T) {
	tests := []struct {
		name string
		ctx  context.Context
		want codes.Code
	}{
		{"invalid tenant", tenantctx.WithTenant(context.Background(), "not/a/tenant"), codes.InvalidArgument},
		{"no tenant", context.Background(), codes.PermissionDenied},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv, mockSvc := createTestServerWithMockService(t)
			mockSvc.EmbeddingService = service.NewEmbeddingService(struct{ interfaces.EmbeddingManager }{}, nil)

			_, err := srv.EmbeddingGenerate(tc.ctx, &pb.EmbeddingGenerateRequest{
				Text:     "text",
				Provider: pb.EmbeddingProvider_EMBEDDING_PROVIDER_OPENAI,
			})
			assert.Equal(t, tc.want, status.Code(err))

			_, err = srv.EmbeddingBatchGenerate(tc.ctx, &pb.EmbeddingBatchGenerateRequest{
				Items:    []*pb.EmbeddingBatchItem{{Id: "1", Text: "text"}},
				Provider: pb.EmbeddingProvider_EMBEDDING_PROVIDER_OPENAI,
			})
			assert.Equal(t, tc.want, status.Code(err))
		})
	}
}
