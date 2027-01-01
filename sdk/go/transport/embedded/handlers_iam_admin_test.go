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
	"strconv"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// mockQuicBaaSWithAdmin exposes a real *iam.AdminManager through the
// structural seam the embedded dispatch uses.
type mockQuicBaaSWithAdmin struct {
	service.QuicBaaS
	admin *iam.AdminManager
}

func (m *mockQuicBaaSWithAdmin) GetAdminManager(_ context.Context) (*iam.AdminManager, error) {
	return m.admin, nil
}

// Mirrors of the SDK sub-client's unexported transport envelopes: same field
// names, so the reflection-based payload extraction is exercised as it is in
// production.
type embeddedCreateAssignmentEnvelope struct {
	*iamsdk.CreateAdminAssignmentRequest
}

type embeddedAssignmentIDEnvelope struct {
	AssignmentID string
}

type embeddedUpdateAssignmentEnvelope struct {
	AssignmentID string
	Update       *iamsdk.UpdateAdminAssignmentRequest
}

type embeddedListAssignmentsEnvelope struct {
	Filter *iamsdk.ListAdminAssignmentsRequest
}

type embeddedAdminCheckEnvelope struct {
	Check *iamsdk.AdminCheckRequest
}

type embeddedStartImpersonationEnvelope struct {
	Impersonation *iamsdk.ImpersonationRequest
}

type embeddedImpersonationSessionEnvelope struct {
	SessionID string
}

type embeddedListImpersonationsEnvelope struct {
	AdminUserID string
}

// embeddedAllowAllTargetResolver resolves every (tenant, user) pair so handler
// tests can exercise impersonation mechanics; target verification itself
// is pinned in pkg/iam's tenant-scope suite (#357).
type embeddedAllowAllTargetResolver struct{}

func (embeddedAllowAllTargetResolver) GetUser(ctx context.Context, tenantID string, userID uint64) (*iam.User, error) {
	return &iam.User{ID: userID, TenantID: tenantID}, nil
}

// newAdminTestManager builds an AdminManager over in-memory storage. The
// target resolver is not optional: StartImpersonation fails closed without
// one (ErrImpersonationTargetResolverRequired, #357), exactly as the
// production manager built in pkg/server/iam_init.go does.
func newAdminTestManager(t *testing.T) *iam.AdminManager {
	t.Helper()
	mgr, err := iam.NewAdminManager(iam.AdminManagerOptions{
		AdminStorage:         iam.NewMemoryAdminStorage(),
		ImpersonationStorage: iam.NewMemoryImpersonationStorage(),
		AuditLogger:          iam.NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(1000)),
		TargetResolver:       embeddedAllowAllTargetResolver{},
	})
	if err != nil {
		t.Fatalf("NewAdminManager failed: %v", err)
	}
	return mgr
}

func newAdminTestService(t *testing.T) (*mockQuicBaaSWithAdmin, *iam.AdminManager) {
	t.Helper()
	mgr := newAdminTestManager(t)
	return &mockQuicBaaSWithAdmin{admin: mgr}, mgr
}

// TestIAMAdminDispatchRegistered proves the gap in the issue is closed:
// delegated administration is reachable from the embedded transport, under
// both spellings of the impersonation-list method the gRPC handler accepts.
func TestIAMAdminDispatchRegistered(t *testing.T) {
	for _, method := range []string{
		"quicbaas.IAM.Admin/CreateAssignment",
		"quicbaas.IAM.Admin/GetAssignment",
		"quicbaas.IAM.Admin/UpdateAssignment",
		"quicbaas.IAM.Admin/DeleteAssignment",
		"quicbaas.IAM.Admin/ListAssignments",
		"quicbaas.IAM.Admin/CheckPermission",
		"quicbaas.IAM.Admin/StartImpersonation",
		"quicbaas.IAM.Admin/EndImpersonation",
		"quicbaas.IAM.Admin/ListActiveImpersonations",
		"quicbaas.IAM.Admin/GetActiveImpersonations",
	} {
		if _, ok := unaryHandlers[method]; !ok {
			t.Errorf("%s is not registered in the embedded dispatch table", method)
		}
	}
}

func createSuperAdmin(t *testing.T, svc *mockQuicBaaSWithAdmin, userID, tenantID string) *iamsdk.AdminAssignment {
	t.Helper()
	out, err := handleIAMAdminCreateAssignment(tenantctx.WithSystem(context.Background()), svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID:   userID,
			TenantID:  tenantID,
			RoleID:    string(iam.AdminRoleSuperAdmin),
			GrantedBy: "bootstrap",
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCreateAssignment failed: %v", err)
	}
	assignment, ok := out.(*iamsdk.AdminAssignment)
	if !ok {
		t.Fatalf("expected *iam.AdminAssignment, got %T", out)
	}
	return assignment
}

func TestHandleIAMAdminCreateAssignment(t *testing.T) {
	svc, mgr := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())

	expiry := time.Now().Add(24 * time.Hour).UTC()
	out, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID:     "30021",
			TenantID:    "t-1",
			Scope:       iamsdk.AdminScopeTenant,
			ScopeID:     "t-1",
			RoleID:      string(iam.AdminRoleTenantAdmin),
			Permissions: []string{string(iam.PermUserRead)},
			GrantedBy:   "owner",
			ExpiresAt:   expiry,
			Metadata:    map[string]string{"ticket": "OPS-1"},
			Constraints: &iamsdk.AdminConstraints{
				DeniedOperations: []string{string(iam.PermUserDelete)},
				ResourceFilters: []iamsdk.ResourceFilter{
					{Type: "user", Pattern: "user:*"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCreateAssignment failed: %v", err)
	}
	got, ok := out.(*iamsdk.AdminAssignment)
	if !ok {
		t.Fatalf("expected *iam.AdminAssignment, got %T", out)
	}
	if got.AdminID != "30021" {
		t.Errorf("AdminID = %q, want \"admin-1\"", got.AdminID)
	}
	if got.RoleID != string(iam.AdminRoleTenantAdmin) {
		t.Errorf("RoleID = %q, want %q", got.RoleID, iam.AdminRoleTenantAdmin)
	}
	if got.Status != iamsdk.AdminAssignmentStatusActive {
		t.Errorf("Status = %v, want active", got.Status)
	}

	// The persisted record is where a dropped field would show up.
	stored, err := mgr.GetAssignment(tenantctx.WithSystem(ctx), got.ID)
	if err != nil {
		t.Fatalf("GetAssignment failed: %v", err)
	}
	if len(stored.TenantIDs) != 1 || stored.TenantIDs[0] != "t-1" {
		t.Errorf("TenantIDs = %v, want [t-1]", stored.TenantIDs)
	}
	// A tenant-scoped assignment must not report itself as global: that would
	// read as strictly more privilege than the grant carries.
	if got.Scope != iamsdk.AdminScopeTenant || got.ScopeID != "t-1" {
		t.Errorf("Scope = %v, ScopeID = %q; want tenant-scoped on t-1", got.Scope, got.ScopeID)
	}
	if len(stored.Permissions) != 1 || stored.Permissions[0] != iam.PermUserRead {
		t.Errorf("Permissions = %v, want [%s]", stored.Permissions, iam.PermUserRead)
	}
	if len(stored.DeniedPermissions) != 1 || stored.DeniedPermissions[0] != iam.PermUserDelete {
		t.Errorf("DeniedPermissions = %v, want [%s]", stored.DeniedPermissions, iam.PermUserDelete)
	}
	if len(stored.ResourceScopes) != 1 || stored.ResourceScopes[0].ResourcePattern != "user:*" {
		t.Errorf("ResourceScopes = %v, want one user:* scope", stored.ResourceScopes)
	}
	if stored.ExpiresAt == nil || !stored.ExpiresAt.Equal(expiry) {
		t.Errorf("ExpiresAt = %v, want %v", stored.ExpiresAt, expiry)
	}
	if stored.GrantedBy != "owner" {
		t.Errorf("GrantedBy = %q, want \"owner\"", stored.GrantedBy)
	}
}

// A non-tenant scope id is not a tenant id, so it must not become one.
func TestHandleIAMAdminCreateAssignment_NonTenantScopeIDIsNotATenant(t *testing.T) {
	svc, mgr := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())

	out, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID:   "30021",
			TenantID:  "t-1",
			Scope:     iamsdk.AdminScopeProject,
			ScopeID:   "project-42",
			RoleID:    string(iam.AdminRolePolicyAdmin),
			GrantedBy: "owner",
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCreateAssignment failed: %v", err)
	}

	stored, err := mgr.GetAssignment(tenantctx.WithSystem(ctx), out.(*iamsdk.AdminAssignment).ID)
	if err != nil {
		t.Fatalf("GetAssignment failed: %v", err)
	}
	if len(stored.TenantIDs) != 1 || stored.TenantIDs[0] != "t-1" {
		t.Errorf("TenantIDs = %v, want only [t-1]; a project scope id is not a tenant", stored.TenantIDs)
	}
}

