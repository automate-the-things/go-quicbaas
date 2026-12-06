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
