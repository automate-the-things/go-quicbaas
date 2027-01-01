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
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
	"github.com/jeremyhahn/go-quicbaas/test/integration/dataplane"
)

// fakeValidatorAuthorizer is a test double for the central platform-token
// Validator seam (GRPCValidatorAuthorizer). It models the offline scp + liveness
// decision the real Validator performs:
//
//   - a token other than the configured one is rejected as invalid (the real
//     Validator fails signature / iss / aud / exp verification);
//   - a granted requiredPerm returns the configured AuthorizedContext;
//   - an ungranted requiredPerm returns *ScopeDeniedError (offline scp deny);
//   - an explicitly seeded denyErr overrides the decision so tests can exercise
//     the inactive / config / generic error -> status mappings.
//
// It records the last call so tests can assert the requiredPerm join and that
// the DPoP args are passed empty over gRPC.
type fakeValidatorAuthorizer struct {
	token       string
	grantedPerm string
	authzCtx    *platformtoken.AuthorizedContext
	denyErr     error

	lastPerm     string
	lastDPoPArgs [3]string
}

func (f *fakeValidatorAuthorizer) Authorize(_ context.Context, token, requiredPerm, dpopProof, htm, htu string) (*platformtoken.AuthorizedContext, error) {
	f.lastPerm = requiredPerm
	f.lastDPoPArgs = [3]string{dpopProof, htm, htu}
	if f.denyErr != nil {
		return nil, f.denyErr
	}
	if token != f.token {
		return nil, &platformtoken.InvalidTokenError{Detail: "signature did not verify"}
	}
	if requiredPerm != f.grantedPerm {
		return nil, &platformtoken.ScopeDeniedError{Required: requiredPerm}
	}
	return f.authzCtx, nil
}

func ctxWithBearer(token string) context.Context {
	md := metadata.New(map[string]string{"authorization": "Bearer " + token})
	return metadata.NewIncomingContext(context.Background(), md)
}

