package grpc

import (
	"context"
	stderrors "errors"
	"strconv"
	"strings"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// fakeRoleBindingIAMService is an iamService that also serves a user's role
// bindings, kept in memory the way the identity store keeps them: a blank
// binding tenant is the user's tenant, a duplicate add and an absent remove
// are refused, and an unknown user is not found.
type fakeRoleBindingIAMService struct {
	*mockIAMService

	mu       sync.Mutex
	bindings map[string][]qrdbsdk.RoleBinding // key: tenant/user
	roles    map[string]*iam.Role             // the roles a binding may name
	writes   int
}

// AddUserRoleBindingBounded reads the bound role and asks check before the
// write, as iam.IdentityStore.AddUserRoleBindingBounded does.
func (f *fakeRoleBindingIAMService) AddUserRoleBindingBounded(ctx context.Context, tenantID string, userID uint64, b qrdbsdk.RoleBinding, check iam.RoleGrantCheck) error {
	role, ok := f.roles[b.RoleID]
	if !ok {
		return iam.ErrRoleNotFound
	}
	if err := check(role); err != nil {
		return err
	}
	return f.AddUserRoleBinding(ctx, tenantID, userID, b)
}

func bindingKey(tenantID string, userID uint64) string {
	return tenantID + "/" + strconv.FormatUint(userID, 10)
}

func (f *fakeRoleBindingIAMService) user(tenantID string, userID uint64) ([]qrdbsdk.RoleBinding, string, error) {
	key := bindingKey(tenantID, userID)
	have, ok := f.bindings[key]
	if !ok {
		return nil, "", &errors.QBError{Code: errors.ErrNotFound, Op: "iam.user.get", Err: &iam.IAMMessageError{Message: "user not found"}}
	}
	return have, key, nil
}

func (f *fakeRoleBindingIAMService) ListUserRoleBindings(_ context.Context, tenantID string, userID uint64) ([]qrdbsdk.RoleBinding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	have, _, err := f.user(tenantID, userID)
	if err != nil {
		return nil, err
	}
	return append([]qrdbsdk.RoleBinding(nil), have...), nil
}

func (f *fakeRoleBindingIAMService) AddUserRoleBinding(_ context.Context, tenantID string, userID uint64, b qrdbsdk.RoleBinding) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	have, key, err := f.user(tenantID, userID)
	if err != nil {
		return err
	}
	if b.TenantID == "" {
		b.TenantID = tenantID
	}
	for _, h := range have {
		if h.RoleID == b.RoleID && strings.EqualFold(h.TenantID, b.TenantID) {
			return iam.ErrRoleBindingAlreadyBound
		}
	}
	f.bindings[key] = append(have, b)
	f.writes++
	return nil
}

func (f *fakeRoleBindingIAMService) RemoveUserRoleBinding(_ context.Context, tenantID string, userID uint64, b qrdbsdk.RoleBinding) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	have, key, err := f.user(tenantID, userID)
	if err != nil {
		return err
	}
	if b.TenantID == "" {
		b.TenantID = tenantID
	}
	next := make([]qrdbsdk.RoleBinding, 0, len(have))
	found := false
	for _, h := range have {
		if h.RoleID == b.RoleID && strings.EqualFold(h.TenantID, b.TenantID) {
			found = true
			continue
		}
		next = append(next, h)
	}
	if !found {
		return iam.ErrRoleBindingNotBound
	}
	f.bindings[key] = next
	f.writes++
	return nil
}

func newRoleBindingIAMServer(t *testing.T) (*IAMServer, *fakeRoleBindingIAMService) {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	svc := &fakeRoleBindingIAMService{
		mockIAMService: &mockIAMService{},
		bindings: map[string][]qrdbsdk.RoleBinding{
			bindingKey("t1", 30001): {{RoleID: "viewer", TenantID: "t1"}},
		},
		roles: map[string]*iam.Role{
			"viewer": {ID: "viewer", TenantID: "t1"},
			"editor": {ID: "editor", TenantID: "t1"},
		},
	}
	srv := NewIAMServer(svc, log)
	allowArgumentWrites(srv)
	return srv, svc
}

