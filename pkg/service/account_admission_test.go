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

package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// fakeOrphans answers the orphaned-admission command and records how it was
// asked.
type fakeOrphans struct {
	orphans []orchestration.OrphanedTurnAdmission
	err     error

	calls                          int
	boundTenant                    string
	tenantID, accountID, sessionID string
}

func (f *fakeOrphans) ListOrphanedTurnAdmissions(ctx context.Context, tenantID, accountID string) ([]orchestration.OrphanedTurnAdmission, error) {
	f.calls++
	f.boundTenant, f.tenantID, f.accountID = orchestration.TenantFromContext(ctx), tenantID, accountID
	return f.orphans, f.err
}

func (f *fakeOrphans) ClearOrphanedTurnAdmission(ctx context.Context, tenantID, accountID, sessionID string) (*orchestration.OrphanedTurnAdmission, error) {
	f.calls++
	f.boundTenant, f.tenantID, f.accountID, f.sessionID = orchestration.TenantFromContext(ctx), tenantID, accountID, sessionID
	if f.err != nil {
		return nil, f.err
	}
	return &f.orphans[0], nil
}

func orphanedAdmissions(n int) []orchestration.OrphanedTurnAdmission {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	out := make([]orchestration.OrphanedTurnAdmission, 0, n)
	for i := range n {
		out = append(out, orchestration.OrphanedTurnAdmission{
			TenantID: "tenant-a", AccountID: "acct-1", SessionID: fmt.Sprintf("sess-%d", i),
			Holder: "node-a#1/turn-1", Node: "node-a", TurnID: "turn-1",
			AdmittedAt: at, ExpiresAt: at.Add(time.Minute), Unrecorded: true, HoldsEntry: true,
		})
	}
	return out
}

func orphanService(t *testing.T, orphans orchestration.TurnAdmissionOrphanService) *accountServiceImpl {
	t.Helper()
	svc := newTestAccountService(t).(*accountServiceImpl)
	svc.SetTurnAdmissionOrphans(orphans)
	return svc
}

func TestAccountService_OrphanedAdmissionsRejectBadInput(t *testing.T) {
	fake := &fakeOrphans{orphans: orphanedAdmissions(1)}
	ctx := callerContext("tenant-a")
	for name, svc := range map[string]*accountServiceImpl{
		"wired": orphanService(t, fake),
		// Bad input is reported before the missing dependency is.
		"not wired": newTestAccountService(t).(*accountServiceImpl),
	} {
		for field, calls := range map[string][]func() error{
			"tenant_id": {
				func() error { _, err := svc.ListOrphanedTurnAdmissions(ctx, nil); return err },
				func() error {
					_, err := svc.ListOrphanedTurnAdmissions(ctx, &ListOrphanedTurnAdmissionsRequest{AccountID: "a"})
					return err
				},
				func() error { _, err := svc.ClearOrphanedTurnAdmission(ctx, nil); return err },
				func() error {
					_, err := svc.ClearOrphanedTurnAdmission(ctx, &ClearOrphanedTurnAdmissionRequest{AccountID: "a", SessionID: "s"})
					return err
				},
			},
			"account_id": {func() error {
				_, err := svc.ClearOrphanedTurnAdmission(ctx, &ClearOrphanedTurnAdmissionRequest{TenantID: "tenant-a", SessionID: "s"})
				return err
			}},
			"session_id": {func() error {
				_, err := svc.ClearOrphanedTurnAdmission(ctx, &ClearOrphanedTurnAdmissionRequest{TenantID: "tenant-a", AccountID: "a"})
				return err
			}},
		} {
			for i, call := range calls {
				var invalid *AccountInvalidError
				if err := call(); !errors.As(err, &invalid) || invalid.Field != field {
					t.Errorf("%s: %s call %d error = %v, want AccountInvalidError on that field", name, field, i, err)
				}
			}
		}
	}
	if fake.calls != 0 {
		t.Errorf("the command was reached %d times by invalid requests", fake.calls)
	}
}

func TestAccountService_OrphanedAdmissionsWithoutTheCommandAreUnavailable(t *testing.T) {
	svc := newTestAccountService(t)
	var notConfigured *AccountTurnAdmissionsNotConfiguredError
	if _, err := svc.ListOrphanedTurnAdmissions(callerContext("t"), &ListOrphanedTurnAdmissionsRequest{TenantID: "t"}); !errors.As(err, &notConfigured) {
		t.Errorf("List error = %v, want not configured", err)
	}
	if _, err := svc.ClearOrphanedTurnAdmission(callerContext("t"), &ClearOrphanedTurnAdmissionRequest{TenantID: "t", AccountID: "a", SessionID: "s"}); !errors.As(err, &notConfigured) {
		t.Errorf("Clear error = %v, want not configured", err)
	}
	if notConfigured.Error() == "" {
		t.Error("the error must say what is missing")
	}
}