func TestGRPCResourceAndAction_Mapped(t *testing.T) {
	cases := []struct {
		method   string
		resource string
		action   string
	}{
		{"/quicbaas.v1.QuicBaaS/Put", "kv", "put"},
		{"/quicbaas.v1.QuicBaaS/Get", "kv", "get"},
		{"/quicbaas.v1.QuicBaaS/CreateRole", "roles", "create"},
		{"/quicbaas.kms.v1.Crypto/Sign", "keys", "sign"},
		{"/quicbaas.barrier.v1.Barrier/BarrierStatus", "tenant_barrier", "status"},
		{"/quicbaas.vector.v1.VectorDB/SearchSimilar", "vector", "search_similar"},
		// Stage 0.5 broker data-plane surfaces.
		{"/quicbaas.objectstorage.v1.ObjectStorageService/PutObject", "objstore", "put"},
		{"/quicbaas.objectstorage.v1.ObjectStorageService/ListObjects", "objstore", "list"},
		{"/quicbaas.objectstorage.v1.ObjectStorageAdmin/RunGarbageCollection", "objstore", "admin"},
		{"/quicbaas.v1.ObjectTransferService/FetchObject", "objstore", "get"},
		{"/quicbaas.orchestrator.v1.OrchestratorService/SpawnSession", "orchestrator", "spawn"},
		{"/quicbaas.orchestrator.v1.OrchestratorService/ClaimTask", "orchestrator", "task_claim"},
		{"/quicbaas.messaging.v1.MessagingService/Publish", "messaging", "publish"},
		{"/quicbaas.messaging.v1.MessagingService/CreateChannel", "messaging", "channel_create"},
		{"/quicbaas.scheduler.v1.SchedulerService/CreateJob", "scheduler", "create"},
		{"/quicbaas.scheduler.v1.SchedulerService/TriggerJob", "scheduler", "trigger"},
		{"/quicbaas.parameterstore.v1.ParameterStore/GetParameter", "parameters", "read"},
		{"/quicbaas.parameterstore.v1.ParameterStore/SearchByTags", "parameters", "search"},
		{"/quicbaas.dynamicsecrets.v1.DynamicSecretsService/GenerateCredential", "dynamic_secrets", "generate"},
		{"/quicbaas.dynamicsecrets.v1.DynamicSecretsService/CreateRole", "dynamic_secrets", "role_create"},
		{"/quicbaas.project.v1.ProjectService/CreateProject", "project", "create"},
		{"/quicbaas.project.v1.ProjectService/GetProjectByName", "project", "read"},
		{"/quicbaas.ollama.v1.OllamaService/Embed", "ollama", "embed"},
		{"/quicbaas.ollama.v1.OllamaService/GetModelInfo", "ollama", "model_info"},
		// RAG takes rag:query, as on REST and MCP (#1611).
		{"/quicbaas.rag.v1.RAGService/Query", "rag", "query"},
		{"/quicbaas.rag.v1.RAGService/BuildContext", "rag", "query"},
		// Embedding mirrors REST /api/v1/embedding and the MCP embedding tools.
		{"/quicbaas.embedding.v1.EmbeddingService/EmbeddingGenerate", "embedding", "embed"},
		{"/quicbaas.embedding.v1.EmbeddingService/EmbeddingBatchGenerate", "embedding", "embed"},
		{"/quicbaas.embedding.v1.EmbeddingService/EmbeddingClearCache", "shared_state", "manage"},
		{"/quicbaas.embedding.v1.EmbeddingService/EmbeddingListProviders", "embedding", "list_models"},
		{"/quicbaas.embedding.v1.EmbeddingService/EmbeddingGetProviderInfo", "embedding", "list_models"},
		{"/quicbaas.embedding.v1.EmbeddingService/EmbeddingSetDefaultProvider", "shared_state", "manage"},
		{"/quicbaas.embedding.v1.EmbeddingService/EmbeddingGetCacheStats", "embedding", "list_models"},
		// The process-wide cache: reads are admin:status, changes the
		// cross-tenant shared_state:manage (#3156).
		{"/quicbaas.v1.QuicBaaS/GetCacheStats", "admin", "status"},
		{"/quicbaas.v1.QuicBaaS/GetCacheConfig", "admin", "status"},
		{"/quicbaas.v1.QuicBaaS/ClearCache", "shared_state", "manage"},
		{"/quicbaas.v1.QuicBaaS/UpdateCacheConfig", "shared_state", "manage"},
		// Per-tenant barrier (quicbaas.tenant.v1.TenantBarrier).
		{"/quicbaas.tenant.v1.TenantBarrier/Init", "tenant_barrier", "init"},
		{"/quicbaas.tenant.v1.TenantBarrier/Unseal", "tenant_barrier", "unseal"},
		{"/quicbaas.tenant.v1.TenantBarrier/UnsealShare", "tenant_barrier", "unseal"},
		{"/quicbaas.tenant.v1.TenantBarrier/Seal", "tenant_barrier", "seal"},
		{"/quicbaas.tenant.v1.TenantBarrier/Status", "tenant_barrier", "status"},
	}
	for _, c := range cases {
		res, act, ok := grpcResourceAndAction(c.method)
		require.True(t, ok, c.method)
		assert.Equal(t, c.resource, res, c.method)
		assert.Equal(t, c.action, act, c.method)
	}
}

func TestGRPCResourceAndAction_Unmapped(t *testing.T) {
	// Surfaces with no qrdb permission family must be unmapped (default-deny).
	// Agent runtime remains unregistered after Stage 0.5.
	for _, m := range []string{
		"/quicbaas.fleet.v1.FleetRuntime/DoThing",
		"/quicbaas.unknown.v1.Mystery/DoThing",
	} {
		_, _, ok := grpcResourceAndAction(m)
		assert.False(t, ok, m)
	}
}

func TestIsPublicGRPCMethod(t *testing.T) {
	assert.True(t, isPublicGRPCMethod("/quicbaas.v1.QuicBaaS/Health"))
	assert.True(t, isPublicGRPCMethod("/quicbaas.login.v1.Login/BeginLogin"))
	assert.True(t, isPublicGRPCMethod("/quicbaas.login.v1.Login/FinishLogin"))
	assert.False(t, isPublicGRPCMethod("/quicbaas.v1.QuicBaaS/Put"))
}

