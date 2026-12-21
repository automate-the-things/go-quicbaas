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
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// The operations whose response carries a tenant's secrets or data out of it
// (generating a user's backup codes, requesting a user's data export) belong
// to the tenant: its own admin runs them under the route's users:* grant, and
// the system administrator naming the tenant in the URL is refused before any
// decision is rendered there (go-quicbaas#2945). Session creation is covered
// in iam_mfa_cross_user_test.go.

// tenantAdminDataOutRequest is a request of tenant's own admin naming tenant.
func tenantAdminDataOutRequest(tenant, user string, body []byte) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/x", bytes.NewReader(body))
	ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: "admin", TenantID: tenant})
	return withChiParams(req.WithContext(ctx), map[string]string{"tenant_id": tenant, "user_id": user})
}

// systemDataOutRequest is the system administrator's request naming tenant,
// carrying the route's permission as the unified server hands it over.
func systemDataOutRequest(t *testing.T, tenant, user string, body []byte, resource, action string) *http.Request {
	t.Helper()
	req := tenantAdminDataOutRequest(tenant, user, body)
	req = req.WithContext(tenantctx.WithSystem(req.Context()))
	return systemAdminLiftRequest(t, req, resource, action)
}

func TestGenerateBackupCodes_TenantAdminSucceeds(t *testing.T) {
	handler, cleanup := setupMFAHandler(t)
	defer cleanup()
	authz := &scopeAuthorizerStub{}
	handler.server.SetBarrierScopeAuthorizer(authz)

	w := httptest.NewRecorder()
	handler.GenerateBackupCodes(w, tenantAdminDataOutRequest(mfaTenant, mfaUser, nil))

	assert.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Empty(t, authz.made(), "the tenant's own admin is decided by the route grant alone")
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

	w := httptest.NewRecorder()
	handler.RequestDataExport(w, tenantAdminDataOutRequest(gdprTenant, gdprUser, []byte(`{"format":"json"}`)))

	assert.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())
	listed, err := exports.ListExportRequests(context.Background(), iam.ListExportRequestsOptions{TenantID: gdprTenant, UserID: 71})
	assert.NoError(t, err)
	assert.Len(t, listed, 1, "the tenant admin's export is recorded in its tenant")
}

func TestRequestDataExport_SystemCallerInAnotherTenantIsRefused(t *testing.T) {
	handler, exports, cleanup := setupGDPRDownloadHandler(t)
	defer cleanup()
	authz := &scopeAuthorizerStub{}
	handler.server.SetBarrierScopeAuthorizer(authz)

	w := httptest.NewRecorder()
	handler.RequestDataExport(w, systemDataOutRequest(t, gdprTenant, gdprUser, []byte(`{"format":"json"}`), "users", "read"))

	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	listed, err := exports.ListExportRequests(context.Background(), iam.ListExportRequestsOptions{TenantID: gdprTenant, UserID: 71})
	assert.NoError(t, err)
	assert.Empty(t, listed, "a refused export request records nothing")
	assert.Empty(t, authz.made(), "the refusal renders no decision in the named tenant")
}
