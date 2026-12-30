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

package grpc

import (
	"context"
	stderrors "errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	schedulerstorage "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/storage/quicbaas"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// A scheduler error answers by its type, whether it is returned by value, as
// the engine does, or by pointer, and whether or not it is wrapped.
func TestConvertSchedulerError_ValueAndPointer(t *testing.T) {
	tests := []struct {
		name    string
		value   error
		pointer error
		code    codes.Code
	}{
		{
			name:    "JobNotFoundError",
			value:   scheduler.JobNotFoundError{JobID: 7},
			pointer: &scheduler.JobNotFoundError{JobID: 7},
			code:    codes.NotFound,
		},
		{
			name:    "JobAlreadyExistsError",
			value:   scheduler.JobAlreadyExistsError{JobID: 7, Name: "nightly"},
			pointer: &scheduler.JobAlreadyExistsError{JobID: 7, Name: "nightly"},
			code:    codes.AlreadyExists,
		},
		{
			name:    "InvalidJobError",
			value:   scheduler.InvalidJobError{Field: "name", Message: "required"},
			pointer: &scheduler.InvalidJobError{Field: "name", Message: "required"},
			code:    codes.InvalidArgument,
		},
		{
			name:    "InvalidScheduleError",
			value:   scheduler.InvalidScheduleError{Schedule: "bad", Cause: stderrors.New("parse")},
			pointer: &scheduler.InvalidScheduleError{Schedule: "bad", Cause: stderrors.New("parse")},
			code:    codes.InvalidArgument,
		},
		{
			name:    "HandlerNotFoundError",
			value:   scheduler.HandlerNotFoundError{Handler: "missing"},
			pointer: &scheduler.HandlerNotFoundError{Handler: "missing"},
			code:    codes.NotFound,
		},
		{
			name:    "JobTimeoutError",
			value:   scheduler.JobTimeoutError{JobID: 7, Timeout: time.Second},
			pointer: &scheduler.JobTimeoutError{JobID: 7, Timeout: time.Second},
			code:    codes.DeadlineExceeded,
		},
		{
			name:    "MaxRetriesExceededError",
			value:   scheduler.MaxRetriesExceededError{JobID: 7, MaxRetries: 3, LastError: stderrors.New("boom")},
			pointer: &scheduler.MaxRetriesExceededError{JobID: 7, MaxRetries: 3, LastError: stderrors.New("boom")},
			code:    codes.ResourceExhausted,
		},
		{
			name:    "SchedulerStoppedError",
			value:   scheduler.SchedulerStoppedError{},
			pointer: &scheduler.SchedulerStoppedError{},
			code:    codes.Unavailable,
		},
		{
			name:    "UnauthorizedError",
			value:   scheduler.UnauthorizedError{TenantID: "tenant-a", JobID: 7, Op: "delete"},
			pointer: &scheduler.UnauthorizedError{TenantID: "tenant-a", JobID: 7, Op: "delete"},
			code:    codes.PermissionDenied,
		},
	}

	for _, tt := range tests {
		forms := []struct {
			name string
			err  error
		}{
			{"value", tt.value},
			{"pointer", tt.pointer},
		}
		for _, form := range forms {
			t.Run(tt.name+"/"+form.name, func(t *testing.T) {
				got := convertSchedulerError(form.err)
				require.Equal(t, tt.code, status.Code(got))
				require.Equal(t, form.err.Error(), status.Convert(got).Message())
			})
			t.Run(tt.name+"/"+form.name+"/wrapped", func(t *testing.T) {
				got := convertSchedulerError(fmt.Errorf("op: %w", form.err))
				require.Equal(t, tt.code, status.Code(got))
				require.Equal(t, form.err.Error(), status.Convert(got).Message())
			})
		}
	}
}

// The errors a real engine returns reach the caller as their documented codes.
func TestSchedulerServer_EngineErrorsAnswerTheirCode(t *testing.T) {
	engine := scheduler.New(scheduler.DefaultConfig(), schedulerstorage.NewStorage(kvstore.NewMemory()))
	require.NoError(t, engine.Start(context.Background()))
	t.Cleanup(func() { _ = engine.Stop(context.Background()) })

	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	server := NewSchedulerServer(service.NewSchedulerAdapter(engine), nil, log)
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	const unknownJobID = 4242

	t.Run("GetJob of an unknown job", func(t *testing.T) {
		_, err := server.GetJob(ctx, &pb.GetJobRequest{JobId: unknownJobID})
		require.Equal(t, codes.NotFound, status.Code(err), "got %v", err)
	})

	t.Run("DeleteJob of an unknown job", func(t *testing.T) {
		_, err := server.DeleteJob(ctx, &pb.DeleteJobRequest{JobId: unknownJobID})
		require.Equal(t, codes.NotFound, status.Code(err), "got %v", err)
	})

	t.Run("TriggerJob of an unknown job", func(t *testing.T) {
		_, err := server.TriggerJob(ctx, &pb.TriggerJobRequest{JobId: unknownJobID})
		require.Equal(t, codes.NotFound, status.Code(err), "got %v", err)
	})

	t.Run("CreateJob with an invalid schedule", func(t *testing.T) {
		_, err := server.CreateJob(ctx, &pb.CreateJobRequest{
			Name:      "bad-schedule",
			OwnerType: pb.OwnerType_OWNER_TYPE_TENANT,
			OwnerId:   "tenant-a",
			Type:      pb.JobType_JOB_TYPE_RECURRING,
			Schedule:  "not a schedule",
			Handler:   "noop",
		})
		require.Equal(t, codes.InvalidArgument, status.Code(err), "got %v", err)
	})

	t.Run("CreateJob on a stopped scheduler", func(t *testing.T) {
		require.NoError(t, engine.Stop(context.Background()))
		_, err := server.CreateJob(ctx, &pb.CreateJobRequest{
			Name:      "one-shot",
			OwnerType: pb.OwnerType_OWNER_TYPE_TENANT,
			OwnerId:   "tenant-a",
			Type:      pb.JobType_JOB_TYPE_ONE_SHOT,
			ExecuteAt: time.Now().Add(time.Hour).Unix(),
			Handler:   "noop",
		})
		require.Equal(t, codes.Unavailable, status.Code(err), "got %v", err)
	})
}

// A storage error returned by value answers the code of the cause it wraps,
// not a blanket INTERNAL.
func TestConvertSchedulerError_StorageErrorByValue(t *testing.T) {
	unavailable := convertSchedulerError(scheduler.ErrStorageError{
		Op:    "GetJob",
		Cause: errors.New(errors.ErrUnavailable, "test", "down"),
	})
	require.Equal(t, codes.Unavailable, status.Code(unavailable))

	plain := convertSchedulerError(scheduler.ErrStorageError{
		Op:    "GetJob",
		Cause: stderrors.New("disk full"),
	})
	require.Equal(t, codes.Internal, status.Code(plain))
}
