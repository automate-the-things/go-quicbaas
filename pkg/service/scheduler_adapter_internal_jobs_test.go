package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	schedulerhandlers "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/handlers"
	schedulerstorage "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/storage/quicbaas"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// jobVerb is one write of the scheduler API on a stored job.
type jobVerb struct {
	name string
	// from is the status the job is in when the verb is called.
	from scheduler.JobStatus
	call func(a *SchedulerAdapter, ctx context.Context, jobID uint64) error
	// systemRefused says the verb refuses an internal job to the system
	// caller too.
	systemRefused bool
}

// jobVerbs are all the verbs that write a stored job.
func jobVerbs() []jobVerb {
	return []jobVerb{
		{"update", scheduler.JobStatusPending, func(a *SchedulerAdapter, ctx context.Context, id uint64) error {
			_, err := a.UpdateJob(ctx, &UpdateSchedulerJobRequest{JobID: id, ExecuteAt: time.Now().Add(2 * time.Hour)})
			return err
		}, true},
		{"trigger", scheduler.JobStatusPending, func(a *SchedulerAdapter, ctx context.Context, id uint64) error {
			_, err := a.TriggerJob(ctx, &TriggerSchedulerJobRequest{JobID: id})
			return err
		}, true},
		{"pause", scheduler.JobStatusPending, func(a *SchedulerAdapter, ctx context.Context, id uint64) error {
			_, err := a.PauseJob(ctx, &PauseSchedulerJobRequest{JobID: id})
			return err
		}, false},
		{"resume", scheduler.JobStatusPaused, func(a *SchedulerAdapter, ctx context.Context, id uint64) error {
			_, err := a.ResumeJob(ctx, &ResumeSchedulerJobRequest{JobID: id})
			return err
		}, false},
		{"cancel", scheduler.JobStatusPending, func(a *SchedulerAdapter, ctx context.Context, id uint64) error {
			_, err := a.CancelJob(ctx, &CancelSchedulerJobRequest{JobID: id})
			return err
		}, false},
		{"delete", scheduler.JobStatusPending, func(a *SchedulerAdapter, ctx context.Context, id uint64) error {
			_, err := a.DeleteJob(ctx, &DeleteSchedulerJobRequest{JobID: id, Force: true})
			return err
		}, false},
	}
}

// fileJob files a job of handler on a new engine the way an owning service
// does, for tenantID or for the system when it is empty, and brings it to
// status.
func fileJob(t *testing.T, handler, tenantID string, status scheduler.JobStatus) (*scheduler.SchedulerEngine, *scheduler.Job) {
	t.Helper()
	ctx := context.Background()
	engine := scheduler.New(rotationSchedulerConfig(), schedulerstorage.NewStorage(kvstore.NewMemory()))
	require.NoError(t, engine.RegisterHandler(handler, func(context.Context, *scheduler.Job) (*scheduler.JobResult, error) {
		return &scheduler.JobResult{Success: true}, nil
	}))
	require.NoError(t, engine.Start(ctx))
	t.Cleanup(func() { _ = engine.Stop(ctx) })

	job := &scheduler.Job{
		Name:      "job-of-" + handler,
		OwnerType: scheduler.OwnerTypeSystem,
		Type:      scheduler.JobTypeOneShot,
		ExecuteAt: time.Now().Add(time.Hour),
		Handler:   handler,
	}
	if tenantID != "" {
		job.OwnerType = scheduler.OwnerTypeTenant
		job.OwnerID = tenantID
		job.TargetTenantID = tenantID
	}
	require.NoError(t, engine.ScheduleJob(ctx, job))
	if status == scheduler.JobStatusPaused {
		require.NoError(t, engine.PauseJob(ctx, job.ID, tenantID))
	}
	return engine, job
}

