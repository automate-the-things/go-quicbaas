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

package mcp

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// TestFleetNodeDeclarationTools pins the SDK methods to the tools the server
// registers (go-quicbaas#3550), decodes the JSON those tools answer with and
// refuses broken JSON.
func TestFleetNodeDeclarationTools(t *testing.T) {
	const declaration = `{"id":"d1","tenant_id":"acme","name":"edge-1","dns_names":["edge-1.example.com"],"created_at":"2026-12-01T10:00:00Z"}`
	node := &orchestrator.FleetNodeDeclaration{
		ID: "d1", TenantID: "acme", Name: "edge-1", DNSNames: []string{"edge-1.example.com"},
		CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}
	tr := &Transport{}
	for method, tc := range map[string]struct {
		tool, raw string
		want      interface{}
	}{
		"DeclareFleetNode":        {"quicbaas_fleet_node_declare", declaration, node},
		"GetFleetNodeDeclaration": {"quicbaas_fleet_node_declaration_get", declaration, node},
		"ListFleetNodeDeclarations": {"quicbaas_fleet_node_declaration_list", `{"declarations":[` + declaration + `]}`,
			&orchestrator.ListFleetNodeDeclarationsResponse{Declarations: []*orchestrator.FleetNodeDeclaration{node}}},
		"DeleteFleetNodeDeclaration": {"quicbaas_fleet_node_declaration_delete", `{"id":"d1","deleted":true}`,
			&orchestrator.DeleteFleetNodeDeclarationResponse{ID: "d1", Deleted: true}},
	} {
		if got := tr.mapToToolName("quicbaas.Orchestrator", method); got != tc.tool {
			t.Errorf("mapToToolName(%s) = %q, want %q", method, got, tc.tool)
		}
		decode := orchestratorMCPTransforms[method]
		if decode == nil {
			t.Errorf("%s has no result decoder", method)
			continue
		}
		if got, err := decode([]byte(tc.raw)); err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s decoded %+v, %v; want %+v", method, got, err, tc.want)
		}
		if got, err := decode([]byte(`{`)); err == nil || !strings.Contains(err.Error(), "fleet node declaration") {
			t.Errorf("%s of broken JSON = %+v, %v; want a declaration decode error", method, got, err)
		}
	}
}
