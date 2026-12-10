// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// SPDX-License-Identifier: GPL-3.0-only
// See the LICENSE file in the root of this repository.

package service

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qbErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/shards"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func TestVectorService_ValidateCreateNamespaceRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *CreateNamespaceRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &CreateNamespaceRequest{Namespace: "", Dimension: 128},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "zero dimension returns error",
			req:     &CreateNamespaceRequest{Namespace: "test-ns", Dimension: 0},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "dimension must be greater than 0")
			},
		},
		{
			name:    "valid request returns no error",
			req:     &CreateNamespaceRequest{Namespace: "test-ns", Dimension: 128},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateCreateNamespaceRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateDeleteNamespaceRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *DeleteNamespaceRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &DeleteNamespaceRequest{Namespace: ""},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "valid request returns no error",
			req:     &DeleteNamespaceRequest{Namespace: "test-ns"},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateDeleteNamespaceRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateGetNamespaceInfoRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *GetNamespaceInfoRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &GetNamespaceInfoRequest{Namespace: ""},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "valid request returns no error",
			req:     &GetNamespaceInfoRequest{Namespace: "test-ns"},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateGetNamespaceInfoRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateUpsertVectorRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *UpsertVectorRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &UpsertVectorRequest{Namespace: "", ID: 1, Vector: []float32{0.1}},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "zero ID returns error",
			req:     &UpsertVectorRequest{Namespace: "test-ns", ID: 0, Vector: []float32{0.1}},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "ID must be greater than 0")
			},
		},
		{
			name:    "empty vector returns error",
			req:     &UpsertVectorRequest{Namespace: "test-ns", ID: 1, Vector: []float32{}},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "vector is required")
			},
		},
		{
			name:    "nil vector returns error",
			req:     &UpsertVectorRequest{Namespace: "test-ns", ID: 1, Vector: nil},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "vector is required")
			},
		},
		{
			name:    "valid request returns no error",
			req:     &UpsertVectorRequest{Namespace: "test-ns", ID: 1, Vector: []float32{0.1, 0.2, 0.3}},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateUpsertVectorRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateGetVectorRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *GetVectorRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &GetVectorRequest{Namespace: "", ID: 1},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "zero ID returns error",
			req:     &GetVectorRequest{Namespace: "test-ns", ID: 0},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "ID must be greater than 0")
			},
		},
		{
			name:    "valid request returns no error",
			req:     &GetVectorRequest{Namespace: "test-ns", ID: 1},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateGetVectorRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateDeleteVectorRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *DeleteVectorRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &DeleteVectorRequest{Namespace: "", ID: 1},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "zero ID returns error",
			req:     &DeleteVectorRequest{Namespace: "test-ns", ID: 0},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "ID must be greater than 0")
			},
		},
		{
			name:    "valid request returns no error",
			req:     &DeleteVectorRequest{Namespace: "test-ns", ID: 1},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateDeleteVectorRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateBatchUpsertRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *BatchUpsertRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &BatchUpsertRequest{Namespace: "", Vectors: []*VectorData{{ID: 1}}},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "empty vectors returns error",
			req:     &BatchUpsertRequest{Namespace: "test-ns", Vectors: []*VectorData{}},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "vectors is required")
			},
		},
		{
			name:    "nil vectors returns error",
			req:     &BatchUpsertRequest{Namespace: "test-ns", Vectors: nil},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "vectors is required")
			},
		},
		{
			name:    "valid request returns no error",
			req:     &BatchUpsertRequest{Namespace: "test-ns", Vectors: []*VectorData{{ID: 1, Vector: []float32{0.1}}}},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateBatchUpsertRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateSearchSimilarRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *SearchSimilarRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &SearchSimilarRequest{Namespace: "", QueryVector: []float32{0.1}, K: 10},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "empty query vector returns error",
			req:     &SearchSimilarRequest{Namespace: "test-ns", QueryVector: []float32{}, K: 10},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "query vector is required")
			},
		},
		{
			name:    "nil query vector returns error",
			req:     &SearchSimilarRequest{Namespace: "test-ns", QueryVector: nil, K: 10},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "query vector is required")
			},
		},
		{
			name:    "zero K returns error",
			req:     &SearchSimilarRequest{Namespace: "test-ns", QueryVector: []float32{0.1}, K: 0},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "k must be greater than 0")
			},
		},
		{
			name:    "negative K returns error",
			req:     &SearchSimilarRequest{Namespace: "test-ns", QueryVector: []float32{0.1}, K: -5},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "k must be greater than 0")
			},
		},
		{
			name:    "valid request returns no error",
			req:     &SearchSimilarRequest{Namespace: "test-ns", QueryVector: []float32{0.1, 0.2}, K: 10},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateSearchSimilarRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateSearchByMetadataRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *SearchByMetadataRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &SearchByMetadataRequest{Namespace: ""},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "valid request with namespace only returns no error",
			req:     &SearchByMetadataRequest{Namespace: "test-ns"},
			wantErr: false,
		},
		{
			name: "valid request with filters returns no error",
			req: &SearchByMetadataRequest{
				Namespace: "test-ns",
				Filters:   map[string]interface{}{"key": "value"},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateSearchByMetadataRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateRebuildIndexRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *RebuildIndexRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &RebuildIndexRequest{Namespace: ""},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "valid request returns no error",
			req:     &RebuildIndexRequest{Namespace: "test-ns"},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateRebuildIndexRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateGetRebuildProgressRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *GetRebuildProgressRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty job ID and namespace returns error",
			req:     &GetRebuildProgressRequest{JobID: "", Namespace: ""},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "job_id or namespace is required")
			},
		},
		{
			name:    "valid request with job ID returns no error",
			req:     &GetRebuildProgressRequest{JobID: "job-123"},
			wantErr: false,
		},
		{
			name:    "valid request with namespace returns no error",
			req:     &GetRebuildProgressRequest{Namespace: "test-ns"},
			wantErr: false,
		},
		{
			name:    "valid request with both returns no error",
			req:     &GetRebuildProgressRequest{JobID: "job-123", Namespace: "test-ns"},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateGetRebuildProgressRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateGetIndexStatsRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *GetIndexStatsRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &GetIndexStatsRequest{Namespace: ""},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "valid request returns no error",
			req:     &GetIndexStatsRequest{Namespace: "test-ns"},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateGetIndexStatsRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateCompactNamespaceRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *CompactNamespaceRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty namespace returns error",
			req:     &CompactNamespaceRequest{Namespace: ""},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "namespace is required")
			},
		},
		{
			name:    "valid request returns no error",
			req:     &CompactNamespaceRequest{Namespace: "test-ns"},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateCompactNamespaceRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVectorService_ValidateGetCompactionProgressRequest(t *testing.T) {
	v := &vectorService{}

	tests := []struct {
		name     string
		req      *GetCompactionProgressRequest
		wantErr  bool
		errCheck func(t *testing.T, err error)
	}{
		{
			name:    "nil request returns error",
			req:     nil,
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "request cannot be nil")
			},
		},
		{
			name:    "empty operation ID and namespace returns error",
			req:     &GetCompactionProgressRequest{OperationID: "", Namespace: ""},
			wantErr: true,
			errCheck: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, quicbaasErrors.ErrInvalidInput, qbErr.Code)
				assert.Contains(t, qbErr.Err.Error(), "either operation_id or namespace is required")
			},
		},
		{
			name:    "valid request with operation ID returns no error",
			req:     &GetCompactionProgressRequest{OperationID: "op-123"},
			wantErr: false,
		},
		{
			name:    "valid request with namespace returns no error",
			req:     &GetCompactionProgressRequest{Namespace: "test-ns"},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.validateGetCompactionProgressRequest(tt.req)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errCheck != nil {
					tt.errCheck(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestConvertToStringMap(t *testing.T) {
	tests := []struct {
		name     string
		input    map[string]interface{}
		expected map[string]string
	}{
		{
			name:     "nil map returns nil",
			input:    nil,
			expected: nil,
		},
		{
			name:     "empty map returns empty map",
			input:    map[string]interface{}{},
			expected: map[string]string{},
		},
		{
			name: "string values converted correctly",
			input: map[string]interface{}{
				"key1": "value1",
				"key2": "value2",
			},
			expected: map[string]string{
				"key1": "value1",
				"key2": "value2",
			},
		},
		{
			name: "numeric values converted to string",
			input: map[string]interface{}{
				"int":   42,
				"float": 3.14,
			},
			expected: map[string]string{
				"int":   "42",
				"float": "3.14",
			},
		},
		{
			name: "bool values converted to string",
			input: map[string]interface{}{
				"true":  true,
				"false": false,
			},
			expected: map[string]string{
				"true":  "true",
				"false": "false",
			},
		},
		{
			name: "mixed values converted to string",
			input: map[string]interface{}{
				"string": "hello",
				"int":    123,
				"bool":   true,
				"nil":    nil,
			},
			expected: map[string]string{
				"string": "hello",
				"int":    "123",
				"bool":   "true",
				"nil":    "<nil>",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := convertToStringMap(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestConvertFromStringMap(t *testing.T) {
	tests := []struct {
		name     string
		input    map[string]string
		expected map[string]interface{}
	}{
		{
			name:     "nil map returns nil",
			input:    nil,
			expected: nil,
		},
		{
			name:     "empty map returns empty map",
			input:    map[string]string{},
			expected: map[string]interface{}{},
		},
		{
			name: "string values preserved as interface",
			input: map[string]string{
				"key1": "value1",
				"key2": "value2",
			},
			expected: map[string]interface{}{
				"key1": "value1",
				"key2": "value2",
			},
		},
		{
			name: "numeric strings remain as strings",
			input: map[string]string{
				"int":   "42",
				"float": "3.14",
			},
			expected: map[string]interface{}{
				"int":   "42",
				"float": "3.14",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := convertFromStringMap(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestMatchesMetadataFilter(t *testing.T) {
	tests := []struct {
		name     string
		metadata map[string]interface{}
		filter   map[string]interface{}
		expected bool
	}{
		{
			name:     "empty filter matches any metadata",
			metadata: map[string]interface{}{"key": "value"},
			filter:   map[string]interface{}{},
			expected: true,
		},
		{
			name:     "nil filter matches any metadata",
			metadata: map[string]interface{}{"key": "value"},
			filter:   nil,
			expected: true,
		},
		{
			name:     "matching key-value pair returns true",
			metadata: map[string]interface{}{"key": "value"},
			filter:   map[string]interface{}{"key": "value"},
			expected: true,
		},
		{
			name:     "non-matching value returns false",
			metadata: map[string]interface{}{"key": "value1"},
			filter:   map[string]interface{}{"key": "value2"},
			expected: false,
		},
		{
			name:     "missing key returns false",
			metadata: map[string]interface{}{"key1": "value"},
			filter:   map[string]interface{}{"key2": "value"},
			expected: false,
		},
		{
			name: "multiple matching filters return true",
			metadata: map[string]interface{}{
				"key1": "value1",
				"key2": "value2",
				"key3": "value3",
			},
			filter: map[string]interface{}{
				"key1": "value1",
				"key2": "value2",
			},
			expected: true,
		},
		{
			name: "one non-matching filter returns false",
			metadata: map[string]interface{}{
				"key1": "value1",
				"key2": "wrong",
			},
			filter: map[string]interface{}{
				"key1": "value1",
				"key2": "value2",
			},
			expected: false,
		},
		{
			name:     "numeric values compared as strings",
			metadata: map[string]interface{}{"count": 42},
			filter:   map[string]interface{}{"count": 42},
			expected: true,
		},
		{
			name:     "string vs int comparison",
			metadata: map[string]interface{}{"count": "42"},
			filter:   map[string]interface{}{"count": 42},
			expected: true,
		},
		{
			name:     "bool values compared correctly",
			metadata: map[string]interface{}{"active": true},
			filter:   map[string]interface{}{"active": true},
			expected: true,
		},
		{
			name:     "empty metadata with non-empty filter returns false",
			metadata: map[string]interface{}{},
			filter:   map[string]interface{}{"key": "value"},
			expected: false,
		},
		{
			name:     "nil metadata with non-empty filter returns false",
			metadata: nil,
			filter:   map[string]interface{}{"key": "value"},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := matchesMetadataFilter(tt.metadata, tt.filter)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestWithVectorRaftNode_Option(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()
	svc, err := NewVectorService(storage, logger, WithVectorRaftNode(nil))
	require.NoError(t, err)
	assert.Nil(t, svc.(*vectorService).raftNode)
}

func TestWithVectorSDKProvider_Option(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()
	provider := newVecSDKProvider(&vecTransport{})
	svc, err := NewVectorService(storage, logger, WithVectorSDKProvider(provider))
	require.NoError(t, err)
	assert.NotNil(t, svc.(*vectorService).sdkProvider)
}

func TestSetRaftNode(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()
	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)
	vs := svc.(*vectorService)
	assert.Nil(t, vs.raftNode)
	vs.SetRaftNode(nil)
	assert.Nil(t, vs.raftNode)
}

func TestVectorClient_NoSDKProvider(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "ns", 128)
	svc.sdkProvider = nil
	_, err := svc.vectorClient()
	require.Error(t, err)
	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrInternal, qbErr.Code)
}

func TestVectorClient_Success(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "ns", 128)
	vc, err := svc.vectorClient()
	require.NoError(t, err)
	assert.NotNil(t, vc)
}

func TestResolveShardID_NonZero(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "ns", 128)
	assert.Equal(t, uint64(42), svc.resolveShardID(42))
}

func TestResolveShardID_Zero(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "ns", 128)
	assert.Equal(t, shards.PlatformShardID, svc.resolveShardID(0))
}

func TestEnsureHNSWIndex_AlreadyExists(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 128)
	index, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "test-ns")
	require.NoError(t, err)
	assert.Equal(t, mockIndex, index)
}

func TestEnsureHNSWIndex_NoFactory(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	svc.indexFactory = nil
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()
	_, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "test-ns")
	require.Error(t, err)
	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrInternal, qbErr.Code)
}

func TestEnsureHNSWIndex_NamespaceNotFound(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "nonexistent-ns")
	require.Error(t, err)
}

func TestEnsureHNSWIndex_CreateAndLoadVectors(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()

	storage.getNamespaceInfoFn = func(_ context.Context, ns string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: ns, Dimension: 3, DistanceMetric: "COSINE"}, nil
	}
	storage.scanNamespaceFn = func(_ context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return []*interfaces.VectorValue{
			{ID: 1, Embedding: []float32{1.0, 2.0, 3.0}},
			{ID: 2, Embedding: []float32{4.0, 5.0, 6.0}},
		}, nil
	}

	index, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "test-ns")
	require.NoError(t, err)
	assert.NotNil(t, index)
}

func TestEnsureHNSWIndex_DotProductMetric(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()

	storage.getNamespaceInfoFn = func(_ context.Context, ns string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: ns, Dimension: 3, DistanceMetric: "DOT_PRODUCT"}, nil
	}

	index, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "test-ns")
	require.NoError(t, err)
	assert.NotNil(t, index)
}

func TestEnsureHNSWIndex_DefaultL2Metric(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()

	storage.getNamespaceInfoFn = func(_ context.Context, ns string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: ns, Dimension: 3, DistanceMetric: "UNKNOWN"}, nil
	}
	index, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "test-ns")
	require.NoError(t, err)
	assert.NotNil(t, index)
}

