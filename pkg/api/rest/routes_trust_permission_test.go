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

import "testing"

// TestFrozenPermissions_CrossSignedRootsIsCertsRead pins the REST permission
// of the cross-signed root pool to certs:read, the permission gRPC
// (TrustService/CrossSignedRootPool) and MCP
// (quicbaas_trust_cross_signed_root_pool) check for the same read. trust:read
// is tenant-only in go-qrdb, so under it the system tenant's admin was refused
// the pool on REST and QUIC while the other transports served it.
func TestFrozenPermissions_CrossSignedRootsIsCertsRead(t *testing.T) {
	const route = "GET /api/v1/trust/cross-signed-roots"
	got, ok := frozenRoutePermissions[route]
	if !ok {
		t.Fatalf("%s has no frozen permission entry", route)
	}
	if got.auth != RouteAuthPermission || got.resource != "certs" || got.action != "read" {
		t.Errorf("%s = {auth: %v, %s:%s}, want a permission route on certs:read",
			route, got.auth, got.resource, got.action)
	}
}
