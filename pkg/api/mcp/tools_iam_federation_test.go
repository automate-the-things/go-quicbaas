//go:build mcp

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

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// Mock Federation Manager
// =============================================================================

type mockFederationManager struct {
	registerProviderFn func(ctx context.Context, provider *iam.ExternalProvider) error
	getProviderFn      func(ctx context.Context, tenantID, providerID string) (*iam.ExternalProvider, error)
	updateProviderFn   func(ctx context.Context, provider *iam.ExternalProvider) error
	deleteProviderFn   func(ctx context.Context, tenantID, providerID string) error
	listProvidersFn    func(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.ExternalProvider, error)
	beginLoginFn       func(ctx context.Context, tenantID, providerName, redirectURI string) (*iam.LoginRedirect, error)
	handleCallbackFn   func(ctx context.Context, stateToken, authCode string) (*iam.FederationResult, error)
	linkAccountFn      func(ctx context.Context, userID uint64, tenantID, providerID, externalToken string) error
	unlinkAccountFn    func(ctx context.Context, userID uint64, tenantID, providerID string) error
	getUserLinksFn     func(ctx context.Context, userID uint64, tenantID string) ([]*iam.FederatedIdentity, error)
}

func (m *mockFederationManager) RegisterProvider(ctx context.Context, provider *iam.ExternalProvider) error {
	if m.registerProviderFn != nil {
		return m.registerProviderFn(ctx, provider)
	}
	return nil
}

func (m *mockFederationManager) GetProvider(ctx context.Context, tenantID, providerID string) (*iam.ExternalProvider, error) {
	if m.getProviderFn != nil {
		return m.getProviderFn(ctx, tenantID, providerID)
	}
	return &iam.ExternalProvider{
		ID:       providerID,
		TenantID: tenantID,
		Name:     "test-provider",
		Type:     iam.ProviderTypeOIDC,
		Enabled:  true,
	}, nil
}

func (m *mockFederationManager) GetProviderByName(ctx context.Context, tenantID, providerName string) (*iam.ExternalProvider, error) {
	return &iam.ExternalProvider{
		ID:       "provider-1",
		TenantID: tenantID,
		Name:     providerName,
		Type:     iam.ProviderTypeOIDC,
	}, nil
}

func (m *mockFederationManager) UpdateProvider(ctx context.Context, provider *iam.ExternalProvider) error {
	if m.updateProviderFn != nil {
		return m.updateProviderFn(ctx, provider)
	}
	return nil
}

func (m *mockFederationManager) DeleteProvider(ctx context.Context, tenantID, providerID string) error {
	if m.deleteProviderFn != nil {
		return m.deleteProviderFn(ctx, tenantID, providerID)
	}
	return nil
}

func (m *mockFederationManager) ListProviders(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.ExternalProvider, error) {
	if m.listProvidersFn != nil {
		return m.listProvidersFn(ctx, tenantID, opts)
	}
	return []*iam.ExternalProvider{
		{ID: "provider-1", TenantID: tenantID, Name: "google", Type: iam.ProviderTypeOIDC},
	}, nil
}

func (m *mockFederationManager) BeginLogin(ctx context.Context, tenantID, providerName, redirectURI string) (*iam.LoginRedirect, error) {
	if m.beginLoginFn != nil {
		return m.beginLoginFn(ctx, tenantID, providerName, redirectURI)
	}
	return &iam.LoginRedirect{
		AuthURL: "https://provider.example.com/auth",
		State:   "state-token-123",
	}, nil
}

func (m *mockFederationManager) HandleCallback(ctx context.Context, stateToken, authCode string) (*iam.FederationResult, error) {
	if m.handleCallbackFn != nil {
		return m.handleCallbackFn(ctx, stateToken, authCode)
	}
	return &iam.FederationResult{
		AccessToken: "access-token-123",
		ExpiresIn:   3600,
	}, nil
}