func TestEnsureHNSWIndex_FactoryCreateError(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()

	storage.getNamespaceInfoFn = func(_ context.Context, _ string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: "test-ns", Dimension: 3}, nil
	}
	svc.indexFactory = &vecMockVectorIndexFactory{
		createFn: func(_ *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
			return nil, errors.New("factory error")
		},
	}
	_, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "test-ns")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create vector index")
}

func TestEnsureHNSWIndex_ScanError(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()

	storage.getNamespaceInfoFn = func(_ context.Context, _ string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: "test-ns", Dimension: 3, DistanceMetric: "L2"}, nil
	}
	storage.scanNamespaceFn = func(_ context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return nil, errors.New("scan failed")
	}
	index, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "test-ns")
	require.Error(t, err)
	assert.Nil(t, index)
}

func TestEnsureHNSWIndex_InsertError(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()

	storage.getNamespaceInfoFn = func(_ context.Context, _ string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: "test-ns", Dimension: 3}, nil
	}
	storage.scanNamespaceFn = func(_ context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return []*interfaces.VectorValue{{ID: 1, Embedding: []float32{1, 2, 3}}}, nil
	}
	failIndex := newVecMockVectorIndex()
	failIndex.insertFn = func(_ uint64, _ []float32) error { return errors.New("insert failed") }
	svc.indexFactory = newVecMockVectorIndexFactory(failIndex)
	index, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "test-ns")
	require.Error(t, err)
	assert.Nil(t, index)
}

func TestEnsureHNSWIndex_ConcurrentCreation(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()

	storage.getNamespaceInfoFn = func(_ context.Context, _ string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: "test-ns", Dimension: 3}, nil
	}

	existingIndex := newVecMockVectorIndex()
	existingIndex.countVal = 99
	callCount := 0
	svc.indexFactory = &vecMockVectorIndexFactory{
		createFn: func(_ *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
			if callCount == 0 {
				svc.indexMu.Lock()
				svc.indexes[vectorIndexKey("", "test-ns")] = existingIndex
				svc.indexMu.Unlock()
			}
			callCount++
			return newVecMockVectorIndex(), nil
		},
	}
	index, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "test-ns")
	require.NoError(t, err)
	assert.Equal(t, int64(99), index.Count())
}

func TestLoadNamespaces_WithFactory(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()
	mockIndex := newVecMockVectorIndex()
	factory := newVecMockVectorIndexFactory(mockIndex)

	storage.listNamespacesFn = func(_ context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		return []interfaces.VectorNamespaceInfo{
			{Name: "ns-1", Dimension: 128},
			{Name: "ns-2", Dimension: 64},
		}, nil
	}
	namespaceInfoFromList(storage)

	svc, err := NewVectorService(storage, logger, WithVectorIndexFactory(factory))
	require.NoError(t, err)
	vs := svc.(*vectorService)
	assert.Len(t, vs.indexes, 2)
}

func TestLoadNamespaces_FactoryCreateError(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	storage.listNamespacesFn = func(_ context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		return []interfaces.VectorNamespaceInfo{
			{Name: "ns-fail", Dimension: 128},
			{Name: "ns-ok", Dimension: 64},
		}, nil
	}
	namespaceInfoFromList(storage)

	callCount := 0
	factory := &vecMockVectorIndexFactory{
		createFn: func(_ *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
			callCount++
			if callCount == 1 {
				return nil, errors.New("create failed")
			}
			return newVecMockVectorIndex(), nil
		},
	}

	svc, err := NewVectorService(storage, logger, WithVectorIndexFactory(factory))
	require.NoError(t, err)
	assert.Len(t, svc.(*vectorService).indexes, 1)
}

// TestLoadNamespaces_IndexUsesNamespaceMetric pins that an index built at
// startup for a namespace returned by ListNamespaces uses that namespace's
// stored metric, and that ensureIndex (the path SearchSimilar takes) returns
// that startup index rather than building another one.
func TestLoadNamespaces_IndexUsesNamespaceMetric(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	storage.listNamespacesFn = func(_ context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		return []interfaces.VectorNamespaceInfo{
			{Name: "ns-cos", Dimension: 3, DistanceMetric: "COSINE"},
			{Name: "ns-cos-lower", Dimension: 3, DistanceMetric: "cosine"},
			{Name: "ns-dot", Dimension: 3, DistanceMetric: "DOT_PRODUCT"},
			{Name: "ns-l2", Dimension: 3, DistanceMetric: "L2"},
			{Name: "ns-empty", Dimension: 3, DistanceMetric: ""},
		}, nil
	}
	namespaceInfoFromList(storage)

	metricOf := map[interfaces.VectorIndex]string{}
	calls := 0
	factory := &vecMockVectorIndexFactory{
		createFn: func(config *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
			calls++
			idx := newVecMockVectorIndex()
			metricOf[idx] = config.DistanceMetric
			return idx, nil
		},
	}

	svc, err := NewVectorService(storage, logger, WithVectorIndexFactory(factory))
	require.NoError(t, err)
	vs := svc.(*vectorService)
	require.Len(t, vs.indexes, 5)
	require.Equal(t, 5, calls)

	want := map[string]string{
		"ns-cos":       "cosine",
		"ns-cos-lower": "cosine",
		"ns-dot":       "dot_product",
		"ns-l2":        "l2",
		"ns-empty":     "l2",
	}
	for ns, metric := range want {
		t.Run(ns, func(t *testing.T) {
			idx, ok := vs.indexes[vectorIndexKey("", ns)]
			require.True(t, ok, "no startup index for %s", ns)
			assert.Equal(t, metric, metricOf[idx])
		})
	}

	got, err := vs.ensureIndex(tenantctx.WithSystem(context.Background()), "", "ns-dot")
	require.NoError(t, err)
	assert.Same(t, vs.indexes[vectorIndexKey("", "ns-dot")], got)
	assert.Equal(t, "dot_product", metricOf[got])
	assert.Equal(t, 5, calls, "ensureIndex must reuse the startup index")
}

func TestIndexDistanceMetric(t *testing.T) {
	for _, tc := range []struct{ stored, want string }{
		{"COSINE", "cosine"},
		{"cosine", "cosine"},
		{"DOT_PRODUCT", "dot_product"},
		{"dot_product", "dot_product"},
		{"MANHATTAN", "manhattan"},
		{"manhattan", "manhattan"},
		{"L2", "l2"},
		{"l2", "l2"},
		{"", "l2"},
		{"unknown", "l2"},
	} {
		assert.Equal(t, tc.want, indexDistanceMetric(tc.stored), "stored %q", tc.stored)
	}
}

func TestLoadNamespaces_PopulatesIndexFromStorage(t *testing.T) {
	newStorage := func(scanErr error) (*vecMockStorage, *[]string) {
		storage := newVecMockStorage()
		storage.listNamespacesFn = func(_ context.Context) ([]interfaces.VectorNamespaceInfo, error) {
			return []interfaces.VectorNamespaceInfo{{Name: "ns-a", Dimension: 3, DistanceMetric: "COSINE", VectorCount: 2}}, nil
		}
		namespaceInfoFromList(storage)
		scanned := &[]string{}
		storage.scanNamespaceFn = func(_ context.Context, namespace string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
			*scanned = append(*scanned, namespace)
			if scanErr != nil {
				return nil, scanErr
			}
			return []*interfaces.VectorValue{
				{ID: 1, Embedding: []float32{1, 0, 0}},
				{ID: 2, Embedding: []float32{0, 1, 0}},
			}, nil
		}
		return storage, scanned
	}

	t.Run("stored vectors are inserted", func(t *testing.T) {
		storage, scanned := newStorage(nil)
		mockIndex := newVecMockVectorIndex()
		var inserted []uint64
		mockIndex.insertFn = func(id uint64, _ []float32) error {
			inserted = append(inserted, id)
			return nil
		}
		svc, err := NewVectorService(storage, newVecTestLogger(), WithVectorIndexFactory(newVecMockVectorIndexFactory(mockIndex)))
		require.NoError(t, err)
		vs := svc.(*vectorService)

		assert.ElementsMatch(t, []uint64{1, 2}, inserted)
		assert.Equal(t, []string{"ns-a", "ns-a"}, *scanned, "the load walks storage twice: one walk inserts, one confirms the stored ID set")

		index, err := vs.ensureIndex(tenantctx.WithSystem(context.Background()), "", "ns-a")
		require.NoError(t, err)
		assert.Same(t, mockIndex, index)
		assert.Equal(t, []string{"ns-a", "ns-a"}, *scanned, "a cached index is not scanned again after the load's two walks")
	})

	t.Run("scan failure publishes no index", func(t *testing.T) {
		storage, scanned := newStorage(errors.New("scan failed"))
		mockIndex := newVecMockVectorIndex()
		svc, err := NewVectorService(storage, newVecTestLogger(), WithVectorIndexFactory(newVecMockVectorIndexFactory(mockIndex)))
		require.NoError(t, err)
		vs := svc.(*vectorService)

		assert.Equal(t, []string{"ns-a"}, *scanned)
		vs.indexMu.RLock()
		_, ok := vs.indexes[vectorIndexKey("", "ns-a")]
		vs.indexMu.RUnlock()
		assert.False(t, ok)
	})
}

func TestCreateNamespace_SDKSuccess(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 128)

	storage.getNamespaceInfoFn = func(_ context.Context, ns string) (*interfaces.VectorNamespaceInfo, error) {
		if ns == "test-ns" {
			return &interfaces.VectorNamespaceInfo{Name: "test-ns", Dimension: 128}, nil
		}
		return nil, errors.New("not found")
	}

	resp, err := svc.CreateNamespace(tenantctx.WithSystem(context.Background()), &CreateNamespaceRequest{
		Namespace: "new-ns", Dimension: 256,
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Equal(t, "new-ns", resp.Namespace)
}

func TestCreateNamespace_SDKError(t *testing.T) {
	svc, storage, vt, _ := newVecSvcWithSDK(t, "test-ns", 128)

	storage.getNamespaceInfoFn = func(_ context.Context, _ string) (*interfaces.VectorNamespaceInfo, error) {
		return nil, errors.New("not found")
	}
	vt.createNamespaceFn = func(_ context.Context, _ *qrdbtransport.CreateNamespaceRequest) (*qrdbtransport.CreateNamespaceResponse, error) {
		return nil, errors.New("sdk error")
	}

	_, err := svc.CreateNamespace(tenantctx.WithSystem(context.Background()), &CreateNamespaceRequest{
		Namespace: "new-ns", Dimension: 128,
	})
	require.Error(t, err)
	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrRaft, qbErr.Code)
}

func TestCreateNamespace_AlreadyExists(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.CreateNamespace(tenantctx.WithSystem(context.Background()), &CreateNamespaceRequest{Namespace: "test-ns", Dimension: 128})
	require.Error(t, err)
	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrAlreadyExists, qbErr.Code)
}

func TestCreateNamespace_NoSDKProvider(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	svc.sdkProvider = nil
	storage.getNamespaceInfoFn = func(_ context.Context, _ string) (*interfaces.VectorNamespaceInfo, error) {
		return nil, errors.New("not found")
	}
	_, err := svc.CreateNamespace(tenantctx.WithSystem(context.Background()), &CreateNamespaceRequest{Namespace: "new-ns", Dimension: 128})
	require.Error(t, err)
}

func TestDeleteNamespace_SDKSuccess(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	resp, err := svc.DeleteNamespace(tenantctx.WithSystem(context.Background()), &DeleteNamespaceRequest{Namespace: "test-ns"})
	require.NoError(t, err)
	assert.True(t, resp.Success)
}

func TestDeleteNamespace_SDKError(t *testing.T) {
	svc, _, vt, _ := newVecSvcWithSDK(t, "test-ns", 128)
	vt.deleteNamespaceFn = func(_ context.Context, _ *qrdbtransport.DeleteNamespaceRequest) (*qrdbtransport.DeleteNamespaceResponse, error) {
		return nil, errors.New("sdk error")
	}
	_, err := svc.DeleteNamespace(tenantctx.WithSystem(context.Background()), &DeleteNamespaceRequest{Namespace: "test-ns"})
	require.Error(t, err)
	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrRaft, qbErr.Code)
}

