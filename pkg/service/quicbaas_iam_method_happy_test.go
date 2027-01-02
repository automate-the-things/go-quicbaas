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

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// iamServiceWrapper App + Policy happy paths.
//
// The backend-resolution guards for these methods are covered elsewhere; this
// file drives the success branch of every App and Policy verb against a real
// MemoryStorage-backed AppManager / PolicyEngine so the response-mapping code
// (which previously sat at 44-55%) is exercised end to end.
// =============================================================================

func newHappyAppProvider() (*mockIAMServiceProvider, *iam.AppManager) {
	storage := iam.NewMemoryStorage()
	am := iam.NewAppManager(storage, nil)
	return &mockIAMServiceProvider{appMgr: am}, am
}

func newHappyPolicyProvider() (*mockIAMServiceProvider, *iam.PolicyEngine) {
	storage := iam.NewMemoryStorage()
	pe := iam.NewPolicyEngine(iam.PolicyEngineOptions{Storage: storage})
	return &mockIAMServiceProvider{policyEngine: pe}, pe
}

func happyPolicy(tenantID, name string) *iam.Policy {
	return &iam.Policy{
		APIVersion: "iam.quicbaas.io/v1",
		Kind:       "Policy",
		Metadata: iam.PolicyMetadata{
			Name:        name,
			Tenant:      tenantID,
			Description: "happy-path policy",
			Priority:    100,
		},
		Spec: iam.PolicySpec{
			Subjects: iam.SubjectSelector{Authenticated: true},
			Rules: []iam.Rule{
				{
					Name:      "allow-read",
					Effect:    iam.EffectAllow,
					Priority:  100,
					Actions:   []string{"read"},
					Resources: []string{"/test/*"},
				},
			},
		},
	}
}