func TestHandleIAMAdminCreateAssignment_Errors(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())

	tests := []struct {
		name string
		req  interface{}
	}{
		{name: "request without the payload field", req: struct{ Other string }{}},
		{name: "nil payload", req: &embeddedCreateAssignmentEnvelope{}},
		{
			name: "missing admin role",
			req: &embeddedCreateAssignmentEnvelope{CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
				AdminID: "30021", GrantedBy: "owner",
			}},
		},
		{
			name: "unknown admin role",
			req: &embeddedCreateAssignmentEnvelope{CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
				AdminID: "30021", RoleID: "emperor", GrantedBy: "owner",
			}},
		},
		{
			name: "missing granting principal",
			req: &embeddedCreateAssignmentEnvelope{CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
				AdminID: "30021", RoleID: string(iam.AdminRoleReadOnly),
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := handleIAMAdminCreateAssignment(ctx, svc, tt.req); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestHandleIAMAdminGetAndDeleteAssignment(t *testing.T) {
	svc, mgr := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	created := createSuperAdmin(t, svc, "30021", "t-1")

	out, err := handleIAMAdminGetAssignment(ctx, svc, &embeddedAssignmentIDEnvelope{AssignmentID: created.ID})
	if err != nil {
		t.Fatalf("handleIAMAdminGetAssignment failed: %v", err)
	}
	if got := out.(*iamsdk.AdminAssignment); got.ID != created.ID {
		t.Errorf("ID = %q, want %q", got.ID, created.ID)
	}

	if _, err := handleIAMAdminDeleteAssignment(ctx, svc, &embeddedAssignmentIDEnvelope{AssignmentID: created.ID}); err != nil {
		t.Fatalf("handleIAMAdminDeleteAssignment failed: %v", err)
	}
	if _, err := mgr.GetAssignment(tenantctx.WithSystem(ctx), created.ID); err == nil {
		t.Error("expected the assignment to be gone after delete")
	}
}

func TestHandleIAMAdminGetAssignment_Errors(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())

	if _, err := handleIAMAdminGetAssignment(ctx, svc, struct{ Other string }{}); err == nil {
		t.Error("expected an error for a request with no AssignmentID field")
	}
	if _, err := handleIAMAdminGetAssignment(ctx, svc, &embeddedAssignmentIDEnvelope{AssignmentID: "missing"}); err == nil {
		t.Error("expected an error for an unknown assignment")
	}
	if _, err := handleIAMAdminDeleteAssignment(ctx, svc, struct{ Other string }{}); err == nil {
		t.Error("expected an error for a delete with no AssignmentID field")
	}
}

// The SDK models assignment lifecycle as a status enum; only "active" maps to
// the domain's Active flag.
func TestHandleIAMAdminUpdateAssignment_StatusMapsToActive(t *testing.T) {
	svc, mgr := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	created := createSuperAdmin(t, svc, "30021", "t-1")

	suspended := iamsdk.AdminAssignmentStatusSuspended
	out, err := handleIAMAdminUpdateAssignment(ctx, svc, &embeddedUpdateAssignmentEnvelope{
		AssignmentID: created.ID,
		Update: &iamsdk.UpdateAdminAssignmentRequest{
			Status:      &suspended,
			Permissions: []string{string(iam.PermUserRead)},
			Metadata:    map[string]string{"reason": "offboarding"},
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminUpdateAssignment failed: %v", err)
	}
	if got := out.(*iamsdk.AdminAssignment); got.Status != iamsdk.AdminAssignmentStatusSuspended || got.Active {
		t.Errorf("Status = %v, Active = %v; want suspended and inactive", got.Status, got.Active)
	}

	stored, err := mgr.GetAssignment(tenantctx.WithSystem(ctx), created.ID)
	if err != nil {
		t.Fatalf("GetAssignment failed: %v", err)
	}
	if stored.Active {
		t.Error("expected the stored assignment to be inactive")
	}

	active := iamsdk.AdminAssignmentStatusActive
	if _, err := handleIAMAdminUpdateAssignment(ctx, svc, &embeddedUpdateAssignmentEnvelope{
		AssignmentID: created.ID,
		Update:       &iamsdk.UpdateAdminAssignmentRequest{Status: &active},
	}); err != nil {
		t.Fatalf("re-activating failed: %v", err)
	}
	stored, err = mgr.GetAssignment(tenantctx.WithSystem(ctx), created.ID)
	if err != nil {
		t.Fatalf("GetAssignment failed: %v", err)
	}
	if !stored.Active {
		t.Error("expected the stored assignment to be active again")
	}
}

// updateStoredAssignment applies update to the assignment id names and
// returns what is stored afterwards.
func updateStoredAssignment(t *testing.T, svc *mockQuicBaaSWithAdmin, mgr *iam.AdminManager, id string, update *iamsdk.UpdateAdminAssignmentRequest) *iam.AdminAssignment {
	t.Helper()
	ctx := tenantctx.WithSystem(context.Background())
	if _, err := handleIAMAdminUpdateAssignment(ctx, svc, &embeddedUpdateAssignmentEnvelope{AssignmentID: id, Update: update}); err != nil {
		t.Fatalf("handleIAMAdminUpdateAssignment failed: %v", err)
	}
	stored, err := mgr.GetAssignment(ctx, id)
	if err != nil {
		t.Fatalf("GetAssignment failed: %v", err)
	}
	return stored
}

func TestUpdateAdminAssignment_KeepsActiveAndExpiry(t *testing.T) {
	for _, status := range []iamsdk.AdminAssignmentStatus{
		iamsdk.AdminAssignmentStatusActive, iamsdk.AdminAssignmentStatusSuspended,
	} {
		svc, mgr := newAdminTestService(t)
		id := createSuperAdmin(t, svc, "30021", "t-1").ID
		expiry := time.Now().Add(time.Hour).UTC()
		before := updateStoredAssignment(t, svc, mgr, id, &iamsdk.UpdateAdminAssignmentRequest{Status: &status, ExpiresAt: expiry})

		stored := updateStoredAssignment(t, svc, mgr, id, &iamsdk.UpdateAdminAssignmentRequest{
			Permissions: []string{string(iam.PermUserRead)},
		})
		if want := status == iamsdk.AdminAssignmentStatusActive; before.Active != want || stored.Active != want {
			t.Errorf("status %v: Active = %v then %v, want %v", status, before.Active, stored.Active, want)
		}
		if stored.ExpiresAt == nil || !stored.ExpiresAt.Equal(expiry) {
			t.Errorf("ExpiresAt = %v, want %v", stored.ExpiresAt, expiry)
		}
		if len(stored.TenantIDs) != 1 || stored.TenantIDs[0] != "t-1" {
			t.Errorf("TenantIDs = %v, want [t-1]", stored.TenantIDs)
		}
	}
}

func createTwoTenantAssignment(t *testing.T, svc *mockQuicBaaSWithAdmin, mgr *iam.AdminManager) *iam.AdminAssignment {
	t.Helper()
	ctx := tenantctx.WithSystem(context.Background())
	out, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30021", RoleID: string(iam.AdminRoleTenantAdmin), GrantedBy: "owner",
			TenantID: "context", TenantIDs: []string{"t-1", "t-2"},
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCreateAssignment failed: %v", err)
	}
	stored, err := mgr.GetAssignment(ctx, out.(*iamsdk.AdminAssignment).ID)
	if err != nil {
		t.Fatalf("GetAssignment failed: %v", err)
	}
	return stored
}

func TestUpdateAdminAssignment_NarrowsTenants(t *testing.T) {
	svc, mgr := newAdminTestService(t)
	created := createTwoTenantAssignment(t, svc, mgr)
	if len(created.TenantIDs) != 2 || created.TenantIDs[0] != "t-1" || created.TenantIDs[1] != "t-2" {
		t.Errorf("TenantIDs after create = %v, want [t-1 t-2]", created.TenantIDs)
	}
	stored := updateStoredAssignment(t, svc, mgr, created.ID, &iamsdk.UpdateAdminAssignmentRequest{TenantIDs: []string{"t-2"}})
	if len(stored.TenantIDs) != 1 || stored.TenantIDs[0] != "t-2" {
		t.Errorf("TenantIDs = %v, want [t-2]", stored.TenantIDs)
	}
	// An empty list is not a request for the system scope.
	stored = updateStoredAssignment(t, svc, mgr, created.ID, &iamsdk.UpdateAdminAssignmentRequest{TenantIDs: []string{}})
	if len(stored.TenantIDs) != 1 || stored.TenantIDs[0] != "t-2" {
		t.Errorf("TenantIDs after an empty list = %v, want [t-2]", stored.TenantIDs)
	}
}

// TestAdminAssignment_TenantIDsStayInTheSubjectsTenant: naming tenants grants
// a tenant-scoped subject nothing outside its own tenant.
func TestAdminAssignment_TenantIDsStayInTheSubjectsTenant(t *testing.T) {
	for _, tenants := range [][]string{{"t-2"}, {"t-1", "t-2"}} {
		_, err := adminTenantIDs(&iamsdk.CreateAdminAssignmentRequest{
			TenantIDs: tenants, Scope: iamsdk.AdminScopeTenant, ScopeID: "t-1",
		})
		var denied *PermissionDeniedError
		if !errors.As(err, &denied) {
			t.Errorf("tenants %v with scope_id t-1: err = %v, want *PermissionDeniedError", tenants, err)
		}
	}

	svc, mgr := newAdminTestService(t)
	id := createSuperAdmin(t, svc, "30021", "t-1").ID
	ctx := tenantctx.WithTenant(context.Background(), "t-1")
	if _, err := mgr.UpdateAssignment(ctx, id, iam.UpdateAdminAssignmentOptions{TenantIDs: []string{"t-2"}}); err == nil {
		t.Error("expected a tenant-scoped update to another tenant to be refused")
	}
}

func TestCreateAdminAssignment_KeepsLimits(t *testing.T) {
	svc, mgr := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	expiry := time.Now().Add(time.Hour).UTC()
	constraints := &iamsdk.AdminConstraints{
		DeniedOperations: []string{string(iam.PermUserDelete)},
		ResourceFilters:  []iamsdk.ResourceFilter{{Type: "user", Pattern: "user:eng-*"}},
	}
	assertLimits := func(t *testing.T, a *iam.AdminAssignment) {
		t.Helper()
		if len(a.DeniedPermissions) != 1 || a.DeniedPermissions[0] != iam.PermUserDelete {
			t.Errorf("DeniedPermissions = %v", a.DeniedPermissions)
		}
		if want := (iam.ResourceScope{ResourceType: "user", ResourcePattern: "user:eng-*"}); len(a.ResourceScopes) != 1 || a.ResourceScopes[0] != want {
			t.Errorf("ResourceScopes = %v", a.ResourceScopes)
		}
	}

	out, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30021", RoleID: string(iam.AdminRoleTenantAdmin), GrantedBy: "owner",
			ExpiresAt: expiry, Constraints: constraints,
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCreateAssignment failed: %v", err)
	}
	stored, err := mgr.GetAssignment(ctx, out.(*iamsdk.AdminAssignment).ID)
	if err != nil {
		t.Fatalf("GetAssignment failed: %v", err)
	}
	if stored.ExpiresAt == nil || !stored.ExpiresAt.Equal(expiry) {
		t.Errorf("ExpiresAt = %v, want %v", stored.ExpiresAt, expiry)
	}
	assertLimits(t, stored)

	id := createSuperAdmin(t, svc, "30022", "t-1").ID
	assertLimits(t, updateStoredAssignment(t, svc, mgr, id, &iamsdk.UpdateAdminAssignmentRequest{Constraints: constraints}))
}

// TestAdminAssignment_RefusesUnstoredLimits: a limit the server does not store
// is refused by the SDK client, and an unstored constraint handed to the
// handlers directly is refused there.
func TestAdminAssignment_RefusesUnstoredLimits(t *testing.T) {
	yes := true
	ctx := tenantctx.WithSystem(context.Background())
	admin := iamsdk.NewAdminClient(&Transport{})
	_, createErr := admin.CreateAssignment(ctx, &iamsdk.CreateAdminAssignmentRequest{
		AdminID: "1", RoleID: "tenant_admin", RequiresMFA: true, RequiresApproval: true,
	})
	_, updateErr := admin.UpdateAssignment(ctx, "a1", &iamsdk.UpdateAdminAssignmentRequest{RequiresMFA: &yes})
	for call, err := range map[string]error{"create": createErr, "update": updateErr} {
		if !errors.Is(err, iamsdk.ErrAdminAssignmentFieldNotStored) {
			t.Errorf("%s: err = %v, want ErrAdminAssignmentFieldNotStored", call, err)
		}
	}

	svc, _ := newAdminTestService(t)
	id := createSuperAdmin(t, svc, "30021", "t-1").ID
	unstored := &iamsdk.AdminConstraints{IPAllowlist: []string{"192.0.2.0/24"}}
	_, createErr = handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30022", RoleID: string(iam.AdminRoleReadOnly), GrantedBy: "owner", Constraints: unstored,
		},
	})
	_, updateErr = handleIAMAdminUpdateAssignment(ctx, svc, &embeddedUpdateAssignmentEnvelope{
		AssignmentID: id, Update: &iamsdk.UpdateAdminAssignmentRequest{Constraints: unstored},
	})
	for call, err := range map[string]error{"handler create": createErr, "handler update": updateErr} {
		var refused *InvalidRequestTypeError
		if !errors.As(err, &refused) {
			t.Errorf("%s: err = %v, want *InvalidRequestTypeError", call, err)
		}
	}
}