func TestDeleteNamespace_NoSDKProvider(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	svc.sdkProvider = nil
	_, err := svc.DeleteNamespace(tenantctx.WithSystem(context.Background()), &DeleteNamespaceRequest{Namespace: "test-ns"})
	require.Error(t, err)
}

func TestUpsertVector_SDKSuccess(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	resp, err := svc.UpsertVector(tenantctx.WithSystem(context.Background()), &UpsertVectorRequest{
		Namespace: "test-ns", ID: 1, Vector: []float32{1, 2, 3},
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
}

func TestUpsertVector_SDKError(t *testing.T) {
	svc, _, vt, _ := newVecSvcWithSDK(t, "test-ns", 3)
	vt.upsertVectorFn = func(_ context.Context, _ *qrdbtransport.UpsertVectorRequest) (*qrdbtransport.UpsertVectorResponse, error) {
		return nil, errors.New("sdk error")
	}
	_, err := svc.UpsertVector(tenantctx.WithSystem(context.Background()), &UpsertVectorRequest{
		Namespace: "test-ns", ID: 1, Vector: []float32{1, 2, 3},
	})
	require.Error(t, err)
	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrRaft, qbErr.Code)
}

func TestUpsertVector_NoSDKProvider(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.sdkProvider = nil
	_, err := svc.UpsertVector(tenantctx.WithSystem(context.Background()), &UpsertVectorRequest{
		Namespace: "test-ns", ID: 1, Vector: []float32{1, 2, 3},
	})
	require.Error(t, err)
}

func TestUpsertVector_EnsureIndexFails(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	// Remove index and set factory to nil so ensureIndex fails
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()
	svc.indexFactory = nil

	// Should still succeed - index errors are logged as warnings
	resp, err := svc.UpsertVector(tenantctx.WithSystem(context.Background()), &UpsertVectorRequest{
		Namespace: "test-ns", ID: 1, Vector: []float32{1, 2, 3},
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
}

func TestUpsertVector_IndexInsertError(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	mockIndex.insertFn = func(_ uint64, _ []float32) error { return errors.New("insert failed") }

	resp, err := svc.UpsertVector(tenantctx.WithSystem(context.Background()), &UpsertVectorRequest{
		Namespace: "test-ns", ID: 1, Vector: []float32{1, 2, 3},
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
}

func TestDeleteVector_SDKSuccess(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	resp, err := svc.DeleteVector(tenantctx.WithSystem(context.Background()), &DeleteVectorRequest{Namespace: "test-ns", ID: 1})
	require.NoError(t, err)
	assert.True(t, resp.Success)
}

func TestDeleteVector_SDKError(t *testing.T) {
	svc, _, vt, _ := newVecSvcWithSDK(t, "test-ns", 128)
	vt.deleteVectorFn = func(_ context.Context, _ *qrdbtransport.DeleteVectorRequest) (*qrdbtransport.DeleteVectorResponse, error) {
		return nil, errors.New("sdk error")
	}
	_, err := svc.DeleteVector(tenantctx.WithSystem(context.Background()), &DeleteVectorRequest{Namespace: "test-ns", ID: 1})
	require.Error(t, err)
}

func TestDeleteVector_WithHNSWIndex(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 128)
	deleted := false
	mockIndex.deleteFn = func(_ uint64) error { deleted = true; return nil }
	resp, err := svc.DeleteVector(tenantctx.WithSystem(context.Background()), &DeleteVectorRequest{Namespace: "test-ns", ID: 1})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.True(t, deleted)
}

func TestDeleteVector_HNSWDeleteError(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 128)
	mockIndex.deleteFn = func(_ uint64) error { return errors.New("delete failed") }
	resp, err := svc.DeleteVector(tenantctx.WithSystem(context.Background()), &DeleteVectorRequest{Namespace: "test-ns", ID: 1})
	require.NoError(t, err)
	assert.True(t, resp.Success)
}

func TestDeleteVector_NoSDKProvider(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	svc.sdkProvider = nil
	_, err := svc.DeleteVector(tenantctx.WithSystem(context.Background()), &DeleteVectorRequest{Namespace: "test-ns", ID: 1})
	require.Error(t, err)
}

func TestDeleteVector_TenantForbidden(t *testing.T) {
	// With prefix-based tenant isolation, the attacker's scoped namespace
	// "tenant/other/test-ns" is a different namespace than the owner's "test-ns".
	// The SDK mock silently succeeds on the scoped namespace, so no error is
	// returned. The owner's data is never touched because the delete operates
	// on a completely different (non-existent) scoped namespace.
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	ctx := tenantctx.WithTenant(context.Background(), "other")
	resp, err := svc.DeleteVector(ctx, &DeleteVectorRequest{Namespace: "test-ns", ID: 1})
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.True(t, resp.Success)
}

func TestBatchUpsert_SDKSuccess(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	resp, err := svc.BatchUpsert(tenantctx.WithSystem(context.Background()), &BatchUpsertRequest{
		Namespace: "test-ns",
		Vectors:   []*VectorData{{ID: 1, Vector: []float32{1, 2, 3}}, {ID: 2, Vector: []float32{4, 5, 6}}},
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Equal(t, 2, resp.InsertedCount)
}

func TestBatchUpsert_SDKError(t *testing.T) {
	svc, _, vt, _ := newVecSvcWithSDK(t, "test-ns", 3)
	vt.batchUpsertFn = func(_ context.Context, _ *qrdbtransport.BatchUpsertRequest) (*qrdbtransport.BatchUpsertResponse, error) {
		return nil, errors.New("sdk error")
	}
	_, err := svc.BatchUpsert(tenantctx.WithSystem(context.Background()), &BatchUpsertRequest{
		Namespace: "test-ns",
		Vectors:   []*VectorData{{ID: 1, Vector: []float32{1, 2, 3}}},
	})
	require.Error(t, err)
}

func TestBatchUpsert_NoSDKProvider(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.sdkProvider = nil
	_, err := svc.BatchUpsert(tenantctx.WithSystem(context.Background()), &BatchUpsertRequest{
		Namespace: "test-ns",
		Vectors:   []*VectorData{{ID: 1, Vector: []float32{1, 2, 3}}},
	})
	require.Error(t, err)
}

func TestBatchUpsert_EnsureIndexFails(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()
	svc.indexFactory = nil

	resp, err := svc.BatchUpsert(tenantctx.WithSystem(context.Background()), &BatchUpsertRequest{
		Namespace: "test-ns",
		Vectors:   []*VectorData{{ID: 1, Vector: []float32{1, 2, 3}}},
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
}

func TestBatchUpsert_IndexInsertError(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	mockIndex.insertFn = func(_ uint64, _ []float32) error { return errors.New("insert failed") }

	resp, err := svc.BatchUpsert(tenantctx.WithSystem(context.Background()), &BatchUpsertRequest{
		Namespace: "test-ns",
		Vectors:   []*VectorData{{ID: 1, Vector: []float32{1, 2, 3}}},
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
}

func TestSearchSimilar_WithResults(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	mockIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 1, Distance: 0.1}, {ID: 2, Distance: 0.5}}, nil
	}
	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), &SearchSimilarRequest{
		Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 3,
	})
	require.NoError(t, err)
	assert.Len(t, resp.Results, 2)
}

func TestSearchSimilar_WithMinScore(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	mockIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 1, Distance: 0.1}, {ID: 2, Distance: 0.5}, {ID: 3, Distance: 0.9}}, nil
	}
	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), &SearchSimilarRequest{
		Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 3, MinScore: 0.4,
	})
	require.NoError(t, err)
	assert.Len(t, resp.Results, 1)
}

func TestSearchSimilar_WithVectorsAndMetadata(t *testing.T) {
	svc, storage, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	mockIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 1, Distance: 0.1}}, nil
	}
	storage.getVectorFn = func(_ context.Context, _ string, _ uint64) (*interfaces.VectorValue, error) {
		return &interfaces.VectorValue{ID: 1, Embedding: []float32{1, 2, 3}, Metadata: map[string]string{"color": "red"}}, nil
	}
	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), &SearchSimilarRequest{
		Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 1, IncludeVectors: true, IncludeMetadata: true,
	})
	require.NoError(t, err)
	assert.Len(t, resp.Results, 1)
	assert.Equal(t, []float32{1, 2, 3}, resp.Results[0].Vector)
	assert.Equal(t, "red", resp.Results[0].Metadata["color"])
}

func TestSearchSimilar_WithMetadataFilter(t *testing.T) {
	svc, storage, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	mockIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 1, Distance: 0.1}, {ID: 2, Distance: 0.2}}, nil
	}
	storage.getVectorFn = func(_ context.Context, _ string, id uint64) (*interfaces.VectorValue, error) {
		meta := map[string]string{"color": "red"}
		if id == 2 {
			meta = map[string]string{"color": "blue"}
		}
		return &interfaces.VectorValue{ID: id, Embedding: []float32{1, 2, 3}, Metadata: meta}, nil
	}
	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), &SearchSimilarRequest{
		Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 2, IncludeMetadata: true,
		MetadataFilter: map[string]interface{}{"color": "red"},
	})
	require.NoError(t, err)
	assert.Len(t, resp.Results, 1)
}

func TestSearchSimilar_SearchError_EmptyIndex(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	mockIndex.countVal = 0
	mockIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return nil, errors.New("error")
	}
	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), &SearchSimilarRequest{
		Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 5,
	})
	require.NoError(t, err)
	assert.Empty(t, resp.Results)
}

func TestSearchSimilar_SearchError_NonEmptyIndex(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	mockIndex.countVal = 10
	mockIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return nil, errors.New("error")
	}
	_, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), &SearchSimilarRequest{
		Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 5,
	})
	require.Error(t, err)
	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrInternal, qbErr.Code)
}

func TestSearchSimilar_NoIndex_ReturnsEmpty(t *testing.T) {
	// Without an index factory the index cannot be loaded: that is an
	// internal failure, not an empty namespace.
	svc, _, _, _ := newVecSvcWithSDK(t, "other-ns", 3)
	svc.indexFactory = nil
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "other-ns"))
	svc.indexMu.Unlock()
	_, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), &SearchSimilarRequest{
		Namespace: "other-ns", QueryVector: []float32{1, 2, 3}, K: 5,
	})
	require.Error(t, err)
	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrInternal, qbErr.Code)
}

func TestSearchSimilar_IndexLoadFailureIsAnError(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()
	storage.scanNamespaceFn = func(_ context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return nil, errors.New("scan error")
	}
	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), &SearchSimilarRequest{
		Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 5,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrInternal, qbErr.Code)
}

func TestSearchSimilar_GetVectorError(t *testing.T) {
	svc, storage, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	mockIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 1, Distance: 0.1}}, nil
	}
	storage.getVectorFn = func(_ context.Context, _ string, _ uint64) (*interfaces.VectorValue, error) {
		return nil, errors.New("not found")
	}
	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), &SearchSimilarRequest{
		Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 1, IncludeVectors: true,
	})
	require.NoError(t, err)
	assert.Len(t, resp.Results, 1)
}

func TestHybridSearch_Success(t *testing.T) {
	svc, storage, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	mockIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 1, Distance: 0.1}, {ID: 2, Distance: 0.2}, {ID: 3, Distance: 0.3}}, nil
	}
	storage.getVectorFn = func(_ context.Context, _ string, id uint64) (*interfaces.VectorValue, error) {
		meta := map[string]string{"type": "document"}
		if id == 2 {
			meta = map[string]string{"type": "image"}
		}
		return &interfaces.VectorValue{ID: id, Embedding: []float32{1, 2, 3}, Metadata: meta}, nil
	}
	resp, err := svc.HybridSearch(tenantctx.WithSystem(context.Background()), &HybridSearchRequest{
		Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 2,
		MetadataFilter: map[string]interface{}{"type": "document"}, IncludeMetadata: true,
	})
	require.NoError(t, err)
	assert.Equal(t, 3, resp.TotalCandidates)
	assert.Equal(t, 2, resp.TotalFiltered)
}

func TestHybridSearch_LimitedByK(t *testing.T) {
	svc, storage, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	mockIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{
			{ID: 1, Distance: 0.1}, {ID: 2, Distance: 0.2}, {ID: 3, Distance: 0.3}, {ID: 4, Distance: 0.4},
		}, nil
	}
	storage.getVectorFn = func(_ context.Context, _ string, id uint64) (*interfaces.VectorValue, error) {
		return &interfaces.VectorValue{ID: id, Embedding: []float32{1, 2, 3}, Metadata: map[string]string{"match": "yes"}}, nil
	}
	resp, err := svc.HybridSearch(tenantctx.WithSystem(context.Background()), &HybridSearchRequest{
		Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 2,
		MetadataFilter: map[string]interface{}{"match": "yes"}, IncludeMetadata: true,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, resp.TotalFiltered)
}

func TestPerformIndexRebuild_JobNotFound(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	err := svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "nonexistent", "test-ns", nil)
	require.Error(t, err)
}

func TestPerformIndexRebuild_NoFactory(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	svc.indexFactory = nil
	job := &RebuildJobState{JobID: "j1", Namespace: "test-ns", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["j1"] = job
	svc.jobMu.Unlock()

	err := svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "j1", "test-ns", nil)
	require.Error(t, err)
	job.mu.RLock()
	assert.False(t, job.InProgress)
	assert.NotNil(t, job.Error)
	job.mu.RUnlock()
}

func TestPerformIndexRebuild_FactoryError(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	svc.indexFactory = &vecMockVectorIndexFactory{
		createFn: func(_ *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) { return nil, errors.New("fail") },
	}
	job := &RebuildJobState{JobID: "j2", Namespace: "test-ns", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["j2"] = job
	svc.jobMu.Unlock()

	err := svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "j2", "test-ns", nil)
	require.Error(t, err)
}