func TestIAMServer_UserRoleBindings_ListAddRemove(t *testing.T) {
	srv, svc := newRoleBindingIAMServer(t)
	ctx := rbCallerContext("t1")

	list, err := srv.ListUserRoleBindings(ctx, &iampb.ListUserRoleBindingsRequest{TenantId: "t1", UserId: "30001"})
	require.NoError(t, err)
	require.Len(t, list.RoleBindings, 1)
	assert.Equal(t, "viewer", list.RoleBindings[0].RoleId)
	assert.Equal(t, "t1", list.RoleBindings[0].TenantId)

	add, err := srv.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "editor"})
	require.NoError(t, err)
	assert.True(t, add.Success)

	_, err = srv.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "editor", BindingTenantId: "t1"})
	assert.Equal(t, codes.AlreadyExists, status.Code(err), "a duplicate binding is refused")

	list, err = srv.ListUserRoleBindings(ctx, &iampb.ListUserRoleBindingsRequest{TenantId: "t1", UserId: "30001"})
	require.NoError(t, err)
	require.Len(t, list.RoleBindings, 2)
	assert.Equal(t, "editor", list.RoleBindings[1].RoleId)
	assert.Equal(t, "t1", list.RoleBindings[1].TenantId)

	rm, err := srv.RemoveUserRoleBinding(ctx, &iampb.RemoveUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "viewer"})
	require.NoError(t, err)
	assert.True(t, rm.Success)

	_, err = srv.RemoveUserRoleBinding(ctx, &iampb.RemoveUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "viewer"})
	assert.Equal(t, codes.NotFound, status.Code(err), "an absent binding is not found")

	list, err = srv.ListUserRoleBindings(ctx, &iampb.ListUserRoleBindingsRequest{TenantId: "t1", UserId: "30001"})
	require.NoError(t, err)
	require.Len(t, list.RoleBindings, 1)
	assert.Equal(t, "editor", list.RoleBindings[0].RoleId)
	assert.Equal(t, 2, svc.writes)
}

// denyOnlyAuthorizer allows every decision except the permissions in deny,
// which it refuses as go-qrdb's PDP does, and the ones in fail, which it
// cannot decide.
type denyOnlyAuthorizer struct {
	deny, fail map[string]bool
}

func (a *denyOnlyAuthorizer) Authorize(_ context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	switch perm := resource + ":" + action; {
	case a.deny[perm]:
		return &qrdbsdk.PermissionDeniedError{}
	case a.fail[perm]:
		return stderrors.New("stored-user lookup failed")
	}
	return nil
}

// Findings 1 and 8 (#2963 review): binding a role is bounded by the role
// ceiling like assigning it. A refusal is PermissionDenied, an authorizer that
// cannot decide is Unavailable, and neither writes a binding.
func TestIAMServer_UserRoleBindings_AddBoundedByRoleCeiling(t *testing.T) {
	srv, svc := newRoleBindingIAMServer(t)
	svc.roles["deleter"] = &iam.Role{ID: "deleter", TenantID: "t1", Permissions: []string{"users:delete"}}
	ctx := rbCallerContext("t1")
	req := &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "deleter"}

	srv.SetArgumentAuthorizer(func() qrdbsdk.Authorizer {
		return &denyOnlyAuthorizer{deny: map[string]bool{"users:delete": true}}
	})
	_, err := srv.AddUserRoleBinding(ctx, req)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "got %v", err)
	assert.NotContains(t, status.Convert(err).Message(), "delete", "the refusal must name no permission")

	srv.SetArgumentAuthorizer(func() qrdbsdk.Authorizer {
		return &denyOnlyAuthorizer{fail: map[string]bool{"users:delete": true}}
	})
	_, err = srv.AddUserRoleBinding(ctx, req)
	assert.Equal(t, codes.Unavailable, status.Code(err), "got %v", err)
	assert.Zero(t, svc.writes, "a refused binding was written")

	allowArgumentWrites(srv)
	_, err = srv.AddUserRoleBinding(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, 1, svc.writes)
}

func TestIAMServer_UserRoleBindings_EmptyListIsNotAnError(t *testing.T) {
	srv, svc := newRoleBindingIAMServer(t)
	svc.bindings[bindingKey("t1", 30002)] = nil

	list, err := srv.ListUserRoleBindings(rbCallerContext("t1"), &iampb.ListUserRoleBindingsRequest{TenantId: "t1", UserId: "30002"})
	require.NoError(t, err)
	assert.Empty(t, list.RoleBindings)
}