func (m *mockFederationManager) LinkAccount(ctx context.Context, userID uint64, tenantID, providerID, externalToken string) error {
	if m.linkAccountFn != nil {
		return m.linkAccountFn(ctx, userID, tenantID, providerID, externalToken)
	}
	return nil
}

func (m *mockFederationManager) UnlinkAccount(ctx context.Context, userID uint64, tenantID, providerID string) error {
	if m.unlinkAccountFn != nil {
		return m.unlinkAccountFn(ctx, userID, tenantID, providerID)
	}
	return nil
}

func (m *mockFederationManager) GetUserLinks(ctx context.Context, userID uint64, tenantID string) ([]*iam.FederatedIdentity, error) {
	if m.getUserLinksFn != nil {
		return m.getUserLinksFn(ctx, userID, tenantID)
	}
	return []*iam.FederatedIdentity{
		{UserID: userID, ProviderID: "google", ExternalID: "ext-123"},
	}, nil
}

var _ iam.FederationManager = (*mockFederationManager)(nil)

// =============================================================================
// Federation Mock Service
// =============================================================================

type federationMockService struct {
	mockService
	fedMgr iam.FederationManager
}

func (m *federationMockService) GetFederationManager(_ context.Context) (iam.FederationManager, error) {
	return m.fedMgr, nil
}

func newFederationRegistry(t *testing.T, fedMgr iam.FederationManager) *ToolRegistry {
	t.Helper()
	log := newTestLogger(t)
	svc := &federationMockService{fedMgr: fedMgr}
	return &ToolRegistry{service: svc, logger: log}
}

// =============================================================================
// Error Type Tests
// =============================================================================

func TestFederationServiceUnavailableError(t *testing.T) {
	err := &FederationServiceUnavailableError{Reason: "not configured"}
	assert.Contains(t, err.Error(), "federation service unavailable")
	assert.Contains(t, err.Error(), "not configured")
}

func TestIdentityServiceUnavailableError(t *testing.T) {
	err := &IdentityServiceUnavailableError{Reason: "not ready"}
	assert.Contains(t, err.Error(), "identity service unavailable")
	assert.Contains(t, err.Error(), "not ready")
}

// =============================================================================
// getFederationManager Tests
// =============================================================================

func TestGetFederationManager(t *testing.T) {
	tests := []struct {
		name            string
		reg             func(t *testing.T) *ToolRegistry
		wantErr         bool
		wantUnavailable bool
	}{
		{
			name: "service does not support federation",
			reg: func(t *testing.T) *ToolRegistry {
				return &ToolRegistry{service: &mockService{}, logger: newTestLogger(t)}
			},
			wantErr:         true,
			wantUnavailable: true,
		},
		{
			name:    "nil manager",
			reg:     func(t *testing.T) *ToolRegistry { return newFederationRegistry(t, nil) },
			wantErr: true,
		},
		{
			name: "success",
			reg: func(t *testing.T) *ToolRegistry {
				return newFederationRegistry(t, &mockFederationManager{})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mgr, err := tt.reg(t).getFederationManager(context.Background())
			if !tt.wantErr {
				require.NoError(t, err)
				require.NotNil(t, mgr)
				return
			}
			require.Error(t, err)
			if tt.wantUnavailable {
				var fedErr *FederationServiceUnavailableError
				assert.ErrorAs(t, err, &fedErr)
			}
		})
	}
}

// =============================================================================
// getProviderIDFromArgs Tests
// =============================================================================

func TestGetProviderIDFromArgs(t *testing.T) {
	tests := []struct {
		name string
		args map[string]interface{}
		want string
	}{
		{name: "id", args: map[string]interface{}{"id": "provider-1"}, want: "provider-1"},
		{name: "provider_id", args: map[string]interface{}{"provider_id": "provider-2"}, want: "provider-2"},
		{name: "prefers id", args: map[string]interface{}{"id": "id-1", "provider_id": "pid-2"}, want: "id-1"},
		{name: "empty", args: map[string]interface{}{}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, getProviderIDFromArgs(tt.args))
		})
	}
}

