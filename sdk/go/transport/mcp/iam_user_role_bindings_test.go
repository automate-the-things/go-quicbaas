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

// The SDK MCP transport maps the IAM user role-binding verbs onto the
// quicbaas_iam_user_{list,add,remove}_role_binding(s) server tools.

import (
	"context"
	"encoding/json"
	"testing"

	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

func TestIAMUserRoleBindings_MCP_ListCallsTool(t *testing.T) {
	want := []iam.RoleBinding{{RoleID: "r1", TenantID: "t-1"}}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal bindings: %v", err)
	}
	var wire []interface{}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal bindings: %v", err)
	}

	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_iam_user_list_role_bindings",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			if args["tenant_id"] != "t-1" || args["user_id"] != "7" {
				t.Errorf("args = %v, want tenant_id t-1 and user_id 7", args)
			}
			if _, ok := args["role_id"]; ok {
				t.Errorf("list args carry a role_id: %v", args)
			}
		},
		result: map[string]interface{}{"role_bindings": wire},
	})
	defer cleanup()

	got, err := iam.NewUserRoleBindingClient(tr).List(context.Background(), "t-1", "7")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("List = %v, want %v", got, want)
	}
}

func TestIAMUserRoleBindings_MCP_AddCallsTool(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_iam_user_add_role_binding",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			if args["tenant_id"] != "t-1" || args["user_id"] != "7" || args["role_id"] != "r1" || args["binding_tenant_id"] != "t-1" {
				t.Errorf("args = %v, want tenant_id t-1, user_id 7, role_id r1, binding_tenant_id t-1", args)
			}
		},
		result: map[string]interface{}{"success": true},
	})
	defer cleanup()

	if err := iam.NewUserRoleBindingClient(tr).Add(context.Background(), "t-1", "7", iam.RoleBinding{RoleID: "r1", TenantID: "t-1"}); err != nil {
		t.Fatalf("Add: %v", err)
	}
}

func TestIAMUserRoleBindings_MCP_RemoveCallsTool(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_iam_user_remove_role_binding",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			if args["tenant_id"] != "t-1" || args["user_id"] != "7" || args["role_id"] != "r1" {
				t.Errorf("args = %v, want tenant_id t-1, user_id 7, role_id r1", args)
			}
			if _, ok := args["binding_tenant_id"]; ok {
				t.Errorf("remove args carry a binding_tenant_id for a blank binding tenant: %v", args)
			}
		},
		result: map[string]interface{}{"success": true},
	})
	defer cleanup()

	if err := iam.NewUserRoleBindingClient(tr).Remove(context.Background(), "t-1", "7", iam.RoleBinding{RoleID: "r1"}); err != nil {
		t.Fatalf("Remove: %v", err)
	}
}

func TestIAMUserRoleBindings_MCP_ToolErrorSurfaces(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool:  "quicbaas_iam_user_add_role_binding",
		result:    map[string]interface{}{"error": "refused"},
		toolError: true,
	})
	defer cleanup()

	if err := iam.NewUserRoleBindingClient(tr).Add(context.Background(), "t-1", "7", iam.RoleBinding{RoleID: "r1"}); err == nil {
		t.Fatal("Add: want the tool error to surface")
	}
}

func TestIAMUserRoleBindings_MCP_ToolMap(t *testing.T) {
	for method, want := range map[string]string{
		"User.ListRoleBindings":  "quicbaas_iam_user_list_role_bindings",
		"User.AddRoleBinding":    "quicbaas_iam_user_add_role_binding",
		"User.RemoveRoleBinding": "quicbaas_iam_user_remove_role_binding",
	} {
		if got := iamToolMap[method]; got != want {
			t.Errorf("iamToolMap[%q] = %q, want %q", method, got, want)
		}
	}
}
