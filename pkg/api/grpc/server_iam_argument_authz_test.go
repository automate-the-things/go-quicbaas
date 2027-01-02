package grpc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/permscope"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// argumentIAMService is an IAMService whose user writes record that they
// ran; every other method is the nil embedded interface.
type argumentIAMService struct {
	IAMService
	created, updated bool
}

func (s *argumentIAMService) CreateUser(_ context.Context, user *iam.User, _ time.Duration) (*iam.User, string, *iam.InviteRecord, error) {
	s.created = true
	return &iam.User{ID: 7, TenantID: user.TenantID, Email: user.Email}, "", nil, nil
}

func (s *argumentIAMService) UpdateUser(_ context.Context, user *iam.User) (*iam.User, error) {
	s.updated = true
	return &iam.User{ID: user.ID, TenantID: user.TenantID}, nil
}

// GetUserByUsername finds no user, so the handler's role check matches a
// username caller by subject; the nil embedded interface would panic.
func (s *argumentIAMService) GetUserByUsername(context.Context, string, string) (*iam.User, error) {
	return nil, errors.New("not found")
}

// recordingAuthorizer is a go-qrdb authorizer that grants the permissions in
// granted and records each resource:action it is asked, the tenant bound in
// the context it was asked under, and the identity it was asked about.
type recordingAuthorizer struct {
	mu         sync.Mutex
	granted    map[string]bool
	asked      []string
	tenants    []string
	identities []*qrdbsdk.Identity
}

func newRecordingAuthorizer(granted ...string) *recordingAuthorizer {
	a := &recordingAuthorizer{granted: map[string]bool{}}
	for _, p := range granted {
		a.granted[p] = true
	}
	return a
}

func (a *recordingAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	perm := resource + ":" + action
	a.asked = append(a.asked, perm)
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	a.tenants = append(a.tenants, tenant)
	a.identities = append(a.identities, identity)
	if a.granted[perm] {
		return nil
	}
	return &qrdbsdk.PermissionDeniedError{}
}

const argumentTenant = "tenant-a"

// argumentAuthzContext is the context the unified module hands the handler:
// go-qrdb's identity and tenant, projected into the quicbaas subject.
func argumentAuthzContext() context.Context {
	ctx := qrdbsdk.WithIdentity(tenantctx.WithTenant(context.Background(), argumentTenant),
		&qrdbsdk.Identity{Subject: "alice", TenantID: argumentTenant, ScopePermissions: []string{"users:*", "roles:*"}})
	return withArgumentBearer(auth.ContextWithIdentitySubject(ctx))
}

// TestIAMServer_UnifiedArgumentCheckHonoursTheTokenScope: on the unified path
// the token and the PDP must both allow, so a supplemental permission the
// identity's verified scope lacks is refused before the authorizer is asked.
func TestIAMServer_UnifiedArgumentCheckHonoursTheTokenScope(t *testing.T) {
	authz := newRecordingAuthorizer("users:update", "roles:assign", "roles:unassign")
	srv, svc := newArgumentIAMServer(t, authz)
	ctx := auth.ContextWithIdentitySubject(qrdbsdk.WithIdentity(
		tenantctx.WithTenant(context.Background(), argumentTenant),
		&qrdbsdk.Identity{Subject: "alice", TenantID: argumentTenant, ScopePermissions: []string{"users:update"}}))

	_, err := srv.UpdateUser(ctx, &iampb.UpdateUserRequest{TenantId: argumentTenant, UserId: "7", Roles: []string{"admin"}})

	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.False(t, svc.updated)
	assert.NotContains(t, authz.asked, "roles:assign")
}

func newArgumentIAMServer(t *testing.T, authz qrdbsdk.Authorizer) (*IAMServer, *argumentIAMService) {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	svc := &argumentIAMService{}
	srv := NewIAMServer(svc, log)
	if authz != nil {
		srv.SetArgumentAuthorizer(func() qrdbsdk.Authorizer { return authz })
	}
	// The handler's own role and lifecycle check passes every caller here, so
	// what these tests observe is the argument check alone.
	srv.SetRoleAuthorizer(allowAllRoleAuthorizer{})
	return srv, svc
}

