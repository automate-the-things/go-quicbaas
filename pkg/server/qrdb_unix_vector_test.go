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

//go:build !integration && qrdb_vector

package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// createUnixVectorNamespace creates an HNSW namespace of dimension 3.
func createUnixVectorNamespace(ctx context.Context, t *testing.T, vc qrdbtransport.VectorClient, name string) {
	t.Helper()
	_, err := vc.CreateNamespace(ctx, &qrdbtransport.CreateNamespaceRequest{
		Namespace:      name,
		Dimension:      3,
		DistanceMetric: string(qrdbtransport.DistanceCosine),
		IndexType:      string(qrdbtransport.IndexHNSW),
	})
	require.NoError(t, err, "create vector namespace %s", name)
}

// TestServer_QRDBServiceOnUnixSocket_ServesVectors proves the socket of a node
// without network serving answers go-qrdb's vector client from the embedded
// node: a namespace is created, vectors are stored, searched, read back and
// deleted.
func TestServer_QRDBServiceOnUnixSocket_ServesVectors(t *testing.T) {
	ctx, cl := qrdbUnixDataClient(t, true)
	vc := cl.Vector()
	const ns = "row1670-docs"
	createUnixVectorNamespace(ctx, t, vc, ns)

	for id, vec := range map[uint64][]float32{7: {1, 0, 0}, 8: {0, 1, 0}} {
		_, err := vc.UpsertVector(ctx, &qrdbtransport.UpsertVectorRequest{Namespace: ns, ID: id, Vector: vec})
		require.NoError(t, err, "upsert vector %d", id)
	}

	found, err := vc.SearchSimilar(ctx, &qrdbtransport.SearchSimilarRequest{Namespace: ns, QueryVector: []float32{0, 1, 0}, K: 1})
	require.NoError(t, err)
	require.Len(t, found.Results, 1)
	require.Equal(t, uint64(8), found.Results[0].ID, "the nearest vector is the one equal to the query")

	_, err = vc.DeleteVector(ctx, &qrdbtransport.DeleteVectorRequest{Namespace: ns, ID: 8})
	require.NoError(t, err)
	_, err = vc.GetVector(ctx, &qrdbtransport.GetVectorRequest{Namespace: ns, ID: 8})
	require.Error(t, err, "a deleted vector is not found")
	got, err := vc.GetVector(ctx, &qrdbtransport.GetVectorRequest{Namespace: ns, ID: 7, IncludeVector: true})
	require.NoError(t, err)
	require.Equal(t, []float32{1, 0, 0}, got.Vector)
}

// TestServer_QRDBServiceOnUnixSocket_UnboundVectorRefused proves a socket call
// with no tenant bound (a certless local caller with authorization off) never
// reaches the vector service: go-qrdb would read the absent binding as the
// system tenant. Reads, writes and deletes are refused with
// PermissionDenied before dispatch; an explicit system binding on the same
// surface is served (the positive control).
func TestServer_QRDBServiceOnUnixSocket_UnboundVectorRefused(t *testing.T) {
	const ns = "row1670-unbound"
	sysCtx, sys := qrdbUnixDataClient(t, true)
	createUnixVectorNamespace(sysCtx, t, sys.Vector(), ns)
	listed, err := sys.Vector().ListNamespaces(sysCtx, &qrdbtransport.ListNamespacesRequest{})
	require.NoError(t, err, "an explicit system binding is served")
	require.NotEmpty(t, listed.Namespaces)

	ctx, cl := qrdbUnixDataClient(t, false)
	vc := cl.Vector()
	calls := map[string]func() error{
		"create": func() error {
			_, err := vc.CreateNamespace(ctx, &qrdbtransport.CreateNamespaceRequest{Namespace: ns, Dimension: 3,
				DistanceMetric: string(qrdbtransport.DistanceCosine), IndexType: string(qrdbtransport.IndexHNSW)})
			return err
		},
		"list": func() error {
			_, err := vc.ListNamespaces(ctx, &qrdbtransport.ListNamespacesRequest{})
			return err
		},
		"upsert": func() error {
			_, err := vc.UpsertVector(ctx, &qrdbtransport.UpsertVectorRequest{Namespace: ns, ID: 1, Vector: []float32{1, 0, 0}})
			return err
		},
		"get": func() error {
			_, err := vc.GetVector(ctx, &qrdbtransport.GetVectorRequest{Namespace: ns, ID: 1})
			return err
		},
		"search": func() error {
			_, err := vc.SearchSimilar(ctx, &qrdbtransport.SearchSimilarRequest{Namespace: ns, QueryVector: []float32{1, 0, 0}, K: 1})
			return err
		},
		"delete namespace": func() error {
			_, err := vc.DeleteNamespace(ctx, &qrdbtransport.DeleteNamespaceRequest{Namespace: ns})
			return err
		},
	}
	for name, call := range calls {
		err := call()
		require.Error(t, err, "%s without a bound tenant", name)
		require.Equal(t, codes.PermissionDenied, status.Code(err), "%s: %v", name, err)
	}
}

