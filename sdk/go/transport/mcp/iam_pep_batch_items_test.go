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
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// pepItemsArgs turns an SDK request into tool arguments the way they reach
// the handler: as the JSON of the SDK struct.
func pepItemsArgs(t *testing.T, req interface{}) map[string]interface{} {
	t.Helper()
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var args map[string]interface{}
	if err := json.Unmarshal(data, &args); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return args
}

// TestTransformPEPCheckArguments_SubjectTenant proves the subject's tenant
// reaches the tool when the request's own tenant_id is absent or empty, and
// that a set tenant_id wins.
func TestTransformPEPCheckArguments_SubjectTenant(t *testing.T) {
	sdkCheck := func(tenantID string) iam.CheckRequest {
		return iam.CheckRequest{
			Subject:  iam.CheckSubject{ID: "u1", TenantID: "t-subject"},
			Action:   "read",
			Resource: "doc-1",
			TenantID: tenantID,
		}
	}
	tests := []struct {
		name string
		args func(t *testing.T) map[string]interface{}
		want string
	}{
		{
			name: "absent tenant_id",
			args: func(*testing.T) map[string]interface{} {
				return map[string]interface{}{
					"subject": map[string]interface{}{"id": "u1", "tenant_id": "t-subject"},
					"action":  "read", "resource": "doc-1",
				}
			},
			want: "t-subject",
		},
		{name: "empty tenant_id", args: func(t *testing.T) map[string]interface{} { return pepItemsArgs(t, sdkCheck("")) }, want: "t-subject"},
		{name: "set tenant_id", args: func(t *testing.T) map[string]interface{} { return pepItemsArgs(t, sdkCheck("t-item")) }, want: "t-item"},
	}
	for _, tc := range tests {
		t.Run("check "+tc.name, func(t *testing.T) {
			out := transformIAMToolArguments("quicbaas_pep_check", tc.args(t))
			if out["tenant_id"] != tc.want {
				t.Errorf("tenant_id = %v, want %q", out["tenant_id"], tc.want)
			}
			if out["principal"] != "u1" {
				t.Errorf("principal = %v, want u1", out["principal"])
			}
		})
		t.Run("batch "+tc.name, func(t *testing.T) {
			out := transformIAMToolArguments("quicbaas_pep_check_batch",
				map[string]interface{}{"requests": []interface{}{tc.args(t)}})
			checks, ok := out["checks"].([]interface{})
			if !ok || len(checks) != 1 {
				t.Fatalf("checks = %v, want one item", out["checks"])
			}
			check, ok := checks[0].(map[string]interface{})
			if !ok {
				t.Fatalf("check = %T, want a map", checks[0])
			}
			if check["tenant_id"] != tc.want {
				t.Errorf("tenant_id = %v, want %q", check["tenant_id"], tc.want)
			}
		})
	}
}

// TestTransformPEPBatchArguments_KeepsEachItem proves every item of a batch
// keeps its own principal, tenant, action, resource and context, in order.
func TestTransformPEPBatchArguments_KeepsEachItem(t *testing.T) {
	batch := iam.CheckBatchRequest{Requests: []iam.CheckRequest{
		{Subject: iam.CheckSubject{ID: "alice", TenantID: "t1"}, Action: "read", Resource: "doc-1",
			Context: map[string]interface{}{"region": "eu"}},
		{Subject: iam.CheckSubject{ID: "bob", TenantID: "t1"}, Action: "delete", Resource: "doc-2",
			Context: map[string]interface{}{"region": "us"}},
		{Subject: iam.CheckSubject{ID: "carol"}, Action: "write", Resource: "doc-3", TenantID: "t2"},
	}}
	out := transformIAMToolArguments("quicbaas_pep_check_batch", pepItemsArgs(t, batch))
	checks, ok := out["checks"].([]interface{})
	if !ok || len(checks) != 3 {
		t.Fatalf("checks = %v, want three items", out["checks"])
	}
	want := []struct {
		principal, tenant, action, resource string
		context                             interface{}
	}{
		{"alice", "t1", "read", "doc-1", map[string]interface{}{"region": "eu"}},
		{"bob", "t1", "delete", "doc-2", map[string]interface{}{"region": "us"}},
		{"carol", "t2", "write", "doc-3", nil},
	}
	for i, w := range want {
		check, ok := checks[i].(map[string]interface{})
		if !ok {
			t.Fatalf("check %d = %T, want a map", i, checks[i])
		}
		if check["principal"] != w.principal || check["tenant_id"] != w.tenant ||
			check["action"] != w.action || check["resource"] != w.resource {
			t.Errorf("check %d = %v, want %s %s %s %s", i, check, w.principal, w.tenant, w.action, w.resource)
		}
		if !reflect.DeepEqual(check["context"], w.context) {
			t.Errorf("check %d context = %v, want %v", i, check["context"], w.context)
		}
		if _, ok := check["subject"]; ok {
			t.Errorf("check %d still carries the nested subject", i)
		}
	}
}