// withArgumentBearer attaches the bearer token the handler's role and
// lifecycle check reads.
func withArgumentBearer(ctx context.Context) context.Context {
	return metadata.NewIncomingContext(ctx, metadata.New(map[string]string{"authorization": "Bearer t"}))
}

// allowArgumentWrites installs an allow-all argument authorizer, for a
// fixture whose subject is not authorization.
func allowArgumentWrites(srv *IAMServer) {
	srv.SetArgumentAuthorizer(func() qrdbsdk.Authorizer { return &qrdbsdk.NoopAuthorizer{} })
}

// authenticatedCallerContext is callerContext with an authenticated subject
// of the tenant bound, for a user write whose arguments are authorized.
func authenticatedCallerContext(tenantID string) context.Context {
	return auth.SubjectIntoContext(callerContext(tenantID), interfaces.Subject{
		ID: "caller", TenantID: tenantID, Authenticated: true,
	})
}

func requireDenied(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "got %v", err)
}

func TestIAMServer_UpdateUserWithRolesNeedsRolesAssign(t *testing.T) {
	srv, svc := newArgumentIAMServer(t, newRecordingAuthorizer("users:update"))
	_, err := srv.UpdateUser(argumentAuthzContext(), &iampb.UpdateUserRequest{
		TenantId: argumentTenant, UserId: "7", Roles: []string{"admin"},
	})
	requireDenied(t, err)
	assert.False(t, svc.updated, "the service must not run without roles:assign")
}

func TestIAMServer_UpdateUserAttributesNeedRolesAssign(t *testing.T) {
	srv, svc := newArgumentIAMServer(t, newRecordingAuthorizer("users:update"))
	_, err := srv.UpdateUser(argumentAuthzContext(), &iampb.UpdateUserRequest{
		TenantId: argumentTenant, UserId: "7", Attributes: map[string]string{"department": "finance"},
	})
	requireDenied(t, err)
	assert.False(t, svc.updated)
}

func TestIAMServer_UpdateUserEmailNeedsTenantsDelete(t *testing.T) {
	srv, svc := newArgumentIAMServer(t, newRecordingAuthorizer("users:update"))
	_, err := srv.UpdateUser(argumentAuthzContext(), &iampb.UpdateUserRequest{
		TenantId: argumentTenant, UserId: "7", Email: "new@example.com",
	})
	requireDenied(t, err)
	assert.False(t, svc.updated)
}

// TestIAMServer_UpdateUserUsernameNeedsTenantsDelete proves a username
// change, the password-login handle, is a credential change: users:update
// alone is refused and the user is not written.
func TestIAMServer_UpdateUserUsernameNeedsTenantsDelete(t *testing.T) {
	srv, svc := newArgumentIAMServer(t, newRecordingAuthorizer("users:update"))
	_, err := srv.UpdateUser(argumentAuthzContext(), &iampb.UpdateUserRequest{
		TenantId: argumentTenant, UserId: "7", Username: "renamed",
	})
	requireDenied(t, err)
	assert.False(t, svc.updated)
}

func TestIAMServer_UpdateUserAuthMethodsNeedTenantsDelete(t *testing.T) {
	srv, svc := newArgumentIAMServer(t, newRecordingAuthorizer("users:update"))
	_, err := srv.UpdateUser(argumentAuthzContext(), &iampb.UpdateUserRequest{
		TenantId: argumentTenant, UserId: "7", AuthMethods: &iampb.AuthMethodsUpdate{Values: []string{"password"}},
	})
	requireDenied(t, err)
	assert.False(t, svc.updated)
}

// scopedAuthorizer is recordingAuthorizer under go-qrdb's declared tenancy
// scopes: a cross-tenant permission counts only for a system-tenant identity,
// whatever is granted.
type scopedAuthorizer struct {
	*recordingAuthorizer
	t *testing.T
}

