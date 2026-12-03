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

package grpc

import (
	"context"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"

	stderrors "errors"
)

// mockFederationManager is a testify mock implementing iam.FederationManager.
type mockFederationManager struct {
	mock.Mock
}

func (m *mockFederationManager) RegisterProvider(ctx context.Context, provider *iam.ExternalProvider) error {
	return m.Called(ctx, provider).Error(0)
}

func (m *mockFederationManager) GetProvider(ctx context.Context, tenantID, providerID string) (*iam.ExternalProvider, error) {
	args := m.Called(ctx, tenantID, providerID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*iam.ExternalProvider), args.Error(1)
}

func (m *mockFederationManager) GetProviderByName(ctx context.Context, tenantID, providerName string) (*iam.ExternalProvider, error) {
	args := m.Called(ctx, tenantID, providerName)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*iam.ExternalProvider), args.Error(1)
}

func (m *mockFederationManager) UpdateProvider(ctx context.Context, provider *iam.ExternalProvider) error {
	return m.Called(ctx, provider).Error(0)
}

func (m *mockFederationManager) DeleteProvider(ctx context.Context, tenantID, providerID string) error {
	return m.Called(ctx, tenantID, providerID).Error(0)
}

func (m *mockFederationManager) ListProviders(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.ExternalProvider, error) {
	args := m.Called(ctx, tenantID, opts)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*iam.ExternalProvider), args.Error(1)
}

func (m *mockFederationManager) BeginLogin(ctx context.Context, tenantID, providerName, redirectURI string) (*iam.LoginRedirect, error) {
	args := m.Called(ctx, tenantID, providerName, redirectURI)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*iam.LoginRedirect), args.Error(1)
}

func (m *mockFederationManager) HandleCallback(ctx context.Context, stateToken, authCode string) (*iam.FederationResult, error) {
	args := m.Called(ctx, stateToken, authCode)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*iam.FederationResult), args.Error(1)
}

func (m *mockFederationManager) LinkAccount(ctx context.Context, userID uint64, tenantID, providerID, externalToken string) error {
	return m.Called(ctx, userID, tenantID, providerID, externalToken).Error(0)
}

func (m *mockFederationManager) UnlinkAccount(ctx context.Context, userID uint64, tenantID, providerID string) error {
	return m.Called(ctx, userID, tenantID, providerID).Error(0)
}

func (m *mockFederationManager) GetUserLinks(ctx context.Context, userID uint64, tenantID string) ([]*iam.FederatedIdentity, error) {
	args := m.Called(ctx, userID, tenantID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*iam.FederatedIdentity), args.Error(1)
}

func newTestFederationServer(t *testing.T) (*FederationServer, *mockFederationManager) {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	mgr := &mockFederationManager{}
	srv := NewFederationServer(mgr, log)
	return srv, mgr
}

// =============================================================================
// Provider Management Tests
// =============================================================================

// grantAuthorizer is a qrdbsdk.Authorizer that grants only the
// "resource:action" strings it holds for the tenant the decision is bound to,
// and records the tenant of every decision.
type grantAuthorizer struct {
	mu        sync.Mutex
	grants    map[string]map[string]bool
	decisions []string
}

func newGrantAuthorizer() *grantAuthorizer {
	return &grantAuthorizer{grants: map[string]map[string]bool{}}
}

func (a *grantAuthorizer) grantIn(tenant string, perms ...string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.grants[tenant] == nil {
		a.grants[tenant] = map[string]bool{}
	}
	for _, p := range perms {
		a.grants[tenant][p] = true
	}
}

func (a *grantAuthorizer) Authorize(ctx context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.decisions = append(a.decisions, tenant)
	if a.grants[tenant][resource+":"+action] {
		return nil
	}
	return stderrors.New("denied")
}

// decisionTenants returns the tenant each decision was bound to.
func (a *grantAuthorizer) decisionTenants() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.decisions...)
}

// fakeRoleReader maps tenant -> role ID -> role.
type fakeRoleReader map[string]map[string]*iam.Role

func (r fakeRoleReader) GetRole(_ context.Context, tenantID, roleID string) (*iam.Role, error) {
	return r[tenantID][roleID], nil
}

