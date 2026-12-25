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

package embedded

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

type fleetNodeDeclarationMock struct {
	*mockQuicBaaS
	declarations service.FleetNodeDeclarationService
}

func (m *fleetNodeDeclarationMock) FleetNodeDeclarations() service.FleetNodeDeclarationService {
	return m.declarations
}

// newFleetNodeDeclarationTransport serves the real declaration service on a
// memory store in process.
func newFleetNodeDeclarationTransport(t *testing.T) transport.Transport {
	t.Helper()
	declarations := service.NewFleetNodeDeclarationService()
	if err := declarations.(service.FleetNodeDeclarationBinder).BindFleetNodeDeclarations(orchestration.NewMemoryTaskKV()); err != nil {
		t.Fatalf("BindFleetNodeDeclarations: %v", err)
	}
	tr, err := New(&fleetNodeDeclarationMock{mockQuicBaaS: &mockQuicBaaS{}, declarations: declarations})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return tr
}

func TestEmbeddedFleetNodeDeclaration_DeclareGetListDelete(t *testing.T) {
	client := orchestratorSDK.NewClient(newFleetNodeDeclarationTransport(t))
	acme := transport.ContextWithTenant(context.Background(), "acme")

	none, err := client.ListFleetNodeDeclarations(acme, nil)
	if err != nil || none.Declarations == nil || len(none.Declarations) != 0 {
		t.Fatalf("list before any declaration = %+v, %v; want an empty list", none, err)
	}
	edge, err := client.DeclareFleetNode(acme, &orchestratorSDK.DeclareFleetNodeRequest{Name: "edge-1", DNSNames: []string{"edge-1.example.com"}})
	if err != nil {
		t.Fatalf("DeclareFleetNode: %v", err)
	}
	if edge.ID == "" || edge.TenantID != "acme" || edge.Name != "edge-1" || edge.CreatedAt.IsZero() ||
		!reflect.DeepEqual(edge.DNSNames, []string{"edge-1.example.com"}) {
		t.Fatalf("declared %+v, want edge-1 of acme with an id and its dns name", edge)
	}
	core, err := client.DeclareFleetNode(acme, &orchestratorSDK.DeclareFleetNodeRequest{TenantID: "acme", Name: "core-1"})
	if err != nil {
		t.Fatalf("DeclareFleetNode: %v", err)
	}

	got, err := client.GetFleetNodeDeclaration(acme, &orchestratorSDK.GetFleetNodeDeclarationRequest{ID: edge.ID})
	if err != nil || !reflect.DeepEqual(got, edge) {
		t.Fatalf("get = %+v, %v; want %+v", got, err, edge)
	}
	all, err := client.ListFleetNodeDeclarations(acme, nil)
	if err != nil || !reflect.DeepEqual(all.Declarations, []*orchestratorSDK.FleetNodeDeclaration{core, edge}) {
		t.Fatalf("list = %+v, %v; want core-1 and edge-1", all, err)
	}
	named, err := client.ListFleetNodeDeclarations(acme, &orchestratorSDK.ListFleetNodeDeclarationsRequest{Name: "edge-1"})
	if err != nil || !reflect.DeepEqual(named.Declarations, []*orchestratorSDK.FleetNodeDeclaration{edge}) {
		t.Fatalf("list by name = %+v, %v; want edge-1 only", named, err)
	}

	deleted, err := client.DeleteFleetNodeDeclaration(acme, &orchestratorSDK.DeleteFleetNodeDeclarationRequest{ID: edge.ID})
	if err != nil || deleted.ID != edge.ID || !deleted.Deleted {
		t.Fatalf("delete = %+v, %v; want %s deleted", deleted, err, edge.ID)
	}
	if _, err := client.GetFleetNodeDeclaration(acme, &orchestratorSDK.GetFleetNodeDeclarationRequest{ID: edge.ID}); !errors.Is(err, service.ErrFleetNodeDeclarationNotFound) {
		t.Fatalf("get after delete = %v, want not found", err)
	}
}

