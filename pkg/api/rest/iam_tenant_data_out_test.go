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
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// The operations whose response carries a tenant's secrets or data out of it
// (generating a user's backup codes, requesting a user's data export) belong
// to the tenant: the system administrator naming the tenant in the URL is
// refused before any decision is rendered there (go-quicbaas#2945). For
// another user's account they keep the tenant-admin grant, tenants:delete in
// the URL tenant (owner ruling 361c), so the route's users:* grant alone
// never reaches them (#3864). Session creation and the self cases are covered
// in iam_mfa_cross_user_test.go.

// tenantAdminAccount is the account ID of the tenant admin in these tests.
const tenantAdminAccount uint64 = 9

// tenantAdminDataOutRequest is a request of tenant's own admin, account
// tenantAdminAccount, naming tenant and user.
func tenantAdminDataOutRequest(tenant, user string, body []byte) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/x", bytes.NewReader(body))
	ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: "admin", TenantID: tenant})
	ctx = auth.SubjectIntoContext(ctx, interfaces.Subject{
		ID:            "admin",
		Authenticated: true,
		UserID:        tenantAdminAccount,
		IDKind:        interfaces.SubjectIDUserID,
	})
	return withChiParams(req.WithContext(ctx), map[string]string{"tenant_id": tenant, "user_id": user})
}

// assertDecided fails t unless authz rendered resource:action in tenant.
func assertDecided(t *testing.T, authz *scopeAuthorizerStub, tenant, resource, action string) {
	t.Helper()
	for _, d := range authz.made() {
		if d.tenant == tenant && d.resource == resource && d.action == action {
			return
		}
	}
	t.Fatalf("decisions = %+v, want %s:%s in %s", authz.made(), resource, action, tenant)
}

// gdprExports lists the export requests recorded for gdprUser.
func gdprExports(t *testing.T, exports *iam.MemoryDataExportStorage) []*iam.DataExportRequest {
	t.Helper()
	listed, err := exports.ListExportRequests(context.Background(), iam.ListExportRequestsOptions{TenantID: gdprTenant, UserID: 71})
	require.NoError(t, err)
	return listed
}

// systemDataOutRequest is the system administrator's request naming tenant,
// carrying the route's permission as the unified server hands it over.
func systemDataOutRequest(t *testing.T, tenant, user string, body []byte, resource, action string) *http.Request {
	t.Helper()
	req := tenantAdminDataOutRequest(tenant, user, body)
	req = req.WithContext(tenantctx.WithSystem(req.Context()))
	return systemAdminLiftRequest(t, req, resource, action)
}

// gdprAuditRecorder records the GDPR manager's audit events.
type gdprAuditRecorder struct {
	mu     sync.Mutex
	actors map[string][]string // action -> actor user IDs
}

func (a *gdprAuditRecorder) LogGDPREvent(_ context.Context, _, userID, action string, _ map[string]interface{}) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.actors == nil {
		a.actors = map[string][]string{}
	}
	a.actors[action] = append(a.actors[action], userID)
	return nil
}

func (a *gdprAuditRecorder) actorsOf(action string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.actors[action]...)
}

// setupAuditedGDPRHandler is setupGDPRDownloadHandler with the GDPR manager's
// audit events recorded.
func setupAuditedGDPRHandler(t *testing.T) (*IAMHandler, *iam.MemoryDataExportStorage, *gdprAuditRecorder) {
	t.Helper()
	memStorage := iam.NewMemoryStorage()
	exportStore := iam.NewMemoryDataExportStorage()
	audit := &gdprAuditRecorder{}
	manager, err := iam.NewGDPRManager(iam.GDPRManagerDependencies{
		ConsentStorage:    iam.NewMemoryConsentStorage(),
		DataExportStorage: exportStore,
		DeletionStorage:   iam.NewMemoryDeletionStorage(),
		UserStorage:       memStorage,
		AuditLogger:       audit,
	})
	require.NoError(t, err)
	require.NoError(t, memStorage.CreateUser(context.Background(), &iam.User{
		ID: 71, TenantID: gdprTenant, Email: "gdpr@example.com",
	}))

	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	mockSvc := &gdprDownloadService{MockQuicBaaS: testutil.NewMockQuicBaaS(), manager: manager}
	cfg := DefaultConfig()
	cfg.Address = ":0"
	server, err := NewServer(mockSvc.MockQuicBaaS, cfg, log)
	require.NoError(t, err)
	t.Cleanup(func() { server.Close() })
	server.service = mockSvc
	server.SetBarrierScopeAuthorizer(&scopeAuthorizerStub{})
	return NewIAMHandler(IAMHandlerDependencies{Server: server}), exportStore, audit
}

