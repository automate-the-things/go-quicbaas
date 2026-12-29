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

package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// A caller with no tenant bound is refused by every helper: it is never read
// as the system.
func TestAdminScope_UnboundCallerRefused(t *testing.T) {
	ctx := context.Background()
	assignment := &AdminAssignment{ID: "a", TenantIDs: []string{"tenant-1"}}
	session := &ImpersonationSession{ID: "s", TenantID: "tenant-1"}

	requireForbidden(t, AuthorizeAdminAssignmentTenants(ctx, "op", []string{"tenant-1"}))
	requireForbidden(t, AuthorizeAdminAssignment(ctx, "op", assignment))
	_, err := ScopeAdminAssignmentList(ctx, "op", ListAdminAssignmentsOptions{TenantID: "tenant-1"})
	requireForbidden(t, err)
	assignments, err := FilterAdminAssignments(ctx, "op", []*AdminAssignment{assignment})
	requireForbidden(t, err)
	assert.Nil(t, assignments)
	_, err = ScopeAdminTenant(ctx, "op", "tenant-1")
	requireForbidden(t, err)
	requireForbidden(t, AuthorizeImpersonationSession(ctx, "op", session))
	sessions, err := FilterImpersonationSessions(ctx, "op", []*ImpersonationSession{session})
	requireForbidden(t, err)
	assert.Nil(t, sessions)
}

func TestAdminScope_TenantAndSystemCallers(t *testing.T) {
	own := &AdminAssignment{ID: "own", TenantIDs: []string{"tenant-1"}}
	own2 := &AdminAssignment{ID: "own-2", TenantIDs: []string{"tenant-1"}}
	other := &AdminAssignment{ID: "other", TenantIDs: []string{"tenant-2"}}
	shared := &AdminAssignment{ID: "shared", TenantIDs: []string{"tenant-1", "tenant-2"}}
	systemScope := &AdminAssignment{ID: "system-scope"}
	ownSession := &ImpersonationSession{ID: "own", TenantID: "tenant-1"}
	ownSession2 := &ImpersonationSession{ID: "own-2", TenantID: "tenant-1"}
	otherSession := &ImpersonationSession{ID: "other", TenantID: "tenant-2"}

	for _, tc := range []struct {
		name   string
		ctx    context.Context
		system bool
		// What an omitted tenant resolves to.
		omitted     string
		assignments []*AdminAssignment
		sessions    []*ImpersonationSession
	}{
		{
			name: "tenant-1", ctx: tenantCtx("tenant-1"), omitted: "tenant-1",
			assignments: []*AdminAssignment{own, own2},
			sessions:    []*ImpersonationSession{ownSession, ownSession2},
		},
		{
			name: "system", ctx: tenantctx.WithSystem(context.Background()), system: true,
			assignments: []*AdminAssignment{own, other, shared, systemScope, own2},
			sessions:    []*ImpersonationSession{ownSession, otherSession, ownSession2},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Tenants a new assignment names.
			require.NoError(t, AuthorizeAdminAssignmentTenants(tc.ctx, "op", []string{"tenant-1"}))
			for _, tenantIDs := range [][]string{nil, {"tenant-1", "tenant-2"}} {
				err := AuthorizeAdminAssignmentTenants(tc.ctx, "op", tenantIDs)
				if tc.system {
					assert.NoError(t, err, "%v", tenantIDs)
				} else {
					requireForbidden(t, err)
				}
			}

			// The tenant a list or a check names.
			for requested, want := range map[string]string{"": tc.omitted, "tenant-1": "tenant-1"} {
				opts, err := ScopeAdminAssignmentList(tc.ctx, "op", ListAdminAssignmentsOptions{TenantID: requested, UserID: 7, Limit: 3})
				require.NoError(t, err)
				assert.Equal(t, ListAdminAssignmentsOptions{TenantID: want, UserID: 7, Limit: 3}, opts)
				tenant, err := ScopeAdminTenant(tc.ctx, "op", requested)
				require.NoError(t, err)
				assert.Equal(t, want, tenant)
			}
			opts, listErr := ScopeAdminAssignmentList(tc.ctx, "op", ListAdminAssignmentsOptions{TenantID: "tenant-2"})
			tenant, tenantErr := ScopeAdminTenant(tc.ctx, "op", "tenant-2")
			if tc.system {
				require.NoError(t, listErr)
				require.NoError(t, tenantErr)
				assert.Equal(t, "tenant-2", opts.TenantID)
				assert.Equal(t, "tenant-2", tenant)
			} else {
				require.Error(t, listErr)
				require.Error(t, tenantErr)
			}

			// Existing records.
			require.NoError(t, AuthorizeAdminAssignment(tc.ctx, "op", own))
			for _, a := range []*AdminAssignment{other, shared, systemScope} {
				err := AuthorizeAdminAssignment(tc.ctx, "op", a)
				if tc.system {
					assert.NoError(t, err, a.ID)
				} else {
					assert.ErrorIs(t, err, ErrAdminAssignmentNotFound, a.ID)
				}
			}
			require.NoError(t, AuthorizeImpersonationSession(tc.ctx, "op", ownSession))
			err := AuthorizeImpersonationSession(tc.ctx, "op", otherSession)
			if tc.system {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, ErrImpersonationSessionNotFound)
			}
			assert.Error(t, AuthorizeAdminAssignment(tc.ctx, "op", nil))
			assert.Error(t, AuthorizeImpersonationSession(tc.ctx, "op", nil))

			// Listings, in order.
			assignments, err := FilterAdminAssignments(tc.ctx, "op", []*AdminAssignment{own, nil, other, shared, systemScope, own2})
			require.NoError(t, err)
			assert.Equal(t, tc.assignments, assignments)
			sessions, err := FilterImpersonationSessions(tc.ctx, "op", []*ImpersonationSession{ownSession, nil, otherSession, ownSession2})
			require.NoError(t, err)
			assert.Equal(t, tc.sessions, sessions)
		})
	}
}
