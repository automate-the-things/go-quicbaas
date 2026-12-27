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

	kvclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/kv"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestTransport_KVPut_NamedTenant pins that a tenant bound on the call's
// context reaches the server over HTTP/3 in the X-Tenant-ID header.
func TestTransport_KVPut_NamedTenant(t *testing.T) {
	seen := make(chan []string, 1)
	addr, shutdown := startTestHTTP3Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case seen <- r.Header.Values("X-Tenant-ID"):
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"forbidden"}`))
	}))
	t.Cleanup(shutdown)
	tr, err := New(testTransportConfig(t, addr))
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	ctx := transport.ContextWithTenant(context.Background(), "tenant-a")
	_, err = kvclient.NewClient(tr).Put(ctx, &service.PutRequest{EntityType: "users", ID: 1, Data: []byte(`{}`)})
	require.Error(t, err)

	select {
	case got := <-seen:
		assert.Equal(t, []string{"tenant-a"}, got)
	default:
		t.Fatal("the call never reached the server")
	}
}
