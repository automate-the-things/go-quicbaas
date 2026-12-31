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

package tenantbarrier

import (
	"encoding/json"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTenantBarrierInitReq_DecodesAsTheNodesBody needs no node: the body the
// harness sends to POST .../barrier/init decodes into the node's request type,
// and the passphrase arrives as the same bytes the harness later unseals with.
func TestTenantBarrierInitReq_DecodesAsTheNodesBody(t *testing.T) {
	const passphrase = "integration-test-passphrase-2026"
	raw, err := json.Marshal(tenantBarrierInitReq{Strategy: "passphrase", Passphrase: []byte(passphrase)})
	require.NoError(t, err)

	var got qrdbtransport.TenantBarrierInitRequest
	require.NoError(t, json.Unmarshal(raw, &got), "the node refuses the harness's init body: %s", raw)
	assert.Equal(t, "passphrase", got.Strategy)
	assert.Equal(t, []byte(passphrase), got.Passphrase)

	unseal, err := json.Marshal(tenantBarrierUnsealReq{Key: []byte(passphrase)})
	require.NoError(t, err)
	var gotUnseal qrdbtransport.TenantBarrierUnsealRequest
	require.NoError(t, json.Unmarshal(unseal, &gotUnseal))
	assert.Equal(t, got.Passphrase, gotUnseal.Key, "init and unseal carry the same credential bytes")
}
