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

//go:build integration
// +build integration

package iam_test

import (
	"sync"
	"testing"
)

// tenantReaders caches one inTenant view per server and tenant, so a test
// that reads a tenant many times enrolls its reader once. Test tenants have
// unique IDs, so an entry never outlives its tenant's use.
var tenantReaders = struct {
	sync.Mutex
	views map[string]*testCluster
}{views: map[string]*testCluster{}}

// inTenant returns a view of tc that acts inside tenantID as a user of that
// tenant bound to its built-in Admin role (asResolver). A test reads a
// tenant's records through it: the system admin's reach into another
// tenant (pkg/tenantctx/system_reach.go, SystemReach) covers no read of the
// tenant's data, so a GET of a tenant's records under
// /api/v1/tenants/{id}/ by the system admin answers 403. The first call for
// a tenant enrolls the user; later calls return the same view.
func (tc *testCluster) inTenant(t *testing.T, tenantID string) *testCluster {
	t.Helper()
	key := tc.httpEndpoint + "|" + tenantID

	tenantReaders.Lock()
	defer tenantReaders.Unlock()
	if view, ok := tenantReaders.views[key]; ok {
		return view
	}
	view := tc.asResolver(t, tenantID)
	tenantReaders.views[key] = view
	return view
}