func (a *scopedAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	if err := a.recordingAuthorizer.Authorize(ctx, identity, resource, action); err != nil {
		return err
	}
	resolver, err := permscope.New()
	require.NoError(a.t, err)
	scope, err := resolver.Scope(ctx, qrdbsdk.Permission(resource+":"+action))
	require.NoError(a.t, err)
	if scope == qrdbsdk.PermissionScopeCross && identity.TenantID != qrdbsdk.SystemTenantID {
		return &qrdbsdk.PermissionDeniedError{}
	}
	return nil
}

// TestIAMServer_UpdateUserEmailUnderRealScopes: the tenant's administrator
// changes the email of an account in its tenant; a profile editor, a holder
// of tenants:create without tenants:delete and the administrator of another
// tenant are refused before the write.
func TestIAMServer_UpdateUserEmailUnderRealScopes(t *testing.T) {
	admin := newRecordingAuthorizer("users:update", "tenants:create", "tenants:delete")
	for _, tc := range []struct {
		name    string
		tenant  string
		authz   qrdbsdk.Authorizer
		allowed bool
	}{
		{"tenant administrator", argumentTenant, &scopedAuthorizer{admin, t}, true},
		{"users:update only", argumentTenant, &scopedAuthorizer{newRecordingAuthorizer("users:update"), t}, false},
		{"tenants:create without tenants:delete", argumentTenant, newRecordingAuthorizer("users:update", "tenants:create"), false},
		{"administrator of another tenant", "tenant-b", &scopedAuthorizer{admin, t}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, svc := newArgumentIAMServer(t, tc.authz)
			ctx := withArgumentBearer(auth.ContextWithIdentitySubject(qrdbsdk.WithIdentity(
				tenantctx.WithTenant(context.Background(), tc.tenant),
				&qrdbsdk.Identity{Subject: "admin", TenantID: tc.tenant})))

			_, err := srv.UpdateUser(ctx, &iampb.UpdateUserRequest{
				TenantId: argumentTenant, UserId: "7", Email: "new@example.com",
			})

			assert.Equal(t, tc.allowed, svc.updated)
			if tc.allowed {
				require.NoError(t, err)
				return
			}
			requireDenied(t, err)
		})
	}
}

func TestIAMServer_UpdateUserLifecycleNeedsEnableOrDisable(t *testing.T) {
	t.Run("active without users:enable", func(t *testing.T) {
		srv, svc := newArgumentIAMServer(t, newRecordingAuthorizer("users:update", "users:disable"))
		_, err := srv.UpdateUser(argumentAuthzContext(), &iampb.UpdateUserRequest{
			TenantId: argumentTenant, UserId: "7", Lifecycle: string(iam.LifecycleActive),
		})
		requireDenied(t, err)
		assert.False(t, svc.updated)
	})
	t.Run("suspended without users:disable", func(t *testing.T) {
		srv, svc := newArgumentIAMServer(t, newRecordingAuthorizer("users:update", "users:enable"))
		_, err := srv.UpdateUser(argumentAuthzContext(), &iampb.UpdateUserRequest{
			TenantId: argumentTenant, UserId: "7", Lifecycle: "suspended",
		})
		requireDenied(t, err)
		assert.False(t, svc.updated)
	})
}

func TestIAMServer_CreateUserWithRolesNeedsRolesAssign(t *testing.T) {
	srv, svc := newArgumentIAMServer(t, newRecordingAuthorizer("users:create"))
	_, err := srv.CreateUser(argumentAuthzContext(), &iampb.CreateUserRequest{
		TenantId: argumentTenant, Email: "bob@example.com", Roles: []string{"admin"},
	})
	requireDenied(t, err)
	assert.False(t, svc.created, "the service must not run without roles:assign")
}

