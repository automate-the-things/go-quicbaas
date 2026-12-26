//go:build mcp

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
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

type fleetNodeDeclarationMockQuicBaaS struct {
	mockService
	svc service.FleetNodeDeclarationService
}

func (m *fleetNodeDeclarationMockQuicBaaS) FleetNodeDeclarations() service.FleetNodeDeclarationService {
	return m.svc
}

// newFleetNodeDeclarationRegistry serves the real declaration service on a
// memory store.
func newFleetNodeDeclarationRegistry(t *testing.T) *ToolRegistry {
	t.Helper()
	svc := service.NewFleetNodeDeclarationService()
	if err := svc.(service.FleetNodeDeclarationBinder).BindFleetNodeDeclarations(orchestration.NewMemoryTaskKV()); err != nil {
		t.Fatalf("BindFleetNodeDeclarations: %v", err)
	}
	log, _ := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	return NewToolRegistry(&fleetNodeDeclarationMockQuicBaaS{svc: svc}, log)
}

// declarationErrorCode is the code err carries, ErrUnknown for none.
func declarationErrorCode(err error) dberrors.ErrorCode {
	var coded *dberrors.QBError
	if errors.As(err, &coded) {
		return coded.Code
	}
	return dberrors.ErrUnknown
}

// The four tools declare, read, list and delete through the registry's own
// dispatch, and answer in the REST routes' JSON.
func TestFleetNodeDeclarationTools(t *testing.T) {
	reg := newFleetNodeDeclarationRegistry(t)
	acme := tenantctx.WithTenant(context.Background(), "acme")
	call := func(name string, args map[string]interface{}) map[string]interface{} {
		t.Helper()
		out, err := reg.ExecuteTool(acme, name, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("%s: marshal: %v", name, err)
		}
		var body map[string]interface{}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatalf("%s: unmarshal: %v", name, err)
		}
		return body
	}
	list := func(args map[string]interface{}) []interface{} {
		t.Helper()
		declarations, ok := call("quicbaas_fleet_node_declaration_list", args)["declarations"].([]interface{})
		if !ok {
			t.Fatal("list answers no declarations array")
		}
		return declarations
	}

	if none := list(nil); len(none) != 0 {
		t.Fatalf("list before any declaration = %v, want an empty array", none)
	}

	edge := call("quicbaas_fleet_node_declare", map[string]interface{}{
		"tenant_id": "acme", "name": "edge-1", "dns_names": []interface{}{"edge-1.example.com"},
	})
	id, _ := edge["id"].(string)
	if id == "" || edge["tenant_id"] != "acme" || edge["name"] != "edge-1" || edge["created_at"] == nil ||
		!reflect.DeepEqual(edge["dns_names"], []interface{}{"edge-1.example.com"}) {
		t.Fatalf("declare = %v, want edge-1 of acme with an id and its dns name", edge)
	}
	core := call("quicbaas_fleet_node_declare", map[string]interface{}{"name": "core-1"})

	if got := call("quicbaas_fleet_node_declaration_get", map[string]interface{}{"id": id}); !reflect.DeepEqual(got, edge) {
		t.Fatalf("get = %v, want %v", got, edge)
	}
	if got := list(map[string]interface{}{"tenant_id": "acme"}); !reflect.DeepEqual(got, []interface{}{core, edge}) {
		t.Fatalf("list = %v, want core-1 and edge-1", got)
	}
	if got := list(map[string]interface{}{"name": "edge-1"}); !reflect.DeepEqual(got, []interface{}{edge}) {
		t.Fatalf("list by name = %v, want edge-1 only", got)
	}
	if got := call("quicbaas_fleet_node_declaration_delete", map[string]interface{}{"id": id}); !reflect.DeepEqual(got, map[string]interface{}{"id": id, "deleted": true}) {
		t.Fatalf("delete = %v, want %s deleted", got, id)
	}
	if _, err := reg.ExecuteTool(acme, "quicbaas_fleet_node_declaration_get", map[string]interface{}{"id": id}); !dberrors.IsNotFound(err) {
		t.Fatalf("get after delete = %v, want not found", err)
	}
	if again := call("quicbaas_fleet_node_declare", map[string]interface{}{"name": "edge-1"}); again["id"] == id {
		t.Fatalf("the id %s was reused", id)
	}
}

// Each tool is listed and carries the permission of its REST route.
func TestFleetNodeDeclarationToolsListedAndAuthorized(t *testing.T) {
	reg := newFleetNodeDeclarationRegistry(t)
	listed := map[string]bool{}
	for _, tool := range reg.ListTools() {
		listed[tool.Name] = true
	}
	for name, want := range map[string][2]string{
		"quicbaas_fleet_node_declare":            {"orchestrator", "agent_register"},
		"quicbaas_fleet_node_declaration_get":    {"orchestrator", "status"},
		"quicbaas_fleet_node_declaration_list":   {"orchestrator", "status"},
		"quicbaas_fleet_node_declaration_delete": {"orchestrator", "agent_remove"},
	} {
		if !listed[name] || !isFleetNodeDeclarationTool(name) {
			t.Errorf("%s: listed %v, dispatched %v", name, listed[name], isFleetNodeDeclarationTool(name))
		}
		resource, action, ok := getToolQRDBPermission(name)
		if !ok || resource != want[0] || action != want[1] {
			t.Errorf("%s: permission %s:%s (mapped %v), want %s:%s", name, resource, action, ok, want[0], want[1])
		}
	}
}

// builtInRoleServicer resolves a role to its built-in grants.
type builtInRoleServicer struct {
	role.RoleServicer
}

func (builtInRoleServicer) ResolvePermissions(_ context.Context, roles []string) ([]permission.Permission, error) {
	var granted []permission.Permission
	for _, name := range roles {
		granted = append(granted, qrdbsdk.PermissionsForRole(name)...)
	}
	return granted, nil
}