func TestPerformIndexRebuild_Success(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithStoredCount(t, "test-ns", 3, 2)
	storage.scanNamespaceFn = func(_ context.Context, _ string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		if opts.Offset > 0 {
			return nil, nil
		}
		return []*interfaces.VectorValue{{ID: 1, Embedding: []float32{1, 2, 3}}, {ID: 2, Embedding: []float32{4, 5, 6}}}, nil
	}
	job := &RebuildJobState{JobID: "j3", Namespace: "test-ns", InProgress: true, TotalVectors: 2, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["j3"] = job
	svc.jobMu.Unlock()

	err := svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "j3", "test-ns", nil)
	require.NoError(t, err)
	job.mu.RLock()
	assert.Equal(t, uint64(2), job.VectorsProcessed)
	job.mu.RUnlock()
}

func TestPerformIndexRebuild_WithCustomConfig(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.scanNamespaceFn = func(_ context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return nil, nil
	}
	job := &RebuildJobState{JobID: "j4", Namespace: "test-ns", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["j4"] = job
	svc.jobMu.Unlock()

	err := svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "j4", "test-ns", map[string]string{
		"m": "32", "ef_construction": "400", "ef_search": "100",
	})
	require.NoError(t, err)
}

func TestPerformIndexRebuild_InvalidConfig(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.scanNamespaceFn = func(_ context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return nil, nil
	}
	job := &RebuildJobState{JobID: "j5", Namespace: "test-ns", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["j5"] = job
	svc.jobMu.Unlock()

	err := svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "j5", "test-ns", map[string]string{
		"m": "bad", "ef_construction": "bad", "ef_search": "bad",
	})
	require.NoError(t, err)
}

func TestPerformIndexRebuild_ScanError(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.scanNamespaceFn = func(_ context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return nil, errors.New("scan error")
	}
	job := &RebuildJobState{JobID: "j6", Namespace: "test-ns", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["j6"] = job
	svc.jobMu.Unlock()

	err := svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "j6", "test-ns", nil)
	require.Error(t, err)
}

func TestPerformIndexRebuild_RequestsEmbeddingsAndKeepsOldIndexOnFailure(t *testing.T) {
	t.Run("scan requests embeddings", func(t *testing.T) {
		svc, storage, _, _ := newVecSvcWithStoredCount(t, "test-ns", 3, 1)
		var sawWithoutVectors bool
		storage.scanNamespaceFn = func(_ context.Context, _ string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
			if !opts.IncludeVectors {
				sawWithoutVectors = true
			}
			if opts.Offset > 0 {
				return nil, nil
			}
			return []*interfaces.VectorValue{{ID: 1, Embedding: []float32{1, 2, 3}}}, nil
		}
		job := &RebuildJobState{JobID: "j-emb", Namespace: "test-ns", InProgress: true, StartedAt: time.Now()}
		svc.jobMu.Lock()
		svc.rebuildJobs["j-emb"] = job
		svc.jobMu.Unlock()

		require.NoError(t, svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "j-emb", "test-ns", nil))
		assert.False(t, sawWithoutVectors, "every rebuild scan must request embeddings")
	})

	t.Run("insert failure keeps the old index", func(t *testing.T) {
		svc, storage, _, oldIndex := newVecSvcWithStoredCount(t, "test-ns", 3, 1)
		failing := newVecMockVectorIndex()
		failing.insertFn = func(_ uint64, _ []float32) error { return errors.New("insert failed") }
		svc.indexFactory = &vecMockVectorIndexFactory{
			createFn: func(_ *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) { return failing, nil },
		}
		storage.scanNamespaceFn = func(_ context.Context, _ string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
			if opts.Offset > 0 {
				return nil, nil
			}
			return []*interfaces.VectorValue{{ID: 1, Embedding: []float32{1, 2, 3}}}, nil
		}
		job := &RebuildJobState{JobID: "j-fail", Namespace: "test-ns", InProgress: true, StartedAt: time.Now()}
		svc.jobMu.Lock()
		svc.rebuildJobs["j-fail"] = job
		svc.jobMu.Unlock()

		err := svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "j-fail", "test-ns", nil)
		require.Error(t, err)
		var qbErr *qbErrors.QBError
		require.True(t, errors.As(err, &qbErr))
		assert.Equal(t, qbErrors.ErrInternal, qbErr.Code)
		job.mu.RLock()
		assert.NotNil(t, job.Error)
		job.mu.RUnlock()
		svc.indexMu.RLock()
		assert.Same(t, interfaces.VectorIndex(oldIndex), svc.indexes[vectorIndexKey("", "test-ns")])
		svc.indexMu.RUnlock()
	})
}

func TestRebuildIndex_Synchronous(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.scanNamespaceFn = func(_ context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return nil, nil
	}
	resp, err := svc.RebuildIndex(tenantctx.WithSystem(context.Background()), &RebuildIndexRequest{Namespace: "test-ns", Async: false})
	require.NoError(t, err)
	assert.Equal(t, "completed", resp.Status)
	assert.True(t, resp.Success)
}

// TestRebuildIndex_DeleteNamespaceBeforeScanAbortsJob covers the window
// between the accepted async response and the scan: the replay log already
// exists, so a DeleteNamespace there aborts the job, and the rebuilt index of
// the deleted namespace is never published.
func TestRebuildIndex_DeleteNamespaceBeforeScanAbortsJob(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.scanNamespaceFn = func(_ context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return nil, nil
	}
	rebuilt := newVecMockVectorIndex()
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	svc.indexFactory = &vecMockVectorIndexFactory{createFn: func(_ *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return rebuilt, nil
	}}
	ctx := tenantctx.WithSystem(context.Background())
	key := vectorIndexKey("", "test-ns")

	resp, err := svc.RebuildIndex(ctx, &RebuildIndexRequest{Namespace: "test-ns", Async: true})
	require.NoError(t, err)
	require.Equal(t, "in_progress", resp.Status)

	svc.indexMu.RLock()
	logs := len(svc.rebuildLogs[key])
	svc.indexMu.RUnlock()
	require.Equal(t, 1, logs, "the replay log exists when RebuildIndex returns")

	_, err = svc.DeleteNamespace(ctx, &DeleteNamespaceRequest{Namespace: "test-ns"})
	require.NoError(t, err)
	<-entered
	close(release)

	svc.jobMu.RLock()
	job := svc.rebuildJobs[resp.JobID]
	svc.jobMu.RUnlock()
	require.NotNil(t, job)
	require.Eventually(t, func() bool {
		job.mu.RLock()
		defer job.mu.RUnlock()
		return !job.InProgress
	}, 5*time.Second, 5*time.Millisecond)

	job.mu.RLock()
	jobErr := job.Error
	job.mu.RUnlock()
	assert.ErrorIs(t, jobErr, errVectorNamespaceDeletedDuringRebuild)
	svc.indexMu.RLock()
	published, ok := svc.indexes[key]
	remaining := len(svc.rebuildLogs[key])
	svc.indexMu.RUnlock()
	if ok {
		assert.NotSame(t, rebuilt, published, "the deleted namespace's rebuild is not published")
	}
	assert.Zero(t, remaining, "the job drops its replay log")
}

func TestRebuildIndex_Asynchronous(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.scanNamespaceFn = func(_ context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return nil, nil
	}
	resp, err := svc.RebuildIndex(tenantctx.WithSystem(context.Background()), &RebuildIndexRequest{Namespace: "test-ns", Async: true})
	require.NoError(t, err)
	assert.Equal(t, "in_progress", resp.Status)
}

func TestRebuildIndex_NamespaceNotFound(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	storage.getNamespaceInfoFn = func(_ context.Context, _ string) (*interfaces.VectorNamespaceInfo, error) {
		return nil, errors.New("not found")
	}
	_, err := svc.RebuildIndex(tenantctx.WithSystem(context.Background()), &RebuildIndexRequest{Namespace: "nope"})
	require.Error(t, err)
}

func TestGetRebuildProgress_ByJobID(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	job := &RebuildJobState{JobID: "j1", Namespace: "test-ns", InProgress: true,
		VectorsProcessed: 50, TotalVectors: 100, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["j1"] = job
	svc.jobMu.Unlock()

	resp, err := svc.GetRebuildProgress(tenantctx.WithSystem(context.Background()), &GetRebuildProgressRequest{JobID: "j1"})
	require.NoError(t, err)
	assert.Equal(t, "running", resp.Status)
	assert.Equal(t, 50.0, resp.PercentComplete)
}

func TestGetRebuildProgress_ByNamespace(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	job := &RebuildJobState{JobID: "jn", Namespace: "test-ns", InProgress: false, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["jn"] = job
	svc.jobMu.Unlock()

	resp, err := svc.GetRebuildProgress(tenantctx.WithSystem(context.Background()), &GetRebuildProgressRequest{Namespace: "test-ns"})
	require.NoError(t, err)
	assert.Equal(t, "pending", resp.Status)
}

func TestGetRebuildProgress_NotFound(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.GetRebuildProgress(tenantctx.WithSystem(context.Background()), &GetRebuildProgressRequest{JobID: "nope"})
	require.Error(t, err)
}

func TestGetRebuildProgress_Completed(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	now := time.Now()
	done := now.Add(1 * time.Second)
	job := &RebuildJobState{JobID: "jd", Namespace: "test-ns", InProgress: false,
		VectorsProcessed: 100, TotalVectors: 100, StartedAt: now, CompletedAt: &done}
	svc.jobMu.Lock()
	svc.rebuildJobs["jd"] = job
	svc.jobMu.Unlock()

	resp, err := svc.GetRebuildProgress(tenantctx.WithSystem(context.Background()), &GetRebuildProgressRequest{JobID: "jd"})
	require.NoError(t, err)
	assert.Equal(t, "completed", resp.Status)
	assert.Equal(t, 100.0, resp.PercentComplete)
}

func TestGetRebuildProgress_Failed(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	now := time.Now()
	done := now.Add(1 * time.Second)
	job := &RebuildJobState{JobID: "jf", Namespace: "test-ns", InProgress: false,
		VectorsProcessed: 50, TotalVectors: 100, StartedAt: now, CompletedAt: &done, Error: errors.New("failed")}
	svc.jobMu.Lock()
	svc.rebuildJobs["jf"] = job
	svc.jobMu.Unlock()

	resp, err := svc.GetRebuildProgress(tenantctx.WithSystem(context.Background()), &GetRebuildProgressRequest{JobID: "jf"})
	require.NoError(t, err)
	assert.Equal(t, "failed", resp.Status)
	assert.Equal(t, "index rebuild failed", resp.Error, "the cause is not reported")
}

func TestGetRebuildProgress_WithEstimate(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	started := time.Now().Add(-1 * time.Second)
	job := &RebuildJobState{JobID: "je", Namespace: "test-ns", InProgress: true,
		VectorsProcessed: 50, TotalVectors: 100, StartedAt: started}
	svc.jobMu.Lock()
	svc.rebuildJobs["je"] = job
	svc.jobMu.Unlock()

	resp, err := svc.GetRebuildProgress(tenantctx.WithSystem(context.Background()), &GetRebuildProgressRequest{JobID: "je"})
	require.NoError(t, err)
	assert.Greater(t, resp.EstimatedTimeRemainingMs, int64(0))
}

func TestGetIndexStats_WithIndex(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 128)
	mockIndex.countVal = 100
	mockIndex.statsVal = &interfaces.IndexStats{NodeCount: 100, MaxLayer: 4, AvgConnections: 12.0, Dimensions: 128}

	resp, err := svc.GetIndexStats(tenantctx.WithSystem(context.Background()), &GetIndexStatsRequest{Namespace: "test-ns"})
	require.NoError(t, err)
	assert.Equal(t, uint64(100), resp.VectorCount)
	assert.Greater(t, resp.IndexSizeBytes, uint64(0))
	assert.Greater(t, resp.MemoryUsageBytes, resp.IndexSizeBytes)
}

func TestGetIndexStats_WithoutIndex(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()

	resp, err := svc.GetIndexStats(tenantctx.WithSystem(context.Background()), &GetIndexStatsRequest{Namespace: "test-ns"})
	require.NoError(t, err)
	assert.Equal(t, uint64(0), resp.VectorCount)
}

func TestGetIndexStats_NilStats(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 128)
	mockIndex.countVal = 5
	mockIndex.statsVal = nil
	resp, err := svc.GetIndexStats(tenantctx.WithSystem(context.Background()), &GetIndexStatsRequest{Namespace: "test-ns"})
	require.NoError(t, err)
	assert.Equal(t, uint64(5), resp.VectorCount)
	assert.Equal(t, uint64(0), resp.IndexSizeBytes)
}

func TestGetIndexStats_MaxLayerZero(t *testing.T) {
	svc, _, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 128)
	mockIndex.countVal = 10
	mockIndex.statsVal = &interfaces.IndexStats{NodeCount: 10, MaxLayer: 0, AvgConnections: 8.0, Dimensions: 128}
	resp, err := svc.GetIndexStats(tenantctx.WithSystem(context.Background()), &GetIndexStatsRequest{Namespace: "test-ns"})
	require.NoError(t, err)
	assert.Greater(t, resp.IndexSizeBytes, uint64(0))
}

func TestCompactNamespace_Synchronous(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	resp, err := svc.CompactNamespace(tenantctx.WithSystem(context.Background()), &CompactNamespaceRequest{Namespace: "test-ns"})
	require.NoError(t, err)
	assert.True(t, resp.Success)
}

