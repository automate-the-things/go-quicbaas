//go:build !integration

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

package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

func TestQRDBGRPCRBACAuthorizer_NoNodeFailsClosed(t *testing.T) {
	err := (&qrdbGRPCRBACAuthorizer{server: &Server{}}).Authorize(
		context.Background(), &qrdbsdk.Identity{Subject: "alice", TenantID: "t1"}, "kv", "put")

	var unavailable *QRDBNodeClientUnavailableError
	require.ErrorAs(t, err, &unavailable)
}

func TestQRDBGRPCRBACAuthorizer_DelegatesToQRDB(t *testing.T) {
	const tenant = "acme"
	s, node := newABACTestServer(t, true)
	grant, err := policyToABAC(abacTestPolicy("grant-alice", tenant, "alice", "kv/**", iam.EffectAllow))
	require.NoError(t, err)
	require.NoError(t, node.ABACPolicyReloader().Reload([]*qrdbsdk.ABACPolicy{grant}))
	rbac := &qrdbGRPCRBACAuthorizer{server: s}
	ctx := qrdbsdk.ContextWithTenant(context.Background(), tenant)

	require.NoError(t, rbac.Authorize(ctx, &qrdbsdk.Identity{Subject: "alice", TenantID: tenant}, "kv/orders", "read"),
		"a granted identity is allowed")

	err = rbac.Authorize(ctx, &qrdbsdk.Identity{Subject: "bob", TenantID: tenant}, "kv/orders", "read")
	require.Error(t, err, "an ungranted identity is denied")
	var rbacDenied *qrdbsdk.PermissionDeniedError
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	assert.True(t, errors.As(err, &rbacDenied) || errors.As(err, &abacDenied),
		"the denial is go-qrdb's typed denial, which the gate maps to PermissionDenied: %v", err)
}

// identityStoreService is a quicBaaSService that exposes an IAM identity store
// and nothing else.
type identityStoreService struct {
	service.QuicBaaS
	store *iam.IdentityStore
	err   error
}

func (s *identityStoreService) GetIdentityStore(context.Context) (*iam.IdentityStore, error) {
	return s.store, s.err
}

// noIdentityStoreService is a quicBaaSService with no identity store accessor.
type noIdentityStoreService struct{ service.QuicBaaS }

// attributeDenyFixture is an ABAC test server whose tenant "acme" holds alice
// (department finance) and bob (department eng), each granted kv, and a deny
// policy that selects the finance department by user attribute.
type attributeDenyFixture struct {
	s              *Server
	store          *iam.IdentityStore
	aliceID, bobID uint64
}

func newAttributeDenyFixture(t *testing.T) attributeDenyFixture {
	t.Helper()
	const tenant = "acme"
	s, node := newABACTestServer(t, true)

	mem := iam.NewMemoryStorage()
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	s.quicBaaSService = &identityStoreService{store: store}
	create := func(name, department string) uint64 {
		u, err := store.CreateUser(context.Background(), tenant, iam.CreateUserOptions{
			Username:   name,
			Name:       name,
			Email:      name + "@example.test",
			Attributes: map[string]string{"department": department},
			Lifecycle:  iam.LifecycleActive,
		})
		require.NoError(t, err)
		require.NotZero(t, u.ID)
		return u.ID
	}
	f := attributeDenyFixture{s: s, store: store, aliceID: create("alice", "finance"), bobID: create("bob", "eng")}

	deny := &iam.Policy{
		APIVersion: "abac.qrdb.io/v1",
		Kind:       "Policy",
		Metadata:   iam.PolicyMetadata{Name: "deny-finance", Tenant: tenant},
		Spec: iam.PolicySpec{
			Subjects: iam.SubjectSelector{Match: map[string]interface{}{"user_attrs.department": "finance"}},
			Rules: []iam.Rule{{
				Name:      "deny-finance-kv",
				Effect:    iam.EffectDeny,
				Actions:   []string{"*"},
				Resources: []string{"kv", "kv/**"},
			}},
		},
	}
	var policies []*qrdbsdk.ABACPolicy
	for _, p := range []*iam.Policy{
		abacTestPolicy("grant-alice", tenant, "alice", "kv/**", iam.EffectAllow),
		abacTestPolicy("grant-bob", tenant, "bob", "kv/**", iam.EffectAllow),
		// The gate asks kv:put on the resource "kv"; a user's token scp grants
		// nothing on its own, so bob's current grant covers it.
		abacTestPolicy("grant-bob-kv", tenant, "bob", "kv", iam.EffectAllow),
		deny,
	} {
		ap, err := policyToABAC(p)
		require.NoError(t, err)
		policies = append(policies, ap)
	}
	require.NoError(t, node.ABACPolicyReloader().Reload(policies))
	return f
}

