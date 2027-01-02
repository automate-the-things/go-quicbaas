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

package orchestration_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestAccountServiceClearsTheAdmissionOfAKilledNode kills a node mid-turn and
// clears its admission through the account service of another node, the way
// every transport reaches it: refused while the killed node is still present,
// cleared once it is gone, with an audit event naming the operator and the
// admission, and the session admits its next turn.
func TestAccountServiceClearsTheAdmissionOfAKilledNode(t *testing.T) {
	killed := orchestration.NewKilledNodeAdmission(t)
	accounts := service.NewAccountService(orchestration.NewInMemoryAccountStore(), nil)
	orphans, err := orchestration.TurnAdmissionOrphansFrom(killed.NodeB, "account service")
	if err != nil {
		t.Fatalf("TurnAdmissionOrphansFrom: %v", err)
	}
	accounts.(interface {
		SetTurnAdmissionOrphans(orchestration.TurnAdmissionOrphanService)
	}).SetTurnAdmissionOrphans(orphans)

	const operator = "operator-7"
	ctx := auth.SubjectIntoContext(
		tenantctx.WithTenant(context.Background(), orchestration.KilledNodeTenant),
		interfaces.Subject{ID: operator, TenantID: orchestration.KilledNodeTenant, Authenticated: true})
	list := &service.ListOrphanedTurnAdmissionsRequest{TenantID: orchestration.KilledNodeTenant}
	clearReq := &service.ClearOrphanedTurnAdmissionRequest{
		TenantID:  orchestration.KilledNodeTenant,
		AccountID: orchestration.KilledNodeAccount,
		SessionID: orchestration.KilledNodeSession,
	}

	// Node A is still present: nothing is orphaned and the clear is refused.
	if resp, err := accounts.ListOrphanedTurnAdmissions(ctx, list); err != nil || len(resp.Admissions) != 0 {
		t.Fatalf("orphans while node A is present = %+v, %v; want none", resp, err)
	}
	if _, err := accounts.ClearOrphanedTurnAdmission(ctx, clearReq); !errors.Is(err, orchestration.ErrTurnAdmissionHolderLive) {
		t.Fatalf("clear while node A is present = %v, want ErrTurnAdmissionHolderLive", err)
	}
	if !killed.NextTurnRefused() {
		t.Fatal("the session admitted its next turn while the killed node's record stands")
	}

	killed.ExpirePresence()
	resp, err := accounts.ListOrphanedTurnAdmissions(ctx, list)
	if err != nil || resp.Total != 1 || len(resp.Admissions) != 1 {
		t.Fatalf("orphans = %+v, %v; want the killed node's admission", resp, err)
	}
	if got := resp.Admissions[0]; got.TenantID != orchestration.KilledNodeTenant ||
		got.AccountID != orchestration.KilledNodeAccount || got.SessionID != orchestration.KilledNodeSession ||
		got.Node != orchestration.KilledNodeName || got.TurnID != orchestration.KilledNodeTurn ||
		got.AdmittedAt.IsZero() || got.ExpiresAt.IsZero() {
		t.Fatalf("orphan = %+v, want the admission node A held", got)
	}

	cleared, err := accounts.ClearOrphanedTurnAdmission(ctx, clearReq)
	if err != nil || cleared.Admission != resp.Admissions[0] {
		t.Fatalf("clear = %+v, %v; want the listed admission", cleared, err)
	}
	if resp, err := accounts.ListOrphanedTurnAdmissions(ctx, list); err != nil || resp.Total != 0 {
		t.Fatalf("orphans after the clear = %+v, %v; want none", resp, err)
	}
	if _, err := accounts.ClearOrphanedTurnAdmission(ctx, clearReq); !errors.Is(err, orchestration.ErrTurnAdmissionNotFound) {
		t.Fatalf("second clear = %v, want ErrTurnAdmissionNotFound", err)
	}

	events := killed.AuditEvents()
	if len(events) != 2 {
		t.Fatalf("audit events = %+v, want the refusal and the clear", events)
	}
	for i, e := range events {
		if e.Actor != operator || e.TenantID != orchestration.KilledNodeTenant ||
			e.Resource != orchestration.AuditResourceTurnAdmission || e.Action != orchestration.AuditActionClearOrphan ||
			!strings.HasPrefix(e.ResourceID, "acct-1/sess-1 held by node-a#") || e.Success != (i == 1) {
			t.Fatalf("audit event %d = %+v, want the operator and the admission named", i, e)
		}
	}

	if err := killed.AdmitNextTurn(t); err != nil {
		t.Fatalf("next turn after the clear: %v", err)
	}
}
