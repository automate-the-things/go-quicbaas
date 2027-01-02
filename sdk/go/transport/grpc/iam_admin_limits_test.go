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

package grpc

import (
	"context"
	stderrors "errors"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// storingAdminAssignmentClient keeps the limits of one assignment, as a server
// does, and returns them on every call.
type storingAdminAssignmentClient struct {
	iampb.IAMServiceClient
	stored *iampb.AdminAssignment
}

func (c *storingAdminAssignmentClient) CreateAdminAssignment(_ context.Context, in *iampb.CreateAdminAssignmentRequest, _ ...grpc.CallOption) (*iampb.AdminAssignment, error) {
	c.stored = &iampb.AdminAssignment{Id: "a1", DeniedPermissions: in.DeniedPermissions, ResourceScopes: in.ResourceScopes}
	return c.stored, nil
}

func (c *storingAdminAssignmentClient) GetAdminAssignment(context.Context, *iampb.GetAdminAssignmentRequest, ...grpc.CallOption) (*iampb.AdminAssignment, error) {
	return c.stored, nil
}

func (c *storingAdminAssignmentClient) UpdateAdminAssignment(_ context.Context, in *iampb.UpdateAdminAssignmentRequest, _ ...grpc.CallOption) (*iampb.AdminAssignment, error) {
	for _, path := range in.GetUpdateMask().GetPaths() {
		switch path {
		case "denied_permissions":
			c.stored.DeniedPermissions = in.DeniedPermissions
		case "resource_scopes":
			c.stored.ResourceScopes = in.ResourceScopes
		}
	}
	return c.stored, nil
}

func (c *storingAdminAssignmentClient) ListAdminAssignments(context.Context, *iampb.ListAdminAssignmentsRequest, ...grpc.CallOption) (*iampb.AdminAssignmentList, error) {
	return &iampb.AdminAssignmentList{Assignments: []*iampb.AdminAssignment{c.stored}, Total: 1}, nil
}

// TestAdminAssignment_LimitsRoundTrip: the limits a create or an update stores
// come back on every response that carries the assignment.
func TestAdminAssignment_LimitsRoundTrip(t *testing.T) {
	ctx := context.Background()
	h, client := &iamHandler{}, &storingAdminAssignmentClient{}
	assertLimits := func(call string, out interface{}, err error, want *iam.AdminConstraints) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s failed: %v", call, err)
		}
		if got := out.(*iam.AdminAssignment).Constraints; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Constraints = %+v, want %+v", call, got, want)
		}
	}
	byID := map[string]interface{}{"assignment_id": "a1"}

	out, err := h.handleCreateAdminAssignment(ctx, client, &iam.CreateAdminAssignmentRequest{
		AdminID: "1", RoleID: "tenant_admin", Constraints: assignmentConstraints(),
	})
	assertLimits("create", out, err, assignmentConstraints())
	out, err = h.handleGetAdminAssignment(ctx, client, byID)
	assertLimits("get", out, err, assignmentConstraints())

	want := assignmentConstraints()
	want.DeniedOperations = []string{"user:read"}
	out, err = h.handleUpdateAdminAssignment(ctx, client, &updateAssignmentEnvelope{
		AssignmentID: "a1",
		Update:       &iam.UpdateAdminAssignmentRequest{Constraints: &iam.AdminConstraints{DeniedOperations: []string{"user:read"}}},
	})
	assertLimits("update", out, err, want)

	out, err = h.handleListAdminAssignments(ctx, client, map[string]interface{}{})
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	assignments := out.(*iam.ListAdminAssignmentsResponse).Assignments
	if len(assignments) != 1 || !reflect.DeepEqual(assignments[0].Constraints, want) {
		t.Errorf("list: assignments = %+v, want one with %+v", assignments, want)
	}

	out, err = h.handleCreateAdminAssignment(ctx, client, &iam.CreateAdminAssignmentRequest{AdminID: "1", RoleID: "tenant_admin"})
	assertLimits("create without limits", out, err, nil)
}