func TestIAMServer_ArgumentChecksFailClosed(t *testing.T) {
	req := &iampb.UpdateUserRequest{TenantId: argumentTenant, UserId: "7", Roles: []string{"admin"}}

	t.Run("no authorizer installed", func(t *testing.T) {
		srv, svc := newArgumentIAMServer(t, nil)
		_, err := srv.UpdateUser(argumentAuthzContext(), req)
		requireDenied(t, err)
		assert.False(t, svc.updated)
	})
	t.Run("resolver returns nil", func(t *testing.T) {
		srv, svc := newArgumentIAMServer(t, nil)
		srv.SetArgumentAuthorizer(func() qrdbsdk.Authorizer { return nil })
		_, err := srv.UpdateUser(argumentAuthzContext(), req)
		requireDenied(t, err)
		assert.False(t, svc.updated)
	})
	t.Run("no identity and no authenticated subject", func(t *testing.T) {
		authz := newRecordingAuthorizer("users:update", "roles:assign")
		srv, svc := newArgumentIAMServer(t, authz)
		ctx := tenantctx.WithTenant(context.Background(), argumentTenant)
		_, err := srv.UpdateUser(ctx, req)
		require.Error(t, err)
		assert.False(t, svc.updated)
		assert.Empty(t, authz.asked, "nobody to ask about")
	})
}

func TestIAMServer_ArgumentChecksAskForTheTargetTenant(t *testing.T) {
	authz := newRecordingAuthorizer("users:update", "roles:assign", "roles:unassign", "users:enable", "users:disable")
	srv, svc := newArgumentIAMServer(t, authz)
	req := &iampb.UpdateUserRequest{
		TenantId: argumentTenant, UserId: "7", Roles: []string{"admin"},
		Attributes: map[string]string{"department": "finance"}, Lifecycle: string(iam.LifecycleActive),
	}
	_, err := srv.UpdateUser(argumentAuthzContext(), req)
	require.NoError(t, err)
	assert.True(t, svc.updated)

	argPerms, err := grpcArgumentPermissionsFor(iampb.IAMService_UpdateUser_FullMethodName, req)
	require.NoError(t, err)
	want := append([]string{"users:update"}, argPerms...)
	assert.Equal(t, want, authz.asked)
	for _, tenant := range authz.tenants {
		assert.Equal(t, argumentTenant, tenant)
	}
}

func TestIAMServer_UnifiedCertificateIdentityIsDecidedByThePDP(t *testing.T) {
	certIdentity := func() *qrdbsdk.Identity {
		return &qrdbsdk.Identity{Subject: "admin", TenantID: argumentTenant, Roles: []string{"admin"},
			Metadata: map[string]string{"tenant_source": "ou"}}
	}
	ctxFor := func(id *qrdbsdk.Identity) context.Context {
		return withArgumentBearer(auth.ContextWithIdentitySubject(qrdbsdk.WithIdentity(tenantctx.WithTenant(context.Background(), argumentTenant), id)))
	}
	newReq := func() *iampb.UpdateUserRequest {
		return &iampb.UpdateUserRequest{
			TenantId: argumentTenant, UserId: "7", Roles: []string{"admin"},
			Attributes: map[string]string{"department": "finance"}, Lifecycle: string(iam.LifecycleActive),
		}
	}

	t.Run("granted certificate caller succeeds", func(t *testing.T) {
		authz := newRecordingAuthorizer("users:update", "roles:assign", "roles:unassign", "users:enable")
		srv, svc := newArgumentIAMServer(t, authz)
		req := newReq()
		_, err := srv.UpdateUser(ctxFor(certIdentity()), req)
		require.NoError(t, err)
		assert.True(t, svc.updated)

		argPerms, err := grpcArgumentPermissionsFor(iampb.IAMService_UpdateUser_FullMethodName, req)
		require.NoError(t, err)
		want := append([]string{"users:update"}, argPerms...)
		assert.Equal(t, want, authz.asked)
	})

	t.Run("certificate caller the PDP refuses is denied", func(t *testing.T) {
		authz := newRecordingAuthorizer("users:update")
		srv, svc := newArgumentIAMServer(t, authz)
		_, err := srv.UpdateUser(ctxFor(certIdentity()), newReq())
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, svc.updated)
	})

	t.Run("token identity with no scopes is refused before the PDP", func(t *testing.T) {
		authz := newRecordingAuthorizer("users:update", "roles:assign", "roles:unassign", "users:enable", "users:disable")
		srv, svc := newArgumentIAMServer(t, authz)
		id := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "alice", TenantID: argumentTenant, Roles: []string{"admin"}}, 42)
		_, err := srv.UpdateUser(ctxFor(id), newReq())
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, svc.updated)
		assert.Empty(t, authz.asked)
	})
}