// TestSchedulerAdapter_InternalJobVerbs: every verb of the scheduler API
// refuses a tenant the internal job a service filed for it, with one error,
// and leaves the job as it was, except the cancel of the tenant's own
// kms.grace_period job, which succeeds. The tenant's own job takes every verb, and
// the system caller still pauses, resumes, cancels and deletes a platform job.
func TestSchedulerAdapter_InternalJobVerbs(t *testing.T) {
	const tenantID = "tenant-a"
	tenant := tenantctx.WithTenant(context.Background(), tenantID)
	system := tenantctx.WithSystem(context.Background())

	for caller, ctx := range map[string]context.Context{"tenant": tenant, "system": system} {
		for _, handler := range []string{schedulerhandlers.HandlerKMSGracePeriod, schedulerhandlers.ServiceJobHandlerName} {
			t.Run(caller+"/"+handler+"/create", func(t *testing.T) {
				_, err := realStorageSchedulerAdapter(t).CreateJob(ctx, &CreateSchedulerJobRequest{
					Name:      "job-of-" + handler,
					Type:      SchedulerJobType(scheduler.JobTypeOneShot),
					ExecuteAt: time.Now().Add(time.Hour),
					Handler:   handler,
				})
				assertGraceJobRefused(t, err)
			})
		}
	}

	for _, verb := range jobVerbs() {
		for _, handler := range []string{schedulerhandlers.HandlerKMSGracePeriod, schedulerhandlers.ServiceJobHandlerName} {
			t.Run("tenant/"+handler+"/"+verb.name, func(t *testing.T) {
				engine, job := fileJob(t, handler, tenantID, verb.from)

				err := verb.call(NewSchedulerAdapter(engine), tenant, job.ID)
				if verb.name == "cancel" && handler == schedulerhandlers.HandlerKMSGracePeriod {
					// The one exception: a tenant cancels its own
					// grace-period job, so the old key version stays enabled.
					require.NoError(t, err)
					after, err := engine.GetJobWithTenant(context.Background(), job.ID, tenantID)
					require.NoError(t, err, "the job is still stored")
					assert.Equal(t, scheduler.JobStatusCanceled, after.Status)
					return
				}
				assertGraceJobRefused(t, err)

				after, err := engine.GetJobWithTenant(context.Background(), job.ID, tenantID)
				require.NoError(t, err, "the job is still stored")
				assert.Equal(t, verb.from, after.Status)
				assert.True(t, job.ExecuteAt.Equal(after.ExecuteAt))
			})
		}

		t.Run("tenant/own job/"+verb.name, func(t *testing.T) {
			engine, job := fileJob(t, "noop", tenantID, verb.from)
			require.NoError(t, verb.call(NewSchedulerAdapter(engine), tenant, job.ID))
		})

		t.Run("system/platform job/"+verb.name, func(t *testing.T) {
			engine, job := fileJob(t, scheduler.PlatformHandlerAuditCleanup, "", verb.from)
			err := verb.call(NewSchedulerAdapter(engine), system, job.ID)
			if verb.systemRefused {
				assertGraceJobRefused(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestSchedulerAdapter_VerbOfAnotherTenantsJob: a verb on a job of another
// tenant finds no job.
func TestSchedulerAdapter_VerbOfAnotherTenantsJob(t *testing.T) {
	other := tenantctx.WithTenant(context.Background(), "tenant-b")
	for _, verb := range jobVerbs() {
		t.Run(verb.name, func(t *testing.T) {
			engine, job := fileJob(t, "noop", "tenant-a", verb.from)
			err := verb.call(NewSchedulerAdapter(engine), other, job.ID)
			var missing *scheduler.JobNotFoundError
			require.ErrorAs(t, err, &missing)

			after, err := engine.GetJobWithTenant(context.Background(), job.ID, "tenant-a")
			require.NoError(t, err)
			assert.Equal(t, verb.from, after.Status)
		})
	}
}

// TestSchedulerAdapter_CancelOfAGracePeriodJob: a tenant cancels its own
// kms.grace_period job; another tenant finds no such job, and the cancel
// exception does not reach the service plane's service-job.
func TestSchedulerAdapter_CancelOfAGracePeriodJob(t *testing.T) {
	cancel := func(a *SchedulerAdapter, ctx context.Context, id uint64) error {
		_, err := a.CancelJob(ctx, &CancelSchedulerJobRequest{JobID: id, Reason: "keep the old version"})
		return err
	}

	t.Run("own job", func(t *testing.T) {
		engine, job := fileJob(t, schedulerhandlers.HandlerKMSGracePeriod, "tenant-a", scheduler.JobStatusPending)
		require.NoError(t, cancel(NewSchedulerAdapter(engine), tenantctx.WithTenant(context.Background(), "tenant-a"), job.ID))

		after, err := engine.GetJobWithTenant(context.Background(), job.ID, "tenant-a")
		require.NoError(t, err)
		assert.Equal(t, scheduler.JobStatusCanceled, after.Status)
	})

	t.Run("another tenant's job", func(t *testing.T) {
		engine, job := fileJob(t, schedulerhandlers.HandlerKMSGracePeriod, "tenant-a", scheduler.JobStatusPending)
		err := cancel(NewSchedulerAdapter(engine), tenantctx.WithTenant(context.Background(), "tenant-b"), job.ID)
		var missing *scheduler.JobNotFoundError
		require.ErrorAs(t, err, &missing)

		after, err := engine.GetJobWithTenant(context.Background(), job.ID, "tenant-a")
		require.NoError(t, err)
		assert.Equal(t, scheduler.JobStatusPending, after.Status)
	})

	t.Run("service job", func(t *testing.T) {
		engine, job := fileJob(t, schedulerhandlers.ServiceJobHandlerName, "tenant-a", scheduler.JobStatusPending)
		err := cancel(NewSchedulerAdapter(engine), tenantctx.WithTenant(context.Background(), "tenant-a"), job.ID)
		assertGraceJobRefused(t, err)

		after, err := engine.GetJobWithTenant(context.Background(), job.ID, "tenant-a")
		require.NoError(t, err)
		assert.Equal(t, scheduler.JobStatusPending, after.Status)
	})
}

// TestServicePlane_DeletesTheJobItFiled: the service plane removes a tenant's
// service-job on the engine, where no API rule stands in its way.
func TestServicePlane_DeletesTheJobItFiled(t *testing.T) {
	ctx := context.Background()
	engine, job := fileJob(t, schedulerhandlers.ServiceJobHandlerName, "tenant-a", scheduler.JobStatusPending)

	var plane serviceplane.JobScheduler = engine
	require.NoError(t, plane.DeleteJob(ctx, job.ID, "tenant-a", true))

	_, err := engine.GetJobWithTenant(ctx, job.ID, "tenant-a")
	var missing *scheduler.JobNotFoundError
	require.ErrorAs(t, err, &missing)
}
