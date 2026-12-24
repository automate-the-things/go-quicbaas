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

package iam

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// rebindTestProvider is a stored OIDC provider with no role-granting setting.
func rebindTestProvider() *ExternalProvider {
	return &ExternalProvider{
		ID:           "prov-1",
		TenantID:     "tenant-1",
		Name:         "idp",
		Type:         ProviderTypeOIDC,
		Enabled:      true,
		ClientID:     "client",
		ClientSecret: "secret",
		IssuerURL:    "https://idp.example.com",
		AuthURL:      "https://idp.example.com/auth",
		TokenURL:     "https://idp.example.com/token",
		UserInfoURL:  "https://idp.example.com/userinfo",
		Scopes:       []string{"openid"},
		ClaimMappings: &ClaimMappings{
			Subject:           "sub",
			Email:             "email",
			GroupRoleMappings: []GroupRoleMapping{{Group: "admins", RoleID: "role-admin"}},
		},
	}
}

// linkAnswer is a FederationManager that answers the link question with a
// fixed result.
type linkAnswer struct {
	FederationManager
	linked bool
	err    error
}

func (l linkAnswer) HasProviderLinks(context.Context, string, string) (bool, error) {
	return l.linked, l.err
}

// TestProviderUpdateRebinds pins which provider fields decide the upstream
// identity a login resolves to.
func TestProviderUpdateRebinds(t *testing.T) {
	cases := []struct {
		name    string
		edit    func(p *ExternalProvider)
		rebinds bool
	}{
		{"unchanged", func(*ExternalProvider) {}, false},
		{"display name", func(p *ExternalProvider) { p.Name = "renamed" }, false},
		{"scopes", func(p *ExternalProvider) { p.Scopes = []string{"openid", "email"} }, false},
		{"issuer", func(p *ExternalProvider) { p.IssuerURL = "https://other.example.com" }, true},
		{"client id", func(p *ExternalProvider) { p.ClientID = "other" }, true},
		{"client secret", func(p *ExternalProvider) { p.ClientSecret = "other" }, true},
		{"auth url", func(p *ExternalProvider) { p.AuthURL = "https://other.example.com/auth" }, true},
		{"token url", func(p *ExternalProvider) { p.TokenURL = "https://other.example.com/token" }, true},
		{"userinfo url", func(p *ExternalProvider) { p.UserInfoURL = "https://other.example.com/ui" }, true},
		{"jwks url", func(p *ExternalProvider) { p.JWKSURL = "https://other.example.com/jwks" }, true},
		{"type", func(p *ExternalProvider) { p.Type = ProviderTypeOAuth2 }, true},
		{"enabled", func(p *ExternalProvider) { p.Enabled = false }, true},
		{"claim mapping email", func(p *ExternalProvider) {
			cm := *p.ClaimMappings
			cm.Email = "upn"
			p.ClaimMappings = &cm
		}, true},
		{"claim mapping group roles", func(p *ExternalProvider) {
			cm := *p.ClaimMappings
			cm.GroupRoleMappings = nil
			p.ClaimMappings = &cm
		}, true},
		{"timestamps", func(p *ExternalProvider) { p.Updated = time.Now() }, false},
		{"empty default roles", func(p *ExternalProvider) { p.DefaultRoles = []string{} }, false},
		{"auto provision", func(p *ExternalProvider) { p.AutoProvision = true }, true},
		{"allow linking", func(p *ExternalProvider) { p.AllowLinking = true }, true},
		{"default roles", func(p *ExternalProvider) { p.DefaultRoles = []string{"role-user"} }, true},
		{"default scopes", func(p *ExternalProvider) { p.DefaultScopes = []string{"read"} }, true},
		{"allowed email domains", func(p *ExternalProvider) { p.AllowedEmailDomains = []string{"example.com"} }, true},
		{"explicit role mapping", func(p *ExternalProvider) { p.RequireExplicitRoleMapping = true }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stored := rebindTestProvider()
			updated := rebindTestProvider()
			tc.edit(updated)
			assert.Equal(t, tc.rebinds, ProviderUpdateRebinds(stored, updated))
		})
	}

	t.Run("nil and empty claim mappings are equal", func(t *testing.T) {
		stored := rebindTestProvider()
		stored.ClaimMappings = nil
		updated := rebindTestProvider()
		updated.ClaimMappings = &ClaimMappings{Attributes: map[string]string{}}
		assert.False(t, ProviderUpdateRebinds(stored, updated))
	})
}

