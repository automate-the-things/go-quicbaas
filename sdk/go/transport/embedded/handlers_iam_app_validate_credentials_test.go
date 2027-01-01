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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/internal/identityauthz"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/appcredstest"
)

// TestEmbeddedAppClient_ValidateCredentials runs the shared scenario over the
// embedded transport.
func TestEmbeddedAppClient_ValidateCredentials(t *testing.T) {
	t.Parallel()
	fixture := appcredstest.New(t)
	tr, err := New(&mockQuicBaaSForApps{apps: fixture.Apps})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := transport.ContextWithTenant(context.Background(), appcredstest.Tenant)
	fixture.Check(ctx, t, iamsdk.NewAppClient(tr))
}

// errTenantsReadNotGranted is the refusal tenantsReadAuthorizer returns.
var errTenantsReadNotGranted error = &qrdbsdk.PermissionDeniedError{}

// tenantsReadAuthorizer grants tenants:read to "reader" and everything but
// tenants:read to everyone else, so a test isolates the one permission.
type tenantsReadAuthorizer struct{}

func (tenantsReadAuthorizer) Authorize(_ context.Context, subject *iam.Subject, resource, action string) error {
	if (resource == "tenants" && action == "read") != (subject.ID == "reader") {
		return errTenantsReadNotGranted
	}
	return nil
}

// AuthorizeIdentity answers as Authorize does for the identity's subject.
func (a tenantsReadAuthorizer) AuthorizeIdentity(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	return a.Authorize(ctx, &iam.Subject{ID: identity.Subject}, resource, action)
}

// mockQuicBaaSForAppsWithPolicy adds a policy engine to the app test service.
type mockQuicBaaSForAppsWithPolicy struct {
	*mockQuicBaaSForApps
	policy *iam.PolicyEngine
}

func (m *mockQuicBaaSForAppsWithPolicy) GetPolicyEngine(context.Context) (*iam.PolicyEngine, error) {
	return m.policy, nil
}

// decidingAppsService is an app test service that is asked about identities,
// as the service of a running node is. identities decides; a value that is no
// identityauthz.Authorizer cannot.
type decidingAppsService struct {
	*mockQuicBaaSForApps
	identities any
}

func (s *decidingAppsService) AuthorizeIdentity(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	return identityauthz.Ask(ctx, s.identities, identity, resource, action)
}

func (s *decidingAppsService) GetPolicyEngine(context.Context) (*iam.PolicyEngine, error) {
	authorizer, _ := s.identities.(iam.RBACAuthorizer)
	return iam.NewPolicyEngine(iam.PolicyEngineOptions{RBACAuthorizer: authorizer}), nil
}