func TestGenerateBackupCodes_TenantAdminSucceeds(t *testing.T) {
	handler, cleanup := setupMFAHandler(t)
	defer cleanup()
	authz := &scopeAuthorizerStub{}
	handler.server.SetBarrierScopeAuthorizer(authz)

	w := httptest.NewRecorder()
	handler.GenerateBackupCodes(w, tenantAdminDataOutRequest(mfaTenant, mfaUser, nil))

	assert.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assertDecided(t, authz, mfaTenant, "tenants", "delete")
}

func TestGenerateBackupCodes_SystemCallerInAnotherTenantIsRefused(t *testing.T) {
	handler, cleanup := setupMFAHandler(t)
	defer cleanup()
	authz := &scopeAuthorizerStub{}
	handler.server.SetBarrierScopeAuthorizer(authz)

	w := httptest.NewRecorder()
	handler.GenerateBackupCodes(w, systemDataOutRequest(t, mfaTenant, mfaUser, nil, "users", "update"))

	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.NotContains(t, w.Body.String(), "codes", "a refused caller receives no backup codes")
	assert.Empty(t, authz.made(), "the refusal renders no decision in the named tenant")
}

func TestRequestDataExport_TenantAdminSucceeds(t *testing.T) {
	handler, exports, cleanup := setupGDPRDownloadHandler(t)
	defer cleanup()
	authz := &scopeAuthorizerStub{}
	handler.server.SetBarrierScopeAuthorizer(authz)

	w := httptest.NewRecorder()
	handler.RequestDataExport(w, tenantAdminDataOutRequest(gdprTenant, gdprUser, []byte(`{"format":"json"}`)))

	assert.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())
	assert.Len(t, gdprExports(t, exports), 1, "the tenant admin's export is recorded in its tenant")
	assertDecided(t, authz, gdprTenant, "tenants", "delete")
}

func TestRequestDataExport_UsersReadOnlyCallerIsRefused(t *testing.T) {
	handler, exports, cleanup := setupGDPRDownloadHandler(t)
	defer cleanup()
	authz := &scopeAuthorizerStub{err: &ForbiddenError{Reason: "tenants:delete denied"}}
	handler.server.SetBarrierScopeAuthorizer(authz)

	w := httptest.NewRecorder()
	handler.RequestDataExport(w, tenantAdminDataOutRequest(gdprTenant, gdprUser, []byte(`{"format":"json"}`)))

	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Empty(t, gdprExports(t, exports), "a caller holding only users:read leaves no export request")
	assertDecided(t, authz, gdprTenant, "tenants", "delete")
}

// The export's requester, which the GDPR manager records and names as the
// actor of data_export.requested and data_export.completed, is the
// authenticated caller whatever requested_by says (#3864).
func TestRequestDataExport_RequestedByIsTheCaller(t *testing.T) {
	for name, body := range map[string]string{
		"omitted":     `{"format":"json"}`,
		"conflicting": `{"format":"json","requested_by":"71"}`,
	} {
		t.Run(name, func(t *testing.T) {
			handler, exports, audit := setupAuditedGDPRHandler(t)

			w := httptest.NewRecorder()
			handler.RequestDataExport(w, tenantAdminDataOutRequest(gdprTenant, gdprUser, []byte(body)))

			require.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())
			listed := gdprExports(t, exports)
			require.Len(t, listed, 1)
			assert.Equal(t, tenantAdminAccount, listed[0].RequestedBy)
			assert.Equal(t, []string{strconv.FormatUint(tenantAdminAccount, 10)}, audit.actorsOf("data_export.requested"),
				"the audit event names the authenticated requester")
		})
	}
}

