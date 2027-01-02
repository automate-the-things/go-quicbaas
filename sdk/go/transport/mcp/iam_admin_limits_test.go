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

package mcp

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// TestAdminAssignment_LimitsRoundTrip: the limits a create or an update stores
// come back on every response that carries the assignment.
func TestAdminAssignment_LimitsRoundTrip(t *testing.T) {
	const prefix = "quicbaas_iam_admin_assignment_"
	stored := map[string]interface{}{}
	tr, _, cleanup := newMultiToolMCPServer(t,
		[]string{prefix + "create", prefix + "get", prefix + "update", prefix + "list"},
		func(_ *testing.T, tool string, args map[string]interface{}) map[string]interface{} {
			switch tool {
			case prefix + "list":
				return map[string]interface{}{"assignments": []interface{}{stored}, "count": 1}
			case prefix + "create":
				stored = map[string]interface{}{"id": "a1", "admin_role": "tenant_admin"}
			}
			for _, field := range []string{"denied_permissions", "resource_scopes"} {
				if v, ok := args[field]; ok {
					stored[field] = v
				}
			}
			return stored
		})
	defer cleanup()

	ctx := context.Background()
	admin := iam.NewAdminClient(tr)
	limits := func(denied string) *iam.AdminConstraints {
		return &iam.AdminConstraints{
			DeniedOperations: []string{denied},
			ResourceFilters:  []iam.ResourceFilter{{Type: "user", Pattern: "user:eng-*"}},
		}
	}
	assertLimits := func(call string, got *iam.AdminAssignment, err error, want *iam.AdminConstraints) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s failed: %v", call, err)
		}
		if !reflect.DeepEqual(got.Constraints, want) {
			t.Errorf("%s: Constraints = %+v, want %+v", call, got.Constraints, want)
		}
	}

	out, err := admin.CreateAssignment(ctx, &iam.CreateAdminAssignmentRequest{
		AdminID: "1", RoleID: "tenant_admin", Constraints: limits("user:delete"),
	})
	assertLimits("create", out, err, limits("user:delete"))
	out, err = admin.GetAssignment(ctx, "a1")
	assertLimits("get", out, err, limits("user:delete"))
	out, err = admin.UpdateAssignment(ctx, "a1", &iam.UpdateAdminAssignmentRequest{
		Constraints: &iam.AdminConstraints{DeniedOperations: []string{"user:read"}},
	})
	assertLimits("update", out, err, limits("user:read"))

	listed, err := admin.ListAssignments(ctx, &iam.ListAdminAssignmentsRequest{})
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if len(listed.Assignments) != 1 || !reflect.DeepEqual(listed.Assignments[0].Constraints, limits("user:read")) {
		t.Errorf("list: assignments = %+v, want one with %+v", listed.Assignments, limits("user:read"))
	}

	out, err = admin.CreateAssignment(ctx, &iam.CreateAdminAssignmentRequest{AdminID: "1", RoleID: "tenant_admin"})
	assertLimits("create without limits", out, err, nil)
}

// TestAdminAssignment_RefusesLimitsItCannotSend: a map request whose limits
// disagree or have an unknown name is refused before a tool is called.
func TestAdminAssignment_RefusesLimitsItCannotSend(t *testing.T) {
	h := newIAMHandlerForTest(t)
	for name, tc := range map[string]struct {
		fields    map[string]interface{}
		names     string
		notStored bool
	}{
		"disagree": {map[string]interface{}{
			"denied_permissions": []interface{}{"user:read"},
			"constraints":        map[string]interface{}{"denied_operations": []interface{}{"user:delete"}},
		}, "denied_permissions", false},
		"unknown constraint": {map[string]interface{}{
			"constraints": map[string]interface{}{"denied": []interface{}{"user:delete"}},
		}, "constraints.denied", true},
	} {
		for _, method := range []string{"CreateAssignment", "UpdateAssignment"} {
			_, err := h.transformRequest("quicbaas.IAM.Admin", method, tc.fields)
			if err == nil || !strings.Contains(err.Error(), tc.names) {
				t.Errorf("%s: %s err = %v, want a refusal naming %s", name, method, err, tc.names)
			}
			if got := errors.Is(err, iam.ErrAdminAssignmentFieldNotStored); got != tc.notStored {
				t.Errorf("%s: %s err = %v, matches ErrAdminAssignmentFieldNotStored = %v, want %v", name, method, err, got, tc.notStored)
			}
		}
	}
}
