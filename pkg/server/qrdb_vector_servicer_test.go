//go:build !integration

// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"context"
	"testing"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/stretchr/testify/require"
)

// TestQRDBVectorServicer_NoNodeUnavailable pins that the embedded vector
// servicer refuses every verb with the typed unavailable error while the node
// is absent, instead of panicking or answering empty.
func TestQRDBVectorServicer_NoNodeUnavailable(t *testing.T) {
	svc := (&Server{}).QRDBVectorServicer()
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"CreateNamespace": func() error {
			_, err := svc.CreateNamespace(ctx, &qrdbservice.CreateNamespaceRequest{})
			return err
		},
		"DeleteNamespace": func() error {
			_, err := svc.DeleteNamespace(ctx, &qrdbservice.DeleteNamespaceRequest{})
			return err
		},
		"ListNamespaces": func() error {
			_, err := svc.ListNamespaces(ctx, &qrdbservice.ListNamespacesRequest{})
			return err
		},
		"GetNamespaceInfo": func() error {
			_, err := svc.GetNamespaceInfo(ctx, &qrdbservice.GetNamespaceInfoRequest{})
			return err
		},
		"UpsertVector": func() error {
			_, err := svc.UpsertVector(ctx, &qrdbservice.UpsertVectorRequest{})
			return err
		},
		"GetVector": func() error {
			_, err := svc.GetVector(ctx, &qrdbservice.GetVectorRequest{})
			return err
		},
		"DeleteVector": func() error {
			_, err := svc.DeleteVector(ctx, &qrdbservice.DeleteVectorRequest{})
			return err
		},
		"BatchUpsert": func() error {
			_, err := svc.BatchUpsert(ctx, &qrdbservice.BatchUpsertRequest{})
			return err
		},
		"BatchDeleteVectors": func() error {
			_, err := svc.BatchDeleteVectors(ctx, &qrdbservice.BatchDeleteVectorsRequest{})
			return err
		},
		"ListVectors": func() error {
			_, err := svc.ListVectors(ctx, &qrdbservice.ListVectorsRequest{})
			return err
		},
		"UpdateMetadata": func() error {
			_, err := svc.UpdateMetadata(ctx, &qrdbservice.UpdateVectorMetadataRequest{})
			return err
		},
		"SearchSimilar": func() error {
			_, err := svc.SearchSimilar(ctx, &qrdbservice.SearchSimilarRequest{})
			return err
		},
		"SearchByMetadata": func() error {
			_, err := svc.SearchByMetadata(ctx, &qrdbservice.SearchByMetadataRequest{})
			return err
		},
		"HybridSearch": func() error {
			_, err := svc.HybridSearch(ctx, &qrdbservice.HybridSearchRequest{})
			return err
		},
		"SearchByID": func() error {
			_, err := svc.SearchByID(ctx, &qrdbservice.SearchByIDRequest{})
			return err
		},
		"RebuildIndex": func() error {
			_, err := svc.RebuildIndex(ctx, &qrdbservice.RebuildIndexRequest{})
			return err
		},
		"GetRebuildProgress": func() error {
			_, err := svc.GetRebuildProgress(ctx, &qrdbservice.GetRebuildProgressRequest{})
			return err
		},
		"GetIndexStats": func() error {
			_, err := svc.GetIndexStats(ctx, &qrdbservice.GetIndexStatsRequest{})
			return err
		},
		"CompactNamespace": func() error {
			_, err := svc.CompactNamespace(ctx, &qrdbservice.CompactNamespaceRequest{})
			return err
		},
		"GetCompactionProgress": func() error {
			_, err := svc.GetCompactionProgress(ctx, &qrdbservice.GetCompactionProgressRequest{})
			return err
		},
	} {
		var unavailable *QRDBUserServiceUnavailableError
		require.ErrorAs(t, call(), &unavailable, name)
		require.Equal(t, "vector", unavailable.Surface, name)
	}
}
