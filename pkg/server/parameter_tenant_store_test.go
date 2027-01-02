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

//go:build !integration && raft && local && timeseries

package server

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// parameterServiceOver builds the service as the daemon does, with its
// parameters kept in store.
func parameterServiceOver(t *testing.T, srv *Server, store service.ParameterKVStore) service.QuicBaaS {
	t.Helper()
	svc, err := service.NewServiceBuilder().
		WithLogger(logger.NewAdapter(srv.logger)).
		WithConfig(&service.ServiceConfig{NodeID: 1, Version: "test", Shards: []uint64{qbshards.PlatformShardID}}).
		WithQRDBClient(srv.qrdbClient).
		WithParameterStore(store).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, svc.Close()) })
	require.NotNil(t, svc.ParameterStoreService())
	return svc
}

// setParameter stores value at path as ctx's caller.
func setParameter(ctx context.Context, params interfaces.ParameterStoreService, path, value string, overwrite bool) error {
	_, err := params.SetParameter(ctx, &interfaces.SetParameterRequest{
		Path: path, Value: []byte(value), Type: "string", Overwrite: overwrite,
		Tags: map[string]string{"env": "prod"},
	})
	return err
}

// parameterValue reads the parameter at path as ctx's caller.
func parameterValue(ctx context.Context, params interfaces.ParameterStoreService, path string) (string, error) {
	resp, err := params.GetParameter(ctx, &interfaces.GetParameterRequest{Path: path, WithDecryption: true})
	if err != nil {
		return "", err
	}
	return string(resp.Parameter.Value), nil
}

// ownStoreKeys returns every key under prefix in the stores of the test's
// tenants and of the system tenant.
func ownStoreKeys(t *testing.T, srv *Server, prefix string) []string {
	t.Helper()
	var keys []string
	for _, tenantID := range []string{tenantctx.SystemTenantID, aliceTenant, "acme", "acme-2", "acme2"} {
		found, err := srv.ownTenantStore().List(tenantctx.WithTenant(context.Background(), tenantID), prefix)
		require.NoError(t, err)
		keys = append(keys, found...)
	}
	return keys
}

// nodeParameterKeys returns every parameter key in those stores.
func nodeParameterKeys(t *testing.T, srv *Server) []string {
	t.Helper()
	return ownStoreKeys(t, srv, "service_parameter/")
}

// TestParameterStore_CallerWithoutKVPermission proves a user who holds no
// kv:* permission uses every parameter verb on a node that decides every call:
// the records are the tenant's own, reached through its store.
func TestParameterStore_CallerWithoutKVPermission(t *testing.T) {
	srv := newEnforcingNode(t)
	params := parameterServiceOver(t, srv, srv.ownTenantStore()).ParameterStoreService()
	ctx := callerIn(aliceTenant)

	_, err := srv.qrdbClient.ForShard(qbshards.PlatformShardID)
	require.NoError(t, err)
	require.NoError(t, setParameter(ctx, params, "/app/one", "v1", false))
	require.NoError(t, setParameter(ctx, params, "/app/one", "v2", true))
	require.NoError(t, setParameter(ctx, params, "/app/two", "v3", false))

	got, err := params.GetParameter(ctx, &interfaces.GetParameterRequest{Path: "/app/one", WithDecryption: true})
	require.NoError(t, err)
	assert.Equal(t, "v2", string(got.Parameter.Value))
	listed, err := params.ListParameters(ctx, &interfaces.ListParametersRequest{Prefix: "/app/", Recursive: true, Limit: 10})
	require.NoError(t, err)
	assert.Len(t, listed.Parameters, 2)
	found, err := params.SearchByTags(ctx, &interfaces.SearchByTagsRequest{Tags: map[string]string{"env": "prod"}, Limit: 10})
	require.NoError(t, err)
	assert.Len(t, found.Parameters, 2)

	_, err = params.DeleteParameter(ctx, &interfaces.DeleteParameterRequest{Path: "/app/one"})
	require.NoError(t, err)
	_, err = params.GetParameter(ctx, &interfaces.GetParameterRequest{Path: "/app/one"})
	require.Error(t, err)
	assert.True(t, dberrors.IsNotFound(err), "got %v", err)
}

// TestParameterStore_TenantsShareNoPath proves two tenants that share one
// store each see their own value at one path, and that a listing never
// returns another tenant's path, a tenant whose ID extends the caller's
// included.
func TestParameterStore_TenantsShareNoPath(t *testing.T) {
	srv := newEnforcingNode(t)
	params := parameterServiceOver(t, srv, srv.ownTenantStore()).ParameterStoreService()
	tenants := []string{"acme", "acme-2", "acme2"}
	for _, tenantID := range tenants {
		ctx := callerIn(tenantID)
		require.NoError(t, setParameter(ctx, params, "/app/shared", "of "+tenantID, false))
		require.NoError(t, setParameter(ctx, params, "/only/"+tenantID, "x", false))
	}
	for _, tenantID := range tenants {
		ctx := callerIn(tenantID)
		got, err := params.GetParameter(ctx, &interfaces.GetParameterRequest{Path: "/app/shared", WithDecryption: true})
		require.NoError(t, err)
		assert.Equal(t, "of "+tenantID, string(got.Parameter.Value))
		for _, prefix := range []string{"", "/"} {
			listed, err := params.ListParameters(ctx, &interfaces.ListParametersRequest{Prefix: prefix, Recursive: true, Limit: 50})
			require.NoError(t, err)
			var paths []string
			for _, p := range listed.Parameters {
				paths = append(paths, p.Path)
			}
			assert.ElementsMatch(t, []string{"/app/shared", "/only/" + tenantID}, paths, "prefix %q", prefix)
		}
	}
	_, err := params.DeleteParameter(callerIn("acme"), &interfaces.DeleteParameterRequest{Path: "/app/shared"})
	require.NoError(t, err)
	_, err = params.GetParameter(callerIn("acme-2"), &interfaces.GetParameterRequest{Path: "/app/shared"})
	require.NoError(t, err, "a delete reaches the caller's own record only")
}

