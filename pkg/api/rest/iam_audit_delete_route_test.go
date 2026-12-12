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
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// singleGrantRoleServicer resolves every role to exactly one permission, so
// go-qrdb's real RBAC authorizer decides a principal that holds only granted.
type singleGrantRoleServicer struct {
	role.RoleServicer
	granted permission.Permission
}

func (r *singleGrantRoleServicer) ResolvePermissions(context.Context, []string) ([]permission.Permission, error) {
	return []permission.Permission{r.granted}, nil
}

// authorizeAuditDeleteRoute runs the real RBAC authorizer for the frozen
// route permission of DELETE /api/v1/iam/audit against a principal holding
// only granted, in the principal's own tenant.
func authorizeAuditDeleteRoute(t *testing.T, granted permission.Permission) error {
	t.Helper()
	// The server registers QuicBaaS's permission vocabulary (scopes
	// included) with go-qrdb at startup; do the same here.
	quicbaaspermission.Register()
	resource, action, ok := routePermissionForPath("/api/v1/iam/audit", http.MethodDelete)
	require.True(t, ok, "DELETE /api/v1/iam/audit resolved no frozen permission")

	authorizer := rbac.New(&singleGrantRoleServicer{granted: granted})
	identity := &qrdbauth.Identity{Subject: "audit-caller", TenantID: "tenant-a", Roles: []string{"admin"}}
	ctx := tenant.WithTenantID(context.Background(), "tenant-a")
	return authorizer.Authorize(ctx, identity, resource, action)
}

// TestAuditDeleteRoute_RequiresAuditDelete pins issue #1748: pruning audit
// history is a delete, so the route requires audit_events:delete, the same
// verb the MCP quicbaas_iam_audit_delete tool is gated on. It lives in
// QuicBaaS's "audit_events" family because go-qrdb owns "audit" (#1752).
func TestAuditDeleteRoute_RequiresAuditDelete(t *testing.T) {
	resource, action, ok := routePermissionForPath("/api/v1/iam/audit", http.MethodDelete)
	require.True(t, ok)
	assert.Equal(t, "audit_events:delete", resource+":"+action)

	assert.NoError(t, authorizeAuditDeleteRoute(t, "audit_events:delete"))
}

// TestAuditDeleteRoute_EventSurvivesDelete: the audit record is append-only,
// so an authorized DELETE answers deleted_count 0 and removes nothing, even
// when the service's logger (iam.DefaultAuditLogger over MemoryAuditStorage)
// could really delete.
func TestAuditDeleteRoute_EventSurvivesDelete(t *testing.T) {
	logger, err := iam.NewAuditLogger()
	require.NoError(t, err)
	t.Cleanup(func() { _ = logger.Close() })
	ctx := context.Background()
	require.NoError(t, logger.Log(ctx, &iam.AuditEvent{
		ID: "evt-old", TenantID: "tenant1", EventType: "authorization",
		Category: iam.AuditCategoryAuthentication, Action: "login",
		Outcome: iam.AuditOutcomeSuccess, Timestamp: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
	}))

	admin := newTestAdminManager(t)
	_, err = admin.CreateAssignment(tenantctx.WithSystem(ctx), iam.CreateAdminAssignmentOptions{
		UserID:      70001,
		AdminRole:   iam.AdminRoleTenantAdmin,
		TenantIDs:   []string{"tenant1"},
		Permissions: []iam.AdminPermission{iam.PermAuditDelete},
		GrantedBy:   "super",
	})
	require.NoError(t, err)
	svc := &adminAuditService{MockQuicBaaS: testutil.NewMockQuicBaaS(), admin: admin, audit: logger}
	handler := NewIAMHandler(IAMHandlerDependencies{Server: &Server{service: svc}})

	w := httptest.NewRecorder()
	handler.DeleteOldAuditEvents(w, auditDeleteReq(70001))
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), `"deleted_count":0`)

	ev, err := logger.GetEvent(ctx, "tenant1", "evt-old")
	require.NoError(t, err, "an audit event was deleted")
	assert.Equal(t, "evt-old", ev.ID)
}

// TestAuditDeleteRoute_QueryOnlyRefused proves a principal that may only
// query audit events is refused at the route, before the handler runs.
func TestAuditDeleteRoute_QueryOnlyRefused(t *testing.T) {
	assert.Error(t, authorizeAuditDeleteRoute(t, "audit:query"))
}