// =============================================================================
// Federation Execution Handler Tests
// =============================================================================

// federationToolCase is one row of a federation tool table. With unavailable
// set, the registry's service does not support federation and mgr is unused.
type federationToolCase struct {
	name        string
	mgr         *mockFederationManager
	unavailable bool
	args        map[string]interface{}
	wantErr     bool
	check       func(t *testing.T, result interface{})
}

// federationTool is the method expression of one federation tool executor.
type federationTool func(*ToolRegistry, context.Context, map[string]interface{}) (interface{}, error)

// runFederationToolCases runs each case against tool as a subtest.
func runFederationToolCases(t *testing.T, tool federationTool, cases []federationToolCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := &ToolRegistry{service: &mockService{}, logger: newTestLogger(t)}
			if !tc.unavailable {
				reg = newFederationRegistry(t, tc.mgr)
			}
			result, err := tool(reg, context.Background(), tc.args)
			if tc.wantErr {
				require.Error(t, err)
				if tc.unavailable {
					var fedErr *FederationServiceUnavailableError
					assert.ErrorAs(t, err, &fedErr)
				}
				return
			}
			require.NoError(t, err)
			require.NotNil(t, result)
			if tc.check != nil {
				tc.check(t, result)
			}
		})
	}
}

func TestExecuteIAMFederationCreateProvider(t *testing.T) {
	args := map[string]interface{}{
		"id":            "google",
		"tenant_id":     "t1",
		"name":          "Google OIDC",
		"type":          "oidc",
		"client_id":     "client-123",
		"client_secret": "secret-abc",
		"issuer_url":    "https://accounts.google.com",
		"scopes":        []interface{}{"openid", "email"},
	}
	runFederationToolCases(t, (*ToolRegistry).executeIAMFederationCreateProvider, []federationToolCase{
		{
			name: "success",
			mgr:  &mockFederationManager{},
			args: args,
			check: func(t *testing.T, result interface{}) {
				resultMap, ok := result.(map[string]interface{})
				require.True(t, ok)
				assert.Equal(t, "google", resultMap["id"])
			},
		},
		{
			name: "register error",
			mgr: &mockFederationManager{
				registerProviderFn: func(_ context.Context, _ *iam.ExternalProvider) error {
					return errors.New("registration failed")
				},
			},
			args:    args,
			wantErr: true,
		},
		{name: "service unavailable", unavailable: true, args: args, wantErr: true},
	})
}

func TestExecuteIAMFederationGetProvider(t *testing.T) {
	args := map[string]interface{}{"tenant_id": "t1", "provider_id": "google"}
	runFederationToolCases(t, (*ToolRegistry).executeIAMFederationGetProvider, []federationToolCase{
		{name: "success", mgr: &mockFederationManager{}, args: args},
		{
			name: "not found",
			mgr: &mockFederationManager{
				getProviderFn: func(_ context.Context, _, _ string) (*iam.ExternalProvider, error) {
					return nil, errors.New("not found")
				},
			},
			args:    args,
			wantErr: true,
		},
		{name: "service unavailable", unavailable: true, args: args, wantErr: true},
	})
}

func TestExecuteIAMFederationUpdateProvider(t *testing.T) {
	minimalArgs := map[string]interface{}{"id": "google", "tenant_id": "t1"}
	runFederationToolCases(t, (*ToolRegistry).executeIAMFederationUpdateProvider, []federationToolCase{
		{
			name:    "every field without roles:assign is refused",
			wantErr: true,
			mgr:     &mockFederationManager{},
			args: map[string]interface{}{
				"id":             "google",
				"tenant_id":      "t1",
				"name":           "Updated Google",
				"enabled":        false,
				"client_id":      "new-client",
				"client_secret":  "new-secret",
				"issuer_url":     "https://updated.example.com",
				"scopes":         []interface{}{"openid"},
				"auto_provision": true,
				"allow_linking":  true,
			},
		},
		{
			name: "get error",
			mgr: &mockFederationManager{
				getProviderFn: func(_ context.Context, _, _ string) (*iam.ExternalProvider, error) {
					return nil, errors.New("provider not found")
				},
			},
			args:    minimalArgs,
			wantErr: true,
		},
		{
			name: "update error",
			mgr: &mockFederationManager{
				updateProviderFn: func(_ context.Context, _ *iam.ExternalProvider) error {
					return errors.New("update failed")
				},
			},
			args:    minimalArgs,
			wantErr: true,
		},
	})
}