func TestCompactNamespace_Asynchronous(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	resp, err := svc.CompactNamespace(tenantctx.WithSystem(context.Background()), &CompactNamespaceRequest{Namespace: "test-ns", Async: true})
	require.NoError(t, err)
	assert.False(t, resp.Success)
	assert.NotEmpty(t, resp.OperationID)
}

func TestCompactNamespace_NamespaceNotFound(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	storage.getNamespaceInfoFn = func(_ context.Context, _ string) (*interfaces.VectorNamespaceInfo, error) {
		return nil, errors.New("not found")
	}
	_, err := svc.CompactNamespace(tenantctx.WithSystem(context.Background()), &CompactNamespaceRequest{Namespace: "nope"})
	require.Error(t, err)
}

func TestCompactNamespace_ServiceClosed(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	svc.mu.Lock()
	svc.closed = true
	svc.mu.Unlock()
	_, err := svc.CompactNamespace(tenantctx.WithSystem(context.Background()), &CompactNamespaceRequest{Namespace: "test-ns"})
	require.Error(t, err)
}

func TestPerformCompaction_JobNotFound(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	err := svc.performCompaction(tenantctx.WithSystem(context.Background()), "nope", "test-ns")
	require.Error(t, err)
}

func TestPerformCompaction_Success(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	callCount := 0
	storage.getStatsFn = func(_ context.Context, _ string) (*interfaces.VectorStorageStats, error) {
		callCount++
		if callCount == 1 {
			return &interfaces.VectorStorageStats{SizeBytes: 1000}, nil
		}
		return &interfaces.VectorStorageStats{SizeBytes: 500}, nil
	}
	job := &CompactionJobState{OperationID: "o1", Namespace: "test-ns", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.compactionJobs["o1"] = job
	svc.jobMu.Unlock()

	err := svc.performCompaction(tenantctx.WithSystem(context.Background()), "o1", "test-ns")
	require.NoError(t, err)
	job.mu.RLock()
	assert.Equal(t, int64(500), job.BytesCompacted)
	job.mu.RUnlock()
}

func TestPerformCompaction_CompactError(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	storage.compactFn = func(_ context.Context, _ string) error { return errors.New("fail") }
	job := &CompactionJobState{OperationID: "o2", Namespace: "test-ns", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.compactionJobs["o2"] = job
	svc.jobMu.Unlock()

	err := svc.performCompaction(tenantctx.WithSystem(context.Background()), "o2", "test-ns")
	require.Error(t, err)
}

func TestPerformCompaction_NegativeBytes(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	callCount := 0
	storage.getStatsFn = func(_ context.Context, _ string) (*interfaces.VectorStorageStats, error) {
		callCount++
		if callCount == 1 {
			return &interfaces.VectorStorageStats{SizeBytes: 500}, nil
		}
		return &interfaces.VectorStorageStats{SizeBytes: 1000}, nil
	}
	job := &CompactionJobState{OperationID: "o3", Namespace: "test-ns", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.compactionJobs["o3"] = job
	svc.jobMu.Unlock()

	err := svc.performCompaction(tenantctx.WithSystem(context.Background()), "o3", "test-ns")
	require.NoError(t, err)
	job.mu.RLock()
	assert.Equal(t, int64(0), job.BytesCompacted)
	job.mu.RUnlock()
}

func TestGetCompactionProgress_ByOperationID(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	job := &CompactionJobState{OperationID: "o1", Namespace: "test-ns", InProgress: true,
		BytesCompacted: 500, TotalBytes: 1000, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.compactionJobs["o1"] = job
	svc.jobMu.Unlock()

	resp, err := svc.GetCompactionProgress(tenantctx.WithSystem(context.Background()), &GetCompactionProgressRequest{OperationID: "o1"})
	require.NoError(t, err)
	assert.Equal(t, 50.0, resp.PercentComplete)
}

func TestGetCompactionProgress_NotFound(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.GetCompactionProgress(tenantctx.WithSystem(context.Background()), &GetCompactionProgressRequest{OperationID: "nope"})
	require.Error(t, err)
}

func TestGetCompactionProgress_Completed(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	done := time.Now()
	job := &CompactionJobState{OperationID: "od", Namespace: "test-ns", InProgress: false,
		TotalBytes: 1000, StartedAt: time.Now(), CompletedAt: &done}
	svc.jobMu.Lock()
	svc.compactionJobs["od"] = job
	svc.jobMu.Unlock()

	resp, err := svc.GetCompactionProgress(tenantctx.WithSystem(context.Background()), &GetCompactionProgressRequest{OperationID: "od"})
	require.NoError(t, err)
	assert.Equal(t, 100.0, resp.PercentComplete)
}

func TestGetCompactionProgress_WithError(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	done := time.Now()
	job := &CompactionJobState{OperationID: "oe", Namespace: "test-ns", InProgress: false,
		StartedAt: time.Now(), CompletedAt: &done, Error: errors.New("disk full")}
	svc.jobMu.Lock()
	svc.compactionJobs["oe"] = job
	svc.jobMu.Unlock()

	resp, err := svc.GetCompactionProgress(tenantctx.WithSystem(context.Background()), &GetCompactionProgressRequest{OperationID: "oe"})
	require.NoError(t, err)
	assert.Equal(t, "compaction failed", resp.Error, "the cause is not reported")
}

func TestGetCompactionProgress_ByNamespace(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	now := time.Now()
	svc.jobMu.Lock()
	svc.compactionJobs["old"] = &CompactionJobState{OperationID: "old", Namespace: "test-ns", StartedAt: now.Add(-10 * time.Second)}
	svc.compactionJobs["new"] = &CompactionJobState{OperationID: "new", Namespace: "test-ns", InProgress: true, StartedAt: now}
	svc.jobMu.Unlock()

	resp, err := svc.GetCompactionProgress(tenantctx.WithSystem(context.Background()), &GetCompactionProgressRequest{Namespace: "test-ns"})
	require.NoError(t, err)
	assert.Equal(t, "new", resp.OperationID)
}

func TestGetCompactionProgress_ByNamespace_NotFound(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.GetCompactionProgress(tenantctx.WithSystem(context.Background()), &GetCompactionProgressRequest{Namespace: "nope"})
	require.Error(t, err)
}

func TestGetCompactionProgress_ServiceClosed(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	svc.mu.Lock()
	svc.closed = true
	svc.mu.Unlock()
	_, err := svc.GetCompactionProgress(tenantctx.WithSystem(context.Background()), &GetCompactionProgressRequest{OperationID: "o1"})
	require.Error(t, err)
}

func TestBatchDeleteVectors_Success(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	resp, err := svc.BatchDeleteVectors(tenantctx.WithSystem(context.Background()), &BatchDeleteVectorsRequest{
		Namespace: "test-ns", IDs: []uint64{1, 2, 3},
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Equal(t, 3, resp.DeletedCount)
}

func TestBatchDeleteVectors_NilRequest(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.BatchDeleteVectors(tenantctx.WithSystem(context.Background()), nil)
	require.Error(t, err)
}

func TestBatchDeleteVectors_EmptyIDs(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.BatchDeleteVectors(tenantctx.WithSystem(context.Background()), &BatchDeleteVectorsRequest{
		Namespace: "test-ns", IDs: []uint64{},
	})
	require.Error(t, err)
}

func TestBatchDeleteVectors_FallbackToIndividual(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	storage.batchDeleteVectorsFn = func(_ context.Context, _ string, _ []uint64) error {
		return errors.New("batch not supported")
	}
	// Individual deletes go through SDK which works
	resp, err := svc.BatchDeleteVectors(tenantctx.WithSystem(context.Background()), &BatchDeleteVectorsRequest{
		Namespace: "test-ns", IDs: []uint64{1, 2},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, resp.DeletedCount)
	assert.True(t, resp.Success)
}

func TestUpdateMetadata_NilRequest(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.UpdateMetadata(tenantctx.WithSystem(context.Background()), nil)
	require.Error(t, err)
}

func TestUpdateMetadata_EmptyNamespace(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.UpdateMetadata(tenantctx.WithSystem(context.Background()), &UpdateVectorMetadataRequest{ID: 1})
	require.Error(t, err)
}

func TestUpdateMetadata_ZeroID(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.UpdateMetadata(tenantctx.WithSystem(context.Background()), &UpdateVectorMetadataRequest{Namespace: "test-ns"})
	require.Error(t, err)
}

func TestUpdateMetadata_VectorNotFound(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	storage.getVectorFn = func(_ context.Context, _ string, _ uint64) (*interfaces.VectorValue, error) {
		return nil, errors.New("not found")
	}
	_, err := svc.UpdateMetadata(tenantctx.WithSystem(context.Background()), &UpdateVectorMetadataRequest{
		Namespace: "test-ns", ID: 1, Metadata: map[string]interface{}{"k": "v"},
	})
	require.Error(t, err)
}

func TestUpdateMetadata_ReplaceMetadata(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.getVectorFn = func(_ context.Context, _ string, _ uint64) (*interfaces.VectorValue, error) {
		return &interfaces.VectorValue{ID: 1, Embedding: []float32{1, 2, 3}, Metadata: map[string]string{"old": "val"}}, nil
	}
	resp, err := svc.UpdateMetadata(tenantctx.WithSystem(context.Background()), &UpdateVectorMetadataRequest{
		Namespace: "test-ns", ID: 1, Metadata: map[string]interface{}{"new": "val"}, MergeMetadata: false,
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
}

func TestUpdateMetadata_MergeMetadata(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.getVectorFn = func(_ context.Context, _ string, _ uint64) (*interfaces.VectorValue, error) {
		return &interfaces.VectorValue{ID: 1, Embedding: []float32{1, 2, 3},
			Metadata: map[string]string{"existing": "val1", "to_delete": "val2"}}, nil
	}
	resp, err := svc.UpdateMetadata(tenantctx.WithSystem(context.Background()), &UpdateVectorMetadataRequest{
		Namespace: "test-ns", ID: 1,
		Metadata:      map[string]interface{}{"new_key": "new_val"},
		MergeMetadata: true,
		DeleteKeys:    []string{"to_delete"},
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
}

func TestSearchByID_NilRequest(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.SearchByID(tenantctx.WithSystem(context.Background()), nil)
	require.Error(t, err)
}

func TestSearchByID_ZeroK(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	_, err := svc.SearchByID(tenantctx.WithSystem(context.Background()), &SearchByIDRequest{Namespace: "test-ns", ID: 1, K: 0})
	require.Error(t, err)
}

func TestSearchByID_VectorNotFound(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	storage.getVectorFn = func(_ context.Context, _ string, _ uint64) (*interfaces.VectorValue, error) {
		return nil, errors.New("not found")
	}
	_, err := svc.SearchByID(tenantctx.WithSystem(context.Background()), &SearchByIDRequest{Namespace: "test-ns", ID: 99, K: 5})
	require.Error(t, err)
}

func TestSearchByID_Success(t *testing.T) {
	svc, storage, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	storage.getVectorFn = func(_ context.Context, _ string, id uint64) (*interfaces.VectorValue, error) {
		return &interfaces.VectorValue{ID: id, Embedding: []float32{1, 2, 3}}, nil
	}
	mockIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 1, Distance: 0}, {ID: 2, Distance: 0.5}}, nil
	}
	resp, err := svc.SearchByID(tenantctx.WithSystem(context.Background()), &SearchByIDRequest{Namespace: "test-ns", ID: 1, K: 3})
	require.NoError(t, err)
	assert.Equal(t, uint64(1), resp.SourceID)
	assert.Len(t, resp.Results, 2)
}

func TestSearchByID_ExcludeSelf(t *testing.T) {
	svc, storage, _, mockIndex := newVecSvcWithSDK(t, "test-ns", 3)
	storage.getVectorFn = func(_ context.Context, _ string, id uint64) (*interfaces.VectorValue, error) {
		return &interfaces.VectorValue{ID: id, Embedding: []float32{1, 2, 3}}, nil
	}
	mockIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 1, Distance: 0}, {ID: 2, Distance: 0.5}, {ID: 3, Distance: 0.9}}, nil
	}
	resp, err := svc.SearchByID(tenantctx.WithSystem(context.Background()), &SearchByIDRequest{
		Namespace: "test-ns", ID: 1, K: 2, ExcludeSelf: true,
	})
	require.NoError(t, err)
	assert.Len(t, resp.Results, 2)
	for _, r := range resp.Results {
		assert.NotEqual(t, uint64(1), r.ID)
	}
}

func TestLocalPointsToSDK_NonZeroTimestamp(t *testing.T) {
	ts := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	points := []*tsDataPoint{{Metric: "cpu", Tags: map[string]string{"h": "n1"}, Value: 42.5, Timestamp: ts}}
	result := localPointsToSDK(points)
	require.Len(t, result, 1)
	assert.Equal(t, "cpu", result[0].Metric)
	assert.Equal(t, ts.UnixNano(), result[0].TimestampNs)
}

func TestLocalPointsToSDK_ZeroTimestamp(t *testing.T) {
	points := []*tsDataPoint{{Metric: "mem", Value: 1024.0}}
	before := time.Now().UnixNano()
	result := localPointsToSDK(points)
	after := time.Now().UnixNano()
	require.Len(t, result, 1)
	assert.GreaterOrEqual(t, result[0].TimestampNs, before)
	assert.LessOrEqual(t, result[0].TimestampNs, after)
}

func TestLocalPointsToSDK_Multiple(t *testing.T) {
	points := []*tsDataPoint{
		{Metric: "a", Value: 1, Timestamp: time.Now()},
		{Metric: "b", Value: 2, Timestamp: time.Now()},
	}
	result := localPointsToSDK(points)
	assert.Len(t, result, 2)
}

// countingIndexFactory builds mock indexes that count successful inserts and
// records the distance metric each index was created with.
type countingIndexFactory struct {
	insertErr error
	created   []*vecMockVectorIndex
	inserted  map[*vecMockVectorIndex]int
	metrics   []string
}

func (f *countingIndexFactory) factory() *vecMockVectorIndexFactory {
	f.inserted = map[*vecMockVectorIndex]int{}
	return &vecMockVectorIndexFactory{
		createFn: func(config *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
			idx := newVecMockVectorIndex()
			idx.insertFn = func(uint64, []float32) error {
				if f.insertErr != nil {
					return f.insertErr
				}
				f.inserted[idx]++
				return nil
			}
			f.created = append(f.created, idx)
			f.metrics = append(f.metrics, config.DistanceMetric)
			return idx, nil
		},
	}
}

// twoVectorScan returns two vectors on the first page and nothing after it.
func twoVectorScan(_ context.Context, _ string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
	if opts != nil && opts.Offset > 0 {
		return nil, nil
	}
	return []*interfaces.VectorValue{{ID: 1, Embedding: []float32{1, 2, 3}}, {ID: 2, Embedding: []float32{4, 5, 6}}}, nil
}

// requireRecoveredIndex asserts the namespace has no cached index, then that a
// later ensureIndex against a healthy store builds and caches the full index.
func requireRecoveredIndex(t *testing.T, svc *vectorService, storage *vecMockStorage, f *countingIndexFactory, ns string) {
	t.Helper()
	svc.indexMu.RLock()
	_, cached := svc.indexes[vectorIndexKey("", ns)]
	svc.indexMu.RUnlock()
	require.False(t, cached, "a failed load must publish no index for %s", ns)

	f.insertErr = nil
	storage.scanNamespaceFn = twoVectorScan
	setStoredVectorCount(storage, ns, 3, 2)
	idx, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", ns)
	require.NoError(t, err)
	got, ok := idx.(*vecMockVectorIndex)
	require.True(t, ok)
	assert.Equal(t, 2, f.inserted[got], "the rebuilt index must hold every stored vector")
	svc.indexMu.RLock()
	assert.Same(t, idx, svc.indexes[vectorIndexKey("", ns)])
	svc.indexMu.RUnlock()
}

func TestEnsureIndex_ScanErrorPublishesNoIndex(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()
	// The namespace holds more than one page, so the load reads a second.
	setStoredVectorCount(storage, "test-ns", 3, 2*indexPassPageSize)
	f := &countingIndexFactory{}
	svc.indexFactory = f.factory()
	// The first page loads, the second page fails: a partial index.
	storage.scanNamespaceFn = func(ctx context.Context, ns string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		if opts != nil && opts.Offset > 0 {
			return nil, errors.New("scan failed")
		}
		page := make([]*interfaces.VectorValue, opts.Limit)
		for i := range page {
			page[i] = &interfaces.VectorValue{ID: uint64(i + 1), Embedding: []float32{1, 2, 3}}
		}
		return page, nil
	}

	_, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "test-ns")
	require.Error(t, err)
	requireRecoveredIndex(t, svc, storage, f, "test-ns")
}

func TestEnsureIndex_InsertErrorPublishesNoIndex(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	svc.indexMu.Lock()
	delete(svc.indexes, vectorIndexKey("", "test-ns"))
	svc.indexMu.Unlock()
	storage.getNamespaceInfoFn = func(_ context.Context, _ string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: "test-ns", Dimension: 3}, nil
	}
	f := &countingIndexFactory{insertErr: errors.New("insert failed")}
	svc.indexFactory = f.factory()
	storage.scanNamespaceFn = twoVectorScan

	_, err := svc.ensureIndex(tenantctx.WithSystem(context.Background()), "", "test-ns")
	require.Error(t, err)
	requireRecoveredIndex(t, svc, storage, f, "test-ns")
}

func TestLoadNamespaces_LoadErrorPublishesNoIndex(t *testing.T) {
	storage := newVecMockStorage()
	storage.listNamespacesFn = func(_ context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		return []interfaces.VectorNamespaceInfo{{Name: "ns-a", Dimension: 3}}, nil
	}
	storage.getNamespaceInfoFn = func(_ context.Context, _ string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: "ns-a", Dimension: 3}, nil
	}
	storage.scanNamespaceFn = func(context.Context, string, *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return nil, errors.New("scan failed")
	}
	f := &countingIndexFactory{}

	svc, err := NewVectorService(storage, newVecTestLogger(), WithVectorIndexFactory(f.factory()))
	require.NoError(t, err)
	requireRecoveredIndex(t, svc.(*vectorService), storage, f, "ns-a")
}

func TestPerformIndexRebuild_PublishesIndexWithNamespaceMetric(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.getNamespaceInfoFn = func(_ context.Context, _ string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: "test-ns", Dimension: 3, DistanceMetric: "COSINE"}, nil
	}
	storage.scanNamespaceFn = twoVectorScan
	f := &countingIndexFactory{}
	svc.indexFactory = f.factory()
	job := &RebuildJobState{JobID: "jm", Namespace: "test-ns", InProgress: true, TotalVectors: 2, StartedAt: time.Now(), DistanceMetric: "COSINE"}
	svc.jobMu.Lock()
	svc.rebuildJobs["jm"] = job
	svc.jobMu.Unlock()

	require.NoError(t, svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "jm", "test-ns", nil))
	require.Equal(t, []string{"cosine"}, f.metrics)
	svc.indexMu.RLock()
	assert.Same(t, f.created[0], svc.indexes[vectorIndexKey("", "test-ns")])
	svc.indexMu.RUnlock()
}

