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

package embedded

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	sdktenantctx "github.com/jeremyhahn/go-quicbaas/sdk/go/tenantctx"
)

// Issue #2987: a host that binds the tenant with sdk/go/tenantctx.WithTenant
// alone scopes the PEP check to that tenant: its own tenant is decided, and a
// check naming another tenant is refused.
func TestEmbeddedPEPCheck_SDKTenantctxBinding(t *testing.T) {
	client := iamsdk.NewPEPClient(newIAMVerbsTransport(t, newPolicyVerbsService(t)))
	ctx := sdktenantctx.WithTenant(context.Background(), policyConditionsTenant)

	resp, err := client.Check(ctx, &iamsdk.CheckRequest{
		Subject: iamsdk.CheckSubject{ID: "u1"}, Action: "read", Resource: "doc/1",
	})
	require.NoError(t, err)
	assert.True(t, resp.Allowed)

	_, err = client.Check(ctx, &iamsdk.CheckRequest{
		Subject: iamsdk.CheckSubject{ID: "u1"}, Action: "read", Resource: "doc/1", TenantID: "other",
	})
	require.Error(t, err)
	assert.ErrorContains(t, err, "other")
}
