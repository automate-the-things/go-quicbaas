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

//go:build integration

package embedded

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	embeddedtransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
)

// pepFixture is a fresh tenant on the real embedded node holding a role
// that grants users:read and a role that grants nothing.
type pepFixture struct {
	client   iamsdk.Client
	ctx      context.Context
	tenantID string
	holderID string
	otherID  string
}

func newPEPFixture(t *testing.T) *pepFixture {
	t.Helper()

	tr, err := embeddedtransport.New(testService)
	require.NoError(t, err, "embedded transport")
	c := iamsdk.NewClient(tr)

	sysCtx := transport.ContextWithTenant(context.Background(), quicbaas.SystemTenantID)
	tenant, err := c.Tenant().Create(sysCtx, &iamsdk.CreateTenantRequest{
		Name: uniqueKey("pep-tenant"),
	})
	require.NoError(t, err, "Tenant().Create")
	require.NotEmpty(t, tenant.ID)

	ctx := transport.ContextWithTenant(context.Background(), tenant.ID)
	holder, err := c.Role().Create(ctx, tenant.ID, &iamsdk.CreateRoleRequest{
		Name:        uniqueKey("pep-reader"),
		Permissions: []string{"users:read"},
	})
	require.NoError(t, err, "Role().Create holder")
	other, err := c.Role().Create(ctx, tenant.ID, &iamsdk.CreateRoleRequest{
		Name:        uniqueKey("pep-other"),
		Permissions: []string{},
	})
	require.NoError(t, err, "Role().Create other")

	return &pepFixture{
		client:   c,
		ctx:      ctx,
		tenantID: tenant.ID,
		holderID: holder.ID,
		otherID:  other.ID,
	}
}

func (f *pepFixture) check(t *testing.T, subjectID string, roles []string) *iamsdk.CheckResponse {
	t.Helper()
	resp, err := f.client.PEP().Check(f.ctx, &iamsdk.CheckRequest{
		TenantID: f.tenantID,
		Resource: "users",
		Action:   "read",
		Subject: iamsdk.CheckSubject{
			ID:       subjectID,
			TenantID: f.tenantID,
			Roles:    roles,
		},
	})
	require.NoError(t, err, "PEP().Check subject=%s roles=%v", subjectID, roles)
	require.NotNil(t, resp)
	return resp
}

// TestEmbedded_PEPCheck_DeclaredPermissionAllowsHolderDeniesOthers proves
// that PEP Check on the embedded transport allows a subject whose role
// holds users:read and denies a subject without it (#2856).
func TestEmbedded_PEPCheck_DeclaredPermissionAllowsHolderDeniesOthers(t *testing.T) {
	f := newPEPFixture(t)

	allowed := f.check(t, "holder", []string{f.holderID})
	assert.True(t, allowed.Allowed, "holder of users:read must be allowed: %s", allowed.Reason)
	assert.Equal(t, iamsdk.EffectAllow, allowed.Effect)

	for name, roles := range map[string][]string{
		"other-role": {f.otherID},
		"no-roles":   nil,
	} {
		denied := f.check(t, name, roles)
		assert.False(t, denied.Allowed, "%s must be denied", name)
		assert.Equal(t, iamsdk.EffectDeny, denied.Effect, name)
		assert.NotEmpty(t, denied.Reason, name)
	}
}

// TestEmbedded_PEPCheck_AssignedRoleReachesCheck proves that AssignRole and
// RevokeRole on the embedded transport change what PEP Check decides for the
// roles read back from the user (#2856).
func TestEmbedded_PEPCheck_AssignedRoleReachesCheck(t *testing.T) {
	f := newPEPFixture(t)
	users := f.client.User()

	name := uniqueKey("pep-user")
	user, err := users.Create(f.ctx, f.tenantID, &iamsdk.CreateUserRequest{
		Username: name,
		Email:    name + "@example.com",
		Roles:    []string{f.otherID},
	})
	require.NoError(t, err, "User().Create")
	require.NotEmpty(t, user.ID)

	require.NoError(t, users.AssignRole(f.ctx, f.tenantID, user.ID, f.holderID), "AssignRole")
	got, err := users.Get(f.ctx, f.tenantID, user.ID)
	require.NoError(t, err, "User().Get after AssignRole")
	require.Contains(t, got.Roles, f.holderID)

	allowed := f.check(t, user.ID, got.Roles)
	assert.True(t, allowed.Allowed, "assigned role must allow users:read: %s", allowed.Reason)
	assert.Equal(t, iamsdk.EffectAllow, allowed.Effect)

	require.NoError(t, users.RevokeRole(f.ctx, f.tenantID, user.ID, f.holderID), "RevokeRole")
	got, err = users.Get(f.ctx, f.tenantID, user.ID)
	require.NoError(t, err, "User().Get after RevokeRole")
	require.NotContains(t, got.Roles, f.holderID)

	denied := f.check(t, user.ID, got.Roles)
	assert.False(t, denied.Allowed, "revoked role must no longer allow users:read")
	assert.Equal(t, iamsdk.EffectDeny, denied.Effect)
}

