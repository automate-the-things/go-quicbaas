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

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	qbErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// vectorExportReader is implemented by a VectorService that may be able to
// read a whole namespace at once for an export.
type vectorExportReader interface {
	// readForExport returns every vector of the namespace once, ordered by
	// ID. ok is false when the storage has no full read; the caller then
	// pages through SearchByMetadata.
	readForExport(ctx context.Context, namespace string) (vectors []*VectorData, ok bool, err error)
}

// readForExport implements vectorExportReader. A namespace that does not
// exist has no vectors. The read does not hold writes: under constant writes
// it may fail, and the export fails with it instead of being incomplete.
func (v *vectorService) readForExport(ctx context.Context, namespace string) ([]*VectorData, bool, error) {
	const op = "vector.Export"
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return nil, false, err
	}
	scopedNamespace := vectorTenantScopedNamespace(tenantID, namespace)

	v.mu.RLock()
	defer v.mu.RUnlock()

	if v.closed {
		return nil, false, &qbErrors.QBError{
			Code: qbErrors.ErrInternal,
			Op:   op,
			Err:  &api.ServiceUnavailableError{Service: "vector"},
		}
	}

	full, ok := v.storage.(vectorFullScanner)
	if !ok {
		return nil, false, nil
	}
	vecs, err := full.ScanAllVectors(ctx, scopedNamespace, &interfaces.VectorScanOptions{
		IncludeVectors:  true,
		IncludeMetadata: true,
	})
	if err != nil {
		var nsErr *qrdbtransport.NamespaceNotFoundError
		if qbErrors.IsNotFound(err) || errors.As(err, &nsErr) {
			return nil, true, nil
		}
		return nil, true, &qbErrors.QBError{
			Code: qbErrors.ErrInternal,
			Op:   op,
			Err:  &api.OperationFailedError{Operation: "vector export scan", Cause: err},
		}
	}

	vectors := make([]*VectorData, len(vecs))
	for i, vec := range vecs {
		vectors[i] = &VectorData{
			ID:        vec.ID,
			Version:   vec.Version,
			CreatedAt: vec.CreatedAt,
			UpdatedAt: vec.UpdatedAt,
			Vector:    vec.Embedding,
			Metadata:  convertFromStringMap(vec.Metadata),
		}
	}
	return vectors, true, nil
}

// exportPages returns the function that reads the export's batch at offset
// and reports whether it is the last one.
func exportPages(ctx context.Context, vs VectorService, req *ExportVectorsRequest, batchSize int) (func(offset int) ([]*VectorData, bool, error), error) {
	if reader, ok := vs.(vectorExportReader); ok {
		vectors, ok, err := reader.readForExport(ctx, req.Namespace)
		if err != nil {
			return nil, err
		}
		if ok {
			return func(offset int) ([]*VectorData, bool, error) {
				end := min(offset+batchSize, len(vectors))
				return vectors[offset:end], end == len(vectors), nil
			}, nil
		}
	}

	return func(offset int) ([]*VectorData, bool, error) {
		resp, err := vs.SearchByMetadata(ctx, &SearchByMetadataRequest{
			Namespace:       req.Namespace,
			Filters:         make(map[string]interface{}),
			FilterOperator:  "AND",
			Limit:           batchSize,
			Offset:          offset,
			IncludeVectors:  true,
			IncludeMetadata: true,
			ShardID:         req.ShardID,
			Consistency:     ConsistencyLevelLinearizable,
		})
		if err != nil {
			return nil, false, err
		}
		return resp.Results, len(resp.Results) < batchSize, nil
	}, nil
}
