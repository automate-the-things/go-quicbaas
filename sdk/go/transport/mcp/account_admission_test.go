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
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
)

func TestAccountMCPTransformResponse_OrphanedAdmissions(t *testing.T) {
	const wire = `{"tenant_id":"t1","account_id":"acct-1","session_id":"sess-1","holder":"node-a/42","node":"node-a","turn_id":"turn-1","admitted_at":"2023-11-14T22:13:20Z","expires_at":"2023-11-14T22:23:20Z","unrecorded":true,"holds_entry":true}`
	want := &account.OrphanedAdmission{
		TenantID: "t1", AccountID: "acct-1", SessionID: "sess-1", Holder: "node-a/42", Node: "node-a", TurnID: "turn-1",
		AdmittedAt: time.Unix(1_700_000_000, 0).UTC(), ExpiresAt: time.Unix(1_700_000_600, 0).UTC(), Unrecorded: true, HoldsEntry: true,
	}
	h := newAccountMCPHandler()
	decode := func(method, body string) (interface{}, error) {
		t.Helper()
		var result map[string]interface{}
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		return h.transformResponse(method, result)
	}

	out, err := decode("ListOrphanedAdmissions", `{"admissions":[`+wire+`],"total":4,"limit":2,"offset":1,"next_offset":3}`)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	list, ok := out.(*account.ListOrphanedAdmissionsResponse)
	if !ok || len(list.Admissions) != 1 || !reflect.DeepEqual(list.Admissions[0], want) {
		t.Fatalf("list = %#v, want one %+v", out, want)
	}
	if list.Total != 4 || list.Limit != 2 || list.Offset != 1 || list.NextOffset != 3 {
		t.Errorf("list lost the page envelope: %+v", list.Envelope)
	}

	out, err = decode("ListOrphanedAdmissions", `{"total":0}`)
	if list, ok := out.(*account.ListOrphanedAdmissionsResponse); err != nil || !ok || list.Admissions == nil {
		t.Errorf("list with no admissions = (%#v, %v), want an empty slice", out, err)
	}

	out, err = decode("ClearOrphanedAdmission", `{"admission":`+wire+`}`)
	if err != nil || !reflect.DeepEqual(out, want) {
		t.Errorf("clear = (%+v, %v), want %+v", out, err, want)
	}
	if _, err := decode("ClearOrphanedAdmission", `{}`); err == nil {
		t.Error("a clear answer with no admission must be an error")
	}
}