func TestBearerFromContext(t *testing.T) {
	assert.Equal(t, "abc", bearerFromContext(ctxWithBearer("abc")))
	// Raw token without the Bearer prefix is accepted.
	md := metadata.New(map[string]string{"authorization": "rawtoken"})
	assert.Equal(t, "rawtoken", bearerFromContext(metadata.NewIncomingContext(context.Background(), md)))
	// No metadata -> empty.
	assert.Equal(t, "", bearerFromContext(context.Background()))
	// An empty bearer value ("Bearer " with nothing after the scheme) must
	// normalize to the empty token so the interceptor rejects it pre-PDP.
	assert.Equal(t, "", bearerFromContext(ctxWithBearer("")))
	assert.Equal(t, "", bearerFromContext(ctxWithBearer("   ")))
}

// TestUnaryAuthorizationInterceptor_Allow asserts the validator-backed gate
// admits a token whose scp grants the required permission and reconstructs the
// principal (id + username + tenant) from the verified AuthorizedContext.
func TestUnaryAuthorizationInterceptor_Allow(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{
		token:       "good",
		grantedPerm: "kv:put",
		authzCtx: &platformtoken.AuthorizedContext{
			Subject:  "u1",
			Username: "admin",
			TenantID: "system",
			Roles:    []string{"admin"},
			Scopes:   []string{"kv:put"},
		},
	}
	interceptor := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))

	var sawSubject bool
	handler := func(ctx context.Context, _ interface{}) (interface{}, error) {
		if subj, ok := auth.SubjectFromContext(ctx); ok &&
			subj.ID == "u1" && subj.Username == "admin" && subj.TenantID == "system" && subj.Authenticated {
			sawSubject = true
		}
		return "ok", nil
	}

	resp, err := interceptor(ctxWithBearer("good"), nil,
		&grpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"}, handler)
	require.NoError(t, err)
	assert.Equal(t, "ok", resp)
	assert.True(t, sawSubject, "authenticated subject must be injected into context")
	// The required permission is the qrdb-canonical colon join.
	assert.Equal(t, "kv:put", authorizer.lastPerm)
	// gRPC carries no DPoP: the validator is always called with empty proof args.
	assert.Equal(t, [3]string{"", "", ""}, authorizer.lastDPoPArgs)
}

// A token's sub is a login name, never an account ID: the bound subject
// classifies it by what it is and carries the verified uid as UserID.
func TestContextWithAuthorizedSubject_AccountIsVerifiedUserID(t *testing.T) {
	cases := map[string]struct {
		ac       platformtoken.AuthorizedContext
		wantKind interfaces.SubjectIDKind
	}{
		"numeric username": {
			ac:       platformtoken.AuthorizedContext{Subject: "12345", UserID: 67890, TenantID: "tenant-a"},
			wantKind: interfaces.SubjectIDUsername,
		},
		"email": {
			ac:       platformtoken.AuthorizedContext{Subject: "alice@example.com", UserID: 67890, TenantID: "tenant-a"},
			wantKind: interfaces.SubjectIDEmail,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			subject, ok := auth.SubjectFromContext(contextWithAuthorizedSubject(context.Background(), &tc.ac))
			require.True(t, ok)
			assert.Equal(t, tc.ac.Subject, subject.ID)
			assert.Equal(t, tc.wantKind, subject.IDKind)
			assert.Equal(t, uint64(67890), subject.UserID)
		})
	}
}

// TestUnaryAuthorizationInterceptor_DenyUnpermitted asserts an offline scp deny
// (*ScopeDeniedError) maps to PermissionDenied and the handler never runs.
func TestUnaryAuthorizationInterceptor_DenyUnpermitted(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{
		token:       "good",
		grantedPerm: "kv:get", // not put
		authzCtx:    &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "system"},
	}
	interceptor := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))

	called := false
	handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }

	_, err := interceptor(ctxWithBearer("good"), nil,
		&grpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"}, handler)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.False(t, called, "handler must not run when authorization denies")
}

func TestUnaryAuthorizationInterceptor_PublicBypass(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{denyErr: &platformtoken.InvalidTokenError{Detail: "should never be called"}}
	interceptor := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))

	// No token at all; a public method must still be served without the validator.
	resp, err := interceptor(context.Background(), nil,
		&grpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Health"},
		func(context.Context, interface{}) (interface{}, error) { return "healthy", nil })
	require.NoError(t, err)
	assert.Equal(t, "healthy", resp)
	assert.Equal(t, "", authorizer.lastPerm, "validator must not be consulted for a public method")
}

