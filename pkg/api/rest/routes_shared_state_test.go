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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// The cache is one store every tenant shares: its flush needs the Security
// Officer's cross-tenant shared-state permission, not a tenant Admin's
// admin:capabilities (SPEC row multi-tenancy, #1656).
func TestCacheClearRoute_NeedsSharedStateManage(t *testing.T) {
	fp, ok := frozenRoutePermissions["POST /api/v1/cache/clear"]
	require.True(t, ok, "POST /api/v1/cache/clear has no permission entry")
	assert.Equal(t, RouteAuthPermission, fp.auth)
	assert.Equal(t, string(permission.SharedStateManage), fp.resource+":"+fp.action)
}
