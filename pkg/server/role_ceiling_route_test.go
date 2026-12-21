//go:build rest && !integration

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

package server

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// builtInPermissions returns the permissions qrdb's built-in role name grants
// in tenantID.
func builtInPermissions(t *testing.T, tenantID, name string) []string {
	t.Helper()
	for _, r := range qrdbsdk.BuiltInRoles(tenantID) {
		if !strings.EqualFold(r.Name, name) {
			continue
		}
		perms := make([]string, 0, len(r.Permissions))
		for _, p := range r.Permissions {
			perms = append(perms, string(p))
		}
		slices.Sort(perms)
		return perms
	}
	t.Fatalf("no built-in role %q", name)
	return nil
}

func tenantRolesPath(tenantID string) string {
	return "/api/v1/tenants/" + url.PathEscape(tenantID) + "/roles/"
}

// #2963 review P1 6: role writes through the routes the node registers,
// behind go-qrdb's registration-site authorization of the route permission,
// by a tenant admin provisioned the owner-approved way (the provisioner binds
// its first Admin, who activates with a passkey and signs in) holding the
// real session bearer. Role create and update carry tenants:create
// (routes_permissions_generated.go, #573), a cross-scope permission go-qrdb
// grants only to system-tenant identities, so the route refuses the tenant
// admin before the ceiling runs, even for a role within its grants, and
// nothing is written. When the route grant changes so tenant admins run their
// tenant's IAM, this test must turn into the in-ceiling success it pins out.
func TestRoleCeiling_ProvisionedTenantAdminThroughRegisteredRoutes(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()

	resp, err := f.p.Provision(ctx, inviteRequest())
	require.NoError(t, err)
	activation := f.restActivation(t)
	options, err := activation.ActivateFIDO2Begin(ctx, provisionTenantID, resp.InviteToken)
	require.NoError(t, err)
	_, err = activation.ActivateFIDO2Finish(ctx, provisionTenantID, resp.InviteToken, f.key.register(options))
	require.NoError(t, err)
	admin, err := f.c.identityStore.GetUser(ctx, provisionTenantID, resp.AdminUserID)
	require.NoError(t, err)
	session, err := f.restLogin(t, provisionTenantID, admin.Email)
	require.NoError(t, err)
	bearer := http.Header{"Authorization": {"Bearer " + session.Bearer}}

	// Within the ceiling: a permission both the tenant's Admin and its User
	// role grant (an in-tenant operation).
	adminPerms := builtInPermissions(t, provisionTenantID, "Admin")
	var held string
	for _, p := range builtInPermissions(t, provisionTenantID, "User") {
		if slices.Contains(adminPerms, p) {
			held = p
			break
		}
	}
	require.NotEmpty(t, held, "the Admin and User roles share a permission")

	rolesPath := tenantRolesPath(provisionTenantID)
	status, body := f.n.send(t, http.MethodPost, rolesPath,
		map[string]any{"id": "route-held", "name": "route-held", "permissions": []string{held}}, bearer)
	require.Equal(t, http.StatusForbidden, status, "the route grant refuses the tenant admin: %s", body)
	assert.Contains(t, string(body), "cross-scope permission requires system tenant",
		"refused by the route grant, not the ceiling")
	_, err = f.c.identityStore.GetRole(ctx, provisionTenantID, "route-held")
	require.Error(t, err, "a refused create writes nothing")

	other := inviteRequest()
	other.TenantID = "globex"
	_, err = f.p.Provision(ctx, other)
	require.NoError(t, err)
	status, body = f.n.send(t, http.MethodPost, tenantRolesPath(other.TenantID),
		map[string]any{"id": "route-foreign", "name": "route-foreign", "permissions": []string{held}}, bearer)
	require.Equal(t, http.StatusForbidden, status, "another tenant's role route refuses the session: %s", body)
	_, err = f.c.identityStore.GetRole(ctx, other.TenantID, "route-foreign")
	require.Error(t, err, "nothing is written in another tenant")
}