func TestPerformIndexRebuild_UsesNamespaceMetric(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.scanNamespaceFn = func(_ context.Context, _ string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		if opts.Offset > 0 {
			return nil, nil
		}
		return []*interfaces.VectorValue{{ID: 1, Embedding: []float32{1, 2, 3}}, {ID: 2, Embedding: []float32{4, 5, 6}}}, nil
	}
	var gotMetric string
	svc.indexFactory = &vecMockVectorIndexFactory{createFn: func(config *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
		gotMetric = config.DistanceMetric
		return newVecMockVectorIndex(), nil
	}}
	job := &RebuildJobState{JobID: "jm", Namespace: "test-ns", InProgress: true, TotalVectors: 2, StartedAt: time.Now(), DistanceMetric: "COSINE"}
	svc.jobMu.Lock()
	svc.rebuildJobs["jm"] = job
	svc.jobMu.Unlock()

	err := svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "jm", "test-ns", nil)
	require.NoError(t, err)
	assert.Equal(t, "cosine", gotMetric)
}

func TestVectorIndexDistanceMetric(t *testing.T) {
	tests := []struct {
		stored string
		want   string
	}{
		{"COSINE", "cosine"},
		{"cosine", "cosine"},
		{"DOT_PRODUCT", "dot_product"},
		{"dot_product", "dot_product"},
		{"MANHATTAN", "manhattan"},
		{"manhattan", "manhattan"},
		{"L2", "l2"},
		{"", "l2"},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, vectorIndexDistanceMetric(tt.stored), "stored=%q", tt.stored)
	}
}

func TestGetRebuildProgress_TenantNamespace(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	job := &RebuildJobState{JobID: "jt", Namespace: vectorTenantScopedNamespace("acme-corp", "test-ns"), Tenant: "acme-corp", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["jt"] = job
	svc.jobMu.Unlock()

	acme := tenantctx.WithTenant(context.Background(), "acme-corp")
	resp, err := svc.GetRebuildProgress(acme, &GetRebuildProgressRequest{Namespace: "test-ns"})
	require.NoError(t, err)
	assert.Equal(t, "jt", resp.JobID)
	assert.Equal(t, "test-ns", resp.Namespace)

	other := tenantctx.WithTenant(context.Background(), "other-co")
	_, err = svc.GetRebuildProgress(other, &GetRebuildProgressRequest{Namespace: "test-ns"})
	require.Error(t, err)
	_, err = svc.GetRebuildProgress(other, &GetRebuildProgressRequest{JobID: "jt"})
	require.Error(t, err)
}

// TestPerformIndexRebuild_PagesWithVectors proves the rebuild asks storage for
// the embeddings and advances the scan Offset page by page (#1868).
func TestPerformIndexRebuild_PagesWithVectors(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 2)
	const total = 2500
	var offsets []int
	storage.scanNamespaceFn = func(_ context.Context, _ string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		offsets = append(offsets, opts.Offset)
		var out []*interfaces.VectorValue
		for i := opts.Offset; i < total && len(out) < opts.Limit; i++ {
			v := &interfaces.VectorValue{ID: uint64(i + 1)}
			if opts.IncludeVectors {
				v.Embedding = []float32{float32(i), 1}
			}
			out = append(out, v)
		}
		return out, nil
	}
	idx := newVecMockVectorIndex()
	var inserted, empty int
	idx.insertFn = func(_ uint64, emb []float32) error {
		inserted++
		if len(emb) == 0 {
			empty++
		}
		return nil
	}
	svc.indexFactory = &vecMockVectorIndexFactory{createFn: func(*interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
		return idx, nil
	}}
	job := &RebuildJobState{JobID: "jp", Namespace: "test-ns", InProgress: true, TotalVectors: total, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["jp"] = job
	svc.jobMu.Unlock()

	require.NoError(t, svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "jp", "test-ns", nil))
	assert.Equal(t, []int{0, 1000, 2000}, offsets)
	assert.Equal(t, total, inserted)
	assert.Zero(t, empty, "the rebuild indexed vectors without their embeddings")
}

// TestGetCompactionProgress_TenantNamespace proves a caller sees only its own
// tenant's compaction operations, by namespace and by operation ID (#2055).
func TestGetCompactionProgress_TenantNamespace(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	job := &CompactionJobState{OperationID: "op1", Namespace: vectorTenantScopedNamespace("acme-corp", "test-ns"), Tenant: "acme-corp", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.compactionJobs["op1"] = job
	svc.jobMu.Unlock()

	acme := tenantctx.WithTenant(context.Background(), "acme-corp")
	resp, err := svc.GetCompactionProgress(acme, &GetCompactionProgressRequest{Namespace: "test-ns"})
	require.NoError(t, err)
	assert.Equal(t, "op1", resp.OperationID)
	assert.Equal(t, "test-ns", resp.Namespace)

	resp, err = svc.GetCompactionProgress(acme, &GetCompactionProgressRequest{OperationID: "op1"})
	require.NoError(t, err)
	assert.Equal(t, "test-ns", resp.Namespace)

	other := tenantctx.WithTenant(context.Background(), "other-co")
	_, err = svc.GetCompactionProgress(other, &GetCompactionProgressRequest{Namespace: "test-ns"})
	require.Error(t, err)
	_, err = svc.GetCompactionProgress(other, &GetCompactionProgressRequest{OperationID: "op1"})
	require.Error(t, err)
}

func TestGetRebuildProgress_JobOfAnotherNamespaceIsNotFound(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	job := &RebuildJobState{JobID: "jn", Namespace: vectorTenantScopedNamespace("acme-corp", "test-ns"), Tenant: "acme-corp", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["jn"] = job
	svc.jobMu.Unlock()

	acme := tenantctx.WithTenant(context.Background(), "acme-corp")
	_, err := svc.GetRebuildProgress(acme, &GetRebuildProgressRequest{JobID: "jn", Namespace: "other-ns"})
	require.Error(t, err, "a job of another namespace was returned")

	resp, err := svc.GetRebuildProgress(acme, &GetRebuildProgressRequest{JobID: "jn", Namespace: "test-ns"})
	require.NoError(t, err)
	assert.Equal(t, "jn", resp.JobID)
	assert.Equal(t, "test-ns", resp.Namespace)

	resp, err = svc.GetRebuildProgress(acme, &GetRebuildProgressRequest{JobID: "jn"})
	require.NoError(t, err)
	assert.Equal(t, "jn", resp.JobID)
	assert.Equal(t, "test-ns", resp.Namespace)
}

func TestGetCompactionProgress_OperationOfAnotherNamespaceIsNotFound(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	job := &CompactionJobState{OperationID: "on", Namespace: vectorTenantScopedNamespace("acme-corp", "test-ns"), Tenant: "acme-corp", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.compactionJobs["on"] = job
	svc.jobMu.Unlock()

	acme := tenantctx.WithTenant(context.Background(), "acme-corp")
	_, err := svc.GetCompactionProgress(acme, &GetCompactionProgressRequest{OperationID: "on", Namespace: "other-ns"})
	require.Error(t, err, "an operation of another namespace was returned")

	resp, err := svc.GetCompactionProgress(acme, &GetCompactionProgressRequest{OperationID: "on", Namespace: "test-ns"})
	require.NoError(t, err)
	assert.Equal(t, "on", resp.OperationID)
	assert.Equal(t, "test-ns", resp.Namespace)

	resp, err = svc.GetCompactionProgress(acme, &GetCompactionProgressRequest{OperationID: "on"})
	require.NoError(t, err)
	assert.Equal(t, "on", resp.OperationID)
	assert.Equal(t, "test-ns", resp.Namespace)
}

// vecFullScanStorage is a vecMockStorage that also reads a whole namespace in
// one call, as vectorFullScanner.
var _ vectorFullScanner = (*vecFullScanStorage)(nil)

type vecFullScanStorage struct {
	*vecMockStorage
	fullScans int
	fullOpts  *interfaces.VectorScanOptions
	total     int
}

func (s *vecFullScanStorage) ScanAllVectors(_ context.Context, _ string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
	s.fullScans++
	s.fullOpts = opts
	out := make([]*interfaces.VectorValue, 0, s.total)
	for i := 0; i < s.total; i++ {
		out = append(out, &interfaces.VectorValue{ID: uint64(i + 1), Embedding: []float32{float32(i), 1}})
	}
	return out, nil
}

// TestPerformIndexRebuild_UsesFullScanner checks a rebuild reads a storage
// that implements vectorFullScanner once, not page by page.
func TestPerformIndexRebuild_UsesFullScanner(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 2)
	const total = 2500
	var offsetScans int
	storage.scanNamespaceFn = func(context.Context, string, *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		offsetScans++
		return nil, nil
	}
	full := &vecFullScanStorage{vecMockStorage: storage, total: total}
	svc.storage = full

	idx := newVecMockVectorIndex()
	var inserted, empty int
	idx.insertFn = func(_ uint64, emb []float32) error {
		inserted++
		if len(emb) == 0 {
			empty++
		}
		return nil
	}
	svc.indexFactory = &vecMockVectorIndexFactory{createFn: func(*interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
		return idx, nil
	}}
	job := &RebuildJobState{JobID: "jf", Namespace: "test-ns", InProgress: true, TotalVectors: total, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["jf"] = job
	svc.jobMu.Unlock()

	require.NoError(t, svc.performIndexRebuild(tenantctx.WithSystem(context.Background()), "jf", "test-ns", nil))
	assert.Equal(t, 1, full.fullScans)
	require.NotNil(t, full.fullOpts)
	assert.True(t, full.fullOpts.IncludeVectors, "the rebuild needs the embeddings")
	assert.Zero(t, offsetScans, "the rebuild paged by offset over a full scanner")
	assert.Equal(t, total, inserted)
	assert.Zero(t, empty)
	job.mu.RLock()
	defer job.mu.RUnlock()
	assert.Equal(t, int64(total), int64(job.VectorsProcessed))
}

// vecBlockingFullScanStorage is a full scanner whose scan waits for release
// or for its context to end, so a test can cancel the request first.
type vecBlockingFullScanStorage struct {
	*vecMockStorage
	release chan struct{}
	total   int
}

func (s *vecBlockingFullScanStorage) ScanAllVectors(ctx context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
	select {
	case <-s.release:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]*interfaces.VectorValue, 0, s.total)
	for i := 0; i < s.total; i++ {
		out = append(out, &interfaces.VectorValue{ID: uint64(i + 1), Embedding: []float32{float32(i), 1}})
	}
	return out, nil
}

// An async rebuild must outlive the request that started it: net/http
// cancels the request context once the accepted response is written. On
// the code before the fix the job failed with context canceled.
func TestRebuildIndex_AsyncSurvivesRequestCancel(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 2)
	full := &vecBlockingFullScanStorage{vecMockStorage: storage, release: make(chan struct{}), total: 10}
	svc.storage = full
	idx := newVecMockVectorIndex()
	idx.insertFn = func(uint64, []float32) error { return nil }
	svc.indexFactory = &vecMockVectorIndexFactory{createFn: func(*interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
		return idx, nil
	}}

	ctx, cancel := context.WithCancel(tenantctx.WithSystem(context.Background()))
	resp, err := svc.RebuildIndex(ctx, &RebuildIndexRequest{Namespace: "test-ns", Async: true})
	require.NoError(t, err)
	require.Equal(t, "in_progress", resp.Status)
	cancel()
	close(full.release)

	svc.jobMu.Lock()
	job := svc.rebuildJobs[resp.JobID]
	svc.jobMu.Unlock()
	require.NotNil(t, job)
	require.Eventually(t, func() bool {
		job.mu.RLock()
		defer job.mu.RUnlock()
		return !job.InProgress
	}, 5*time.Second, 10*time.Millisecond)
	job.mu.RLock()
	defer job.mu.RUnlock()
	assert.Nil(t, job.Error)
	assert.Equal(t, int64(10), int64(job.VectorsProcessed))
}

// vecInvalidateRecorder records the namespaces the service invalidates.
type vecInvalidateRecorder struct {
	*vecMockStorage
	mu  sync.Mutex
	got []string
}

func (r *vecInvalidateRecorder) InvalidateScan(ns string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, ns)
}