func TestExecuteIAMFederationDeleteProvider(t *testing.T) {
	args := map[string]interface{}{"tenant_id": "t1", "provider_id": "google"}
	runFederationToolCases(t, (*ToolRegistry).executeIAMFederationDeleteProvider, []federationToolCase{
		{
			name: "success",
			mgr:  &mockFederationManager{},
			args: args,
			check: func(t *testing.T, result interface{}) {
				resultMap, ok := result.(map[string]interface{})
				require.True(t, ok)
				assert.Equal(t, "deleted", resultMap["status"])
			},
		},
		{
			name: "delete error",
			mgr: &mockFederationManager{
				deleteProviderFn: func(_ context.Context, _, _ string) error {
					return errors.New("delete failed")
				},
			},
			args:    args,
			wantErr: true,
		},
		{name: "service unavailable", unavailable: true, args: args, wantErr: true},
	})
}

// mcpGrantAuthorizer records every decision with the tenant bound to its
// context, and denies roles:assign unless grantRolesAssign is set.
type mcpGrantAuthorizer struct {
	mu               sync.Mutex
	grantRolesAssign bool
	decisions        []string
}

func (a *mcpGrantAuthorizer) Authorize(ctx context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	a.mu.Lock()
	a.decisions = append(a.decisions, resource+":"+action+"@"+tenant)
	a.mu.Unlock()
	if resource == "roles" && action == "assign" && !a.grantRolesAssign {
		return errors.New("roles:assign denied")
	}
	return nil
}

func (a *mcpGrantAuthorizer) made() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.decisions...)
}

// newRealFederationRegistry builds a registry over the real federation
// manager with provider prov_idp in tenant123, linked to a user when linked.
func newRealFederationRegistry(t *testing.T, linked bool) (*ToolRegistry, *iam.MemoryProviderStorage) {
	t.Helper()
	ctx := context.Background()
	providers := iam.NewMemoryProviderStorage()
	links := iam.NewMemoryFederationStorage()
	mgr, err := iam.NewFederationManager(
		iam.WithProviderStorage(providers),
		iam.WithLinkStorage(links),
		iam.WithStateStorage(iam.NewMemoryStateStorage()),
		iam.WithFederationIdentityStore(iam.NewIdentityStore(iam.IdentityStoreOptions{})),
	)
	require.NoError(t, err)
	require.NoError(t, providers.CreateProvider(ctx, &iam.ExternalProvider{
		ID:        "prov_idp",
		TenantID:  "tenant123",
		Name:      "idp",
		Type:      iam.ProviderTypeOIDC,
		Enabled:   true,
		ClientID:  "client",
		IssuerURL: "https://idp.example.com",
	}))
	if linked {
		require.NoError(t, links.CreateLink(ctx, &iam.FederatedIdentity{
			ID: "link-1", UserID: 501, TenantID: "tenant123", ProviderID: "prov_idp", ExternalID: "ext-1", LastLogin: time.Now(),
		}))
	}
	return &ToolRegistry{service: &federationMockService{fedMgr: mgr}, logger: newTestLogger(t)}, providers
}