func isQRDBDenial(err error) bool {
	var rbacDenied *qrdbsdk.PermissionDeniedError
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	return errors.As(err, &rbacDenied) || errors.As(err, &abacDenied)
}

// TestQRDBGRPCRBACAuthorizer_AttributeSelectedDenyApplies: go-qrdb's ABAC
// decorator sees the caller's stored user attributes, so a deny selected by
// user_attrs applies on the gRPC gate as it does on REST.
func TestQRDBGRPCRBACAuthorizer_AttributeSelectedDenyApplies(t *testing.T) {
	f := newAttributeDenyFixture(t)
	rbac := &qrdbGRPCRBACAuthorizer{server: f.s}
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")

	alice := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "alice", TenantID: "acme"}, f.aliceID)
	err := rbac.Authorize(ctx, alice, "kv/orders", "read")
	require.Error(t, err, "the finance department deny applies to alice")
	assert.True(t, isQRDBDenial(err), "the refusal is go-qrdb's typed denial: %v", err)
	assert.Nil(t, alice.Attributes, "the caller's identity is not mutated")

	bob := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "bob", TenantID: "acme"}, f.bobID)
	require.NoError(t, rbac.Authorize(ctx, bob, "kv/orders", "read"), "bob is not in finance")
	assert.Nil(t, bob.Attributes, "the caller's identity is not mutated")
}

// TestQRDBGRPCRBACAuthorizer_UserLookupFailsClosed: a user token whose record
// cannot be read is refused with an error that is not a denial, which the gate
// maps to Unavailable.
func TestQRDBGRPCRBACAuthorizer_UserLookupFailsClosed(t *testing.T) {
	f := newAttributeDenyFixture(t)
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")
	rbac := &qrdbGRPCRBACAuthorizer{server: f.s}

	t.Run("unknown user", func(t *testing.T) {
		identity := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "alice", TenantID: "acme"}, f.aliceID+f.bobID+1)
		err := rbac.Authorize(ctx, identity, "kv/orders", "read")
		require.Error(t, err)
		assert.False(t, isQRDBDenial(err), "a failed lookup is not a denial: %v", err)
	})

	t.Run("store error", func(t *testing.T) {
		f.s.quicBaaSService = &identityStoreService{err: errors.New("identity store sealed")}
		identity := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "bob", TenantID: "acme"}, f.bobID)
		err := rbac.Authorize(ctx, identity, "kv/orders", "read")
		require.Error(t, err)
		assert.False(t, isQRDBDenial(err), "a failed lookup is not a denial: %v", err)
	})

	t.Run("nil store", func(t *testing.T) {
		f.s.quicBaaSService = &identityStoreService{}
		identity := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "bob", TenantID: "acme"}, f.bobID)
		err := rbac.Authorize(ctx, identity, "kv/orders", "read")
		require.Error(t, err)
		assert.False(t, isQRDBDenial(err), "a failed lookup is not a denial: %v", err)
	})

	t.Run("no identity store accessor", func(t *testing.T) {
		f.s.quicBaaSService = &noIdentityStoreService{}
		identity := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "bob", TenantID: "acme"}, f.bobID)
		err := rbac.Authorize(ctx, identity, "kv/orders", "read")
		require.Error(t, err)
		assert.False(t, isQRDBDenial(err), "a failed lookup is not a denial: %v", err)
	})
}

