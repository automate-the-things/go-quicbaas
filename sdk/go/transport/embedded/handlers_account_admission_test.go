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
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	accountSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/page"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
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
	tr := newGrantedAccountTransport(t, &mocks.MockAccountService{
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
	}, "agent_accounts:delete")
	ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{ID: "operator", TenantID: "tenant-1", Authenticated: true})

	resp, err := tr.Request(ctx, accountServiceName, "ListOrphanedAdmissions", &accountSDK.ListOrphanedAdmissionsRequest{
		Params: page.Params{Limit: 2, Offset: 1, Sort: "expires_at", Query: "node-a"},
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
	if listed.TenantID != "tenant-1" || listed.Page == nil ||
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

// admissionAuthorizer grants only the permissions it names.
type admissionAuthorizer struct {
	granted map[string]bool
}

func (a admissionAuthorizer) Authorize(_ context.Context, _ *iam.Subject, resource, action string) error {
	if a.granted[resource+":"+action] {
		return nil
	}
	return errors.New(resource + ":" + action + " not granted")
}

// mockQuicBaaSForAdmission is the account harness with a policy engine.
type mockQuicBaaSForAdmission struct {
	mockQuicBaaSForAccount
	engine *iam.PolicyEngine
}

func (m *mockQuicBaaSForAdmission) GetPolicyEngine(context.Context) (*iam.PolicyEngine, error) {
	return m.engine, nil
}

// newGrantedAccountTransport is newAccountTransport with a policy engine that
// grants exactly the named permissions.
func newGrantedAccountTransport(t *testing.T, accountSvc service.AccountService, granted ...string) *Transport {
	t.Helper()
	set := map[string]bool{}
	for _, g := range granted {
		set[g] = true
	}
	tr, err := New(&mockQuicBaaSForAdmission{
		mockQuicBaaSForAccount: mockQuicBaaSForAccount{accountSvc: accountSvc},
		engine:                 iam.NewPolicyEngine(iam.PolicyEngineOptions{RBACAuthorizer: admissionAuthorizer{granted: set}}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return tr
}

// TestAccountHandlers_OrphanedAdmissionsNeedDeletePermission pins that a
// caller of the right tenant still needs agent_accounts:delete, the permission
// the network routes ask, before the service is called.
func TestAccountHandlers_OrphanedAdmissionsNeedDeletePermission(t *testing.T) {
	calls := 0
	svc := &mocks.MockAccountService{
		ListOrphanedTurnAdmissionsFunc: func(context.Context, *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
			calls++
			return &service.ListOrphanedTurnAdmissionsResponse{}, nil
		},
		ClearOrphanedTurnAdmissionFunc: func(context.Context, *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			calls++
			return &service.ClearOrphanedTurnAdmissionResponse{}, nil
		},
	}
	requests := func(tenant string) map[string]interface{} {
		return map[string]interface{}{
			"ListOrphanedAdmissions": &accountSDK.ListOrphanedAdmissionsRequest{TenantID: tenant},
			"ClearOrphanedAdmission": &accountSDK.ClearOrphanedAdmissionRequest{TenantID: tenant, AccountID: "a", SessionID: "s"},
		}
	}
	ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{ID: "operator", TenantID: "tenant-1", Authenticated: true})

	without := newGrantedAccountTransport(t, svc, "agent_accounts:read", "agent_accounts:write")
	for method, req := range requests("tenant-1") {
		_, err := without.Request(ctx, accountServiceName, method, req)
		if sdkerrors.Code(err) != sdkerrors.CodeForbidden {
			t.Errorf("%s without agent_accounts:delete = %v (code %v), want forbidden", method, err, sdkerrors.Code(err))
		}
	}
	if calls != 0 {
		t.Fatalf("the service was called %d times without the grant", calls)
	}

	with := newGrantedAccountTransport(t, svc, "agent_accounts:delete")
	for method, req := range requests("tenant-1") {
		if _, err := with.Request(ctx, accountServiceName, method, req); err != nil {
			t.Errorf("%s with agent_accounts:delete: %v", method, err)
		}
	}
	if calls != 2 {
		t.Fatalf("the service was called %d times with the grant, want 2", calls)
	}

	for method, req := range requests("tenant-2") {
		if _, err := with.Request(ctx, accountServiceName, method, req); sdkerrors.Code(err) != sdkerrors.CodeForbidden {
			t.Errorf("%s for another tenant = %v, want forbidden", method, err)
		}
	}
	if calls != 2 {
		t.Fatalf("the service was reached for another tenant")
	}
}

// admissionIdentity is an identity the embedding host verified.
func admissionIdentity(tenant string) *qrdbsdk.Identity {
	return auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "operator@example.com", TenantID: tenant}, 7)
}

// TestAccountHandlers_OrphanedAdmissionsTakeTheVerifiedIdentity pins that a
// host which binds a verified identity acts as that identity, under the
// permission and tenant checks of every caller, and that an explicit subject
// is not replaced by it.
func TestAccountHandlers_OrphanedAdmissionsTakeTheVerifiedIdentity(t *testing.T) {
	var operators []interfaces.Subject
	record := func(ctx context.Context) error {
		subject, ok := auth.SubjectFromContext(ctx)
		if !ok {
			return orchestration.ErrTurnAdmissionOperatorRequired
		}
		operators = append(operators, subject)
		return nil
	}
	svc := &mocks.MockAccountService{
		ListOrphanedTurnAdmissionsFunc: func(ctx context.Context, _ *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
			return &service.ListOrphanedTurnAdmissionsResponse{}, record(ctx)
		},
		ClearOrphanedTurnAdmissionFunc: func(ctx context.Context, _ *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			return &service.ClearOrphanedTurnAdmissionResponse{}, record(ctx)
		},
	}
	with := newGrantedAccountTransport(t, svc, "agent_accounts:delete")
	without := newGrantedAccountTransport(t, svc, "agent_accounts:read", "agent_accounts:write")
	identity := qrdbsdk.WithIdentity(context.Background(), admissionIdentity("tenant-1"))
	explicit := auth.SubjectIntoContext(identity, interfaces.Subject{ID: "explicit", TenantID: "tenant-1", Authenticated: true})

	for name, tc := range map[string]struct {
		tr       *Transport
		ctx      context.Context
		code     sdkerrors.ErrorCode
		operator string
		userID   uint64
	}{
		"identity with the permission":    {tr: with, ctx: identity, operator: "operator@example.com", userID: 7},
		"explicit subject":                {tr: with, ctx: explicit, operator: "explicit"},
		"identity without the permission": {tr: without, ctx: identity, code: sdkerrors.CodeForbidden},
		"identity of another tenant": {
			tr: with, ctx: qrdbsdk.WithIdentity(context.Background(), admissionIdentity("tenant-2")), code: sdkerrors.CodeForbidden,
		},
		"no caller": {tr: with, ctx: context.Background(), code: sdkerrors.CodeUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			for method, req := range map[string]interface{}{
				"ListOrphanedAdmissions": &accountSDK.ListOrphanedAdmissionsRequest{TenantID: "tenant-1"},
				"ClearOrphanedAdmission": &accountSDK.ClearOrphanedAdmissionRequest{TenantID: "tenant-1", AccountID: "a", SessionID: "s"},
			} {
				operators = nil
				_, err := tc.tr.Request(tc.ctx, accountServiceName, method, req)
				if tc.operator == "" {
					if sdkerrors.Code(err) != tc.code || len(operators) != 0 {
						t.Errorf("%s = %v (code %v) with operators %v, want code %v", method, err, sdkerrors.Code(err), operators, tc.code)
					}
					continue
				}
				if err != nil || len(operators) != 1 {
					t.Errorf("%s = %v with operators %v, want one", method, err, operators)
					continue
				}
				if got := operators[0]; got.ID != tc.operator || got.UserID != tc.userID || got.TenantID != "tenant-1" || !got.Authenticated {
					t.Errorf("%s ran as %+v, want %q with user ID %d", method, got, tc.operator, tc.userID)
				}
			}
		})
	}
}

// TestAccountClient_OrphanedAdmissionErrorCodes pins, through the public SDK
// call, that each admission refusal reaches an embedded caller with the code
// the gRPC transport gives it, not as an internal error.
func TestAccountClient_OrphanedAdmissionErrorCodes(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		code sdkerrors.ErrorCode
	}{
		"not found":         {&orchestration.TurnAdmissionNotFoundError{TenantID: "t", AccountID: "a", SessionID: "s"}, sdkerrors.CodeNotFound},
		"holder live":       {fmt.Errorf("decide: %w", orchestration.ErrTurnAdmissionHolderLive), sdkerrors.CodePreconditionFailed},
		"operator required": {orchestration.ErrTurnAdmissionOperatorRequired, sdkerrors.CodeUnauthorized},
		"audit unavailable": {orchestration.ErrTurnAdmissionAuditUnavailable, sdkerrors.CodeUnavailable},
		"unsupported":       {orchestration.ErrTurnAdmissionsUnsupported, sdkerrors.CodeUnavailable},
		"no admissions":     {&service.AccountTurnAdmissionsNotConfiguredError{}, sdkerrors.CodeUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			client := accountSDK.NewClient(newAccountTransport(t, &mocks.MockAccountService{
				ListOrphanedTurnAdmissionsFunc: func(context.Context, *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
					return nil, tc.err
				},
				ClearOrphanedTurnAdmissionFunc: func(context.Context, *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
					return nil, tc.err
				},
			}))
			_, err := client.ClearOrphanedAdmission(context.Background(),
				&accountSDK.ClearOrphanedAdmissionRequest{TenantID: "t", AccountID: "a", SessionID: "s"})
			if got := sdkerrors.Code(err); got != tc.code {
				t.Errorf("clear = %v (code %v), want code %v", err, got, tc.code)
			}
			_, err = client.ListOrphanedAdmissions(context.Background(), &accountSDK.ListOrphanedAdmissionsRequest{TenantID: "t"})
			if got := sdkerrors.Code(err); got != tc.code {
				t.Errorf("list = %v (code %v), want code %v", err, got, tc.code)
			}
		})
	}
}

