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

package grpc

import (
	"context"
	stderrors "errors"
	"reflect"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// recordingAdminAssignmentClient records the admin assignment requests that
// reach the wire.
type recordingAdminAssignmentClient struct {
	iampb.IAMServiceClient
	create *iampb.CreateAdminAssignmentRequest
	update *iampb.UpdateAdminAssignmentRequest
}

func (c *recordingAdminAssignmentClient) CreateAdminAssignment(_ context.Context, in *iampb.CreateAdminAssignmentRequest, _ ...grpc.CallOption) (*iampb.AdminAssignment, error) {
	c.create = in
	return &iampb.AdminAssignment{Id: "a1", UserId: in.UserId, TenantIds: in.TenantIds}, nil
}

func (c *recordingAdminAssignmentClient) UpdateAdminAssignment(_ context.Context, in *iampb.UpdateAdminAssignmentRequest, _ ...grpc.CallOption) (*iampb.AdminAssignment, error) {
	c.update = in
	return &iampb.AdminAssignment{Id: in.Id, TenantIds: in.TenantIds}, nil
}

func TestIAMHandler_AdminAssignment_CarriesTenantIDs(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		client := &recordingAdminAssignmentClient{}
		req := &iam.CreateAdminAssignmentRequest{AdminID: "1", RoleID: "tenant_admin", GrantedBy: "a", TenantIDs: []string{"t1"}}
		if _, err := (&iamHandler{}).handleCreateAdminAssignment(context.Background(), client, req); err != nil {
			t.Fatalf("handleCreateAdminAssignment() = %v", err)
		}
		if client.create == nil || !reflect.DeepEqual(client.create.TenantIds, []string{"t1"}) {
			t.Fatalf("tenant_ids did not reach the wire on create: %v", client.create)
		}
	})

	t.Run("update", func(t *testing.T) {
		client := &recordingAdminAssignmentClient{}
		req := map[string]interface{}{
			"assignment_id": "a1",
			"update":        map[string]interface{}{"tenant_ids": []interface{}{"t2"}},
		}
		if _, err := (&iamHandler{}).handleUpdateAdminAssignment(context.Background(), client, req); err != nil {
			t.Fatalf("handleUpdateAdminAssignment() = %v", err)
		}
		if client.update == nil || !reflect.DeepEqual(client.update.TenantIds, []string{"t2"}) {
			t.Fatalf("tenant_ids did not reach the wire on update: %v", client.update)
		}
	})
}

// updateAssignmentEnvelope mirrors the JSON shape the SDK admin client sends.
type updateAssignmentEnvelope struct {
	AssignmentID string                            `json:"assignment_id"`
	Update       *iam.UpdateAdminAssignmentRequest `json:"update"`
}

// recordAssignmentUpdate returns the request an SDK update puts on the wire.
func recordAssignmentUpdate(t *testing.T, update *iam.UpdateAdminAssignmentRequest) *iampb.UpdateAdminAssignmentRequest {
	t.Helper()
	client := &recordingAdminAssignmentClient{}
	req := &updateAssignmentEnvelope{AssignmentID: "a1", Update: update}
	if _, err := (&iamHandler{}).handleUpdateAdminAssignment(context.Background(), client, req); err != nil {
		t.Fatalf("handleUpdateAdminAssignment() = %v", err)
	}
	if client.update == nil {
		t.Fatal("no update reached the wire")
	}
	return client.update
}

func assertAssignmentLimits(t *testing.T, denied []string, scopes []*iampb.ResourceScope) {
	t.Helper()
	if !reflect.DeepEqual(denied, []string{"user:delete"}) {
		t.Errorf("denied_permissions = %v, want [user:delete]", denied)
	}
	if len(scopes) != 1 || scopes[0].GetResourceType() != "user" || scopes[0].GetResourcePattern() != "user:eng-*" {
		t.Errorf("resource_scopes = %v, want user user:eng-*", scopes)
	}
}

func assignmentConstraints() *iam.AdminConstraints {
	return &iam.AdminConstraints{
		DeniedOperations: []string{"user:delete"},
		ResourceFilters:  []iam.ResourceFilter{{Type: "user", Pattern: "user:eng-*"}},
	}
}

