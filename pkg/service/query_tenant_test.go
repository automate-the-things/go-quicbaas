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
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// queryTenantScanData holds keys of the system tenant, tenant-a and
// tenant-b, so a prefix-honouring scan shows which keyspace a Query read.
func queryTenantScanData() map[string][]byte {
	return map[string][]byte{
		"users:1":               []byte(`{"owner":"system"}`),
		"__t:tenant-a:users:2":  []byte(`{"owner":"a"}`),
		"__t:tenant-b:users:3":  []byte(`{"owner":"b"}`),
		"__t:tenant-a:orders:4": []byte(`{"owner":"a-order"}`),
	}
}

// newQueryTenantService builds a service whose mock store scans by prefix.
func newQueryTenantService(t *testing.T, data map[string][]byte) (QuicBaaS, *svcBoostMockQRDBProvider) {
	t.Helper()
	provider := newSvcBoostMockQRDBProviderFull(&svcBoostMockTransport{scanResult: data, scanByPrefix: true})
	svc := createTestService(t, withQRDBClientProvider(provider))
	t.Cleanup(func() { _ = svc.Close() })
	return svc, provider
}

// queryOnce runs svc.Query and returns its single response (nil when Query
// returned an error without sending one) and its error.
func queryOnce(t *testing.T, svc QuicBaaS, ctx context.Context, req *QueryRequest) (*QueryResponse, error) {
	t.Helper()
	stream := make(chan *QueryResponse, 10)
	errCh := make(chan error, 1)
	go func() { errCh <- svc.Query(ctx, req, stream) }()

	var err error
	select {
	case err = <-errCh:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for Query to return")
	}
	// Query closes the stream on return, so this read never blocks.
	resp := <-stream
	return resp, err
}

func TestQueryService_Query_NonSystemTenantSeesOnlyItsOwnKeys(t *testing.T) {
	svc, provider := newQueryTenantService(t, queryTenantScanData())

	tenantA := tenantctx.WithTenant(context.Background(), "tenant-a")
	resp, err := queryOnce(t, svc, tenantA, &QueryRequest{EntityType: "users", ShardID: 1})
	require.NoError(t, err)
	require.NotNil(t, resp)

	wantPrefix, err := svc.(*quicBaaS).keyspaceResolver.BuildPrefix(tenantA, "users")
	require.NoError(t, err)
	assert.Equal(t, "__t:tenant-a:users:", provider.capturedScanKey())
	assert.Equal(t, string(wantPrefix), provider.capturedScanKey())

	require.Len(t, resp.Entities, 1)
	assert.Equal(t, uint64(1), resp.TotalCount)
	assert.Equal(t, "users", resp.Entities[0].EntityType)
	assert.Equal(t, uint64(2), resp.Entities[0].ID)
	assert.JSONEq(t, `{"owner":"a"}`, string(resp.Entities[0].Data))
	for _, e := range resp.Entities {
		for _, foreign := range []string{`{"owner":"b"}`, `{"owner":"system"}`, `{"owner":"a-order"}`} {
			assert.NotEqual(t, foreign, string(e.Data), "tenant-a query returned a key outside its users keyspace")
		}
	}
}

func TestQueryService_Query_NonSystemTenantCannotReadAnotherTenant(t *testing.T) {
	data := queryTenantScanData()
	otherOnly := map[string][]byte{
		"users:1":              data["users:1"],
		"__t:tenant-b:users:3": data["__t:tenant-b:users:3"],
	}
	svc, provider := newQueryTenantService(t, otherOnly)

	tenantA := tenantctx.WithTenant(context.Background(), "tenant-a")
	resp, err := queryOnce(t, svc, tenantA, &QueryRequest{EntityType: "users", ShardID: 1})
	require.NoError(t, err, "reading an empty keyspace is not an error")
	require.NotNil(t, resp)
	assert.Equal(t, "__t:tenant-a:users:", provider.capturedScanKey())
	assert.Empty(t, resp.Entities, "tenant-a must not see tenant-b or system keys")
	assert.Equal(t, uint64(0), resp.TotalCount)

	svcB, providerB := newQueryTenantService(t, data)
	tenantB := tenantctx.WithTenant(context.Background(), "tenant-b")
	respB, err := queryOnce(t, svcB, tenantB, &QueryRequest{EntityType: "users", ShardID: 1})
	require.NoError(t, err)
	require.NotNil(t, respB)
	assert.Equal(t, "__t:tenant-b:users:", providerB.capturedScanKey())
	require.Len(t, respB.Entities, 1)
	assert.Equal(t, uint64(1), respB.TotalCount)
	assert.Equal(t, uint64(3), respB.Entities[0].ID)
	assert.JSONEq(t, `{"owner":"b"}`, string(respB.Entities[0].Data))
}

func TestQueryService_Query_NoTenantIsRefused(t *testing.T) {
	svc, provider := newQueryTenantService(t, queryTenantScanData())

	resp, err := queryOnce(t, svc, context.Background(), &QueryRequest{EntityType: "users", ShardID: 1})
	require.Error(t, err)
	assert.Nil(t, resp, "a refused Query must send no response")

	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr), "want *errors.QBError, got %T", err)
	assert.Equal(t, errors.ErrForbidden, qbErr.Code)

	var missing *tenantctx.MissingTenantError
	assert.True(t, stderrors.As(err, &missing), "want a wrapped *tenantctx.MissingTenantError, got %v", err)

	assert.Equal(t, "", provider.capturedScanKey(), "no scan may run without a tenant")
}