func TestHandleIAMAdminUpdateAssignment_Errors(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())

	tests := []struct {
		name string
		req  interface{}
	}{
		{name: "request without the payload fields", req: struct{ Other string }{}},
		{name: "missing update payload", req: &embeddedUpdateAssignmentEnvelope{AssignmentID: "a-1"}},
		{
			name: "unknown assignment",
			req:  &embeddedUpdateAssignmentEnvelope{AssignmentID: "missing", Update: &iamsdk.UpdateAdminAssignmentRequest{}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := handleIAMAdminUpdateAssignment(ctx, svc, tt.req); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestHandleIAMAdminListAssignments(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	createSuperAdmin(t, svc, "30021", "t-1")
	createSuperAdmin(t, svc, "30022", "t-1")

	out, err := handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{
		Filter: &iamsdk.ListAdminAssignmentsRequest{TenantID: "t-1"},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminListAssignments failed: %v", err)
	}
	got, ok := out.(*iamsdk.ListAdminAssignmentsResponse)
	if !ok {
		t.Fatalf("expected *iam.ListAdminAssignmentsResponse, got %T", out)
	}
	if len(got.Assignments) != 2 {
		t.Errorf("returned %d assignments, want 2", len(got.Assignments))
	}
	if got.TotalCount != 2 {
		t.Errorf("TotalCount = %d, want 2", got.TotalCount)
	}

	// Filtering by admin narrows the result rather than being ignored.
	out, err = handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{
		Filter: &iamsdk.ListAdminAssignmentsRequest{AdminID: "30021"},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminListAssignments failed: %v", err)
	}
	if page := out.(*iamsdk.ListAdminAssignmentsResponse); len(page.Assignments) != 1 {
		t.Errorf("returned %d assignments for admin-1, want 1", len(page.Assignments))
	}
}

func TestHandleIAMAdminListAssignments_BadRequest(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())

	if _, err := handleIAMAdminListAssignments(ctx, svc, struct{ Other string }{}); err == nil {
		t.Error("expected an error for a request with no Filter field")
	}
	if _, err := handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{}); err == nil {
		t.Error("expected an error for a nil filter")
	}
}

func TestHandleIAMAdminCheckPermission(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	createSuperAdmin(t, svc, "30021", "t-1")

	out, err := handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
		Check: &iamsdk.AdminCheckRequest{
			AdminID:    "30021",
			TenantID:   "t-1",
			Permission: string(iam.PermUserImpersonate),
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCheckPermission failed: %v", err)
	}
	if got := out.(*iamsdk.AdminCheckResponse); !got.Allowed {
		t.Errorf("super admin denied %s: %s", iam.PermUserImpersonate, got.DenialReason)
	}

	// A principal with no assignment is denied, with a reason rather than a
	// bare false.
	out, err = handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
		Check: &iamsdk.AdminCheckRequest{
			AdminID:    "99999",
			TenantID:   "t-1",
			Permission: string(iam.PermUserImpersonate),
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCheckPermission failed: %v", err)
	}
	if got := out.(*iamsdk.AdminCheckResponse); got.Allowed {
		t.Error("an unassigned principal must not be allowed")
	}
}

// Action is the looser alias the SDK accepts when only the verb is known;
// Permission must win when both are set so a check can never be widened.
func TestHandleIAMAdminCheckPermission_ActionFallback(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	createSuperAdmin(t, svc, "30021", "t-1")

	out, err := handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
		Check: &iamsdk.AdminCheckRequest{
			AdminID:  "30021",
			TenantID: "t-1",
			Action:   string(iam.PermUserImpersonate),
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCheckPermission failed: %v", err)
	}
	if got := out.(*iamsdk.AdminCheckResponse); !got.Allowed {
		t.Errorf("the Action fallback was not used: %s", got.DenialReason)
	}
}

func TestHandleIAMAdminCheckPermission_BadRequest(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())

	if _, err := handleIAMAdminCheckPermission(ctx, svc, struct{ Other string }{}); err == nil {
		t.Error("expected an error for a request with no Check field")
	}
	if _, err := handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{}); err == nil {
		t.Error("expected an error for a nil check payload")
	}
}

func TestHandleIAMAdminImpersonationLifecycle(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())

	// The acting admin is resolved from the authenticated subject
	// (go-quicbaas#383); startImpersonationAs seeds admin-1's grant and binds
	// it as the caller before opening the session.
	session := startImpersonationAs(t, svc, "30021", "t-1", "10009")
	if session.AdminID != "30021" || session.TargetUserID != "10009" {
		t.Errorf("unexpected session principals: %+v", session)
	}
	if !session.Active {
		t.Error("a freshly started session must be active")
	}

	listed, err := handleIAMAdminListActiveImpersonations(ctx, svc, &embeddedListImpersonationsEnvelope{AdminUserID: "30021"})
	if err != nil {
		t.Fatalf("handleIAMAdminListActiveImpersonations failed: %v", err)
	}
	if got := listed.(*iamsdk.ListImpersonationsResponse); len(got.Sessions) != 1 || got.TotalCount != 1 {
		t.Errorf("expected exactly one active impersonation, got %+v", got)
	}

	if _, err := handleIAMAdminEndImpersonation(ctx, svc, &embeddedImpersonationSessionEnvelope{SessionID: session.ID}); err != nil {
		t.Fatalf("handleIAMAdminEndImpersonation failed: %v", err)
	}

	listed, err = handleIAMAdminListActiveImpersonations(ctx, svc, &embeddedListImpersonationsEnvelope{AdminUserID: "30021"})
	if err != nil {
		t.Fatalf("handleIAMAdminListActiveImpersonations failed: %v", err)
	}
	if got := listed.(*iamsdk.ListImpersonationsResponse); len(got.Sessions) != 0 {
		t.Errorf("expected no active impersonations after ending, got %d", len(got.Sessions))
	}
}

