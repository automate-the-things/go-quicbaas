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

package grpc

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// This file drives the WHOLE gRPC chain — protobuf request, IAMServer, the
// service adapter, the identity store, the in-memory storage — rather than a
// mock, because the defects it covers lived in the translation between those
// layers. The Unix transport is the gRPC transport over a domain socket, so it
// speaks this exact contract.

// newRealIAMGRPCStack builds an IAMServer over a real identity store.
func newRealIAMGRPCStack(t *testing.T) (*IAMServer, *iam.MemoryStorage) {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)

	mem := iam.NewMemoryStorage()
	tenants := iam.NewDefaultTenantManager(mem)
	_, err = tenants.CreateTenant(callerContext("acme"), iam.CreateTenantOptions{ID: "acme", Name: "Acme"})
	require.NoError(t, err)
	// Every create names a role, so the tenant holds one to name.
	require.NoError(t, mem.CreateRole(callerContext("acme"), &iam.Role{ID: "member", TenantID: "acme", Name: "member"}))

	store := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: mem,
		RoleStorage: mem,
		Tenants:     tenants,
	})
	adapter := NewIAMServiceAdapter(tenants, store, nil, nil, nil, nil)
	srv := NewIAMServer(adapter, log)
	allowArgumentWrites(srv)
	return srv, mem
}

// TestGRPC_CreateUserCarriesTheRequestedUsername proves the protobuf request
// carries a username distinct from the display name all the way to the store.
//
// It could not before: the message had no username field at all, so this
// transport derived one from the local part of the email and the caller's
// username was unreachable — the same SDK call meant different things depending
// on the wire underneath it.
func TestGRPC_CreateUserCarriesTheRequestedUsername(t *testing.T) {
	srv, mem := newRealIAMGRPCStack(t)
	ctx := authenticatedCallerContext("acme")

	created, err := srv.CreateUser(ctx, &iampb.CreateUserRequest{
		TenantId: "acme",
		// The email local part is DELIBERATELY not the handle. This transport
		// derives a handle from the email when none is sent, so an email of
		// "grace@acme.test" would make a dropped username indistinguishable
		// from a carried one.
		Email:     "ghopper@acme.test",
		Username:  "grace",
		Name:      "Grace Hopper",
		Lifecycle: string(iam.LifecycleActive),
		Roles:     []string{"member"},
	})
	require.NoError(t, err)
	assert.Equal(t, "grace", created.Username, "the response dropped the username")
	assert.Equal(t, "Grace Hopper", created.Name)

	if _, err := mem.GetUserByUsername(ctx, "acme", "ghopper"); err == nil {
		t.Fatal("the email-derived handle was stored: the requested username was dropped")
	}
	stored, err := mem.GetUserByUsername(ctx, "acme", "grace")
	require.NoError(t, err, "the account must resolve by the username the request asked for")
	assert.Equal(t, "Grace Hopper", stored.Name)

	_, err = mem.GetUserByUsername(ctx, "acme", "Grace Hopper")
	assert.Error(t, err, "the display name must not resolve as a username")
}

// TestCreateUser_NoRoleRefused proves a create that names no role is refused as
// an invalid argument that says what follows from it, and writes no user.
func TestCreateUser_NoRoleRefused(t *testing.T) {
	for name, roles := range map[string][]string{
		"absent or empty list": nil,
		"empty name":           {""},
		"blank names":          {" ", "\t"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, mem := newRealIAMGRPCStack(t)
			ctx := authenticatedCallerContext("acme")

			_, err := srv.CreateUser(ctx, &iampb.CreateUserRequest{
				TenantId:  "acme",
				Email:     "norole@acme.test",
				Username:  "norole",
				Lifecycle: string(iam.LifecycleActive),
				Roles:     roles,
			})
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err), "got %v", err)
			assert.Contains(t, err.Error(), "at least one role is required")
			assert.Contains(t, err.Error(), "an account with no role is permitted nothing")

			_, err = mem.GetUserByEmail(ctx, "acme", "norole@acme.test")
			assert.Error(t, err, "a refused create must write no user")
		})
	}
}

// TestGRPC_CreateUserWithoutAUsernameStillDerivesOne pins the behaviour a caller
// that names no username relies on — this transport has always supplied one, and
// making the field carryable must not make it mandatory.
func TestGRPC_CreateUserWithoutAUsernameStillDerivesOne(t *testing.T) {
	srv, mem := newRealIAMGRPCStack(t)
	ctx := authenticatedCallerContext("acme")

	created, err := srv.CreateUser(ctx, &iampb.CreateUserRequest{
		TenantId:  "acme",
		Email:     "heidi@acme.test",
		Name:      "Heidi",
		Lifecycle: string(iam.LifecycleActive),
		Roles:     []string{"member"},
	})
	require.NoError(t, err)
	assert.Equal(t, "heidi", created.Username, "an omitted username must be derived from the email")

	_, err = mem.GetUserByUsername(ctx, "acme", "heidi")
	require.NoError(t, err)
}