// TestParameterStore_CallWithoutCallerOrTenantIsRefused proves such a call is
// refused before a store is opened and leaves no record.
func TestParameterStore_CallWithoutCallerOrTenantIsRefused(t *testing.T) {
	srv := newEnforcingNode(t)
	resolver := &countingResolver{inner: &resolverAdapter{inner: srv.liveTenantStoreResolver()}}
	params := parameterServiceOver(t, srv, newTenantRoutingKVStore(resolver)).ParameterStoreService()

	for _, tc := range []struct {
		name string
		ctx  context.Context
		code dberrors.ErrorCode
	}{
		{"no caller", tenantctx.WithTenant(context.Background(), aliceTenant), dberrors.ErrUnauthorized},
		{"no tenant", qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "alice"}), dberrors.ErrForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, getErr := params.GetParameter(tc.ctx, &interfaces.GetParameterRequest{Path: "/app/one"})
			_, listErr := params.ListParameters(tc.ctx, &interfaces.ListParametersRequest{Prefix: "/", Limit: 10})
			_, deleteErr := params.DeleteParameter(tc.ctx, &interfaces.DeleteParameterRequest{Path: "/app/one"})
			for verb, err := range map[string]error{
				"set": setParameter(tc.ctx, params, "/app/one", "v", true), "get": getErr, "list": listErr, "delete": deleteErr,
			} {
				require.Error(t, err, verb)
				assert.True(t, dberrors.Is(err, tc.code), "%s: %v", verb, err)
			}
		})
	}
	assert.Zero(t, resolver.calls, "no store is opened")
	assert.Empty(t, nodeParameterKeys(t, srv))
}

// countingResolver counts how often a store is opened.
type countingResolver struct {
	inner storeResolver
	calls int
}

func (r *countingResolver) Resolve(ctx context.Context, tenantID string) (interfaces.KVStore, error) {
	r.calls++
	return r.inner.Resolve(ctx, tenantID)
}

// failingReadStore answers every Get with err.
type failingReadStore struct {
	service.ParameterKVStore
	err error
}

func (s failingReadStore) Get(context.Context, string) ([]byte, error) { return nil, s.err }

// TestParameterStore_ReadErrorIsNotFreePath proves a write that may not
// overwrite returns a failed read and writes nothing, and that a path in use
// is refused.
func TestParameterStore_ReadErrorIsNotFreePath(t *testing.T) {
	srv := newEnforcingNode(t)
	unreadable := errors.New("store unreadable")
	params := parameterServiceOver(t, srv, failingReadStore{srv.ownTenantStore(), unreadable}).ParameterStoreService()
	require.ErrorIs(t, setParameter(callerIn(aliceTenant), params, "/app/one", "v", false), unreadable)
	assert.Empty(t, nodeParameterKeys(t, srv), "nothing is written")

	params = parameterServiceOver(t, srv, srv.ownTenantStore()).ParameterStoreService()
	require.NoError(t, setParameter(callerIn(aliceTenant), params, "/app/one", "v", false))
	err := setParameter(callerIn(aliceTenant), params, "/app/one", "w", false)
	require.Error(t, err)
	assert.True(t, dberrors.Is(err, dberrors.ErrAlreadyExists), "got %v", err)
}

// TestParameterStore_SealedTenantIsRefused proves a sealed tenant's parameters
// are unavailable and never reach the shared store.
func TestParameterStore_SealedTenantIsRefused(t *testing.T) {
	srv := newEnforcingNode(t)
	shared := srv.ownTenantStore()
	resolver := newFakeStoreResolver(shared)
	resolver.sealTenant(aliceTenant)
	params := parameterServiceOver(t, srv, newTenantRoutingKVStore(resolver)).ParameterStoreService()

	_, getErr := params.GetParameter(callerIn(aliceTenant), &interfaces.GetParameterRequest{Path: "/app/one"})
	for verb, err := range map[string]error{
		"set": setParameter(callerIn(aliceTenant), params, "/app/one", "v", false), "get": getErr,
	} {
		require.ErrorIs(t, err, qrdbsdk.ErrTenantStoreSealed, verb)
		assert.True(t, dberrors.Is(err, dberrors.ErrUnavailable), "%s: %v", verb, err)
	}
	assert.Empty(t, nodeParameterKeys(t, srv))
}
