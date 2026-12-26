//go:build mcp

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

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
)

// TestAppValidateCredentialsToolNeedsPermission runs go-qrdb's own authorizer
// on the grant the served tool declares: a caller that holds only another
// permission is refused, whichever other permission of the app verbs it is.
func TestAppValidateCredentialsToolNeedsPermission(t *testing.T) {
	const tool = "quicbaas_iam_app_validate_credentials"
	var resource, action string
	for _, spec := range ModuleTools() {
		if spec.Name == tool {
			require.False(t, spec.Public, "the tool must not be public")
			resource, action = spec.Resource, spec.Action
		}
	}
	require.NotEmpty(t, resource, "tool %q is not served", tool)

	authorize := func(granted permission.Permission) error {
		authorizer := rbac.New(&secretsVaultRoleServicer{granted: granted})
		identity := &qrdbauth.Identity{Subject: "caller", TenantID: "tenant-a", Roles: []string{"viewer"}}
		return authorizer.Authorize(tenant.WithTenantID(context.Background(), "tenant-a"), identity, resource, action)
	}

	assert.NoError(t, authorize("tenants:read"), "the grant of POST /api/v1/iam/validate-client admits the caller")
	assert.Error(t, authorize("tenants:create"), "the rotate grant alone does not")
	assert.Error(t, authorize("kv:read"))
}