func TestIAMServer_LegacySubjectIsAskedToo(t *testing.T) {
	authz := newRecordingAuthorizer()
	srv, svc := newArgumentIAMServer(t, authz)
	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), argumentTenant), interfaces.Subject{
		ID: "alice", TenantID: argumentTenant, Roles: []string{"member"}, Authenticated: true,
	})
	_, err := srv.UpdateUser(ctx, &iampb.UpdateUserRequest{
		TenantId: argumentTenant, UserId: "7", Roles: []string{"admin"},
	})
	requireDenied(t, err)
	assert.False(t, svc.updated)
	require.NotEmpty(t, authz.identities)
	identity := authz.identities[0]
	assert.Equal(t, "alice", identity.Subject)
	assert.Equal(t, argumentTenant, identity.TenantID)
	assert.Equal(t, []string{"member"}, identity.Roles)
}

func TestIAMServer_PlainUserWritesAskOnlyTheMethodPermission(t *testing.T) {
	authz := newRecordingAuthorizer("users:update", "users:create")
	srv, svc := newArgumentIAMServer(t, authz)
	_, err := srv.UpdateUser(argumentAuthzContext(), &iampb.UpdateUserRequest{
		TenantId: argumentTenant, UserId: "7", Name: "Alice",
	})
	require.NoError(t, err)
	assert.True(t, svc.updated)

	_, err = srv.CreateUser(argumentAuthzContext(), &iampb.CreateUserRequest{
		TenantId: argumentTenant, Email: "bob@example.com",
	})
	// A create that names no role asks no more than that either, and is then
	// refused for the role it lacks, not for a permission.
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "got %v", err)
	assert.False(t, svc.created, "a create that names no role must not reach the service")
	assert.Equal(t, []string{"users:update", "users:create"}, authz.asked)

	// Without an authorizer the unified path now has nothing to ask the
	// method permission of, so a plain write is refused.
	srv, svc = newArgumentIAMServer(t, nil)
	_, err = srv.UpdateUser(argumentAuthzContext(), &iampb.UpdateUserRequest{
		TenantId: argumentTenant, UserId: "7", Name: "Alice",
	})
	requireDenied(t, err)
	assert.False(t, svc.updated)
}

// TestIAMServer_UnifiedProfileOnlyUpdateAsksTheCurrentGrant pins that a
// profile-only UpdateUser on the unified listener asks the method permission
// itself, under the token's scope ceiling and through the current-user
// authorizer, so a grant revoked since the token was issued no longer
// authorizes the write.
func TestIAMServer_UnifiedProfileOnlyUpdateAsksTheCurrentGrant(t *testing.T) {
	req := &iampb.UpdateUserRequest{TenantId: argumentTenant, UserId: "7", Name: "Alice"}

	// (i) The grant is held: the call passes and users:update was asked.
	granted := newRecordingAuthorizer("users:update")
	srv, svc := newArgumentIAMServer(t, granted)
	_, err := srv.UpdateUser(argumentAuthzContext(), req)
	require.NoError(t, err)
	assert.True(t, svc.updated)
	assert.Contains(t, granted.asked, "users:update")

	// (ii) The same identity after the grant is revoked: refused.
	revoked := newRecordingAuthorizer()
	srv, svc = newArgumentIAMServer(t, revoked)
	_, err = srv.UpdateUser(argumentAuthzContext(), req)
	requireDenied(t, err)
	assert.False(t, svc.updated, "a revoked users:update grant must not authorize the write")

	// (iii) The token's scope lacks users:update: refused before the
	// authorizer is asked, even with the grant present.
	ceiling := newRecordingAuthorizer("users:update")
	srv, svc = newArgumentIAMServer(t, ceiling)
	ctx := qrdbsdk.WithIdentity(tenantctx.WithTenant(context.Background(), argumentTenant),
		&qrdbsdk.Identity{Subject: "alice", TenantID: argumentTenant, ScopePermissions: []string{"users:read"}})
	_, err = srv.UpdateUser(auth.ContextWithIdentitySubject(ctx), req)
	requireDenied(t, err)
	assert.False(t, svc.updated)
	assert.Empty(t, ceiling.asked, "the authorizer must not be asked past the scope ceiling")
}