// usernameCallerService resolves a subject the way the identity store does
// when the subject carries no verified user id: by the name it presents.
type usernameCallerService struct {
	*gdprDownloadService
	accounts map[string]uint64
}

func (s *usernameCallerService) ResolveCallerAccount(_ context.Context, subject interfaces.Subject) (uint64, error) {
	if subject.UserID != 0 {
		return subject.UserID, nil
	}
	if id, ok := s.accounts[subject.ID]; ok {
		return id, nil
	}
	return 0, &service.CallerAccountRefusedError{Reason: "the authenticated caller does not name a user account"}
}

// A service token carries no verified uid, so it names no account even when
// it holds the grant and its subject equals a user's username: it is refused
// before any export is created, and no user is recorded as its requester.
func TestRequestDataExport_UnboundServiceTokenIsNotAUser(t *testing.T) {
	handler, exports, audit := setupAuditedGDPRHandler(t)
	handler.server.service = &usernameCallerService{
		gdprDownloadService: handler.server.service.(*gdprDownloadService),
		accounts:            map[string]uint64{"svc-export": 72},
	}
	req := httptest.NewRequest(http.MethodPost, "/x", bytes.NewReader([]byte(`{"format":"json"}`)))
	identity := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "svc-export", TenantID: gdprTenant}, 0)
	ctx := auth.ContextWithIdentitySubject(qrdbsdk.WithIdentity(req.Context(), identity))
	req = withChiParams(req.WithContext(ctx), map[string]string{"tenant_id": gdprTenant, "user_id": gdprUser})

	w := httptest.NewRecorder()
	handler.RequestDataExport(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Empty(t, gdprExports(t, exports), "a service token leaves no export request")
	assert.Empty(t, audit.actorsOf("data_export.requested"), "no user is recorded as the service's requester")
}

// exportReads are the two routes that read a stored export.
func exportReads(h *IAMHandler) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{"status": h.GetExportStatus, "download": h.DownloadExport}
}

// completedExport stores a completed export of gdprUser and returns its ID.
func completedExport(t *testing.T, exports *iam.MemoryDataExportStorage) string {
	t.Helper()
	ctx := context.Background()
	rec, err := exports.CreateExportRequest(ctx, iam.CreateDataExportOptions{
		TenantID: gdprTenant, UserID: 71, RequestedBy: 71, Format: iam.DataExportFormatJSON,
	})
	require.NoError(t, err)
	rec.Status = iam.DataExportStatusCompleted
	require.NoError(t, exports.UpdateExportRequest(ctx, rec))
	return rec.ID
}

// withExportID names exportID in req's URL.
func withExportID(req *http.Request, exportID string) *http.Request {
	chi.RouteContext(req.Context()).URLParams.Add("export_id", exportID)
	return req
}

// assertNoExport fails t when w carries any part of gdprUser's export.
func assertNoExport(t *testing.T, w *httptest.ResponseRecorder, exportID string) {
	t.Helper()
	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.NotContains(t, w.Body.String(), "gdpr@example.com")
	assert.NotContains(t, w.Body.String(), exportID)
	assert.Empty(t, w.Header().Get("Content-Disposition"))
}

// The route's users:read is all the verified owner needs: no further
// decision is asked, so a denying authorizer does not matter (#341).
func TestExportReads_OwnerReadsOwnExport(t *testing.T) {
	handler, exports, cleanup := setupGDPRDownloadHandler(t)
	defer cleanup()
	authz := &scopeAuthorizerStub{err: &ForbiddenError{Reason: "tenants:read denied"}}
	handler.server.SetBarrierScopeAuthorizer(authz)
	exportID := completedExport(t, exports)

	for name, read := range exportReads(handler) {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: "owner", TenantID: gdprTenant})
			ctx = auth.SubjectIntoContext(ctx, interfaces.Subject{
				ID: "owner", Authenticated: true, UserID: 71, IDKind: interfaces.SubjectIDUserID,
			})
			w := httptest.NewRecorder()
			read(w, withChiParams(req.WithContext(ctx), map[string]string{
				"tenant_id": gdprTenant, "user_id": gdprUser, "export_id": exportID,
			}))
			assert.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
			assert.Empty(t, authz.made(), "the owner is asked for no tenant grant")
		})
	}
}

