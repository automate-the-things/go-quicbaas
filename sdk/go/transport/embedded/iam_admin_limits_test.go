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
	"reflect"
	"testing"

	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func storedAdminConstraints() *iamsdk.AdminConstraints {
	return &iamsdk.AdminConstraints{
		DeniedOperations: []string{string(iam.PermUserDelete)},
		ResourceFilters:  []iamsdk.ResourceFilter{{Type: "user", Pattern: "user:eng-*"}},
	}
}

// TestAdminAssignment_DoesNotRetainTheRequest: a caller that reuses its request
// after a create or an update does not change the stored assignment.
func TestAdminAssignment_DoesNotRetainTheRequest(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	svc, mgr := newAdminTestService(t)
	tenantsOf := func(id string) []string {
		t.Helper()
		stored, err := mgr.GetAssignment(ctx, id)
		if err != nil {
			t.Fatalf("GetAssignment failed: %v", err)
		}
		return stored.TenantIDs
	}

	tenants := []string{"t-1", "t-2"}
	metadata := map[string]string{"k": "v"}
	out, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30021", RoleID: string(iam.AdminRoleTenantAdmin), GrantedBy: "owner",
			TenantIDs: tenants, Metadata: metadata,
		},
	})
	if err != nil {
		t.Fatalf("handleIAMAdminCreateAssignment failed: %v", err)
	}
	id := out.(*iamsdk.AdminAssignment).ID
	tenants[0], metadata["k"] = "t-9", "changed"
	if got := tenantsOf(id); !reflect.DeepEqual(got, []string{"t-1", "t-2"}) {
		t.Errorf("TenantIDs after the caller changed its create list = %v, want [t-1 t-2]", got)
	}
	if stored, err := mgr.GetAssignment(ctx, id); err != nil || stored.Metadata["k"] != "v" {
		t.Errorf("stored = %+v, %v; want metadata k=v", stored, err)
	}

	tenants = []string{"t-2"}
	updateStoredAssignment(t, svc, mgr, id, &iamsdk.UpdateAdminAssignmentRequest{TenantIDs: tenants})
	tenants[0] = "t-9"
	if got := tenantsOf(id); !reflect.DeepEqual(got, []string{"t-2"}) {
		t.Errorf("TenantIDs after the caller changed its update list = %v, want [t-2]", got)
	}
}

// TestAdminAssignment_LimitsRoundTrip: the limits a create or an update stores
// come back on every response that carries the assignment.
func TestAdminAssignment_LimitsRoundTrip(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	svc, _ := newAdminTestService(t)
	assertLimits := func(call string, out interface{}, err error, want *iamsdk.AdminConstraints) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s failed: %v", call, err)
		}
		if got := out.(*iamsdk.AdminAssignment).Constraints; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Constraints = %+v, want %+v", call, got, want)
		}
	}

	created, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30021", RoleID: string(iam.AdminRoleTenantAdmin), GrantedBy: "owner",
			Constraints: storedAdminConstraints(),
		},
	})
	assertLimits("create", created, err, storedAdminConstraints())
	id := created.(*iamsdk.AdminAssignment).ID

	got, err := handleIAMAdminGetAssignment(ctx, svc, &embeddedAssignmentIDEnvelope{AssignmentID: id})
	assertLimits("get", got, err, storedAdminConstraints())

	changed := &iamsdk.AdminConstraints{DeniedOperations: []string{string(iam.PermUserRead)}}
	updated, err := handleIAMAdminUpdateAssignment(ctx, svc, &embeddedUpdateAssignmentEnvelope{
		AssignmentID: id, Update: &iamsdk.UpdateAdminAssignmentRequest{Constraints: changed},
	})
	want := storedAdminConstraints()
	want.DeniedOperations = changed.DeniedOperations
	assertLimits("update", updated, err, want)

	listed, err := handleIAMAdminListAssignments(ctx, svc, &embeddedListAssignmentsEnvelope{Filter: &iamsdk.ListAdminAssignmentsRequest{}})
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	assignments := listed.(*iamsdk.ListAdminAssignmentsResponse).Assignments
	if len(assignments) != 1 || !reflect.DeepEqual(assignments[0].Constraints, want) {
		t.Errorf("list: assignments = %+v, want one with %+v", assignments, want)
	}

	unlimited, err := handleIAMAdminCreateAssignment(ctx, svc, &embeddedCreateAssignmentEnvelope{
		CreateAdminAssignmentRequest: &iamsdk.CreateAdminAssignmentRequest{
			AdminID: "30022", RoleID: string(iam.AdminRoleTenantAdmin), GrantedBy: "owner",
		},
	})
	assertLimits("create without limits", unlimited, err, nil)
}

// TestAdminAssignment_RefusalKeepsItsIdentity: a constraint the handler refuses
// matches the SDK's sentinel, like the refusal of every other transport.
func TestAdminAssignment_RefusalKeepsItsIdentity(t *testing.T) {
	svc, _ := newAdminTestService(t)
	_, err := handleIAMAdminUpdateAssignment(tenantctx.WithSystem(context.Background()), svc, &embeddedUpdateAssignmentEnvelope{
		AssignmentID: "a1",
		Update:       &iamsdk.UpdateAdminAssignmentRequest{Constraints: &iamsdk.AdminConstraints{RequireTicket: true}},
	})
	if !errors.Is(err, iamsdk.ErrAdminAssignmentFieldNotStored) {
		t.Errorf("err = %v, want ErrAdminAssignmentFieldNotStored", err)
	}
	var refused *iamsdk.AdminAssignmentFieldNotStoredError
	if !errors.As(err, &refused) || !reflect.DeepEqual(refused.Fields, []string{"constraints.require_ticket"}) {
		t.Errorf("err = %v, want the refused field named", err)
	}
	var invalid *InvalidRequestTypeError
	if !errors.As(err, &invalid) || invalid.Method != "UpdateAssignment" {
		t.Errorf("err = %v, want *InvalidRequestTypeError for UpdateAssignment", err)
	}
}