// TestGRPC_UpdateUserChangesTheUsername proves the update message carries it too.
func TestGRPC_UpdateUserChangesTheUsername(t *testing.T) {
	srv, mem := newRealIAMGRPCStack(t)
	ctx := authenticatedCallerContext("acme")

	created, err := srv.CreateUser(ctx, &iampb.CreateUserRequest{
		TenantId:  "acme",
		Email:     "ada@acme.test",
		Username:  "ada",
		Name:      "Ada One",
		Lifecycle: string(iam.LifecycleActive),
		Roles:     []string{"member"},
	})
	require.NoError(t, err)

	// A username change is a credential change, so the caller is an
	// authenticated subject whose tenants:create the argument authorizer allows.
	updated, err := srv.UpdateUser(authenticatedCallerContext("acme"), &iampb.UpdateUserRequest{
		TenantId: "acme",
		UserId:   created.Id,
		Username: "adalovelace",
		Name:     "Ada Two",
	})
	require.NoError(t, err)
	assert.Equal(t, "adalovelace", updated.Username, "the update dropped the username")
	assert.Equal(t, "Ada Two", updated.Name)

	_, err = mem.GetUserByUsername(ctx, "acme", "adalovelace")
	require.NoError(t, err, "the renamed account must resolve by its new username")
	_, err = mem.GetUserByUsername(ctx, "acme", "ada")
	assert.Error(t, err, "the old username must stop resolving")
}

// TestGRPC_UpdateUserRefusesTheDeletingLifecycle proves this transport cannot
// assert the deletion workflow's terminal state either.
func TestGRPC_UpdateUserRefusesTheDeletingLifecycle(t *testing.T) {
	srv, mem := newRealIAMGRPCStack(t)
	ctx := authenticatedCallerContext("acme")

	created, err := srv.CreateUser(ctx, &iampb.CreateUserRequest{
		TenantId:  "acme",
		Email:     "ivan@acme.test",
		Username:  "ivan",
		Name:      "Ivan",
		Lifecycle: string(iam.LifecycleActive),
		Roles:     []string{"member"},
	})
	require.NoError(t, err)

	// The caller holds the lifecycle grant (users:disable), so the refusal
	// below is the deleting-state guard, not authorization.
	srv.SetRoleAuthorizer(&grantSetAuthorizer{token: updateUserAuthzToken, subject: updateUserAuthzSubject, tenantID: "acme", granted: map[string]bool{"users:update": true, "users:disable": true}})
	authzCtx := updateUserAuthzContext("acme")

	_, err = srv.UpdateUser(authzCtx, &iampb.UpdateUserRequest{
		TenantId:  "acme",
		UserId:    created.Id,
		Lifecycle: string(iam.LifecycleDeleting),
	})
	require.Error(t, err, "an ordinary update was allowed to claim the deleting state")
	assert.NotEqual(t, codes.PermissionDenied, status.Code(err), "the refusal must come from the deleting-state guard")

	createdID, err := strconv.ParseUint(created.Id, 10, 64)
	require.NoError(t, err)
	after, err := mem.GetUser(ctx, "acme", createdID)
	require.NoError(t, err)
	assert.Equal(t, iam.LifecycleActive, after.Lifecycle,
		"the refused update changed the account state anyway")

	// And a legitimate transition still works, so the guard is specific.
	_, err = srv.UpdateUser(authzCtx, &iampb.UpdateUserRequest{
		TenantId:  "acme",
		UserId:    created.Id,
		Lifecycle: string(iam.LifecycleSuspended),
	})
	require.NoError(t, err)
	after, err = mem.GetUser(ctx, "acme", createdID)
	require.NoError(t, err)
	assert.Equal(t, iam.LifecycleSuspended, after.Lifecycle)
}

// TestGRPC_UpdateUserKeepsRolesWhenAReplacementIsMissing pins that a
// replacement role that does not exist fails the update and leaves the
// user's roles as they were.
func TestGRPC_UpdateUserKeepsRolesWhenAReplacementIsMissing(t *testing.T) {
	srv, mem := newRealIAMGRPCStack(t)
	// The role writes need roles:assign from the handler's role check too,
	// which reads a bearer token for the authenticated caller.
	srv.SetRoleAuthorizer(allowAllRoleAuthorizer{})
	ctx := metadata.NewIncomingContext(authenticatedCallerContext("acme"),
		metadata.New(map[string]string{"authorization": "Bearer t"}))

	require.NoError(t, mem.CreateRole(ctx, &iam.Role{ID: "viewer", TenantID: "acme", Name: "viewer"}))
	require.NoError(t, mem.CreateRole(ctx, &iam.Role{ID: "editor", TenantID: "acme", Name: "editor"}))

	created, err := srv.CreateUser(ctx, &iampb.CreateUserRequest{
		TenantId:  "acme",
		Email:     "rhea@acme.test",
		Username:  "rhea",
		Name:      "Rhea",
		Lifecycle: string(iam.LifecycleActive),
		Roles:     []string{"viewer"},
	})
	require.NoError(t, err)
	createdID, err := strconv.ParseUint(created.Id, 10, 64)
	require.NoError(t, err)

	_, err = srv.UpdateUser(ctx, &iampb.UpdateUserRequest{
		TenantId: "acme",
		UserId:   created.Id,
		Roles:    []string{"no-such-role"},
	})
	require.Error(t, err, "an update naming a missing role succeeded")
	after, err := mem.GetUser(ctx, "acme", createdID)
	require.NoError(t, err)
	assert.Equal(t, []string{"viewer"}, after.Roles, "the failed update changed the roles anyway")

	_, err = srv.UpdateUser(ctx, &iampb.UpdateUserRequest{
		TenantId: "acme",
		UserId:   created.Id,
		Roles:    []string{"editor"},
	})
	require.NoError(t, err)
	after, err = mem.GetUser(ctx, "acme", createdID)
	require.NoError(t, err)
	assert.Equal(t, []string{"editor"}, after.Roles)
}