// TestQRDBGRPCRBACAuthorizer_ServiceTokenSkipsUserLookup: an identity with no
// user (a service or app token, or an unmarked identity) is asked without
// reading any identity store.
func TestQRDBGRPCRBACAuthorizer_ServiceTokenSkipsUserLookup(t *testing.T) {
	f := newAttributeDenyFixture(t)
	f.s.quicBaaSService = &noIdentityStoreService{}
	rbac := &qrdbGRPCRBACAuthorizer{server: f.s}
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")

	require.NoError(t, rbac.Authorize(ctx,
		auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "bob", TenantID: "acme"}, 0), "kv/orders", "read"),
		"a token with no uid is asked as is")
	require.NoError(t, rbac.Authorize(ctx,
		&qrdbsdk.Identity{Subject: "bob", TenantID: "acme"}, "kv/orders", "read"),
		"an unmarked identity is asked as is")
}

// TestQRDBGRPCRBACAuthorizer_RevokedRoleNoLongerAuthorizes: a user token
// issued while the user held a role carries that role and its resolved scp.
// Once the role is revoked from the stored record, go-qrdb decides on the
// record's current roles, and the token's scp grants nothing on its own.
func TestQRDBGRPCRBACAuthorizer_RevokedRoleNoLongerAuthorizes(t *testing.T) {
	f := newAttributeDenyFixture(t)
	rbac := &qrdbGRPCRBACAuthorizer{server: f.s}
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")

	// carol's record holds no role: the writer role was revoked after her
	// token was issued.
	carol, err := f.store.CreateUser(context.Background(), "acme", iam.CreateUserOptions{
		Username: "carol", Name: "carol", Email: "carol@example.test",
		Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	issued := func() *qrdbsdk.Identity {
		return &qrdbsdk.Identity{Subject: "carol", TenantID: "acme",
			Roles: []string{"writer"}, ScopePermissions: []string{"kv:put"}}
	}

	// The same grants on a service identity (no uid) are scope grants, which
	// go-qrdb honours: this is what the stale user token would otherwise get.
	require.NoError(t, rbac.Authorize(ctx,
		&qrdbsdk.Identity{Subject: "carol", TenantID: "acme", ScopePermissions: []string{"kv:put"}}, "kv", "put"),
		"scope grants still authorize a service token")

	token := auth.MarkTokenSubject(issued(), carol.ID)
	err = rbac.Authorize(ctx, token, "kv", "put")
	require.Error(t, err, "the revoked role no longer authorizes the user token")
	assert.True(t, isQRDBDenial(err), "the refusal is go-qrdb's typed denial: %v", err)
	assert.Equal(t, []string{"writer"}, token.Roles, "the caller's identity is not mutated")
	assert.Equal(t, []string{"kv:put"}, token.ScopePermissions, "the caller's identity is not mutated")
}

// TestGRPCArgumentAuthorizer_UsesTheStoredUserIdentity: the gRPC IAM
// handlers' argument check is asked with the same stored user identity as
// the gate, so an attribute-selected policy decides both alike.
func TestGRPCArgumentAuthorizer_UsesTheStoredUserIdentity(t *testing.T) {
	assert.Nil(t, (&Server{}).grpcArgumentAuthorizer(), "no node: the handlers refuse")

	f := newAttributeDenyFixture(t)
	authz := f.s.grpcArgumentAuthorizer()
	require.NotNil(t, authz)
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")

	err := authz.Authorize(ctx,
		auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "alice", TenantID: "acme"}, f.aliceID), "kv/orders", "read")
	require.Error(t, err)
	assert.True(t, isQRDBDenial(err), "alice's stored department selects the deny: %v", err)
	require.NoError(t, authz.Authorize(ctx,
		auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "bob", TenantID: "acme"}, f.bobID), "kv/orders", "read"))
}

