//go:build !integration && qrdb_ts && qrdb_vector

// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

// Package server_test drives the SDK's embedded Search().QRDBVector() against
// a real node. It is external because the SDK imports pkg/server.
package server_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	quicbaassdk "github.com/jeremyhahn/go-quicbaas/sdk/go"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestEmbeddedSDKVector_TenantIsolation pins that a tenant named with
// transport.ContextWithTenant scopes the embedded vector verbs down to the
// node: globex and the system scope neither see, find nor delete acme's
// vectors under the same namespace name and vector ID.
func TestEmbeddedSDKVector_TenantIsolation(t *testing.T) {
	srv := server.NewScopedTimeSeriesTestServer(t)
	c, err := quicbaassdk.NewClient("embedded",
		quicbaassdk.WithEmbedded(&testutil.MockQuicBaaS{}),
		quicbaassdk.WithEmbeddedQRDB(quicbaassdk.QRDBEmbeddedServicers{
			KV:     srv.GetQRDBKVServicer(),
			Admin:  srv.GetQRDBAdminServicer(),
			Vector: srv.QRDBVectorServicer(),
		}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	vc, err := c.Search().QRDBVector()
	require.NoError(t, err)

	const ns = "docs"
	create := func(ctx context.Context) {
		t.Helper()
		_, err := vc.CreateNamespace(ctx, &qrdbtransport.CreateNamespaceRequest{
			Namespace: ns, Dimension: 3,
			DistanceMetric: string(qrdbtransport.DistanceCosine), IndexType: string(qrdbtransport.IndexHNSW),
		})
		require.NoError(t, err)
	}
	get := &qrdbtransport.GetVectorRequest{Namespace: ns, ID: 1, IncludeVector: true}
	search := &qrdbtransport.SearchSimilarRequest{Namespace: ns, QueryVector: []float32{1, 0, 0}, K: 5}

	// A call with no tenant is refused, never served as the system scope.
	_, err = vc.ListNamespaces(context.Background(), &qrdbtransport.ListNamespacesRequest{})
	require.Error(t, err, "a call with no tenant reaches the system scope")

	acme := sdktransport.ContextWithTenant(context.Background(), "acme")
	create(acme)
	_, err = vc.UpsertVector(acme, &qrdbtransport.UpsertVectorRequest{Namespace: ns, ID: 1, Vector: []float32{1, 0, 0}})
	require.NoError(t, err)

	for name, ctx := range map[string]context.Context{
		"globex": sdktransport.ContextWithTenant(context.Background(), "globex"),
		"system": tenantctx.WithSystem(context.Background()),
	} {
		// Without a namespace of that name, acme's does not exist here.
		_, err := vc.GetVector(ctx, get)
		require.Error(t, err, "%s reads acme's vector", name)
		list, err := vc.ListNamespaces(ctx, &qrdbtransport.ListNamespacesRequest{})
		require.NoError(t, err, name)
		require.Empty(t, list.Namespaces, "%s lists acme's namespace", name)

		// With one of its own, it is empty, and deleting it leaves acme's.
		create(ctx)
		found, err := vc.SearchSimilar(ctx, search)
		require.NoError(t, err, name)
		require.Empty(t, found.Results, "%s finds acme's vector", name)
		_, err = vc.DeleteNamespace(ctx, &qrdbtransport.DeleteNamespaceRequest{Namespace: ns})
		require.NoError(t, err, name)

		got, err := vc.GetVector(acme, get)
		require.NoError(t, err, "acme's vector after %s deleted its own namespace", name)
		require.Equal(t, []float32{1, 0, 0}, got.Vector)
		found, err = vc.SearchSimilar(acme, search)
		require.NoError(t, err)
		require.Len(t, found.Results, 1, "acme's index after %s deleted its own namespace", name)
	}
}

// TestEmbeddedSDKVector_SealedRefusesHeldHandle pins that a vector handle
// that works while the server is unsealed is refused on every verb once the
// server is sealed, and works again, on its stored data, after unseal.
func TestEmbeddedSDKVector_SealedRefusesHeldHandle(t *testing.T) {
	srv := server.NewScopedTimeSeriesTestServer(t)
	c, err := quicbaassdk.NewClient("embedded",
		quicbaassdk.WithEmbedded(&testutil.MockQuicBaaS{}),
		quicbaassdk.WithEmbeddedQRDB(quicbaassdk.QRDBEmbeddedServicers{
			KV:     srv.GetQRDBKVServicer(),
			Admin:  srv.GetQRDBAdminServicer(),
			Vector: srv.QRDBVectorServicer(),
		}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	vc, err := c.Search().QRDBVector()
	require.NoError(t, err)

	acme := sdktransport.ContextWithTenant(context.Background(), "acme")
	const ns = "docs"
	_, err = vc.CreateNamespace(acme, &qrdbtransport.CreateNamespaceRequest{
		Namespace: ns, Dimension: 3,
		DistanceMetric: string(qrdbtransport.DistanceCosine), IndexType: string(qrdbtransport.IndexHNSW),
	})
	require.NoError(t, err)
	_, err = vc.UpsertVector(acme, &qrdbtransport.UpsertVectorRequest{Namespace: ns, ID: 1, Vector: []float32{1, 0, 0}})
	require.NoError(t, err)
	get := &qrdbtransport.GetVectorRequest{Namespace: ns, ID: 1, IncludeVector: true}
	got, err := vc.GetVector(acme, get)
	require.NoError(t, err, "GetVector before seal")
	require.Equal(t, []float32{1, 0, 0}, got.Vector)

	server.SetSealedForTest(srv, true)
	for name, call := range map[string]func() error{
		"GetVector": func() error { _, err := vc.GetVector(acme, get); return err },
		"ListNamespaces": func() error {
			_, err := vc.ListNamespaces(acme, &qrdbtransport.ListNamespacesRequest{})
			return err
		},
		"UpsertVector": func() error {
			_, err := vc.UpsertVector(acme, &qrdbtransport.UpsertVectorRequest{Namespace: ns, ID: 2, Vector: []float32{0, 1, 0}})
			return err
		},
		"SearchSimilar": func() error {
			_, err := vc.SearchSimilar(acme, &qrdbtransport.SearchSimilarRequest{Namespace: ns, QueryVector: []float32{1, 0, 0}, K: 5})
			return err
		},
		"DeleteVector": func() error {
			_, err := vc.DeleteVector(acme, &qrdbtransport.DeleteVectorRequest{Namespace: ns, ID: 1})
			return err
		},
		"DeleteNamespace": func() error {
			_, err := vc.DeleteNamespace(acme, &qrdbtransport.DeleteNamespaceRequest{Namespace: ns})
			return err
		},
	} {
		err := call()
		require.Error(t, err, "%s while sealed", name)
		require.Contains(t, err.Error(), "vector", "%s while sealed: %v", name, err)
	}

	server.SetSealedForTest(srv, false)
	got, err = vc.GetVector(acme, get)
	require.NoError(t, err, "GetVector after unseal")
	require.Equal(t, []float32{1, 0, 0}, got.Vector, "the vector stored before seal")
	_, err = vc.GetVector(acme, &qrdbtransport.GetVectorRequest{Namespace: ns, ID: 2})
	require.Error(t, err, "an upsert refused while sealed was stored")
}