func TestIAMServer_UserRoleBindings_UnknownUserNotFound(t *testing.T) {
	srv, _ := newRoleBindingIAMServer(t)
	_, err := srv.ListUserRoleBindings(rbCallerContext("t1"), &iampb.ListUserRoleBindingsRequest{TenantId: "t1", UserId: "39999"})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

func TestIAMServer_UserRoleBindings_CrossTenantBindingRefused(t *testing.T) {
	srv, svc := newRoleBindingIAMServer(t)
	ctx := rbCallerContext("t1")

	// A caller holding roles:assign in t1 cannot bind the user into t2: the
	// refusal comes before the grant recheck and the store.
	_, err := srv.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "editor", BindingTenantId: "t2"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "add: %v", err)
	_, err = srv.RemoveUserRoleBinding(ctx, &iampb.RemoveUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "viewer", BindingTenantId: "t2"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "remove: %v", err)
	assert.Zero(t, svc.writes)
	assert.Equal(t, []qrdbsdk.RoleBinding{{RoleID: "viewer", TenantID: "t1"}}, svc.bindings[bindingKey("t1", 30001)])

	// The user's own tenant, named explicitly, is accepted.
	_, err = srv.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "editor", BindingTenantId: "t1"})
	require.NoError(t, err)
}

// TestIAMServer_UserRoleBindings_StoredGrantRechecked proves a binding write
// asks the authorizer for the caller's stored roles:assign / roles:unassign
// in the user's tenant, so a token still carrying a revoked grant is refused
// and nothing is written.
func TestIAMServer_UserRoleBindings_StoredGrantRechecked(t *testing.T) {
	srv, svc := newRoleBindingIAMServer(t)
	authz := newRecordingAuthorizer()
	srv.SetArgumentAuthorizer(func() qrdbsdk.Authorizer { return authz })
	ctx := rbCallerContext("t1")

	_, err := srv.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "editor"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "add: %v", err)
	_, err = srv.RemoveUserRoleBinding(ctx, &iampb.RemoveUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "viewer"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "remove: %v", err)
	assert.Zero(t, svc.writes)
	assert.Equal(t, []string{"roles:assign", "roles:unassign"}, authz.asked)
	assert.Equal(t, []string{"t1", "t1"}, authz.tenants)

	// No authorizer installed fails closed.
	srv.SetArgumentAuthorizer(func() qrdbsdk.Authorizer { return nil })
	_, err = srv.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "editor"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "no authorizer: %v", err)

	// Granted, the writes land.
	authz = newRecordingAuthorizer("roles:assign", "roles:unassign")
	srv.SetArgumentAuthorizer(func() qrdbsdk.Authorizer { return authz })
	_, err = srv.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "editor"})
	require.NoError(t, err)
	_, err = srv.RemoveUserRoleBinding(ctx, &iampb.RemoveUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "editor"})
	require.NoError(t, err)
	assert.Equal(t, 2, svc.writes)
}

func TestIAMServer_UserRoleBindings_ForeignCallerTenantDenied(t *testing.T) {
	srv, svc := newRoleBindingIAMServer(t)
	ctx := rbCallerContext("t2")

	_, err := srv.ListUserRoleBindings(ctx, &iampb.ListUserRoleBindingsRequest{TenantId: "t1", UserId: "30001"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	_, err = srv.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "editor"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	_, err = srv.RemoveUserRoleBinding(ctx, &iampb.RemoveUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "viewer"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Zero(t, svc.writes)
}

func TestIAMServer_UserRoleBindings_InvalidArguments(t *testing.T) {
	srv, svc := newRoleBindingIAMServer(t)
	ctx := rbCallerContext("t1")

	for _, userID := range []string{"", "not-a-number"} {
		_, err := srv.ListUserRoleBindings(ctx, &iampb.ListUserRoleBindingsRequest{TenantId: "t1", UserId: userID})
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "list user_id %q", userID)
		_, err = srv.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: userID, RoleId: "editor"})
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "add user_id %q", userID)
		_, err = srv.RemoveUserRoleBinding(ctx, &iampb.RemoveUserRoleBindingRequest{TenantId: "t1", UserId: userID, RoleId: "viewer"})
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "remove user_id %q", userID)
	}

	_, err := srv.ListUserRoleBindings(ctx, &iampb.ListUserRoleBindingsRequest{UserId: "30001"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "tenant_id is required")
	_, err = srv.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: "30001"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "role_id is required")
	_, err = srv.RemoveUserRoleBinding(ctx, &iampb.RemoveUserRoleBindingRequest{TenantId: "t1", UserId: "30001"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "role_id is required")
	assert.Zero(t, svc.writes)
}

