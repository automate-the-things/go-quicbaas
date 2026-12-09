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

package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/qrdbnode"
)

// TestBatchService_BatchGet_RealNode reads present and absent keys through
// BatchGet on a real embedded go-qrdb node.
func TestBatchService_BatchGet_RealNode(t *testing.T) {
	n := qrdbnode.Shared(t)
	svc := createTestService(t, withQRDBClientProvider(&realNodeProvider{client: n.Node.Client()}))
	t.Cleanup(func() { svc.Close() })

	ctx, cancel := context.WithTimeout(
		tenantctx.WithTenant(context.Background(), fmt.Sprintf("bg1887-%d", time.Now().UnixNano())),
		30*time.Second)
	defer cancel()

	_, err := svc.BatchPut(ctx, &BatchPutRequest{Requests: []*PutRequest{
		{EntityType: "user", ID: 1, Data: []byte(`{"n":1}`)},
		{EntityType: "user", ID: 3, Data: []byte(`{"n":3}`)},
	}})
	require.NoError(t, err)

	resp, err := svc.BatchGet(ctx, &BatchGetRequest{Requests: []*GetRequest{
		{EntityType: "user", ID: 1},
		{EntityType: "user", ID: 2},
		{EntityType: "user", ID: 3},
	}})
	require.NoError(t, err)
	require.Len(t, resp.Responses, 3)
	assert.True(t, resp.Responses[0].Found)
	assert.Equal(t, `{"n":1}`, string(resp.Responses[0].Data))
	assert.False(t, resp.Responses[1].Found)
	assert.True(t, resp.Responses[2].Found)
	assert.Equal(t, `{"n":3}`, string(resp.Responses[2].Data))
}
