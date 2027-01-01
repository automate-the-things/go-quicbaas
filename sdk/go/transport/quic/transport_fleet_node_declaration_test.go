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
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	orchestratorclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// TestRequest_FleetNodeDeclarationOverHTTP3 proves the fleet node declaration
// verbs (go-quicbaas#3550) reach the REST routes over HTTP/3 and decode into
// the SDK types.
func TestRequest_FleetNodeDeclarationOverHTTP3(t *testing.T) {
	const declaration = `{"id":"d1","tenant_id":"t1","name":"edge-1","dns_names":["edge-1.example.com"],"created_at":"2026-12-01T10:00:00Z"}`
	type hit struct{ method, uri, body string }
	hits := make(chan hit, 8)
	addr, shutdown := startTestHTTP3Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		hits <- hit{r.Method, r.URL.RequestURI(), string(body)}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(declaration))
		case r.URL.Path == "/api/v1/fleet/declared-nodes":
			_, _ = w.Write([]byte(`{"declarations":[` + declaration + `]}`))
		default:
			_, _ = w.Write([]byte(declaration))
		}
	}))
	defer shutdown()

	tr, err := New(testTransportConfig(t, addr))
	require.NoError(t, err)
	defer tr.Close()
	ctx := context.Background()
	call := func(method string, req interface{}) interface{} {
		t.Helper()
		resp, err := tr.Request(ctx, "quicbaas.Orchestrator", method, req)
		require.NoError(t, err, method)
		return resp
	}

	node := call("DeclareFleetNode", &orchestratorclient.DeclareFleetNodeRequest{
		TenantID: "t1", Name: "edge-1", DNSNames: []string{"edge-1.example.com"},
	}).(*orchestratorclient.FleetNodeDeclaration)
	assert.Equal(t, "d1", node.ID)
	assert.Equal(t, []string{"edge-1.example.com"}, node.DNSNames)
	assert.Equal(t, hit{http.MethodPost, "/api/v1/fleet/declared-nodes?tenant_id=t1", `{"name":"edge-1","dns_names":["edge-1.example.com"]}`}, <-hits)

	assert.Equal(t, node, call("GetFleetNodeDeclaration", &orchestratorclient.GetFleetNodeDeclarationRequest{TenantID: "t1", ID: "d1"}))
	assert.Equal(t, hit{http.MethodGet, "/api/v1/fleet/declared-nodes/d1?tenant_id=t1", ""}, <-hits)

	list := call("ListFleetNodeDeclarations", &orchestratorclient.ListFleetNodeDeclarationsRequest{TenantID: "t1", Name: "edge-1"}).(*orchestratorclient.ListFleetNodeDeclarationsResponse)
	assert.Equal(t, []*orchestratorclient.FleetNodeDeclaration{node}, list.Declarations)
	assert.Equal(t, hit{http.MethodGet, "/api/v1/fleet/declared-nodes?name=edge-1&tenant_id=t1", ""}, <-hits)

	assert.Equal(t, &orchestratorclient.DeleteFleetNodeDeclarationResponse{ID: "d1", Deleted: true},
		call("DeleteFleetNodeDeclaration", &orchestratorclient.DeleteFleetNodeDeclarationRequest{TenantID: "t1", ID: "d1"}))
	assert.Equal(t, hit{http.MethodDelete, "/api/v1/fleet/declared-nodes/d1?tenant_id=t1", ""}, <-hits)
}
