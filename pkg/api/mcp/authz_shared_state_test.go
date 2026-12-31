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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// The cache is one store every tenant shares: its flush needs the Security
// Officer's cross-tenant shared-state permission, not a tenant Admin's
// admin:capabilities (SPEC row multi-tenancy, #1656).
func TestCacheClearTool_NeedsSharedStateManage(t *testing.T) {
	resource, action, ok := getToolQRDBPermission("quicbaas_cache_clear")
	require.True(t, ok, "quicbaas_cache_clear has no permission mapping")
	assert.Equal(t, string(quicbaaspermission.SharedStateManage), resource+":"+action)
}