// TestAccountClient_RefusedListParameterIsInvalidInput pins that a list
// parameter the service refuses is the caller's mistake, as it is over REST,
// and that the answer names the parameter.
func TestAccountClient_RefusedListParameterIsInvalidInput(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"page number":  {&orchestration.InvalidPageParamError{Param: "offset", Value: "-1"}, `offset="-1"`},
		"sort field":   {fmt.Errorf("list: %w", &orchestration.UnknownSortFieldError{Field: "color", Allowed: []string{"node"}}), "color (allowed: node)"},
		"filter value": {fmt.Errorf("list: %w", orchestration.ErrFilterParamInvalid), orchestration.ErrFilterParamInvalid.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			client := accountSDK.NewClient(newAccountTransport(t, &mocks.MockAccountService{
				ListOrphanedTurnAdmissionsFunc: func(context.Context, *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
					return nil, tc.err
				},
			}))
			_, err := client.ListOrphanedAdmissions(context.Background(), &accountSDK.ListOrphanedAdmissionsRequest{TenantID: "t"})
			if got := sdkerrors.Code(err); got != sdkerrors.CodeInvalidInput {
				t.Fatalf("list = %v (code %v), want code %v", err, got, sdkerrors.CodeInvalidInput)
			}
			if !strings.Contains(err.Error(), tc.want) || !errors.Is(err, tc.err) {
				t.Errorf("list = %v, want it to name %q and keep its cause", err, tc.want)
			}
		})
	}
}

