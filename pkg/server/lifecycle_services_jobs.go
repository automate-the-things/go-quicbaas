package server

import (
	"context"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	schedulerhandlers "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/handlers"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// servicePlaneJobRunner runs jobs on the plane resolve answers, which is
// built on first use. A node with no service plane has a nil resolve and
// refuses every run.
type servicePlaneJobRunner struct {
	resolve service.ServicePlaneResolver
}

var _ schedulerhandlers.JobRunner = servicePlaneJobRunner{}

// RunJob implements schedulerhandlers.JobRunner.
func (r servicePlaneJobRunner) RunJob(ctx context.Context, tenant, name string) (*serviceplane.JobRun, error) {
	if r.resolve == nil {
		return nil, fmt.Errorf("%w: this node has no service plane", serviceplane.ErrConfig)
	}
	plane, err := r.resolve(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve the service plane: %w", err)
	}
	return plane.RunJob(ctx, tenant, name)
}

// registerServiceJobs registers the built-in service-job handler on engine.
// It is registered on a node with no service plane too, whose runs then fail
// saying so.
func registerServiceJobs(engine *scheduler.SchedulerEngine, resolve service.ServicePlaneResolver) error {
	h := schedulerhandlers.NewServiceJobHandler(servicePlaneJobRunner{resolve: resolve})
	return engine.RegisterHandler(h.Name(), h.Handler())
}

// servicePlaneScheduler files the plane's scheduler jobs on the node's
// engine. The plane may be built before the service that holds the engine,
// so the engine is read at each call.
type servicePlaneScheduler struct {
	engine func() *scheduler.SchedulerEngine
}

var _ serviceplane.JobScheduler = servicePlaneScheduler{}

func (p servicePlaneScheduler) held() (*scheduler.SchedulerEngine, error) {
	if e := p.engine(); e != nil {
		return e, nil
	}
	return nil, fmt.Errorf("%w: the scheduler is not enabled on this node", serviceplane.ErrConfig)
}

// ScheduleJob implements serviceplane.JobScheduler.
func (p servicePlaneScheduler) ScheduleJob(ctx context.Context, job *scheduler.Job) error {
	e, err := p.held()
	if err != nil {
		return err
	}
	return e.ScheduleJob(ctx, job)
}

// DeleteJob implements serviceplane.JobScheduler.
func (p servicePlaneScheduler) DeleteJob(ctx context.Context, jobID uint64, tenantID string, force bool) error {
	e, err := p.held()
	if err != nil {
		return err
	}
	return e.DeleteJob(ctx, jobID, tenantID, force)
}

// schedulerEngine is the node's scheduler engine, nil when it has none.
func (s *Server) schedulerEngine() *scheduler.SchedulerEngine {
	if s.quicBaaSService == nil {
		return nil
	}
	return s.quicBaaSService.SchedulerEngine()
}