// TestEmbedded_PEPCheckBatch_HolderAllowedOthersDenied drives PEP CheckBatch
// on a real embedded node: the holder of users:read is allowed, a subject with
// a role lacking the permission and a subject with no roles are denied, and
// the batch totals agree with the per-request results.
func TestEmbedded_PEPCheckBatch_HolderAllowedOthersDenied(t *testing.T) {
	f := newPEPFixture(t)

	req := func(subjectID string, roles []string) iamsdk.CheckRequest {
		return iamsdk.CheckRequest{
			TenantID: f.tenantID,
			Resource: "users",
			Action:   "read",
			Subject: iamsdk.CheckSubject{
				ID:       subjectID,
				TenantID: f.tenantID,
				Roles:    roles,
			},
		}
	}

	resp, err := f.client.PEP().CheckBatch(f.ctx, &iamsdk.CheckBatchRequest{
		Requests: []iamsdk.CheckRequest{
			req("holder", []string{f.holderID}),
			req("other-role", []string{f.otherID}),
			req("no-roles", nil),
		},
	})
	require.NoError(t, err, "PEP().CheckBatch")
	require.NotNil(t, resp)
	require.Len(t, resp.Results, 3)

	assert.True(t, resp.Results[0].Allowed, "holder of users:read must be allowed: %s", resp.Results[0].Reason)
	assert.Equal(t, iamsdk.EffectAllow, resp.Results[0].Effect)

	for i, name := range []string{"other-role", "no-roles"} {
		denied := resp.Results[i+1]
		assert.False(t, denied.Allowed, "%s must be denied", name)
		assert.Equal(t, iamsdk.EffectDeny, denied.Effect, name)
		assert.NotEmpty(t, denied.Reason, name)
	}

	assert.False(t, resp.AllAllowed)
	assert.Equal(t, 1, resp.AllowedCount)
	assert.Equal(t, 2, resp.DeniedCount)
}

// TestEmbedded_PEPCheckBatch_MixedItems proves that a PEP CheckBatch on the
// embedded node decides every item with its own subject, roles and action:
// an item never takes the decision input of another item (#2745).
func TestEmbedded_PEPCheckBatch_MixedItems(t *testing.T) {
	f := newPEPFixture(t)

	item := func(subjectID string, roles []string, action string) iamsdk.CheckRequest {
		return iamsdk.CheckRequest{
			TenantID: f.tenantID,
			Resource: "users",
			Action:   action,
			Subject: iamsdk.CheckSubject{
				ID:       subjectID,
				TenantID: f.tenantID,
				Roles:    roles,
			},
		}
	}
	requests := []iamsdk.CheckRequest{
		item("holder", []string{f.holderID}, "read"),
		item("other-role", []string{f.otherID}, "read"),
		item("holder", []string{f.holderID}, "delete"),
		item("holder", []string{f.holderID}, "read"),
	}
	want := []bool{true, false, false, true}

	resp, err := f.client.PEP().CheckBatch(f.ctx, &iamsdk.CheckBatchRequest{Requests: requests})
	require.NoError(t, err, "PEP().CheckBatch")
	require.NotNil(t, resp)
	require.Len(t, resp.Results, len(want))
	for i, allowed := range want {
		assert.Equal(t, allowed, resp.Results[i].Allowed, "item %d: %s", i, resp.Results[i].Reason)
	}
	assert.False(t, resp.AllAllowed)
	assert.Equal(t, 2, resp.AllowedCount)
	assert.Equal(t, 2, resp.DeniedCount)

	stopped, err := f.client.PEP().CheckBatch(f.ctx, &iamsdk.CheckBatchRequest{
		Requests:   requests,
		StopOnDeny: true,
	})
	require.NoError(t, err, "PEP().CheckBatch stop_on_deny")
	require.NotNil(t, stopped)
	require.Len(t, stopped.Results, 2, "stop_on_deny ends at the first denial")
	assert.True(t, stopped.Results[0].Allowed, stopped.Results[0].Reason)
	assert.False(t, stopped.Results[1].Allowed)
}
