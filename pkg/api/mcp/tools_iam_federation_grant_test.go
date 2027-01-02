//go:build mcp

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

package mcp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// grantDecision is one authorization decision a grantRecordingAuthorizer
// was asked for.
type grantDecision struct {
	resource string
	action   string
	tenant   string
}

// grantRecordingAuthorizer records each decision and denies roles:assign
// unless grantRolesAssign is set.
type grantRecordingAuthorizer struct {
	mu               sync.Mutex
	grantRolesAssign bool
	decisions        []grantDecision
}

func (a *grantRecordingAuthorizer) Authorize(ctx context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	a.mu.Lock()
	a.decisions = append(a.decisions, grantDecision{resource: resource, action: action, tenant: tenant})
	a.mu.Unlock()
	if resource == "roles" && action == "assign" && !a.grantRolesAssign {
		return errors.New("roles:assign denied")
	}
	return nil
}

func (a *grantRecordingAuthorizer) made() []grantDecision {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]grantDecision(nil), a.decisions...)
}

// TestExecuteIAMFederationDeleteProvider_LinkedNeedsRolesAssign pins that
// the MCP provider delete, over a real federation manager, binds a caller
// grant decider: a linked provider is deleted only when the node authorizer
// grants the authenticated caller roles:assign in the target tenant, and an
// unlinked provider asks for nothing more.
func TestExecuteIAMFederationDeleteProvider_LinkedNeedsRolesAssign(t *testing.T) {
	cases := []struct {
		name       string
		linked     bool
		authz      *grantRecordingAuthorizer
		noIdentity bool
		allowed    bool
	}{
		{name: "linked with grant", linked: true, authz: &grantRecordingAuthorizer{grantRolesAssign: true}, allowed: true},
		{name: "linked and denied", linked: true, authz: &grantRecordingAuthorizer{}},
		{name: "linked with a nil authorizer", linked: true},
		{name: "linked with no identity", linked: true, authz: &grantRecordingAuthorizer{grantRolesAssign: true}, noIdentity: true},
		{name: "unlinked", authz: &grantRecordingAuthorizer{}, allowed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			providers := iam.NewMemoryProviderStorage()
			links := iam.NewMemoryFederationStorage()
			mgr, err := iam.NewFederationManager(
				iam.WithProviderStorage(providers),
				iam.WithLinkStorage(links),
				iam.WithStateStorage(iam.NewMemoryStateStorage()),
				iam.WithFederationIdentityStore(iam.NewIdentityStore(iam.IdentityStoreOptions{})),
			)
			require.NoError(t, err)
			setup := context.Background()
			require.NoError(t, providers.CreateProvider(setup, &iam.ExternalProvider{
				ID:        "prov_idp",
				TenantID:  "tenant123",
				Name:      "idp",
				Type:      iam.ProviderTypeOIDC,
				Enabled:   true,
				ClientID:  "client",
				IssuerURL: "https://idp.example.com",
			}))
			if tc.linked {
				require.NoError(t, links.CreateLink(setup, &iam.FederatedIdentity{
					ID: "link-1", UserID: 501, TenantID: "tenant123", ProviderID: "prov_idp", ExternalID: "ext-1", LastLogin: time.Now(),
				}))
			}

			reg := newFederationRegistry(t, mgr)
			if tc.authz != nil {
				reg.grantAuthorizer = tc.authz
			}
			ctx := context.Background()
			if !tc.noIdentity {
				ctx = qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "admin", TenantID: "tenant123"})
			}
			args := map[string]interface{}{"tenant_id": "tenant123", "provider_id": "prov_idp"}

			_, err = reg.executeIAMFederationDeleteProvider(ctx, args)

			_, getErr := providers.GetProvider(setup, "tenant123", "prov_idp")
			if tc.allowed {
				require.NoError(t, err)
				assert.Error(t, getErr, "an allowed delete removes the provider")
			} else {
				require.Error(t, err)
				assert.NoError(t, getErr, "a refused delete keeps the provider")
			}
			if tc.authz == nil {
				return
			}
			switch {
			case tc.linked && !tc.noIdentity:
				assert.Contains(t, tc.authz.made(), grantDecision{resource: "roles", action: "assign", tenant: "tenant123"})
			default:
				assert.Empty(t, tc.authz.made(), "no decision is made for this delete")
			}
		})
	}
}

