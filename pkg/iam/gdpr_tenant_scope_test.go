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

package iam

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// gdprByIDFixture is one tenant1 export and one tenant1 deletion, filed
// straight on the manager's storage and the manager.
type gdprByIDFixture struct {
	manager  *GDPRManager
	audit    *MockGDPRAuditLogger
	export   *DataExportRequest
	deletion *DataDeletionRequest
}

func newGDPRByIDFixture(t *testing.T) gdprByIDFixture {
	t.Helper()
	manager, audit := createTestGDPRManager(t)
	export, err := manager.deps.DataExportStorage.CreateExportRequest(context.Background(), CreateDataExportOptions{
		UserID:      21,
		TenantID:    "tenant1",
		RequestedBy: 21,
		Format:      DataExportFormatJSON,
	})
	require.NoError(t, err)
	deletion, err := manager.RequestDeletion(context.Background(), "tenant1", 22, 22, "test", nil, nil, 30)
	require.NoError(t, err)
	audit.Clear()
	return gdprByIDFixture{manager: manager, audit: audit, export: export, deletion: deletion}
}

func (f gdprByIDFixture) storedExport(t *testing.T) *DataExportRequest {
	t.Helper()
	r, err := f.manager.deps.DataExportStorage.GetExportRequest(context.Background(), f.export.ID)
	require.NoError(t, err)
	return r
}

func (f gdprByIDFixture) storedDeletion(t *testing.T) *DataDeletionRequest {
	t.Helper()
	r, err := f.manager.deps.DeletionStorage.GetDeletionRequest(context.Background(), f.deletion.ID)
	require.NoError(t, err)
	return r
}

// gdprByIDVerb calls one by-ID verb with id and returns the record it read
// (nil for the cancel) and its error.
type gdprByIDVerb func(ctx context.Context, m *GDPRManager, id string) (any, error)

func gdprByIDVerbs() map[string]gdprByIDVerb {
	return map[string]gdprByIDVerb{
		"GetExportStatus": func(ctx context.Context, m *GDPRManager, id string) (any, error) {
			r, err := m.GetExportStatus(ctx, id)
			if r == nil {
				return nil, err
			}
			return r, err
		},
		"CancelDeletion": func(ctx context.Context, m *GDPRManager, id string) (any, error) {
			return nil, m.CancelDeletion(ctx, id, "canceller")
		},
		"GetDeletionStatus": func(ctx context.Context, m *GDPRManager, id string) (any, error) {
			r, err := m.GetDeletionStatus(ctx, id)
			if r == nil {
				return nil, err
			}
			return r, err
		},
	}
}

func (f gdprByIDFixture) idFor(verb string) string {
	if verb == "GetExportStatus" {
		return f.export.ID
	}
	return f.deletion.ID
}

func TestGDPRByID_OtherTenantNotFound(t *testing.T) {
	callers := map[string]context.Context{
		"tenant2": tenantCtx("tenant2"),
		"system":  tenantctx.WithSystem(context.Background()),
	}
	for name, call := range gdprByIDVerbs() {
		t.Run(name, func(t *testing.T) {
			for who, ctx := range callers {
				t.Run(who, func(t *testing.T) {
					f := newGDPRByIDFixture(t)
					beforeExport, beforeDeletion := f.storedExport(t), f.storedDeletion(t)

					_, unknownErr := call(tenantCtx("tenant1"), f.manager, "nonexistent")
					require.Error(t, unknownErr)

					rec, err := call(ctx, f.manager, f.idFor(name))
					require.Error(t, err)
					assert.Equal(t, dberrors.ErrNotFound, dberrors.Code(err))
					assert.Equal(t, unknownErr.Error(), err.Error())
					assert.Nil(t, rec)

					assert.Equal(t, beforeExport, f.storedExport(t))
					assert.Equal(t, beforeDeletion, f.storedDeletion(t))
					assert.Empty(t, f.audit.GetEvents(), "a refused call writes no audit event")
				})
			}
		})
	}
}

func TestGDPRByID_NoTenantRefused(t *testing.T) {
	for name, call := range gdprByIDVerbs() {
		t.Run(name, func(t *testing.T) {
			f := newGDPRByIDFixture(t)
			beforeExport, beforeDeletion := f.storedExport(t), f.storedDeletion(t)

			rec, err := call(context.Background(), f.manager, f.idFor(name))
			requireForbidden(t, err)
			assert.Nil(t, rec)

			assert.Equal(t, beforeExport, f.storedExport(t))
			assert.Equal(t, beforeDeletion, f.storedDeletion(t))
		})
	}
}

func TestGDPRByID_OwnTenantSucceeds(t *testing.T) {
	f := newGDPRByIDFixture(t)
	ctx := tenantCtx("tenant1")

	export, err := f.manager.GetExportStatus(ctx, f.export.ID)
	require.NoError(t, err)
	assert.Equal(t, f.export.ID, export.ID)

	deletion, err := f.manager.GetDeletionStatus(ctx, f.deletion.ID)
	require.NoError(t, err)
	assert.Equal(t, f.deletion.ID, deletion.ID)
	assert.Equal(t, DeletionStatusPending, deletion.Status)

	require.NoError(t, f.manager.CancelDeletion(ctx, f.deletion.ID, "canceller"))
	assert.Equal(t, DeletionStatusCancelled, f.storedDeletion(t).Status)
}

type countingExportStorage struct {
	DataExportStorage
	gets atomic.Int64
}

func (s *countingExportStorage) GetExportRequest(ctx context.Context, id string) (*DataExportRequest, error) {
	s.gets.Add(1)
	return s.DataExportStorage.GetExportRequest(ctx, id)
}

type countingDeletionStorage struct {
	DeletionStorage
	gets atomic.Int64
}

func (s *countingDeletionStorage) GetDeletionRequest(ctx context.Context, id string) (*DataDeletionRequest, error) {
	s.gets.Add(1)
	return s.DeletionStorage.GetDeletionRequest(ctx, id)
}

func TestGDPRByID_EncodedTenantIsNotRead(t *testing.T) {
	ids := map[string]struct {
		id    string
		reads int64
	}{
		"other tenant prefix": {id: encodeTenantID("tenant1", "x"), reads: 0},
		"no tenant prefix":    {id: "x", reads: 1},
	}
	for name, call := range gdprByIDVerbs() {
		t.Run(name, func(t *testing.T) {
			for label, tc := range ids {
				t.Run(label, func(t *testing.T) {
					manager, _ := createTestGDPRManager(t)
					exports := &countingExportStorage{DataExportStorage: manager.deps.DataExportStorage}
					deletions := &countingDeletionStorage{DeletionStorage: manager.deps.DeletionStorage}
					manager.deps.DataExportStorage = exports
					manager.deps.DeletionStorage = deletions

					_, err := call(tenantCtx("tenant2"), manager, tc.id)
					require.Error(t, err)
					assert.Equal(t, dberrors.ErrNotFound, dberrors.Code(err))
					assert.Equal(t, tc.reads, exports.gets.Load()+deletions.gets.Load())
				})
			}
		})
	}
}
