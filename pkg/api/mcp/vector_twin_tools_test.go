//go:build mcp

// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package mcp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestModuleTools_VectorTwinsServedOnComposedSurface proves the composed
// server serves every quicbaas_vector_<verb> twin the SDK's MCP transport
// calls, with its qrdb_vector_<verb> permission, while qrdb_vector_<verb>
// stays go-qrdb's.
func TestModuleTools_VectorTwinsServedOnComposedSurface(t *testing.T) {
	specs := make(map[string]ToolSpec)
	for _, spec := range ModuleTools() {
		specs[spec.Name] = spec
	}
	for verb := range quicbaasVectorTwinVerbs {
		qrdbName := qrdbVectorToolPrefix + verb
		twin := quicbaasVectorToolPrefix + verb

		_, native := qrdbNativeDuplicateTools[qrdbName]
		assert.True(t, native, "%s should stay go-qrdb's on the composed server", qrdbName)
		_, served := specs[qrdbName]
		assert.False(t, served, "%s must not be on the composed surface", qrdbName)

		spec, ok := specs[twin]
		if !assert.True(t, ok, "%s missing from the composed surface", twin) {
			continue
		}
		wantRes, wantAct, mapped := getToolQRDBPermission(qrdbName)
		require.True(t, mapped, qrdbName)
		assert.Equal(t, wantRes, spec.Resource, twin)
		assert.Equal(t, wantAct, spec.Action, twin)
	}
}

// TestVectorTwin_UpsertAcceptsStringID drives the composed server's
// upsert tool with a string vector id, as the SDK and CLI send it.
func TestVectorTwin_UpsertAcceptsStringID(t *testing.T) {
	var got *service.UpsertVectorRequest
	registry := newVectorRegistryWithMock(t, &mockVectorService{
		upsertVectorFunc: func(_ context.Context, req *service.UpsertVectorRequest) (*service.UpsertVectorResponse, error) {
			got = req
			return &service.UpsertVectorResponse{Success: true}, nil
		},
	})

	result, err := registry.ExecuteTool(context.Background(), "quicbaas_vector_upsert", map[string]interface{}{
		"namespace": "crud_ns",
		"id":        "vec-001",
		"vector":    []interface{}{0.1, 0.2, 0.3, 0.4},
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, hashStringToID("vec-001"), got.ID)
	assert.Equal(t, "vec-001", got.Metadata["_original_id"])
	assert.Equal(t, "vec-001", result.(map[string]interface{})["id"])
}

// TestVectorTwin_CreateNamespaceResultDecodes sends namespace create as the
// SDK's MCP transport does ("dimension") and checks the result carries what
// the SDK decodes: the namespace name and an RFC 3339 creation time.
func TestVectorTwin_CreateNamespaceResultDecodes(t *testing.T) {
	created := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	var got *service.CreateNamespaceRequest
	registry := newVectorRegistryWithMock(t, &mockVectorService{
		createNamespaceFunc: func(_ context.Context, req *service.CreateNamespaceRequest) (*service.CreateNamespaceResponse, error) {
			got = req
			return &service.CreateNamespaceResponse{
				Namespace: req.Namespace,
				Dimension: req.Dimension,
				Timestamp: created.UnixNano(),
				Success:   true,
			}, nil
		},
	})

	result, err := registry.ExecuteTool(context.Background(), "quicbaas_vector_create_namespace", map[string]interface{}{
		"namespace":       "crud_ns",
		"dimension":       float64(4),
		"distance_metric": "cosine",
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, uint32(4), got.Dimension)

	raw, err := json.Marshal(result)
	require.NoError(t, err)
	var decoded struct {
		Namespace string    `json:"namespace"`
		Timestamp time.Time `json:"timestamp"`
	}
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, "crud_ns", decoded.Namespace)
	assert.True(t, created.Equal(decoded.Timestamp), "timestamp %v", decoded.Timestamp)
}

// TestVectorTwin_BatchUpsertAcceptsSDKShape sends batch upsert as the SDK's
// MCP transport does: vectors as an array, namespace on each vector.
func TestVectorTwin_BatchUpsertAcceptsSDKShape(t *testing.T) {
	var got *service.BatchUpsertRequest
	registry := newVectorRegistryWithMock(t, &mockVectorService{
		batchUpsertFunc: func(_ context.Context, req *service.BatchUpsertRequest) (*service.BatchUpsertResponse, error) {
			got = req
			return &service.BatchUpsertResponse{Success: true, InsertedCount: len(req.Vectors)}, nil
		},
	})

	_, err := registry.ExecuteTool(context.Background(), "quicbaas_vector_batch_upsert", map[string]interface{}{
		"vectors": []interface{}{
			map[string]interface{}{"namespace": "crud_ns", "id": "vec-001", "vector": []interface{}{0.1, 0.2}},
			map[string]interface{}{"namespace": "crud_ns", "id": "vec-002", "vector": []interface{}{0.3, 0.4}},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "crud_ns", got.Namespace)
	require.Len(t, got.Vectors, 2)
	assert.Equal(t, hashStringToID("vec-002"), got.Vectors[1].ID)
}
