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
	"testing"

	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// errRoleAssignNotGranted is the refusal roleAssignAuthorizer returns.
var errRoleAssignNotGranted = errors.New("roles:assign not granted")

// roleAssignAuthorizer grants roles:assign to the subjects it names and
// every other permission to everyone, so a test isolates the one check.
type roleAssignAuthorizer struct {
	granted map[string]bool
}

func (a roleAssignAuthorizer) Authorize(ctx context.Context, subject *iam.Subject, resource, action string) error {
	if resource == adminResourceRoles && action == adminActionAssign && !a.granted[subject.ID] {
		return errRoleAssignNotGranted
	}
	if resource == adminResourceRoles && action == adminActionAssign {
		if tenant, ok := tenantctx.Lookup(ctx); !ok || tenant != subject.TenantID {
			return errRoleAssignNotGranted
		}
	}
	return nil
}

// mockQuicBaaSForIAMWithPolicy adds a policy engine to the IAM test service.
type mockQuicBaaSForIAMWithPolicy struct {
	*mockQuicBaaSForIAM
	policy *iam.PolicyEngine
}

func (m *mockQuicBaaSForIAMWithPolicy) GetPolicyEngine(context.Context) (*iam.PolicyEngine, error) {
	return m.policy, nil
}

// createUserWithRoles creates a user in t-1 through the embedded handler,
// carrying a real role when withRoles is set.
func createUserWithRoles(t *testing.T, ctx context.Context, svc service.QuicBaaS, store *iam.IdentityStore, email string, withRoles bool) error {
	t.Helper()
	var roles []string
	if withRoles {
		role, err := store.CreateRole(context.Background(), "t-1", iam.CreateRoleOptions{Name: "auditor-" + email})
		if err != nil {
			t.Fatalf("CreateRole failed: %v", err)
		}
		roles = []string{role.ID}
	}
	_, err := handleIAMUserCreate(ctx, svc, &embeddedCreateUserEnvelope{
		TenantID: "t-1",
		Request: &iamsdk.CreateUserRequest{
			Username: "u" + email[:3],
			Email:    email,
			Roles:    roles,
		},
	})
	return err
}

// TestHandleIAMUserCreate_RolesRequireRolesAssign proves a user create that
// carries roles needs roles:assign from a bound caller, as on REST, gRPC
// and MCP (go-quicbaas#2068), while an unbound context stays the host
// process calling its own service.
func TestHandleIAMUserCreate_RolesRequireRolesAssign(t *testing.T) {
	base, store := newIAMTestService()
	svc := &mockQuicBaaSForIAMWithPolicy{
		mockQuicBaaSForIAM: base,
		policy: iam.NewPolicyEngine(iam.PolicyEngineOptions{
			RBACAuthorizer: roleAssignAuthorizer{granted: map[string]bool{"assigner": true}},
		}),
	}
	bound := func(id string) context.Context {
		return auth.SubjectIntoContext(context.Background(), interfaces.Subject{ID: id, TenantID: "t-1"})
	}

	tests := []struct {
		name      string
		ctx       context.Context
		email     string
		withRoles bool
		denied    bool
		noRole    bool
	}{
		{"bound caller without roles:assign is refused", bound("plain"), "den@example.com", true, true, false},
		{"bound caller with roles:assign is allowed", bound("assigner"), "all@example.com", true, false, false},
		{"create without roles skips the check and is refused for the missing role", bound("plain"), "nor@example.com", false, false, true},
		{"unbound host context is unrestricted", context.Background(), "hst@example.com", true, false, false},
		{"bound caller of another tenant is refused", auth.SubjectIntoContext(context.Background(), interfaces.Subject{ID: "assigner", TenantID: "t-2"}), "oth@example.com", true, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := createUserWithRoles(t, tc.ctx, svc, store, tc.email, tc.withRoles)
			if tc.noRole {
				var noRole *iam.NoNamedRoleError
				if !errors.As(err, &noRole) {
					t.Fatalf("expected *iam.NoNamedRoleError, got %T: %v", err, err)
				}
				if _, lookupErr := store.GetUserByEmail(context.Background(), "t-1", tc.email); lookupErr == nil {
					t.Error("a refused create must not write the user")
				}
				return
			}
			if !tc.denied {
				if err != nil {
					t.Fatalf("expected the create to succeed, got %v", err)
				}
				return
			}
			var denied *PermissionDeniedError
			if !errors.As(err, &denied) {
				t.Fatalf("expected *PermissionDeniedError, got %T: %v", err, err)
			}
			if _, lookupErr := store.GetUserByEmail(context.Background(), "t-1", tc.email); lookupErr == nil {
				t.Error("a refused create must not write the user")
			}
		})
	}
}

