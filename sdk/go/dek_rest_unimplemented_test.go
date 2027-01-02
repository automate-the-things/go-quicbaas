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

package quicbaas

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

// TestDEKClient_REST_StartReencryption501IsUnimplemented checks the service's
// not-implemented answer (HTTP 501) reaches a caller of the public DEK client
// over REST as CodeUnimplemented, not CodeInternal.
func TestDEKClient_REST_StartReencryption501IsUnimplemented(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "re-encryption is not implemented"})
	}))
	t.Cleanup(server.Close)

	rt, err := rest.New(&transport.Config{
		Address: server.Listener.Addr().String(),
		Timeout: 10 * time.Second,
	}, rest.WithBaseURL(server.URL))
	require.NoError(t, err)
	t.Cleanup(func() { _ = rt.Close() })

	c := NewDEKClient(rt)
	_, err = c.StartReencryption(context.Background(), &StartReencryptionRequest{Path: "tenants/acme/dek", FromVersion: 1, ToVersion: 2})
	require.Error(t, err)
	require.Equal(t, errors.CodeUnimplemented, errors.Code(err), "want CodeUnimplemented: %v", err)
}