// TestProviderUpdateNeedsRoleAssign pins when a provider update takes
// roles:assign on top of the update grant.
func TestProviderUpdateNeedsRoleAssign(t *testing.T) {
	ctx := context.Background()
	repoint := func(p *ExternalProvider) { p.IssuerURL = "https://other.example.com" }
	rename := func(p *ExternalProvider) { p.Name = "renamed" }
	remapEmail := func(p *ExternalProvider) {
		cm := *p.ClaimMappings
		cm.Email = "upn"
		p.ClaimMappings = &cm
	}
	flags := map[string]func(p *ExternalProvider){
		"auto_provision": func(p *ExternalProvider) { p.AutoProvision = true },
		"allow_linking":  func(p *ExternalProvider) { p.AllowLinking = true },
		"default_roles":  func(p *ExternalProvider) { p.DefaultRoles = []string{"role-user"} },
	}

	for name, flag := range flags {
		t.Run("stored "+name+", re-point", func(t *testing.T) {
			stored, updated := rebindTestProvider(), rebindTestProvider()
			flag(stored)
			flag(updated)
			repoint(updated)
			needs, err := ProviderUpdateNeedsRoleAssign(ctx, linkAnswer{}, stored, updated)
			require.NoError(t, err)
			assert.True(t, needs)
		})

		t.Run("stored "+name+", claim email remap", func(t *testing.T) {
			stored, updated := rebindTestProvider(), rebindTestProvider()
			flag(stored)
			flag(updated)
			remapEmail(updated)
			needs, err := ProviderUpdateNeedsRoleAssign(ctx, linkAnswer{}, stored, updated)
			require.NoError(t, err)
			assert.True(t, needs)
		})

		t.Run("stored "+name+", display name only", func(t *testing.T) {
			stored, updated := rebindTestProvider(), rebindTestProvider()
			flag(stored)
			flag(updated)
			rename(updated)
			needs, err := ProviderUpdateNeedsRoleAssign(ctx, linkAnswer{err: errors.New("not asked")}, stored, updated)
			require.NoError(t, err)
			assert.False(t, needs)
		})
	}

	t.Run("linked provider, re-point", func(t *testing.T) {
		stored, updated := rebindTestProvider(), rebindTestProvider()
		repoint(updated)
		needs, err := ProviderUpdateNeedsRoleAssign(ctx, linkAnswer{linked: true}, stored, updated)
		require.NoError(t, err)
		assert.True(t, needs)
	})

	t.Run("unlinked provider without settings, re-point", func(t *testing.T) {
		stored, updated := rebindTestProvider(), rebindTestProvider()
		repoint(updated)
		needs, err := ProviderUpdateNeedsRoleAssign(ctx, linkAnswer{}, stored, updated)
		require.NoError(t, err)
		assert.False(t, needs)
	})

	t.Run("link lookup error refuses", func(t *testing.T) {
		stored, updated := rebindTestProvider(), rebindTestProvider()
		repoint(updated)
		_, err := ProviderUpdateNeedsRoleAssign(ctx, linkAnswer{err: errors.New("store down")}, stored, updated)
		var undecided *ProviderRebindUndecidedError
		require.ErrorAs(t, err, &undecided)
	})

	t.Run("manager that cannot answer links needs roles:assign", func(t *testing.T) {
		stored, updated := rebindTestProvider(), rebindTestProvider()
		repoint(updated)
		needs, err := ProviderUpdateNeedsRoleAssign(ctx, nil, stored, updated)
		require.NoError(t, err)
		assert.True(t, needs)
	})

	t.Run("missing stored provider refuses", func(t *testing.T) {
		_, err := ProviderUpdateNeedsRoleAssign(ctx, linkAnswer{}, nil, rebindTestProvider())
		var undecided *ProviderRebindUndecidedError
		require.ErrorAs(t, err, &undecided)
	})

	t.Run("mismatched provider refuses", func(t *testing.T) {
		updated := rebindTestProvider()
		updated.ID = "prov-2"
		_, err := ProviderUpdateNeedsRoleAssign(ctx, linkAnswer{}, rebindTestProvider(), updated)
		var undecided *ProviderRebindUndecidedError
		require.ErrorAs(t, err, &undecided)
	})
}

// TestDefaultFederationManager_HasProviderLinks pins the link question over the
// manager's in-memory link store.
func TestDefaultFederationManager_HasProviderLinks(t *testing.T) {
	manager, _, linkStorage, _, _, _ := setupTestFederationManager(t)
	ctx := context.Background()

	linked, err := manager.HasProviderLinks(ctx, "tenant-1", "prov-1")
	require.NoError(t, err)
	assert.False(t, linked)

	require.NoError(t, linkStorage.CreateLink(ctx, testLink("tenant-1", 501, "link-1", "prov-1", "ext-1")))

	linked, err = manager.HasProviderLinks(ctx, "tenant-1", "prov-1")
	require.NoError(t, err)
	assert.True(t, linked)

	linked, err = manager.HasProviderLinks(ctx, "tenant-2", "prov-1")
	require.NoError(t, err)
	assert.False(t, linked, "a link in another tenant does not count")

	linked, err = manager.HasProviderLinks(ctx, "tenant-1", "prov-2")
	require.NoError(t, err)
	assert.False(t, linked)

	_, err = manager.HasProviderLinks(ctx, "", "prov-1")
	require.Error(t, err)
}