// registerHappyApp creates an application and returns its client ID.
func registerHappyApp(t *testing.T, w *iamServiceWrapper, tenantID, name string) string {
	t.Helper()
	resp, err := w.RegisterApp(tenantctx.WithTenant(context.Background(), tenantID), &RegisterAppRequest{
		TenantID:     tenantID,
		Name:         name,
		RedirectURIs: []string{"https://app.example.com/callback"},
		GrantTypes:   []string{iam.GrantTypeAuthorizationCode},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.NotEmpty(t, resp.ClientSecret)
	require.NotNil(t, resp.App)
	return resp.App.ClientID
}

func TestIAMServiceWrapper_AppLifecycle_HappyPath(t *testing.T) {
	provider, _ := newHappyAppProvider()
	w := &iamServiceWrapper{provider: provider}
	const tenantID = "tenant-apps"
	ctx := tenantctx.WithTenant(context.Background(), tenantID)

	clientID := registerHappyApp(t, w, tenantID, "billing-service")

	t.Run("GetApp", func(t *testing.T) {
		resp, err := w.GetApp(ctx, &GetAppRequest{ClientID: clientID})
		require.NoError(t, err)
		require.NotNil(t, resp.App)
		assert.Equal(t, clientID, resp.App.ClientID)
	})

	t.Run("UpdateApp", func(t *testing.T) {
		newName := "billing-service-v2"
		uris := []string{"https://app.example.com/cb2"}
		grants := []string{iam.GrantTypeClientCredentials}
		resp, err := w.UpdateApp(ctx, &UpdateAppRequest{
			ClientID:     clientID,
			Name:         &newName,
			RedirectURIs: &uris,
			GrantTypes:   &grants,
		})
		require.NoError(t, err)
		require.NotNil(t, resp.App)
		assert.Equal(t, newName, resp.App.Name)
	})

	t.Run("ListApps", func(t *testing.T) {
		resp, err := w.ListApps(ctx, &ListAppsRequest{TenantID: tenantID, Limit: 10})
		require.NoError(t, err)
		assert.GreaterOrEqual(t, resp.TotalCount, int64(1))
		assert.NotEmpty(t, resp.Apps)
	})

	t.Run("RotateAppSecret", func(t *testing.T) {
		resp, err := w.RotateAppSecret(ctx, &RotateAppSecretRequest{ClientID: clientID})
		require.NoError(t, err)
		assert.NotEmpty(t, resp.ClientSecret)
	})

	t.Run("DeleteApp", func(t *testing.T) {
		resp, err := w.DeleteApp(ctx, &DeleteAppRequest{ClientID: clientID})
		require.NoError(t, err)
		assert.True(t, resp.Deleted)

		_, err = w.GetApp(ctx, &GetAppRequest{ClientID: clientID})
		require.Error(t, err)
	})
}

// TestIAMServiceWrapper_RegisterApp_PassesResponseTypesAndResourcePrefix
// pins that the service hands the request's ResponseTypes and ResourcePrefix
// to the app manager, so the stored app carries them (#1504).
func TestIAMServiceWrapper_RegisterApp_PassesResponseTypesAndResourcePrefix(t *testing.T) {
	provider, am := newHappyAppProvider()
	w := &iamServiceWrapper{provider: provider}
	const tenantID = "tenant-register-fields"
	ctx := tenantctx.WithTenant(context.Background(), tenantID)
	request := func(responseTypes []string) *RegisterAppRequest {
		return &RegisterAppRequest{
			TenantID:       tenantID,
			Name:           "reports",
			RedirectURIs:   []string{"https://app.example.com/callback"},
			GrantTypes:     []string{iam.GrantTypeAuthorizationCode},
			ResponseTypes:  responseTypes,
			ResourcePrefix: "reports/",
		}
	}

	// "code" is also the manager's default, so a dropped field shows only
	// through the refusal of an unsupported value reaching the caller.
	_, err := w.RegisterApp(ctx, request([]string{iam.ResponseTypeCode, "none"}))
	require.ErrorIs(t, err, iam.ErrInvalidResponseType)

	responseTypes := []string{iam.ResponseTypeCode}
	resp, err := w.RegisterApp(ctx, request(responseTypes))
	require.NoError(t, err)
	require.NotNil(t, resp.App)

	stored, err := am.GetAppInTenant(ctx, tenantID, resp.App.ClientID)
	require.NoError(t, err)
	assert.Equal(t, responseTypes, stored.ResponseTypes)
	assert.Equal(t, "reports/", stored.ResourcePrefix)
}

// TestIAMServiceWrapper_RegisterApp_RefusedRequestStoresNothing pins that a
// request the app manager refuses returns its typed error and stores no app,
// even when ResponseTypes and ResourcePrefix are set.
func TestIAMServiceWrapper_RegisterApp_RefusedRequestStoresNothing(t *testing.T) {
	provider, _ := newHappyAppProvider()
	w := &iamServiceWrapper{provider: provider}
	const tenantID = "tenant-register-refused"
	ctx := tenantctx.WithTenant(context.Background(), tenantID)

	_, err := w.RegisterApp(ctx, &RegisterAppRequest{
		TenantID:       tenantID,
		Name:           "reports",
		RedirectURIs:   []string{"https://app.example.com/callback"},
		GrantTypes:     []string{"not-a-grant"},
		ResponseTypes:  []string{iam.ResponseTypeCode},
		ResourcePrefix: "reports/",
	})
	var qbErr *errors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, errors.ErrInvalidInput, qbErr.Code)

	list, err := w.ListApps(ctx, &ListAppsRequest{TenantID: tenantID, Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, list.Apps)
}

// Error paths: invalid input flows through the manager and is propagated.
func TestIAMServiceWrapper_App_BackendErrors(t *testing.T) {
	provider, _ := newHappyAppProvider()
	w := &iamServiceWrapper{provider: provider}
	ctx := tenantctx.WithTenant(context.Background(), "t1")

	t.Run("RegisterApp_InvalidOptions", func(t *testing.T) {
		// Empty name fails AppManager.validateRegisterOptions.
		_, err := w.RegisterApp(ctx, &RegisterAppRequest{
			TenantID:     "t1",
			RedirectURIs: []string{"https://x/cb"},
			GrantTypes:   []string{iam.GrantTypeAuthorizationCode},
		})
		require.Error(t, err)
	})

	t.Run("GetApp_NotFound", func(t *testing.T) {
		_, err := w.GetApp(ctx, &GetAppRequest{ClientID: "missing"})
		require.Error(t, err)
	})

	t.Run("UpdateApp_NotFound", func(t *testing.T) {
		name := "x"
		_, err := w.UpdateApp(ctx, &UpdateAppRequest{ClientID: "missing", Name: &name})
		require.Error(t, err)
	})

	t.Run("DeleteApp_NotFound", func(t *testing.T) {
		_, err := w.DeleteApp(ctx, &DeleteAppRequest{ClientID: "missing"})
		require.Error(t, err)
	})

	t.Run("RotateAppSecret_NotFound", func(t *testing.T) {
		_, err := w.RotateAppSecret(ctx, &RotateAppSecretRequest{ClientID: "missing"})
		require.Error(t, err)
	})
}

// TestIAMServiceWrapper_ValidateAppCredentials proves the verdict follows a
// rotation, every refused pair gives the one answer, and a request the caller
// may not or cannot make is an error instead of a verdict.
func TestIAMServiceWrapper_ValidateAppCredentials(t *testing.T) {
	provider, am := newHappyAppProvider()
	w := &iamServiceWrapper{provider: provider}
	clientID := registerHappyApp(t, w, "tenant-a", "mine")
	foreignID := registerHappyApp(t, w, "tenant-b", "foreign")
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	rotate := func(tenantID, id string) string {
		app, err := am.RotateSecretInTenant(context.Background(), tenantID, id)
		require.NoError(t, err)
		return app.ClientSecret
	}
	replaced := rotate("tenant-a", clientID)
	current, foreign := rotate("tenant-a", clientID), rotate("tenant-b", foreignID)

	for name, tt := range map[string]struct {
		clientID, secret string
		want             bool
	}{
		"current secret":           {clientID, current, true},
		"replaced secret":          {clientID, replaced, false},
		"wrong secret":             {clientID, "sk_guess", false},
		"unknown client":           {"missing", current, false},
		"client of another tenant": {foreignID, foreign, false},
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := w.ValidateAppCredentials(ctx, &ValidateAppCredentialsRequest{ClientID: tt.clientID, ClientSecret: tt.secret})
			require.NoError(t, err)
			assert.Equal(t, &ValidateAppCredentialsResponse{Valid: tt.want}, resp)
		})
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for name, tt := range map[string]struct {
		ctx context.Context
		req ValidateAppCredentialsRequest
	}{
		"no client ID":            {ctx, ValidateAppCredentialsRequest{ClientSecret: current}},
		"no client secret":        {ctx, ValidateAppCredentialsRequest{ClientID: clientID}},
		"no caller tenant":        {context.Background(), ValidateAppCredentialsRequest{TenantID: "tenant-a", ClientID: clientID, ClientSecret: current}},
		"another tenant is named": {ctx, ValidateAppCredentialsRequest{TenantID: "tenant-b", ClientID: foreignID, ClientSecret: foreign}},
		"canceled":                {canceled, ValidateAppCredentialsRequest{ClientID: clientID, ClientSecret: current}},
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := w.ValidateAppCredentials(tt.ctx, &tt.req)
			require.Error(t, err)
			assert.Nil(t, resp)
		})
	}
}

