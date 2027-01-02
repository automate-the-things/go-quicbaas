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
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

var errOwnPermissionsRefused = errors.New("own permissions refused")

// recordedRBACCall is one call a recordingRBAC received.
type recordedRBACCall struct {
	method      string
	argument    *qrdbtransport.Identity
	caller      *qrdbsdk.Identity
	tenant      string
	tenantBound bool
}

// recordingRBAC records each call with the identity and tenant its context
// carries, and answers from its fields.
type recordingRBAC struct {
	calls  []recordedRBACCall
	perms  []qrdbtransport.PermissionInfo
	ownErr error
}

func (r *recordingRBAC) record(ctx context.Context, method string, argument *qrdbtransport.Identity) {
	tenant, bound := qrdbsdk.TenantFromContext(ctx)
	r.calls = append(r.calls, recordedRBACCall{
		method:      method,
		argument:    argument,
		caller:      qrdbsdk.IdentityFromContext(ctx),
		tenant:      tenant,
		tenantBound: bound,
	})
}

func (r *recordingRBAC) Authorize(ctx context.Context, identity *qrdbtransport.Identity, _, _ string) error {
	r.record(ctx, "Authorize", identity)
	return nil
}

func (r *recordingRBAC) ListPermissions(ctx context.Context, identity *qrdbtransport.Identity) ([]qrdbtransport.PermissionInfo, error) {
	r.record(ctx, "ListPermissions", identity)
	return r.perms, nil
}

func (r *recordingRBAC) ListOwnPermissions(ctx context.Context) ([]qrdbtransport.PermissionInfo, error) {
	r.record(ctx, "ListOwnPermissions", nil)
	if r.ownErr != nil {
		return nil, r.ownErr
	}
	return r.perms, nil
}

func TestTokenRBACClient_TenantUserReadsItsOwnPermissions(t *testing.T) {
	inner := &recordingRBAC{perms: []qrdbtransport.PermissionInfo{{Name: "audit:query"}}}
	subject := &qrdbtransport.Identity{Subject: "alice", TenantID: "acme", Roles: []string{"role-1", "role-2"}}

	perms, err := (&tokenRBACClient{RBACClient: inner}).ListPermissions(context.Background(), subject)
	require.NoError(t, err)
	assert.Equal(t, inner.perms, perms)

	require.Len(t, inner.calls, 1)
	call := inner.calls[0]
	assert.Equal(t, "ListOwnPermissions", call.method)
	assert.Equal(t, &qrdbsdk.Identity{Subject: "alice", TenantID: "acme", Roles: []string{"role-1", "role-2"}}, call.caller)
	assert.True(t, call.tenantBound)
	assert.Equal(t, "acme", call.tenant)
}

func TestTokenRBACClient_SystemTenantUserReadsItsOwnPermissions(t *testing.T) {
	inner := &recordingRBAC{perms: []qrdbtransport.PermissionInfo{{Name: "roles:list"}}}
	subject := &qrdbtransport.Identity{Subject: "root", TenantID: tenantctx.SystemTenantID, Roles: []string{"role-1"}}

	perms, err := (&tokenRBACClient{RBACClient: inner}).ListPermissions(context.Background(), subject)
	require.NoError(t, err)
	assert.Equal(t, inner.perms, perms)

	require.Len(t, inner.calls, 1)
	call := inner.calls[0]
	assert.Equal(t, "ListOwnPermissions", call.method)
	assert.Equal(t, &qrdbsdk.Identity{Subject: "root", TenantID: tenantctx.SystemTenantID, Roles: []string{"role-1"}}, call.caller)
	assert.True(t, call.tenantBound)
	assert.Equal(t, tenantctx.SystemTenantID, call.tenant)
}

func TestTokenRBACClient_CallerIdentityIsKept(t *testing.T) {
	inner := &recordingRBAC{perms: []qrdbtransport.PermissionInfo{{Name: "audit:query"}}}
	caller := &qrdbsdk.Identity{Subject: "bob", TenantID: "acme", Roles: []string{"role-9"}}
	subject := &qrdbtransport.Identity{Subject: "alice", TenantID: "acme", Roles: []string{"role-1"}}

	perms, err := (&tokenRBACClient{RBACClient: inner}).ListPermissions(qrdbsdk.WithIdentity(context.Background(), caller), subject)
	require.NoError(t, err)
	assert.Equal(t, inner.perms, perms)

	require.Len(t, inner.calls, 1)
	assert.Equal(t, "ListPermissions", inner.calls[0].method)
	assert.Same(t, subject, inner.calls[0].argument)
	assert.Same(t, caller, inner.calls[0].caller)
}