// TestExecuteIAMFederationDeleteProvider_LinkedProviderTakesRolesAssign pins
// that deleting a provider with linked identities over MCP is decided with
// the MCP caller's roles:assign in the provider's tenant, and fails closed
// without an authorizer or an authenticated caller.
func TestExecuteIAMFederationDeleteProvider_LinkedProviderTakesRolesAssign(t *testing.T) {
	args := map[string]interface{}{"tenant_id": "tenant123", "provider_id": "prov_idp"}
	authed := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "admin", TenantID: "tenant123"})

	cases := []struct {
		name        string
		linked      bool
		authz       *mcpGrantAuthorizer
		ctx         context.Context
		wantDeleted bool
		wantGrantEr bool
		wantNoCalls bool
	}{
		{name: "linked, roles:assign granted", linked: true, authz: &mcpGrantAuthorizer{grantRolesAssign: true}, ctx: authed, wantDeleted: true},
		{name: "linked, denied", linked: true, authz: &mcpGrantAuthorizer{}, ctx: authed, wantGrantEr: true},
		{name: "unlinked, no grant", linked: false, authz: &mcpGrantAuthorizer{}, ctx: authed, wantDeleted: true, wantNoCalls: true},
		{name: "linked, no authorizer", linked: true, ctx: authed},
		{name: "linked, granted, no identity", linked: true, authz: &mcpGrantAuthorizer{grantRolesAssign: true}, ctx: context.Background()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registry, providers := newRealFederationRegistry(t, tc.linked)
			if tc.authz != nil {
				registry.SetCallerGrantAuthorizer(tc.authz)
			}

			result, err := registry.executeIAMFederationDeleteProvider(tc.ctx, args)
			_, getErr := providers.GetProvider(context.Background(), "tenant123", "prov_idp")

			if tc.wantDeleted {
				require.NoError(t, err)
				resultMap, ok := result.(map[string]interface{})
				require.True(t, ok)
				assert.Equal(t, "deleted", resultMap["status"])
				require.Error(t, getErr, "the provider is deleted")
			} else {
				require.Error(t, err)
				require.NoError(t, getErr, "the provider is kept")
			}
			if tc.wantGrantEr {
				var grantErr *iam.ProviderDeleteGrantError
				assert.True(t, errors.As(err, &grantErr), "error = %v", err)
			}
			if tc.authz != nil {
				if tc.wantNoCalls {
					assert.Empty(t, tc.authz.made())
				} else if tc.ctx == authed {
					assert.Contains(t, tc.authz.made(), "roles:assign@tenant123")
				}
			}
		})
	}
}

func TestExecuteIAMFederationListProviders(t *testing.T) {
	assertProviders := func(t *testing.T, result interface{}) {
		resultMap, ok := result.(map[string]interface{})
		require.True(t, ok)
		assert.NotNil(t, resultMap["providers"])
	}
	runFederationToolCases(t, (*ToolRegistry).executeIAMFederationListProviders, []federationToolCase{
		{
			name:  "success",
			mgr:   &mockFederationManager{},
			args:  map[string]interface{}{"tenant_id": "t1"},
			check: assertProviders,
		},
		{
			name:  "pagination",
			mgr:   &mockFederationManager{},
			args:  map[string]interface{}{"tenant_id": "t1", "limit": float64(50), "offset": float64(10)},
			check: assertProviders,
		},
		{
			name: "list error",
			mgr: &mockFederationManager{
				listProvidersFn: func(_ context.Context, _ string, _ iam.ListOptions) ([]*iam.ExternalProvider, error) {
					return nil, errors.New("list failed")
				},
			},
			args:    map[string]interface{}{"tenant_id": "t1"},
			wantErr: true,
		},
	})
}

// assertNoProviderSecret fails when a federation tool result, encoded as the
// MCP client receives it, carries the upstream client secret or any
// non-empty client_secret value.
func assertNoProviderSecret(t *testing.T, result interface{}, secret string) {
	t.Helper()
	body, err := json.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(body), secret)
	assert.NotRegexp(t, `"client_secret":\s*"[^"]`, string(body))
}