// TestAccountClient_AuditFailureHidesTheSinkError pins that a clear refused
// for want of an audit record answers the sentinel's own text: the write
// error it wraps, which can name a file, does not reach the caller.
func TestAccountClient_AuditFailureHidesTheSinkError(t *testing.T) {
	const path = "/made-up/audit/node-audit.log"
	cause := fmt.Errorf("%w: %w", orchestration.ErrTurnAdmissionAuditUnavailable,
		fmt.Errorf("record turn_admission:clear_orphan: write %s: no space left on device", path))
	client := accountSDK.NewClient(newAccountTransport(t, &mocks.MockAccountService{
		ClearOrphanedTurnAdmissionFunc: func(context.Context, *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			return nil, cause
		},
	}))
	_, err := client.ClearOrphanedAdmission(context.Background(),
		&accountSDK.ClearOrphanedAdmissionRequest{TenantID: "t", AccountID: "a", SessionID: "s"})
	if err == nil {
		t.Fatal("clear succeeded, want the audit refusal")
	}
	if strings.Contains(err.Error(), path) || strings.Contains(err.Error(), "no space left") {
		t.Errorf("the answer carries the sink's error: %v", err)
	}
	if !strings.Contains(err.Error(), orchestration.ErrTurnAdmissionAuditUnavailable.Error()) {
		t.Errorf("the answer %q lacks the sentinel's text", err)
	}
	if !errors.Is(err, orchestration.ErrTurnAdmissionAuditUnavailable) || sdkerrors.Code(err) != sdkerrors.CodeUnavailable {
		t.Errorf("the answer %v is not the unavailable audit refusal", err)
	}
}