func TestUnaryAuthorizationInterceptor_MissingToken(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{token: "good", grantedPerm: "kv:put"}
	interceptor := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))

	_, err := interceptor(context.Background(), nil,
		&grpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"},
		func(context.Context, interface{}) (interface{}, error) { return nil, nil })
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
	assert.Equal(t, "", authorizer.lastPerm, "validator must not be consulted without a token")
}

// TestUnaryAuthorizationInterceptor_EmptyBearerToken asserts that an
// "authorization: Bearer " header carrying an EMPTY token is rejected
// Unauthenticated before the validator is ever consulted — identical to a
// missing header. An empty credential must never reach the decision point as
// an anonymous principal (fail-closed, no anonymous data-plane path).
func TestUnaryAuthorizationInterceptor_EmptyBearerToken(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{token: "good", grantedPerm: "kv:put"}
	interceptor := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))

	called := false
	_, err := interceptor(ctxWithBearer(""), nil,
		&grpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"},
		func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil })
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
	assert.False(t, called, "handler must not run for an empty bearer token")
	assert.Equal(t, "", authorizer.lastPerm, "validator must not be consulted for an empty bearer token")
}

// TestUnaryAuthorizationInterceptor_InvalidToken asserts a token-validation
// failure (generic platform-token error) maps to Unauthenticated.
func TestUnaryAuthorizationInterceptor_InvalidToken(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{token: "good", grantedPerm: "kv:put"}
	interceptor := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))

	_, err := interceptor(ctxWithBearer("bad"), nil,
		&grpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"},
		func(context.Context, interface{}) (interface{}, error) { return nil, nil })
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
}

// TestUnaryAuthorizationInterceptor_InactiveToken asserts a revoked / disabled
// token (*TokenInactiveError from the liveness check) maps to Unauthenticated.
func TestUnaryAuthorizationInterceptor_InactiveToken(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{
		token:       "good",
		grantedPerm: "kv:put",
		denyErr:     &platformtoken.TokenInactiveError{Subject: "u1", JTI: "j1"},
	}
	interceptor := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))

	_, err := interceptor(ctxWithBearer("good"), nil,
		&grpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"},
		func(context.Context, interface{}) (interface{}, error) { return nil, nil })
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
}

// TestUnaryAuthorizationInterceptor_Misconfigured asserts a server-side
// misconfiguration (*ConfigError) fails closed with Internal — the request is
// denied, not admitted.
func TestUnaryAuthorizationInterceptor_Misconfigured(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{
		token:       "good",
		grantedPerm: "kv:put",
		denyErr:     &platformtoken.ConfigError{Detail: "liveness checker required but absent"},
	}
	interceptor := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))

	called := false
	_, err := interceptor(ctxWithBearer("good"), nil,
		&grpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"},
		func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil })
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))
	assert.False(t, called, "handler must not run on a misconfiguration deny")
}

func TestUnaryAuthorizationInterceptor_UnmappedDenied(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{denyErr: &platformtoken.InvalidTokenError{Detail: "should never be called"}}
	interceptor := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))

	_, err := interceptor(ctxWithBearer("good"), nil,
		&grpc.UnaryServerInfo{FullMethod: "/quicbaas.orchestrator.v1.OrchestratorService/Spawn"},
		func(context.Context, interface{}) (interface{}, error) { return nil, nil })
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Equal(t, "", authorizer.lastPerm, "validator must not be consulted for an unmapped method")
}

// TestAuthorizeGRPCRequest_FederatedLoginIsPublic pins the gRPC twins of the
// public REST routes /api/v1/auth/providers/{tenant_id}/{provider_name}/login
// and /callback: an anonymous caller must be able to begin and finish a
// federated login, and the validator is never consulted.
func TestAuthorizeGRPCRequest_FederatedLoginIsPublic(t *testing.T) {
	methods := []string{
		"/quicbaas.iam.v1.FederationService/BeginFederatedLogin",
		"/quicbaas.iam.v1.FederationService/HandleFederatedCallback",
	}
	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			authorizer := &fakeValidatorAuthorizer{denyErr: &platformtoken.InvalidTokenError{Detail: "should never be called"}}
			_, err := authorizeGRPCRequest(context.Background(), method, authorizer, authzInterceptorConfig{rbac: allowRBAC{}})
			require.NoError(t, err)
			assert.Equal(t, "", authorizer.lastPerm, "validator must not be consulted for a public method")
		})
	}
}

