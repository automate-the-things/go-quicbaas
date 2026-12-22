//go:build rest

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
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// widenOnDecision wraps a ceilingAuthorizer: when the ceiling first asks
// about permission, it starts an update that widens roleID and reports, in
// widenedEarly, whether that update committed within a short wait, while the
// write the decision gates had not yet run.
type widenOnDecision struct {
	*ceilingAuthorizer
	t            *testing.T
	store        *iam.IdentityStore
	roleID       string
	permission   string
	once         sync.Once
	updated      chan error
	widenedEarly bool
}

func (w *widenOnDecision) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	err := w.ceilingAuthorizer.Authorize(ctx, identity, resource, action)
	if resource+":"+action != w.permission {
		return err
	}
	w.once.Do(func() {
		go func() {
			widened := []string{"users:delete", "*:*"}
			_, uerr := w.store.UpdateRole(context.Background(), "tenant1", w.roleID, iam.UpdateRoleOptions{Permissions: &widened})
			w.updated <- uerr
		}()
		select {
		case uerr := <-w.updated:
			w.widenedEarly = true
			w.updated <- uerr
		case <-time.After(200 * time.Millisecond):
		}
	})
	return err
}

// #2963 review P1 4: user create and update decide the ceiling of the roles
// they name before the store writes the user. The roles are held from the
// decision until the write returns, so a role widened meanwhile lands only
// after the user write, never between the decision and it.
func TestRoleCeiling_UserWriteHoldsNamedRoles(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		body   string
		params map[string]string
		want   int
		call   func(h *IAMHandler) http.HandlerFunc
	}{
		{"update", http.MethodPut, "/api/v1/tenants/tenant1/users/11", `{"roles":["role-deleter"]}`,
			map[string]string{"tenant_id": "tenant1", "user_id": "11"}, http.StatusOK,
			func(h *IAMHandler) http.HandlerFunc { return h.UpdateUser }},
		{"create", http.MethodPost, "/api/v1/tenants/tenant1/users", `{"email":"held@example.com","username":"held","roles":["role-deleter"]}`,
			tenantParams, http.StatusCreated,
			func(h *IAMHandler) http.HandlerFunc { return h.CreateUser }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server, memStorage, handler := setupCeiling(t)
			authz := &widenOnDecision{
				ceilingAuthorizer: newCeilingAuthorizer("users:delete"),
				t:                 t,
				store:             iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: memStorage, RoleStorage: memStorage}),
				roleID:            "role-deleter",
				permission:        "users:delete",
				updated:           make(chan error, 1),
			}
			server.SetBarrierScopeAuthorizer(authz)
			w := httptest.NewRecorder()

			c.call(handler)(w, ceilingRequest(c.method, c.path, c.body, c.params))

			require.Equal(t, c.want, w.Code, "body: %s", w.Body.String())
			assert.False(t, authz.widenedEarly, "the role changed between the ceiling decision and the user write")
			select {
			case err := <-authz.updated:
				require.NoError(t, err, "the role update runs once the user write returned")
			case <-time.After(5 * time.Second):
				t.Fatal("the role update never ran after the user write")
			}
		})
	}
}