// The service writes through the SDK client, so it must tell a storage that
// caches scans about each write.
func TestVectorService_WritesInvalidateScanSnapshots(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 2)
	rec := &vecInvalidateRecorder{vecMockStorage: storage}
	svc.storage = rec
	ctx := tenantctx.WithSystem(context.Background())

	_, err := svc.UpsertVector(ctx, &UpsertVectorRequest{Namespace: "test-ns", ID: 1, Vector: []float32{1, 2}})
	require.NoError(t, err)
	_, err = svc.BatchUpsert(ctx, &BatchUpsertRequest{
		Namespace: "test-ns",
		Vectors:   []*VectorData{{ID: 2, Vector: []float32{3, 4}}, {ID: 3, Vector: []float32{5, 6}}},
	})
	require.NoError(t, err)
	_, err = svc.DeleteVector(ctx, &DeleteVectorRequest{Namespace: "test-ns", ID: 1})
	require.NoError(t, err)
	_, err = svc.DeleteNamespace(ctx, &DeleteNamespaceRequest{Namespace: "test-ns"})
	require.NoError(t, err)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Equal(t, []string{"test-ns", "test-ns", "test-ns", "test-ns"}, rec.got)
}

// vecWriteTrackerRecorder records the begin and end of each SDK write the
// service reports, and each invalidation, in order.
type vecWriteTrackerRecorder struct {
	*vecMockStorage
	mu  sync.Mutex
	got []string
}

func (r *vecWriteTrackerRecorder) record(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, s)
}

func (r *vecWriteTrackerRecorder) BeginVectorWrite(ns string) func() {
	r.record("begin " + ns)
	return func() { r.record("end " + ns) }
}

func (r *vecWriteTrackerRecorder) InvalidateScan(ns string) { r.record("invalidate " + ns) }

// The service brackets each SDK-client write with BeginVectorWrite, so a
// full scan that overlaps the write is not accepted.
func TestVectorService_SDKWritesAreTracked(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 2)
	rec := &vecWriteTrackerRecorder{vecMockStorage: storage}
	svc.storage = rec
	ctx := tenantctx.WithSystem(context.Background())

	_, err := svc.UpsertVector(ctx, &UpsertVectorRequest{Namespace: "test-ns", ID: 1, Vector: []float32{1, 2}})
	require.NoError(t, err)
	_, err = svc.BatchUpsert(ctx, &BatchUpsertRequest{
		Namespace: "test-ns",
		Vectors:   []*VectorData{{ID: 2, Vector: []float32{3, 4}}, {ID: 3, Vector: []float32{5, 6}}},
	})
	require.NoError(t, err)
	_, err = svc.DeleteVector(ctx, &DeleteVectorRequest{Namespace: "test-ns", ID: 1})
	require.NoError(t, err)
	_, err = svc.DeleteNamespace(ctx, &DeleteNamespaceRequest{Namespace: "test-ns"})
	require.NoError(t, err)

	var want []string
	for i := 0; i < 4; i++ {
		want = append(want, "begin test-ns", "end test-ns", "invalidate test-ns")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Equal(t, want, rec.got)
}

// A system compaction of "tenant/acme-corp/docs" stores the same namespace
// as acme-corp's compaction of "docs"; only the recorded owner tells them
// apart, and each tenant sees only its own job.
func TestGetCompactionProgress_SystemNamespaceIsNotTenantJob(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "tenant/acme-corp/docs", 3)
	sys := tenantctx.WithSystem(context.Background())
	acme := tenantctx.WithTenant(context.Background(), "acme-corp")

	sysResp, err := svc.CompactNamespace(sys, &CompactNamespaceRequest{Namespace: "tenant/acme-corp/docs"})
	require.NoError(t, err)

	_, err = svc.GetCompactionProgress(acme, &GetCompactionProgressRequest{OperationID: sysResp.OperationID})
	require.Error(t, err)
	_, err = svc.GetCompactionProgress(acme, &GetCompactionProgressRequest{OperationID: sysResp.OperationID, Namespace: "docs"})
	require.Error(t, err)
	_, err = svc.GetCompactionProgress(acme, &GetCompactionProgressRequest{Namespace: "docs"})
	require.Error(t, err)

	resp, err := svc.GetCompactionProgress(sys, &GetCompactionProgressRequest{OperationID: sysResp.OperationID})
	require.NoError(t, err)
	assert.Equal(t, "tenant/acme-corp/docs", resp.Namespace)

	acmeResp, err := svc.CompactNamespace(acme, &CompactNamespaceRequest{Namespace: "docs"})
	require.NoError(t, err)

	resp, err = svc.GetCompactionProgress(acme, &GetCompactionProgressRequest{Namespace: "docs"})
	require.NoError(t, err)
	assert.Equal(t, acmeResp.OperationID, resp.OperationID)
	assert.Equal(t, "docs", resp.Namespace)

	_, err = svc.GetCompactionProgress(sys, &GetCompactionProgressRequest{OperationID: acmeResp.OperationID})
	require.Error(t, err)
	resp, err = svc.GetCompactionProgress(sys, &GetCompactionProgressRequest{Namespace: "tenant/acme-corp/docs"})
	require.NoError(t, err)
	assert.Equal(t, sysResp.OperationID, resp.OperationID)

	svc.jobMu.RLock()
	defer svc.jobMu.RUnlock()
	assert.Equal(t, "", svc.compactionJobs[sysResp.OperationID].Tenant)
	assert.Equal(t, "acme-corp", svc.compactionJobs[acmeResp.OperationID].Tenant)
}

// The rebuild counterpart: a system job on "tenant/acme-corp/docs" is not
// acme-corp's job on "docs", by ID or by namespace, nor the reverse.
func TestGetRebuildProgress_SystemNamespaceIsNotTenantJob(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 128)
	sys := tenantctx.WithSystem(context.Background())
	acme := tenantctx.WithTenant(context.Background(), "acme-corp")

	svc.jobMu.Lock()
	svc.rebuildJobs["sys"] = &RebuildJobState{JobID: "sys", Namespace: "tenant/acme-corp/docs", Tenant: "", InProgress: true, StartedAt: time.Now()}
	svc.jobMu.Unlock()

	_, err := svc.GetRebuildProgress(acme, &GetRebuildProgressRequest{JobID: "sys"})
	require.Error(t, err)
	_, err = svc.GetRebuildProgress(acme, &GetRebuildProgressRequest{JobID: "sys", Namespace: "docs"})
	require.Error(t, err)
	_, err = svc.GetRebuildProgress(acme, &GetRebuildProgressRequest{Namespace: "docs"})
	require.Error(t, err)
	_, err = svc.GetRebuildProgress(sys, &GetRebuildProgressRequest{JobID: "sys"})
	require.NoError(t, err)

	svc.jobMu.Lock()
	svc.rebuildJobs["acme"] = &RebuildJobState{JobID: "acme", Namespace: "tenant/acme-corp/docs", Tenant: "acme-corp", InProgress: true, StartedAt: time.Now().Add(time.Second)}
	svc.jobMu.Unlock()

	resp, err := svc.GetRebuildProgress(acme, &GetRebuildProgressRequest{Namespace: "docs"})
	require.NoError(t, err)
	assert.Equal(t, "acme", resp.JobID)
	_, err = svc.GetRebuildProgress(sys, &GetRebuildProgressRequest{JobID: "acme"})
	require.Error(t, err)
	resp, err = svc.GetRebuildProgress(sys, &GetRebuildProgressRequest{Namespace: "tenant/acme-corp/docs"})
	require.NoError(t, err)
	assert.Equal(t, "sys", resp.JobID, "the newer acme job is not the system's")
}

func TestRebuildIndex_RecordsOwningTenant(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "tenant/acme-corp/test-ns", 3)
	storage.scanNamespaceFn = func(_ context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return nil, nil
	}
	resp, err := svc.RebuildIndex(tenantctx.WithTenant(context.Background(), "acme-corp"), &RebuildIndexRequest{Namespace: "test-ns", Async: false})
	require.NoError(t, err)

	svc.jobMu.RLock()
	defer svc.jobMu.RUnlock()
	require.Contains(t, svc.rebuildJobs, resp.JobID)
	assert.Equal(t, "acme-corp", svc.rebuildJobs[resp.JobID].Tenant)
}

// TestVectorIndexKey_SystemAndTenantNamespacesStayApart covers the system
// tenant's namespace "tenant/acme/docs" and tenant acme's "docs": both scope
// to the same string, but each keeps its own in-memory index, and a rebuild of
// one does not publish into the other.
func TestVectorIndexKey_SystemAndTenantNamespacesStayApart(t *testing.T) {
	const scoped = "tenant/acme/docs"
	require.Equal(t, scoped, vectorTenantScopedNamespace("acme", "docs"))
	assert.NotEqual(t, vectorIndexKey("", scoped), vectorIndexKey("acme", scoped))

	svc, storage, _, sysIndex := newVecSvcWithSDK(t, scoped, 3)
	sysIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 1, Distance: 0.1}}, nil
	}
	acmeIndex := newVecMockVectorIndex()
	acmeIndex.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 2, Distance: 0.1}}, nil
	}
	svc.indexMu.Lock()
	svc.indexes[vectorIndexKey("acme", scoped)] = acmeIndex
	svc.indexMu.Unlock()

	searchIDs := func(ctx context.Context, ns string) []uint64 {
		t.Helper()
		resp, err := svc.SearchSimilar(ctx, &SearchSimilarRequest{Namespace: ns, QueryVector: []float32{1, 2, 3}, K: 3})
		require.NoError(t, err)
		ids := make([]uint64, 0, len(resp.Results))
		for _, r := range resp.Results {
			ids = append(ids, r.ID)
		}
		return ids
	}
	sysCtx := tenantctx.WithSystem(context.Background())
	acmeCtx := tenantctx.WithTenant(context.Background(), "acme")
	assert.Equal(t, []uint64{1}, searchIDs(sysCtx, scoped))
	assert.Equal(t, []uint64{2}, searchIDs(acmeCtx, "docs"))

	// Rebuild tenant acme's "docs"; the system namespace keeps its index.
	storage.scanNamespaceFn = func(_ context.Context, _ string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		if opts != nil && opts.Offset > 0 {
			return nil, nil
		}
		return []*interfaces.VectorValue{{ID: 3, Embedding: []float32{1, 2, 3}}}, nil
	}
	rebuilt := newVecMockVectorIndex()
	rebuilt.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 3, Distance: 0.1}}, nil
	}
	svc.indexFactory = &vecMockVectorIndexFactory{createFn: func(_ *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
		return rebuilt, nil
	}}
	job := &RebuildJobState{JobID: "jk", Namespace: scoped, Tenant: "acme", InProgress: true, TotalVectors: 1, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["jk"] = job
	svc.jobMu.Unlock()
	require.NoError(t, svc.performIndexRebuild(acmeCtx, "jk", scoped, nil))

	assert.Equal(t, []uint64{1}, searchIDs(sysCtx, scoped))
	assert.Equal(t, []uint64{3}, searchIDs(acmeCtx, "docs"))
	svc.indexMu.RLock()
	defer svc.indexMu.RUnlock()
	assert.Same(t, sysIndex, svc.indexes[vectorIndexKey("", scoped)])
	assert.Same(t, rebuilt, svc.indexes[vectorIndexKey("acme", scoped)])
}

