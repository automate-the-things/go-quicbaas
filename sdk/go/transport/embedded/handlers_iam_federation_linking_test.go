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

package embedded

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// linkingRoleAuthorizer grants federation_linking:manage to the admin role only.
type linkingRoleAuthorizer struct{}

func (linkingRoleAuthorizer) Authorize(_ context.Context, s *iam.Subject, resource, action string) error {
	if resource == federationLinkingResource && action == federationLinkingAction &&
		s != nil && slices.Contains(s.Roles, "admin") {
		return nil
	}
	return errors.New("denied")
}

// federationPolicyMock serves a federation manager and a policy engine.
type federationPolicyMock struct {
	*mockQuicBaaS
	mgr    iam.FederationManager
	policy *iam.PolicyEngine
}

func (m *federationPolicyMock) GetFederationManager(_ context.Context) (iam.FederationManager, error) {
	return m.mgr, nil
}

func (m *federationPolicyMock) GetPolicyEngine(_ context.Context) (*iam.PolicyEngine, error) {
	return m.policy, nil
}

func newFederationPolicyMock() (*federationPolicyMock, *iamFederationStore) {
	store := newIAMFederationStore()
	return &federationPolicyMock{
		mockQuicBaaS: &mockQuicBaaS{},
		mgr:          store,
		policy:       iam.NewPolicyEngine(iam.PolicyEngineOptions{RBACAuthorizer: linkingRoleAuthorizer{}}),
	}, store
}

func linkingSubject(roles ...string) context.Context {
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	return auth.SubjectIntoContext(ctx, interfaces.Subject{ID: "caller", TenantID: "tenant-a", Roles: roles})
}

func TestEmbeddedFederationLinkingNeedsPermission(t *testing.T) {
	enable := true

	t.Run("create by non-admin is refused", func(t *testing.T) {
		svc, store := newFederationPolicyMock()
		_, err := handleIAMFederationCreateProvider(linkingSubject("viewer"), svc, &cli.CreateProviderOptions{
			TenantID: "tenant-a", ProviderID: "p1", Name: "corp", Type: "oidc", AllowLinking: true,
		})
		var denied *PermissionDeniedError
		require.ErrorAs(t, err, &denied)
		assert.Zero(t, store.calls, "nothing reaches the store")
	})

	t.Run("update by non-admin is refused", func(t *testing.T) {
		svc, store := newFederationPolicyMock()
		store.providers["tenant-a/p1"] = &iam.ExternalProvider{ID: "p1", TenantID: "tenant-a", Name: "corp", Type: "oidc"}
		_, err := handleIAMFederationUpdateProvider(linkingSubject("viewer"), svc, &cli.UpdateProviderOptions{
			TenantID: "tenant-a", ProviderID: "p1", AllowLinking: &enable,
		})
		var denied *PermissionDeniedError
		require.ErrorAs(t, err, &denied)
		assert.False(t, store.providers["tenant-a/p1"].AllowLinking)
	})

	t.Run("create without linking needs no extra permission", func(t *testing.T) {
		svc, store := newFederationPolicyMock()
		_, err := handleIAMFederationCreateProvider(linkingSubject("viewer"), svc, &cli.CreateProviderOptions{
			TenantID: "tenant-a", ProviderID: "p1", Name: "corp", Type: "oidc",
		})
		require.NoError(t, err)
		assert.False(t, store.providers["tenant-a/p1"].AllowLinking)
	})

	t.Run("admin may enable linking", func(t *testing.T) {
		svc, store := newFederationPolicyMock()
		_, err := handleIAMFederationCreateProvider(linkingSubject("admin"), svc, &cli.CreateProviderOptions{
			TenantID: "tenant-a", ProviderID: "p1", Name: "corp", Type: "oidc", AllowLinking: true,
		})
		require.NoError(t, err)
		assert.True(t, store.providers["tenant-a/p1"].AllowLinking)

		store.providers["tenant-a/p2"] = &iam.ExternalProvider{ID: "p2", TenantID: "tenant-a", Name: "corp2", Type: "oidc"}
		_, err = handleIAMFederationUpdateProvider(linkingSubject("admin"), svc, &cli.UpdateProviderOptions{
			TenantID: "tenant-a", ProviderID: "p2", AllowLinking: &enable,
		})
		require.NoError(t, err)
		assert.True(t, store.providers["tenant-a/p2"].AllowLinking)
	})

	t.Run("subjectless call is refused", func(t *testing.T) {
		svc, store := newFederationPolicyMock()
		ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
		_, err := handleIAMFederationCreateProvider(ctx, svc, &cli.CreateProviderOptions{
			TenantID: "tenant-a", ProviderID: "p1", Name: "corp", Type: "oidc", AllowLinking: true,
			AllowedEmailDomains: []string{"acme.com"},
		})
		var denied *PermissionDeniedError
		require.ErrorAs(t, err, &denied)
		assert.Zero(t, store.calls, "nothing reaches the store")

		store.providers["tenant-a/p2"] = &iam.ExternalProvider{
			ID: "p2", TenantID: "tenant-a", Name: "corp2", Type: "oidc",
			AllowLinking: true, AllowedEmailDomains: []string{"acme.com"},
		}
		_, err = handleIAMFederationUpdateProvider(ctx, svc, &cli.UpdateProviderOptions{
			TenantID: "tenant-a", ProviderID: "p2", AllowedEmailDomains: []string{"evil.example"},
		})
		require.ErrorAs(t, err, &denied)
		stored := *store.providers["tenant-a/p2"]
		assert.Equal(t, []string{"acme.com"}, stored.AllowedEmailDomains)
	})

	t.Run("identity source change on a linking provider needs the permission", func(t *testing.T) {
		linking := func() *iam.ExternalProvider {
			return &iam.ExternalProvider{
				ID: "p1", TenantID: "tenant-a", Name: "corp", Type: "oidc",
				IssuerURL: "https://idp.acme.com", AllowLinking: true,
				AllowedEmailDomains: []string{"acme.com"},
			}
		}
		issuer := "https://evil.example"

		svc, store := newFederationPolicyMock()
		store.providers["tenant-a/p1"] = linking()
		_, err := handleIAMFederationUpdateProvider(linkingSubject("viewer"), svc, &cli.UpdateProviderOptions{
			TenantID: "tenant-a", ProviderID: "p1", IssuerURL: &issuer,
		})
		var denied *PermissionDeniedError
		require.ErrorAs(t, err, &denied)
		stored := *store.providers["tenant-a/p1"]
		assert.Equal(t, "https://idp.acme.com", stored.IssuerURL, "a refused update leaves the issuer")

		svc, store = newFederationPolicyMock()
		store.providers["tenant-a/p1"] = linking()
		_, err = handleIAMFederationUpdateProvider(linkingSubject("admin"), svc, &cli.UpdateProviderOptions{
			TenantID: "tenant-a", ProviderID: "p1", IssuerURL: &issuer,
		})
		require.NoError(t, err)
		stored = *store.providers["tenant-a/p1"]
		assert.Equal(t, issuer, stored.IssuerURL)
	})
}

