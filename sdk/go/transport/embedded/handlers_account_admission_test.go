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
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	accountSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/page"
)

func TestAccountHandlers_OrphanedAdmissions(t *testing.T) {
	stored := service.OrphanedTurnAdmission{
		TenantID: "tenant-1", AccountID: "acct-1", SessionID: "sess-1", Holder: "node-a/42", Node: "node-a", TurnID: "turn-1",
		AdmittedAt: time.Unix(1_700_000_000, 0).UTC(), ExpiresAt: time.Unix(1_700_000_600, 0).UTC(), Unrecorded: true, HoldsEntry: true,
	}
	want := accountSDK.OrphanedAdmission(stored)
	var listed *service.ListOrphanedTurnAdmissionsRequest
	var cleared *service.ClearOrphanedTurnAdmissionRequest
	var operator string
	tr := newAccountTransport(t, &mocks.MockAccountService{
		ListOrphanedTurnAdmissionsFunc: func(_ context.Context, req *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
			listed = req
			return &service.ListOrphanedTurnAdmissionsResponse{
				Admissions: []service.OrphanedTurnAdmission{stored}, Total: 4, Limit: 2, Offset: 1, NextOffset: 3,
			}, nil
		},
		ClearOrphanedTurnAdmissionFunc: func(ctx context.Context, req *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			cleared = req
			if subject, ok := auth.SubjectFromContext(ctx); ok {
				operator = subject.ID
			}
			return &service.ClearOrphanedTurnAdmissionResponse{Admission: stored}, nil
		},
	})
	ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{ID: "operator", TenantID: "tenant-1", Authenticated: true})

	resp, err := tr.Request(ctx, accountServiceName, "ListOrphanedAdmissions", &accountSDK.ListOrphanedAdmissionsRequest{
		AccountID: "acct-1", Params: page.Params{Limit: 2, Offset: 1, Sort: "expires_at", Query: "node-a"},
	})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	list, ok := resp.(*accountSDK.ListOrphanedAdmissionsResponse)
	if !ok || len(list.Admissions) != 1 || !reflect.DeepEqual(*list.Admissions[0], want) {
		t.Fatalf("list = %#v, want one %+v", resp, want)
	}
	if list.Total != 4 || list.Limit != 2 || list.Offset != 1 || list.NextOffset != 3 {
		t.Errorf("list lost the page envelope: %+v", list.Envelope)
	}
	if listed.TenantID != "tenant-1" || listed.AccountID != "acct-1" || listed.Page == nil ||
		listed.Page.Limit != 2 || listed.Page.Offset != 1 {
		t.Errorf("service asked %+v with page %+v", listed, listed.Page)
	}

	resp, err = tr.Request(ctx, accountServiceName, "ClearOrphanedAdmission",
		&accountSDK.ClearOrphanedAdmissionRequest{TenantID: "tenant-1", AccountID: "acct-1", SessionID: "sess-1"})
	if got, ok := resp.(*accountSDK.OrphanedAdmission); err != nil || !ok || !reflect.DeepEqual(*got, want) {
		t.Fatalf("clear = (%#v, %v), want %+v", resp, err, want)
	}
	if cleared.TenantID != "tenant-1" || cleared.AccountID != "acct-1" || cleared.SessionID != "sess-1" || operator != "operator" {
		t.Errorf("service asked %+v by %q", cleared, operator)
	}
}

// TestAccountHandlers_OrphanedAdmissionsInventNoOperator pins that an
// in-process call with no authenticated subject reaches the service without
// one, and that the service's refusal is what the caller gets.
func TestAccountHandlers_OrphanedAdmissionsInventNoOperator(t *testing.T) {
	refuse := func(ctx context.Context) error {
		if subject, ok := auth.SubjectFromContext(ctx); ok {
			t.Errorf("the transport added the subject %+v", subject)
		}
		return orchestration.ErrTurnAdmissionOperatorRequired
	}
	tr := newAccountTransport(t, &mocks.MockAccountService{
		ListOrphanedTurnAdmissionsFunc: func(ctx context.Context, _ *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
			return nil, refuse(ctx)
		},
		ClearOrphanedTurnAdmissionFunc: func(ctx context.Context, _ *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			return nil, refuse(ctx)
		},
	})
	for method, req := range map[string]interface{}{
		"ListOrphanedAdmissions": &accountSDK.ListOrphanedAdmissionsRequest{TenantID: "t"},
		"ClearOrphanedAdmission": &accountSDK.ClearOrphanedAdmissionRequest{TenantID: "t", AccountID: "a", SessionID: "s"},
	} {
		if _, err := tr.Request(context.Background(), accountServiceName, method, req); !errors.Is(err, orchestration.ErrTurnAdmissionOperatorRequired) {
			t.Errorf("%s without a subject = %v, want the operator-required error", method, err)
		}
	}
}

func TestAccountHandlers_OrphanedAdmissionsRefuseBeforeTheService(t *testing.T) {
	reached := false
	tr := newAccountTransport(t, &mocks.MockAccountService{
		ListOrphanedTurnAdmissionsFunc: func(context.Context, *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
			reached = true
			return &service.ListOrphanedTurnAdmissionsResponse{}, nil
		},
		ClearOrphanedTurnAdmissionFunc: func(context.Context, *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			reached = true
			return &service.ClearOrphanedTurnAdmissionResponse{}, nil
		},
	})
	other := map[string]interface{}{
		"ListOrphanedAdmissions": &accountSDK.ListOrphanedAdmissionsRequest{TenantID: "tenant-2"},
		"ClearOrphanedAdmission": &accountSDK.ClearOrphanedAdmissionRequest{TenantID: "tenant-2", AccountID: "a", SessionID: "s"},
	}
	for name, subject := range map[string]interfaces.Subject{
		"another tenant": {ID: "operator", TenantID: "tenant-1", Authenticated: true},
		"empty tenant":   {ID: "operator", Authenticated: true},
	} {
		ctx := auth.SubjectIntoContext(context.Background(), subject)
		for method, req := range other {
			if _, err := tr.Request(ctx, accountServiceName, method, req); err == nil {
				t.Errorf("%s: %s succeeded, want a refusal", name, method)
			}
		}
	}
	for method := range other {
		if _, err := tr.Request(context.Background(), accountServiceName, method, "not-a-request"); err == nil {
			t.Errorf("%s accepted a wrong-typed request", method)
		}
	}
	if reached {
		t.Error("the account service was reached despite a refusal")
	}
}