// TestIAMServiceWrapper_AppVerbsStayInCallerTenant proves the service-layer
// app verbs (served to MCP, QUIC and the embedded transport) look the client
// up inside the caller's tenant: another tenant's client id answers
// not-found and leaves that app untouched, and a context with no tenant is
// refused before any lookup.
func TestIAMServiceWrapper_AppVerbsStayInCallerTenant(t *testing.T) {
	provider, _ := newHappyAppProvider()
	w := &iamServiceWrapper{provider: provider}
	clientID := registerHappyApp(t, w, "tenant-b", "victim")
	attacker := tenantctx.WithTenant(context.Background(), "tenant-a")
	owner := tenantctx.WithTenant(context.Background(), "tenant-b")
	name := "hijacked"

	t.Run("CrossTenantIsNotFound", func(t *testing.T) {
		_, err := w.GetApp(attacker, &GetAppRequest{ClientID: clientID})
		assert.True(t, errors.IsNotFound(err), "GetApp: %v", err)
		_, err = w.UpdateApp(attacker, &UpdateAppRequest{ClientID: clientID, Name: &name})
		assert.True(t, errors.IsNotFound(err), "UpdateApp: %v", err)
		_, err = w.RotateAppSecret(attacker, &RotateAppSecretRequest{ClientID: clientID})
		assert.True(t, errors.IsNotFound(err), "RotateAppSecret: %v", err)
		_, err = w.DeleteApp(attacker, &DeleteAppRequest{ClientID: clientID})
		assert.True(t, errors.IsNotFound(err), "DeleteApp: %v", err)
	})

	t.Run("NamingAnotherTenantIsRefused", func(t *testing.T) {
		_, err := w.RegisterApp(attacker, &RegisterAppRequest{
			TenantID:     "tenant-b",
			Name:         "planted",
			RedirectURIs: []string{"https://planted.example.com/callback"},
		})
		var crossTenant *tenantctx.CrossTenantError
		assert.ErrorAs(t, err, &crossTenant, "RegisterApp")
		_, err = w.ListApps(attacker, &ListAppsRequest{TenantID: "tenant-b"})
		assert.ErrorAs(t, err, &crossTenant, "ListApps")
	})

	t.Run("NoCallerTenantIsRefused", func(t *testing.T) {
		_, err := w.GetApp(context.Background(), &GetAppRequest{ClientID: clientID})
		require.Error(t, err)
		assert.False(t, errors.IsNotFound(err), "a missing caller tenant must not reach the lookup: %v", err)
		_, err = w.ListApps(context.Background(), &ListAppsRequest{TenantID: "tenant-b"})
		require.Error(t, err)
	})

	t.Run("OwnerSucceeds", func(t *testing.T) {
		listed, err := w.ListApps(owner, &ListAppsRequest{TenantID: "tenant-b"})
		require.NoError(t, err)
		assert.Len(t, listed.Apps, 1, "a refused cross-tenant register must not plant an app")
		resp, err := w.GetApp(owner, &GetAppRequest{ClientID: clientID})
		require.NoError(t, err)
		assert.Equal(t, "victim", resp.App.Name, "a refused cross-tenant update must not rename the app")
		_, err = w.RotateAppSecret(owner, &RotateAppSecretRequest{ClientID: clientID})
		require.NoError(t, err)
		_, err = w.DeleteApp(owner, &DeleteAppRequest{ClientID: clientID})
		require.NoError(t, err)
	})
}