func TestAccountService_OrphanedAdmissionsActInTheCallersTenant(t *testing.T) {
	fake := &fakeOrphans{orphans: orphanedAdmissions(1)}
	svc := orphanService(t, fake)
	list := &ListOrphanedTurnAdmissionsRequest{TenantID: "tenant-a", AccountID: "acct-1"}
	clearReq := &ClearOrphanedTurnAdmissionRequest{TenantID: "tenant-a", AccountID: "acct-1", SessionID: "sess-0"}

	// Another tenant's caller, the system tenant's included, is refused
	// before the command is reached; so is a caller of no tenant.
	for name, ctx := range map[string]context.Context{
		"another tenant": callerContext("tenant-b"),
		"system tenant":  callerContext(orchestration.SystemTenantID),
	} {
		if _, err := svc.ListOrphanedTurnAdmissions(ctx, list); !errors.Is(err, orchestration.ErrAccountTenantScope) {
			t.Errorf("%s: list error = %v, want the tenant scope refusal", name, err)
		}
		if _, err := svc.ClearOrphanedTurnAdmission(ctx, clearReq); !errors.Is(err, orchestration.ErrAccountTenantScope) {
			t.Errorf("%s: clear error = %v, want the tenant scope refusal", name, err)
		}
	}
	if _, err := svc.ListOrphanedTurnAdmissions(context.Background(), list); err == nil {
		t.Error("a list by a caller of no tenant was answered")
	}
	if _, err := svc.ClearOrphanedTurnAdmission(context.Background(), clearReq); err == nil {
		t.Error("a clear by a caller of no tenant was answered")
	}
	if fake.calls != 0 {
		t.Fatalf("the command was reached %d times by refused callers", fake.calls)
	}

	// The transports bind the caller on pkg/iam's key; the command reads the
	// orchestration one.
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	listed, err := svc.ListOrphanedTurnAdmissions(ctx, list)
	if err != nil || len(listed.Admissions) != 1 || listed.Admissions[0] != OrphanedTurnAdmission(fake.orphans[0]) {
		t.Fatalf("list = %+v, %v; want the command's admission", listed, err)
	}
	if fake.boundTenant != "tenant-a" || fake.tenantID != "tenant-a" || fake.accountID != "acct-1" {
		t.Errorf("list asked %+v, want tenant-a bound and acct-1", fake)
	}
	cleared, err := svc.ClearOrphanedTurnAdmission(ctx, clearReq)
	if err != nil || cleared.Admission != OrphanedTurnAdmission(fake.orphans[0]) {
		t.Fatalf("clear = %+v, %v; want the command's admission", cleared, err)
	}
	if fake.boundTenant != "tenant-a" || fake.tenantID != "tenant-a" || fake.accountID != "acct-1" || fake.sessionID != "sess-0" {
		t.Errorf("clear asked %+v, want the named admission in tenant-a", fake)
	}
}

// sameError reports whether got is want itself: a wrapped want differs in its
// type or its text.
func sameError(got, want error) bool {
	return errors.Is(got, want) && fmt.Sprintf("%T %v", got, got) == fmt.Sprintf("%T %v", want, want)
}

func TestAccountService_OrphanedAdmissionErrorsAreUnchanged(t *testing.T) {
	ctx := callerContext("tenant-a")
	for _, want := range []error{
		&orchestration.TurnAdmissionHolderLiveError{TenantID: "tenant-a", AccountID: "a", SessionID: "s", Node: "node-a"},
		&orchestration.TurnAdmissionNotFoundError{TenantID: "tenant-a", AccountID: "a", SessionID: "s"},
		orchestration.ErrTurnAdmissionHolderLive,
		orchestration.ErrTurnAdmissionNotFound,
		orchestration.ErrTurnAdmissionOperatorRequired,
		orchestration.ErrTurnAdmissionAuditUnavailable,
		orchestration.ErrTurnAdmissionsUnsupported,
		errors.New("store down"),
	} {
		svc := orphanService(t, &fakeOrphans{err: want})
		if _, err := svc.ListOrphanedTurnAdmissions(ctx, &ListOrphanedTurnAdmissionsRequest{TenantID: "tenant-a"}); !sameError(err, want) {
			t.Errorf("list error = %v, want %v unchanged", err, want)
		}
		if _, err := svc.ClearOrphanedTurnAdmission(ctx, &ClearOrphanedTurnAdmissionRequest{TenantID: "tenant-a", AccountID: "a", SessionID: "s"}); !sameError(err, want) {
			t.Errorf("clear error = %v, want %v unchanged", err, want)
		}
	}
}

func TestAccountService_OrphanedAdmissionsArePaged(t *testing.T) {
	svc := orphanService(t, &fakeOrphans{orphans: orphanedAdmissions(5)})
	ctx := callerContext("tenant-a")
	resp, err := svc.ListOrphanedTurnAdmissions(ctx, &ListOrphanedTurnAdmissionsRequest{
		TenantID: "tenant-a", Page: &orchestration.Page{Limit: 2, Offset: 1, Sort: "session_id:desc"},
	})
	if err != nil {
		t.Fatalf("ListOrphanedTurnAdmissions: %v", err)
	}
	if resp.Total != 5 || resp.Limit != 2 || resp.Offset != 1 || resp.NextOffset != 3 || len(resp.Admissions) != 2 ||
		resp.Admissions[0].SessionID != "sess-3" || resp.Admissions[1].SessionID != "sess-2" {
		t.Errorf("page = %+v, want sess-3 and sess-2 of five", resp)
	}

	var unknown *orchestration.UnknownSortFieldError
	if _, err := svc.ListOrphanedTurnAdmissions(ctx, &ListOrphanedTurnAdmissionsRequest{
		TenantID: "tenant-a", Page: &orchestration.Page{Sort: "holder"},
	}); !errors.As(err, &unknown) {
		t.Errorf("unknown sort error = %v, want UnknownSortFieldError", err)
	}

	empty := orphanService(t, &fakeOrphans{})
	if resp, err := empty.ListOrphanedTurnAdmissions(ctx, &ListOrphanedTurnAdmissionsRequest{TenantID: "tenant-a"}); err != nil || resp.Admissions == nil || resp.Total != 0 {
		t.Errorf("empty listing = %+v, %v; want an empty, non-nil list", resp, err)
	}
}
