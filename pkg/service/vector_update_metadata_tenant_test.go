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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	qbErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestUpdateMetadata_TenantNamespaceScopedOnce proves a non-system tenant's
// metadata update reads and rewrites the vector in its own scoped namespace,
// scoped once; scoping it twice made the update fail for every tenant.
func TestUpdateMetadata_TenantNamespaceScopedOnce(t *testing.T) {
	const tenantID = "tenant-a"
	scoped := "tenant/" + tenantID + "/test-ns"

	svc, storage, vt, _ := newVecSvcWithSDK(t, scoped, 3)

	var getNamespace string
	storage.getVectorFn = func(_ context.Context, namespace string, _ uint64) (*interfaces.VectorValue, error) {
		getNamespace = namespace
		return &interfaces.VectorValue{
			ID:        1,
			Embedding: []float32{1, 2, 3},
			Metadata:  map[string]string{"old": "val"},
		}, nil
	}

	var update *qrdbtransport.UpdateVectorMetadataRequest
	vt.updateMetadataFn = func(req *qrdbtransport.UpdateVectorMetadataRequest) (*qrdbtransport.UpdateVectorMetadataResponse, error) {
		update = req
		return &qrdbtransport.UpdateVectorMetadataResponse{ID: req.ID, Version: 2, Success: true}, nil
	}

	resp, err := svc.UpdateMetadata(tenantctx.WithTenant(context.Background(), tenantID), &UpdateVectorMetadataRequest{
		Namespace:     "test-ns",
		ID:            1,
		Metadata:      map[string]interface{}{"new": "val"},
		MergeMetadata: true,
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.Success)

	assert.Equal(t, scoped, getNamespace)
	require.NotNil(t, update, "qrdb's metadata update was not called")
	assert.Equal(t, scoped, update.Namespace)
	assert.True(t, update.MergeMetadata)
	assert.Equal(t, "val", update.Metadata["new"])
	assert.Equal(t, uint64(2), resp.Version)
}

// TestUpdateMetadata_NoUpsertAndNoEmbedding: a metadata update goes through
// qrdb's atomic op with the keys to delete, never rewrites the vector, and
// leaves the index alone.
func TestUpdateMetadata_NoUpsertAndNoEmbedding(t *testing.T) {
	svc, storage, vt, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.getVectorFn = func(_ context.Context, _ string, id uint64) (*interfaces.VectorValue, error) {
		return &interfaces.VectorValue{ID: id, Embedding: []float32{1, 2, 3}}, nil
	}
	vt.upsertVectorFn = func(_ context.Context, _ *qrdbtransport.UpsertVectorRequest) (*qrdbtransport.UpsertVectorResponse, error) {
		t.Error("a metadata update rewrote the vector")
		return nil, errors.New("unexpected upsert")
	}
	var update *qrdbtransport.UpdateVectorMetadataRequest
	vt.updateMetadataFn = func(req *qrdbtransport.UpdateVectorMetadataRequest) (*qrdbtransport.UpdateVectorMetadataResponse, error) {
		update = req
		return &qrdbtransport.UpdateVectorMetadataResponse{ID: req.ID, Version: 3, Timestamp: 42, Success: true}, nil
	}

	resp, err := svc.UpdateMetadata(tenantctx.WithSystem(context.Background()), &UpdateVectorMetadataRequest{
		Namespace:     "test-ns",
		ID:            4,
		Metadata:      map[string]interface{}{"k": "v"},
		MergeMetadata: true,
		DeleteKeys:    []string{"gone"},
	})
	require.NoError(t, err)
	require.NotNil(t, update)
	assert.Equal(t, []string{"gone"}, update.DeleteKeys)
	assert.Equal(t, uint64(4), update.ID)
	assert.Equal(t, uint64(3), resp.Version)
	assert.Equal(t, int64(42), resp.Timestamp)
}

// TestUpdateMetadata_UpdateErrorIsInternal: a failed qrdb update is an
// internal error.
func TestUpdateMetadata_UpdateErrorIsInternal(t *testing.T) {
	svc, storage, vt, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.getVectorFn = func(_ context.Context, _ string, id uint64) (*interfaces.VectorValue, error) {
		return &interfaces.VectorValue{ID: id, Embedding: []float32{1, 2, 3}}, nil
	}
	vt.updateMetadataFn = func(*qrdbtransport.UpdateVectorMetadataRequest) (*qrdbtransport.UpdateVectorMetadataResponse, error) {
		return nil, errors.New("raft unavailable")
	}

	_, err := svc.UpdateMetadata(tenantctx.WithSystem(context.Background()), &UpdateVectorMetadataRequest{
		Namespace: "test-ns",
		ID:        4,
		Metadata:  map[string]interface{}{"k": "v"},
	})
	require.Error(t, err)
	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrInternal, qbErr.Code)
}