// uidTokenValidator approves "tok-<user>" for kv:put and returns that user's
// verified uid and kv:put scope.
type uidTokenValidator struct{ uids map[string]uint64 }

var _ grpcapi.GRPCValidatorAuthorizer = (*uidTokenValidator)(nil)

func (v *uidTokenValidator) Authorize(_ context.Context, token, requiredPerm, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	user, ok := strings.CutPrefix(token, "tok-")
	uid, known := v.uids[user]
	if !ok || !known || requiredPerm != "kv:put" {
		return nil, errors.New("uidTokenValidator: token refused")
	}
	return &platformtoken.AuthorizedContext{Subject: user, TenantID: "acme", UserID: uid, Scopes: []string{"kv:put"}}, nil
}

// TestGRPCGate_AttributeSelectedDenyWithRealAuthorizer: through the gRPC gate
// and go-qrdb's real authorizer, a deny selected by the caller's stored user
// attributes refuses the call, and a caller it does not select is allowed.
func TestGRPCGate_AttributeSelectedDenyWithRealAuthorizer(t *testing.T) {
	f := newAttributeDenyFixture(t)
	unary := grpcapi.UnaryAuthorizationInterceptor(
		&uidTokenValidator{uids: map[string]uint64{"alice": f.aliceID, "bob": f.bobID}},
		grpcapi.WithRBACAuthorizer(&qrdbGRPCRBACAuthorizer{server: f.s}))
	call := func(user string) (bool, error) {
		ctx := metadata.NewIncomingContext(context.Background(),
			metadata.New(map[string]string{"authorization": "Bearer tok-" + user}))
		reached := false
		_, err := unary(ctx, nil, &ggrpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"},
			func(context.Context, interface{}) (interface{}, error) {
				reached = true
				return "ok", nil
			})
		return reached, err
	}

	reached, err := call("alice")
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.False(t, reached, "the handler is not reached")

	reached, err = call("bob")
	require.NoError(t, err)
	assert.True(t, reached, "the handler is reached")
}

// TestGRPCAuthorizationInterceptors_InstallsQRDBAuthorizer runs the unary and
// stream gates the server builds under RequireAuthz, on a Server with no qrdb
// node, with a token the real validator accepts. The validator alone would let
// the call through, so the call is refused with Unavailable, and the handler is
// not reached, only when go-qrdb's authorizer is installed and fails closed.
func TestGRPCAuthorizationInterceptors_InstallsQRDBAuthorizer(t *testing.T) {
	const role = "writer-role"
	provider, users := newTestOIDCProviderWithResolver(t, &fixedPermissionResolver{
		client: newScopeResolvingRBAC(t, map[string][]qrdbsdk.Permission{role: {"kv:put", "watch:watch"}}),
	})
	seedSessionUser(t, users, "acme", "writer", []string{role})
	token, _, err := issueSessionTokenForTest(t, provider, "acme", "writer")
	require.NoError(t, err)
	scp := scpClaimOf(t, provider, token)
	require.Contains(t, scp, "kv:put")
	require.Contains(t, scp, "watch:watch")

	s := &Server{
		logger:          newGRPCAuthzTestLogger(t),
		config:          &config.Config{Security: config.SecurityConfig{RequireAuthz: true}},
		quicBaaSService: &grpcOIDCGetterService{provider: provider},
	}
	unary, stream, err := s.grpcAuthorizationInterceptors()
	require.NoError(t, err)
	require.NotNil(t, unary)
	require.NotNil(t, stream)

	ctx := metadata.NewIncomingContext(context.Background(),
		metadata.New(map[string]string{"authorization": "Bearer " + token}))
	putInfo := &ggrpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"}

	// The token is accepted: the validator's gate with an allowing go-qrdb
	// authorizer reaches the handler, so a refusal below comes from the
	// server's authorizer. (With none at all the gate fails closed.)
	validator, err := s.buildPlatformValidator(context.Background())
	require.NoError(t, err)
	reached := false
	_, err = grpcapi.UnaryAuthorizationInterceptor(validator, grpcapi.WithRBACAuthorizer(allowAllGRPCRBAC{}))(ctx, nil, putInfo,
		func(context.Context, interface{}) (interface{}, error) {
			reached = true
			return "ok", nil
		})
	require.NoError(t, err, "the minted token is accepted by the validator")
	require.True(t, reached, "the validator alone reaches the handler")

	t.Run("unary", func(t *testing.T) {
		reached := false
		_, err := unary(ctx, nil, putInfo,
			func(context.Context, interface{}) (interface{}, error) {
				reached = true
				return "ok", nil
			})
		require.Error(t, err)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		assert.False(t, reached, "the handler is not reached")
	})

	t.Run("stream", func(t *testing.T) {
		reached := false
		err := stream(nil, &ctxServerStream{ctx: ctx},
			&ggrpc.StreamServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Watch", IsServerStream: true},
			func(interface{}, ggrpc.ServerStream) error {
				reached = true
				return nil
			})
		require.Error(t, err)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		assert.False(t, reached, "the handler is not reached")
	})
}