func TestStreamAuthorizationInterceptor_AllowAndDeny(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{
		token:       "good",
		grantedPerm: "watch:watch",
		authzCtx:    &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "system", Roles: []string{"admin"}},
	}
	interceptor := StreamAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))

	// Allow: Watch maps to watch:watch.
	served := false
	err := interceptor(nil, &dummyStream{ctx: ctxWithBearer("good")},
		&grpc.StreamServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Watch"},
		func(interface{}, grpc.ServerStream) error { served = true; return nil })
	require.NoError(t, err)
	assert.True(t, served)

	// Deny: a method whose permission is not granted by the token's scp set.
	served = false
	err = interceptor(nil, &dummyStream{ctx: ctxWithBearer("good")},
		&grpc.StreamServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/StreamBatchPut"},
		func(interface{}, grpc.ServerStream) error { served = true; return nil })
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.False(t, served)
}

// scopeSetAuthorizer grants a token exactly the permissions in its scp set,
// as the offline platform validator's exact-match scope check does.
type scopeSetAuthorizer struct {
	token string
	scp   map[string]bool
	// tenant is the tenant of the authorized identity; "" keeps "t1".
	tenant string
}

func (a *scopeSetAuthorizer) Authorize(_ context.Context, token, requiredPerm, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	if token != a.token {
		return nil, &platformtoken.InvalidTokenError{Detail: "signature did not verify"}
	}
	if !a.scp[requiredPerm] {
		return nil, &platformtoken.ScopeDeniedError{Required: requiredPerm}
	}
	tenant := a.tenant
	if tenant == "" {
		tenant = "t1"
	}
	return &platformtoken.AuthorizedContext{Subject: "u1", TenantID: tenant}, nil
}

// TestAuthorizationInterceptor_IntegrationDataPlaneRole pins the integration
// suites' data-plane role (test/integration/dataplane) to this server's
// authorization mapping. Without a bearer every data-plane RPC the suites call
// is refused as unauthenticated before a handler runs, which is how they
// failed in 0-30 ms (#1317); with a bearer whose scp is exactly the role's
// permissions every one of them is admitted. A remapped data-plane RPC fails
// here, in the unit tier, rather than as an opaque integration refusal.
func TestAuthorizationInterceptor_IntegrationDataPlaneRole(t *testing.T) {
	scp := make(map[string]bool, len(dataplane.Permissions))
	for _, perm := range dataplane.Permissions {
		scp[perm] = true
	}
	authorizer := &scopeSetAuthorizer{token: "data-plane", scp: scp}
	unary := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))
	stream := StreamAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))

	unaryMethods := []string{
		"/quicbaas.v1.QuicBaaS/Get",
		"/quicbaas.v1.QuicBaaS/Put",
		"/quicbaas.v1.QuicBaaS/Delete",
		"/quicbaas.v1.QuicBaaS/BatchGet",
		"/quicbaas.v1.QuicBaaS/BatchPut",
		"/quicbaas.v1.QuicBaaS/BatchDelete",
	}
	streamMethods := []string{
		"/quicbaas.v1.QuicBaaS/List",
		"/quicbaas.v1.QuicBaaS/Query",
		"/quicbaas.v1.QuicBaaS/StreamBatchPut",
	}

	for _, method := range unaryMethods {
		t.Run(method, func(t *testing.T) {
			info := &grpc.UnaryServerInfo{FullMethod: method}
			handler := func(context.Context, interface{}) (interface{}, error) { return "served", nil }

			_, err := unary(context.Background(), nil, info, handler)
			assert.Equal(t, codes.Unauthenticated, status.Code(err), "a bearer-less call must be refused")

			resp, err := unary(ctxWithBearer("data-plane"), nil, info, handler)
			require.NoError(t, err, "the data-plane role must authorize %s", method)
			assert.Equal(t, "served", resp)
		})
	}

	for _, method := range streamMethods {
		t.Run(method, func(t *testing.T) {
			info := &grpc.StreamServerInfo{FullMethod: method}
			served := false
			handler := func(interface{}, grpc.ServerStream) error { served = true; return nil }

			err := stream(nil, &dummyStream{ctx: context.Background()}, info, handler)
			assert.Equal(t, codes.Unauthenticated, status.Code(err), "a bearer-less stream must be refused")
			assert.False(t, served)

			err = stream(nil, &dummyStream{ctx: ctxWithBearer("data-plane")}, info, handler)
			require.NoError(t, err, "the data-plane role must authorize %s", method)
			assert.True(t, served)
		})
	}

	// The role is the whole grant: it must not reach the control plane.
	_, err := unary(ctxWithBearer("data-plane"), nil,
		&grpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/CreateRole"},
		func(context.Context, interface{}) (interface{}, error) { return nil, nil })
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

