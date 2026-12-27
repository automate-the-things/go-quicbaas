//go:build rest

package rest

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// A username is the password-login handle and a caller-resolution key, so
// renaming another user is a credential change: it needs tenants:delete, as
// an email or auth_methods change does, and a user may rename themselves.

func TestUpdateUser_CrossUserUsernameWithoutTenantsDeleteIsForbidden(t *testing.T) {
	f := newRoleAssignFixture(t, true)
	victim := f.createVictim(t)

	w := f.updateUserID(victim.ID, `{"username":"mallory-owned"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "victim", f.storedUser(t, victim.ID).Username)
}

func TestUpdateUser_CrossUserUsernameWithTenantsDeletePasses(t *testing.T) {
	f := newRoleAssignFixture(t, false)
	victim := f.createVictim(t)

	w := f.updateUserID(victim.ID, `{"username":"victim-renamed"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "victim-renamed", f.storedUser(t, victim.ID).Username)
}

func TestUpdateUser_SelfUsernamePassesWithoutTenantsDelete(t *testing.T) {
	f := newRoleAssignFixture(t, true)

	w := f.updateUserID(f.user.ID, `{"username":"mallory-renamed"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "mallory-renamed", f.storedUser(t, f.user.ID).Username)
	assert.Empty(t, f.authz.made(), "a self username change consulted the authorizer")
}

// Under go-qrdb's real scopes the tenant's administrator changes the email of
// another account in its tenant. A profile editor, a holder of tenants:create
// without tenants:delete and the administrator of another tenant are refused,
// and the account keeps its email.
func TestUpdateUser_CrossUserEmailUnderRealScopes(t *testing.T) {
	admin := map[string]bool{"users:update": true, "tenants:create": true, "tenants:delete": true}
	for _, tc := range []struct {
		name   string
		tenant string
		authz  qrdbsdk.Authorizer
		want   int
	}{
		{"tenant administrator", "acme", &scopeRuleAuthorizer{t: t, grants: admin}, http.StatusOK},
		{"users:update only", "acme", &scopeRuleAuthorizer{t: t, grants: map[string]bool{"users:update": true}}, http.StatusForbidden},
		{"tenants:create without tenants:delete", "acme", &grantListAuthorizer{
			scopeAuthorizerStub: &scopeAuthorizerStub{},
			grants:              map[string]bool{"users:update": true, "tenants:create": true},
		}, http.StatusForbidden},
		{"administrator of another tenant", "globex", &scopeRuleAuthorizer{t: t, grants: admin}, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRoleAssignFixture(t, false)
			victim := f.createVictim(t)
			f.handler.server.SetBarrierScopeAuthorizer(tc.authz)

			req := f.request(http.MethodPut, `{"email":"new@acme.com"}`,
				map[string]string{"tenant_id": "acme", "user_id": strconv.FormatUint(victim.ID, 10)})
			ctx := tenantctx.WithTenant(req.Context(), tc.tenant)
			ctx = qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "admin", TenantID: tc.tenant})
			ctx = auth.SubjectIntoContext(ctx, interfaces.Subject{
				ID:            "admin",
				TenantID:      tc.tenant,
				Authenticated: true,
				UserID:        f.user.ID,
				IDKind:        interfaces.SubjectIDUserID,
			})
			w := httptest.NewRecorder()
			f.handler.UpdateUser(w, req.WithContext(ctx))

			assert.Equal(t, tc.want, w.Code, w.Body.String())
			wantEmail := "victim@acme.com"
			if tc.want == http.StatusOK {
				wantEmail = "new@acme.com"
			}
			assert.Equal(t, wantEmail, f.storedUser(t, victim.ID).Email)
		})
	}
}
