// Copyright (c) 2026 Jeremy Hahn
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

//go:build vector

package server

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newServicePrincipalVectorStorage builds a real standalone node with the
// service principal configured as production configures it, and returns the
// node and the vector storage over its embedded client.
func newServicePrincipalVectorStorage(t *testing.T) (*qrdbnode.Node, interfaces.VectorStorage) {
	t.Helper()
	cfg := &qrdbsdk.DaemonConfig{}
	cfg.Raft.DataDir = t.TempDir()
	cfg.Databases = []qrdbsdk.DaemonDatabaseConfig{{Name: "default", Backend: "memory"}}
	node, err := qrdbnode.NewStandaloneNode(context.Background(), cfg, nil, qrdbServicePrincipalOption())
	require.NoError(t, err)
	t.Cleanup(func() { _ = node.Close() })
	return node, newNodeVectorStorage(node.Client())
}

// isPermissionRefusal reports whether err is go-qrdb's refusal of an
// authenticated caller that lacks the permission.
func isPermissionRefusal(err error) bool {
	var denied *qrdbsdk.PermissionDeniedError
	return errors.As(err, &denied)
}

// TestServicePrincipal_VectorBootLoadListsNamespaces pins the grant the
// vector service's boot load needs: a namespace list on the node's service
// context, with the system tenant bound as loadNamespaces binds it, is
// served; the same list with no identity is refused as unauthenticated.
func TestServicePrincipal_VectorBootLoadListsNamespaces(t *testing.T) {
	node, vs := newServicePrincipalVectorStorage(t)

	ctx, err := node.ServiceContext(tenantctx.WithSystem(context.Background()))
	require.NoError(t, err)
	_, err = vs.ListNamespaces(ctx)
	require.NoError(t, err, "the service principal must list the namespaces at boot")

	_, err = vs.ListNamespaces(tenantctx.WithSystem(context.Background()))
	require.ErrorIs(t, err, qrdbsdk.ErrUnauthenticated)
}

// TestServicePrincipal_VectorWritesRefused pins that the boot load's grant
// is read-only: a namespace or vector write on the service context is
// refused for lack of permission.
func TestServicePrincipal_VectorWritesRefused(t *testing.T) {
	node, vs := newServicePrincipalVectorStorage(t)

	ctx, err := node.ServiceContext(tenantctx.WithSystem(context.Background()))
	require.NoError(t, err)

	err = vs.CreateNamespace(ctx, &interfaces.VectorNamespaceInfo{
		Name:           "principal-write",
		Dimension:      2,
		DistanceMetric: "cosine",
	})
	require.Error(t, err)
	assert.True(t, isPermissionRefusal(err), "namespace create must be refused for lack of permission, got %v", err)

	err = vs.UpsertVector(ctx, "principal-write", &interfaces.VectorValue{ID: 1, Embedding: []float32{1, 0}})
	require.Error(t, err)
	assert.True(t, isPermissionRefusal(err), "vector upsert must be refused for lack of permission, got %v", err)
}
