package service

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	schedulerstorage "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/storage/quicbaas"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const historyTenant = "tenant-a"

// adapterWithHistory returns an adapter over real storage, a job of
// historyTenant with the executions 1 to count, and their IDs in the order
// the storage gives them.
func adapterWithHistory(t *testing.T, count uint64) (*SchedulerAdapter, uint64, []uint64) {
	t.Helper()
	ctx := context.Background()
	storage := schedulerstorage.NewStorage(kvstore.NewMemory())
	engine := scheduler.New(rotationSchedulerConfig(), storage)
	require.NoError(t, engine.Start(ctx))
	t.Cleanup(func() { _ = engine.Stop(ctx) })

	job := &scheduler.Job{
		Name:           "job-with-history",
		OwnerType:      scheduler.OwnerTypeTenant,
		OwnerID:        historyTenant,
		TargetTenantID: historyTenant,
		Type:           scheduler.JobTypeOneShot,
		ExecuteAt:      time.Now().Add(time.Hour),
		Handler:        "noop",
	}
	require.NoError(t, engine.ScheduleJob(ctx, job))
	for id := uint64(1); id <= count; id++ {
		require.NoError(t, storage.SaveExecution(ctx, &scheduler.JobExecution{
			ID: id, JobID: job.ID, TenantID: historyTenant, Status: scheduler.JobStatusCompleted,
		}))
	}

	stored, err := storage.GetExecutions(ctx, job.ID, historyTenant, math.MaxInt)
	require.NoError(t, err)
	order := make([]uint64, 0, len(stored))
	for _, exec := range stored {
		order = append(order, exec.ID)
	}
	require.Len(t, order, int(count))
	return NewSchedulerAdapter(engine), job.ID, order
}

// TestSchedulerAdapter_GetJobHistory_Pages: following the cursor reads every
// execution once, in the order the storage gives them.
func TestSchedulerAdapter_GetJobHistory_Pages(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), historyTenant)
	for _, tc := range []struct {
		name  string
		limit int
		pages []int
	}{
		{"three pages, the last one short", 5, []int{5, 5, 2}},
		{"three full pages, then an empty one", 4, []int{4, 4, 4, 0}},
		{"one execution a page", 1, []int{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter, jobID, order := adapterWithHistory(t, 12)
			require.Equal(t, []uint64{1, 10, 11, 12, 2, 3, 4, 5, 6, 7, 8, 9}, order, "keys are in text order")

			var (
				got    []uint64
				cursor string
			)
			for i, want := range tc.pages {
				resp, err := adapter.GetJobHistory(ctx, &GetSchedulerJobHistoryRequest{
					JobID: jobID, Limit: tc.limit, Cursor: cursor,
				})
				require.NoError(t, err)
				require.Len(t, resp.Executions, want, "page %d", i+1)
				for _, exec := range resp.Executions {
					got = append(got, exec.ID)
				}
				last := i == len(tc.pages)-1
				assert.Equal(t, !last, resp.HasMore, "page %d", i+1)
				assert.Equal(t, !last, resp.NextCursor != "", "page %d", i+1)
				cursor = resp.NextCursor
			}
			assert.Equal(t, order, got)
		})
	}
}

// TestSchedulerAdapter_GetJobHistory_LargestLimit: a later page takes the
// largest limit there is.
func TestSchedulerAdapter_GetJobHistory_LargestLimit(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), historyTenant)
	adapter, jobID, order := adapterWithHistory(t, 3)

	first, err := adapter.GetJobHistory(ctx, &GetSchedulerJobHistoryRequest{JobID: jobID, Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, "1", first.NextCursor, "the cursor is the last execution ID in decimal")

	rest, err := adapter.GetJobHistory(ctx, &GetSchedulerJobHistoryRequest{
		JobID: jobID, Limit: math.MaxInt, Cursor: first.NextCursor,
	})
	require.NoError(t, err)
	require.Len(t, rest.Executions, 2)
	assert.Equal(t, order[1], rest.Executions[0].ID)
	assert.Equal(t, order[2], rest.Executions[1].ID)
	assert.False(t, rest.HasMore)
}

// TestSchedulerAdapter_GetJobHistory_InvalidCursor: a cursor that is not an
// execution ID, or that names no execution of the job, is an invalid argument.
func TestSchedulerAdapter_GetJobHistory_InvalidCursor(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), historyTenant)
	adapter, jobID, _ := adapterWithHistory(t, 3)

	for name, cursor := range map[string]string{
		"text":              "next",
		"negative":          "-1",
		"too large":         "18446744073709551616",
		"control byte":      "\x01",
		"no such execution": "99",
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := adapter.GetJobHistory(ctx, &GetSchedulerJobHistoryRequest{
				JobID: jobID, Limit: 2, Cursor: cursor,
			})
			assert.Nil(t, resp)
			var qb *errors.QBError
			require.ErrorAs(t, err, &qb)
			assert.Equal(t, errors.ErrInvalidInput, qb.Code)
		})
	}
}