// Impersonation is gated on the admin actually holding the permission; the
// embedded transport must not become a way around that.
func TestHandleIAMAdminStartImpersonation_Errors(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())

	tests := []struct {
		name string
		req  interface{}
	}{
		{name: "request without the payload field", req: struct{ Other string }{}},
		{name: "nil payload", req: &embeddedStartImpersonationEnvelope{}},
		{
			name: "admin without the impersonate permission",
			req: &embeddedStartImpersonationEnvelope{Impersonation: &iamsdk.ImpersonationRequest{
				TargetUserID: "10009", TenantID: "t-1", Reason: "curiosity", Duration: time.Minute,
			}},
		},
		{
			name: "missing reason",
			req: &embeddedStartImpersonationEnvelope{Impersonation: &iamsdk.ImpersonationRequest{
				TargetUserID: "10009", TenantID: "t-1", Duration: time.Minute,
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := handleIAMAdminStartImpersonation(ctx, svc, tt.req); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestHandleIAMAdminImpersonation_BadRequests(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())

	if _, err := handleIAMAdminEndImpersonation(ctx, svc, struct{ Other string }{}); err == nil {
		t.Error("expected an error for an end request with no SessionID field")
	}
	if _, err := handleIAMAdminEndImpersonation(ctx, svc, &embeddedImpersonationSessionEnvelope{SessionID: "missing"}); err == nil {
		t.Error("expected an error for an unknown impersonation session")
	}
	if _, err := handleIAMAdminListActiveImpersonations(ctx, svc, struct{ Other string }{}); err == nil {
		t.Error("expected an error for a list request with no AdminUserID field")
	}
}

// An expired grant must report expired even while the stored flag still says
// active, so a caller never acts on a permission the manager would refuse.
func TestAdminAssignmentToSDK_StatusReflectsExpiry(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	future := time.Now().Add(time.Hour)

	tests := []struct {
		name       string
		assignment *iam.AdminAssignment
		want       iamsdk.AdminAssignmentStatus
	}{
		{
			name:       "active, no expiry",
			assignment: &iam.AdminAssignment{Active: true},
			want:       iamsdk.AdminAssignmentStatusActive,
		},
		{
			name:       "active, future expiry",
			assignment: &iam.AdminAssignment{Active: true, ExpiresAt: &future},
			want:       iamsdk.AdminAssignmentStatusActive,
		},
		{
			name:       "flagged active but already expired",
			assignment: &iam.AdminAssignment{Active: true, ExpiresAt: &past},
			want:       iamsdk.AdminAssignmentStatusExpired,
		},
		{
			name:       "inactive",
			assignment: &iam.AdminAssignment{Active: false},
			want:       iamsdk.AdminAssignmentStatusSuspended,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := adminAssignmentToSDK(tt.assignment); got.Status != tt.want {
				t.Errorf("Status = %v, want %v", got.Status, tt.want)
			}
		})
	}

	if adminAssignmentToSDK(nil) != nil {
		t.Error("a nil assignment must convert to nil")
	}
	if impersonationSessionToSDK(nil) != nil {
		t.Error("a nil impersonation session must convert to nil")
	}
}

// A host that wires no admin manager must get a typed
// ServiceNotConfiguredError rather than a nil-pointer panic.
func TestAdminHandlers_ServiceNotConfigured(t *testing.T) {
	var svc service.QuicBaaS
	ctx := tenantctx.WithSystem(context.Background())

	if _, err := handleIAMAdminGetAssignment(ctx, svc, &embeddedAssignmentIDEnvelope{AssignmentID: "a-1"}); err == nil {
		t.Fatal("expected an error when no admin manager is configured")
	} else if _, ok := err.(*ServiceNotConfiguredError); !ok {
		t.Errorf("expected *ServiceNotConfiguredError, got %T: %v", err, err)
	}

	nilMgr := &mockQuicBaaSWithAdmin{}
	if _, err := handleIAMAdminGetAssignment(ctx, nilMgr, &embeddedAssignmentIDEnvelope{AssignmentID: "a-1"}); err == nil {
		t.Fatal("expected an error when the admin manager is nil")
	} else if _, ok := err.(*ServiceNotConfiguredError); !ok {
		t.Errorf("expected *ServiceNotConfiguredError, got %T: %v", err, err)
	}
}

// TenantID and a tenant-scoped ScopeID naming different tenants is ambiguous.
// Granting both would hand the admin a tenant the caller never deliberately
// named, so the request is refused.
func TestHandleIAMAdminCreateAssignment_AmbiguousTenantScopeRejected(t *testing.T) {
	svc, _ := newAdminTestService(t)

	_, err := handleIAMAdminCreateAssignment(tenantctx.WithSystem(context.Background()), svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID:   "30021",
			TenantID:  "t-1",
			Scope:     iamsdk.AdminScopeTenant,
			ScopeID:   "t-2",
			RoleID:    string(iam.AdminRoleTenantAdmin),
			GrantedBy: "owner",
		},
	})
	if err == nil {
		t.Fatal("expected an ambiguous tenant scope to be refused")
	}
	if _, ok := err.(*PermissionDeniedError); !ok {
		t.Errorf("expected *PermissionDeniedError, got %T: %v", err, err)
	}
}

// A tenant-scoped ScopeID alone still scopes the grant.
func TestHandleIAMAdminCreateAssignment_ScopeIDAloneScopesTheGrant(t *testing.T) {
	svc, mgr := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())

	out, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID:   "30021",
			Scope:     iamsdk.AdminScopeTenant,
			ScopeID:   "t-9",
			RoleID:    string(iam.AdminRoleTenantAdmin),
			GrantedBy: "owner",
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCreateAssignment failed: %v", err)
	}
	stored, err := mgr.GetAssignment(tenantctx.WithSystem(ctx), out.(*iamsdk.AdminAssignment).ID)
	if err != nil {
		t.Fatalf("GetAssignment failed: %v", err)
	}
	if len(stored.TenantIDs) != 1 || stored.TenantIDs[0] != "t-9" {
		t.Errorf("TenantIDs = %v, want [t-9]", stored.TenantIDs)
	}
}

// ResourceScope carries no tags, so a tag-constrained filter cannot be stored
// as asked. Accepting it and dropping the tags would persist a weaker
// constraint than the caller specified.
func TestHandleIAMAdminCreateAssignment_TaggedResourceFilterRejected(t *testing.T) {
	svc, _ := newAdminTestService(t)

	_, err := handleIAMAdminCreateAssignment(tenantctx.WithSystem(context.Background()), svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID:   "30021",
			RoleID:    string(iam.AdminRoleReadOnly),
			GrantedBy: "owner",
			Constraints: &iamsdk.AdminConstraints{
				ResourceFilters: []iamsdk.ResourceFilter{
					{Type: "user", Pattern: "user:*", Tags: map[string]string{"env": "prod"}},
				},
			},
		},
	})
	if err == nil {
		t.Fatal("expected a tag-constrained resource filter to be refused")
	}
	if _, ok := err.(*InvalidRequestTypeError); !ok {
		t.Errorf("expected *InvalidRequestTypeError, got %T: %v", err, err)
	}
}

// An unfiltered list must return every assignment, matching REST. An
// embedded-only "active assignments" default would hide suspended grants from
// an auditor who asked for everything.
func TestHandleIAMAdminListAssignments_UnfilteredIncludesInactive(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	active := createSuperAdmin(t, svc, "30021", "t-1")
	suspendedAssignment := createSuperAdmin(t, svc, "30022", "t-1")

	suspended := iamsdk.AdminAssignmentStatusSuspended
	if _, err := handleIAMAdminUpdateAssignment(ctx, svc, &embeddedUpdateAssignmentEnvelope{
		AssignmentID: suspendedAssignment.ID,
		Update:       &iamsdk.UpdateAdminAssignmentRequest{Status: &suspended},
	}); err != nil {
		t.Fatalf("suspending the assignment failed: %v", err)
	}

	out, err := handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{
		Filter: &iamsdk.ListAdminAssignmentsRequest{},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminListAssignments failed: %v", err)
	}
	if page := out.(*iamsdk.ListAdminAssignmentsResponse); len(page.Assignments) != 2 {
		t.Errorf("an unfiltered list returned %d assignments, want both", len(page.Assignments))
	}

	// An explicit active filter is the one thing that narrows the result.
	activeStatus := iamsdk.AdminAssignmentStatusActive
	out, err = handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{
		Filter: &iamsdk.ListAdminAssignmentsRequest{Status: &activeStatus},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminListAssignments failed: %v", err)
	}
	page := out.(*iamsdk.ListAdminAssignmentsResponse)
	if len(page.Assignments) != 1 || page.Assignments[0].ID != active.ID {
		t.Errorf("an active filter returned %+v, want only the active assignment", page.Assignments)
	}
}

// A global assignment carries no tenants and must report itself as global.
func TestAdminAssignmentToSDK_ScopeFollowsTenants(t *testing.T) {
	global := adminAssignmentToSDK(&iam.AdminAssignment{ID: "a-1", Active: true})
	if global.Scope != iamsdk.AdminScopeGlobal || global.TenantID != "" || global.ScopeID != "" {
		t.Errorf("Scope = %v, TenantID = %q, ScopeID = %q; want global with no tenant",
			global.Scope, global.TenantID, global.ScopeID)
	}

	scoped := adminAssignmentToSDK(&iam.AdminAssignment{ID: "a-2", Active: true, TenantIDs: []string{"t-1"}})
	if scoped.Scope != iamsdk.AdminScopeTenant || scoped.TenantID != "t-1" || scoped.ScopeID != "t-1" {
		t.Errorf("Scope = %v, TenantID = %q, ScopeID = %q; want tenant-scoped on t-1",
			scoped.Scope, scoped.TenantID, scoped.ScopeID)
	}
}

// A context with no Subject is the host process calling its own service, the
// pre-existing contract for every embedded IAM handler. Delegated admin
// operations still run through *iam.AdminManager, so its own permission and
// audit rules apply — StartImpersonation below is refused for an admin with no
// assignment even on an unbound context.
func TestAdminHandlers_ManagerRulesApplyOnUnboundContext(t *testing.T) {
	svc, _ := newAdminTestService(t)

	// Unbound (in-process host) context: requireAdminPermission is skipped for
	// a trusted host, but StartImpersonation resolves its acting admin from the
	// subject (go-quicbaas#383) and there is none, so it still refuses — an
	// in-process call is not a free pass.
	_, err := handleIAMAdminStartImpersonation(tenantctx.WithSystem(context.Background()), svc, &embeddedStartImpersonationEnvelope{
		Impersonation: &iamsdk.ImpersonationRequest{
			TargetUserID: "10009",
			TenantID:     "t-1",
			Reason:       "curiosity",
			Duration:     time.Minute,
		},
	})
	if err == nil {
		t.Fatal("an unbound in-process call with no authenticated actor must still be refused")
	}
}

