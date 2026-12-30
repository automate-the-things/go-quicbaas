package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	schedulerstorage "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/storage/quicbaas"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// serviceJobEngine is a running engine with the service-job handler over
// resolve.
func serviceJobEngine(t *testing.T, resolve service.ServicePlaneResolver) *scheduler.SchedulerEngine {
	t.Helper()
	cfg := scheduler.DefaultConfig()
	cfg.TickInterval = 10 * time.Millisecond
	engine := scheduler.New(cfg, schedulerstorage.NewStorage(kvstore.NewMemory()))
	h := serviceJobHandler(resolve)
	require.NoError(t, engine.RegisterHandler(h.Name(), h.Handler()))
	require.NoError(t, engine.Start(context.Background()))
	t.Cleanup(func() { _ = engine.Stop(context.Background()) })
	return engine
}

func serviceSchedulerJob() *scheduler.Job {
	return &scheduler.Job{
		Name: "service-job:batch", OwnerType: scheduler.OwnerTypeTenant, OwnerID: "acme", TargetTenantID: "acme",
		Type: scheduler.JobTypeDelayed, Delay: time.Millisecond,
		Handler: serviceplane.ServiceJobHandler, Payload: []byte(`{"job":"batch"}`), MaxRetries: 1,
	}
}

// failedRun files job on engine and answers the error its run records.
func failedRun(t *testing.T, engine *scheduler.SchedulerEngine, job *scheduler.Job) string {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, engine.ScheduleJob(ctx, job))
	var recorded string
	require.Eventually(t, func() bool {
		history, err := engine.GetJobHistory(ctx, job.ID, "acme", 10)
		if err != nil || len(history) == 0 || history[0].EndedAt.IsZero() {
			return false
		}
		require.Equal(t, scheduler.JobStatusFailed, history[0].Status)
		recorded = history[0].Error
		return true
	}, 10*time.Second, 5*time.Millisecond)
	return recorded
}

// A node with no service plane, or whose plane does not resolve, fails the
// run saying so; the scheduler starts nothing in the plane's place.
func TestServiceJobHandler_NoPlaneLaunchesNothing(t *testing.T) {
	recorded := failedRun(t, serviceJobEngine(t, nil), serviceSchedulerJob())
	assert.Contains(t, recorded, "this node has no service plane")

	cause := errors.New("platform shard not up")
	recorded = failedRun(t, serviceJobEngine(t, func(context.Context) (*serviceplane.Plane, error) { return nil, cause }), serviceSchedulerJob())
	assert.Contains(t, recorded, cause.Error())

	_, err := servicePlaneJobRunner{}.RunJob(context.Background(), "acme", "batch")
	assert.ErrorIs(t, err, serviceplane.ErrConfig)
}

func TestServicePlaneScheduler_FilesOnTheNodesEngine(t *testing.T) {
	ctx := context.Background()
	engine := serviceJobEngine(t, nil)
	p := servicePlaneScheduler{engine: func() *scheduler.SchedulerEngine { return engine }}
	job := serviceSchedulerJob()
	job.Delay = time.Hour
	require.NoError(t, p.ScheduleJob(ctx, job))
	require.NotZero(t, job.ID, "the plane records the ID the engine gives")
	_, err := engine.GetJobWithTenant(ctx, job.ID, "acme")
	require.NoError(t, err)

	assert.Error(t, p.DeleteJob(ctx, job.ID, "other", true), "another tenant deletes none of its jobs")
	require.NoError(t, p.DeleteJob(ctx, job.ID, "acme", true))
	var gone *scheduler.JobNotFoundError
	require.ErrorAs(t, p.DeleteJob(ctx, job.ID, "acme", true), &gone, "the not-found answer the plane reads as done")
}

func TestServicePlaneScheduler_NoEngine(t *testing.T) {
	p := servicePlaneScheduler{engine: (&Server{}).schedulerEngine}
	assert.ErrorIs(t, p.ScheduleJob(context.Background(), serviceSchedulerJob()), serviceplane.ErrConfig)
	assert.ErrorIs(t, p.DeleteJob(context.Background(), 1, "acme", true), serviceplane.ErrConfig)
}
