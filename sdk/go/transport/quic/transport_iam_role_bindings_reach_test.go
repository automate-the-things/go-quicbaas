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

// The QUIC transport speaks the REST dialect, so a user's role-binding verbs
// (List, Add, Remove) reach the same quicbaasd routes the REST transport
// sends them to.

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

func TestIAMUserRoleBindings_QUIC_Reach(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []string
	)
	addr, shutdown := startTestHTTP3Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"role_bindings":[{"roleID":"r-1","tenantID":"t-1"}]}`))
	}))
	defer shutdown()

	tr, err := New(testTransportConfig(t, addr))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer tr.Close()

	bindings := iam.NewUserRoleBindingClient(tr)
	cases := []struct {
		name  string
		call  func(context.Context) error
		route string
	}{
		{"List", func(ctx context.Context) error {
			got, lerr := bindings.List(ctx, "t-1", "7")
			if lerr == nil && (len(got) != 1 || got[0].RoleID != "r-1" || got[0].TenantID != "t-1") {
				t.Errorf("List = %+v, want [{r-1 t-1}]", got)
			}
			return lerr
		}, "GET /api/v1/tenants/t-1/users/7/role-bindings"},
		{"Add", func(ctx context.Context) error {
			return bindings.Add(ctx, "t-1", "7", iam.RoleBinding{RoleID: "r-1"})
		}, "POST /api/v1/tenants/t-1/users/7/role-bindings"},
		{"Remove", func(ctx context.Context) error {
			return bindings.Remove(ctx, "t-1", "7", iam.RoleBinding{RoleID: "r-1", TenantID: "t-1"})
		}, "DELETE /api/v1/tenants/t-1/users/7/role-bindings/r-1?binding_tenant_id=t-1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			mu.Lock()
			before := len(requests)
			mu.Unlock()

			if err := c.call(ctx); err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}

			mu.Lock()
			sent := append([]string(nil), requests[before:]...)
			mu.Unlock()
			if len(sent) != 1 || sent[0] != c.route {
				t.Errorf("%s: server saw %v, want [%s]", c.name, sent, c.route)
			}
		})
	}
}
