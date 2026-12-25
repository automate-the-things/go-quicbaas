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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
)

// TestHandleSecrets_SealRequired: a secret refused because the node has no
// seal answers 412 with the message naming the setting to change, not the
// generic server-failure text.
func TestHandleSecrets_SealRequired(t *testing.T) {
	const path = "app/database/password"
	refusal := func(op string) error {
		return &errors.QBError{Code: errors.ErrPreconditionFailed, Op: op, Err: secrets.ErrAtRestEncryptionRequired}
	}

	tests := []struct {
		name   string
		method string
		body   []byte
		mock   string
		handle func(s *Server, w http.ResponseWriter, r *http.Request)
	}{
		{
			name:   "store",
			method: http.MethodPost,
			body:   mustJSON(t, map[string]interface{}{"data": []byte("v")}),
			mock:   "StoreSecret",
			handle: func(s *Server, w http.ResponseWriter, r *http.Request) { s.HandleStoreSecret(w, r) },
		},
		{
			name:   "get",
			method: http.MethodGet,
			mock:   "GetSecret",
			handle: func(s *Server, w http.ResponseWriter, r *http.Request) { s.HandleGetSecret(w, r) },
		},
		{
			name:   "watch",
			method: http.MethodGet,
			mock:   "WatchSecretsByPrefix",
			handle: func(s *Server, w http.ResponseWriter, r *http.Request) { s.HandleWatchSecrets(w, r) },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, mockService, cleanup := setupMockServer(t)
			defer cleanup()
			mockService.On(tt.mock, mock.Anything, mock.Anything).Return(nil, refusal("Manager."+tt.mock)).Once()

			req := httptest.NewRequest(tt.method, "/api/v1/secrets/"+path, bytes.NewReader(tt.body))
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("*", path)
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
			w := httptest.NewRecorder()

			tt.handle(server, w, req)

			assert.Equal(t, http.StatusPreconditionFailed, w.Code)
			assert.NotContains(t, w.Header().Get("Content-Type"), "event-stream")
			body := w.Body.String()
			assert.Contains(t, body, "seal.enabled")
			assert.Contains(t, body, "precondition_failed")
			mockService.AssertExpectations(t)
		})
	}
}

func mustJSON(t *testing.T, v interface{}) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}