func TestFederationServer_CreateProvider_Success(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	// Production installs the decider and role reader (wireGRPCTenantAuthorizer);
	// the role ceiling checks role "user"'s permissions for the caller in "t1".
	authz := newGrantAuthorizer()
	authz.grantIn("t1", "profiles:read")
	srv.tenantAuthz = authz
	srv.roleReader = func(context.Context) (RoleReader, error) {
		return fakeRoleReader{"t1": {"user": {ID: "user", TenantID: "t1", Permissions: []string{"profiles:read"}}}}, nil
	}

	mgr.On("RegisterProvider", mock.Anything, mock.AnythingOfType("*iam.ExternalProvider")).Return(nil)

	ctx := qrdbsdk.WithIdentity(callerContext("t1"), &qrdbsdk.Identity{Subject: "admin-t1", TenantID: "t1"})
	resp, err := srv.CreateProvider(ctx, &iampb.CreateProviderRequest{
		TenantId:      "t1",
		Name:          "google",
		ClientId:      "client-123",
		ClientSecret:  "secret-456",
		Type:          iampb.ProviderType_PROVIDER_TYPE_OIDC,
		Enabled:       true,
		IssuerUrl:     "https://accounts.google.com",
		AuthUrl:       "https://accounts.google.com/o/oauth2/auth",
		TokenUrl:      "https://oauth2.googleapis.com/token",
		UserinfoUrl:   "https://openidconnect.googleapis.com/v1/userinfo",
		Scopes:        []string{"openid", "email"},
		AutoProvision: true,
		AllowLinking:  true,
		DefaultRoles:  []string{"user"},
		ClaimMappings: &iampb.ClaimMappings{
			Subject: "sub",
			Email:   "email",
			Name:    "name",
			Groups:  "groups",
			Roles:   "roles",
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "t1", resp.TenantId)
	assert.Equal(t, "google", resp.Name)
	mgr.AssertExpectations(t)

	decided := authz.decisionTenants()
	require.NotEmpty(t, decided, "the role ceiling must decide the provider's role permissions")
	for _, tenant := range decided {
		assert.Equal(t, "t1", tenant, "every ceiling decision is bound to the target tenant")
	}
}

func TestFederationServer_CreateProvider_MissingFields(t *testing.T) {
	srv, _ := newTestFederationServer(t)
	ctx := callerContext("t1")

	_, err := srv.CreateProvider(ctx, &iampb.CreateProviderRequest{Name: "test", ClientId: "c"})
	require.Error(t, err)
	st, _ := status.FromError(err)
	assert.Equal(t, codes.InvalidArgument, st.Code())

	_, err = srv.CreateProvider(ctx, &iampb.CreateProviderRequest{TenantId: "t1", ClientId: "c"})
	require.Error(t, err)

	_, err = srv.CreateProvider(ctx, &iampb.CreateProviderRequest{TenantId: "t1", Name: "test"})
	require.Error(t, err)
}

func TestFederationServer_CreateProvider_ServiceError(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	mgr.On("RegisterProvider", mock.Anything, mock.Anything).
		Return(&errors.QBError{Code: errors.ErrAlreadyExists, Op: "RegisterProvider", Err: stderrors.New("exists")})

	_, err := srv.CreateProvider(callerContext("t1"), &iampb.CreateProviderRequest{
		TenantId: "t1", Name: "google", ClientId: "c1",
	})

	st, _ := status.FromError(err)
	assert.Equal(t, codes.AlreadyExists, st.Code())
	mgr.AssertExpectations(t)
}

func TestFederationServer_GetProvider_Success(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	mgr.On("GetProvider", mock.Anything, "t1", "p1").
		Return(&iam.ExternalProvider{ID: "p1", TenantID: "t1", Name: "google"}, nil)

	resp, err := srv.GetProvider(callerContext("t1"), &iampb.GetProviderRequest{TenantId: "t1", ProviderId: "p1"})

	require.NoError(t, err)
	assert.Equal(t, "p1", resp.Id)
	mgr.AssertExpectations(t)
}

func TestFederationServer_GetProvider_MissingFields(t *testing.T) {
	srv, _ := newTestFederationServer(t)

	_, err := srv.GetProvider(callerContext("t1"), &iampb.GetProviderRequest{ProviderId: "p1"})
	require.Error(t, err)

	_, err = srv.GetProvider(callerContext("t1"), &iampb.GetProviderRequest{TenantId: "t1"})
	require.Error(t, err)
}

func TestFederationServer_UpdateProvider_Success(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	mgr.On("UpdateProvider", mock.Anything, mock.AnythingOfType("*iam.ExternalProvider")).Return(nil)
	mgr.On("GetProvider", mock.Anything, "t1", "p1").
		Return(&iam.ExternalProvider{ID: "p1", TenantID: "t1", Name: "updated", Type: iam.ProviderTypeOIDC, ClientID: "existing-client", IssuerURL: "https://issuer.example.com"}, nil)

	resp, err := srv.UpdateProvider(callerContext("t1"), &iampb.UpdateProviderRequest{
		TenantId:   "t1",
		ProviderId: "p1",
		Name:       "updated",
		Type:       iampb.ProviderType_PROVIDER_TYPE_SAML,
		Enabled:    true,
		ClaimMappings: &iampb.ClaimMappings{
			Subject: "sub",
			Email:   "mail",
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "p1", resp.Id)
	mgr.AssertExpectations(t)
}

func TestFederationServer_UpdateProvider_MissingFields(t *testing.T) {
	srv, _ := newTestFederationServer(t)

	_, err := srv.UpdateProvider(callerContext("t1"), &iampb.UpdateProviderRequest{ProviderId: "p1"})
	require.Error(t, err)

	_, err = srv.UpdateProvider(callerContext("t1"), &iampb.UpdateProviderRequest{TenantId: "t1"})
	require.Error(t, err)
}

func TestFederationServer_DeleteProvider_Success(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	mgr.On("DeleteProvider", mock.Anything, "t1", "p1").Return(nil)

	resp, err := srv.DeleteProvider(callerContext("t1"), &iampb.DeleteProviderRequest{TenantId: "t1", ProviderId: "p1"})

	require.NoError(t, err)
	assert.True(t, resp.Success)
	mgr.AssertExpectations(t)
}

func TestFederationServer_DeleteProvider_MissingFields(t *testing.T) {
	srv, _ := newTestFederationServer(t)

	_, err := srv.DeleteProvider(callerContext("t1"), &iampb.DeleteProviderRequest{ProviderId: "p1"})
	require.Error(t, err)

	_, err = srv.DeleteProvider(callerContext("t1"), &iampb.DeleteProviderRequest{TenantId: "t1"})
	require.Error(t, err)
}

func TestFederationServer_ListProviders_Success(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	mgr.On("ListProviders", mock.Anything, "t1", mock.AnythingOfType("iam.ListOptions")).
		Return([]*iam.ExternalProvider{
			{ID: "p1", TenantID: "t1", Name: "google"},
			{ID: "p2", TenantID: "t1", Name: "github"},
		}, nil)

	resp, err := srv.ListProviders(callerContext("t1"), &iampb.ListProvidersRequest{TenantId: "t1"})

	require.NoError(t, err)
	assert.Len(t, resp.Providers, 2)
	assert.Equal(t, int32(2), resp.Total)
	mgr.AssertExpectations(t)
}

func TestFederationServer_ListProviders_MissingTenantID(t *testing.T) {
	srv, _ := newTestFederationServer(t)

	_, err := srv.ListProviders(callerContext("t1"), &iampb.ListProvidersRequest{})
	require.Error(t, err)
}

// =============================================================================
// Authentication Flow Tests
// =============================================================================

func TestFederationServer_BeginFederatedLogin_Success(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	mgr.On("BeginLogin", mock.Anything, "t1", "google", "http://localhost/callback").
		Return(&iam.LoginRedirect{
			AuthURL:   "https://accounts.google.com/auth?client_id=xyz",
			State:     "state-token-123",
			ExpiresAt: time.Now().Add(10 * time.Minute),
		}, nil)

	resp, err := srv.BeginFederatedLogin(callerContext("t1"), &iampb.BeginFederatedLoginRequest{
		TenantId:     "t1",
		ProviderName: "google",
		RedirectUri:  "http://localhost/callback",
	})

	require.NoError(t, err)
	assert.Contains(t, resp.AuthUrl, "accounts.google.com")
	assert.Equal(t, "state-token-123", resp.State)
	assert.NotNil(t, resp.ExpiresAt)
	mgr.AssertExpectations(t)
}

func TestFederationServer_BeginFederatedLogin_MissingFields(t *testing.T) {
	srv, _ := newTestFederationServer(t)

	_, err := srv.BeginFederatedLogin(callerContext("t1"), &iampb.BeginFederatedLoginRequest{ProviderName: "google"})
	require.Error(t, err)

	_, err = srv.BeginFederatedLogin(callerContext("t1"), &iampb.BeginFederatedLoginRequest{TenantId: "t1"})
	require.Error(t, err)
}

// An anonymous caller begins login by provider ID; the server resolves the
// ID to the provider's name itself.
func TestFederationServer_BeginFederatedLogin_ByProviderID(t *testing.T) {
	srv, mgr := newTestFederationServer(t)
	mgr.On("GetProvider", mock.Anything, "t1", "prov-1").Return(&iam.ExternalProvider{ID: "prov-1", TenantID: "t1", Name: "google"}, nil)
	mgr.On("BeginLogin", mock.Anything, "t1", "google", "http://localhost/callback").Return(&iam.LoginRedirect{
		AuthURL:   "https://accounts.google.com/auth",
		State:     "state-1",
		ExpiresAt: time.Now().Add(10 * time.Minute),
	}, nil)

	resp, err := srv.BeginFederatedLogin(context.Background(), &iampb.BeginFederatedLoginRequest{
		TenantId: "t1", ProviderId: "prov-1", RedirectUri: "http://localhost/callback",
	})
	require.NoError(t, err)
	assert.Equal(t, "state-1", resp.State)
	mgr.AssertExpectations(t)
}

func TestFederationServer_BeginFederatedLogin_RequiresExactlyOneProvider(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	for name, req := range map[string]*iampb.BeginFederatedLoginRequest{
		"neither": {TenantId: "t1"},
		"both":    {TenantId: "t1", ProviderName: "google", ProviderId: "prov-1"},
	} {
		_, err := srv.BeginFederatedLogin(context.Background(), req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), name)
	}
	mgr.AssertNotCalled(t, "GetProvider", mock.Anything, mock.Anything, mock.Anything)
	mgr.AssertNotCalled(t, "BeginLogin", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestFederationServer_BeginFederatedLogin_UnknownProviderIDMatchesUnknownName(t *testing.T) {
	srv, mgr := newTestFederationServer(t)
	mgr.On("GetProvider", mock.Anything, "t1", "missing").Return(nil, iam.ErrProviderNotFound)
	mgr.On("BeginLogin", mock.Anything, "t1", "missing", "http://cb").Return(nil, iam.ErrProviderNotFound)

	_, byID := srv.BeginFederatedLogin(context.Background(), &iampb.BeginFederatedLoginRequest{
		TenantId: "t1", ProviderId: "missing", RedirectUri: "http://cb",
	})
	_, byName := srv.BeginFederatedLogin(context.Background(), &iampb.BeginFederatedLoginRequest{
		TenantId: "t1", ProviderName: "missing", RedirectUri: "http://cb",
	})
	require.Error(t, byID)
	assert.Equal(t, codes.NotFound, status.Code(byID))
	assert.Equal(t, status.Convert(byName).Proto().String(), status.Convert(byID).Proto().String())
	mgr.AssertNumberOfCalls(t, "BeginLogin", 1)
}

func TestFederationServer_HandleFederatedCallback_Success(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	mgr.On("HandleCallback", mock.Anything, "state-123", "auth-code-456").
		Return(&iam.FederationResult{
			User:              &iam.User{ID: 30001, Email: "user@example.com"},
			FederatedIdentity: &iam.FederatedIdentity{ID: "fi1", ExternalID: "ext-123"},
			AccessToken:       "access-token",
			RefreshToken:      "refresh-token",
			ExpiresIn:         3600,
			Provisioned:       true,
		}, nil)

	resp, err := srv.HandleFederatedCallback(callerContext("t1"), &iampb.HandleFederatedCallbackRequest{
		State: "state-123",
		Code:  "auth-code-456",
	})

	require.NoError(t, err)
	assert.NotNil(t, resp.User)
	assert.Equal(t, "30001", resp.User.Id)
	assert.Equal(t, "access-token", resp.AccessToken)
	assert.True(t, resp.Provisioned)
	mgr.AssertExpectations(t)
}

func TestFederationServer_HandleFederatedCallback_MissingFields(t *testing.T) {
	srv, _ := newTestFederationServer(t)

	_, err := srv.HandleFederatedCallback(callerContext("t1"), &iampb.HandleFederatedCallbackRequest{Code: "code"})
	require.Error(t, err)

	_, err = srv.HandleFederatedCallback(callerContext("t1"), &iampb.HandleFederatedCallbackRequest{State: "state"})
	require.Error(t, err)
}

// =============================================================================
// Account Linking Tests
// =============================================================================

func TestFederationServer_LinkAccount_Success(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	mgr.On("LinkAccount", mock.Anything, uint64(30001), "t1", "p1", "ext-token").Return(nil)

	resp, err := srv.LinkAccount(callerContext("t1"), &iampb.LinkAccountRequest{
		UserId: "30001", TenantId: "t1", ProviderId: "p1", ExternalToken: "ext-token",
	})

	require.NoError(t, err)
	assert.True(t, resp.Success)
	mgr.AssertExpectations(t)
}

func TestFederationServer_LinkAccount_MissingFields(t *testing.T) {
	srv, _ := newTestFederationServer(t)
	ctx := callerContext("t1")

	_, err := srv.LinkAccount(ctx, &iampb.LinkAccountRequest{TenantId: "t1", ProviderId: "p1", ExternalToken: "x"})
	require.Error(t, err)

	_, err = srv.LinkAccount(ctx, &iampb.LinkAccountRequest{UserId: "30001", ProviderId: "p1", ExternalToken: "x"})
	require.Error(t, err)

	_, err = srv.LinkAccount(ctx, &iampb.LinkAccountRequest{UserId: "30001", TenantId: "t1", ExternalToken: "x"})
	require.Error(t, err)

	_, err = srv.LinkAccount(ctx, &iampb.LinkAccountRequest{UserId: "30001", TenantId: "t1", ProviderId: "p1"})
	require.Error(t, err)
}

func TestFederationServer_UnlinkAccount_Success(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	mgr.On("UnlinkAccount", mock.Anything, uint64(30001), "t1", "p1").Return(nil)

	resp, err := srv.UnlinkAccount(callerContext("t1"), &iampb.UnlinkAccountRequest{
		UserId: "30001", TenantId: "t1", ProviderId: "p1",
	})

	require.NoError(t, err)
	assert.True(t, resp.Success)
	mgr.AssertExpectations(t)
}

func TestFederationServer_UnlinkAccount_MissingFields(t *testing.T) {
	srv, _ := newTestFederationServer(t)
	ctx := callerContext("t1")

	_, err := srv.UnlinkAccount(ctx, &iampb.UnlinkAccountRequest{TenantId: "t1", ProviderId: "p1"})
	require.Error(t, err)

	_, err = srv.UnlinkAccount(ctx, &iampb.UnlinkAccountRequest{UserId: "30001", ProviderId: "p1"})
	require.Error(t, err)

	_, err = srv.UnlinkAccount(ctx, &iampb.UnlinkAccountRequest{UserId: "30001", TenantId: "t1"})
	require.Error(t, err)
}

func TestFederationServer_GetUserLinks_Success(t *testing.T) {
	srv, mgr := newTestFederationServer(t)

	mgr.On("GetUserLinks", mock.Anything, uint64(30001), "t1").
		Return([]*iam.FederatedIdentity{
			{ID: "fi1", UserID: 30001, ProviderID: "p1", ExternalID: "ext-1", Claims: map[string]interface{}{"email": "user@example.com"}},
		}, nil)

	resp, err := srv.GetUserLinks(callerContext("t1"), &iampb.GetUserLinksRequest{UserId: "30001", TenantId: "t1"})

	require.NoError(t, err)
	assert.Len(t, resp.Identities, 1)
	assert.Equal(t, "fi1", resp.Identities[0].Id)
	mgr.AssertExpectations(t)
}

func TestFederationServer_GetUserLinks_MissingFields(t *testing.T) {
	srv, _ := newTestFederationServer(t)

	_, err := srv.GetUserLinks(callerContext("t1"), &iampb.GetUserLinksRequest{TenantId: "t1"})
	require.Error(t, err)

	_, err = srv.GetUserLinks(callerContext("t1"), &iampb.GetUserLinksRequest{UserId: "30001"})
	require.Error(t, err)
}

func TestConvertExternalProviderToProto_Nil(t *testing.T) {
	result := convertExternalProviderToProto(nil)
	assert.Nil(t, result)
}

func TestConvertFederatedIdentityToProto_Nil(t *testing.T) {
	result := convertFederatedIdentityToProto(nil)
	assert.Nil(t, result)
}

func TestNewFederationServer(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)

	mgr := &mockFederationManager{}
	srv := NewFederationServer(mgr, log)

	assert.NotNil(t, srv)
}
