//go:build rest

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
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

const (
	admissionListPath  = "/api/v1/agent-accounts/admissions?tenant_id=tenant-1"
	admissionClearPath = "/api/v1/agent-accounts/acct-1/admissions/sess-1?tenant_id=tenant-1"
)

// admissionFixture is one orphaned admission with every field set.
func admissionFixture() service.OrphanedTurnAdmission {
	admitted := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return service.OrphanedTurnAdmission{
		TenantID: "tenant-1", AccountID: "acct-1", SessionID: "sess-1",
		Holder: "node-a#1f/turn-1", Node: "node-a", TurnID: "turn-1",
		AdmittedAt: admitted, ExpiresAt: admitted.Add(time.Minute),
		Unrecorded: true, HoldsEntry: true,
	}
}

// operatorBoundAdmissions answers both verbs only to an authenticated subject
// in the context, as the orchestration service does, and records what it was
// asked and by whom.
type operatorBoundAdmissions struct {
	list     *service.ListOrphanedTurnAdmissionsRequest
	clear    *service.ClearOrphanedTurnAdmissionRequest
	operator string
}

func (o *operatorBoundAdmissions) authorize(ctx context.Context) error {
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated {
		return orchestration.ErrTurnAdmissionOperatorRequired
	}
	o.operator = subject.ID
	return nil
}

func (o *operatorBoundAdmissions) service() *mocks.MockAccountService {
	return &mocks.MockAccountService{
		ListOrphanedTurnAdmissionsFunc: func(ctx context.Context, req *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
			if err := o.authorize(ctx); err != nil {
				return nil, err
			}
			o.list = req
			page, err := orchestration.ApplyPage([]orchestration.OrphanedTurnAdmission{orchestration.OrphanedTurnAdmission(admissionFixture())},
				req.Page, orchestration.OrphanedTurnAdmissionPageSpec())
			if err != nil {
				return nil, err
			}
			return &service.ListOrphanedTurnAdmissionsResponse{
				Admissions: []service.OrphanedTurnAdmission{service.OrphanedTurnAdmission(page.Items[0])},
				Total:      page.Total, Limit: page.Limit, Timestamp: admissionFixture().ExpiresAt,
			}, nil
		},
		ClearOrphanedTurnAdmissionFunc: func(ctx context.Context, req *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			if err := o.authorize(ctx); err != nil {
				return nil, err
			}
			o.clear = req
			return &service.ClearOrphanedTurnAdmissionResponse{Admission: admissionFixture(), Timestamp: admissionFixture().ExpiresAt}, nil
		},
	}
}

// refusingAdmissions answers both verbs with refusal.
func refusingAdmissions(refusal error) *mocks.MockAccountService {
	return &mocks.MockAccountService{
		ListOrphanedTurnAdmissionsFunc: func(context.Context, *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
			return nil, refusal
		},
		ClearOrphanedTurnAdmissionFunc: func(context.Context, *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			return nil, refusal
		},
	}
}

// newAdmissionTestServer mounts every account route of the served route table,
// so a test sees the paths resolve as they do in production. A nil subject
// leaves the request without a principal.
func newAdmissionTestServer(accountSvc service.AccountService, subject *interfaces.Subject) *Server {
	mock := mocks.NewMockQuicBaaS()
	mock.AccountServiceFunc = func() service.AccountService { return accountSvc }
	router := chi.NewRouter()
	srv := &Server{service: mock, router: router}
	if subject != nil {
		router.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next.ServeHTTP(w, r.WithContext(injectPrincipal(r.Context(), *subject, nil)))
			})
		})
	}
	for _, spec := range Routes() {
		if strings.HasPrefix(spec.Pattern, "/api/v1/agent-accounts") {
			router.Method(spec.Method, spec.Pattern, spec.Handler(srv))
		}
	}
	return srv
}

func doAdmission(srv *Server, method, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	srv.router.ServeHTTP(w, httptest.NewRequest(method, target, nil))
	return w
}

