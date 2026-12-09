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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Permission names a delegated caller needs for each qrdb verb, as go-qrdb's
// embedded transport declares them (sdk/go/transport/embedded/
// transport_authz_registry.go: Get -> kv:get, ExecuteBatch -> batch:execute).
const (
	permKVGet        = "kv:get"
	permBatchExecute = "batch:execute"
)

// authorizingTransport is a qrdb transport that, like go-qrdb's embedded
// transport on the delegated path, authorizes each verb against the caller's
// grants and refuses with qrdbsdk.PermissionDeniedError. It keeps its data in
// memory; a batch Get of an absent key returns no key-value pair, as qrdb does.
type authorizingTransport struct {
	*svcBoostMockTransport
	granted map[string]bool
	data    map[string][]byte
}

func newAuthorizingTransport(granted ...string) *authorizingTransport {
	t := &authorizingTransport{
		svcBoostMockTransport: &svcBoostMockTransport{},
		granted:               make(map[string]bool, len(granted)),
		data:                  make(map[string][]byte),
	}
	for _, perm := range granted {
		t.granted[perm] = true
	}
	return t
}

func (t *authorizingTransport) authorize(perm string) error {
	if t.granted[perm] {
		return nil
	}
	return &qrdbsdk.PermissionDeniedError{Resource: perm, Action: "execute", Subject: "caller"}
}

func (t *authorizingTransport) Get(_ context.Context, key string, _ ...transport.ReadOption) ([]byte, error) {
	if err := t.authorize(permKVGet); err != nil {
		return nil, err
	}
	value, ok := t.data[key]
	if !ok {
		return nil, &transport.KeyNotFoundError{Key: key}
	}
	return value, nil
}

func (t *authorizingTransport) ExecuteBatch(_ context.Context, ops []transport.Op, _ ...transport.WriteOption) (*transport.BatchResponse, error) {
	if err := t.authorize(permBatchExecute); err != nil {
		return nil, err
	}
	return &transport.BatchResponse{Responses: t.apply(ops)}, nil
}

func (t *authorizingTransport) apply(ops []transport.Op) []transport.OpResponse {
	responses := make([]transport.OpResponse, len(ops))
	for i, op := range ops {
		key := string(op.Key)
		switch op.Type {
		case transport.OpGet:
			if value, ok := t.data[key]; ok {
				responses[i].Kvs = []*transport.MVCCKeyValue{{Key: op.Key, Value: value, Version: 1}}
				responses[i].Count = 1
			}
		case transport.OpPut:
			t.data[key] = op.Value
		case transport.OpDelete:
			delete(t.data, key)
		}
		responses[i].Succeeded = true
	}
	return responses
}

func newAuthorizingService(t *testing.T, tr *authorizingTransport) QuicBaaS {
	t.Helper()
	client, err := qrdbsdk.NewClient(tr)
	require.NoError(t, err)
	svc := createTestService(t, withQRDBClientProvider(&svcBoostMockQRDBProvider{
		client:    client,
		transport: tr.svcBoostMockTransport,
	}))
	t.Cleanup(func() { require.NoError(t, svc.Close()) })
	return svc
}

func requirePermissionRefusal(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var denied *qrdbsdk.PermissionDeniedError
	require.True(t, stderrors.As(err, &denied), "refusal must propagate as qrdb's PermissionDeniedError: %v", err)
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr))
	assert.Equal(t, errors.ErrForbidden, qbErr.Code)
}

func TestBatchGet_DeclaredGrantAloneReads(t *testing.T) {
	tr := newAuthorizingTransport(permBatchExecute)
	tr.data["user:1"] = []byte("one")
	svc := newAuthorizingService(t, tr)

	resp, err := svc.BatchGet(tenantctx.WithSystem(context.Background()), &BatchGetRequest{
		Requests: []*GetRequest{{EntityType: "user", ID: 1}, {EntityType: "user", ID: 2}},
	})
	require.NoError(t, err)
	require.Len(t, resp.Responses, 2)
	assert.True(t, resp.Responses[0].Found)
	assert.Equal(t, []byte("one"), resp.Responses[0].Data)
	assert.Equal(t, uint64(2), resp.Responses[1].ID)
	assert.False(t, resp.Responses[1].Found, "an absent key is the one case reported as not found")
}

func TestBatchGet_ReadsTenantKeysPerShardInRequestOrder(t *testing.T) {
	tr := newAuthorizingTransport(permBatchExecute)
	tr.data["__t:tenant-a:user:1"] = []byte("a1")
	tr.data["__t:tenant-a:user:3"] = []byte("a3")
	tr.data["user:2"] = []byte("system")
	svc := newAuthorizingService(t, tr)

	resp, err := svc.BatchGet(tenantctx.WithTenant(context.Background(), "tenant-a"), &BatchGetRequest{
		Requests: []*GetRequest{
			{EntityType: "user", ID: 1},
			{EntityType: "user", ID: 2, ShardID: 2},
			{EntityType: "user", ID: 3},
		},
	})
	require.NoError(t, err)
	require.Len(t, resp.Responses, 3)
	assert.Equal(t, []byte("a1"), resp.Responses[0].Data)
	assert.False(t, resp.Responses[1].Found, "tenant A must not read the system tenant's key")
	assert.Equal(t, []byte("a3"), resp.Responses[2].Data)
}

func TestBatchGet_NilRequestEntryIsInvalidInput(t *testing.T) {
	tr := newAuthorizingTransport(permBatchExecute)
	svc := newAuthorizingService(t, tr)

	_, err := svc.BatchGet(tenantctx.WithSystem(context.Background()), &BatchGetRequest{Requests: []*GetRequest{nil}})
	require.Error(t, err)
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr))
	assert.Equal(t, errors.ErrInvalidInput, qbErr.Code)
}

func TestBatchGet_WithoutDeclaredGrantIsRefusedNotNotFound(t *testing.T) {
	// The caller holds kv:get but not the entry point's batch:execute.
	tr := newAuthorizingTransport(permKVGet)
	tr.data["user:1"] = []byte("one")
	svc := newAuthorizingService(t, tr)

	resp, err := svc.BatchGet(tenantctx.WithSystem(context.Background()), &BatchGetRequest{
		Requests: []*GetRequest{{EntityType: "user", ID: 1}},
	})
	requirePermissionRefusal(t, err)
	assert.Nil(t, resp, "a refusal must never be reported as Found:false")
}
