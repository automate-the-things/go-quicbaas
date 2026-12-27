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
	"reflect"
	"testing"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// unstoredConstraints sets every constraint no server stores, next to one it
// does store.
func unstoredConstraints() *AdminConstraints {
	return &AdminConstraints{
		TimeWindows:        []TimeWindow{{Start: "09:00", End: "17:00"}},
		IPAllowlist:        []string{"192.0.2.0/24"},
		MaxDailyOperations: 5,
		RequireTicket:      true,
		AllowedOperations:  []string{"user:read"},
		DeniedOperations:   []string{"user:delete"},
		ResourceFilters:    []ResourceFilter{{Type: "user", Pattern: "*", Tags: map[string]string{"k": "v"}}},
	}
}

var unstoredConstraintFields = []string{
	"constraints.time_windows",
	"constraints.ip_allowlist",
	"constraints.max_daily_operations",
	"constraints.require_ticket",
	"constraints.allowed_operations",
	"constraints.resource_filters.tags",
}

func assertAdminFieldsRefused(t *testing.T, err error, want []string) {
	t.Helper()
	if !errors.Is(err, ErrAdminAssignmentFieldNotStored) {
		t.Fatalf("err = %v, want ErrAdminAssignmentFieldNotStored", err)
	}
	var refused *AdminAssignmentFieldNotStoredError
	if !errors.As(err, &refused) || !reflect.DeepEqual(refused.Fields, want) {
		t.Fatalf("err = %v, want AdminAssignmentFieldNotStoredError%v", err, want)
	}
}

// TestAdminAssignment_RefusesUnstoredLimits proves a create or update that
// asks for a limit no server stores is refused before dispatch, naming the
// fields.
func TestAdminAssignment_RefusesUnstoredLimits(t *testing.T) {
	yes := true
	create := func(change func(*CreateAdminAssignmentRequest)) func(AdminClient) error {
		return func(c AdminClient) error {
			req := &CreateAdminAssignmentRequest{AdminID: "1", RoleID: "tenant_admin"}
			change(req)
			_, err := c.CreateAssignment(context.Background(), req)
			return err
		}
	}
	update := func(req *UpdateAdminAssignmentRequest) func(AdminClient) error {
		return func(c AdminClient) error {
			_, err := c.UpdateAssignment(context.Background(), "a1", req)
			return err
		}
	}
	for _, tc := range []struct {
		name   string
		call   func(AdminClient) error
		fields []string
	}{
		{"create requires MFA", create(func(r *CreateAdminAssignmentRequest) { r.RequiresMFA = true }), []string{"requires_mfa"}},
		{"create requires approval", create(func(r *CreateAdminAssignmentRequest) { r.RequiresApproval = true }), []string{"requires_approval"}},
		{"create approvers", create(func(r *CreateAdminAssignmentRequest) { r.ApproverIDs = []string{"2"} }), []string{"approver_ids"}},
		{"create constraints", create(func(r *CreateAdminAssignmentRequest) { r.Constraints = unstoredConstraints() }), unstoredConstraintFields},
		{"update requires MFA", update(&UpdateAdminAssignmentRequest{RequiresMFA: &yes}), []string{"requires_mfa"}},
		{"update constraints", update(&UpdateAdminAssignmentRequest{Constraints: unstoredConstraints()}), unstoredConstraintFields},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			mt := &mockTransport{
				requestFunc: func(context.Context, string, string, interface{}) (interface{}, error) {
					calls++
					return &AdminAssignment{}, nil
				},
			}
			assertAdminFieldsRefused(t, tc.call(NewAdminClient(mt)), tc.fields)
			if calls != 0 {
				t.Fatalf("transport called %d time(s), want none", calls)
			}
		})
	}
}

// TestErrAdminAssignmentFieldNotStored_OwnIdentity proves the refusal is an
// invalid-input error, and that no other invalid input matches its sentinel.
func TestErrAdminAssignmentFieldNotStored_OwnIdentity(t *testing.T) {
	client := NewAdminClient(&mockTransport{})
	_, refused := client.CreateAssignment(context.Background(), &CreateAdminAssignmentRequest{
		AdminID: "1", RoleID: "tenant_admin", RequiresMFA: true,
	})
	assertAdminFieldsRefused(t, refused, []string{"requires_mfa"})
	if !sdkerrors.IsInvalidInput(refused) {
		t.Errorf("err = %v, want an invalid-input error", refused)
	}

	_, other := client.UpdateAssignment(context.Background(), "", &UpdateAdminAssignmentRequest{})
	if !sdkerrors.IsInvalidInput(other) {
		t.Fatalf("err = %v, want an invalid-input error for an empty ID", other)
	}
	if errors.Is(other, ErrAdminAssignmentFieldNotStored) {
		t.Errorf("err = %v matches ErrAdminAssignmentFieldNotStored, want it not to", other)
	}
}

// TestAdminAssignment_StoredLimitsDispatch proves the limits a server stores,
// and an explicit "MFA not required", are not refused.
func TestAdminAssignment_StoredLimitsDispatch(t *testing.T) {
	no := false
	calls := 0
	mt := &mockTransport{
		requestFunc: func(context.Context, string, string, interface{}) (interface{}, error) {
			calls++
			return &AdminAssignment{}, nil
		},
	}
	stored := &AdminConstraints{
		DeniedOperations: []string{"user:delete"},
		ResourceFilters:  []ResourceFilter{{Type: "user", Pattern: "*"}},
	}
	client := NewAdminClient(mt)
	if _, err := client.CreateAssignment(context.Background(), &CreateAdminAssignmentRequest{
		AdminID: "1", RoleID: "tenant_admin", Constraints: stored,
	}); err != nil {
		t.Fatalf("CreateAssignment: %v", err)
	}
	if _, err := client.UpdateAssignment(context.Background(), "a1", &UpdateAdminAssignmentRequest{
		RequiresMFA: &no, Constraints: stored,
	}); err != nil {
		t.Fatalf("UpdateAssignment: %v", err)
	}
	if calls != 2 {
		t.Fatalf("transport called %d time(s), want 2", calls)
	}
}

func TestDecodeAdminLimits(t *testing.T) {
	filter := map[string]interface{}{"type": "user", "pattern": "user:eng-*"}
	for _, tc := range []struct {
		name string
		in   interface{}
		want *AdminLimits
	}{
		{"none", nil, &AdminLimits{}},
		{"empty", map[string]interface{}{}, &AdminLimits{}},
		{"both", map[string]interface{}{
			"denied_operations": []interface{}{"user:delete", ""},
			"resource_filters":  []interface{}{filter},
		}, &AdminLimits{
			DeniedPermissions: []string{"user:delete"},
			ResourceScopes:    []AdminResourceScope{{ResourceType: "user", ResourcePattern: "user:eng-*"}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeAdminLimits("op", tc.in)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("DecodeAdminLimits() = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}

	t.Run("unstored", func(t *testing.T) {
		_, err := DecodeAdminLimits("op", unstoredConstraints())
		assertAdminFieldsRefused(t, err, unstoredConstraintFields)
	})
	t.Run("not an object", func(t *testing.T) {
		if _, err := DecodeAdminLimits("op", "text"); err == nil {
			t.Fatal("expected an error")
		}
	})
	t.Run("not encodable", func(t *testing.T) {
		if _, err := DecodeAdminLimits("op", make(chan int)); err == nil {
			t.Fatal("expected an error")
		}
	})
}