// TestBackendFederationStorage_HasLinksForProvider pins the link question over
// the per-tenant external-id index.
func TestBackendFederationStorage_HasLinksForProvider(t *testing.T) {
	kv := newRoutingTestKV()
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	linked, err := store.HasLinksForProvider(ctx, "acme", "p1")
	require.NoError(t, err)
	assert.False(t, linked)

	require.NoError(t, store.CreateLink(ctx, testLink("acme", 30001, "l1", "p1", "ext-1")))
	require.NoError(t, store.CreateLink(ctx, testLink("acme", 30002, "l2", "p1", "ext-2")))

	linked, err = store.HasLinksForProvider(ctx, "acme", "p1")
	require.NoError(t, err)
	assert.True(t, linked)

	linked, err = store.HasLinksForProvider(ctx, "acme", "p")
	require.NoError(t, err)
	assert.False(t, linked, "a provider ID prefix does not match another provider")
}

// TestUpdateProvider_EvictsIDTokenValidator pins that a provider update or
// delete drops the cached ID-token validator, so the next login builds one
// from the stored issuer and client ID.
func TestUpdateProvider_EvictsIDTokenValidator(t *testing.T) {
	manager, _, _, _, _, _ := setupTestFederationManager(t)
	ctx := context.Background()

	provider := rebindTestProvider()
	require.NoError(t, manager.RegisterProvider(ctx, provider))

	stored, err := manager.GetProvider(ctx, provider.TenantID, provider.ID)
	require.NoError(t, err)
	before, err := manager.idTokenValidator(ctx, stored)
	require.NoError(t, err)
	assert.Equal(t, "https://idp.example.com", before.issuer)

	updated := *stored
	updated.IssuerURL = "https://other.example.com"
	require.NoError(t, manager.UpdateProvider(ctx, &updated))

	_, cached := cachedForProvider(manager, provider.TenantID, provider.ID)
	assert.False(t, cached, "update must evict the cached validator")

	reloaded, err := manager.GetProvider(ctx, provider.TenantID, provider.ID)
	require.NoError(t, err)
	after, err := manager.idTokenValidator(ctx, reloaded)
	require.NoError(t, err)
	assert.Equal(t, "https://other.example.com", after.issuer)

	require.NoError(t, manager.DeleteProvider(ctx, provider.TenantID, provider.ID))
	_, cached = cachedForProvider(manager, provider.TenantID, provider.ID)
	assert.False(t, cached, "delete must evict the cached validator")
}

// cachedForProvider reports whether the OAuth config cache and the ID-token
// validator cache hold any entry for the provider ID in the tenant.
func cachedForProvider(m *DefaultFederationManager, tenantID, providerID string) (oauth, validator bool) {
	prefix := providerCachePrefix(tenantID, providerID)
	m.clientCacheMu.RLock()
	for k := range m.clientCache {
		if strings.HasPrefix(k, prefix) {
			oauth = true
		}
	}
	m.clientCacheMu.RUnlock()
	m.idTokenValidatorsMu.RLock()
	for k := range m.idTokenValidators {
		if strings.HasPrefix(k, prefix) {
			validator = true
		}
	}
	m.idTokenValidatorsMu.RUnlock()
	return oauth, validator
}

func TestProviderCaches_BoundToTenantAndIncarnation(t *testing.T) {
	manager, _, _ := newLinksTestManager(t, NewMemoryFederationStorage())
	ctx := context.Background()
	created := time.Now().Add(-time.Hour)
	mk := func(tenant, client, base string) *ExternalProvider {
		return &ExternalProvider{
			ID: "p", TenantID: tenant, Name: "idp", Type: ProviderTypeOIDC, Enabled: true,
			ClientID: client, ClientSecret: "s1", IssuerURL: base,
			AuthURL: base + "/auth", TokenURL: base + "/token", JWKSURL: base + "/jwks",
			Created: created,
		}
	}
	acme := mk("acme", "acme-client", "https://acme.example.com")
	globex := mk("globex", "globex-client", "https://globex.example.com")

	ac, err := manager.getOAuthConfig(ctx, acme)
	require.NoError(t, err)
	gc, err := manager.getOAuthConfig(ctx, globex)
	require.NoError(t, err)
	assert.Equal(t, "acme-client", ac.ClientID)
	assert.Equal(t, "https://acme.example.com/token", ac.Endpoint.TokenURL)
	assert.Equal(t, "globex-client", gc.ClientID)
	assert.Equal(t, "https://globex.example.com/token", gc.Endpoint.TokenURL)

	av, err := manager.idTokenValidator(ctx, acme)
	require.NoError(t, err)
	gv, err := manager.idTokenValidator(ctx, globex)
	require.NoError(t, err)
	assert.NotSame(t, av, gv)
	assert.Equal(t, "https://acme.example.com", av.issuer)
	assert.Equal(t, "https://globex.example.com", gv.issuer)

	replaced := mk("acme", "acme-client", "https://acme.example.com")
	replaced.Created = created.Add(time.Minute)
	replaced.ClientSecret = "s2"
	rc, err := manager.getOAuthConfig(ctx, replaced)
	require.NoError(t, err)
	assert.Equal(t, "s2", rc.ClientSecret)
}