// mapVectorIndex is a VectorIndex over a map: Search returns every held ID in
// ascending order. insertHook, when set, runs before each Insert and may
// reject it.
type mapVectorIndex struct {
	mu         sync.Mutex
	ids        map[uint64][]float32
	insertHook func(id uint64) error
	deleteHook func(id uint64) error
}

func newMapVectorIndex() *mapVectorIndex {
	return &mapVectorIndex{ids: make(map[uint64][]float32)}
}

func (m *mapVectorIndex) Insert(id uint64, vec []float32) error {
	if m.insertHook != nil {
		if err := m.insertHook(id); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ids[id] = vec
	return nil
}

func (m *mapVectorIndex) Delete(id uint64) error {
	if m.deleteHook != nil {
		if err := m.deleteHook(id); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.ids[id]; !ok {
		return errors.New("not found")
	}
	delete(m.ids, id)
	return nil
}

func (m *mapVectorIndex) Search(_ []float32, k int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]uint64, 0, len(m.ids))
	for id := range m.ids {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]*interfaces.SearchResult, 0, len(ids))
	for _, id := range ids {
		if len(out) == k {
			break
		}
		out = append(out, &interfaces.SearchResult{ID: id, Distance: 0.1})
	}
	return out, nil
}

func (m *mapVectorIndex) Count() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return int64(len(m.ids))
}
func (m *mapVectorIndex) GetStats() *interfaces.IndexStats {
	return &interfaces.IndexStats{NodeCount: m.Count()}
}
func (m *mapVectorIndex) IndexType() interfaces.IndexType { return interfaces.IndexTypeHNSW }
func (m *mapVectorIndex) Train(_ [][]float32) error       { return nil }
func (m *mapVectorIndex) IsTrained() bool                 { return true }
func (m *mapVectorIndex) Close() error                    { return nil }

func TestPerformIndexRebuild_WriteDuringRebuildIsKept(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	storage.scanNamespaceFn = func(_ context.Context, _ string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		if opts != nil && opts.Offset > 0 {
			return nil, nil
		}
		return []*interfaces.VectorValue{{ID: 1, Embedding: []float32{1, 2, 3}}, {ID: 2, Embedding: []float32{4, 5, 6}}}, nil
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	replacement := newMapVectorIndex()
	replacement.insertHook = func(uint64) error {
		once.Do(func() {
			close(started)
			<-release
		})
		return nil
	}
	svc.indexFactory = &vecMockVectorIndexFactory{createFn: func(_ *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
		return replacement, nil
	}}
	job := &RebuildJobState{JobID: "jw", Namespace: "test-ns", InProgress: true, TotalVectors: 2, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["jw"] = job
	svc.jobMu.Unlock()

	ctx := tenantctx.WithSystem(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.performIndexRebuild(ctx, "jw", "test-ns", nil) }()
	<-started

	_, err := svc.UpsertVector(ctx, &UpsertVectorRequest{Namespace: "test-ns", ID: 3, Vector: []float32{7, 8, 9}})
	require.NoError(t, err)
	_, err = svc.DeleteVector(ctx, &DeleteVectorRequest{Namespace: "test-ns", ID: 2})
	require.NoError(t, err)
	close(release)
	require.NoError(t, <-done)

	resp, err := svc.SearchSimilar(ctx, &SearchSimilarRequest{Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 10})
	require.NoError(t, err)
	ids := make([]uint64, 0, len(resp.Results))
	for _, r := range resp.Results {
		ids = append(ids, r.ID)
	}
	assert.Equal(t, []uint64{1, 3}, ids)
	svc.indexMu.RLock()
	defer svc.indexMu.RUnlock()
	assert.Empty(t, svc.rebuildLogs, "the rebuild deregisters its log")
}

// TestVectorRebuildLog_ReplayReplacesHeldID pins that replaying a logged
// upsert of an ID the new index already holds (the scan read it too) replaces
// it, against an index that rejects a duplicate insert as HNSW does.
func TestVectorRebuildLog_ReplayReplacesHeldID(t *testing.T) {
	idx := newMapVectorIndex()
	idx.insertHook = func(id uint64) error {
		idx.mu.Lock()
		defer idx.mu.Unlock()
		if _, ok := idx.ids[id]; ok {
			return errors.New("duplicate node ID")
		}
		return nil
	}
	require.NoError(t, idx.Insert(7, []float32{1, 2, 3}))

	l := &vectorRebuildLog{}
	l.add(vectorIndexOp{id: 7, embedding: []float32{4, 5, 6}})
	n, err := l.replayFrom(idx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, []float32{4, 5, 6}, idx.ids[7])
}

// A replayed delete that fails for an ID the replacement index holds fails
// the replay; one for an ID it never held still replays.
func TestVectorRebuildLog_FailedDeleteOfHeldIDFailsReplay(t *testing.T) {
	idx := newMapVectorIndex()
	idx.deleteHook = func(id uint64) error {
		if id == 7 {
			return errors.New("delete failed")
		}
		return nil
	}
	require.NoError(t, idx.Insert(7, []float32{1, 2, 3}))

	l := &vectorRebuildLog{}
	l.markHeld(7)
	l.add(vectorIndexOp{id: 8, delete: true})
	l.add(vectorIndexOp{id: 7, delete: true})
	n, err := l.replayFrom(idx)
	require.Error(t, err)
	assert.Equal(t, 1, n)
}

// A delete of an ID that follows an upsert of it must reach the rebuild log
// after the upsert, or a rebuild brings back the deleted vector.
func TestVectorRebuild_DeleteAfterUpsertOfSameIDStaysDeleted(t *testing.T) {
	svc, _, vt, _ := newVecSvcWithSDK(t, "test-ns", 3)
	key := vectorIndexKey("", "test-ns")
	live := newMapVectorIndex()
	svc.indexes[key] = live

	committed := make(chan struct{})
	release := make(chan struct{})
	vt.upsertVectorFn = func(_ context.Context, req *qrdbtransport.UpsertVectorRequest) (*qrdbtransport.UpsertVectorResponse, error) {
		close(committed)
		<-release
		return &qrdbtransport.UpsertVectorResponse{Success: true}, nil
	}

	rebuildLog := svc.beginRebuildLog(key)
	ctx := tenantctx.WithSystem(context.Background())
	upsertDone := make(chan error, 1)
	go func() {
		_, err := svc.UpsertVector(ctx, &UpsertVectorRequest{Namespace: "test-ns", ID: 7, Vector: []float32{1, 2, 3}})
		upsertDone <- err
	}()
	<-committed
	deleteDone := make(chan error, 1)
	go func() {
		_, err := svc.DeleteVector(ctx, &DeleteVectorRequest{Namespace: "test-ns", ID: 7})
		deleteDone <- err
	}()
	time.Sleep(100 * time.Millisecond)
	close(release)
	require.NoError(t, <-upsertDone)
	require.NoError(t, <-deleteDone)

	replacement := newMapVectorIndex()
	require.NoError(t, replacement.Insert(7, []float32{9, 9, 9}))
	_, err := rebuildLog.replayFrom(replacement)
	require.NoError(t, err)
	_, held := replacement.ids[7]
	assert.False(t, held, "the replay brought back a deleted vector")
	_, held = live.ids[7]
	assert.False(t, held, "the live index serves a deleted vector")
}

// TestWriteIndex_UpsertOfExistingIDReplacesEmbedding: an index that refuses a
// duplicate Insert, as HNSW does, still ends with the new embedding after a
// live upsert of an ID it already holds.
func TestWriteIndex_UpsertOfExistingIDReplacesEmbedding(t *testing.T) {
	svc, _, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	key := vectorIndexKey("", "test-ns")
	live := newMapVectorIndex()
	require.NoError(t, live.Insert(7, []float32{1, 1, 1}))
	live.insertHook = func(id uint64) error {
		if _, held := live.ids[id]; held {
			return errors.New("duplicate id")
		}
		return nil
	}
	svc.indexes[key] = live

	err := svc.writeIndex(key, nil, vectorIndexOp{id: 7, embedding: []float32{2, 2, 2}})
	require.NoError(t, err)
	assert.Equal(t, []float32{2, 2, 2}, live.ids[7])
}

// vecWriteTrackingStorage counts the writes the service itself tracks.
type vecWriteTrackingStorage struct {
	*vecMockStorage
	begins int
}

func (s *vecWriteTrackingStorage) BeginVectorWrite(string) func() {
	s.begins++
	return func() {}
}

// TestBatchDeleteVectors_StoragePathDoesNotTrackWriteInService: the storage
// adapter tracks its own batch delete, so the service must not track it
// again (a rebuild pause between the two would deadlock them).
func TestBatchDeleteVectors_StoragePathDoesNotTrackWriteInService(t *testing.T) {
	svc, storage, _, _ := newVecSvcWithSDK(t, "test-ns", 3)
	var deleted []uint64
	storage.batchDeleteVectorsFn = func(_ context.Context, _ string, ids []uint64) error {
		deleted = append(deleted, ids...)
		return nil
	}
	tracking := &vecWriteTrackingStorage{vecMockStorage: storage}
	svc.storage = tracking

	resp, err := svc.BatchDeleteVectors(tenantctx.WithSystem(context.Background()),
		&BatchDeleteVectorsRequest{Namespace: "test-ns", IDs: []uint64{1, 2}})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Equal(t, []uint64{1, 2}, deleted)
	assert.Equal(t, 0, tracking.begins, "the service tracked a write the adapter tracks")
}

func TestPerformIndexRebuild_InsertErrorKeepsOldIndex(t *testing.T) {
	const scoped = "tenant/acme/docs"
	svc, storage, _, oldIndex := newVecSvcWithSDK(t, scoped, 3)
	storage.scanNamespaceFn = func(_ context.Context, _ string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		if opts != nil && opts.Offset > 0 {
			return nil, nil
		}
		return []*interfaces.VectorValue{{ID: 1, Embedding: []float32{1, 2, 3}}, {ID: 2, Embedding: []float32{4, 5, 6}}, {ID: 3, Embedding: []float32{7, 8, 9}}}, nil
	}
	replacement := newMapVectorIndex()
	replacement.insertHook = func(id uint64) error {
		if id == 2 {
			return errors.New("dimension mismatch")
		}
		return nil
	}
	svc.indexFactory = &vecMockVectorIndexFactory{createFn: func(_ *interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
		return replacement, nil
	}}
	job := &RebuildJobState{JobID: "je", Namespace: scoped, Tenant: "acme", InProgress: true, TotalVectors: 3, StartedAt: time.Now()}
	svc.jobMu.Lock()
	svc.rebuildJobs["je"] = job
	svc.jobMu.Unlock()

	acmeCtx := tenantctx.WithTenant(context.Background(), "acme")
	err := svc.performIndexRebuild(acmeCtx, "je", scoped, nil)
	require.Error(t, err)
	var qbErr *qbErrors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, qbErrors.ErrInternal, qbErr.Code)
	assert.Equal(t, "vector.performIndexRebuild", qbErr.Op)

	progress, err := svc.GetRebuildProgress(acmeCtx, &GetRebuildProgressRequest{JobID: "je"})
	require.NoError(t, err)
	assert.Equal(t, "failed", progress.Status)
	assert.Equal(t, uint64(1), progress.VectorsProcessed, "only the inserted vector counts")

	svc.indexMu.RLock()
	defer svc.indexMu.RUnlock()
	assert.Same(t, oldIndex, svc.indexes[vectorIndexKey("acme", scoped)])
}

func TestGetRebuildProgress_FailedJobHidesCause(t *testing.T) {
	const scoped = "tenant/acme/docs"
	svc, _, _, _ := newVecSvcWithSDK(t, scoped, 3)
	now := time.Now()
	job := &RebuildJobState{JobID: "jf", Namespace: scoped, Tenant: "acme", StartedAt: now, CompletedAt: &now, Error: errors.New("/var/secret/path: io error")}
	svc.jobMu.Lock()
	svc.rebuildJobs["jf"] = job
	svc.jobMu.Unlock()

	progress, err := svc.GetRebuildProgress(tenantctx.WithTenant(context.Background(), "acme"), &GetRebuildProgressRequest{JobID: "jf"})
	require.NoError(t, err)
	assert.Equal(t, "failed", progress.Status)
	assert.Equal(t, "index rebuild failed", progress.Error)
}
