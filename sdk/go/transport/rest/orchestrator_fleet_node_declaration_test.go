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
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// Each fleet node declaration verb reaches its route with its method, escaped
// path, query and body, and decodes the server's answer.
func TestOrchestratorREST_FleetNodeDeclarationRoutes(t *testing.T) {
	const declaration = `{"id":"d/1 a","tenant_id":"acme & co","name":"edge-1","dns_names":["edge-1.example.com"],"created_at":"2026-12-01T10:00:00Z"}`
	type seen struct{ method, uri, body string }
	var got []seen
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, seen{r.Method, r.URL.RequestURI(), string(body)})
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && len(got) > 1:
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"name taken"}`)
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, declaration)
		case r.URL.Path == "/api/v1/fleet/declared-nodes/absent":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/v1/fleet/declared-nodes" && r.URL.RawQuery == "":
			_, _ = io.WriteString(w, `{}`)
		case r.URL.Path == "/api/v1/fleet/declared-nodes":
			_, _ = io.WriteString(w, `{"declarations":[`+declaration+`]}`)
		default:
			_, _ = io.WriteString(w, declaration)
		}
	}))
	defer server.Close()
	client := orchestrator.NewClient(newTestTransport(t, server))
	ctx := context.Background()

	want := &orchestrator.FleetNodeDeclaration{
		ID: "d/1 a", TenantID: "acme & co", Name: "edge-1", DNSNames: []string{"edge-1.example.com"},
		CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}

	declare := &orchestrator.DeclareFleetNodeRequest{TenantID: "acme & co", Name: "edge-1", DNSNames: []string{"edge-1.example.com"}}
	node, err := client.DeclareFleetNode(ctx, declare)
	if err != nil || !reflect.DeepEqual(node, want) {
		t.Fatalf("Declare = %+v, %v; want %+v", node, err, want)
	}
	if _, err = client.DeclareFleetNode(ctx, declare); !sdkerrors.IsConflict(err) {
		t.Errorf("Declare of a taken name: err = %v, want a conflict", err)
	}

	node, err = client.GetFleetNodeDeclaration(ctx, &orchestrator.GetFleetNodeDeclarationRequest{TenantID: "acme & co", ID: "d/1 a"})
	if err != nil || !reflect.DeepEqual(node, want) {
		t.Fatalf("Get = %+v, %v; want %+v", node, err, want)
	}
	if _, err = client.GetFleetNodeDeclaration(ctx, &orchestrator.GetFleetNodeDeclarationRequest{ID: "absent"}); !sdkerrors.IsNotFound(err) {
		t.Errorf("Get of an absent ID: err = %v, want not found", err)
	}

	list, err := client.ListFleetNodeDeclarations(ctx, &orchestrator.ListFleetNodeDeclarationsRequest{TenantID: "acme & co", Name: "edge-1"})
	if err != nil || len(list.Declarations) != 1 || !reflect.DeepEqual(list.Declarations[0], want) {
		t.Fatalf("List by name = %+v, %v; want one %+v", list, err, want)
	}
	list, err = client.ListFleetNodeDeclarations(ctx, nil)
	if err != nil || list.Declarations == nil || len(list.Declarations) != 0 {
		t.Fatalf("List of none = %+v, %v; want an empty, non-nil list", list, err)
	}

	deleted, err := client.DeleteFleetNodeDeclaration(ctx, &orchestrator.DeleteFleetNodeDeclarationRequest{TenantID: "acme & co", ID: "d/1 a"})
	if err != nil || *deleted != (orchestrator.DeleteFleetNodeDeclarationResponse{ID: "d/1 a", Deleted: true}) {
		t.Fatalf("Delete = %+v, %v; want d/1 a deleted", deleted, err)
	}
	if _, err = client.DeleteFleetNodeDeclaration(ctx, &orchestrator.DeleteFleetNodeDeclarationRequest{ID: "absent"}); !sdkerrors.IsNotFound(err) {
		t.Errorf("Delete of an absent ID: err = %v, want not found", err)
	}

	const base = "/api/v1/fleet/declared-nodes"
	const body = `{"name":"edge-1","dns_names":["edge-1.example.com"]}`
	wantSeen := []seen{
		{http.MethodPost, base + "?tenant_id=acme+%26+co", body},
		{http.MethodPost, base + "?tenant_id=acme+%26+co", body},
		{http.MethodGet, base + "/d%2F1%20a?tenant_id=acme+%26+co", ""},
		{http.MethodGet, base + "/absent", ""},
		{http.MethodGet, base + "?name=edge-1&tenant_id=acme+%26+co", ""},
		{http.MethodGet, base, ""},
		{http.MethodDelete, base + "/d%2F1%20a?tenant_id=acme+%26+co", ""},
		{http.MethodDelete, base + "/absent", ""},
	}
	if !reflect.DeepEqual(got, wantSeen) {
		t.Errorf("requests =\n%+v\nwant\n%+v", got, wantSeen)
	}

	// A wrong request type is refused before anything is sent.
	h := &orchestratorHandler{transport: newTestTransport(t, server)}
	for name, handle := range map[string]func(context.Context, interface{}) (interface{}, error){
		"DeclareFleetNode":           h.handleDeclareFleetNode,
		"GetFleetNodeDeclaration":    h.handleGetFleetNodeDeclaration,
		"ListFleetNodeDeclarations":  h.handleListFleetNodeDeclarations,
		"DeleteFleetNodeDeclaration": h.handleDeleteFleetNodeDeclaration,
	} {
		if _, err := handle(ctx, "wrong"); !sdkerrors.IsInvalidInput(err) {
			t.Errorf("%s of a wrong request type: err = %v, want invalid input", name, err)
		}
	}
	if len(got) != len(wantSeen) {
		t.Errorf("a wrong request type sent %d requests", len(got)-len(wantSeen))
	}
}
