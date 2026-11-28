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
	"maps"
	"reflect"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// ProviderLinkChecker reports whether any account is linked through a
// federation provider. *DefaultFederationManager satisfies it.
type ProviderLinkChecker interface {
	HasProviderLinks(ctx context.Context, tenantID, providerID string) (bool, error)
}

// ProviderLinkStorage is the optional link-store capability behind
// ProviderLinkChecker: whether any link in tenantID names providerID.
// MemoryFederationStorage and BackendFederationStorage satisfy it.
type ProviderLinkStorage interface {
	HasLinksForProvider(ctx context.Context, tenantID, providerID string) (bool, error)
}

// ProviderRebindUndecidedError reports that whether a federation provider
// update also takes roles:assign could not be decided. The update is refused.
type ProviderRebindUndecidedError struct {
	ProviderID string
	Reason     string
	Cause      error
}

func (e *ProviderRebindUndecidedError) Error() string {
	msg := "cannot decide the grant a provider update takes"
	if e.ProviderID != "" {
		msg += " for provider " + e.ProviderID
	}
	if e.Reason != "" {
		msg += ": " + e.Reason
	}
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the underlying cause.
func (e *ProviderRebindUndecidedError) Unwrap() error { return e.Cause }

// ProviderGrantsRoles reports whether p hands out role membership or account
// access to the logins it accepts: it provisions users, links logins to
// existing accounts, or grants default roles.
func ProviderGrantsRoles(p *ExternalProvider) bool {
	if p == nil {
		return false
	}
	return p.AutoProvision || p.AllowLinking || len(p.DefaultRoles) > 0
}

// providerRebindExempt names the ExternalProvider fields an update may change
// without rebinding the provider: the display name, the requested scopes and
// the timestamps. ClaimMappings is compared by claimMappingsEqual.
var providerRebindExempt = map[string]bool{
	"Name":          true,
	"Scopes":        true,
	"Created":       true,
	"Updated":       true,
	"ClaimMappings": true,
}

// ProviderUpdateRebinds reports whether updated changes any setting of stored
// that decides which upstream identity a login through the provider resolves
// to, or what that login receives: every ExternalProvider field except the
// display name, the requested scopes and the timestamps. That covers the
// provider type, client credentials, issuer, endpoint and JWKS URLs, the claim
// mappings, whether the provider is enabled, provisioning, account linking,
// default roles and scopes, allowed email domains and the explicit role
// mapping requirement. A field added to ExternalProvider counts as a rebind
// until it is exempted here. Nil and empty collections are equal.
func ProviderUpdateRebinds(stored, updated *ExternalProvider) bool {
	if stored == nil || updated == nil {
		return true
	}
	if !claimMappingsEqual(stored.ClaimMappings, updated.ClaimMappings) {
		return true
	}
	sv, uv := reflect.ValueOf(stored).Elem(), reflect.ValueOf(updated).Elem()
	fields := sv.Type()
	for i := 0; i < fields.NumField(); i++ {
		field := fields.Field(i)
		if providerRebindExempt[field.Name] {
			continue
		}
		if !field.IsExported() || !rebindFieldEqual(sv.Field(i), uv.Field(i)) {
			return true
		}
	}
	return false
}

// rebindFieldEqual is reflect.DeepEqual over two values of one exported field,
// with nil and empty slices and maps equal.
func rebindFieldEqual(a, b reflect.Value) bool {
	if kind := a.Kind(); (kind == reflect.Slice || kind == reflect.Map) && a.Len() == 0 && b.Len() == 0 {
		return true
	}
	return reflect.DeepEqual(a.Interface(), b.Interface())
}

// ProviderUpdateNeedsRoleAssign decides whether replacing stored with updated
// takes roles:assign on top of the provider-update grant. It does when the
// update rebinds the provider (ProviderUpdateRebinds) and the provider either
// grants roles (ProviderGrantsRoles, stored or updated) or already has linked
// accounts: such an update decides which upstream identities reach existing
// accounts and roles.
//
// The decision fails closed. A missing stored or updated provider, or a pair
// naming different providers, is an error; a link lookup that errors is an
// error; and a manager that cannot answer the link question is treated as one
// whose provider has links. Callers refuse the update on any error.
func ProviderUpdateNeedsRoleAssign(ctx context.Context, mgr FederationManager, stored, updated *ExternalProvider) (bool, error) {
	if stored == nil || updated == nil {
		return false, &ProviderRebindUndecidedError{Reason: "stored and updated provider are required"}
	}
	if stored.ID != updated.ID || stored.TenantID != updated.TenantID {
		return false, &ProviderRebindUndecidedError{ProviderID: stored.ID, Reason: "updated provider does not match the stored provider"}
	}
	if !ProviderUpdateRebinds(stored, updated) {
		return false, nil
	}
	if ProviderGrantsRoles(stored) || ProviderGrantsRoles(updated) {
		return true, nil
	}
	checker, ok := mgr.(ProviderLinkChecker)
	if !ok {
		return true, nil
	}
	linked, err := checker.HasProviderLinks(ctx, stored.TenantID, stored.ID)
	if err != nil {
		return false, &ProviderRebindUndecidedError{ProviderID: stored.ID, Reason: "link lookup failed", Cause: err}
	}
	return linked, nil
}

// HasProviderLinks reports whether any account in tenantID is linked through
// providerID. A link store without the ProviderLinkStorage capability reports
// true, so a caller deciding a grant treats the provider as linked.
func (m *DefaultFederationManager) HasProviderLinks(ctx context.Context, tenantID, providerID string) (bool, error) {
	if tenantID == "" || providerID == "" {
		return false, NewIAMError(ErrProviderInvalid, "iam.federation.has_links",
			"tenant ID and provider ID are required", nil)
	}
	links, ok := m.linkStorage.(ProviderLinkStorage)
	if !ok {
		return true, nil
	}
	return links.HasLinksForProvider(ctx, tenantID, providerID)
}

// HasLinksForProvider reports whether any link in tenantID names providerID.
func (m *MemoryFederationStorage) HasLinksForProvider(_ context.Context, tenantID, providerID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, link := range m.links {
		if link.ProviderID == providerID && link.TenantID == tenantID {
			return true, nil
		}
	}
	return false, nil
}

// HasLinksForProvider routes by tenantID and reports whether the tenant's
// external-id index holds a link of providerID. An index entry whose record is
// missing resolves no login and does not count, and neither does the link of a
// provider whose ID extends providerID.
func (s *BackendFederationStorage) HasLinksForProvider(ctx context.Context, tenantID, providerID string) (bool, error) {
	ctx = withTenant(ctx, tenantID)
	entries, err := s.providerLinkIndex(ctx, providerID)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		link, err := s.getRouted(ctx, entry.fullID)
		if err != nil {
			if dberrors.IsNotFound(err) {
				continue
			}
			return false, err
		}
		if link.ProviderID == providerID {
			return true, nil
		}
	}
	return false, nil
}

var (
	_ ProviderLinkChecker = (*DefaultFederationManager)(nil)
	_ ProviderLinkStorage = (*MemoryFederationStorage)(nil)
	_ ProviderLinkStorage = (*BackendFederationStorage)(nil)
)

// claimMappingsEqual compares two claim mappings, treating a nil mapping as
// the empty one and nil and empty collections as equal.
func claimMappingsEqual(a, b *ClaimMappings) bool {
	var za, zb ClaimMappings
	if a != nil {
		za = *a
	}
	if b != nil {
		zb = *b
	}
	return za.Subject == zb.Subject &&
		za.Email == zb.Email &&
		za.Name == zb.Name &&
		za.Groups == zb.Groups &&
		za.Roles == zb.Roles &&
		maps.Equal(za.Attributes, zb.Attributes) &&
		sliceDeepEqual(za.GroupRoleMappings, zb.GroupRoleMappings) &&
		sliceDeepEqual(za.GroupScopeMappings, zb.GroupScopeMappings)
}

// sliceDeepEqual is reflect.DeepEqual with nil and empty slices equal.
func sliceDeepEqual[T any](a, b []T) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}