// The service's own errors reach the caller unchanged.
func TestEmbeddedFleetNodeDeclaration_Refusals(t *testing.T) {
	client := orchestratorSDK.NewClient(newFleetNodeDeclarationTransport(t))
	acme := transport.ContextWithTenant(context.Background(), "acme")
	globex := transport.ContextWithTenant(context.Background(), "globex")
	edge, err := client.DeclareFleetNode(acme, &orchestratorSDK.DeclareFleetNodeRequest{Name: "edge-1"})
	if err != nil {
		t.Fatalf("DeclareFleetNode: %v", err)
	}

	if _, err := client.DeclareFleetNode(acme, &orchestratorSDK.DeclareFleetNodeRequest{Name: "edge-1"}); !errors.Is(err, service.ErrFleetNodeNameReserved) {
		t.Errorf("a taken name: %v, want the name reserved", err)
	}
	if _, err := client.ListFleetNodeDeclarations(acme, &orchestratorSDK.ListFleetNodeDeclarationsRequest{Name: "absent"}); !errors.Is(err, service.ErrFleetNodeDeclarationNotFound) {
		t.Errorf("list by a name not declared: %v, want not found", err)
	}
	if _, err := client.GetFleetNodeDeclaration(globex, &orchestratorSDK.GetFleetNodeDeclarationRequest{ID: edge.ID}); !errors.Is(err, service.ErrFleetNodeDeclarationNotFound) {
		t.Errorf("get another tenant's id: %v, want not found", err)
	}
	if _, err := client.DeleteFleetNodeDeclaration(globex, &orchestratorSDK.DeleteFleetNodeDeclarationRequest{ID: edge.ID}); !errors.Is(err, service.ErrFleetNodeDeclarationNotFound) {
		t.Errorf("delete another tenant's id: %v, want not found", err)
	}

	// Naming another tenant is refused by every verb.
	if _, err := client.DeclareFleetNode(globex, &orchestratorSDK.DeclareFleetNodeRequest{TenantID: "acme", Name: "edge-2"}); err == nil {
		t.Error("declare in another tenant: want a refusal")
	}
	if _, err := client.GetFleetNodeDeclaration(globex, &orchestratorSDK.GetFleetNodeDeclarationRequest{TenantID: "acme", ID: edge.ID}); err == nil {
		t.Error("get in another tenant: want a refusal")
	}
	if _, err := client.ListFleetNodeDeclarations(globex, &orchestratorSDK.ListFleetNodeDeclarationsRequest{TenantID: "acme"}); err == nil {
		t.Error("list another tenant: want a refusal")
	}
	if _, err := client.DeleteFleetNodeDeclaration(globex, &orchestratorSDK.DeleteFleetNodeDeclarationRequest{TenantID: "acme", ID: edge.ID}); err == nil {
		t.Error("delete in another tenant: want a refusal")
	}

	left, err := client.ListFleetNodeDeclarations(acme, nil)
	if err != nil || !reflect.DeepEqual(left.Declarations, []*orchestratorSDK.FleetNodeDeclaration{edge}) {
		t.Errorf("declarations after the refusals = %+v, %v; want edge-1 only", left, err)
	}
}

func TestEmbeddedFleetNodeDeclaration_UnavailableAndWrongType(t *testing.T) {
	ctx := transport.ContextWithTenant(context.Background(), "acme")
	bound := newFleetNodeDeclarationTransport(t)
	noProvider, err := New(&mockQuicBaaS{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	noService, err := New(&fleetNodeDeclarationMock{mockQuicBaaS: &mockQuicBaaS{}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for method, req := range map[string]interface{}{
		"DeclareFleetNode":           &orchestratorSDK.DeclareFleetNodeRequest{Name: "edge-1"},
		"GetFleetNodeDeclaration":    &orchestratorSDK.GetFleetNodeDeclarationRequest{ID: "d1"},
		"ListFleetNodeDeclarations":  &orchestratorSDK.ListFleetNodeDeclarationsRequest{},
		"DeleteFleetNodeDeclaration": &orchestratorSDK.DeleteFleetNodeDeclarationRequest{ID: "d1"},
	} {
		for name, tr := range map[string]transport.Transport{"no provider": noProvider, "no service": noService} {
			var unknown *UnknownMethodError
			if _, err := tr.Request(ctx, "quicbaas.Orchestrator", method, req); !errors.As(err, &unknown) || unknown.Method != method {
				t.Errorf("%s with %s: %v, want an unknown method error", method, name, err)
			}
		}
		var wrong *InvalidRequestTypeError
		if _, err := bound.Request(ctx, "quicbaas.Orchestrator", method, "not a request"); !errors.As(err, &wrong) || wrong.Method != method {
			t.Errorf("%s of a wrong type: %v, want an invalid request type error", method, err)
		}
	}
}

// Every field of a declaration crosses, under the same JSON name.
func TestEmbeddedFleetNodeDeclaration_TypesRoundTrip(t *testing.T) {
	in := &service.FleetNodeDeclaration{
		ID: "d1", TenantID: "acme", Name: "edge-1", DNSNames: []string{"edge-1.example.com"},
		CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}
	for i, v := 0, reflect.ValueOf(*in); i < v.NumField(); i++ {
		if v.Field(i).IsZero() {
			t.Fatalf("the declaration leaves %s empty", v.Type().Field(i).Name)
		}
	}
	served, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	crossed, err := json.Marshal(sdkFleetNodeDeclaration(in))
	if err != nil {
		t.Fatal(err)
	}
	if string(served) != string(crossed) {
		t.Fatalf("crossed as %s, want %s", crossed, served)
	}
}