func TestTokenRBACClient_InvalidSubjectIsRefused(t *testing.T) {
	tests := []struct {
		name    string
		ctx     context.Context
		subject *qrdbtransport.Identity
	}{
		{"nil identity", context.Background(), nil},
		{"empty subject", context.Background(), &qrdbtransport.Identity{TenantID: "acme"}},
		{"empty tenant", context.Background(), &qrdbtransport.Identity{Subject: "alice"}},
		{
			"context bound to another tenant",
			qrdbsdk.ContextWithTenant(context.Background(), "other"),
			&qrdbtransport.Identity{Subject: "alice", TenantID: "acme"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inner := &recordingRBAC{perms: []qrdbtransport.PermissionInfo{{Name: "audit:query"}}}
			perms, err := (&tokenRBACClient{RBACClient: inner}).ListPermissions(tt.ctx, tt.subject)
			var invalid *qrdbtransport.InvalidIdentityError
			require.ErrorAs(t, err, &invalid)
			assert.Empty(t, perms)
			assert.Empty(t, inner.calls)
		})
	}
}

func TestTokenRBACClient_OwnPermissionsErrorIsReturned(t *testing.T) {
	inner := &recordingRBAC{
		perms:  []qrdbtransport.PermissionInfo{{Name: "audit:query"}},
		ownErr: errOwnPermissionsRefused,
	}
	perms, err := (&tokenRBACClient{RBACClient: inner}).ListPermissions(context.Background(),
		&qrdbtransport.Identity{Subject: "alice", TenantID: "acme"})
	require.ErrorIs(t, err, errOwnPermissionsRefused)
	assert.Empty(t, perms)
}

func TestTokenPermissionResolver_NoNodeReturnsNil(t *testing.T) {
	rbac := (&tokenPermissionResolver{server: &Server{}}).RBACClient()
	require.True(t, rbac == nil, "expected a nil RBAC client without a node, got %T", rbac)
}

