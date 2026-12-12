//go:build mcp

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

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// cryptoSignRoleServicer grants one permission and holds no stored system
// role: the keys resource's system-role check resolves the canonical role
// identifier, as on a cluster that has not persisted one by name.
type cryptoSignRoleServicer struct {
	secretsVaultRoleServicer
}

func (*cryptoSignRoleServicer) GetRoleByName(_ context.Context, _, name string) (*role.Role, error) {
	return nil, &role.RoleNotFoundError{ID: name}
}

// authorizeCryptoSignRoute runs quicbaas_crypto_sign's route permission
// through the RBAC authorizer for a caller granted exactly one permission.
// quicbaas_crypto_sign is the call quicbaas-git-sign (git's gpg.ssh.program in
// a worker) makes to sign a commit over MCP (#906).
func authorizeCryptoSignRoute(t *testing.T, granted permission.Permission) error {
	t.Helper()
	quicbaaspermission.Register()
	resource, action, ok := getToolQRDBPermission("quicbaas_crypto_sign")
	require.True(t, ok, "quicbaas_crypto_sign has no route permission")

	authorizer := rbac.New(&cryptoSignRoleServicer{secretsVaultRoleServicer{granted: granted}})
	identity := &qrdbauth.Identity{Subject: "agent-session", TenantID: "tenant-a", Roles: []string{"admin"}}
	ctx := tenant.WithTenantID(context.Background(), "tenant-a")
	return authorizer.Authorize(ctx, identity, resource, action)
}

// TestCryptoSignRoute_RequiresKeysSign: the MCP signing call is admitted with
// keys:sign and refused without it, so a session that lacks the signing scope
// cannot sign a commit through the helper.
func TestCryptoSignRoute_RequiresKeysSign(t *testing.T) {
	resource, action, ok := getToolQRDBPermission("quicbaas_crypto_sign")
	require.True(t, ok)
	assert.Equal(t, "keys", resource)
	assert.Equal(t, "sign", action)

	assert.NoError(t, authorizeCryptoSignRoute(t, "keys:sign"))
	assert.Error(t, authorizeCryptoSignRoute(t, "keys:encrypt"))
}

// TestCryptoSignRoute_AgentSessionGrantCannotSign: no scope of the default
// agent session grant admits the signing call. A worker session signs commits
// over MCP only when its identity is granted keys:sign explicitly.
func TestCryptoSignRoute_AgentSessionGrantCannotSign(t *testing.T) {
	for _, scope := range iam.AgentSessionGrant() {
		assert.Error(t, authorizeCryptoSignRoute(t, permission.Permission(scope)),
			"agent session scope %q must not admit quicbaas_crypto_sign", scope)
	}
}