func TestExecuteIAMFederationProviderTools_RedactClientSecret(t *testing.T) {
	const secret = "upstream-idp-secret"
	storedProvider := &iam.ExternalProvider{
		ID:           "google",
		TenantID:     "t1",
		Name:         "Google",
		Type:         iam.ProviderTypeOIDC,
		Enabled:      true,
		ClientID:     "client-id",
		ClientSecret: secret,
		IssuerURL:    "https://accounts.example.com",
	}
	fedMgr := &mockFederationManager{
		getProviderFn: func(ctx context.Context, tenantID, providerID string) (*iam.ExternalProvider, error) {
			return storedProvider, nil
		},
		listProvidersFn: func(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.ExternalProvider, error) {
			return []*iam.ExternalProvider{storedProvider}, nil
		},
	}
	reg := newFederationRegistry(t, fedMgr)
	ctx := context.Background()

	t.Run("create", func(t *testing.T) {
		result, err := reg.executeIAMFederationCreateProvider(ctx, map[string]interface{}{
			"tenant_id":     "t1",
			"name":          "Google",
			"type":          "oidc",
			"client_id":     "client-id",
			"client_secret": secret,
			"issuer_url":    "https://accounts.example.com",
		})
		require.NoError(t, err)
		assertNoProviderSecret(t, result, secret)
	})

	t.Run("get", func(t *testing.T) {
		result, err := reg.executeIAMFederationGetProvider(ctx, map[string]interface{}{
			"id":        "google",
			"tenant_id": "t1",
		})
		require.NoError(t, err)
		assertNoProviderSecret(t, result, secret)
	})

	t.Run("list", func(t *testing.T) {
		result, err := reg.executeIAMFederationListProviders(ctx, map[string]interface{}{
			"tenant_id": "t1",
		})
		require.NoError(t, err)
		body, err := json.Marshal(result)
		require.NoError(t, err)
		assert.Contains(t, string(body), `"id":"google"`)
		assertNoProviderSecret(t, result, secret)
	})

	t.Run("update", func(t *testing.T) {
		result, err := reg.executeIAMFederationUpdateProvider(ctx, map[string]interface{}{
			"id":        "google",
			"tenant_id": "t1",
			"name":      "Google Renamed",
		})
		require.NoError(t, err)
		assertNoProviderSecret(t, result, secret)
	})

	assert.Equal(t, secret, storedProvider.ClientSecret, "the stored provider must keep the secret")
}

func TestExecuteIAMFederationBeginLogin(t *testing.T) {
	runFederationToolCases(t, (*ToolRegistry).executeIAMFederationBeginLogin, []federationToolCase{
		{
			name: "success",
			mgr:  &mockFederationManager{},
			args: map[string]interface{}{
				"tenant_id":     "t1",
				"provider_name": "google",
				"redirect_uri":  "https://app.example.com/callback",
			},
		},
		{
			name: "provider not found",
			mgr: &mockFederationManager{
				beginLoginFn: func(_ context.Context, _, _, _ string) (*iam.LoginRedirect, error) {
					return nil, errors.New("provider not found")
				},
			},
			args:    map[string]interface{}{"tenant_id": "t1", "provider_name": "unknown", "redirect_uri": "https://example.com"},
			wantErr: true,
		},
	})
}

func TestExecuteIAMFederationHandleCallback(t *testing.T) {
	runFederationToolCases(t, (*ToolRegistry).executeIAMFederationHandleCallback, []federationToolCase{
		{
			name: "success",
			mgr:  &mockFederationManager{},
			args: map[string]interface{}{"state_token": "state-123", "auth_code": "code-abc"},
		},
		{
			name: "invalid state token",
			mgr: &mockFederationManager{
				handleCallbackFn: func(_ context.Context, _, _ string) (*iam.FederationResult, error) {
					return nil, errors.New("invalid state token")
				},
			},
			args:    map[string]interface{}{"state_token": "invalid", "auth_code": "code"},
			wantErr: true,
		},
	})
}

// resultField returns a check that the tool result is a map whose key equals want.
func resultField(key string, want interface{}) func(t *testing.T, result interface{}) {
	return func(t *testing.T, result interface{}) {
		resultMap, ok := result.(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, want, resultMap[key])
	}
}