// A caller holding only users:read is refused another account's export and
// receives no byte of it.
func TestExportReads_UsersReadOnlyCallerIsRefused(t *testing.T) {
	handler, exports, cleanup := setupGDPRDownloadHandler(t)
	defer cleanup()
	exportID := completedExport(t, exports)

	for name, read := range exportReads(handler) {
		t.Run(name, func(t *testing.T) {
			authz := &scopeAuthorizerStub{err: &ForbiddenError{Reason: "tenants:read denied"}}
			handler.server.SetBarrierScopeAuthorizer(authz)
			w := httptest.NewRecorder()
			read(w, withExportID(tenantAdminDataOutRequest(gdprTenant, gdprUser, nil), exportID))
			assertNoExport(t, w, exportID)
			assertDecided(t, authz, gdprTenant, "tenants", "read")
		})
	}
}

func TestExportReads_TenantAdminReadsAnotherAccount(t *testing.T) {
	handler, exports, cleanup := setupGDPRDownloadHandler(t)
	defer cleanup()
	exportID := completedExport(t, exports)

	for name, read := range exportReads(handler) {
		t.Run(name, func(t *testing.T) {
			authz := &scopeAuthorizerStub{}
			handler.server.SetBarrierScopeAuthorizer(authz)
			w := httptest.NewRecorder()
			read(w, withExportID(tenantAdminDataOutRequest(gdprTenant, gdprUser, nil), exportID))
			assert.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
			assertDecided(t, authz, gdprTenant, "tenants", "read")
		})
	}
}

// A service token names no account, even when its subject equals the export
// owner's username: it takes no owner exemption.
func TestExportReads_UnboundServiceTokenIsNotTheOwner(t *testing.T) {
	handler, exports, cleanup := setupGDPRDownloadHandler(t)
	defer cleanup()
	handler.server.service = &usernameCallerService{
		gdprDownloadService: handler.server.service.(*gdprDownloadService),
		accounts:            map[string]uint64{"svc-export": 71},
	}
	exportID := completedExport(t, exports)

	for name, read := range exportReads(handler) {
		t.Run(name, func(t *testing.T) {
			authz := &scopeAuthorizerStub{err: &ForbiddenError{Reason: "tenants:read denied"}}
			handler.server.SetBarrierScopeAuthorizer(authz)
			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			identity := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "svc-export", TenantID: gdprTenant}, 0)
			ctx := auth.ContextWithIdentitySubject(qrdbsdk.WithIdentity(req.Context(), identity))
			w := httptest.NewRecorder()
			read(w, withChiParams(req.WithContext(ctx), map[string]string{
				"tenant_id": gdprTenant, "user_id": gdprUser, "export_id": exportID,
			}))
			assertNoExport(t, w, exportID)
			assertDecided(t, authz, gdprTenant, "tenants", "read")
		})
	}
}

func TestRequestDataExport_SystemCallerInAnotherTenantIsRefused(t *testing.T) {
	handler, exports, cleanup := setupGDPRDownloadHandler(t)
	defer cleanup()
	authz := &scopeAuthorizerStub{}
	handler.server.SetBarrierScopeAuthorizer(authz)

	w := httptest.NewRecorder()
	handler.RequestDataExport(w, systemDataOutRequest(t, gdprTenant, gdprUser, []byte(`{"format":"json"}`), "users", "read"))

	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Empty(t, gdprExports(t, exports), "a refused export request records nothing")
	assert.Empty(t, authz.made(), "the refusal renders no decision in the named tenant")
}
