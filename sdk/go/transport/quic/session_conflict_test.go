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

package quic

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestSessionConflictOverHTTP3_Codes: a 409 of a verb that ends sessions is a
// conflict; the 409 of another route still is a duplicate resource.
func TestSessionConflictOverHTTP3_Codes(t *testing.T) {
	const answer = "the server refused"
	addr, shutdown := startTestHTTP3Server(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"` + answer + `"}`))
	}))
	t.Cleanup(shutdown)
	tr, err := New(testTransportConfig(t, addr))
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	session := func(field, value string) map[string]interface{} {
		return map[string]interface{}{"tenant_id": "t-1", "user_id": "10001", field: value}
	}
	tests := []struct {
		service, method string
		req             interface{}
		want            errors.ErrorCode
	}{
		{"quicbaas.IAM.Session", "Revoke", session("session_id", "s-1"), errors.CodeConflict},
		{"quicbaas.IAM.Session", "RevokeAll", session("", ""), errors.CodeConflict},
		{"quicbaas.IAM.Session", "RevokeOther", session("keep_session_id", "s-1"), errors.CodeConflict},
		{"quicbaas.IAM.Session", "RevokeOthers", session("keep_session_id", "s-1"), errors.CodeConflict},
		{"quicbaas.Auth", "Logout", &service.LogoutRequest{AccessToken: "token"}, errors.CodeConflict},
		{"quicbaas.IAM.User", "Create", map[string]interface{}{"tenant_id": "t-1", "request": map[string]interface{}{
			"email": "a@example.com", "username": "alice"}}, errors.CodeAlreadyExists},
	}
	for _, tt := range tests {
		t.Run(tt.service+"/"+tt.method, func(t *testing.T) {
			_, err := tr.Request(context.Background(), tt.service, tt.method, tt.req)
			require.Error(t, err)
			assert.Equal(t, tt.want, errors.Code(err), "%v", err)
			assert.Contains(t, err.Error(), answer)
		})
	}
}
