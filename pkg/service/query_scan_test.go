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
	stderrors "errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/qrdbnode"
)

// scanOnce runs svc.ScanIndex and returns its single response (nil when it
// sent none) and its error.
func scanOnce(ctx context.Context, svc QuicBaaS, req *ScanRequest) (*ScanResponse, error) {
	stream := make(chan *ScanResponse, 1)
	err := svc.ScanIndex(ctx, req, stream)
	return <-stream, err
}

func scanIDs(resp *ScanResponse) []uint64 {
	ids := []uint64{}
	for _, e := range resp.Entities {
		ids = append(ids, e.ID)
	}
	return ids
}

func TestQueryService_ScanIndex_Range(t *testing.T) {
	svc, _ := newQueryTenantService(t, map[string][]byte{
		"__t:tenant-a:users:1": []byte(`{"age":100,"name":"carol"}`),
		"__t:tenant-a:users:2": []byte(`{"age":9,"name":"alice"}`),
		"__t:tenant-a:users:3": []byte(`{"age":20,"name":"bob"}`),
		"__t:tenant-a:users:4": []byte(`{"age":20,"name":"dave"}`),
		"__t:tenant-a:users:5": []byte(`{"age":true}`),
		"__t:tenant-a:users:6": []byte(`{"age":"30"}`),
		"__t:tenant-a:users:7": []byte(`{"other":1}`),
		"__t:tenant-a:users:8": []byte(`not json`),
		"__t:tenant-b:users:9": []byte(`{"age":20,"name":"bob"}`),
		"users:10":             []byte(`{"age":20,"name":"bob"}`),
	})
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	tests := map[string]struct {
		req   ScanRequest
		want  []uint64
		total uint64
	}{
		"numbers compare as numbers, end excluded": {ScanRequest{IndexName: "age", StartKey: []byte("9"), EndKey: []byte("100")}, []uint64{2, 3, 4}, 3},
		"start only":                  {ScanRequest{IndexName: "age", StartKey: []byte("20")}, []uint64{3, 4, 1, 6}, 4},
		"end only":                    {ScanRequest{IndexName: "age", EndKey: []byte("20")}, []uint64{2}, 1},
		"text":                        {ScanRequest{IndexName: "name", StartKey: []byte("alice"), EndKey: []byte("carol")}, []uint64{2, 3}, 2},
		"text bound admits no number": {ScanRequest{IndexName: "age", StartKey: []byte("a")}, []uint64{}, 0},
		"no bounds is a full scan":    {ScanRequest{IndexName: "age"}, []uint64{2, 3, 4, 1, 6, 5}, 6},
		"limit keeps the total":       {ScanRequest{IndexName: "age", Limit: 2}, []uint64{2, 3}, 6},
		"unknown field":               {ScanRequest{IndexName: "none"}, []uint64{}, 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tt.req.EntityType = "users"
			resp, err := scanOnce(ctx, svc, &tt.req)
			require.NoError(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, tt.want, scanIDs(resp))
			assert.Equal(t, tt.total, resp.TotalCount)
		})
	}
}

func TestQueryService_ScanIndex_DefaultLimit(t *testing.T) {
	data := map[string][]byte{}
	for i := 1; i <= DefaultScanLimit+5; i++ {
		data[fmt.Sprintf("__t:tenant-a:users:%d", i)] = []byte(fmt.Sprintf(`{"age":%d}`, i))
	}
	svc, _ := newQueryTenantService(t, data)

	resp, err := scanOnce(tenantctx.WithTenant(context.Background(), "tenant-a"), svc,
		&ScanRequest{EntityType: "users", IndexName: "age"})
	require.NoError(t, err)
	assert.Len(t, resp.Entities, DefaultScanLimit)
	assert.Equal(t, uint64(DefaultScanLimit+5), resp.TotalCount)
}

