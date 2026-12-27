// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"testing"

	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

func newRoleBindingClient(t *testing.T) (*iamRecorder, iamsdk.UserRoleBindingClient) {
	t.Helper()
	rec := newIAMRecorder(t)
	tr := newTestTransport(t, rec.server)
	t.Cleanup(func() { _ = tr.Close() })
	return rec, iamsdk.NewUserRoleBindingClient(tr)
}

func TestIAMHandler_ListUserRoleBindings(t *testing.T) {
	rec, client := newRoleBindingClient(t)
	rec.respBody = `{"role_bindings":[{"roleID":"r1","tenantID":"t1"}]}`

	got, err := client.List(context.Background(), "t1", "7")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if rec.gotMethod != http.MethodGet || rec.gotPath != "/api/v1/tenants/t1/users/7/role-bindings" {
		t.Errorf("request = %s %s, want GET /api/v1/tenants/t1/users/7/role-bindings", rec.gotMethod, rec.gotPath)
	}
	if len(got) != 1 || got[0].RoleID != "r1" || got[0].TenantID != "t1" {
		t.Errorf("List = %+v, want [{r1 t1}]", got)
	}
}

func TestIAMHandler_AddUserRoleBinding(t *testing.T) {
	cases := []struct {
		name    string
		binding iamsdk.RoleBinding
		want    map[string]string
	}{
		{"binding tenant", iamsdk.RoleBinding{RoleID: "r1", TenantID: "t1"}, map[string]string{"role_id": "r1", "binding_tenant_id": "t1"}},
		{"blank binding tenant", iamsdk.RoleBinding{RoleID: "r1"}, map[string]string{"role_id": "r1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, client := newRoleBindingClient(t)
			if err := client.Add(context.Background(), "t1", "7", tc.binding); err != nil {
				t.Fatalf("Add: %v", err)
			}
			if rec.gotMethod != http.MethodPost || rec.gotPath != "/api/v1/tenants/t1/users/7/role-bindings" {
				t.Errorf("request = %s %s, want POST /api/v1/tenants/t1/users/7/role-bindings", rec.gotMethod, rec.gotPath)
			}
			var body map[string]string
			if err := json.Unmarshal(rec.gotBody, &body); err != nil {
				t.Fatalf("decode body %q: %v", rec.gotBody, err)
			}
			if len(body) != len(tc.want) {
				t.Errorf("body = %v, want %v", body, tc.want)
			}
			for k, v := range tc.want {
				if body[k] != v {
					t.Errorf("body[%q] = %q, want %q (body %v)", k, body[k], v, body)
				}
			}
		})
	}
}

func TestIAMHandler_RemoveUserRoleBinding(t *testing.T) {
	cases := []struct {
		name    string
		binding iamsdk.RoleBinding
		want    string
	}{
		{"binding tenant", iamsdk.RoleBinding{RoleID: "r1", TenantID: "t1"}, "/api/v1/tenants/t1/users/7/role-bindings/r1?binding_tenant_id=t1"},
		{"blank binding tenant", iamsdk.RoleBinding{RoleID: "r1"}, "/api/v1/tenants/t1/users/7/role-bindings/r1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, client := newRoleBindingClient(t)
			if err := client.Remove(context.Background(), "t1", "7", tc.binding); err != nil {
				t.Fatalf("Remove: %v", err)
			}
			if rec.gotMethod != http.MethodDelete || rec.gotRawPath != tc.want {
				t.Errorf("request = %s %s, want DELETE %s", rec.gotMethod, rec.gotRawPath, tc.want)
			}
		})
	}
}

func TestIAMHandler_UserRoleBindingPathEscaped(t *testing.T) {
	rec, client := newRoleBindingClient(t)
	if err := client.Remove(context.Background(), "t1", "a/b", iamsdk.RoleBinding{RoleID: "r/1"}); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if want := "/api/v1/tenants/t1/users/a%2Fb/role-bindings/r%2F1"; rec.gotRawPath != want {
		t.Errorf("request URI = %s, want %s", rec.gotRawPath, want)
	}
}