func TestUpdateAdminAssignment_KeepsActiveAndExpiry(t *testing.T) {
	got := recordAssignmentUpdate(t, &iam.UpdateAdminAssignmentRequest{Permissions: []string{"user:read"}})
	if !reflect.DeepEqual(got.GetPermissions(), []string{"user:read"}) {
		t.Errorf("permissions = %v", got.GetPermissions())
	}
	if paths := got.GetUpdateMask().GetPaths(); !reflect.DeepEqual(paths, []string{"permissions"}) {
		t.Errorf("update_mask = %v, want [permissions]", paths)
	}
	if got.GetExpiresAt() != nil {
		t.Errorf("expires_at = %v, want absent", got.GetExpiresAt())
	}
}

func TestUpdateAdminAssignment_SendsWhatTheCallerSet(t *testing.T) {
	expiry := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	for status, want := range map[iam.AdminAssignmentStatus]bool{
		iam.AdminAssignmentStatusActive:    true,
		iam.AdminAssignmentStatusSuspended: false,
	} {
		got := recordAssignmentUpdate(t, &iam.UpdateAdminAssignmentRequest{
			Status: &status, ExpiresAt: expiry, Constraints: assignmentConstraints(),
		})
		if got.GetActive() != want {
			t.Errorf("status %v: active = %v, want %v", status, got.GetActive(), want)
		}
		wantMask := []string{"denied_permissions", "resource_scopes", "expires_at", "active"}
		if paths := got.GetUpdateMask().GetPaths(); !reflect.DeepEqual(paths, wantMask) {
			t.Errorf("status %v: update_mask = %v, want %v", status, paths, wantMask)
		}
		if !got.GetExpiresAt().AsTime().Equal(expiry) {
			t.Errorf("expires_at = %v, want %v", got.GetExpiresAt(), expiry)
		}
		assertAssignmentLimits(t, got.GetDeniedPermissions(), got.GetResourceScopes())
	}
}

// TestUpdateAdminAssignment_TopLevelActive: a caller that sends active itself,
// not under update, keeps working.
func TestUpdateAdminAssignment_TopLevelActive(t *testing.T) {
	for _, want := range []bool{true, false} {
		client := &recordingAdminAssignmentClient{}
		req := map[string]interface{}{"id": "a1", "active": want}
		if _, err := (&iamHandler{}).handleUpdateAdminAssignment(context.Background(), client, req); err != nil {
			t.Fatalf("handleUpdateAdminAssignment() = %v", err)
		}
		if client.update.GetActive() != want {
			t.Errorf("active = %v, want %v", client.update.GetActive(), want)
		}
		if paths := client.update.GetUpdateMask().GetPaths(); !reflect.DeepEqual(paths, []string{"active"}) {
			t.Errorf("update_mask = %v, want [active]", paths)
		}
	}
}

// TestUpdateAdminAssignment_SerializedMask: the mask is on the wire, so the
// server can tell an active the caller left out from active=false. An update
// that sets nothing still sends one.
func TestUpdateAdminAssignment_SerializedMask(t *testing.T) {
	suspended := iam.AdminAssignmentStatusSuspended
	for name, tc := range map[string]struct {
		update *iam.UpdateAdminAssignmentRequest
		want   []string
	}{
		"active left out": {&iam.UpdateAdminAssignmentRequest{Permissions: []string{"user:read"}}, []string{"permissions"}},
		"active false":    {&iam.UpdateAdminAssignmentRequest{Status: &suspended}, []string{"active"}},
		"nothing set":     {&iam.UpdateAdminAssignmentRequest{}, nil},
	} {
		wire, err := proto.Marshal(recordAssignmentUpdate(t, tc.update))
		if err != nil {
			t.Fatalf("%s: Marshal() = %v", name, err)
		}
		got := &iampb.UpdateAdminAssignmentRequest{}
		if err := proto.Unmarshal(wire, got); err != nil {
			t.Fatalf("%s: Unmarshal() = %v", name, err)
		}
		if got.GetUpdateMask() == nil || !reflect.DeepEqual(got.GetUpdateMask().GetPaths(), tc.want) {
			t.Errorf("%s: update_mask = %v, want %v", name, got.GetUpdateMask(), tc.want)
		}
		if got.GetActive() {
			t.Errorf("%s: active = true", name)
		}
	}
}

