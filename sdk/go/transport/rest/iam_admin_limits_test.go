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

package rest

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// newAssignmentStore returns a transport over a REST server that keeps one
// assignment and answers with it, in the server's own field names.
func newAssignmentStore(t *testing.T) *Transport {
	t.Helper()
	stored := map[string]interface{}{"id": "a1"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			stored = map[string]interface{}{"id": "a1"}
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			for _, field := range []string{"denied_permissions", "resource_scopes"} {
				if v, ok := body[field]; ok {
					stored[field] = v
				}
			}
		}
		var reply interface{} = stored
		if r.Method == http.MethodGet && !strings.HasSuffix(r.URL.Path, "/a1") {
			reply = map[string]interface{}{"assignments": []interface{}{stored}, "total": 1}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(server.Close)
	return newTestTransport(t, server)
}

// TestAdminAssignment_LimitsRoundTrip: the limits a create or an update stores
// come back on every response that carries the assignment.
func TestAdminAssignment_LimitsRoundTrip(t *testing.T) {
	ctx := context.Background()
	admin := iam.NewAdminClient(newAssignmentStore(t))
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
		AdminID: "1", RoleID: "tenant_admin", Constraints: assignmentConstraints(),
	})
	assertLimits("create", out, err, assignmentConstraints())
	out, err = admin.GetAssignment(ctx, "a1")
	assertLimits("get", out, err, assignmentConstraints())

	want := assignmentConstraints()
	want.DeniedOperations = []string{"user:read"}
	out, err = admin.UpdateAssignment(ctx, "a1", &iam.UpdateAdminAssignmentRequest{
		Constraints: &iam.AdminConstraints{DeniedOperations: []string{"user:read"}},
	})
	assertLimits("update", out, err, want)

	listed, err := admin.ListAssignments(ctx, &iam.ListAdminAssignmentsRequest{})
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if len(listed.Assignments) != 1 || !reflect.DeepEqual(listed.Assignments[0].Constraints, want) {
		t.Errorf("list: assignments = %+v, want one with %+v", listed.Assignments, want)
	}

	out, err = admin.CreateAssignment(ctx, &iam.CreateAdminAssignmentRequest{AdminID: "1", RoleID: "tenant_admin"})
	assertLimits("create without limits", out, err, nil)
}

// TestAdminAssignment_MapRequestLimits: a map request may carry the limits under
// the server's own names, and one that disagrees with itself or names a limit no
// server stores sends nothing.
func TestAdminAssignment_MapRequestLimits(t *testing.T) {
	denied := []interface{}{"user:delete"}
	scopes := []interface{}{map[string]interface{}{"resource_type": "user", "resource_pattern": "user:eng-*"}}
	for name, tc := range map[string]struct {
		fields    map[string]interface{}
		refused   string
		notStored bool
	}{
		"top level": {fields: map[string]interface{}{"denied_permissions": denied, "resource_scopes": scopes}},
		"disagree": {map[string]interface{}{
			"denied_permissions": []interface{}{"user:read"},
			"constraints":        map[string]interface{}{"denied_operations": denied},
		}, "denied_permissions", false},
		"unknown constraint": {map[string]interface{}{
			"constraints": map[string]interface{}{"denied": denied},
		}, "constraints.denied", true},
	} {
		for _, method := range []string{"CreateAssignment", "UpdateAssignment"} {
			bodies := &[]map[string]interface{}{}
			req := map[string]interface{}{"assignment_id": "a1", "user_id": "1", "role_id": "tenant_admin"}
			maps.Copy(req, tc.fields)
			_, err := requestOverRecorder(t, bodies, method, req)
			if tc.refused == "" {
				if err != nil || len(*bodies) != 1 {
					t.Fatalf("%s: %s = %v, server received %d request(s), want 1", name, method, err, len(*bodies))
				}
				assertAssignmentLimits(t, (*bodies)[0])
				continue
			}
			if err == nil || !strings.Contains(err.Error(), tc.refused) || len(*bodies) != 0 {
				t.Errorf("%s: %s = %v, server received %d request(s); want a refusal naming %s", name, method, err, len(*bodies), tc.refused)
			}
			if got := errors.Is(err, iam.ErrAdminAssignmentFieldNotStored); got != tc.notStored {
				t.Errorf("%s: %s = %v, matches ErrAdminAssignmentFieldNotStored = %v, want %v", name, method, err, got, tc.notStored)
			}
		}
	}
}

// requestOverRecorder sends a raw request to a server that appends each body it
// receives to bodies.
func requestOverRecorder(t *testing.T, bodies *[]map[string]interface{}, method string, req map[string]interface{}) (interface{}, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		*bodies = append(*bodies, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"a1"}`))
	}))
	defer server.Close()
	return newTestTransport(t, server).Request(context.Background(), "quicbaas.IAM.Admin", method, req)
}