// Delegated administration is route-permission-gated over REST. A
// subject-bound embedded call must clear the same gate, and must fail closed
// when the host wired no policy engine — otherwise the embedded transport
// becomes the cheapest way to mint a super-admin.
func TestAdminHandlers_SubjectBoundCallsRequireRoutePermission(t *testing.T) {
	svc, _ := newAdminTestService(t)
	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "caller", TenantID: "t-1"})

	tests := []struct {
		name string
		call func() (interface{}, error)
	}{
		{
			name: "CreateAssignment",
			call: func() (interface{}, error) {
				return handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
					CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
						AdminID: "30021", RoleID: string(iam.AdminRoleSuperAdmin), GrantedBy: "caller",
					},
				})
			},
		},
		{
			name: "GetAssignment",
			call: func() (interface{}, error) {
				return handleIAMAdminGetAssignment(ctx, svc, &embeddedAssignmentIDEnvelope{AssignmentID: "a-1"})
			},
		},
		{
			name: "UpdateAssignment",
			call: func() (interface{}, error) {
				return handleIAMAdminUpdateAssignment(ctx, svc, &embeddedUpdateAssignmentEnvelope{
					AssignmentID: "a-1", Update: &iamsdk.UpdateAdminAssignmentRequest{},
				})
			},
		},
		{
			name: "DeleteAssignment",
			call: func() (interface{}, error) {
				return handleIAMAdminDeleteAssignment(ctx, svc, &embeddedAssignmentIDEnvelope{AssignmentID: "a-1"})
			},
		},
		{
			name: "ListAssignments",
			call: func() (interface{}, error) {
				return handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{
					Filter: &iamsdk.ListAdminAssignmentsRequest{},
				})
			},
		},
		{
			name: "CheckPermission",
			call: func() (interface{}, error) {
				return handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
					Check: &iamsdk.AdminCheckRequest{AdminID: "30021", Permission: string(iam.PermUserRead)},
				})
			},
		},
		{
			name: "StartImpersonation",
			call: func() (interface{}, error) {
				return handleIAMAdminStartImpersonation(ctx, svc, &embeddedStartImpersonationEnvelope{
					Impersonation: &iamsdk.ImpersonationRequest{
						TargetUserID: "10009", TenantID: "t-1",
						Reason: "support", Duration: time.Minute,
					},
				})
			},
		},
		{
			name: "EndImpersonation",
			call: func() (interface{}, error) {
				return handleIAMAdminEndImpersonation(ctx, svc, &embeddedImpersonationSessionEnvelope{SessionID: "s-1"})
			},
		},
		{
			name: "ListActiveImpersonations",
			call: func() (interface{}, error) {
				return handleIAMAdminListActiveImpersonations(ctx, svc, &embeddedListImpersonationsEnvelope{AdminUserID: "caller"})
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.call()
			if err == nil {
				t.Fatal("expected a subject-bound call to be denied without a policy engine")
			}
			if _, ok := err.(*PermissionDeniedError); !ok {
				t.Errorf("expected *PermissionDeniedError (fail closed), got %T: %v", err, err)
			}
		})
	}
}

// allowAllAuthorizer is the RBAC decision point PolicyEngine delegates to. It
// allows everything so a test can get past the route-permission gate and reach
// the ownership checks behind it — the gate is a generic resource:action
// grant, so it deliberately does NOT distinguish one admin's data from
// another's.
type allowAllAuthorizer struct{}

func (allowAllAuthorizer) Authorize(_ context.Context, _ *iam.Subject, _, _ string) error {
	return nil
}

// mockQuicBaaSWithAuthorizedAdmin exposes an admin manager alongside a policy
// engine that grants every route-equivalent permission.
type mockQuicBaaSWithAuthorizedAdmin struct {
	service.QuicBaaS
	admin  *iam.AdminManager
	policy *iam.PolicyEngine
}

func (m *mockQuicBaaSWithAuthorizedAdmin) GetAdminManager(_ context.Context) (*iam.AdminManager, error) {
	return m.admin, nil
}

func (m *mockQuicBaaSWithAuthorizedAdmin) GetPolicyEngine(_ context.Context) (*iam.PolicyEngine, error) {
	return m.policy, nil
}

func newAuthorizedAdminTestService(t *testing.T) *mockQuicBaaSWithAuthorizedAdmin {
	t.Helper()
	return &mockQuicBaaSWithAuthorizedAdmin{
		admin:  newAdminTestManager(t),
		policy: iam.NewPolicyEngine(iam.PolicyEngineOptions{RBACAuthorizer: allowAllAuthorizer{}}),
	}
}

// startImpersonationAs opens an impersonation session on an unbound (host)
// context so a test can then exercise the subject-bound access rules against
// an existing session.
func startImpersonationAs(t *testing.T, svc service.QuicBaaS, adminID, tenantID, targetID string) *iamsdk.ImpersonationSession {
	t.Helper()
	ctx := tenantctx.WithSystem(context.Background())
	if _, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: adminID, TenantID: tenantID,
			RoleID: string(iam.AdminRoleSuperAdmin), GrantedBy: "bootstrap",
		},
	}); err != nil {
		t.Fatalf("seeding the admin assignment failed: %v", err)
	}
	// The acting admin is resolved from the authenticated subject, never from
	// the request (go-quicbaas#383), so bind adminID as the caller.
	actorUserID, err := strconv.ParseUint(adminID, 10, 64)
	if err != nil {
		t.Fatalf("admin id %q is not a user id: %v", adminID, err)
	}
	actorCtx := auth.SubjectIntoContext(ctx, interfaces.Subject{
		ID: adminID, UserID: actorUserID, TenantID: tenantID, Authenticated: true,
	})
	out, err := handleIAMAdminStartImpersonation(actorCtx, svc, &embeddedStartImpersonationEnvelope{
		Impersonation: &iamsdk.ImpersonationRequest{
			TargetUserID: targetID, TenantID: tenantID,
			Reason: "support", Duration: time.Hour,
		},
	})
	if err != nil {
		t.Fatalf("starting the impersonation session failed: %v", err)
	}
	return out.(*iamsdk.ImpersonationSession)
}

// users:update is a generic grant: it says the caller may update users, not
// that this particular impersonation session is theirs to end.
func TestHandleIAMAdminEndImpersonation_DeniesAnotherAdminsSession(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	victim := startImpersonationAs(t, svc, "30051", "t-1", "10009")

	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "admin-other", UserID: 30052, TenantID: "t-1"})
	_, err := handleIAMAdminEndImpersonation(ctx, svc, &embeddedImpersonationSessionEnvelope{SessionID: victim.ID})
	if err == nil {
		t.Fatal("expected ending another admin's impersonation session to be denied")
	}
	if _, ok := err.(*PermissionDeniedError); !ok {
		t.Fatalf("expected *PermissionDeniedError, got %T: %v", err, err)
	}

	// The session survived the denial.
	still, listErr := svc.admin.GetActiveImpersonations(tenantctx.WithSystem(context.Background()), 30051)
	if listErr != nil {
		t.Fatalf("GetActiveImpersonations failed: %v", listErr)
	}
	if len(still) != 1 {
		t.Errorf("the victim's session was ended despite the denial: %d remain", len(still))
	}
}

// A tenant-scoped admin must not reach across tenants even when the admin id
// matches, which is why both halves of the ownership check exist.
func TestHandleIAMAdminEndImpersonation_DeniesAcrossTenants(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	session := startImpersonationAs(t, svc, "30021", "t-1", "10009")

	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-2"), interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-2"})
	if _, err := handleIAMAdminEndImpersonation(ctx, svc, &embeddedImpersonationSessionEnvelope{SessionID: session.ID}); err == nil {
		t.Fatal("expected a cross-tenant end to be denied")
	}
}

// The owning admin can still end its own session.
func TestHandleIAMAdminEndImpersonation_OwnerSucceeds(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	session := startImpersonationAs(t, svc, "30021", "t-1", "10009")

	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-1"})
	if _, err := handleIAMAdminEndImpersonation(ctx, svc, &embeddedImpersonationSessionEnvelope{SessionID: session.ID}); err != nil {
		t.Fatalf("the owning admin must be able to end its own session: %v", err)
	}

	still, err := svc.admin.GetActiveImpersonations(tenantctx.WithSystem(context.Background()), 30021)
	if err != nil {
		t.Fatalf("GetActiveImpersonations failed: %v", err)
	}
	if len(still) != 0 {
		t.Errorf("expected the session to be ended, %d remain", len(still))
	}
}

