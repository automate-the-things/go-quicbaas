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

package account

import (
	"context"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/page"
)

func TestClient_OrphanedAdmissions_Dispatch(t *testing.T) {
	ctx := context.Background()
	tr := &mockTransport{response: &ListOrphanedAdmissionsResponse{Admissions: []*OrphanedAdmission{{SessionID: "s"}}}}
	c := NewClient(tr)

	listReq := &ListOrphanedAdmissionsRequest{TenantID: "t", AccountID: "a", Params: page.Params{Limit: 5, Sort: "expires_at"}}
	list, err := c.ListOrphanedAdmissions(ctx, listReq)
	if err != nil || len(list.Admissions) != 1 || tr.method != "ListOrphanedAdmissions" || tr.request != interface{}(listReq) {
		t.Fatalf("ListOrphanedAdmissions = (%+v, %v) via %q with %+v", list, err, tr.method, tr.request)
	}

	tr.response = &OrphanedAdmission{SessionID: "s"}
	clearReq := &ClearOrphanedAdmissionRequest{TenantID: "t", AccountID: "a", SessionID: "s"}
	cleared, err := c.ClearOrphanedAdmission(ctx, clearReq)
	if err != nil || cleared.SessionID != "s" || tr.method != "ClearOrphanedAdmission" || tr.request != interface{}(clearReq) {
		t.Fatalf("ClearOrphanedAdmission = (%+v, %v) via %q with %+v", cleared, err, tr.method, tr.request)
	}
}

func TestClient_OrphanedAdmissions_RejectBadInput(t *testing.T) {
	ctx := context.Background()
	tr := &mockTransport{response: sampleInfo()}
	c := NewClient(tr)
	for name, call := range map[string]func() error{
		"list nil":       func() error { _, err := c.ListOrphanedAdmissions(ctx, nil); return err },
		"list no tenant": func() error { _, err := c.ListOrphanedAdmissions(ctx, &ListOrphanedAdmissionsRequest{}); return err },
		"clear nil":      func() error { _, err := c.ClearOrphanedAdmission(ctx, nil); return err },
		"clear no tenant": func() error {
			_, err := c.ClearOrphanedAdmission(ctx, &ClearOrphanedAdmissionRequest{AccountID: "a", SessionID: "s"})
			return err
		},
		"clear no account": func() error {
			_, err := c.ClearOrphanedAdmission(ctx, &ClearOrphanedAdmissionRequest{TenantID: "t", SessionID: "s"})
			return err
		},
		"clear no session": func() error {
			_, err := c.ClearOrphanedAdmission(ctx, &ClearOrphanedAdmissionRequest{TenantID: "t", AccountID: "a"})
			return err
		},
	} {
		if call() == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if tr.method != "" {
		t.Errorf("a bad request reached the transport as %q", tr.method)
	}
}

func TestClient_OrphanedAdmissions_TransportAnswers(t *testing.T) {
	ctx := context.Background()
	listReq := &ListOrphanedAdmissionsRequest{TenantID: "t"}
	clearReq := &ClearOrphanedAdmissionRequest{TenantID: "t", AccountID: "a", SessionID: "s"}

	wrong := NewClient(&mockTransport{response: sampleInfo()})
	if _, err := wrong.ListOrphanedAdmissions(ctx, listReq); err == nil {
		t.Error("a list response of the wrong shape must be an error")
	}
	if _, err := wrong.ClearOrphanedAdmission(ctx, clearReq); err == nil {
		t.Error("a clear response of the wrong shape must be an error")
	}

	refusal := errors.New("the holder is live")
	refused := NewClient(&mockTransport{err: refusal})
	if _, err := refused.ListOrphanedAdmissions(ctx, listReq); !errors.Is(err, refusal) {
		t.Errorf("list error = %v, want the transport's", err)
	}
	if _, err := refused.ClearOrphanedAdmission(ctx, clearReq); !errors.Is(err, refusal) {
		t.Errorf("clear error = %v, want the transport's", err)
	}
}
