package service

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	schedulerhandlers "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/handlers"
	schedulerstorage "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/storage/quicbaas"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newGraceEditFixture starts a real engine, rotates tenant-a's key with a
// grace period through the KMS service, and returns the adapter and the
// grace job's ID.
func newGraceEditFixture(t *testing.T) (*SchedulerAdapter, uint64) {
	t.Helper()
	engine := scheduler.New(rotationSchedulerConfig(), schedulerstorage.NewStorage(kvstore.NewMemory()))
	require.NoError(t, engine.Start(context.Background()))
	t.Cleanup(func() { _ = engine.Stop(context.Background()) })
	adapter := NewSchedulerAdapter(engine)

	mockManager := newMockKMSManager()
	scoped := tenantScopedKeyID("tenant-a", "grace-key")
	mockManager.keys[scoped] = &mockKeyData{
		keyID:     scoped,
		algorithm: "AES-256-GCM",
		version:   1,
		status:    "enabled",
		createdAt: time.Now(),
	}
	svc := newKMSService(mockManager, newMockLogger())
	svc.SetScheduler(adapter)

	resp, err := svc.RotateKey(tenantctx.WithTenant(context.Background(), "tenant-a"),
		&RotateKeyRequest{KeyID: "grace-key", GracePeriodSeconds: 3600})
	require.NoError(t, err)
	require.NotNil(t, resp)
	jobID, err := strconv.ParseUint(resp.GracePeriodJobID, 10, 64)
	require.NoError(t, err)
	return adapter, jobID
}

// A tenant cannot repoint or re-target the grace job the KMS
// service filed in its namespace; other fields stay editable.
func TestUpdateJob_TenantCannotEditGraceJob(t *testing.T) {
	adapter, jobID := newGraceEditFixture(t)
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	before, err := adapter.GetJob(ctx, &GetSchedulerJobRequest{JobID: jobID})
	require.NoError(t, err)
	require.Equal(t, schedulerhandlers.HandlerKMSGracePeriod, before.Job.Handler)

	scoped := tenantScopedKeyID("tenant-a", "grace-key")
	edits := map[string]*UpdateSchedulerJobRequest{
		"handler": {JobID: jobID, Handler: schedulerhandlers.HandlerKMSRotation},
		"payload": {JobID: jobID, Payload: []byte(fmt.Sprintf(`{"key_id":%q,"version":2}`, scoped))},
	}
	for name, req := range edits {
		_, err := adapter.UpdateJob(ctx, req)
		assert.Error(t, err, "a tenant edit of the grace job's %s is refused", name)
	}

	after, err := adapter.GetJob(ctx, &GetSchedulerJobRequest{JobID: jobID})
	require.NoError(t, err)
	assert.Equal(t, schedulerhandlers.HandlerKMSGracePeriod, after.Job.Handler)
	assert.Equal(t, string(before.Job.Payload), string(after.Job.Payload))

	renamed, err := adapter.UpdateJob(ctx, &UpdateSchedulerJobRequest{JobID: jobID, Name: "renamed-grace"})
	require.NoError(t, err, "the name stays editable")
	assert.Equal(t, "renamed-grace", renamed.Job.Name)
}

// TestUpdateJob_TenantCannotEmptyGraceJobPayload checks that a set but empty
// payload is an edit of the grace job's payload, refused like any other.
func TestUpdateJob_TenantCannotEmptyGraceJobPayload(t *testing.T) {
	adapter, jobID := newGraceEditFixture(t)
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	before, err := adapter.GetJob(ctx, &GetSchedulerJobRequest{JobID: jobID})
	require.NoError(t, err)
	require.NotEmpty(t, before.Job.Payload)

	_, err = adapter.UpdateJob(ctx, &UpdateSchedulerJobRequest{JobID: jobID, Payload: []byte{}})
	assert.Error(t, err, "a tenant edit emptying the grace job's payload is refused")

	after, err := adapter.GetJob(ctx, &GetSchedulerJobRequest{JobID: jobID})
	require.NoError(t, err)
	assert.Equal(t, string(before.Job.Payload), string(after.Job.Payload))
}

// assertGraceJobRefused checks that err is the refusal of a job whose handler
// belongs to a service, and not some other failure of the engine.
func assertGraceJobRefused(t *testing.T, err error) {
	t.Helper()
	assert.True(t, IsForbidden(err), "the refusal is a forbidden error, got: %v", err)
	assert.ErrorContains(t, err, "written only by the service that owns it")
}

