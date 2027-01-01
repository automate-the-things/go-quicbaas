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
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleMessagingPublishDelta_NestedTypeChange pins that a delta whose
// nested value changes from an object to a string is published, against the
// real in-memory messaging service.
func TestHandleMessagingPublishDelta_NestedTypeChange(t *testing.T) {
	svc := newWatchPushService(t)
	_, err := svc.CreateChannel(context.Background(), "orders")
	require.NoError(t, err)

	server, mock, cleanup := setupMockServer(t)
	defer cleanup()
	mock.On("Messaging").Return(svc)

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("channel", "orders")

	body := `{"old":{"a":{"b":1}},"new":{"a":"x"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/messaging/publish-delta/orders", strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	server.HandleMessagingPublishDelta(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, true, resp["published"])

	channel, err := svc.GetChannel(context.Background(), "orders")
	require.NoError(t, err)
	assert.Equal(t, int64(1), channel.MessagesPublished)
}