func TestExecuteIAMFederationLinkAccount(t *testing.T) {
	args := map[string]interface{}{
		"user_id":        "30001",
		"tenant_id":      "t1",
		"provider_id":    "google",
		"external_token": "ext-token-123",
	}
	runFederationToolCases(t, (*ToolRegistry).executeIAMFederationLinkAccount, []federationToolCase{
		{name: "success", mgr: &mockFederationManager{}, args: args, check: resultField("status", "linked")},
		{
			name: "link error",
			mgr: &mockFederationManager{
				linkAccountFn: func(_ context.Context, _ uint64, _, _, _ string) error {
					return errors.New("link failed")
				},
			},
			args:    args,
			wantErr: true,
		},
	})
}

func TestExecuteIAMFederationUnlinkAccount(t *testing.T) {
	newArgs := func() map[string]interface{} {
		return map[string]interface{}{"user_id": "30001", "tenant_id": "t1", "provider_id": "google"}
	}
	tenantAdmin := map[string]bool{"users:update": true, "tenants:delete": true}
	tests := []struct {
		name       string
		grants     map[string]bool
		unlinkErr  error
		wantDenied bool
		wantErr    bool
		wantCalls  int
	}{
		{name: "success", grants: tenantAdmin, wantCalls: 1},
		{name: "unlink error", grants: tenantAdmin, unlinkErr: errors.New("unlink failed"), wantErr: true, wantCalls: 1},
		// A user-profile editor must not remove another user's federated
		// sign-in: the tool asks tenants:delete before the manager runs.
		{name: "users:update only is refused", grants: map[string]bool{"users:update": true}, wantDenied: true, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			mgr := &mockFederationManager{
				unlinkAccountFn: func(_ context.Context, _ uint64, _, _ string) error {
					calls++
					return tc.unlinkErr
				},
			}
			reg := newFederationRegistry(t, mgr)
			reg.SetRoleAssignmentAuthorizer(resolveTo(&grantAuthorizer{grants: tc.grants}))
			result, err := reg.executeIAMFederationUnlinkAccount(callerContext(), newArgs())
			assert.Equal(t, tc.wantCalls, calls)
			if tc.wantDenied {
				var denied *RoleAssignmentDeniedError
				require.ErrorAs(t, err, &denied)
				assert.Equal(t, "tenants:delete", denied.Permission)
				return
			}
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			resultField("status", "unlinked")(t, result)
		})
	}
}

func TestExecuteIAMFederationGetUserLinks(t *testing.T) {
	args := map[string]interface{}{"user_id": "30001", "tenant_id": "t1"}
	runFederationToolCases(t, (*ToolRegistry).executeIAMFederationGetUserLinks, []federationToolCase{
		{
			name: "success",
			mgr:  &mockFederationManager{},
			args: args,
			check: func(t *testing.T, result interface{}) {
				resultMap, ok := result.(map[string]interface{})
				require.True(t, ok)
				assert.NotNil(t, resultMap["links"])
			},
		},
		{
			name: "get links error",
			mgr: &mockFederationManager{
				getUserLinksFn: func(_ context.Context, _ uint64, _ string) ([]*iam.FederatedIdentity, error) {
					return nil, errors.New("get links failed")
				},
			},
			args:    args,
			wantErr: true,
		},
	})
}

// =============================================================================
// Identity Execution Handler Tests
// =============================================================================

func TestExecuteIAMIdentityLink(t *testing.T) {
	args := map[string]interface{}{
		"user_id":        "30001",
		"tenant_id":      "t1",
		"provider_id":    "google",
		"external_token": "ext-token-123",
	}
	runFederationToolCases(t, (*ToolRegistry).executeIAMIdentityLink, []federationToolCase{
		{name: "success", mgr: &mockFederationManager{}, args: args, check: resultField("status", "linked")},
		{
			name: "link error",
			mgr: &mockFederationManager{
				linkAccountFn: func(_ context.Context, _ uint64, _, _, _ string) error {
					return errors.New("identity link failed")
				},
			},
			args:    args,
			wantErr: true,
		},
	})
}