// The storage API is keyed by admin id alone, so a subject-bound caller is
// pinned to its own id and its results narrowed to its own tenant.
func TestHandleIAMAdminListActiveImpersonations_BoundToSubject(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	startImpersonationAs(t, svc, "30021", "t-1", "10009")

	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "admin-other", UserID: 30052, TenantID: "t-1"})
	_, err := handleIAMAdminListActiveImpersonations(ctx, svc, &embeddedListImpersonationsEnvelope{AdminUserID: "30021"})
	if err == nil {
		t.Fatal("expected enumerating another admin's impersonations to be denied")
	}
	if _, ok := err.(*PermissionDeniedError); !ok {
		t.Fatalf("expected *PermissionDeniedError, got %T: %v", err, err)
	}

	// An omitted admin id is filled from the subject, and a caller in another
	// tenant sees nothing even under its own id.
	ownCtx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-1"})
	out, err := handleIAMAdminListActiveImpersonations(ownCtx, svc, &embeddedListImpersonationsEnvelope{})
	if err != nil {
		t.Fatalf("handleIAMAdminListActiveImpersonations failed: %v", err)
	}
	if page := out.(*iamsdk.ListImpersonationsResponse); len(page.Sessions) != 1 {
		t.Errorf("the owning admin should see its own session, got %d", len(page.Sessions))
	}

	otherTenant := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-2"), interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-2"})
	out, err = handleIAMAdminListActiveImpersonations(otherTenant, svc, &embeddedListImpersonationsEnvelope{})
	if err != nil {
		t.Fatalf("handleIAMAdminListActiveImpersonations failed: %v", err)
	}
	if page := out.(*iamsdk.ListImpersonationsResponse); len(page.Sessions) != 0 {
		t.Errorf("a caller in another tenant must see nothing, got %d", len(page.Sessions))
	}
}

// GrantedBy is the audit actor on a privileged grant, so a subject-bound
// caller must not be able to forge it.
func TestHandleIAMAdminCreateAssignment_GrantedByBoundToSubject(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "granter", TenantID: "t-1"})

	_, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30021", TenantID: "t-1",
			RoleID: string(iam.AdminRoleUserAdmin), GrantedBy: "someone-else",
		},
	})
	if err == nil {
		t.Fatal("expected a forged granted_by to be refused")
	}
	if _, ok := err.(*PermissionDeniedError); !ok {
		t.Fatalf("expected *PermissionDeniedError, got %T: %v", err, err)
	}

	// Omitted, it is filled from the subject rather than left blank.
	out, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30021", TenantID: "t-1", RoleID: string(iam.AdminRoleUserAdmin),
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCreateAssignment failed: %v", err)
	}
	stored, err := svc.admin.GetAssignment(tenantctx.WithSystem(context.Background()), out.(*iamsdk.AdminAssignment).ID)
	if err != nil {
		t.Fatalf("GetAssignment failed: %v", err)
	}
	if stored.GrantedBy != "granter" {
		t.Errorf("GrantedBy = %q, want the authenticated subject \"granter\"", stored.GrantedBy)
	}
}

// The manager checks the named admin's permission IN THE NAMED TENANT, so a
// subject-bound caller must not be able to name a tenant it was never scoped
// to even under its own admin id.
func TestHandleIAMAdminStartImpersonation_BindsTenantToSubject(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-1"})

	_, err := handleIAMAdminStartImpersonation(ctx, svc, &embeddedStartImpersonationEnvelope{
		Impersonation: &iamsdk.ImpersonationRequest{
			TargetUserID: "10009", TenantID: "t-2",
			Reason: "support", Duration: time.Minute,
		},
	})
	if err == nil {
		t.Fatal("expected impersonating into another tenant to be refused")
	}
	if _, ok := err.(*PermissionDeniedError); !ok {
		t.Fatalf("expected *PermissionDeniedError, got %T: %v", err, err)
	}
}

// An omitted admin/tenant is filled from the subject rather than left blank,
// so the manager's permission check runs against the caller's real scope.
func TestHandleIAMAdminStartImpersonation_FillsIdentityFromSubject(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	if _, err := handleIAMAdminCreateAssignment(tenantctx.WithSystem(context.Background()), svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30021", TenantID: "t-1",
			RoleID: string(iam.AdminRoleSuperAdmin), GrantedBy: "bootstrap",
		},
	}); err != nil {
		t.Fatalf("seeding the admin assignment failed: %v", err)
	}

	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-1", Authenticated: true})
	out, err := handleIAMAdminStartImpersonation(ctx, svc, &embeddedStartImpersonationEnvelope{
		Impersonation: &iamsdk.ImpersonationRequest{
			TargetUserID: "10009", Reason: "support", Duration: time.Minute,
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminStartImpersonation failed: %v", err)
	}
	session := out.(*iamsdk.ImpersonationSession)
	if session.AdminID != "30021" || session.TenantID != "t-1" {
		t.Errorf("session identity = %q/%q, want admin-1/t-1 from the subject", session.AdminID, session.TenantID)
	}
}

// roles:list says the caller may list assignments, not that it may list
// another tenant's.
func TestHandleIAMAdminListAssignments_BoundToSubjectTenant(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-1"})

	_, err := handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{
		Filter: &iamsdk.ListAdminAssignmentsRequest{TenantID: "t-2"},
	})
	if err == nil {
		t.Fatal("expected listing another tenant's assignments to be denied")
	}
	if _, ok := err.(*PermissionDeniedError); !ok {
		t.Fatalf("expected *PermissionDeniedError, got %T: %v", err, err)
	}

	// An omitted filter is FILLED with the subject's tenant, not left open:
	// seed an assignment in each tenant and prove only the subject's comes back.
	seedAssignmentIn(t, svc, "30061", "t-1")
	seedAssignmentIn(t, svc, "30062", "t-2")

	out, err := handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{
		Filter: &iamsdk.ListAdminAssignmentsRequest{},
	})
	if err != nil {
		t.Fatalf("an unfiltered subject-bound list must succeed in the subject's own tenant: %v", err)
	}
	page := out.(*iamsdk.ListAdminAssignmentsResponse)
	if len(page.Assignments) != 1 || page.Assignments[0].AdminID != "30061" {
		t.Errorf("an omitted tenant filter must be filled with the subject's tenant, got %+v", page.Assignments)
	}
}

// seedAssignmentIn creates a tenant-scoped assignment on an unbound (host)
// context, so a test can populate several tenants before exercising a
// subject-bound read.
func seedAssignmentIn(t *testing.T, svc service.QuicBaaS, adminID, tenantID string) {
	t.Helper()
	if _, err := handleIAMAdminCreateAssignment(tenantctx.WithSystem(context.Background()), svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: adminID, TenantID: tenantID,
			RoleID: string(iam.AdminRoleTenantAdmin), GrantedBy: "bootstrap",
		},
	}); err != nil {
		t.Fatalf("seeding an assignment in %s failed: %v", tenantID, err)
	}
}

// A tenant-scoped embedded caller goes through the same delegated-grant
// checks as REST, gRPC and MCP: it is refused a grant over another tenant,
// the super_admin role and a permission only super_admin may grant, and a
// refused call stores nothing.
func TestHandleIAMAdminAssignments_TenantCallerRefusedReservedGrants(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	sys := tenantctx.WithSystem(context.Background())
	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-1"})

	for name, req := range map[string]*iamsdk.CreateAdminAssignmentRequest{
		"cross-tenant":        {AdminID: "30071", TenantID: "t-2", RoleID: string(iam.AdminRoleUserAdmin)},
		"super_admin":         {AdminID: "30072", TenantID: "t-1", RoleID: string(iam.AdminRoleSuperAdmin)},
		"reserved permission": {AdminID: "30073", TenantID: "t-1", RoleID: string(iam.AdminRoleUserAdmin), Permissions: []string{string(iam.PermTenantCreate)}},
	} {
		if _, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{CreateAdminAssignmentRequest: req}); err == nil {
			t.Errorf("%s: a tenant caller's create must be refused", name)
		}
	}
	stored, err := svc.admin.ListAssignments(sys, iam.ListAdminAssignmentsOptions{})
	if err != nil {
		t.Fatalf("ListAssignments failed: %v", err)
	}
	if len(stored) != 0 {
		t.Fatalf("a refused create must store nothing, got %d assignments", len(stored))
	}

	out, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30074", TenantID: "t-1", RoleID: string(iam.AdminRoleUserAdmin),
		},
	})
	if err != nil {
		t.Fatalf("a tenant caller's in-tenant grant must succeed: %v", err)
	}
	id := out.(*iamsdk.AdminAssignment).ID
	if _, err := handleIAMAdminUpdateAssignment(ctx, svc, &embeddedUpdateAssignmentEnvelope{
		AssignmentID: id,
		Update:       &iamsdk.UpdateAdminAssignmentRequest{Permissions: []string{string(iam.PermTenantCreate)}},
	}); err == nil {
		t.Error("a tenant caller's update granting a super_admin-only permission must be refused")
	}
	after, err := svc.admin.GetAssignment(sys, id)
	if err != nil {
		t.Fatalf("GetAssignment failed: %v", err)
	}
	if len(after.Permissions) != 0 {
		t.Errorf("a refused update must change nothing, got permissions %v", after.Permissions)
	}
}

// A tenant-scoped subject reaches an assignment by ID only inside its own
// tenant: another tenant's reads as not found and is left as it was (#2861).
func TestHandleIAMAdminAssignmentByID_BoundToSubjectTenant(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	out, err := handleIAMAdminCreateAssignment(context.Background(), svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30071", TenantID: "t-2",
			RoleID: string(iam.AdminRoleTenantAdmin), GrantedBy: "bootstrap",
		},
	})
	if err != nil {
		t.Fatalf("seeding an assignment in t-2 failed: %v", err)
	}
	foreignID := out.(*iamsdk.AdminAssignment).ID
	ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-1"})

	if _, err := handleIAMAdminGetAssignment(ctx, svc, &embeddedAssignmentIDEnvelope{AssignmentID: foreignID}); err == nil {
		t.Error("a t-1 subject read a t-2 assignment")
	}
	if _, err := handleIAMAdminUpdateAssignment(ctx, svc, &embeddedUpdateAssignmentEnvelope{
		AssignmentID: foreignID,
		Update:       &iamsdk.UpdateAdminAssignmentRequest{Metadata: map[string]string{"by": "t-1"}},
	}); err == nil {
		t.Error("a t-1 subject updated a t-2 assignment")
	}
	if _, err := handleIAMAdminDeleteAssignment(ctx, svc, &embeddedAssignmentIDEnvelope{AssignmentID: foreignID}); err == nil {
		t.Error("a t-1 subject deleted a t-2 assignment")
	}

	stored, err := svc.admin.GetAssignment(tenantctx.WithSystem(context.Background()), foreignID)
	if err != nil {
		t.Fatalf("the t-2 assignment is gone: %v", err)
	}
	if len(stored.TenantIDs) != 1 || stored.TenantIDs[0] != "t-2" {
		t.Errorf("the t-2 assignment was changed: %v", stored.TenantIDs)
	}
}

