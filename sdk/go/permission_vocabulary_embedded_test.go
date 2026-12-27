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

package quicbaas

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	qrdbpermission "github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
)

const vocabTenant = "t-vocab"

// vocabService is the embedded backend for these tests: a real identity
// store, and a real policy engine whose decision point is go-qrdb's RBAC
// authorizer resolving role grants from that store — the composition the
// server uses, without the network.
type vocabService struct {
	service.QuicBaaS
	store  *iam.IdentityStore
	policy *iam.PolicyEngine
}

func (s *vocabService) GetIdentityStore(context.Context) (*iam.IdentityStore, error) {
	return s.store, nil
}

func (s *vocabService) GetPolicyEngine(context.Context) (*iam.PolicyEngine, error) {
	return s.policy, nil
}

// storeRoleServicer resolves role IDs to their permissions through the
// identity store; the rest of role.RoleServicer is not reached.
type storeRoleServicer struct {
	role.RoleServicer
	store *iam.IdentityStore
}

func (r *storeRoleServicer) ResolvePermissions(ctx context.Context, roleIDs []string) ([]qrdbpermission.Permission, error) {
	var out []qrdbpermission.Permission
	for _, id := range roleIDs {
		rl, err := r.store.GetRole(ctx, vocabTenant, id)
		if err != nil {
			return nil, err
		}
		for _, p := range rl.Permissions {
			out = append(out, qrdbpermission.Permission(p))
		}
	}
	return out, nil
}

// subjectAuthorizer projects an iam.Subject onto go-qrdb's identity, as the
// server's PEP authorizer does.
type subjectAuthorizer struct{ inner qrdbauth.Authorizer }

func (a subjectAuthorizer) Authorize(ctx context.Context, subject *iam.Subject, resource, action string) error {
	return a.inner.Authorize(ctx, &qrdbauth.Identity{
		Subject: subject.ID, TenantID: subject.TenantID, Roles: subject.Roles,
	}, resource, action)
}

type vocabFixture struct {
	store *iam.IdentityStore
	pep   iamsdk.PEPClient
	users iamsdk.UserClient
	ctx   context.Context
}

func newVocabFixture(t *testing.T) *vocabFixture {
	t.Helper()
	mem := iam.NewMemoryStorage()
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	authz := rbac.New(&storeRoleServicer{store: store}, rbac.WithCacheTTL(time.Nanosecond))
	svc := &vocabService{
		store: store,
		policy: iam.NewPolicyEngine(iam.PolicyEngineOptions{
			Storage:        iam.NewMemoryStorage(),
			RBACAuthorizer: subjectAuthorizer{inner: authz},
		}),
	}
	tr, err := embedded.New(svc)
	require.NoError(t, err)
	return &vocabFixture{
		store: store,
		pep:   iamsdk.NewPEPClient(tr),
		users: iamsdk.NewUserClient(tr),
		ctx:   transport.ContextWithTenant(context.Background(), vocabTenant),
	}
}

func (f *vocabFixture) role(t *testing.T, name string, perms ...string) *iam.Role {
	t.Helper()
	r, err := f.store.CreateRole(context.Background(), vocabTenant, iam.CreateRoleOptions{Name: name, Permissions: perms})
	require.NoError(t, err)
	return r
}

func (f *vocabFixture) check(t *testing.T, subject string, roles []string, perm Permission) *iamsdk.CheckResponse {
	t.Helper()
	resp, err := f.pep.Check(f.ctx, &iamsdk.CheckRequest{
		Subject:  iamsdk.CheckSubject{ID: subject, Roles: roles},
		Resource: qrdbpermission.Resource(perm),
		Action:   qrdbpermission.Action(perm),
	})
	require.NoError(t, err, "PEP Check must evaluate, not fail")
	return resp
}

// TestEmbeddedPEPCheck_DeclaredPermission is issue #2856's first acceptance
// test: on the embedded backend a principal holding a consumer-declared
// permission passes PEP Check, and one without it is denied with a reason.
func TestEmbeddedPEPCheck_DeclaredPermission(t *testing.T) {
	const declared Permission = "vocabdevice:read"
	const undeclared Permission = "vocabundeclared:read"
	require.NoError(t, DeclarePermissions(PermissionScopeSelf, []string{PermissionRoleAdmin}, declared))

	f := newVocabFixture(t)
	reader := f.role(t, "device-reader", string(declared), string(undeclared))

	allowed := f.check(t, "holder", []string{reader.ID}, declared)
	assert.True(t, allowed.Allowed, "a holder of a declared permission must pass: %s", allowed.Reason)
	assert.Equal(t, iamsdk.EffectAllow, allowed.Effect)

	denied := f.check(t, "stranger", nil, declared)
	assert.False(t, denied.Allowed, "a principal without the permission must be denied")
	assert.NotEmpty(t, denied.Reason, "a denial carries its reason")

	stillDenied := f.check(t, "holder", []string{reader.ID}, undeclared)
	assert.False(t, stillDenied.Allowed, "an undeclared permission stays denied even to a role listing it")
}

// TestEmbeddedPEPCheck_SeesRoleAssignedOnEmbedded is issue #2856's second
// acceptance test: User/AssignRole succeeds on the embedded transport and the
// role's permissions are then visible to PEP Check.
func TestEmbeddedPEPCheck_SeesRoleAssignedOnEmbedded(t *testing.T) {
	const declared Permission = "vocabcert:issue"
	require.NoError(t, DeclarePermissions(PermissionScopeSelf, nil, declared))

	f := newVocabFixture(t)
	issuer := f.role(t, "cert-issuer", string(declared))
	u, err := f.store.CreateUser(context.Background(), vocabTenant, iam.CreateUserOptions{
		Email: "grace@acme.test", Username: "grace", Name: "Grace", Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	userID := strconv.FormatUint(u.ID, 10)

	rolesOf := func() []string {
		held, err := f.store.GetUserRoles(context.Background(), vocabTenant, u.ID)
		require.NoError(t, err)
		ids := make([]string, 0, len(held))
		for _, r := range held {
			ids = append(ids, r.ID)
		}
		return ids
	}

	before := f.check(t, userID, rolesOf(), declared)
	assert.False(t, before.Allowed, "without the role the user must be denied")

	require.NoError(t, f.users.AssignRole(f.ctx, vocabTenant, userID, issuer.ID))

	after := f.check(t, userID, rolesOf(), declared)
	assert.True(t, after.Allowed, "the assigned role's permission must pass PEP Check: %s", after.Reason)
}