func TestExecuteIAMFederationProviderSettingsNeedRolesAssign(t *testing.T) {
	baseArgs := func(extra map[string]interface{}) map[string]interface{} {
		args := map[string]interface{}{
			"tenant_id":  "tenant123",
			"id":         "prov_idp",
			"type":       "oidc",
			"client_id":  "client",
			"issuer_url": "https://idp.example.com",
		}
		for k, v := range extra {
			args[k] = v
		}
		return args
	}
	cases := []struct {
		name        string
		update      bool
		stored      iam.ExternalProvider
		args        map[string]interface{}
		authz       *grantRecordingAuthorizer
		noIdentity  bool
		wantErr     bool
		wantDenied  bool
		wantNoAuthz bool
		wantDecided bool
		check       func(t *testing.T, written *iam.ExternalProvider)
	}{
		{
			name:        "create with auto_provision and denied",
			args:        baseArgs(map[string]interface{}{"auto_provision": true}),
			authz:       &grantRecordingAuthorizer{},
			wantErr:     true,
			wantDenied:  true,
			wantDecided: true,
		},
		{
			name:        "create with default_roles and a nil authorizer",
			args:        baseArgs(map[string]interface{}{"default_roles": []interface{}{"admin"}}),
			wantErr:     true,
			wantNoAuthz: true,
		},
		{
			name:       "create with allow_linking and no identity",
			args:       baseArgs(map[string]interface{}{"allow_linking": true}),
			authz:      &grantRecordingAuthorizer{grantRolesAssign: true},
			noIdentity: true,
			wantErr:    true,
		},
		{
			name:        "create with auto_provision and the grant",
			args:        baseArgs(map[string]interface{}{"auto_provision": true}),
			authz:       &grantRecordingAuthorizer{grantRolesAssign: true},
			wantDecided: true,
		},
		{
			name:  "create without provisioning settings",
			args:  baseArgs(nil),
			authz: &grantRecordingAuthorizer{},
		},
		{
			name:        "update setting allow_linking and denied",
			update:      true,
			args:        baseArgs(map[string]interface{}{"allow_linking": true}),
			authz:       &grantRecordingAuthorizer{},
			wantErr:     true,
			wantDenied:  true,
			wantDecided: true,
		},
		{
			name:        "update setting allow_linking with the grant",
			update:      true,
			args:        baseArgs(map[string]interface{}{"allow_linking": true}),
			authz:       &grantRecordingAuthorizer{grantRolesAssign: true},
			wantDecided: true,
			check: func(t *testing.T, written *iam.ExternalProvider) {
				assert.True(t, written.AllowLinking)
			},
		},
		{
			name:        "update naming default_roles and denied",
			update:      true,
			args:        map[string]interface{}{"tenant_id": "tenant123", "id": "prov_idp", "default_roles": []interface{}{"admin"}},
			authz:       &grantRecordingAuthorizer{},
			wantErr:     true,
			wantDenied:  true,
			wantDecided: true,
		},
		{
			name:        "update naming default_roles with the grant",
			update:      true,
			args:        map[string]interface{}{"tenant_id": "tenant123", "id": "prov_idp", "default_roles": []interface{}{"admin"}},
			authz:       &grantRecordingAuthorizer{grantRolesAssign: true},
			wantDecided: true,
		},
		{
			name:        "update setting auto_provision and denied",
			update:      true,
			args:        map[string]interface{}{"tenant_id": "tenant123", "id": "prov_idp", "auto_provision": true},
			authz:       &grantRecordingAuthorizer{},
			wantErr:     true,
			wantDenied:  true,
			wantDecided: true,
		},
		{
			name:        "update setting auto_provision with the grant",
			update:      true,
			args:        map[string]interface{}{"tenant_id": "tenant123", "id": "prov_idp", "auto_provision": true},
			authz:       &grantRecordingAuthorizer{grantRolesAssign: true},
			wantDecided: true,
			check: func(t *testing.T, written *iam.ExternalProvider) {
				assert.True(t, written.AutoProvision)
			},
		},
		{
			name:   "update turning auto_provision off",
			update: true,
			args:   map[string]interface{}{"tenant_id": "tenant123", "id": "prov_idp", "auto_provision": false},
			authz:  &grantRecordingAuthorizer{},
			check: func(t *testing.T, written *iam.ExternalProvider) {
				assert.False(t, written.AutoProvision)
			},
		},
		{
			name:        "update re-pointing a provisioning provider and denied",
			update:      true,
			stored:      iam.ExternalProvider{AutoProvision: true},
			args:        baseArgs(map[string]interface{}{"client_id": "other"}),
			authz:       &grantRecordingAuthorizer{},
			wantErr:     true,
			wantDenied:  true,
			wantDecided: true,
		},
		{
			name:   "update renaming a provisioning provider",
			update: true,
			stored: iam.ExternalProvider{AutoProvision: true},
			args:   map[string]interface{}{"tenant_id": "tenant123", "id": "prov_idp", "name": "renamed"},
			authz:  &grantRecordingAuthorizer{},
			check: func(t *testing.T, written *iam.ExternalProvider) {
				assert.Equal(t, "renamed", written.Name)
				assert.True(t, written.AutoProvision)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stored := tc.stored
			stored.ID = "prov_idp"
			stored.TenantID = "tenant123"
			stored.Name = "idp"
			stored.Type = iam.ProviderTypeOIDC
			stored.Enabled = true
			stored.ClientID = "client"
			stored.IssuerURL = "https://idp.example.com"

			var written *iam.ExternalProvider
			mgr := &mockFederationManager{
				registerProviderFn: func(_ context.Context, p *iam.ExternalProvider) error {
					written = p
					return nil
				},
				getProviderFn: func(_ context.Context, _, _ string) (*iam.ExternalProvider, error) {
					p := stored
					return &p, nil
				},
				updateProviderFn: func(_ context.Context, p *iam.ExternalProvider) error {
					written = p
					return nil
				},
			}
			reg := newFederationRegistry(t, mgr)
			if tc.authz != nil {
				reg.grantAuthorizer = tc.authz
			}
			ctx := context.Background()
			if !tc.noIdentity {
				ctx = qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "admin", TenantID: "tenant123"})
			}

			var err error
			if tc.update {
				_, err = reg.executeIAMFederationUpdateProvider(ctx, tc.args)
			} else {
				_, err = reg.executeIAMFederationCreateProvider(ctx, tc.args)
			}

			if tc.wantErr {
				require.Error(t, err)
				assert.Nil(t, written, "a refused provider write is not made")
				if tc.wantDenied {
					var denied *CallerGrantDeniedError
					assert.True(t, errors.As(err, &denied), "want *CallerGrantDeniedError, got %T", err)
				}
				if tc.wantNoAuthz {
					var unavailable *CallerGrantAuthorizerUnavailableError
					assert.True(t, errors.As(err, &unavailable), "want *CallerGrantAuthorizerUnavailableError, got %T", err)
				}
			} else {
				require.NoError(t, err)
				require.NotNil(t, written, "an allowed provider write is made")
				if tc.check != nil {
					tc.check(t, written)
				}
			}
			if tc.authz == nil {
				return
			}
			if tc.wantDecided {
				assert.Contains(t, tc.authz.made(), grantDecision{resource: "roles", action: "assign", tenant: "tenant123"})
			} else if !tc.noIdentity {
				assert.Empty(t, tc.authz.made(), "no decision is made for this write")
			}
		})
	}
}
