//go:build !integration

package server

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// configPathPolicy applies effect to actions on resources for the service's
// principal in tenant.
func configPathPolicy(name, tenant string, effect iam.Effect, actions []string, resources ...string) *iam.Policy {
	p := abacTestPolicy(name, tenant, configTestPrincipal, resources[0], effect)
	p.Spec.Rules[0].Actions = actions
	p.Spec.Rules[0].Resources = resources
	return p
}

// storeConfigTestRole stores the service's role, reader, in tenant where the
// node's RBAC reads its grants, holding perms. No caller is behind the write:
// it is system role work in tenant.
func storeConfigTestRole(t *testing.T, node *qrdbnode.Node, tenant string, perms ...string) {
	t.Helper()
	roles := iam.NewQRDBRoleStorage(newPlatformRoleClientResolver(newNodeBackedShardedClient(node)).
		withServiceContext(callerContext).withSystemRoleService(nodeSystemRoleService(node)))
	ctx := systemRoleWorkIn(context.Background(), tenant)
	require.NoError(t, roles.CreateRole(ctx, &iam.Role{ID: "reader", Name: "reader", TenantID: tenant, Permissions: perms}))
}

// TestServiceConfig_AuthorizeRead_RealPDP: go-qrdb's own PDP decides the
// launcher's parameter read on the path. The plain parameters read
// permission covers every path no rule names; a deny on the path refuses
// it, and a permission on the path alone is not enough.
func TestServiceConfig_AuthorizeRead_RealPDP(t *testing.T) {
	const tenant = "acme"
	all := []string{"*"}
	allowParameters := configPathPolicy("grant-parameters", tenant, iam.EffectAllow, all, serviceConfigResource)
	plainRead := []string{serviceConfigResource + ":" + serviceConfigAction}
	cases := []struct {
		name     string
		policies []*iam.Policy
		// noRole leaves the service's role out of the node's role store;
		// otherwise it is stored holding perms.
		noRole  bool
		perms   []string
		allowed []string
		refused []string
		// rbacMiss are paths the PDP must answer a
		// *qrdbsdk.PermissionDeniedError for: no rule names them.
		rbacMiss []string
	}{
		{
			name:     "allow on parameters only",
			policies: []*iam.Policy{allowParameters},
			allowed:  []string{"/web/conf"},
			rbacMiss: []string{"/web/conf"},
		},
		{
			name: "a deny on the path",
			policies: []*iam.Policy{allowParameters,
				configPathPolicy("deny-conf", tenant, iam.EffectDeny, all, "parameters:/web/conf")},
			allowed: []string{"/web/db-url"},
			refused: []string{"/web/conf"},
		},
		{
			name: "a deny on a path pattern",
			policies: []*iam.Policy{allowParameters,
				configPathPolicy("deny-web", tenant, iam.EffectDeny, all, "parameters:/web/**")},
			allowed: []string{"/other/conf"},
			refused: []string{"/web/conf", "/web/db-url"},
		},
		{
			name: "a deny on the path with parameter:read only",
			policies: []*iam.Policy{allowParameters,
				configPathPolicy("deny-conf", tenant, iam.EffectDeny, []string{serviceConfigPathAction}, "parameters:/web/conf")},
			refused: []string{"/web/conf"},
		},
		{
			name:     "an allow on the path alone",
			policies: []*iam.Policy{configPathPolicy("grant-conf", tenant, iam.EffectAllow, all, "parameters:/web/conf")},
			refused:  []string{"/web/conf"},
		},
		{
			name:    "no policy",
			refused: []string{"/web/conf"},
		},
		{
			name:     "another tenant's policies",
			policies: []*iam.Policy{configPathPolicy("grant-parameters", "globex", iam.EffectAllow, all, serviceConfigResource)},
			refused:  []string{"/web/conf"},
		},
		{
			name:     "the role holds the plain permission",
			perms:    plainRead,
			allowed:  []string{"/web/conf"},
			rbacMiss: []string{"/web/conf"},
		},
		{
			name:     "the role holds the plain permission and a deny on the path",
			perms:    plainRead,
			policies: []*iam.Policy{configPathPolicy("deny-conf", tenant, iam.EffectDeny, all, "parameters:/web/conf")},
			allowed:  []string{"/web/db-url"},
			refused:  []string{"/web/conf"},
		},
		{
			// RBAC cannot resolve a role it does not store: the path check
			// fails to decide, and that refuses.
			name:     "allow on parameters for a role the node does not store",
			noRole:   true,
			policies: []*iam.Policy{allowParameters},
			refused:  []string{"/web/conf"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, node := newABACTestServer(t, true)
			if !tc.noRole {
				storeConfigTestRole(t, node, tenant, tc.perms...)
			}
			var policies []*qrdbsdk.ABACPolicy
			for _, p := range tc.policies {
				ap, err := policyToABAC(p)
				require.NoError(t, err)
				policies = append(policies, ap)
			}
			require.NoError(t, node.ABACPolicyReloader().Reload(policies))

			l := testLauncher(t, measuringEngine())
			l.authorizer = newQRDBPEPRBACAuthorizer(s)
			c := &serviceConfig{launcher: l, svc: configTestService()}
			subject, err := c.subject()
			require.NoError(t, err)
			ctx := tenantctx.WithTenant(context.Background(), tenant)

			for _, path := range tc.rbacMiss {
				for _, action := range []string{serviceConfigAction, serviceConfigPathAction} {
					err := l.authorizer.Authorize(ctx, subject, serviceConfigPathResource+path, action)
					var rbacDenied *qrdbsdk.PermissionDeniedError
					require.Truef(t, errors.As(err, &rbacDenied), "path %s %s with no rule: %T %v, want *qrdbsdk.PermissionDeniedError", path, action, err, err)
				}
			}
			for _, path := range tc.allowed {
				require.NoError(t, c.authorizeRead(ctx, subject, path), "path %s", path)
			}
			for _, path := range tc.refused {
				require.Error(t, c.authorizeRead(ctx, subject, path), "path %s", path)
			}
		})
	}
}
