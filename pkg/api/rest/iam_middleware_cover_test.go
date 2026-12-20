//go:build rest

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// An impersonation header with an unknown session ID is rejected with 401.
func TestImpersonationMiddleware_InvalidSession(t *testing.T) {
	handler, _ := newTestIAMHandler(t)

	nextCalled := false
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { nextCalled = true })

	req := httptest.NewRequest(http.MethodGet, "/api/v1/resource", nil)
	req.Header.Set("X-Impersonation-Session-ID", "does-not-exist")
	w := httptest.NewRecorder()
	handler.ImpersonationMiddleware(next).ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.False(t, nextCalled)
}

// A valid active impersonation session enriches the context and passes through.
func TestImpersonationMiddleware_ValidSession(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	session := startTenantImpersonation(t, mockSvc)

	gotContext := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if iam.GetImpersonationContext(r.Context()) != nil {
			gotContext = true
		}
		w.WriteHeader(http.StatusOK)
	})

	// The auth middleware runs first and binds the caller's tenant.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/resource", nil)
	req = req.WithContext(tenantctx.WithTenant(ctxWithTestUser(req.Context(), 50100, "tenant_1"), "tenant_1"))
	req.Header.Set("X-Impersonation-Session-ID", session.ID)
	w := httptest.NewRecorder()
	handler.ImpersonationMiddleware(next).ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	assert.True(t, gotContext, "impersonation context must be on the request")
}

// A caller in another tenant cannot ride a session that impersonates into
// tenant_1 (#2745): the session is not visible to it.
func TestImpersonationMiddleware_ForeignTenantSessionRefused(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	session := startTenantImpersonation(t, mockSvc)

	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/resource", nil)
	req = req.WithContext(tenantctx.WithTenant(ctxWithTestUser(req.Context(), 50200, "tenant_2"), "tenant_2"))
	req.Header.Set("X-Impersonation-Session-ID", session.ID)
	w := httptest.NewRecorder()
	handler.ImpersonationMiddleware(next).ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.False(t, reached, "a foreign tenant's session must not reach the handler")
}

// startTenantImpersonation grants user 50100 impersonation in tenant_1 and
// starts a session impersonating user 50001 there.
func startTenantImpersonation(t *testing.T, mockSvc *mockQuicBaaSWithAdmin) *iam.ImpersonationSession {
	t.Helper()
	ctx := context.Background()
	_, err := mockSvc.adminManager.CreateAssignment(tenantctx.WithSystem(ctx), iam.CreateAdminAssignmentOptions{
		UserID:      50100,
		AdminRole:   iam.AdminRoleSuperAdmin,
		TenantIDs:   []string{"tenant_1"},
		Permissions: []iam.AdminPermission{iam.PermUserImpersonate},
		GrantedBy:   "system",
	})
	require.NoError(t, err)

	// The tenant is bound as injectPrincipal binds it from the subject.
	session, err := mockSvc.adminManager.StartImpersonation(
		tenantctx.WithTenant(ctxWithTestUser(ctx, 50100, "tenant_1"), "tenant_1"),
		&iam.StartImpersonationOptions{
			TargetUserID: 50001,
			TenantID:     "tenant_1",
			Reason:       "support",
			Duration:     time.Hour,
		})
	require.NoError(t, err)
	return session
}

// ImpersonationAuditMiddleware records the operation when an impersonation
// context is present on the request.
func TestImpersonationAuditMiddleware_Records(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	ctx := tenantctx.WithSystem(context.Background())

	_, err := mockSvc.adminManager.CreateAssignment(tenantctx.WithSystem(ctx), iam.CreateAdminAssignmentOptions{
		UserID:      50100,
		AdminRole:   iam.AdminRoleSuperAdmin,
		TenantIDs:   []string{"tenant_1"},
		Permissions: []iam.AdminPermission{iam.PermUserImpersonate},
		GrantedBy:   "system",
	})
	require.NoError(t, err)

	session, err := mockSvc.adminManager.StartImpersonation(
		ctxWithTestUser(ctx, 50100, "tenant_1"),
		&iam.StartImpersonationOptions{
			TargetUserID: 50002, TenantID: "tenant_1",
			Reason: "support", Duration: time.Hour,
		})
	require.NoError(t, err)

	impCtx := iam.ImpersonationContextFromSession(session)
	reqCtx := iam.WithImpersonationContext(context.Background(), impCtx)

	nextCalled := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/resource", nil).WithContext(reqCtx)
	w := httptest.NewRecorder()
	handler.ImpersonationAuditMiddleware(next).ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, nextCalled)
}
