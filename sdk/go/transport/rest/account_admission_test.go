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
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/page"
)

func TestAccountHandlerOrphanedAdmissionsRoundTrip(t *testing.T) {
	const wire = `{"tenant_id":"t1","account_id":"acct-1","session_id":"sess-1","holder":"node-a/42","node":"node-a","turn_id":"turn-1","admitted_at":"2023-11-14T22:13:20Z","expires_at":"2023-11-14T22:23:20Z","unrecorded":true,"holds_entry":true}`
	want := &account.OrphanedAdmission{
		TenantID: "t1", AccountID: "acct-1", SessionID: "sess-1", Holder: "node-a/42", Node: "node-a", TurnID: "turn-1",
		AdmittedAt: time.Unix(1_700_000_000, 0).UTC(), ExpiresAt: time.Unix(1_700_000_600, 0).UTC(), Unrecorded: true, HoldsEntry: true,
	}
	var gotMethod, gotPath string
	var gotQuery url.Values
	code, body := http.StatusOK, `{"admissions":[`+wire+`],"total":4,"limit":2,"offset":1,"next_offset":3}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotQuery = r.Method, r.URL.EscapedPath(), r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("write: %v", err)
		}
	}))
	defer server.Close()
	handler := newAccountRESTHandler(newTestTransport(t, server))
	ctx := context.Background()

	resp, err := handler.handleRequest(ctx, "ListOrphanedAdmissions", &account.ListOrphanedAdmissionsRequest{
		TenantID: "t1", AccountID: "acct-1",
		Params: page.Params{Limit: 2, Offset: 1, Sort: "expires_at:desc", Query: "node-a"},
	})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	list, ok := resp.(*account.ListOrphanedAdmissionsResponse)
	if !ok || len(list.Admissions) != 1 || !reflect.DeepEqual(list.Admissions[0], want) {
		t.Fatalf("list = %#v, want one %+v", resp, want)
	}
	if list.Total != 4 || list.Limit != 2 || list.Offset != 1 || list.NextOffset != 3 {
		t.Errorf("list lost the page envelope: %+v", list.Envelope)
	}
	wantQuery := url.Values{"tenant_id": {"t1"}, "account_id": {"acct-1"}, "limit": {"2"}, "offset": {"1"}, "sort": {"expires_at:desc"}, "q": {"node-a"}}
	if gotMethod != http.MethodGet || gotPath != "/api/v1/agent-accounts/admissions" || !reflect.DeepEqual(gotQuery, wantQuery) {
		t.Fatalf("request = %s %s %v", gotMethod, gotPath, gotQuery)
	}

	clearReq := &account.ClearOrphanedAdmissionRequest{TenantID: "t1", AccountID: "acct-1", SessionID: "sess/1"}
	body = `{"admission":` + wire + `}`
	cleared, err := handler.handleRequest(ctx, "ClearOrphanedAdmission", clearReq)
	if err != nil || !reflect.DeepEqual(cleared, want) {
		t.Fatalf("clear = (%+v, %v), want %+v", cleared, err, want)
	}
	if gotMethod != http.MethodDelete || gotPath != "/api/v1/agent-accounts/acct-1/admissions/sess%2F1" || gotQuery.Get("tenant_id") != "t1" {
		t.Fatalf("request = %s %s %v", gotMethod, gotPath, gotQuery)
	}

	body = `{}`
	if _, err := handler.handleRequest(ctx, "ClearOrphanedAdmission", clearReq); err == nil {
		t.Error("an answer with no admission must be an error")
	}
	code, body = http.StatusConflict, `{"error":"the holder is live"}`
	if _, err := handler.handleRequest(ctx, "ClearOrphanedAdmission", clearReq); err == nil {
		t.Error("a refused clear must be an error")
	}
	for _, method := range []string{"ListOrphanedAdmissions", "ClearOrphanedAdmission"} {
		if _, err := handler.handleRequest(ctx, method, "not-a-request"); err == nil {
			t.Errorf("%s accepted a wrong-typed request", method)
		}
	}
}