// TestIAMServiceWrapper_RegisterApp_TokenEndpointAuthMethod proves the
// wrapper hands the method to the manager: it is stored when given, defaults
// to client_secret_basic when absent, and an unsupported one is refused with
// the manager's typed error (#1473).
func TestIAMServiceWrapper_RegisterApp_TokenEndpointAuthMethod(t *testing.T) {
	provider, _ := newHappyAppProvider()
	w := &iamServiceWrapper{provider: provider}
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	register := func(method string) (*RegisterAppResponse, error) {
		return w.RegisterApp(ctx, &RegisterAppRequest{
			TenantID:                "tenant-a",
			Name:                    "svc",
			GrantTypes:              []string{iam.GrantTypeClientCredentials},
			TokenEndpointAuthMethod: method,
		})
	}

	for method, want := range map[string]string{
		iam.AuthMethodClientSecretPost: iam.AuthMethodClientSecretPost,
		"":                             iam.AuthMethodClientSecretBasic,
	} {
		resp, err := register(method)
		require.NoError(t, err)
		got, err := w.GetApp(ctx, &GetAppRequest{ClientID: resp.App.ClientID})
		require.NoError(t, err)
		assert.Equal(t, want, got.App.TokenEndpointAuthMethod, "registered with %q", method)
	}

	_, err := register("client_secret_magic")
	assert.ErrorIs(t, err, iam.ErrInvalidTokenEndpointAuthMethod)
}

