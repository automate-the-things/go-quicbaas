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
	"slices"
	"strconv"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	qbErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/shards"
)

const (
	// exportOp names the export in its errors.
	exportOp = "vector.Export"
	// exportMetric is the operation label of the export's metrics.
	exportMetric = "export"
)

// ExportShardMismatchError reports an export of a shard other than the one
// the vector service reads.
type ExportShardMismatchError struct {
	Requested uint64
	Served    uint64
}

// Error implements error.
func (e *ExportShardMismatchError) Error() string {
	return "vector export of shard " + strconv.FormatUint(e.Requested, 10) +
		" refused: the vector service reads shard " + strconv.FormatUint(e.Served, 10)
}

// ExportVectorReadError reports the vector an export could not read.
type ExportVectorReadError struct {
	ID    uint64
	Cause error
}

// Error implements error.
func (e *ExportVectorReadError) Error() string {
	return "read vector " + strconv.FormatUint(e.ID, 10) + ": " + e.Cause.Error()
}

// Unwrap returns the cause.
func (e *ExportVectorReadError) Unwrap() error { return e.Cause }

// errExportVectorAnswer reports a point read that answered without the vector
// it was asked for.
var errExportVectorAnswer = errors.New("storage answered with no vector or another one")

// exportBatchReader returns the next batch of an export and whether it is the
// last one. An empty batch means that nothing is left.
type exportBatchReader func() (batch []*VectorData, isFinal bool, err error)

// vectorExportReader is implemented by a VectorService that may be able to
// list a whole namespace for an export.
type vectorExportReader interface {
	// readForExport returns the reader of the export's batches, which hold
	// each vector once, ordered by ID. The reader is nil when the storage
	// cannot list a whole namespace; the caller then pages through
	// SearchByMetadata.
	readForExport(ctx context.Context, req *ExportVectorsRequest, batchSize int) (exportBatchReader, error)
}

// readForExport implements vectorExportReader. It reads the IDs of the
// namespace first and the vectors one batch at a time, so an export holds the
// IDs and one batch. The listing does not hold writes: under constant writes
// it may fail, and the export fails with it. A vector is exported as it is
// when its batch is read; one deleted before then is left out, and one written
// after the listing is not exported. A missing namespace has no vectors.
func (v *vectorService) readForExport(ctx context.Context, req *ExportVectorsRequest, batchSize int) (exportBatchReader, error) {
	scopedNamespace, err := v.scopeMetadataRead(ctx, exportMetric, exportSearchRequest(req, batchSize, 0))
	if err != nil {
		return nil, err
	}
	if err := v.checkExportShard(req.ShardID); err != nil {
		return nil, err
	}
	if err := v.checkExportOpen(); err != nil {
		return nil, err
	}
	full, ok := v.storage.(vectorFullScanner)
	if !ok {
		return nil, nil
	}

	ids, err := v.listExportIDs(ctx, full, scopedNamespace)
	if err != nil {
		return nil, err
	}
	return func() ([]*VectorData, bool, error) {
		batch, read, err := v.readExportBatch(ctx, scopedNamespace, ids, batchSize)
		if err != nil {
			return nil, false, err
		}
		ids = ids[read:]
		return batch, len(ids) == 0, nil
	}, nil
}

// checkExportShard refuses an export of a shard the service does not read.
// Zero selects the service's shard.
func (v *vectorService) checkExportShard(requested uint64) error {
	served := v.shardID
	if served == 0 {
		served = shards.PlatformShardID
	}
	if requested == 0 || requested == served {
		return nil
	}
	v.countExportError("invalid_input")
	return invalidExportInput(exportOp, &ExportShardMismatchError{Requested: requested, Served: served})
}

// checkExportOpen fails when the service is closed. The export holds the
// service's lock for this check only, never during a storage call.
func (v *vectorService) checkExportOpen() error {
	v.mu.RLock()
	closed := v.closed
	v.mu.RUnlock()
	if !closed {
		return nil
	}
	return &qbErrors.QBError{
		Code: qbErrors.ErrInternal,
		Op:   exportOp,
		Err:  &api.ServiceUnavailableError{Service: "vector"},
	}
}