// The platform scope keeps the cross-tenant view, including the unfiltered
// one — that is the whole point of the system tenant.
func TestHandleIAMAdminListAssignments_SystemScopeSeesEveryTenant(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	seedAssignmentIn(t, svc, "30061", "t-1")
	seedAssignmentIn(t, svc, "30062", "t-2")

	ctx := auth.SubjectIntoContext(tenantctx.WithSystem(context.Background()),
		interfaces.Subject{ID: "platform-admin", TenantID: qrdbsdk.SystemTenantID, Authenticated: true})

	out, err := handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{
		Filter: &iamsdk.ListAdminAssignmentsRequest{},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminListAssignments failed: %v", err)
	}
	if page := out.(*iamsdk.ListAdminAssignmentsResponse); len(page.Assignments) != 2 {
		t.Errorf("an unfiltered system-scope list returned %d assignments, want both tenants", len(page.Assignments))
	}

	// A tenant filter still narrows it.
	out, err = handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{
		Filter: &iamsdk.ListAdminAssignmentsRequest{TenantID: "t-2"},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminListAssignments failed: %v", err)
	}
	page := out.(*iamsdk.ListAdminAssignmentsResponse)
	if len(page.Assignments) != 1 || page.Assignments[0].AdminID != "30062" {
		t.Errorf("an explicit system-scope tenant filter returned %+v, want only t-2's", page.Assignments)
	}
}

// The system tenant is the platform scope, not a tenant named "system".
// Pinning it to its own "tenant" would make cross-tenant platform
// administration impossible — the capability the system tenant exists for.
func TestAdminHandlers_SystemScopeIsNotTenantPinned(t *testing.T) {
	for _, systemTenant := range []string{qrdbsdk.SystemTenantID} {
		t.Run("tenant="+systemTenant, func(t *testing.T) {
			svc := newAuthorizedAdminTestService(t)
			ctx := auth.SubjectIntoContext(tenantctx.WithSystem(context.Background()),
				interfaces.Subject{ID: "platform-admin", TenantID: systemTenant})

			// A cross-tenant grant is the platform's job.
			out, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
				CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
					AdminID: "30021", TenantID: "t-1", RoleID: string(iam.AdminRoleTenantAdmin),
				},
			})
			if err != nil {
				t.Fatalf("a system-scope subject must be able to grant into another tenant: %v", err)
			}
			if got := out.(*iamsdk.AdminAssignment); got.TenantID != "t-1" {
				t.Errorf("TenantID = %q, want the requested t-1", got.TenantID)
			}

			// So is listing and inspecting another tenant.
			if _, err := handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{
				Filter: &iamsdk.ListAdminAssignmentsRequest{TenantID: "t-1"},
			}); err != nil {
				t.Errorf("a system-scope subject must be able to list another tenant: %v", err)
			}
			if _, err := handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
				Check: &iamsdk.AdminCheckRequest{
					AdminID: "30021", TenantID: "t-1", Permission: string(iam.PermUserRead),
				},
			}); err != nil {
				t.Errorf("a system-scope subject must be able to inspect another tenant: %v", err)
			}
		})
	}
}

// TestAdminHandlers_EmptyTenantSubjectIsRefused pins #348: a bound subject
// with an empty tenant is not the system scope. It must not keep the tenant it
// asked for, grant across tenants, or touch another admin's impersonations;
// every scoped verb refuses it, and nothing it asked for happens.
func TestAdminHandlers_EmptyTenantSubjectIsRefused(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	session := startImpersonationAs(t, svc, "30021", "t-1", "10009")
	ctx := auth.SubjectIntoContext(context.Background(),
		interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "", Authenticated: true})

	calls := map[string]func() (interface{}, error){
		"CreateAssignment": func() (interface{}, error) {
			return handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
				CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
					AdminID: "30022", TenantID: "t-1", RoleID: string(iam.AdminRoleTenantAdmin),
				},
			})
		},
		"ListAssignments": func() (interface{}, error) {
			return handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{
				Filter: &iamsdk.ListAdminAssignmentsRequest{TenantID: "t-1"},
			})
		},
		"CheckPermission": func() (interface{}, error) {
			return handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
				Check: &iamsdk.AdminCheckRequest{
					AdminID: "30021", TenantID: "t-1", Permission: string(iam.PermUserRead),
				},
			})
		},
		"EndImpersonation": func() (interface{}, error) {
			return handleIAMAdminEndImpersonation(ctx, svc, &embeddedImpersonationSessionEnvelope{SessionID: session.ID})
		},
		"ListActiveImpersonations": func() (interface{}, error) {
			return handleIAMAdminListActiveImpersonations(ctx, svc, &embeddedListImpersonationsEnvelope{})
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			_, err := call()
			if _, ok := err.(*PermissionDeniedError); !ok {
				t.Fatalf("expected *PermissionDeniedError for an empty-tenant subject, got %T: %v", err, err)
			}
		})
	}

	// Neither the refused grant nor the refused end took effect.
	out, err := handleIAMAdminListAssignments(tenantctx.WithSystem(context.Background()), svc, &embeddedListAssignmentsEnvelope{
		Filter: &iamsdk.ListAdminAssignmentsRequest{TenantID: "t-1"},
	})
	if err != nil {
		t.Fatalf("an unbound host listing must succeed: %v", err)
	}
	for _, a := range out.(*iamsdk.ListAdminAssignmentsResponse).Assignments {
		if a.AdminID == "30022" {
			t.Errorf("the refused grant was stored: %+v", a)
		}
	}
	still, err := svc.admin.GetActiveImpersonations(tenantctx.WithSystem(context.Background()), 30021)
	if err != nil {
		t.Fatalf("GetActiveImpersonations failed: %v", err)
	}
	if len(still) != 1 {
		t.Errorf("the session was ended despite the refusal: %d remain", len(still))
	}
}

// A system-scope admin impersonating into a tenant is the legitimate
// cross-tenant case; only the admin identity stays pinned to the caller.
func TestHandleIAMAdminStartImpersonation_SystemScopeMayCrossTenants(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	ctx := auth.SubjectIntoContext(tenantctx.WithSystem(context.Background()),
		interfaces.Subject{ID: "platform-admin", UserID: 30070, TenantID: qrdbsdk.SystemTenantID, Authenticated: true})

	if _, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30070", TenantID: "t-1", RoleID: string(iam.AdminRoleSuperAdmin),
		},
	}); err != nil {
		t.Fatalf("seeding the platform admin's grant failed: %v", err)
	}

	out, err := handleIAMAdminStartImpersonation(ctx, svc, &embeddedStartImpersonationEnvelope{
		Impersonation: &iamsdk.ImpersonationRequest{
			TargetUserID: "10009", TenantID: "t-1", Reason: "support", Duration: time.Minute,
		},
	})
	if err != nil {
		t.Fatalf("a system-scope admin must be able to impersonate into a tenant: %v", err)
	}
	session := out.(*iamsdk.ImpersonationSession)
	if session.TenantID != "t-1" || session.AdminID != "30070" {
		t.Errorf("session = %q/%q, want admin 30070 in t-1", session.AdminID, session.TenantID)
	}
}

// A tenant-scoped subject cannot mint a GLOBAL grant, which would be the
// broadest escalation this surface offers.
func TestHandleIAMAdminCreateAssignment_TenantScopedCannotGrantGlobally(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "granter", TenantID: "t-1"})

	// An omitted scope is filled from the subject rather than left global.
	out, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30021", RoleID: string(iam.AdminRoleTenantAdmin),
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCreateAssignment failed: %v", err)
	}
	stored, err := svc.admin.GetAssignment(tenantctx.WithSystem(context.Background()), out.(*iamsdk.AdminAssignment).ID)
	if err != nil {
		t.Fatalf("GetAssignment failed: %v", err)
	}
	if len(stored.TenantIDs) != 1 || stored.TenantIDs[0] != "t-1" {
		t.Errorf("TenantIDs = %v, want the subject's own [t-1] rather than a global grant", stored.TenantIDs)
	}

	// Naming a different tenant is refused outright.
	if _, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30021", TenantID: "t-2", RoleID: string(iam.AdminRoleTenantAdmin),
		},
	}); err == nil {
		t.Fatal("expected granting into another tenant to be refused")
	}
}

// The tenant a permission answer is computed in is the caller's own.
func TestHandleIAMAdminCheckPermission_TenantPinnedForScopedSubject(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	ctx := auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "t-1"), interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-1"})

	_, err := handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
		Check: &iamsdk.AdminCheckRequest{
			AdminID: "30022", TenantID: "t-2", Permission: string(iam.PermUserRead),
		},
	})
	if err == nil {
		t.Fatal("expected inspecting another tenant to be denied")
	}
	if _, ok := err.(*PermissionDeniedError); !ok {
		t.Fatalf("expected *PermissionDeniedError, got %T: %v", err, err)
	}

	// AdminID stays free: naming the admin being inspected is the point.
	if _, err := handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
		Check: &iamsdk.AdminCheckRequest{
			AdminID: "30022", Permission: string(iam.PermUserRead),
		},
	}); err != nil {
		t.Fatalf("inspecting another admin in the caller's own tenant must be allowed: %v", err)
	}
}

