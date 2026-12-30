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

package server

import "testing"

func TestTenantPolicyProviderNeedsStore(t *testing.T) {
	p, err := (&Server{}).tenantPolicyProvider()
	if p != nil || err != nil {
		t.Fatalf("tenantPolicyProvider() = %v, %v; want nil, nil without a tenant store", p, err)
	}
}