// TestUpdateJob_TenantCannotRescheduleGraceJob checks that a tenant cannot
// move the run time of its grace job, in either direction, by a schedule, or
// along with a field that is editable on its own.
func TestUpdateJob_TenantCannotRescheduleGraceJob(t *testing.T) {
	tests := []struct {
		name string
		req  UpdateSchedulerJobRequest
	}{
		{"execute_at earlier", UpdateSchedulerJobRequest{ExecuteAt: time.Now().Add(time.Second)}},
		{"execute_at later", UpdateSchedulerJobRequest{ExecuteAt: time.Now().Add(48 * time.Hour)}},
		{"schedule", UpdateSchedulerJobRequest{Schedule: "* * * * *"}},
		{"run time with a rename", UpdateSchedulerJobRequest{
			Name:      "renamed-grace",
			ExecuteAt: time.Now().Add(48 * time.Hour),
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adapter, jobID := newGraceEditFixture(t)
			ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

			before, err := adapter.GetJob(ctx, &GetSchedulerJobRequest{JobID: jobID})
			require.NoError(t, err)
			require.Equal(t, schedulerhandlers.HandlerKMSGracePeriod, before.Job.Handler)
			require.False(t, before.Job.ExecuteAt.IsZero())

			req := tt.req
			req.JobID = jobID
			_, err = adapter.UpdateJob(ctx, &req)
			assertGraceJobRefused(t, err)

			after, err := adapter.GetJob(ctx, &GetSchedulerJobRequest{JobID: jobID})
			require.NoError(t, err)
			assert.True(t, before.Job.ExecuteAt.Equal(after.Job.ExecuteAt),
				"ExecuteAt moved from %s to %s", before.Job.ExecuteAt, after.Job.ExecuteAt)
			assert.True(t, before.Job.NextRun.Equal(after.Job.NextRun),
				"NextRun moved from %s to %s", before.Job.NextRun, after.Job.NextRun)
			assert.Equal(t, before.Job.Schedule, after.Job.Schedule)
			assert.Equal(t, before.Job.Handler, after.Job.Handler)
			assert.Equal(t, string(before.Job.Payload), string(after.Job.Payload))
			assert.Equal(t, before.Job.Status, after.Job.Status)
			assert.Equal(t, before.Job.Name, after.Job.Name)
		})
	}
}

// TestTriggerJob_TenantCannotRunGraceJobEarly checks that a tenant cannot
// run its grace job before the deadline the KMS service set, which would get
// around UpdateJob's refusal to change that job's run time.
func TestTriggerJob_TenantCannotRunGraceJobEarly(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	t.Run("stored job", func(t *testing.T) {
		adapter, jobID := newGraceEditFixture(t)

		before, err := adapter.GetJob(ctx, &GetSchedulerJobRequest{JobID: jobID})
		require.NoError(t, err)
		require.Equal(t, schedulerhandlers.HandlerKMSGracePeriod, before.Job.Handler)

		_, err = adapter.TriggerJob(ctx, &TriggerSchedulerJobRequest{JobID: jobID})
		assertGraceJobRefused(t, err)

		after, err := adapter.GetJob(ctx, &GetSchedulerJobRequest{JobID: jobID})
		require.NoError(t, err)
		assert.Equal(t, SchedulerJobStatusPending, after.Job.Status)
		assert.Zero(t, after.Job.RunCount)
		assert.True(t, before.Job.ExecuteAt.Equal(after.Job.ExecuteAt),
			"ExecuteAt moved from %s to %s", before.Job.ExecuteAt, after.Job.ExecuteAt)
	})

	t.Run("engine not called", func(t *testing.T) {
		engine := newTestMockSchedulerEngine()
		engine.On("GetJobWithTenant", mock.Anything, uint64(1), "tenant-a").Return(&scheduler.Job{
			ID:             1,
			Handler:        schedulerhandlers.HandlerKMSGracePeriod,
			TargetTenantID: "tenant-a",
			Status:         scheduler.JobStatusPending,
		}, nil)
		engine.On("TriggerJob", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		adapter := &SchedulerAdapter{scheduler: engine}

		_, err := adapter.TriggerJob(ctx, &TriggerSchedulerJobRequest{JobID: 1})
		assertGraceJobRefused(t, err)
		engine.AssertNotCalled(t, "TriggerJob", mock.Anything, mock.Anything, mock.Anything)
	})
}

// A tenant cannot create a job that names a system handler.
func TestCreateJob_TenantCannotNameSystemHandler(t *testing.T) {
	engine := scheduler.New(rotationSchedulerConfig(), schedulerstorage.NewStorage(kvstore.NewMemory()))
	require.NoError(t, engine.Start(context.Background()))
	t.Cleanup(func() { _ = engine.Stop(context.Background()) })
	adapter := NewSchedulerAdapter(engine)
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	systemHandlers := []string{
		schedulerhandlers.HandlerKMSRotation,
		schedulerhandlers.HandlerKMSGracePeriod,
		schedulerhandlers.HandlerAuditCleanup,
		schedulerhandlers.HandlerDBCompaction,
		schedulerhandlers.HandlerLedgerPricing,
	}
	for _, handler := range systemHandlers {
		_, err := adapter.CreateJob(ctx, &CreateSchedulerJobRequest{
			Name:      "tenant-" + handler,
			OwnerType: SchedulerOwnerTypeTenant,
			OwnerID:   "tenant-a",
			Type:      SchedulerJobTypeOneShot,
			ExecuteAt: time.Now().Add(time.Hour),
			Handler:   handler,
		})
		assert.Error(t, err, "a tenant job naming %s is refused", handler)
	}

	list, err := adapter.ListJobs(ctx, &ListSchedulerJobsRequest{})
	require.NoError(t, err)
	for _, job := range list.Jobs {
		assert.NotContains(t, systemHandlers, job.Handler, "job %d names a system handler", job.ID)
	}
}