// linkRoleAuthorizer grants federation:link to the admin role only.
type linkRoleAuthorizer struct{}

func (linkRoleAuthorizer) Authorize(_ context.Context, s *iam.Subject, resource, action string) error {
	if resource == "federation" && action == "link" && s != nil && slices.Contains(s.Roles, "admin") {
		return nil
	}
	return errors.New("denied")
}

// TestEmbeddedLinkIdentityNeedsPermission pins that linking an identity asks
// federation:link of a bound subject, for its own account and for another,
// and that a refused link never reaches the manager.
func TestEmbeddedLinkIdentityNeedsPermission(t *testing.T) {
	const own, another = "30001", "30002"
	engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{RBACAuthorizer: linkRoleAuthorizer{}})
	// as binds a caller of tenant-a whose account is own.
	as := func(role string) context.Context {
		ctx := linkingSubject(role)
		subject, bound := auth.SubjectFromContext(ctx)
		require.True(t, bound)
		subject.ID = own
		return auth.SubjectIntoContext(ctx, subject)
	}

	tests := []struct {
		name    string
		ctx     context.Context
		policy  *iam.PolicyEngine
		userID  string
		allowed bool
	}{
		{"user links own account", as("user"), engine, own, false},
		{"user links another account", as("user"), engine, another, false},
		{"user manager links own account", as("user_manager"), engine, own, false},
		{"user manager links another account", as("user_manager"), engine, another, false},
		{"admin links own account", as("admin"), engine, own, true},
		{"admin links another account", as("admin"), engine, another, true},
		{"bound subject without a policy engine", as("admin"), nil, another, false},
		{"no bound subject", tenantctx.WithTenant(context.Background(), "tenant-a"), engine, another, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mgr := &federationManagerDouble{}
			svc := &federationPolicyMock{mockQuicBaaS: &mockQuicBaaS{}, mgr: mgr, policy: tc.policy}

			_, err := handleIAMIdentityLink(tc.ctx, svc, &cli.LinkIdentityOptions{
				TenantID: "tenant-a", UserID: tc.userID, ProviderID: "okta", AuthCode: "code-1",
			})
			if tc.allowed {
				require.NoError(t, err)
				assert.Equal(t, "code-1", mgr.token, "the link reaches the manager")
				return
			}
			var denied *PermissionDeniedError
			require.ErrorAs(t, err, &denied)
			assert.Equal(t, "LinkIdentity", denied.Method)
			assert.Empty(t, mgr.token, "a refused link must not reach the manager")
		})
	}
}