func TestIAMServer_UserRoleBindings_UnimplementedWithoutStore(t *testing.T) {
	srv, _ := newTestIAMServer(t)
	ctx := rbCallerContext("t1")

	_, err := srv.ListUserRoleBindings(ctx, &iampb.ListUserRoleBindingsRequest{TenantId: "t1", UserId: "30001"})
	assert.Equal(t, codes.Unimplemented, status.Code(err))
	_, err = srv.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "editor"})
	assert.Equal(t, codes.Unimplemented, status.Code(err))
	_, err = srv.RemoveUserRoleBinding(ctx, &iampb.RemoveUserRoleBindingRequest{TenantId: "t1", UserId: "30001", RoleId: "viewer"})
	assert.Equal(t, codes.Unimplemented, status.Code(err))
}

func iamMethodDescriptor(t *testing.T, name string) protoreflect.MethodDescriptor {
	t.Helper()
	d, err := protoregistry.GlobalFiles.FindDescriptorByName("quicbaas.iam.v1.IAMService")
	require.NoError(t, err)
	svc, ok := d.(protoreflect.ServiceDescriptor)
	require.True(t, ok)
	m := svc.Methods().ByName(protoreflect.Name(name))
	require.NotNil(t, m, "IAMService has no %s", name)
	return m
}

// TestIAMGRPCUserRoleBindingList_UsersRead pins the list to users:read on
// both the proto option the unified server enforces and the legacy mapping.
func TestIAMGRPCUserRoleBindingList_UsersRead(t *testing.T) {
	const method = "/quicbaas.iam.v1.IAMService/ListUserRoleBindings"
	perm, ok := protoPermissionOption(t, iamMethodDescriptor(t, "ListUserRoleBindings"))
	require.True(t, ok)
	assert.Equal(t, "users:read", perm)
	mapped, ok := grpcMethodPermissions[method]
	require.True(t, ok)
	assert.Equal(t, methodPermission{resource: "users", action: "read"}, mapped)
}

// TestIAMGRPCUserRoleBindingWritesMapped pins Add and Remove to
// roles:assign and roles:unassign on both the proto option and the legacy
// mapping, and drives the real interceptor: a caller holding the grant
// reaches the handler, one without it is refused before it.
func TestIAMGRPCUserRoleBindingWritesMapped(t *testing.T) {
	const tenant = "tenant-a"
	cases := map[string]struct {
		req  interface{}
		perm string
	}{
		"AddUserRoleBinding":    {&iampb.AddUserRoleBindingRequest{TenantId: tenant, UserId: "1", RoleId: "tenant_admin"}, "roles:assign"},
		"RemoveUserRoleBinding": {&iampb.RemoveUserRoleBindingRequest{TenantId: tenant, UserId: "1", RoleId: "tenant_admin"}, "roles:unassign"},
	}
	for name, tc := range cases {
		method := "/quicbaas.iam.v1.IAMService/" + name
		t.Run(name, func(t *testing.T) {
			perm, hasOption := protoPermissionOption(t, iamMethodDescriptor(t, name))
			require.True(t, hasOption, "%s must carry a proto permission option", name)
			assert.Equal(t, tc.perm, perm)
			mapped, ok := grpcMethodPermissions[method]
			require.True(t, ok, "%s must be mapped", method)
			assert.Equal(t, tc.perm, mapped.resource+":"+mapped.action)

			for _, granted := range []bool{true, false} {
				authz := &grantSetAuthorizer{
					token:    "tok",
					subject:  "caller-1",
					tenantID: tenant,
					granted:  map[string]bool{tc.perm: granted, "users:read": true, "users:update": true},
				}
				called := false
				handler := func(context.Context, interface{}) (interface{}, error) {
					called = true
					return "ok", nil
				}
				_, err := UnaryAuthorizationInterceptor(authz, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("tok"), tc.req,
					&grpc.UnaryServerInfo{FullMethod: method}, handler)
				if granted {
					require.NoError(t, err)
					assert.True(t, called, "a caller holding %s reaches the handler", tc.perm)
					continue
				}
				require.Error(t, err)
				assert.Equal(t, codes.PermissionDenied, status.Code(err))
				assert.False(t, called, "a caller without %s must not reach the handler", tc.perm)
			}
		})
	}
}
