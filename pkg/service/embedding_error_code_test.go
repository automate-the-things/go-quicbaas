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

package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/embedding"
	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestEmbeddingService_ErrorKeepsItsCode checks the code that the caller of the
// service gets for each kind of failure, for one text and for a batch.
func TestEmbeddingService_ErrorKeepsItsCode(t *testing.T) {
	coded := func(code quicbaasErrors.ErrorCode, err error) error {
		return &quicbaasErrors.QBError{Code: code, Op: "embedding.test", Err: err}
	}
	cause := errors.New("cause")

	tests := []struct {
		name string
		err  error
		want quicbaasErrors.ErrorCode
	}{
		{"code", coded(quicbaasErrors.ErrInvalidInput, cause), quicbaasErrors.ErrInvalidInput},
		{"wrapped code", fmt.Errorf("embed: %w", coded(quicbaasErrors.ErrForbidden, cause)), quicbaasErrors.ErrForbidden},
		{"code over a sentinel", coded(quicbaasErrors.ErrForbidden, embedding.ErrProviderUnavailable), quicbaasErrors.ErrForbidden},
		{"unknown code over a sentinel", coded(quicbaasErrors.ErrUnknown, embedding.ErrInvalidInput), quicbaasErrors.ErrInvalidInput},
		{"unknown code", coded(quicbaasErrors.ErrUnknown, cause), quicbaasErrors.ErrInternal},
		{"sentinel", embedding.ErrRateLimitExceeded, quicbaasErrors.ErrRateLimited},
		{"disabled provider", &ProviderDisabledError{Provider: "openai"}, quicbaasErrors.ErrUnavailable},
		{"no code", cause, quicbaasErrors.ErrInternal},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newSvcEmbManager()
			mgr.embedErr, mgr.embedBatchErr = tc.err, tc.err
			svc := newSvcEmbeddingService(mgr)

			_, err := svc.GenerateEmbedding(systemTenantCtx(), &GenerateEmbeddingRequest{Text: "text"})
			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.want, quicbaasErrors.Code(err))

			_, err = svc.BatchGenerateEmbeddings(systemTenantCtx(), &BatchGenerateEmbeddingsRequest{
				Items: []*BatchEmbeddingItem{{ID: "1", Text: "text"}},
			})
			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.want, quicbaasErrors.Code(err))
		})
	}
}

// TestEmbeddingService_InvalidTenantIsInvalidInput takes the error from the
// tenant check itself.
func TestEmbeddingService_InvalidTenantIsInvalidInput(t *testing.T) {
	svc := newSvcEmbeddingService(newSvcEmbManager())
	ctx := tenantctx.WithTenant(context.Background(), "not/a/tenant")

	_, err := svc.GenerateEmbedding(ctx, &GenerateEmbeddingRequest{Text: "text", Provider: "openai"})
	assert.Equal(t, quicbaasErrors.ErrInvalidInput, quicbaasErrors.Code(err))
	var invalid *EmbeddingTenantValidationError
	assert.ErrorAs(t, err, &invalid)
}