// go-qrdb authorizes a tool call before the tool runs. Its authorizer refuses
// declare and delete to a caller whose role only reads, and every tool to a
// caller of another tenant.
func TestFleetNodeDeclarationTools_BuiltInRoles(t *testing.T) {
	quicbaaspermission.Register()
	authorizer := rbac.New(builtInRoleServicer{})
	for tool, writes := range map[string]bool{
		"quicbaas_fleet_node_declare":            true,
		"quicbaas_fleet_node_declaration_delete": true,
		"quicbaas_fleet_node_declaration_get":    false,
		"quicbaas_fleet_node_declaration_list":   false,
	} {
		resource, action, ok := getToolQRDBPermission(tool)
		if !ok {
			t.Fatalf("%s has no permission", tool)
		}
		for name, manages := range map[string]bool{
			permission.RoleAdmin: true, permission.RoleOperator: true,
			permission.RoleUser: false, permission.RoleAuditor: false,
		} {
			caller := &qrdbauth.Identity{Subject: "caller", TenantID: "acme", Roles: []string{name}}
			err := authorizer.Authorize(tenant.WithTenantID(context.Background(), "acme"), caller, resource, action)
			if admitted, want := err == nil, manages || !writes; admitted != want {
				t.Errorf("%s as %s: admitted %v, want %v (%v)", tool, name, admitted, want, err)
			}
			if err := authorizer.Authorize(tenant.WithTenantID(context.Background(), "other"), caller, resource, action); err == nil {
				t.Errorf("%s as %s of another tenant: want a refusal", tool, name)
			}
		}
	}
}

func TestFleetNodeDeclarationToolsRefuse(t *testing.T) {
	const (
		declare = "quicbaas_fleet_node_declare"
		get     = "quicbaas_fleet_node_declaration_get"
		list    = "quicbaas_fleet_node_declaration_list"
		remove  = "quicbaas_fleet_node_declaration_delete"
	)
	reg := newFleetNodeDeclarationRegistry(t)
	acme := tenantctx.WithTenant(context.Background(), "acme")
	globex := tenantctx.WithTenant(context.Background(), "globex")
	out, err := reg.executeFleetNodeDeclarationTool(acme, declare, map[string]interface{}{"name": "edge-1"})
	if err != nil {
		t.Fatalf("declare: %v", err)
	}
	id := out.(*service.FleetNodeDeclaration).ID

	cases := []struct {
		name string
		ctx  context.Context
		tool string
		args map[string]interface{}
		code dberrors.ErrorCode
	}{
		{"get another tenant's id", globex, get, map[string]interface{}{"id": id}, dberrors.ErrNotFound},
		{"delete another tenant's id", globex, remove, map[string]interface{}{"id": id}, dberrors.ErrNotFound},
		{"list by another tenant's name", globex, list, map[string]interface{}{"name": "edge-1"}, dberrors.ErrNotFound},
		{"list by a name not declared", acme, list, map[string]interface{}{"name": "absent"}, dberrors.ErrNotFound},
		{"a taken name", acme, declare, map[string]interface{}{"name": "edge-1"}, dberrors.ErrAlreadyExists},
		{"no name", acme, declare, nil, dberrors.ErrInvalidInput},
		{"dns_names a string", acme, declare, map[string]interface{}{"name": "edge-2", "dns_names": "edge-2.example.com"}, dberrors.ErrInvalidInput},
		{"dns_names with a number", acme, declare, map[string]interface{}{"name": "edge-2", "dns_names": []interface{}{"edge-2.example.com", 7}}, dberrors.ErrInvalidInput},
		{"dns_names null", acme, declare, map[string]interface{}{"name": "edge-2", "dns_names": nil}, dberrors.ErrInvalidInput},
		{"list by a name that is no string", acme, list, map[string]interface{}{"name": 7}, dberrors.ErrInvalidInput},
		{"an unknown tool", acme, "quicbaas_fleet_node_declaration_nope", nil, dberrors.ErrInvalidInput},
	}
	for _, tc := range cases {
		if _, err := reg.executeFleetNodeDeclarationTool(tc.ctx, tc.tool, tc.args); declarationErrorCode(err) != tc.code {
			t.Errorf("%s: err = %v, want code %v", tc.name, err, tc.code)
		}
	}
	if isFleetNodeDeclarationTool("quicbaas_fleet_node_declaration_nope") {
		t.Error("an unknown tool is dispatched as a declaration tool")
	}

	// A tenant that is not the caller's is refused by every tool.
	for _, tool := range []string{declare, get, list, remove} {
		_, err := reg.executeFleetNodeDeclarationTool(globex, tool, map[string]interface{}{"tenant_id": "acme", "id": id, "name": "edge-1"})
		if err == nil {
			t.Errorf("%s in another tenant: want a refusal", tool)
		}
	}

	// Nothing refused above declared or deleted anything.
	left, err := reg.executeFleetNodeDeclarationTool(acme, list, nil)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if got := left.(map[string]interface{})["declarations"].([]service.FleetNodeDeclaration); len(got) != 1 || got[0].ID != id {
		t.Errorf("declarations = %+v, want edge-1 only", got)
	}

	log, _ := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	for name, svc := range map[string]service.QuicBaaS{
		"no provider": &mockService{}, "a provider with no service": &fleetNodeDeclarationMockQuicBaaS{},
	} {
		if _, err := NewToolRegistry(svc, log).executeFleetNodeDeclarationTool(acme, list, nil); declarationErrorCode(err) != dberrors.ErrUnavailable {
			t.Errorf("%s: err = %v, want unavailable", name, err)
		}
	}
}