// multiPermValidator is a validator that accepts one bearer token and grants
// a set of permissions, returning a fixed AuthorizedContext.
type multiPermValidator struct {
	token    string
	granted  map[string]bool
	authzCtx *platformtoken.AuthorizedContext
}

func (v *multiPermValidator) Authorize(_ context.Context, token, requiredPerm, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	if token != v.token {
		return nil, &platformtoken.InvalidTokenError{Detail: "signature did not verify"}
	}
	if !v.granted[requiredPerm] {
		return nil, &platformtoken.ScopeDeniedError{Required: requiredPerm}
	}
	return v.authzCtx, nil
}

// scopeHonouringAuthorizer allows a permission when the identity carries it
// as a verified token scope, or one of its roles grants it.
type scopeHonouringAuthorizer struct {
	mu         sync.Mutex
	roleGrants map[string][]string
	asked      []string
}

func (a *scopeHonouringAuthorizer) Authorize(_ context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	perm := resource + ":" + action
	a.asked = append(a.asked, perm)
	if identity == nil {
		return &qrdbsdk.PermissionDeniedError{}
	}
	for _, p := range identity.ScopePermissions {
		if p == perm {
			return nil
		}
	}
	for _, role := range identity.Roles {
		for _, p := range a.roleGrants[role] {
			if p == perm {
				return nil
			}
		}
	}
	return &qrdbsdk.PermissionDeniedError{}
}

func TestIAMServer_ScopeOnlyCallerPassesArgumentCheckThroughInterceptor(t *testing.T) {
	run := func(t *testing.T, scopes []string) (*argumentIAMService, error) {
		t.Helper()
		granted := map[string]bool{}
		for _, s := range scopes {
			granted[s] = true
		}
		validator := &multiPermValidator{
			token:   "scope-token",
			granted: granted,
			authzCtx: &platformtoken.AuthorizedContext{
				Subject:  "alice",
				TenantID: argumentTenant,
				Roles:    nil,
				Scopes:   scopes,
			},
		}
		authz := &scopeHonouringAuthorizer{}
		srv, svc := newArgumentIAMServer(t, authz)
		interceptor := UnaryAuthorizationInterceptor(validator, WithRBACAuthorizer(authz))
		info := &grpc.UnaryServerInfo{FullMethod: iampb.IAMService_CreateUser_FullMethodName}
		handler := func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.CreateUser(ctx, req.(*iampb.CreateUserRequest))
		}
		_, err := interceptor(ctxWithBearer("scope-token"), &iampb.CreateUserRequest{
			TenantId: argumentTenant, Email: "bob@example.com", Roles: []string{"admin"},
		}, info, handler)
		return svc, err
	}

	t.Run("users:create and roles:assign scopes create a user with roles", func(t *testing.T) {
		svc, err := run(t, []string{"users:create", "roles:assign"})
		require.NoError(t, err)
		assert.True(t, svc.created, "the verified scopes grant the create with roles")
	})

	t.Run("users:create scope alone is denied a user with roles", func(t *testing.T) {
		svc, err := run(t, []string{"users:create"})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, svc.created, "the service must not run without roles:assign")
	})
}