func TestExecuteIAMIdentityUnlink(t *testing.T) {
	args := map[string]interface{}{"user_id": "30001", "tenant_id": "t1", "provider_id": "google"}
	runFederationToolCases(t, (*ToolRegistry).executeIAMIdentityUnlink, []federationToolCase{
		{name: "success", mgr: &mockFederationManager{}, args: args, check: resultField("status", "unlinked")},
		{
			name: "unlink error",
			mgr: &mockFederationManager{
				unlinkAccountFn: func(_ context.Context, _ uint64, _, _ string) error {
					return errors.New("identity unlink failed")
				},
			},
			args:    args,
			wantErr: true,
		},
	})
}

func TestExecuteIAMIdentityListUserIdentities(t *testing.T) {
	args := map[string]interface{}{"user_id": "30001", "tenant_id": "t1"}
	runFederationToolCases(t, (*ToolRegistry).executeIAMIdentityListUserIdentities, []federationToolCase{
		{
			name: "success",
			mgr:  &mockFederationManager{},
			args: args,
			check: func(t *testing.T, result interface{}) {
				resultMap, ok := result.(map[string]interface{})
				require.True(t, ok)
				assert.NotNil(t, resultMap["identities"])
			},
		},
		{
			name: "list identities error",
			mgr: &mockFederationManager{
				getUserLinksFn: func(_ context.Context, _ uint64, _ string) ([]*iam.FederatedIdentity, error) {
					return nil, errors.New("list identities failed")
				},
			},
			args:    args,
			wantErr: true,
		},
	})
}

func TestIdentityLinkToolsStayInTheCallersTenant(t *testing.T) {
	tools := []struct {
		name string
		args map[string]interface{}
	}{
		{"quicbaas_iam_identity_linkidentity", map[string]interface{}{"user_id": "30001", "provider_id": "google", "external_token": "ext-token-123"}},
		{"quicbaas_iam_identity_unlinkidentity", map[string]interface{}{"user_id": "30001", "provider_id": "google"}},
		{"quicbaas_iam_identity_listuseridentities", map[string]interface{}{"user_id": "30001"}},
	}
	withTenant := func(args map[string]interface{}, tenant string) map[string]interface{} {
		out := map[string]interface{}{}
		for k, v := range args {
			out[k] = v
		}
		if tenant != "" {
			out["tenant_id"] = tenant
		}
		return out
	}
	type received struct {
		called bool
		tenant string
	}
	newRegistry := func(t *testing.T, got *received) *ToolRegistry {
		record := func(tenantID string) {
			got.called = true
			got.tenant = tenantID
		}
		return newFederationRegistry(t, &mockFederationManager{
			linkAccountFn: func(_ context.Context, _ uint64, tenantID, _, _ string) error {
				record(tenantID)
				return nil
			},
			unlinkAccountFn: func(_ context.Context, _ uint64, tenantID, _ string) error {
				record(tenantID)
				return nil
			},
			getUserLinksFn: func(_ context.Context, _ uint64, tenantID string) ([]*iam.FederatedIdentity, error) {
				record(tenantID)
				return nil, nil
			},
		})
	}
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	for _, tool := range tools {
		t.Run(tool.name+"/another tenant", func(t *testing.T) {
			got := &received{}
			reg := newRegistry(t, got)
			_, err := reg.executeIAMTool(ctx, tool.name, withTenant(tool.args, "globex"))
			var cross *tenantctx.CrossTenantError
			assert.ErrorAs(t, err, &cross)
			assert.False(t, got.called, "federation manager reached with tenant %q", got.tenant)
		})
		for _, named := range []string{"acme", ""} {
			t.Run(tool.name+"/own tenant "+named, func(t *testing.T) {
				got := &received{}
				reg := newRegistry(t, got)
				_, err := reg.executeIAMTool(ctx, tool.name, withTenant(tool.args, named))
				require.NoError(t, err)
				assert.True(t, got.called)
				assert.Equal(t, "acme", got.tenant)
			})
		}
	}
}