func TestUpdateAdminAssignment_NarrowsTenants(t *testing.T) {
	got := recordAssignmentUpdate(t, &iam.UpdateAdminAssignmentRequest{TenantIDs: []string{"t1"}})
	if !reflect.DeepEqual(got.GetTenantIds(), []string{"t1"}) {
		t.Errorf("tenant_ids = %v, want [t1]", got.GetTenantIds())
	}
}

func TestCreateAdminAssignment_KeepsLimits(t *testing.T) {
	expiry := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	client := &recordingAdminAssignmentClient{}
	req := &iam.CreateAdminAssignmentRequest{
		AdminID: "1", RoleID: "tenant_admin", GrantedBy: "a",
		ExpiresAt: expiry, Constraints: assignmentConstraints(),
	}
	if _, err := (&iamHandler{}).handleCreateAdminAssignment(context.Background(), client, req); err != nil {
		t.Fatalf("handleCreateAdminAssignment() = %v", err)
	}
	if !client.create.GetExpiresAt().AsTime().Equal(expiry) {
		t.Errorf("expires_at = %v, want %v", client.create.GetExpiresAt(), expiry)
	}
	assertAssignmentLimits(t, client.create.GetDeniedPermissions(), client.create.GetResourceScopes())

	client = &recordingAdminAssignmentClient{}
	req = &iam.CreateAdminAssignmentRequest{AdminID: "1", RoleID: "tenant_admin", GrantedBy: "a"}
	if _, err := (&iamHandler{}).handleCreateAdminAssignment(context.Background(), client, req); err != nil {
		t.Fatalf("handleCreateAdminAssignment() = %v", err)
	}
	if client.create.GetExpiresAt() != nil {
		t.Errorf("expires_at = %v, want absent", client.create.GetExpiresAt())
	}
}

// TestAdminAssignment_RefusesUnstoredLimits: the SDK client refuses a limit no
// server stores before this transport sees a request (it has no connection
// here), and the transport refuses an unstored constraint handed to it
// directly.
func TestAdminAssignment_RefusesUnstoredLimits(t *testing.T) {
	yes := true
	admin := iam.NewAdminClient(&Transport{})
	_, createErr := admin.CreateAssignment(context.Background(), &iam.CreateAdminAssignmentRequest{
		AdminID: "1", RoleID: "tenant_admin", RequiresMFA: true, RequiresApproval: true,
	})
	_, updateErr := admin.UpdateAssignment(context.Background(), "a1", &iam.UpdateAdminAssignmentRequest{RequiresMFA: &yes})
	for call, err := range map[string]error{"create": createErr, "update": updateErr} {
		if !stderrors.Is(err, iam.ErrAdminAssignmentFieldNotStored) {
			t.Errorf("%s: err = %v, want ErrAdminAssignmentFieldNotStored", call, err)
		}
	}

	client := &recordingAdminAssignmentClient{}
	unstored := &iam.AdminConstraints{IPAllowlist: []string{"192.0.2.0/24"}}

	_, err := (&iamHandler{}).handleCreateAdminAssignment(context.Background(), client, &iam.CreateAdminAssignmentRequest{
		AdminID: "1", RoleID: "tenant_admin", GrantedBy: "a", Constraints: unstored,
	})
	if !stderrors.Is(err, iam.ErrAdminAssignmentFieldNotStored) {
		t.Errorf("create: err = %v, want ErrAdminAssignmentFieldNotStored", err)
	}
	_, err = (&iamHandler{}).handleUpdateAdminAssignment(context.Background(), client, &updateAssignmentEnvelope{
		AssignmentID: "a1", Update: &iam.UpdateAdminAssignmentRequest{Constraints: unstored},
	})
	if !stderrors.Is(err, iam.ErrAdminAssignmentFieldNotStored) {
		t.Errorf("update: err = %v, want ErrAdminAssignmentFieldNotStored", err)
	}
	for _, bad := range []map[string]interface{}{
		{"id": "a1", "expires_at": "not a time"},
		{"id": "a1", "expires_at": 7},
	} {
		if _, err := (&iamHandler{}).handleUpdateAdminAssignment(context.Background(), client, bad); err == nil {
			t.Errorf("update with expires_at %v: expected an error", bad["expires_at"])
		}
		if _, err := (&iamHandler{}).handleCreateAdminAssignment(context.Background(), client, bad); err == nil {
			t.Errorf("create with expires_at %v: expected an error", bad["expires_at"])
		}
	}
	if client.create != nil || client.update != nil {
		t.Error("a refused request reached the wire")
	}
}