func TestIAMServiceWrapper_PolicyLifecycle_HappyPath(t *testing.T) {
	provider, _ := newHappyPolicyProvider()
	w := &iamServiceWrapper{provider: provider}
	ctx := context.Background()
	const tenantID = "tenant-policies"

	policy := happyPolicy(tenantID, "read-policy")

	t.Run("CreatePolicy", func(t *testing.T) {
		resp, err := w.CreatePolicy(ctx, &CreatePolicyRequest{TenantID: tenantID, Policy: policy})
		require.NoError(t, err)
		require.NotNil(t, resp.Policy)
		assert.Equal(t, "read-policy", resp.Policy.Metadata.Name)
	})

	t.Run("GetPolicy", func(t *testing.T) {
		resp, err := w.GetPolicy(ctx, &GetPolicyRequest{TenantID: tenantID, Name: "read-policy"})
		require.NoError(t, err)
		require.NotNil(t, resp.Policy)
		assert.Equal(t, "read-policy", resp.Policy.Metadata.Name)
	})

	t.Run("UpdatePolicy", func(t *testing.T) {
		updated := happyPolicy(tenantID, "read-policy")
		updated.Metadata.Description = "updated description"
		resp, err := w.UpdatePolicy(ctx, &UpdatePolicyRequest{
			TenantID: tenantID,
			Name:     "read-policy",
			Policy:   updated,
		})
		require.NoError(t, err)
		require.NotNil(t, resp.Policy)
		assert.Equal(t, "updated description", resp.Policy.Metadata.Description)
	})

	t.Run("ListPolicies", func(t *testing.T) {
		resp, err := w.ListPolicies(ctx, &ListPoliciesRequest{TenantID: tenantID, Limit: 10})
		require.NoError(t, err)
		assert.GreaterOrEqual(t, resp.TotalCount, int64(1))
	})

	t.Run("ValidatePolicy_Valid", func(t *testing.T) {
		resp, err := w.ValidatePolicy(ctx, &ValidatePolicyRequest{Policy: happyPolicy(tenantID, "v")})
		require.NoError(t, err)
		assert.True(t, resp.Valid)
		assert.Empty(t, resp.Errors)
	})

	t.Run("ValidatePolicy_Invalid", func(t *testing.T) {
		// Missing rules => Policy.Validate fails; wrapper reports invalid.
		bad := happyPolicy(tenantID, "bad")
		bad.Spec.Rules = nil
		resp, err := w.ValidatePolicy(ctx, &ValidatePolicyRequest{Policy: bad})
		require.NoError(t, err)
		assert.False(t, resp.Valid)
		assert.NotEmpty(t, resp.Errors)
	})

	t.Run("ValidatePolicy_NilPolicyWithName", func(t *testing.T) {
		// A name with no policy reports the engine's nil-policy failure.
		resp, err := w.ValidatePolicy(ctx, &ValidatePolicyRequest{Name: "v"})
		require.NoError(t, err)
		assert.False(t, resp.Valid)
		require.Len(t, resp.Errors, 1)
		assert.Contains(t, resp.Errors[0], "policy is nil")
	})

	t.Run("ValidatePolicy_Name", func(t *testing.T) {
		tests := []struct {
			name      string
			reqName   string
			wantValid bool
		}{
			{name: "match", reqName: "v", wantValid: true},
			{name: "mismatch", reqName: "other", wantValid: false},
			{name: "empty", reqName: "", wantValid: true},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				resp, err := w.ValidatePolicy(ctx, &ValidatePolicyRequest{
					Policy: happyPolicy(tenantID, "v"),
					Name:   tt.reqName,
				})
				require.NoError(t, err)
				assert.Equal(t, tt.wantValid, resp.Valid)
				if !tt.wantValid {
					require.Len(t, resp.Errors, 1)
					assert.Contains(t, resp.Errors[0], tt.reqName)
				}
			})
		}
	})

	t.Run("TestPolicy", func(t *testing.T) {
		resp, err := w.TestPolicy(ctx, &TestPolicyRequest{
			Check: &iam.CheckRequest{
				Subject:  iam.Subject{ID: "u1", TenantID: tenantID},
				Action:   "read",
				Resource: "/test/object",
			},
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	t.Run("DeletePolicy", func(t *testing.T) {
		resp, err := w.DeletePolicy(ctx, &DeletePolicyRequest{TenantID: tenantID, Name: "read-policy"})
		require.NoError(t, err)
		assert.True(t, resp.Deleted)
	})
}

func TestIAMServiceWrapper_Policy_BackendErrors(t *testing.T) {
	provider, _ := newHappyPolicyProvider()
	w := &iamServiceWrapper{provider: provider}
	ctx := context.Background()

	t.Run("GetPolicy_NotFound", func(t *testing.T) {
		_, err := w.GetPolicy(ctx, &GetPolicyRequest{TenantID: "t1", Name: "missing"})
		require.Error(t, err)
	})

	t.Run("DeletePolicy_NotFound", func(t *testing.T) {
		_, err := w.DeletePolicy(ctx, &DeletePolicyRequest{TenantID: "t1", Name: "missing"})
		require.Error(t, err)
	})
}