func TestQueryService_ScanIndex_Refused(t *testing.T) {
	tenant := tenantctx.WithTenant(context.Background(), "tenant-a")
	tests := map[string]struct {
		ctx  context.Context
		req  *ScanRequest
		code errors.ErrorCode
	}{
		"no request":     {tenant, nil, errors.ErrInvalidInput},
		"no entity type": {tenant, &ScanRequest{IndexName: "owner"}, errors.ErrInvalidInput},
		"no index":       {tenant, &ScanRequest{EntityType: "users"}, errors.ErrInvalidInput},
		"limit too high": {tenant, &ScanRequest{EntityType: "users", IndexName: "owner", Limit: MaxScanLimit + 1}, errors.ErrInvalidInput},
		"no tenant":      {context.Background(), &ScanRequest{EntityType: "users", IndexName: "owner"}, errors.ErrForbidden},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			svc, provider := newQueryTenantService(t, queryTenantScanData())
			resp, err := scanOnce(tt.ctx, svc, tt.req)
			assert.Nil(t, resp)
			var qbErr *errors.QBError
			require.True(t, stderrors.As(err, &qbErr), "want *errors.QBError, got %T", err)
			assert.Equal(t, tt.code, qbErr.Code)
			assert.Empty(t, provider.capturedScanKey(), "a refused scan reads nothing")
		})
	}
}

// A scan whose reader is gone ends with the context's error.
func TestQueryService_ScanIndex_ReaderGone(t *testing.T) {
	svc, _ := newQueryTenantService(t, queryTenantScanData())
	ctx, cancel := context.WithCancel(tenantctx.WithTenant(context.Background(), "tenant-a"))
	cancel()
	err := svc.ScanIndex(ctx, &ScanRequest{EntityType: "users", IndexName: "owner"}, make(chan *ScanResponse))
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

// A scan whose store read fails answers the cause and sends no response: an
// unreadable store is not an empty range.
func TestQueryService_ScanIndex_StoreReadFails(t *testing.T) {
	cause := stderrors.New("raft read failed")
	svc := createTestService(t, withQRDBClientProvider(newSvcBoostMockQRDBProvider(nil, cause)))
	t.Cleanup(func() { _ = svc.Close() })

	resp, err := scanOnce(tenantctx.WithTenant(context.Background(), "tenant-a"), svc,
		&ScanRequest{EntityType: "users", IndexName: "age"})
	assert.Nil(t, resp)
	require.ErrorIs(t, err, cause)
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr), "want *errors.QBError, got %T", err)
	assert.Equal(t, errors.ErrRaft, qbErr.Code)
	assert.Equal(t, "service.ScanIndex", qbErr.Op)
}

// TestQueryService_ScanIndex_RealNode reads back, by range, entities written
// through the service to the embedded go-qrdb node, and only the caller's.
func TestQueryService_ScanIndex_RealNode(t *testing.T) {
	n := qrdbnode.Shared(t)
	svc := createTestService(t, withQRDBClientProvider(&realNodeProvider{client: n.Node.Client()}))
	t.Cleanup(func() { _ = svc.Close() })

	base, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	suffix := time.Now().UnixNano()
	mine := tenantctx.WithTenant(base, fmt.Sprintf("scan-a-%d", suffix))
	other := tenantctx.WithTenant(base, fmt.Sprintf("scan-b-%d", suffix))

	for id, age := range map[uint64]int{1: 40, 2: 18, 3: 65} {
		_, err := svc.Put(mine, &PutRequest{EntityType: "user", ID: id, Data: []byte(fmt.Sprintf(`{"age":%d}`, age))})
		require.NoError(t, err)
	}
	_, err := svc.Put(other, &PutRequest{EntityType: "user", ID: 4, Data: []byte(`{"age":30}`)})
	require.NoError(t, err)

	resp, err := scanOnce(mine, svc, &ScanRequest{EntityType: "user", IndexName: "age", StartKey: []byte("18"), EndKey: []byte("65")})
	require.NoError(t, err)
	assert.Equal(t, []uint64{2, 1}, scanIDs(resp))
}