// TestAuthorizationInterceptor_BatchExecuteNeedsBatchExecute pins the
// BatchExecute RPC to batch:execute (#1925): a bearer holding only that
// permission is admitted, and one holding every KV verb but not it is refused.
func TestAuthorizationInterceptor_BatchExecuteNeedsBatchExecute(t *testing.T) {
	info := &grpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/BatchExecute"}
	handler := func(context.Context, interface{}) (interface{}, error) { return "served", nil }

	only := UnaryAuthorizationInterceptor(&scopeSetAuthorizer{token: "batch", scp: map[string]bool{"batch:execute": true}}, WithRBACAuthorizer(allowRBAC{}))
	resp, err := only(ctxWithBearer("batch"), nil, info, handler)
	require.NoError(t, err, "batch:execute alone must authorize BatchExecute")
	assert.Equal(t, "served", resp)

	without := UnaryAuthorizationInterceptor(&scopeSetAuthorizer{token: "kv", scp: map[string]bool{
		"kv:read": true, "kv:write": true, "kv:delete": true,
	}}, WithRBACAuthorizer(allowRBAC{}))
	_, err = without(ctxWithBearer("kv"), nil, info, handler)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "a bearer without batch:execute must be refused")
}

// TestAuthorizationInterceptor_NonSystemTenantBatchExecuteAndQuery: a
// non-system tenant identity is admitted to BatchExecute with batch:execute
// and to Query with kv:range, the handler runs bound to that tenant, and each
// is refused without its permission.
func TestAuthorizationInterceptor_NonSystemTenantBatchExecuteAndQuery(t *testing.T) {
	cases := []struct {
		method, perm, other string
	}{
		{"/quicbaas.v1.QuicBaaS/BatchExecute", "batch:execute", "kv:range"},
		{"/quicbaas.v1.QuicBaaS/Query", "kv:range", "batch:execute"},
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			info := &grpc.UnaryServerInfo{FullMethod: tc.method}
			var seen string
			var bound bool
			handler := func(ctx context.Context, _ interface{}) (interface{}, error) {
				seen, bound = tenantctx.Lookup(ctx)
				return "served", nil
			}

			allowed := UnaryAuthorizationInterceptor(&scopeSetAuthorizer{
				token: "tok", scp: map[string]bool{tc.perm: true}, tenant: "tenant-a",
			}, WithRBACAuthorizer(allowRBAC{}))
			resp, err := allowed(ctxWithBearer("tok"), nil, info, handler)
			require.NoError(t, err, "%s must authorize %s for a tenant", tc.perm, tc.method)
			assert.Equal(t, "served", resp)
			assert.True(t, bound, "the handler must run bound to a tenant")
			assert.Equal(t, "tenant-a", seen)

			denied := UnaryAuthorizationInterceptor(&scopeSetAuthorizer{
				token: "tok", scp: map[string]bool{tc.other: true}, tenant: "tenant-a",
			}, WithRBACAuthorizer(allowRBAC{}))
			_, err = denied(ctxWithBearer("tok"), nil, info, handler)
			assert.Equal(t, codes.PermissionDenied, status.Code(err),
				"a tenant bearer without %s must be refused %s", tc.perm, tc.method)
		})
	}
}