// listExportIDs returns the IDs of the namespace's vectors, each once and in
// rising order.
func (v *vectorService) listExportIDs(ctx context.Context, full vectorFullScanner, scopedNamespace string) ([]uint64, error) {
	defer v.observeExport(time.Now())
	vecs, err := full.ScanAllVectors(ctx, scopedNamespace, &interfaces.VectorScanOptions{})
	if err != nil {
		var nsErr *qrdbtransport.NamespaceNotFoundError
		if qbErrors.IsNotFound(err) || errors.As(err, &nsErr) {
			return nil, nil
		}
		v.countExportError("scan_failed")
		return nil, &qbErrors.QBError{
			Code: qbErrors.ErrInternal,
			Op:   exportOp,
			Err:  &api.OperationFailedError{Operation: "vector export scan", Cause: err},
		}
	}
	ids := make([]uint64, len(vecs))
	for i, vec := range vecs {
		ids[i] = vec.ID
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

// readExportBatch reads up to batchSize vectors in the order of ids and
// returns them with the number of IDs it went through. It leaves out a vector
// deleted since the listing, and fails on every other error.
func (v *vectorService) readExportBatch(ctx context.Context, scopedNamespace string, ids []uint64, batchSize int) ([]*VectorData, int, error) {
	if err := v.checkExportOpen(); err != nil {
		return nil, 0, err
	}
	defer v.observeExport(time.Now())
	batch := make([]*VectorData, 0, min(batchSize, len(ids)))
	read := 0
	for _, id := range ids {
		if len(batch) == batchSize {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, 0, WrapError(err, qbErrors.ErrInternal, exportOp, "read export batch")
		}
		vec, err := v.storage.GetVector(ctx, scopedNamespace, id)
		if err == nil && (vec == nil || vec.ID != id) {
			err = errExportVectorAnswer
		}
		read++
		if isExportVectorGone(err) {
			continue
		}
		if err != nil {
			v.countExportError("read_failed")
			return nil, 0, &qbErrors.QBError{
				Code: qbErrors.ErrInternal,
				Op:   exportOp,
				Err:  &ExportVectorReadError{ID: id, Cause: err},
			}
		}
		batch = append(batch, &VectorData{
			ID:        vec.ID,
			Version:   vec.Version,
			CreatedAt: vec.CreatedAt,
			UpdatedAt: vec.UpdatedAt,
			Vector:    vec.Embedding,
			Metadata:  convertFromStringMap(vec.Metadata),
		})
	}
	return batch, read, nil
}

// isExportVectorGone reports whether a point read failed because the vector,
// or its namespace, no longer exists.
func isExportVectorGone(err error) bool {
	if err == nil {
		return false
	}
	var vecErr *qrdbtransport.VectorNotFoundError
	var nsErr *qrdbtransport.NamespaceNotFoundError
	return errors.As(err, &vecErr) || errors.As(err, &nsErr) ||
		qbErrors.IsNotFound(err) || status.Code(err) == codes.NotFound
}

func (v *vectorService) observeExport(start time.Time) {
	if v.metrics != nil {
		v.metrics.operationDuration.With(exportMetric).Observe(time.Since(start).Seconds())
	}
}

func (v *vectorService) countExportError(kind string) {
	if v.metrics != nil {
		v.metrics.operationErrors.With(exportMetric, kind).Inc()
	}
}

// exportSearchRequest is the metadata search that reads one page of an export.
func exportSearchRequest(req *ExportVectorsRequest, limit, offset int) *SearchByMetadataRequest {
	return &SearchByMetadataRequest{
		Namespace:       req.Namespace,
		Filters:         make(map[string]interface{}),
		FilterOperator:  "AND",
		Limit:           limit,
		Offset:          offset,
		IncludeVectors:  true,
		IncludeMetadata: true,
		ShardID:         req.ShardID,
		Consistency:     ConsistencyLevelLinearizable,
	}
}

// newExportBatchReader returns the reader of the export's batches: the
// service's own when it can list the namespace, else pages of
// SearchByMetadata.
func newExportBatchReader(ctx context.Context, vs VectorService, req *ExportVectorsRequest, batchSize int) (exportBatchReader, error) {
	if reader, ok := vs.(vectorExportReader); ok {
		next, err := reader.readForExport(ctx, req, batchSize)
		if err != nil || next != nil {
			return next, err
		}
	}
	return pageExportBatches(ctx, vs, req, batchSize), nil
}

// pageExportBatches reads the export by offset pages of SearchByMetadata. A
// vector that a later page repeats is exported once, and a page with no new
// vector ends the export, since a storage may ignore an offset past its end.
// Pages of a storage that keeps no order between calls can still miss
// vectors.
func pageExportBatches(ctx context.Context, vs VectorService, req *ExportVectorsRequest, batchSize int) exportBatchReader {
	offset := 0
	seen := make(map[uint64]struct{})
	return func() ([]*VectorData, bool, error) {
		resp, err := vs.SearchByMetadata(ctx, exportSearchRequest(req, batchSize, offset))
		if err != nil {
			return nil, false, err
		}
		offset += len(resp.Results)
		fresh := make([]*VectorData, 0, len(resp.Results))
		for _, vec := range resp.Results {
			if _, ok := seen[vec.ID]; ok {
				continue
			}
			seen[vec.ID] = struct{}{}
			fresh = append(fresh, vec)
		}
		return fresh, len(resp.Results) < batchSize, nil
	}
}
