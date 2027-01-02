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

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantRecordingKVClient records the tenant each call's context carries.
type tenantRecordingKVClient struct {
	t       *testing.T
	tenants map[string]string
}

func (r *tenantRecordingKVClient) record(ctx context.Context, verb string) {
	tenant, err := tenantctx.FromContext(ctx, verb)
	require.NoError(r.t, err, verb)
	r.tenants[verb] = tenant
}

func (r *tenantRecordingKVClient) Put(ctx context.Context, _ string, _ []byte, _ ...transport.WriteOption) error {
	r.record(ctx, "Put")
	return nil
}

func (r *tenantRecordingKVClient) Get(ctx context.Context, _ string, _ ...transport.ReadOption) ([]byte, error) {
	r.record(ctx, "Get")
	return nil, nil
}

func (r *tenantRecordingKVClient) Delete(ctx context.Context, _ string, _ ...transport.WriteOption) error {
	r.record(ctx, "Delete")
	return nil
}

func (r *tenantRecordingKVClient) List(ctx context.Context, _ string, _ ...transport.ReadOption) ([]string, error) {
	r.record(ctx, "List")
	return nil, nil
}

func (r *tenantRecordingKVClient) Scan(ctx context.Context, _ string, _ ...transport.ReadOption) (map[string][]byte, error) {
	r.record(ctx, "Scan")
	return nil, nil
}

func (r *tenantRecordingKVClient) Exists(ctx context.Context, _ string, _ ...transport.ReadOption) (bool, error) {
	r.record(ctx, "Exists")
	return false, nil
}

// tenantRecordingGuardedKVClient adds the guarded verbs.
type tenantRecordingGuardedKVClient struct {
	tenantRecordingKVClient
}

func (r *tenantRecordingGuardedKVClient) PutIfAbsent(ctx context.Context, _ string, _ []byte) (bool, error) {
	r.record(ctx, "PutIfAbsent")
	return true, nil
}

func (r *tenantRecordingGuardedKVClient) CompareAndDelete(ctx context.Context, _ string, _ []byte) (bool, error) {
	r.record(ctx, "CompareAndDelete")
	return true, nil
}

func (r *tenantRecordingGuardedKVClient) CompareAndSwap(ctx context.Context, _ string, _, _ []byte) (bool, error) {
	r.record(ctx, "CompareAndSwap")
	return true, nil
}

// TestSystemKVClient_EveryVerbRunsAsTheSystemTenant drives every verb with a
// caller-tenant context and asserts the inner client saw the system tenant.
func TestSystemKVClient_EveryVerbRunsAsTheSystemTenant(t *testing.T) {
	inner := &tenantRecordingGuardedKVClient{tenantRecordingKVClient{t: t, tenants: map[string]string{}}}
	client := newSystemKVClient(inner)
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	require.NoError(t, client.Put(ctx, "k", []byte("v")))
	_, err := client.Get(ctx, "k")
	require.NoError(t, err)
	require.NoError(t, client.Delete(ctx, "k"))
	_, err = client.List(ctx, "p")
	require.NoError(t, err)
	_, err = client.Scan(ctx, "p")
	require.NoError(t, err)
	_, err = client.Exists(ctx, "k")
	require.NoError(t, err)

	guarded, ok := client.(transport.GuardedKVClient)
	require.True(t, ok, "a guarded inner client must keep its guarded verbs through the wrapper")
	_, err = guarded.PutIfAbsent(ctx, "k", []byte("v"))
	require.NoError(t, err)
	_, err = guarded.CompareAndDelete(ctx, "k", []byte("v"))
	require.NoError(t, err)
	_, err = guarded.CompareAndSwap(ctx, "k", []byte("v"), []byte("w"))
	require.NoError(t, err)

	for _, verb := range []string{"Put", "Get", "Delete", "List", "Scan", "Exists", "PutIfAbsent", "CompareAndDelete", "CompareAndSwap"} {
		assert.Equal(t, tenantctx.SystemTenantID, inner.tenants[verb], verb)
	}
}

// TestSystemKVClient_PlainClientGainsNoGuardedVerbs asserts the wrapper does
// not claim guarded writes its inner client cannot make.
func TestSystemKVClient_PlainClientGainsNoGuardedVerbs(t *testing.T) {
	client := newSystemKVClient(&tenantRecordingKVClient{t: t, tenants: map[string]string{}})
	_, ok := client.(transport.GuardedKVClient)
	assert.False(t, ok)
}

// tenantRecordingTransactionClient records the tenant of each transaction.
type tenantRecordingTransactionClient struct {
	tenant string
	err    error
}

func (r *tenantRecordingTransactionClient) ExecuteTransaction(ctx context.Context, _ *transport.TransactionRequest, _ ...transport.WriteOption) (*transport.TransactionResponse, error) {
	r.tenant, r.err = tenantctx.FromContext(ctx, "ExecuteTransaction")
	return &transport.TransactionResponse{}, nil
}

// TestSystemTransactionClient_RunsAsTheSystemTenant asserts a transaction
// started under a caller's tenant reaches the inner client as the system
// tenant.
func TestSystemTransactionClient_RunsAsTheSystemTenant(t *testing.T) {
	inner := &tenantRecordingTransactionClient{}
	client := newSystemTransactionClient(inner)
	_, err := client.ExecuteTransaction(tenantctx.WithTenant(context.Background(), "tenant-a"), &transport.TransactionRequest{})
	require.NoError(t, err)
	require.NoError(t, inner.err)
	assert.Equal(t, tenantctx.SystemTenantID, inner.tenant)
}