// callWithLimits sends a create and an update that carry fields, and hands
// check the limits that reached the wire. Both are nil when nothing did.
func callWithLimits(fields map[string]interface{}, check func(call string, denied []string, scopes []*iampb.ResourceScope, sent bool, err error)) {
	for _, call := range []string{"create", "update"} {
		client := &recordingAdminAssignmentClient{}
		req := map[string]interface{}{"id": "a1", "user_id": "1", "role_id": "tenant_admin"}
		for k, v := range fields {
			req[k] = v
		}
		if call == "create" {
			_, err := (&iamHandler{}).handleCreateAdminAssignment(context.Background(), client, req)
			check(call, client.create.GetDeniedPermissions(), client.create.GetResourceScopes(), client.create != nil, err)
			continue
		}
		_, err := (&iamHandler{}).handleUpdateAdminAssignment(context.Background(), client, req)
		check(call, client.update.GetDeniedPermissions(), client.update.GetResourceScopes(), client.update != nil, err)
	}
}

// TestAdminAssignment_TopLevelLimits: a map request may carry the limits under
// the server's own names, alone or next to constraints that say the same.
func TestAdminAssignment_TopLevelLimits(t *testing.T) {
	denied := []interface{}{"user:delete"}
	scopes := []interface{}{map[string]interface{}{"resource_type": "user", "resource_pattern": "user:eng-*"}}
	for name, fields := range map[string]map[string]interface{}{
		"top level only": {"denied_permissions": denied, "resource_scopes": scopes},
		"typed list":     {"denied_permissions": []string{"user:delete"}, "resource_scopes": scopes},
		"both agree":     {"denied_permissions": denied, "resource_scopes": scopes, "constraints": assignmentConstraints()},
	} {
		callWithLimits(fields, func(call string, denied []string, scopes []*iampb.ResourceScope, _ bool, err error) {
			if err != nil {
				t.Errorf("%s: %s failed: %v", name, call, err)
				return
			}
			assertAssignmentLimits(t, denied, scopes)
		})
	}
}

// TestAdminAssignment_RefusesLimitsItCannotSend: a map request whose limits
// disagree, are malformed or have an unknown name sends nothing.
func TestAdminAssignment_RefusesLimitsItCannotSend(t *testing.T) {
	for name, tc := range map[string]struct {
		fields    map[string]interface{}
		names     string
		notStored bool
	}{
		"denied permissions disagree": {map[string]interface{}{
			"denied_permissions": []interface{}{"user:read"}, "constraints": assignmentConstraints(),
		}, "denied_permissions", false},
		"resource scopes disagree": {map[string]interface{}{
			"resource_scopes": []interface{}{map[string]interface{}{"resource_type": "user", "resource_pattern": "*"}},
			"constraints":     assignmentConstraints(),
		}, "resource_scopes", false},
		"denied permission is not a string": {map[string]interface{}{
			"denied_permissions": []interface{}{"user:read", 5},
		}, "denied_permissions", false},
		"unknown constraint": {map[string]interface{}{
			"constraints": map[string]interface{}{"denied_permissions": []interface{}{"user:read"}},
		}, "constraints.denied_permissions", true},
		"unknown resource filter name": {map[string]interface{}{
			"constraints": map[string]interface{}{"resource_filters": []interface{}{map[string]interface{}{"type": "user", "patern": "x"}}},
		}, "constraints.resource_filters.patern", true},
		"unknown resource scope name": {map[string]interface{}{
			"resource_scopes": []interface{}{map[string]interface{}{"resource_type": "user", "pattern": "x"}},
		}, "resource_scopes.pattern", true},
		"approvers": {map[string]interface{}{"approver_ids": []interface{}{"2"}}, "approver_ids", true},
	} {
		callWithLimits(tc.fields, func(call string, _ []string, _ []*iampb.ResourceScope, sent bool, err error) {
			if sent {
				t.Errorf("%s: %s reached the wire", name, call)
			}
			if !errors.IsInvalidInput(err) || !strings.Contains(err.Error(), tc.names) {
				t.Errorf("%s: %s err = %v, want an invalid input naming %s", name, call, err, tc.names)
			}
			if got := stderrors.Is(err, iam.ErrAdminAssignmentFieldNotStored); got != tc.notStored {
				t.Errorf("%s: %s err = %v, matches ErrAdminAssignmentFieldNotStored = %v, want %v", name, call, err, got, tc.notStored)
			}
		})
	}
}
