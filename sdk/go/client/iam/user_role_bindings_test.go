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

package iam

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// roleBindingCapture records what the transport received.
type roleBindingCapture struct {
	service, method string
	body            string
}

func roleBindingTransport(t *testing.T, c *roleBindingCapture, resp interface{}, rerr error) *mockTransport {
	t.Helper()
	return &mockTransport{
		requestFunc: func(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
			c.service, c.method = service, method
			raw, err := json.Marshal(req)
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			c.body = string(raw)
			return resp, rerr
		},
	}
}

func TestNewUserRoleBindingClient(t *testing.T) {
	if NewUserRoleBindingClient(nil) != nil {
		t.Error("expected nil client for nil transport")
	}
	if NewUserRoleBindingClient(&mockTransport{}) == nil {
		t.Error("expected client for a transport")
	}
}

func TestUserRoleBindingClient_List(t *testing.T) {
	want := []RoleBinding{{RoleID: "r1", TenantID: "t1"}, {RoleID: "r2", TenantID: "t2"}}

	t.Run("typed reply and wire contract", func(t *testing.T) {
		var c roleBindingCapture
		client := NewUserRoleBindingClient(roleBindingTransport(t, &c, &userRoleBindingsResponse{RoleBindings: want}, nil))
		got, err := client.List(context.Background(), "tenant-1", "user-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if c.service != "quicbaas.IAM.User" || c.method != "ListRoleBindings" {
			t.Errorf("sent %s/%s", c.service, c.method)
		}
		if c.body != `{"tenant_id":"tenant-1","user_id":"user-1"}` {
			t.Errorf("request JSON %s", c.body)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})

	t.Run("map reply", func(t *testing.T) {
		var m map[string]interface{}
		if err := json.Unmarshal([]byte(`{"role_bindings":[{"roleID":"r1","tenantID":"t1"}]}`), &m); err != nil {
			t.Fatal(err)
		}
		var c roleBindingCapture
		client := NewUserRoleBindingClient(roleBindingTransport(t, &c, m, nil))
		got, err := client.List(context.Background(), "tenant-1", "user-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reflect.DeepEqual(got, []RoleBinding{{RoleID: "r1", TenantID: "t1"}}) {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("missing list is an error", func(t *testing.T) {
		for _, resp := range []interface{}{
			nil,
			&userRoleBindingsResponse{},
			userRoleBindingsResponse{},
			map[string]interface{}{},
			map[string]interface{}{"role_bindings": nil},
		} {
			var c roleBindingCapture
			client := NewUserRoleBindingClient(roleBindingTransport(t, &c, resp, nil))
			got, err := client.List(context.Background(), "tenant-1", "user-1")
			if err == nil || got != nil {
				t.Errorf("reply %#v: got %+v, %v; want nil and an error", resp, got, err)
			}
		}
	})

	t.Run("present empty list is empty", func(t *testing.T) {
		for _, resp := range []interface{}{
			map[string]interface{}{"role_bindings": []interface{}{}},
			&userRoleBindingsResponse{RoleBindings: []RoleBinding{}},
		} {
			var c roleBindingCapture
			client := NewUserRoleBindingClient(roleBindingTransport(t, &c, resp, nil))
			got, err := client.List(context.Background(), "tenant-1", "user-1")
			if err != nil || got == nil || len(got) != 0 {
				t.Errorf("reply %#v: got %+v, %v; want a non-nil empty list", resp, got, err)
			}
		}
	})

	t.Run("unexpected reply", func(t *testing.T) {
		var c roleBindingCapture
		client := NewUserRoleBindingClient(roleBindingTransport(t, &c, "bogus", nil))
		if _, err := client.List(context.Background(), "tenant-1", "user-1"); err == nil {
			t.Error("expected error for an unexpected reply")
		}
	})

	t.Run("invalid input", func(t *testing.T) {
		client := NewUserRoleBindingClient(&mockTransport{})
		cases := []struct {
			name           string
			ctx            context.Context
			tenant, userID string
		}{
			{"nil context", nil, "tenant-1", "user-1"},
			{"blank tenant", context.Background(), "", "user-1"},
			{"blank user", context.Background(), "tenant-1", ""},
		}
		for _, tc := range cases {
			if _, err := client.List(tc.ctx, tc.tenant, tc.userID); !errors.IsInvalidInput(err) {
				t.Errorf("%s: expected invalid input, got %v", tc.name, err)
			}
		}
	})

	t.Run("transport error", func(t *testing.T) {
		terr := errors.NewNotFound("test", "user not found")
		var c roleBindingCapture
		client := NewUserRoleBindingClient(roleBindingTransport(t, &c, nil, terr))
		if _, err := client.List(context.Background(), "tenant-1", "user-1"); err != terr {
			t.Errorf("expected the transport error unchanged, got %v", err)
		}
	})
}

func TestUserRoleBindingClient_AddRemove(t *testing.T) {
	type verb func(UserRoleBindingClient, context.Context, string, string, RoleBinding) error
	verbs := []struct {
		method string
		call   verb
	}{
		{"AddRoleBinding", func(c UserRoleBindingClient, ctx context.Context, tn, u string, b RoleBinding) error {
			return c.Add(ctx, tn, u, b)
		}},
		{"RemoveRoleBinding", func(c UserRoleBindingClient, ctx context.Context, tn, u string, b RoleBinding) error {
			return c.Remove(ctx, tn, u, b)
		}},
	}

	for _, v := range verbs {
		t.Run(v.method, func(t *testing.T) {
			t.Run("wire contract", func(t *testing.T) {
				var c roleBindingCapture
				client := NewUserRoleBindingClient(roleBindingTransport(t, &c, map[string]interface{}{"success": true}, nil))
				if err := v.call(client, context.Background(), "tenant-1", "user-1", RoleBinding{RoleID: "r1", TenantID: "t2"}); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if c.service != "quicbaas.IAM.User" || c.method != v.method {
					t.Errorf("sent %s/%s", c.service, c.method)
				}
				if c.body != `{"tenant_id":"tenant-1","user_id":"user-1","role_id":"r1","binding_tenant_id":"t2"}` {
					t.Errorf("request JSON %s", c.body)
				}
			})

			t.Run("blank binding tenant omitted", func(t *testing.T) {
				var c roleBindingCapture
				client := NewUserRoleBindingClient(roleBindingTransport(t, &c, nil, nil))
				if err := v.call(client, context.Background(), "tenant-1", "user-1", RoleBinding{RoleID: "r1"}); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if c.body != `{"tenant_id":"tenant-1","user_id":"user-1","role_id":"r1"}` {
					t.Errorf("request JSON %s", c.body)
				}
			})

			t.Run("failure reply", func(t *testing.T) {
				var c roleBindingCapture
				client := NewUserRoleBindingClient(roleBindingTransport(t, &c, map[string]interface{}{"success": false}, nil))
				if err := v.call(client, context.Background(), "tenant-1", "user-1", RoleBinding{RoleID: "r1"}); err == nil {
					t.Error("expected error for a failure reply")
				}
			})

			t.Run("invalid input", func(t *testing.T) {
				client := NewUserRoleBindingClient(&mockTransport{})
				ok := RoleBinding{RoleID: "r1"}
				cases := []struct {
					name           string
					ctx            context.Context
					tenant, userID string
					b              RoleBinding
				}{
					{"nil context", nil, "tenant-1", "user-1", ok},
					{"blank tenant", context.Background(), "", "user-1", ok},
					{"blank user", context.Background(), "tenant-1", "", ok},
					{"blank role", context.Background(), "tenant-1", "user-1", RoleBinding{TenantID: "t1"}},
				}
				for _, tc := range cases {
					if err := v.call(client, tc.ctx, tc.tenant, tc.userID, tc.b); !errors.IsInvalidInput(err) {
						t.Errorf("%s: expected invalid input, got %v", tc.name, err)
					}
				}
			})

			t.Run("transport error", func(t *testing.T) {
				terr := errors.NewNotFound("test", "role not found")
				var c roleBindingCapture
				client := NewUserRoleBindingClient(roleBindingTransport(t, &c, nil, terr))
				if err := v.call(client, context.Background(), "tenant-1", "user-1", RoleBinding{RoleID: "r1"}); err != terr {
					t.Errorf("expected the transport error unchanged, got %v", err)
				}
			})
		})
	}
}
