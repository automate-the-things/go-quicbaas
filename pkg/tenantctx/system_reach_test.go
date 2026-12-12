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

package tenantctx

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSystemReach(t *testing.T) {
	cases := []struct {
		name     string
		op       Operation
		hasOwner bool
		want     bool
	}{
		{"tenant create", TenantCreate, false, true},
		{"first invite with no owner", FirstOwnerInvite, false, true},
		{"first invite with an owner", FirstOwnerInvite, true, false},
		{"users, roles, sessions, secrets, certificates with an owner", Other, true, false},
		{"tenant data before an owner exists", Other, false, false},
		{"suspend with an owner", Suspend, true, true},
		{"resume with an owner", Resume, true, true},
		{"delete with an owner", Delete, true, true},
		{"quotas with an owner", Quotas, true, true},
		{"seal with an owner", Seal, true, true},
		{"unclassified operation", Operation(99), false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, SystemReach(tc.op, tc.hasOwner))
		})
	}
}

func TestSystemReachError_ProbeFailsClosed(t *testing.T) {
	ctx := context.Background()
	noOwner := func(context.Context, string) (bool, error) { return false, nil }
	owned := func(context.Context, string) (bool, error) { return true, nil }
	broken := func(context.Context, string) (bool, error) { return false, errors.New("store down") }

	require.NoError(t, systemReachError(ctx, "op", FirstOwnerInvite, SystemTenantID, "acme", noOwner))
	requireForbidden[*CrossTenantError](t, systemReachError(ctx, "op", FirstOwnerInvite, SystemTenantID, "acme", owned))
	requireForbidden[*CrossTenantError](t, systemReachError(ctx, "op", FirstOwnerInvite, SystemTenantID, "acme", broken))
	requireForbidden[*CrossTenantError](t, systemReachError(ctx, "op", FirstOwnerInvite, SystemTenantID, "acme", nil))
	requireForbidden[*CrossTenantError](t, systemReachError(ctx, "op", Other, SystemTenantID, "acme", noOwner))
}