// admissionJSON is the documented wire form of admissionFixture.
func admissionJSON() map[string]interface{} {
	return map[string]interface{}{
		"tenant_id": "tenant-1", "account_id": "acct-1", "session_id": "sess-1",
		"holder": "node-a#1f/turn-1", "node": "node-a", "turn_id": "turn-1",
		"admitted_at": "2026-01-02T03:04:05Z", "expires_at": "2026-01-02T03:05:05Z",
		"unrecorded": true, "holds_entry": true,
	}
}

func TestOrphanedAdmissionsREST_ListAndClear(t *testing.T) {
	operator := daemonSubject("tenant-1")
	admissions := &operatorBoundAdmissions{}
	srv := newAdmissionTestServer(admissions.service(), &operator)

	w := doAdmission(srv, http.MethodGet, admissionListPath+"&account_id=acct-1&limit=5&q=node-a")
	if w.Code != http.StatusOK {
		t.Fatalf("list: status = %d: %s", w.Code, w.Body.String())
	}
	envelope, items := decodePageEnvelope(t, w.Body.Bytes(), "admissions")
	assertPage(t, envelope, items, 1, 1, nil)
	if !reflect.DeepEqual(items[0], admissionJSON()) {
		t.Errorf("admission = %v, want %v", items[0], admissionJSON())
	}
	if got := admissions.list; got.TenantID != "tenant-1" || got.AccountID != "acct-1" || got.Page.Limit != 5 || got.Page.Query != "node-a" {
		t.Errorf("service asked %+v, want the query's tenant, account and page", got)
	}

	w = doAdmission(srv, http.MethodDelete, admissionClearPath)
	if w.Code != http.StatusOK {
		t.Fatalf("clear: status = %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Admission map[string]interface{} `json:"admission"`
		Timestamp time.Time              `json:"timestamp"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !reflect.DeepEqual(body.Admission, admissionJSON()) || body.Timestamp.IsZero() {
		t.Errorf("clear answered %+v, want %v", body, admissionJSON())
	}
	if got := *admissions.clear; got != (service.ClearOrphanedTurnAdmissionRequest{TenantID: "tenant-1", AccountID: "acct-1", SessionID: "sess-1"}) {
		t.Errorf("service asked %+v", got)
	}
	if admissions.operator != operator.ID {
		t.Errorf("operator = %q, want the authenticated subject %q", admissions.operator, operator.ID)
	}
}

// TestOrphanedAdmissionsREST_ListDoesNotShadowAnAccount shows that the fixed
// path segment reaches the listing and any other one still names an account.
func TestOrphanedAdmissionsREST_ListDoesNotShadowAnAccount(t *testing.T) {
	operator := daemonSubject("tenant-1")
	admissions := &operatorBoundAdmissions{}
	svc := admissions.service()
	var read []string
	svc.GetAccountFunc = func(_ context.Context, req *service.GetAccountRequest) (*service.GetAccountResponse, error) {
		read = append(read, req.AccountID)
		return &service.GetAccountResponse{Account: sampleAccount(), Timestamp: time.Now().UTC()}, nil
	}
	srv := newAdmissionTestServer(svc, &operator)

	if w := doAdmission(srv, http.MethodGet, admissionListPath); w.Code != http.StatusOK || admissions.list == nil || len(read) != 0 {
		t.Errorf("GET .../admissions: status = %d, listed = %v, accounts read = %v", w.Code, admissions.list != nil, read)
	}
	admissions.list = nil
	if w := doAdmission(srv, http.MethodGet, "/api/v1/agent-accounts/acct-1?tenant_id=tenant-1"); w.Code != http.StatusOK || admissions.list != nil ||
		!reflect.DeepEqual(read, []string{"acct-1"}) {
		t.Errorf("GET .../{id}: status = %d, listed = %v, accounts read = %v", w.Code, admissions.list != nil, read)
	}
}

func TestOrphanedAdmissionsREST_NeedASubject(t *testing.T) {
	admissions := &operatorBoundAdmissions{}
	srv := newAdmissionTestServer(admissions.service(), nil)

	for method, target := range map[string]string{http.MethodGet: admissionListPath, http.MethodDelete: admissionClearPath} {
		if w := doAdmission(srv, method, target); w.Code != http.StatusForbidden {
			t.Errorf("%s %s: status = %d, want 403", method, target, w.Code)
		}
	}
	if admissions.list != nil || admissions.clear != nil {
		t.Error("a call without a subject was served")
	}
}

func TestOrphanedAdmissionsREST_RefusalsMapToTheirStatus(t *testing.T) {
	operator := daemonSubject("tenant-1")
	for _, tc := range []struct {
		err    error
		status int
	}{
		{&orchestration.TurnAdmissionHolderLiveError{SessionID: "s", Node: "n"}, http.StatusConflict},
		{&orchestration.TurnAdmissionNotFoundError{SessionID: "s"}, http.StatusNotFound},
		{fmt.Errorf("list: %w", orchestration.ErrTurnAdmissionOperatorRequired), http.StatusForbidden},
		{fmt.Errorf("clear: %w", orchestration.ErrTurnAdmissionAuditUnavailable), http.StatusServiceUnavailable},
		{fmt.Errorf("list: %w", orchestration.ErrTurnAdmissionsUnsupported), http.StatusServiceUnavailable},
		{&service.AccountTurnAdmissionsNotConfiguredError{}, http.StatusServiceUnavailable},
		{errors.New("store failed"), http.StatusInternalServerError},
	} {
		srv := newAdmissionTestServer(refusingAdmissions(tc.err), &operator)
		for method, target := range map[string]string{http.MethodGet: admissionListPath, http.MethodDelete: admissionClearPath} {
			if w := doAdmission(srv, method, target); w.Code != tc.status {
				t.Errorf("%s, %v: status = %d, want %d", method, tc.err, w.Code, tc.status)
			}
		}
	}
}

func TestOrphanedAdmissionsREST_AuditRefusalHidesTheSinkError(t *testing.T) {
	operator := daemonSubject("tenant-1")
	writeFailed := fmt.Errorf("%w: %w", orchestration.ErrTurnAdmissionAuditUnavailable,
		errors.New("write /made/up/audit/sink.log: no space left on device"))
	srv := newAdmissionTestServer(refusingAdmissions(writeFailed), &operator)

	w := doAdmission(srv, http.MethodDelete, admissionClearPath)
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", w.Code)
	}
	if strings.Contains(w.Body.String(), "/made/up/audit") || strings.Contains(w.Body.String(), "no space left") {
		t.Errorf("the answer carries the sink's error: %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), orchestration.ErrTurnAdmissionAuditUnavailable.Error()) {
		t.Errorf("the answer does not carry the refusal's text: %s", w.Body.String())
	}
}

func TestOrphanedAdmissionsREST_RejectBadInput(t *testing.T) {
	operator := daemonSubject("tenant-1")
	admissions := &operatorBoundAdmissions{}
	srv := newAdmissionTestServer(admissions.service(), &operator)

	for _, tc := range []struct{ method, target, names string }{
		{http.MethodGet, "/api/v1/agent-accounts/admissions", "tenant_id"},
		{http.MethodGet, admissionListPath + "&sort=no_such_field", "no_such_field"},
		{http.MethodGet, admissionListPath + "&limit=x", "limit"},
		{http.MethodDelete, "/api/v1/agent-accounts/acct-1/admissions/sess-1", "tenant_id"},
	} {
		w := doAdmission(srv, tc.method, tc.target)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.names) {
			t.Errorf("%s %s: status = %d (%s), want 400 naming %s", tc.method, tc.target, w.Code, w.Body.String(), tc.names)
		}
	}
	if admissions.clear != nil {
		t.Error("a clear without a tenant reached the service")
	}
}

func TestOrphanedAdmissionsREST_Permissions(t *testing.T) {
	want := map[string]string{
		"GET /api/v1/agent-accounts/admissions":               "agent_accounts:delete",
		"DELETE /api/v1/agent-accounts/{id}/admissions/{sid}": "agent_accounts:delete",
	}
	for _, spec := range Routes() {
		key := spec.Method + " " + spec.Pattern
		permission, ok := want[key]
		if !ok {
			continue
		}
		delete(want, key)
		if got := spec.Resource + ":" + spec.Action; spec.Auth != RouteAuthPermission || got != permission {
			t.Errorf("%s takes %s (auth %v), want %s", key, got, spec.Auth, permission)
		}
	}
	if len(want) != 0 {
		t.Errorf("routes missing from the table: %v", want)
	}
}
