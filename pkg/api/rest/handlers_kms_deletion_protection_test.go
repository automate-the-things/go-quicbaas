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
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// A delete the service refuses because the key is protected answers 412.
func TestHandleDeleteKey_ProtectedKeyIs412(t *testing.T) {
	server, mockService, cleanup := setupMockServer(t)
	defer cleanup()
	mockService.On("DeleteKey", mock.Anything, mock.Anything).Return(nil, &errors.QBError{
		Code: errors.ErrPreconditionFailed,
		Op:   "kms.DeleteKey",
		Err:  stderrors.New("key has deletion protection"),
	}).Once()

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/kms/keys/protected-key", nil)
	w := httptest.NewRecorder()
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("name", "protected-key")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

	server.HandleDeleteKey(w, req)

	assert.Equal(t, http.StatusPreconditionFailed, w.Code)
}