// TestTokenPermissionResolver_TenantUserGetsAToken issues a session token on a
// real node to a user of a tenant that is not the system tenant, from a
// context without identity, as a login request does.
func TestTokenPermissionResolver_TenantUserGetsAToken(t *testing.T) {
	// go-qrdb takes its authorization setting when the node is built, so the
	// test builds its own node with authorization on, as a deployment runs.
	setupOIDCTestXKMS(t)
	srv := withTempServer(t)
	srv.config.Security.RequireAuthz = true
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init")
	t.Cleanup(func() { assert.NoError(t, srv.stopQRDBNode(), "stopping the qrdb node") })
	srv.qrdbClient = newNodeBackedShardedClient(srv.qrdbNode)
	require.NotNil(t, srv.qrdbNode.AuthMiddleware(), "the node enforces authorization")

	srv.xkmsCA = newFakeTrustedCA(t)
	srv.config.IAM.SPIFFETrustDomain = testTrustDomain
	srv.config.IAM.PIVLogin.Enabled = true
	srv.config.IAM.PIVLogin.AllowUnattested = true
	certPath, _ := writeBootstrapPIVCert(t)
	srv.config.Auth.BootstrapAdminPIVCertPath = certPath
	wireCAAdapter(t, srv)
	components, err := srv.initializeIAMComponents()
	require.NoError(t, err, "first boot")
	srv.iamComponents = components
	srv.iamReady.Store(true)
	ctx := context.Background()

	for _, id := range []string{"acme", "other"} {
		_, err := components.GetTenantManager().CreateTenant(tenantctx.WithSystem(ctx), iam.CreateTenantOptions{ID: id, Name: id})
		require.NoError(t, err, "create tenant %s", id)
	}
	identities := components.GetIdentityStore()
	// go-qrdb creates a user only in the tenant its context is bound to.
	acme := tenantctx.WithTenant(ctx, "acme")
	user, err := identities.CreateUser(acme, "acme", iam.CreateUserOptions{
		Email:     "auditor@example.com",
		Username:  "auditor",
		Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	role, err := identities.CreateRole(acme, "acme", iam.CreateRoleOptions{
		Name:        "audit-query-only",
		Description: "grants only audit:query",
		Permissions: []string{"audit:query"},
	})
	require.NoError(t, err)
	require.NoError(t, identities.AssignRole(acme, "acme", user.ID, role.ID))

	provider := components.GetOIDCProvider()
	token, _, err := provider.IssueSessionToken(ctx, iam.SessionIdentity{
		Subject:    user.Username,
		UserID:     user.ID,
		TenantID:   "acme",
		AuthMethod: "mtls",
	})
	require.NoError(t, err, "a tenant user obtains a session token")
	claims, err := provider.ValidateAccessToken(ctx, token)
	require.NoError(t, err)
	assert.Equal(t, []string{"audit:query"}, claims.SCP)

	// The role of acme grants nothing to the same subject in another tenant.
	perms, err := (&tokenPermissionResolver{server: srv}).RBACClient().ListPermissions(ctx,
		&qrdbtransport.Identity{Subject: user.Username, TenantID: "other", Roles: []string{role.ID}})
	require.Error(t, err)
	assert.Empty(t, perms)

	// The service principal still may not resolve a tenant user's permissions.
	perms, err = (&serverPermissionResolver{server: srv}).RBACClient().ListPermissions(
		qrdbsdk.ContextWithTenant(ctx, "acme"),
		&qrdbtransport.Identity{Subject: user.Username, TenantID: "acme", Roles: []string{role.ID}})
	require.Error(t, err)
	assert.Empty(t, perms)
}

// TestTokenPermissionResolver_SystemAdministratorGetsAToken logs the first
// administrator in with its certificate on a real node that enforces
// authorization. The node calls the token service back in the context it bound
// for a login nobody was signed in for.
func TestTokenPermissionResolver_SystemAdministratorGetsAToken(t *testing.T) {
	components, login := logInFirstAdministrator(t)
	claims, err := components.GetOIDCProvider().ValidateAccessToken(context.Background(), login.Bearer)
	require.NoError(t, err)
	assert.NotEmpty(t, claims.SCP)
}

// logInFirstAdministrator boots a real node that enforces authorization and
// logs its first administrator in with the certificate, nobody being signed in.
func logInFirstAdministrator(t *testing.T) (service.IAMComponents, *service.FinishLoginResult) {
	t.Helper()
	setupOIDCTestXKMS(t)
	srv := withTempServer(t)
	srv.config.Security.RequireAuthz = true
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init")
	t.Cleanup(func() { assert.NoError(t, srv.stopQRDBNode(), "stopping the qrdb node") })
	srv.qrdbClient = newNodeBackedShardedClient(srv.qrdbNode)
	require.NotNil(t, srv.qrdbNode.AuthMiddleware(), "the node enforces authorization")

	srv.xkmsCA = newFakeTrustedCA(t)
	srv.config.IAM.SPIFFETrustDomain = testTrustDomain
	srv.config.IAM.PIVLogin.Enabled = true
	srv.config.IAM.PIVLogin.AllowUnattested = true
	certPath, _ := writeBootstrapPIVCert(t)
	srv.config.Auth.BootstrapAdminPIVCertPath = certPath
	wireCAAdapter(t, srv)
	components, err := srv.initializeIAMComponents()
	require.NoError(t, err, "first boot")
	srv.iamComponents = components
	srv.iamReady.Store(true)
	issuer, ok := srv.loginSessionIssuer.(*oidcSessionIssuer)
	require.True(t, ok)
	attached, ok := components.(*iamComponents)
	require.True(t, ok)
	issuer.SetProvider(attached.oidcProvider)
	issuer.SetAuthFactorClient(srv.qrdbNode.Client().UserAuthFactors())
	issuer.SetInProcessAuthFactors(srv.qrdbNode.UserAuthFactorService())

	certPEM, err := os.ReadFile(certPath)
	require.NoError(t, err)
	block, _ := pem.Decode(certPEM)
	require.NotNil(t, block)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)

	ctx := qrdbauth.WithTLSState(service.WithVerifiedPeerCert(context.Background(), cert), &tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{cert},
		VerifiedChains:   [][]*x509.Certificate{{cert}},
	})
	ceremony := service.NewLoginService(srv.qrdbNode.Client().Login())
	begin, err := ceremony.BeginLogin(ctx, &qrdbtransport.BeginLoginRequest{
		Type:     qrdbtransport.FactorTypeMTLS,
		Hint:     bootstrapAdminUsername,
		TenantID: tenantctx.SystemTenantID,
	})
	require.NoError(t, err)
	login, err := ceremony.FinishLogin(ctx, &qrdbtransport.FinishLoginRequest{
		SessionID: begin.SessionID,
		Type:      qrdbtransport.FactorTypeMTLS,
	})
	require.NoError(t, err, "the administrator logs in with nobody signed in")
	return components, login
}

// TestLogin_SubjectIsTheUserID pins what a login answers. The subject of the
// response is the account's user ID. In the session token the uid claim is
// that ID and sub is the username.
func TestLogin_SubjectIsTheUserID(t *testing.T) {
	components, login := logInFirstAdministrator(t)
	ctx := tenantctx.WithSystem(context.Background())
	admin, err := components.GetIdentityStore().GetUserByUsername(ctx, tenantctx.SystemTenantID, bootstrapAdminUsername)
	require.NoError(t, err)
	require.NotZero(t, admin.ID)
	userID := strconv.FormatUint(admin.ID, 10)

	require.NotNil(t, login.Identity)
	assert.Equal(t, userID, login.Identity.Subject, "the response subject is the user ID")
	assert.Equal(t, tenantctx.SystemTenantID, login.Identity.TenantID)

	claims, err := components.GetOIDCProvider().ValidateAccessToken(context.Background(), login.Bearer)
	require.NoError(t, err)
	assert.Equal(t, admin.ID, claims.UserID, "uid is the user ID")
	assert.Equal(t, bootstrapAdminUsername, claims.Subject, "sub is the username")
}