// TestEmbeddedAppClient_ValidateCredentialsNeedsTenantsRead proves a bound
// caller without tenants:read is refused, and gets no verdict on a valid pair,
// while one with only tenants:read is served, as on REST.
func TestEmbeddedAppClient_ValidateCredentialsNeedsTenantsRead(t *testing.T) {
	t.Parallel()
	fixture := appcredstest.New(t)
	tr, err := New(&mockQuicBaaSForAppsWithPolicy{
		mockQuicBaaSForApps: &mockQuicBaaSForApps{apps: fixture.Apps},
		policy:              iam.NewPolicyEngine(iam.PolicyEngineOptions{RBACAuthorizer: tenantsReadAuthorizer{}}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	check := func(subjectID string) (bool, error) {
		ctx := transport.ContextWithTenant(context.Background(), appcredstest.Tenant)
		ctx = auth.SubjectIntoContext(ctx, interfaces.Subject{ID: subjectID, TenantID: appcredstest.Tenant})
		return iamsdk.NewAppClient(tr).ValidateCredentials(ctx, appcredstest.Tenant, fixture.ClientID(), fixture.ClientSecret())
	}

	valid, err := check("stranger")
	var denied *PermissionDeniedError
	if valid || !errors.As(err, &denied) {
		t.Fatalf("without tenants:read: got %v, %v, want false and a permission refusal", valid, err)
	}
	if valid, err := check("reader"); err != nil || !valid {
		t.Fatalf("with tenants:read: got %v, %v, want true, nil", valid, err)
	}
}

// TestEmbeddedAppClient_ValidateCredentialsIdentityOnlyCaller proves a caller
// that carries only a verified identity, and no subject, needs tenants:read as
// a bound subject does, that a bound subject is not replaced by the identity
// beside it, and that a call with neither, the program that embeds the server,
// is served.
func TestEmbeddedAppClient_ValidateCredentialsIdentityOnlyCaller(t *testing.T) {
	t.Parallel()
	fixture := appcredstest.New(t)
	tr, err := New(&decidingAppsService{
		mockQuicBaaSForApps: &mockQuicBaaSForApps{apps: fixture.Apps},
		identities:          tenantsReadAuthorizer{},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	identified := func(ctx context.Context, subject string) context.Context {
		return qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: subject, TenantID: appcredstest.Tenant})
	}
	named := func() context.Context {
		return transport.ContextWithTenant(context.Background(), appcredstest.Tenant)
	}
	subject := func(id string) context.Context {
		return auth.SubjectIntoContext(named(), interfaces.Subject{ID: id, TenantID: appcredstest.Tenant})
	}

	for _, tt := range []struct {
		name   string
		ctx    context.Context
		served bool
	}{
		{"identity without the grant", identified(context.Background(), "stranger"), false},
		{"identity without the grant, tenant named", identified(named(), "stranger"), false},
		{"identity with the grant", identified(context.Background(), "reader"), true},
		{"subject without the grant beside an identity with it", identified(subject("stranger"), "reader"), false},
		{"subject with the grant beside an identity without it", identified(subject("reader"), "stranger"), true},
		{"neither", named(), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for secret, want := range map[string]bool{fixture.ClientSecret(): true, "sk_guess": false} {
				valid, err := iamsdk.NewAppClient(tr).ValidateCredentials(tt.ctx, appcredstest.Tenant, fixture.ClientID(), secret)
				if tt.served {
					if err != nil || valid != want {
						t.Errorf("got %v, %v, want %v, nil", valid, err, want)
					}
					continue
				}
				var denied *PermissionDeniedError
				if valid || !errors.As(err, &denied) {
					t.Errorf("got %v, %v, want false and a permission refusal", valid, err)
				}
			}
		})
	}
}

// identityAuthorizer decides as the composed node does for the cases below:
// the scope permission grants tenants:read, a suspended caller is denied
// whatever it was granted, and only the fixture's tenant is known.
type identityAuthorizer struct {
	tenantsReadAuthorizer
}

func (identityAuthorizer) AuthorizeIdentity(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	if tenant != appcredstest.Tenant || identity.Attributes["status"] == "suspended" ||
		!slices.Contains(identity.ScopePermissions, resource+":"+action) {
		return errTenantsReadNotGranted
	}
	return nil
}

// subjectOnlyAuthorizer allows every subject and cannot decide for an identity.
type subjectOnlyAuthorizer struct{}

func (subjectOnlyAuthorizer) Authorize(context.Context, *iam.Subject, string, string) error {
	return nil
}

// TestEmbeddedAppClient_ValidateCredentialsAsksWithTheWholeIdentity proves the
// decision for a caller known by its identity alone sees the attributes and the
// scope permissions, in the tenant of the client, and that a caller nobody can
// decide for is refused, as unavailable and not as a denial. A refusal does
// not tell its cause.
func TestEmbeddedAppClient_ValidateCredentialsAsksWithTheWholeIdentity(t *testing.T) {
	t.Parallel()
	fixture := appcredstest.New(t)
	scope := []string{"tenants:read"}

	for _, tt := range []struct {
		name       string
		authorizer any
		identity   *qrdbsdk.Identity
		served     bool
		undecided  bool
	}{
		{"scope permission", identityAuthorizer{},
			&qrdbsdk.Identity{Subject: "svc", TenantID: appcredstest.Tenant, ScopePermissions: scope}, true, false},
		{"no scope permission", identityAuthorizer{},
			&qrdbsdk.Identity{Subject: "svc", TenantID: appcredstest.Tenant}, false, false},
		{"denied by an attribute", identityAuthorizer{},
			&qrdbsdk.Identity{Subject: "svc", TenantID: appcredstest.Tenant, ScopePermissions: scope,
				Attributes: map[string]string{"status": "suspended"}}, false, false},
		{"empty subject", identityAuthorizer{},
			&qrdbsdk.Identity{TenantID: appcredstest.Tenant, ScopePermissions: scope}, false, false},
		{"authorizer that cannot decide for an identity", subjectOnlyAuthorizer{},
			&qrdbsdk.Identity{Subject: "svc", TenantID: appcredstest.Tenant, ScopePermissions: scope}, false, true},
		{"no authorizer", nil,
			&qrdbsdk.Identity{Subject: "svc", TenantID: appcredstest.Tenant, ScopePermissions: scope}, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tr, err := New(&decidingAppsService{
				mockQuicBaaSForApps: &mockQuicBaaSForApps{apps: fixture.Apps},
				identities:          tt.authorizer,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			ctx := qrdbsdk.WithIdentity(transport.ContextWithTenant(context.Background(), appcredstest.Tenant), tt.identity)
			valid, err := iamsdk.NewAppClient(tr).ValidateCredentials(ctx, appcredstest.Tenant, fixture.ClientID(), fixture.ClientSecret())
			if tt.served {
				if err != nil || !valid {
					t.Fatalf("got %v, %v, want true, nil", valid, err)
				}
				return
			}
			var denied *PermissionDeniedError
			if tt.undecided {
				if valid || sdkerrors.Code(err) != sdkerrors.CodeUnavailable || errors.As(err, &denied) {
					t.Fatalf("got %v, %v, want false and an unavailable decision", valid, err)
				}
				return
			}
			if valid || !errors.As(err, &denied) {
				t.Fatalf("got %v, %v, want false and a permission refusal", valid, err)
			}
			if denied.Reason != "identity lacks tenants:read" {
				t.Errorf("the refusal says %q, want only the missing permission", denied.Reason)
			}
		})
	}
}