// allowAllGRPCRBAC allows every decision, so a test can isolate the token
// validator: the gRPC gate refuses protected methods with no authorizer.
type allowAllGRPCRBAC struct{}

func (allowAllGRPCRBAC) Authorize(context.Context, *qrdbsdk.Identity, string, string) error {
	return nil
}

// ctxServerStream is a ggrpc.ServerStream that only carries a context.
type ctxServerStream struct {
	ggrpc.ServerStream
	ctx context.Context
}

func (s *ctxServerStream) Context() context.Context { return s.ctx }

// scopedTokenValidator stands in for the platform-token Validator: it
// approves a roleless client-credentials app token ("tok-app") for kv:put and
// returns the scopes it was given as the token's verified scp.
type scopedTokenValidator struct{ scopes []string }

var _ grpcapi.GRPCValidatorAuthorizer = (*scopedTokenValidator)(nil)

func (v *scopedTokenValidator) Authorize(_ context.Context, token, requiredPerm, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	if token != "tok-app" || requiredPerm != "kv:put" {
		return nil, errors.New("scopedTokenValidator: token refused")
	}
	return &platformtoken.AuthorizedContext{Subject: "app-1", TenantID: "acme", Scopes: v.scopes}, nil
}

// TestGRPCGate_RolelessScopedAppTokenWithRealAuthorizer: a roleless app token
// carries its permissions only in scp. The gRPC gate must hand those verified
// scopes to go-qrdb's real authorizer, which decides on them.
func TestGRPCGate_RolelessScopedAppTokenWithRealAuthorizer(t *testing.T) {
	s, _ := newABACTestServer(t, false)
	require.NotNil(t, s.capturedNodeAuthorizer())

	call := func(scopes []string) (bool, error) {
		unary := grpcapi.UnaryAuthorizationInterceptor(&scopedTokenValidator{scopes: scopes},
			grpcapi.WithRBACAuthorizer(&qrdbGRPCRBACAuthorizer{server: s}))
		ctx := metadata.NewIncomingContext(context.Background(),
			metadata.New(map[string]string{"authorization": "Bearer tok-app"}))
		reached := false
		_, err := unary(ctx, nil, &ggrpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"},
			func(context.Context, interface{}) (interface{}, error) {
				reached = true
				return "ok", nil
			})
		return reached, err
	}

	t.Run("scoped app token is allowed", func(t *testing.T) {
		reached, err := call([]string{"kv:put"})
		require.NoError(t, err)
		assert.True(t, reached, "the handler is reached")
	})

	t.Run("scope the token lacks is refused by go-qrdb", func(t *testing.T) {
		reached, err := call([]string{"kv:get"})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, reached, "the handler is not reached")
	})
}
