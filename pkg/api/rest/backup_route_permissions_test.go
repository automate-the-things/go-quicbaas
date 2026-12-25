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
)

// TestBackupRoutePermissions pins the permission of every REST backup route.
// Restore and verify require backup:restore and backup:verify, as the gRPC
// and MCP transports do, so a principal holding only backup:create cannot
// restore or verify a backup over REST.
func TestBackupRoutePermissions(t *testing.T) {
	t.Parallel()

	cases := []struct {
		method string
		path   string
		want   string
	}{
		{"POST", "/api/v1/backups", "backup:create"},
		{"GET", "/api/v1/backups", "backup:list"},
		{"GET", "/api/v1/backups/b1/status", "backup:read"},
		{"DELETE", "/api/v1/backups/b1", "backup:delete"},
		{"POST", "/api/v1/backups/b1/restore", "backup:restore"},
		{"POST", "/api/v1/backups/b1/verify", "backup:verify"},
	}
	for _, tc := range cases {
		resource, action, ok := routePermissionForPath(tc.path, tc.method)
		require.Truef(t, ok, "%s %s resolved no permission", tc.method, tc.path)
		assert.Equalf(t, tc.want, resource+":"+action, "%s %s", tc.method, tc.path)
	}

	// A principal is admitted to a route only when it holds the route's
	// permission.
	admits := func(held, method, path string) bool {
		resource, action, ok := routePermissionForPath(path, method)
		require.True(t, ok)
		return resource+":"+action == held
	}
	restore := "/api/v1/backups/b1/restore"
	verify := "/api/v1/backups/b1/verify"
	assert.False(t, admits("backup:create", "POST", restore), "backup:create opens restore")
	assert.False(t, admits("backup:create", "POST", verify), "backup:create opens verify")
	assert.True(t, admits("backup:restore", "POST", restore))
	assert.False(t, admits("backup:restore", "POST", verify))
	assert.True(t, admits("backup:verify", "POST", verify))
	assert.False(t, admits("backup:verify", "POST", restore))
}