// TestHandleIAMUserCreate_MetadataRequiresRolesAssign covers a create that
// supplies metadata but no roles: the metadata becomes the user's ABAC
// attributes, so a bound caller needs roles:assign, as on gRPC.
func TestHandleIAMUserCreate_MetadataRequiresRolesAssign(t *testing.T) {
	base, store := newIAMTestService()
	svc := &mockQuicBaaSForIAMWithPolicy{
		mockQuicBaaSForIAM: base,
		policy: iam.NewPolicyEngine(iam.PolicyEngineOptions{
			RBACAuthorizer: roleAssignAuthorizer{granted: map[string]bool{"assigner": true}},
		}),
	}
	create := func(subjectID, email string, roles ...string) error {
		ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{ID: subjectID, TenantID: "t-1"})
		_, err := handleIAMUserCreate(ctx, svc, &embeddedCreateUserEnvelope{
			TenantID: "t-1",
			Request: &iamsdk.CreateUserRequest{
				Username: "u" + email[:3],
				Email:    email,
				Metadata: map[string]string{"clearance": "top-secret"},
				Roles:    roles,
			},
		})
		return err
	}

	err := create("plain", "mdd@example.com")
	var denied *PermissionDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("expected *PermissionDeniedError, got %T: %v", err, err)
	}
	if _, lookupErr := store.GetUserByEmail(context.Background(), "t-1", "mdd@example.com"); lookupErr == nil {
		t.Error("a refused create must not write the user")
	}

	if err := create("assigner", "mda@example.com", memberRoles(t, store)...); err != nil {
		t.Fatalf("expected the create to succeed with roles:assign, got %v", err)
	}
	if _, lookupErr := store.GetUserByEmail(context.Background(), "t-1", "mda@example.com"); lookupErr != nil {
		t.Errorf("an allowed create must write the user: %v", lookupErr)
	}
}

// attributeDenyAuthorizer stands for qrdb's RBAC decision decorated with
// ABAC: roles:assign is granted by role, but a deny policy selected by the
// subject attribute clearance=revoked overrides it.
type attributeDenyAuthorizer struct{}

func (attributeDenyAuthorizer) Authorize(_ context.Context, subject *iam.Subject, resource, action string) error {
	if v, ok := subject.Attributes["clearance"]; ok && v == "revoked" {
		return errRoleAssignNotGranted
	}
	if resource == adminResourceRoles && action == adminActionAssign {
		for _, role := range subject.Roles {
			if role == "assigner" {
				return nil
			}
		}
	}
	return errRoleAssignNotGranted
}

// TestRequireSubjectPermission_AttributeDenyMatchesEmbeddedCaller covers the
// PDP subject an embedded caller is checked as: it carries the caller's
// attributes, so an attribute-selected deny policy refuses a caller whose
// role alone would allow roles:assign.
func TestRequireSubjectPermission_AttributeDenyMatchesEmbeddedCaller(t *testing.T) {
	base, _ := newIAMTestService()
	svc := &mockQuicBaaSForIAMWithPolicy{
		mockQuicBaaSForIAM: base,
		policy:             iam.NewPolicyEngine(iam.PolicyEngineOptions{RBACAuthorizer: attributeDenyAuthorizer{}}),
	}
	check := func(attrs map[string]interface{}) error {
		ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
			ID: "caller", TenantID: "t-1", Roles: []string{"assigner"}, Attributes: attrs,
		})
		return requireSubjectPermission(ctx, svc, "quicbaas.IAM.User", "Create", adminResourceRoles, adminActionAssign)
	}

	if err := check(nil); err != nil {
		t.Fatalf("the role grants roles:assign without the attribute, got %v", err)
	}
	err := check(map[string]interface{}{"clearance": "revoked"})
	var denied *PermissionDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("an attribute-selected deny must refuse the caller, got %T: %v", err, err)
	}
}

// TestHandleIAMUserCreate_RolesFailClosedWithoutPolicyEngine proves a bound
// caller's create with roles is refused, not allowed, when no policy engine
// is wired to decide roles:assign.
func TestHandleIAMUserCreate_RolesFailClosedWithoutPolicyEngine(t *testing.T) {
	svc, store := newIAMTestService()
	ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{ID: "assigner", TenantID: "t-1"})

	err := createUserWithRoles(t, ctx, svc, store, "fcl@example.com", true)
	var denied *PermissionDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("expected *PermissionDeniedError (fail closed), got %T: %v", err, err)
	}
}