// TestServer_QRDBServiceOnUnixSocket_VectorTenantIsolation proves two
// authenticated tenants of one socket never see or change each other's
// vectors, under the same namespace name and vector ID.
func TestServer_QRDBServiceOnUnixSocket_VectorTenantIsolation(t *testing.T) {
	tokens := qrdbTenantTokenAuthorizer{"tok-acme": "acme", "tok-globex": "globex"}
	ctx, cl := qrdbUnixAuthedDataServer(t, tokens, "acme", "globex")
	as := func(tok string) context.Context {
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tok)
	}
	acme, globex := as("tok-acme"), as("tok-globex")
	vc := cl.Vector()
	const ns = "row1670-iso"
	get := &qrdbtransport.GetVectorRequest{Namespace: ns, ID: 1, IncludeVector: true}
	search := &qrdbtransport.SearchSimilarRequest{Namespace: ns, QueryVector: []float32{1, 0, 0}, K: 5}

	createUnixVectorNamespace(acme, t, vc, ns)
	_, err := vc.UpsertVector(acme, &qrdbtransport.UpsertVectorRequest{Namespace: ns, ID: 1, Vector: []float32{1, 0, 0}})
	require.NoError(t, err)

	// Before globex has a namespace of that name, acme's does not exist for it.
	_, err = vc.GetNamespaceInfo(globex, &qrdbtransport.GetNamespaceInfoRequest{Namespace: ns})
	require.Error(t, err, "globex sees acme's namespace")
	_, err = vc.GetVector(globex, get)
	require.Error(t, err, "globex reads acme's vector")
	list, err := vc.ListNamespaces(globex, &qrdbtransport.ListNamespacesRequest{})
	require.NoError(t, err)
	require.Empty(t, list.Namespaces, "globex lists acme's namespace")
	_, err = vc.DeleteNamespace(globex, &qrdbtransport.DeleteNamespaceRequest{Namespace: ns})
	require.Error(t, err, "globex deletes acme's namespace")

	// With the same name of its own, globex starts empty, and its write and
	// delete leave acme's vector as it was.
	createUnixVectorNamespace(globex, t, vc, ns)
	found, err := vc.SearchSimilar(globex, search)
	require.NoError(t, err)
	require.Empty(t, found.Results, "globex finds acme's vector")
	_, err = vc.UpsertVector(globex, &qrdbtransport.UpsertVectorRequest{Namespace: ns, ID: 1, Vector: []float32{0, 0, 1}})
	require.NoError(t, err)
	got, err := vc.GetVector(acme, get)
	require.NoError(t, err)
	require.Equal(t, []float32{1, 0, 0}, got.Vector, "globex overwrote acme's vector")
	_, err = vc.DeleteNamespace(globex, &qrdbtransport.DeleteNamespaceRequest{Namespace: ns})
	require.NoError(t, err)
	found, err = vc.SearchSimilar(acme, search)
	require.NoError(t, err)
	require.Len(t, found.Results, 1, "globex's delete removed acme's vector")
}