// A tenant-scoped subject is answered with the tenant-confined result the
// REST and gRPC paths give: a grant from an assignment shared with another
// tenant is reported without its ID, whatever tenant the incoming context
// carries.
func TestHandleIAMAdminCheckPermission_SharedAssignmentIDHiddenFromTenantSubject(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	sys := tenantctx.WithSystem(context.Background())
	shared, err := svc.admin.CreateAssignment(sys, iam.CreateAdminAssignmentOptions{
		UserID: 30022, AdminRole: iam.AdminRoleUserAdmin, TenantIDs: []string{"t-1", "t-2"}, GrantedBy: "sys",
	})
	if err != nil {
		t.Fatalf("CreateAssignment failed: %v", err)
	}
	subject := interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-1"}
	for name, base := range map[string]context.Context{
		"no tenant bound":     context.Background(),
		"system tenant bound": sys,
	} {
		ctx := auth.SubjectIntoContext(base, subject)
		out, err := handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
			Check: &iamsdk.AdminCheckRequest{AdminID: "30022", Permission: string(iam.PermUserRead)},
		})
		if err != nil {
			t.Fatalf("%s: CheckPermission failed: %v", name, err)
		}
		resp := out.(*iamsdk.AdminCheckResponse)
		if !resp.Allowed {
			t.Fatalf("%s: expected the shared assignment to grant %s", name, iam.PermUserRead)
		}
		if resp.AssignmentID != "" {
			t.Errorf("%s: AssignmentID = %q, want none for an assignment shared with another tenant (%s)", name, resp.AssignmentID, shared.ID)
		}
	}
}

// tenantRoutedAdminStorage keeps one store per tenant and serves each call
// from the store of the tenant bound to its context (the system store when
// none is), as the production tenant-routed KV store does: an assignment
// the system creates lives apart from one a tenant creates.
type tenantRoutedAdminStorage struct {
	stores map[string]*iam.MemoryAdminStorage
}

func (s *tenantRoutedAdminStorage) of(ctx context.Context) *iam.MemoryAdminStorage {
	tenant, ok := tenantctx.Lookup(ctx)
	if !ok || tenant == "" {
		tenant = tenantctx.SystemTenantID
	}
	store, ok := s.stores[tenant]
	if !ok {
		store = iam.NewMemoryAdminStorage()
		s.stores[tenant] = store
	}
	return store
}

func (s *tenantRoutedAdminStorage) CreateAssignment(ctx context.Context, a *iam.AdminAssignment) error {
	return s.of(ctx).CreateAssignment(ctx, a)
}

func (s *tenantRoutedAdminStorage) GetAssignment(ctx context.Context, id string) (*iam.AdminAssignment, error) {
	return s.of(ctx).GetAssignment(ctx, id)
}

func (s *tenantRoutedAdminStorage) UpdateAssignment(ctx context.Context, a *iam.AdminAssignment) error {
	return s.of(ctx).UpdateAssignment(ctx, a)
}

func (s *tenantRoutedAdminStorage) DeleteAssignment(ctx context.Context, id string) error {
	return s.of(ctx).DeleteAssignment(ctx, id)
}

func (s *tenantRoutedAdminStorage) ListAssignments(ctx context.Context, opts iam.ListAdminAssignmentsOptions) ([]*iam.AdminAssignment, error) {
	return s.of(ctx).ListAssignments(ctx, opts)
}

func (s *tenantRoutedAdminStorage) GetUserAssignments(ctx context.Context, userID uint64) ([]*iam.AdminAssignment, error) {
	return s.of(ctx).GetUserAssignments(ctx, userID)
}

func (s *tenantRoutedAdminStorage) ConditionalWrites() error { return nil }

func (s *tenantRoutedAdminStorage) GetAssignmentVersion(ctx context.Context, id string) (*iam.AdminAssignment, []byte, error) {
	return s.of(ctx).GetAssignmentVersion(ctx, id)
}

func (s *tenantRoutedAdminStorage) SwapAssignment(ctx context.Context, a *iam.AdminAssignment, version []byte) ([]byte, bool, error) {
	return s.of(ctx).SwapAssignment(ctx, a, version)
}

func (s *tenantRoutedAdminStorage) DeleteAssignmentVersion(ctx context.Context, id string, version []byte) (bool, error) {
	return s.of(ctx).DeleteAssignmentVersion(ctx, id, version)
}

// A tenant subject's check weighs the shared assignments the system store
// holds as well as its tenant's own (#3738): binding the caller's tenant
// confines what the answer discloses, not which records decide it. A shared
// grant still grants, and a shared denial still beats a tenant-local grant.
func TestHandleIAMAdminCheckPermission_SystemAndTenantStoresBothDecide(t *testing.T) {
	newService := func(t *testing.T) *mockQuicBaaSWithAuthorizedAdmin {
		t.Helper()
		mgr, err := iam.NewAdminManager(iam.AdminManagerOptions{
			AdminStorage:         &tenantRoutedAdminStorage{stores: map[string]*iam.MemoryAdminStorage{}},
			ImpersonationStorage: iam.NewMemoryImpersonationStorage(),
			AuditLogger:          iam.NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(1000)),
			TargetResolver:       embeddedAllowAllTargetResolver{},
		})
		if err != nil {
			t.Fatalf("NewAdminManager failed: %v", err)
		}
		return &mockQuicBaaSWithAuthorizedAdmin{
			admin:  mgr,
			policy: iam.NewPolicyEngine(iam.PolicyEngineOptions{RBACAuthorizer: allowAllAuthorizer{}}),
		}
	}
	sys := tenantctx.WithSystem(context.Background())
	t1 := tenantctx.WithTenant(context.Background(), "t-1")
	ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{ID: "30021", UserID: 30021, TenantID: "t-1"})
	check := func(t *testing.T, svc *mockQuicBaaSWithAuthorizedAdmin) *iamsdk.AdminCheckResponse {
		t.Helper()
		out, err := handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
			Check: &iamsdk.AdminCheckRequest{AdminID: "30022", Permission: string(iam.PermUserRead)},
		})
		if err != nil {
			t.Fatalf("CheckPermission failed: %v", err)
		}
		return out.(*iamsdk.AdminCheckResponse)
	}

	t.Run("shared grant in the system store", func(t *testing.T) {
		svc := newService(t)
		if _, err := svc.admin.CreateAssignment(sys, iam.CreateAdminAssignmentOptions{
			UserID: 30022, AdminRole: iam.AdminRoleUserAdmin, TenantIDs: []string{"t-1", "t-2"}, GrantedBy: "sys",
		}); err != nil {
			t.Fatalf("CreateAssignment failed: %v", err)
		}
		resp := check(t, svc)
		if !resp.Allowed {
			t.Fatalf("expected the shared grant to decide the check: %+v", resp)
		}
		if resp.AssignmentID != "" {
			t.Errorf("AssignmentID = %q, want none for a shared assignment", resp.AssignmentID)
		}
	})

	t.Run("shared denial beats a tenant-local grant", func(t *testing.T) {
		svc := newService(t)
		if _, err := svc.admin.CreateAssignment(sys, iam.CreateAdminAssignmentOptions{
			UserID: 30022, AdminRole: iam.AdminRoleReadOnly, TenantIDs: []string{"t-1", "t-2"},
			DeniedPermissions: []iam.AdminPermission{iam.PermUserRead}, GrantedBy: "sys",
		}); err != nil {
			t.Fatalf("CreateAssignment (shared) failed: %v", err)
		}
		if _, err := svc.admin.CreateAssignment(t1, iam.CreateAdminAssignmentOptions{
			UserID: 30022, AdminRole: iam.AdminRoleUserAdmin, TenantIDs: []string{"t-1"}, GrantedBy: "t-1",
		}); err != nil {
			t.Fatalf("CreateAssignment (local) failed: %v", err)
		}
		resp := check(t, svc)
		if resp.Allowed {
			t.Fatalf("expected the shared denial to win over the tenant-local grant: %+v", resp)
		}
		if resp.DenialReason != "permission user:read not granted" {
			t.Errorf("DenialReason = %q, want the not-granted answer that names no hidden denial", resp.DenialReason)
		}
	})
}

// A host that binds a tenant through transport.ContextWithTenant without an
// auth.Subject may check only in that tenant (#3738): naming another is
// refused, and an omitted tenant is the bound one, so another tenant's
// assignment does not answer.
func TestHandleIAMAdminCheckPermission_TransportTenantWithoutSubjectPinsTarget(t *testing.T) {
	svc := newAuthorizedAdminTestService(t)
	sys := tenantctx.WithSystem(context.Background())
	if _, err := svc.admin.CreateAssignment(sys, iam.CreateAdminAssignmentOptions{
		UserID: 30022, AdminRole: iam.AdminRoleUserAdmin, TenantIDs: []string{"t-2"}, GrantedBy: "sys",
	}); err != nil {
		t.Fatalf("CreateAssignment failed: %v", err)
	}
	ctx := transport.ContextWithTenant(context.Background(), "t-1")

	if _, err := handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
		Check: &iamsdk.AdminCheckRequest{AdminID: "30022", TenantID: "t-2", Permission: string(iam.PermUserRead)},
	}); err == nil {
		t.Fatal("expected naming another tenant than the bound one to be refused")
	}

	out, err := handleIAMAdminCheckPermission(ctx, svc, &embeddedAdminCheckEnvelope{
		Check: &iamsdk.AdminCheckRequest{AdminID: "30022", Permission: string(iam.PermUserRead)},
	})
	if err != nil {
		t.Fatalf("CheckPermission failed: %v", err)
	}
	if out.(*iamsdk.AdminCheckResponse).Allowed {
		t.Fatal("an omitted tenant must mean the bound tenant, where no assignment grants")
	}
}
