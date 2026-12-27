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

// TestStartImpersonation_HonoursResourceScopes: an assignment limited to some
// users allows the impersonation of those and of nobody else, and one whose
// scopes name no user allows none.
func TestStartImpersonation_HonoursResourceScopes(t *testing.T) {
	const actor, target = 30051, 50001
	user := func(pattern string) ResourceScope {
		return ResourceScope{ResourceType: "user", ResourcePattern: pattern}
	}
	role := ResourceScope{ResourceType: "role", ResourcePattern: "*"}
	for _, tc := range []struct {
		name    string
		scopes  []ResourceScope
		allowed bool
	}{
		{"no scopes", nil, true},
		{"the target's ID", []ResourceScope{user("50001")}, true},
		{"the target's ID with its type", []ResourceScope{user("user:50001")}, true},
		{"every user", []ResourceScope{user("user:*")}, true},
		{"the target among other scopes", []ResourceScope{role, user("50002"), user("50001")}, true},
		{"another user", []ResourceScope{user("user:50002")}, false},
		{"a prefix the target does not have", []ResourceScope{user("user:6*")}, false},
		{"only another resource type", []ResourceScope{role}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tenantctx.WithSystem(context.Background())
			manager := newTenantScopeTestManager(t)
			_, err := manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
				UserID:         actor,
				AdminRole:      AdminRoleSuperAdmin,
				TenantIDs:      []string{"tenant-1"},
				ResourceScopes: tc.scopes,
				GrantedBy:      "test",
			})
			require.NoError(t, err)

			session, err := manager.StartImpersonation(ctxWithActor(actor), &StartImpersonationOptions{
				TargetUserID: target,
				TenantID:     "tenant-1",
				Reason:       "support",
			})
			if !tc.allowed {
				require.ErrorIs(t, err, ErrImpersonationNotAllowed)
				assert.Nil(t, session)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, uint64(target), session.TargetUserID)
		})
	}
}