// TestGRPCPermissions_EveryMethodMapped is a descriptor-exhaustive guard that
// enumerates every method in every registered broker service descriptor and
// asserts it is mapped in grpcMethodPermissions, declared public in
// publicGRPCMethods or named in callerOwnedMethods. Any future RPC added to a registered service without a
// corresponding authz mapping will fail this test, preventing silent
// default-deny regressions from going unnoticed.
func TestGRPCPermissions_EveryMethodMapped(t *testing.T) {
	for _, desc := range brokerServiceDescs {
		for _, method := range desc.Methods {
			fullMethod := "/" + desc.ServiceName + "/" + method.MethodName
			_, _, mapped := grpcResourceAndAction(fullMethod)
			if !mapped && !isPublicGRPCMethod(fullMethod) && !callerOwnedMethods[fullMethod] {
				t.Errorf("gRPC method %q is neither mapped in grpcMethodPermissions nor declared public; add a permission mapping or declare it public", fullMethod)
			}
		}
		for _, stream := range desc.Streams {
			fullMethod := "/" + desc.ServiceName + "/" + stream.StreamName
			_, _, mapped := grpcResourceAndAction(fullMethod)
			if !mapped && !isPublicGRPCMethod(fullMethod) && !callerOwnedMethods[fullMethod] {
				t.Errorf("gRPC stream method %q is neither mapped in grpcMethodPermissions nor declared public; add a permission mapping or declare it public", fullMethod)
			}
		}
	}
}

// TestGRPCPermissions_DEKManagementRetired pins that the path-addressed
// DEKManagement service is retired and not mounted: it is absent from the
// broker's service list and carries no permission rows, so default-deny
// covers any call that still names it.
func TestGRPCPermissions_DEKManagementRetired(t *testing.T) {
	for _, desc := range brokerServiceDescs {
		if desc.ServiceName == "quicbaas.kms.v1.DEKManagement" {
			t.Errorf("brokerServiceDescs still lists the retired service %q", desc.ServiceName)
		}
	}
	for method := range grpcMethodPermissions {
		if strings.HasPrefix(method, "/quicbaas.kms.v1.DEKManagement/") {
			t.Errorf("grpcMethodPermissions still maps the retired method %q", method)
		}
	}
	_, _, mapped := grpcResourceAndAction("/quicbaas.kms.v1.DEKManagement/CreateDEK")
	assert.False(t, mapped, "a retired DEKManagement method must resolve unmapped (default-deny)")
}

// TestValidatorGRPCStatus_Mapping pins the error -> code mapping fail-closed.
func TestValidatorGRPCStatus_Mapping(t *testing.T) {
	assert.Equal(t, codes.PermissionDenied,
		status.Code(validatorGRPCStatus(&platformtoken.ScopeDeniedError{Required: "kv:put"})))
	assert.Equal(t, codes.Unauthenticated,
		status.Code(validatorGRPCStatus(&platformtoken.TokenInactiveError{Subject: "u1"})))
	assert.Equal(t, codes.Internal,
		status.Code(validatorGRPCStatus(&platformtoken.ConfigError{Detail: "x"})))
	assert.Equal(t, codes.Unauthenticated,
		status.Code(validatorGRPCStatus(&platformtoken.InvalidTokenError{Detail: "bad sig"})))
	// A liveness check that could not reach the store is a retryable
	// Unavailable, not an authentication failure.
	leader := &qrdbsdk.QRDBError{Code: qrdbsdk.ErrLeaderNotAvailable}
	liveness := &platformtoken.LivenessCheckError{Cause: leader}
	assert.Equal(t, codes.Unavailable,
		status.Code(validatorGRPCStatus(liveness)))
	assert.Equal(t, codes.Unavailable,
		status.Code(validatorGRPCStatus(fmt.Errorf("x: %w", liveness))))

	for name, cause := range map[string]error{
		"leader not available": leader,
		"not leader":           &qrdbsdk.NotLeaderError{},
		"grpc unavailable":     status.Error(codes.Unavailable, "x"),
		"deadline exceeded":    context.DeadlineExceeded,
	} {
		assert.Equal(t, codes.Unavailable,
			status.Code(validatorGRPCStatus(&platformtoken.LivenessCheckError{Cause: cause})), name)
	}
	// Any other liveness failure, including a deleted tenant, is an
	// authentication refusal, not a store outage.
	for name, cause := range map[string]error{
		"plain error":      errors.New("boom"),
		"tenant not found": iam.ErrTenantNotFound,
		"grpc not found":   status.Error(codes.NotFound, "x"),
	} {
		assert.Equal(t, codes.Unauthenticated,
			status.Code(validatorGRPCStatus(&platformtoken.LivenessCheckError{Cause: cause})), name)
	}
}
