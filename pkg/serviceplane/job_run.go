package serviceplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strconv"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
)

// ServiceJobHandler names the scheduler's built-in handler that runs a
// deployed job. Only the plane files scheduler jobs of it, at DeployJob; the
// scheduler API refuses the name.
const ServiceJobHandler = "service-job"

// The terms of the scheduler job DeployJob files.
const (
	// jobStartDelay is how long after its deploy a job with no schedule runs.
	jobStartDelay = time.Second
	// jobTimeoutGrace is what the scheduler job's timeout allows past the
	// active deadline, so the plane, not the scheduler's timer, concludes a
	// run at its deadline and its result reaches the run history.
	jobTimeoutGrace = time.Minute
	// jobNoDeadline is the timeout of a job with no active deadline: the
	// scheduler reads a zero timeout as its own short default.
	jobNoDeadline = 365 * 24 * time.Hour
	// jobAttempts is the scheduler's attempts at a firing. One is no retry:
	// the backoff limit is the job's only retry budget, and the scheduler
	// reads zero as its own default.
	jobAttempts = 1
)

// JobScheduler files and deletes the scheduler jobs that start job runs;
// *scheduler.SchedulerEngine is one.
type JobScheduler interface {
	// ScheduleJob files job and sets its ID.
	ScheduleJob(ctx context.Context, job *scheduler.Job) error
	// DeleteJob deletes the tenant's job; one already gone answers a
	// scheduler.JobNotFoundError.
	DeleteJob(ctx context.Context, jobID uint64, tenantID string, force bool) error
}

// ServiceJobPayload is the payload of a ServiceJobHandler scheduler job: the
// name of the deployed job to run, in the scheduler job's own tenant.
type ServiceJobPayload struct {
	Job string `json:"job"`
}

// schedulerJob is the scheduler job that starts j's runs: a recurring one on
// its schedule, or one delayed run when it has none. The job's tenant owns
// it.
func schedulerJob(j *JobManifest) (*scheduler.Job, error) {
	payload, err := json.Marshal(ServiceJobPayload{Job: j.Name})
	if err != nil {
		return nil, fmt.Errorf("encode the scheduler job's payload: %w", err)
	}
	job := &scheduler.Job{
		Name: ServiceJobHandler + ":" + j.FullName(), Description: "runs the service job " + j.FullName(),
		OwnerType: scheduler.OwnerTypeTenant, OwnerID: j.Tenant, TargetTenantID: j.Tenant,
		Type: scheduler.JobTypeDelayed, Delay: jobStartDelay,
		Handler: ServiceJobHandler, Payload: payload, Timeout: jobNoDeadline, MaxRetries: jobAttempts,
	}
	if j.Schedule != "" {
		job.Type, job.Schedule, job.Delay = scheduler.JobTypeRecurring, j.Schedule, 0
	}
	// A deadline past jobNoDeadline would overflow or outlast it: the
	// scheduler's timer is then the bound.
	if d := j.ActiveDeadlineSeconds; d != nil && *d < int64(jobNoDeadline/time.Second) {
		job.Timeout = time.Duration(*d)*time.Second + jobTimeoutGrace
	}
	return job, nil
}

// scheduleJob files the job's scheduler job and records its ID. The run it
// starts may count itself on the record first, so a lost write is applied
// again to the record as it then stands. A scheduler job whose ID cannot be
// recorded is deleted.
func (p *Plane) scheduleJob(ctx context.Context, cur *storedJob) (*storedJob, error) {
	sj, err := schedulerJob(&cur.job.Manifest)
	if err != nil {
		return cur, err
	}
	if err := p.scheduler.ScheduleJob(ctx, sj); err != nil {
		return cur, fmt.Errorf("file the scheduler job: %w", err)
	}
	gen := cur.job.Generation
	for attempt := 0; ; attempt++ {
		next := *cur.job
		next.SchedulerJob, next.UpdatedAt = sj.ID, p.now()
		st, err := p.store.swapJob(ctx, "deploy", cur, &next)
		if err == nil {
			return st, nil
		}
		if errors.Is(err, ErrConflict) && attempt < runUpdateAttempts {
			fresh, lerr := p.store.loadJob(ctx, "deploy", cur.job.Tenant, cur.job.Name)
			if lerr == nil && fresh.job.Generation == gen {
				cur = fresh
				continue
			}
			err = errors.Join(err, lerr)
		}
		sctx, cancel := settleCtx(ctx)
		uerr := p.unscheduleJob(sctx, cur.job.Tenant, sj.ID)
		cancel()
		return cur, errors.Join(fmt.Errorf("record the scheduler job: %w", err), uerr)
	}
}

// unscheduleJob deletes the scheduler job id, a running one included; one
// already gone, or never filed, is deleted.
func (p *Plane) unscheduleJob(ctx context.Context, tenant string, id uint64) error {
	if id == 0 {
		return nil
	}
	err := p.scheduler.DeleteJob(ctx, id, tenant, true)
	var nf scheduler.JobNotFoundError
	var pnf *scheduler.JobNotFoundError
	if err == nil || errors.As(err, &nf) || errors.As(err, &pnf) {
		return nil
	}
	return fmt.Errorf("delete the scheduler job %d: %w", id, err)
}

// The job run sentinels, for errors.Is.
var (
	// ErrRunFailed marks a job run that concluded failed: more instances
	// failed than its backoff limit allows, its active deadline passed, an
	// instance could not be placed, its job was undeployed, or its caller
	// gave up on it. The error also wraps the cause, a placement engine's
	// typed error included.
	ErrRunFailed = errors.New("serviceplane: the job run failed")
	// ErrInstanceGone marks a job instance whose container is gone: an
	// ExitWaiter answers it, and the plane fails the instance, since no exit
	// status can be read of it any more.
	ErrInstanceGone = errors.New("serviceplane: the job instance's container is gone")
)

// runUpdateAttempts bounds how often a write of a job or run record is
// applied again after losing the store's arbitration to another writer (a
// node's reconcile tick, or a concurrent run of the same job).
const runUpdateAttempts = 32

// The reasons a run or instance record gives.
const (
	reasonNotLaunched = "the run concluded before the instance launched"
	reasonHalted      = "halted: the run concluded"
	reasonGone        = "the instance's container is gone"
	reasonNodeLost    = "the instance's node was lost"
	reasonUndeployed  = "the job was undeployed"
)

func (p *Plane) jobFail(op, tenant, name, run string, sentinel, cause error) error {
	return &jobError{Op: op, Tenant: tenant, Name: name, Run: run, Sentinel: sentinel, Cause: cause}
}

// exportJobErr answers a store error with the package's exported
// sentinels: a job or run not found is ErrNotFound, a job already deployed
// ErrExists, a run id already taken ErrConflict. The store's own sentinel
// stays reachable through errors.Is.
func exportJobErr(err error) error {
	var je *jobError
	if !errors.As(err, &je) {
		return err
	}
	var to error
	switch {
	case errors.Is(je.Sentinel, errJobNotFound), errors.Is(je.Sentinel, errRunNotFound):
		to = ErrNotFound
	case errors.Is(je.Sentinel, errJobExists):
		to = ErrExists
	case errors.Is(je.Sentinel, errRunExists):
		to = ErrConflict
	default:
		return err
	}
	out := *je
	out.Sentinel, out.Cause = to, errors.Join(je.Sentinel, je.Cause)
	return &out
}

// jobsServed refuses a job verb on a plane that runs no jobs (it has no
// Placer) and a verb called with no tenant.
func (p *Plane) jobsServed(op, tenant, name string) error {
	if p.placer == nil {
		return p.jobFail(op, tenant, name, "", ErrConfig, errors.New("this plane runs no jobs: it has no placer"))
	}
	if tenant == "" {
		return p.jobFail(op, tenant, name, "", ErrTenant, errors.New("no tenant"))
	}
	return nil
}

// DeployJob verifies sj, records the job in tenant and grants its unit
// what a service's unit is granted, the name excepted: a job declares no
// ports and is never registered. Each grant is checkpointed on the record
// as it is made, so UndeployJob revokes every grant in force. Last, it files
// the scheduler job that starts the job's runs: on its schedule, or once
// when it has none. A grant or a filing that fails revokes the grants made
// and removes the record.
func (p *Plane) DeployJob(ctx context.Context, tenant string, sj *SignedJob) (*Job, error) {
	if err := p.jobsServed("deploy", tenant, ""); err != nil {
		return nil, err
	}
	verifier, ok := p.verifier.(JobVerifier)
	if !ok {
		return nil, p.jobFail("deploy", tenant, "", "", ErrConfig, errors.New("this plane's verifier verifies no signed jobs"))
	}
	j, err := verifier.VerifyJob(sj)
	if err != nil {
		return nil, p.jobFail("deploy", tenant, "", "", ErrSignature, err)
	}
	// The tenant is read from the verified payload only.
	if j.Tenant != tenant {
		return nil, p.jobFail("deploy", tenant, j.Name, "", ErrTenant, nil)
	}
	// A manifest the launcher would refuse at every launch, or whose
	// isolation class it does not enforce, is refused before the job is
	// stored or granted anything.
	if err := p.launcherAdmits(&j.Manifest); err != nil {
		return nil, p.jobFail("deploy", tenant, j.Name, "", admitSentinel(err), err)
	}
	// Nor would a probe be run: a job's instance is never registered, and it
	// ends by exiting.
	for i := range j.Containers {
		c := &j.Containers[i]
		for _, f := range []struct {
			name  string
			probe *Probe
		}{
			{"livenessProbe", c.LivenessProbe},
			{"readinessProbe", c.ReadinessProbe},
			{"startupProbe", c.StartupProbe},
		} {
			if f.probe != nil {
				field := "containers[" + strconv.Itoa(i) + "]." + f.name
				return nil, p.jobFail("deploy", tenant, j.Name, "", ErrInvalidManifest, &ProbeError{Field: field, Reason: "a job's instance is not probed"})
			}
		}
	}
	gen, err := newGeneration()
	if err != nil {
		return nil, p.jobFail("deploy", tenant, j.Name, "", ErrStore, err)
	}
	now := p.now()
	job := &Job{Tenant: j.Tenant, Name: j.Name, Signed: *sj, Manifest: *j, Generation: gen, CreatedAt: now, UpdatedAt: now}
	cur, err := p.store.createJob(ctx, job)
	if err != nil {
		return nil, exportJobErr(err)
	}
	refs := make(map[GrantKind]string, len(GrantKinds))
	for _, k := range GrantKinds {
		if k == GrantName {
			continue
		}
		ref, err := p.grants[k].Grant(ctx, &j.Manifest, "")
		if err != nil {
			return nil, p.unwindJobDeploy(ctx, cur, refs, ErrGrant, fmt.Errorf("grant %s: %w", k, err))
		}
		refs[k] = ref
		next := *cur.job
		next.Grants, next.UpdatedAt = maps.Clone(refs), p.now()
		st, err := p.store.swapJob(ctx, "deploy", cur, &next)
		if err != nil {
			return nil, p.unwindJobDeploy(ctx, cur, refs, ErrGrant, fmt.Errorf("grant %s: checkpoint: %w", k, err))
		}
		cur = st
	}
	st, err := p.scheduleJob(ctx, cur)
	if err != nil {
		return nil, p.unwindJobDeploy(ctx, st, refs, ErrStore, err)
	}
	return st.job, nil
}

// unwindJobDeploy revokes the grants a failed deploy made and removes its
// record; a grant that cannot be revoked stays on the record, for
// UndeployJob to revoke.
func (p *Plane) unwindJobDeploy(ctx context.Context, cur *storedJob, refs map[GrantKind]string, sentinel, cause error) error {
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	errs := []error{cause}
	left, err := p.revokeJobGrants(sctx, &cur.job.Manifest.Manifest, refs)
	if err != nil {
		errs = append(errs, err)
	}
	if len(left) > 0 {
		next := *cur.job
		next.Grants, next.UpdatedAt = left, p.now()
		if _, err := p.store.swapJob(sctx, "deploy", cur, &next); err != nil {
			errs = append(errs, fmt.Errorf("keep the grants left in force: %w", err))
		}
	} else if err := p.store.removeJob(sctx, "deploy", cur); err != nil {
		errs = append(errs, fmt.Errorf("remove the job record: %w", err))
	}
	return p.jobFail("deploy", cur.job.Tenant, cur.job.Name, "", sentinel, errors.Join(errs...))
}

// revokeJobGrants revokes refs in the reverse of the order they are made,
// and answers the ones still in force. A credential left to expire is
// settled.
func (p *Plane) revokeJobGrants(ctx context.Context, m *Manifest, refs map[GrantKind]string) (map[GrantKind]string, error) {
	left := map[GrantKind]string{}
	var errs []error
	for i := len(GrantKinds) - 1; i >= 0; i-- {
		k := GrantKinds[i]
		ref, ok := refs[k]
		if !ok {
			continue
		}
		if err := p.grants[k].Revoke(ctx, m, ref); err != nil && !errors.Is(err, ErrLeftToExpire) {
			errs = append(errs, fmt.Errorf("revoke %s: %w", k, err))
			left[k] = ref
		}
	}
	return left, errors.Join(errs...)
}

// UndeployJob deletes the job's scheduler job, so no further run starts,
// revokes its grants and removes its record. A scheduler job that cannot be
// deleted leaves the job as it was and answers ErrStore. A grant
// that cannot be revoked keeps the record, with the grants still in force,
// and answers ErrGrant. A run still going concludes failed: its controller
// finds the job gone, and each node halts the instances it runs.
func (p *Plane) UndeployJob(ctx context.Context, tenant, name string) error {
	if err := p.jobsServed("undeploy", tenant, name); err != nil {
		return err
	}
	cur, err := p.store.loadJob(ctx, "undeploy", tenant, name)
	if err != nil {
		return exportJobErr(err)
	}
	if err := p.unscheduleJob(ctx, tenant, cur.job.SchedulerJob); err != nil {
		return p.jobFail("undeploy", tenant, name, "", ErrStore, err)
	}
	left, err := p.revokeJobGrants(ctx, &cur.job.Manifest.Manifest, cur.job.Grants)
	if err != nil {
		next := *cur.job
		next.Grants, next.UpdatedAt = left, p.now()
		if _, serr := p.store.swapJob(ctx, "undeploy", cur, &next); serr != nil {
			err = errors.Join(err, fmt.Errorf("keep the grants left in force: %w", serr))
		}
		return p.jobFail("undeploy", tenant, name, "", ErrGrant, err)
	}
	return exportJobErr(p.store.removeJob(ctx, "undeploy", cur))
}

// GetJob answers the tenant's job name.
func (p *Plane) GetJob(ctx context.Context, tenant, name string) (*Job, error) {
	if err := p.jobsServed("get", tenant, name); err != nil {
		return nil, err
	}
	job, err := p.store.job(ctx, tenant, name)
	return job, exportJobErr(err)
}

// ListJobs answers the tenant's jobs in name order.
func (p *Plane) ListJobs(ctx context.Context, tenant string) ([]*Job, error) {
	if err := p.jobsServed("list", tenant, ""); err != nil {
		return nil, err
	}
	jobs, err := p.store.jobs(ctx, tenant)
	return jobs, exportJobErr(err)
}

// RunJob runs the tenant's job name once, to its conclusion: it opens a
// run record, places the run's instances through the Placer with the
// job's full name as the group, at most Parallelism at once, and, each
// JobPoll, reads what the nodes' ReconcileJobs wrote of their exits. A
// failed instance is retried until the backoff limit is spent: under
// OnFailure on the placement it held, under Never placed anew. A run
// concludes succeeded once Completions instances exited zero, and failed
// once the backoff limit is spent, its active deadline passes, an instance
// cannot be placed, the job is undeployed or ctx ends.
//
// RunJob answers the concluded run; a failed run answers it together with
// an error that wraps ErrRunFailed and the cause. A run it could not open
// answers no run. RunJob launches nothing: the node an instance is placed
// on launches it.
func (p *Plane) RunJob(ctx context.Context, tenant, name string) (*JobRun, error) {
	if err := p.jobsServed("run", tenant, name); err != nil {
		return nil, err
	}
	job, cur, err := p.openRun(ctx, tenant, name)
	if err != nil {
		return nil, err
	}
	return p.driveRun(ctx, job, cur)
}

// openRun counts the run on the job record and creates its run record
// under the next id of the job's generation.
func (p *Plane) openRun(ctx context.Context, tenant, name string) (*Job, *storedRun, error) {
	for attempt := 0; ; attempt++ {
		st, err := p.store.loadJob(ctx, "run", tenant, name)
		if err != nil {
			return nil, nil, exportJobErr(err)
		}
		next := *st.job
		next.Runs++
		next.UpdatedAt = p.now()
		held, err := p.store.swapJob(ctx, "run", st, &next)
		if errors.Is(err, ErrConflict) && attempt < runUpdateAttempts {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		run := &JobRun{
			Tenant: tenant, Name: name, ID: runID(next.Generation, next.Runs), Generation: next.Generation,
			Phase: runRunning, StartedAt: p.now(),
		}
		cur, err := p.store.createRun(ctx, run)
		if err != nil {
			return nil, nil, exportJobErr(err)
		}
		return held.job, cur, nil
	}
}

// runController is one RunJob's state between its polls.
type runController struct {
	p   *Plane
	job *Job
	// released are the workload ids whose placements this controller
	// released.
	released map[string]bool
	// lastErr is the last transient failure, reported if the run is
	// abandoned.
	lastErr error
}

// driveRun advances the run each JobPoll until it concludes.
func (p *Plane) driveRun(ctx context.Context, job *Job, cur *storedRun) (*JobRun, error) {
	c := &runController{p: p, job: job, released: map[string]bool{}}
	tick := time.NewTicker(p.jobPoll)
	defer tick.Stop()
	for {
		if st, err := p.store.loadRun(ctx, "run", job.Tenant, job.Name, cur.run.ID); err == nil {
			cur = st
		} else {
			c.lastErr = err
		}
		st, cause := c.advance(ctx, cur)
		cur = st
		if cur.run.Phase.done() {
			return c.finish(ctx, cur, cause)
		}
		select {
		case <-ctx.Done():
			cause := ctx.Err()
			if c.lastErr != nil {
				cause = errors.Join(cause, fmt.Errorf("last error: %w", c.lastErr))
			}
			sctx, cancel := settleCtx(ctx)
			st, err := c.conclude(sctx, cur, nil, runFailed, "the run was abandoned: "+ctx.Err().Error())
			cancel()
			if err != nil {
				return cur.run, p.jobFail("run", job.Tenant, job.Name, cur.run.ID, ErrRunFailed, errors.Join(cause, err))
			}
			return c.finish(sctx, st, cause)
		case <-tick.C:
		}
	}
}

// finish releases the placements of every instance no node still runs and
// answers the concluded run. An instance still running is halted, and its
// placement released, by its node's ReconcileJobs. A release that fails is
// repeated while the settlement context lasts.
func (c *runController) finish(ctx context.Context, cur *storedRun, cause error) (*JobRun, error) {
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	c.releaseAll(sctx, cur.run)
	run := cur.run
	if run.Phase == runSucceeded {
		return run, nil
	}
	if cause == nil {
		cause = errors.New(run.Reason)
	}
	return run, c.p.jobFail("run", run.Tenant, run.Name, run.ID, ErrRunFailed, cause)
}

// advance acts once on the run as cur holds it: it concludes the run, or
// places the instances its parallelism leaves room for. It answers the
// run as written and, for a run it concluded on a placement failure, the
// engine's error.
func (c *runController) advance(ctx context.Context, cur *storedRun) (*storedRun, error) {
	p, m, r := c.p, &c.job.Manifest, cur.run
	if r.Phase.done() {
		return cur, nil
	}
	switch st, err := p.store.loadJob(ctx, "run", r.Tenant, r.Name); {
	case errors.Is(err, errJobNotFound) || (err == nil && st.job.Generation != r.Generation):
		return c.concludeOrKeep(ctx, cur, nil, runFailed, reasonUndeployed)
	case err != nil:
		c.lastErr = err
		return cur, nil
	}
	now := p.now()
	if d := m.ActiveDeadlineSeconds; d != nil && !now.Before(r.StartedAt.Add(time.Duration(*d)*time.Second)) {
		return c.concludeOrKeep(ctx, cur, nil, runFailed, fmt.Sprintf("the active deadline of %ds passed", *d))
	}
	cur = c.failLost(ctx, cur)
	r = cur.run
	succeeded, failed := tallyRun(r)
	if succeeded >= m.completionsOrDefault() {
		return c.concludeOrKeep(ctx, cur, nil, runSucceeded, "")
	}
	if limit := m.backoffLimitOrDefault(); failed > limit {
		return c.concludeOrKeep(ctx, cur, nil, runFailed,
			fmt.Sprintf("the backoff limit of %d is spent: %d instances failed", limit, failed))
	}
	placed, perr := c.place(ctx, r)
	if perr != nil && permanentPlacement(perr) {
		return c.concludeOrKeep(ctx, cur, placed, runFailed, "an instance could not be placed: "+perr.Error(), perr)
	}
	if perr != nil {
		c.lastErr = perr
	}
	if len(placed) == 0 {
		c.releaseIdle(ctx, cur.run)
		return cur, nil
	}
	st, _, err := p.updateRun(ctx, "run", cur, func(next *JobRun) bool {
		if next.Phase.done() {
			return false
		}
		next.Instances = append(next.Instances, placed...)
		return true
	})
	if err != nil {
		// The instances were placed but not recorded: release them, so
		// no placement outlives the run that never knew of it.
		c.lastErr = err
		sctx, cancel := settleCtx(ctx)
		defer cancel()
		for _, in := range placed {
			if err := c.releaseID(sctx, r.Tenant, in.ID); err != nil {
				c.lastErr = errors.Join(c.lastErr, err)
			}
		}
		return cur, nil
	}
	c.releaseIdle(ctx, st.run)
	return st, nil
}

// failLost fails every instance whose node was lost: its lease expired, or
// it registered again, so the instance's placement is orphaned. The
// placement is released first, so a retry is placed anew under either
// restart policy, and a release that fails leaves the instance to the next
// poll. An instance that may still run on the node is marked Lost, for the
// node to halt if it returns.
func (c *runController) failLost(ctx context.Context, cur *storedRun) *storedRun {
	tenant := cur.run.Tenant
	lost := map[string]bool{}
	for _, in := range cur.run.Instances {
		if in.Phase.done() {
			continue
		}
		// A live instance whose placement this controller released is one
		// found lost at an earlier poll that could not write it.
		if !c.released[in.ID] {
			held, err := c.p.placer.GetPlacement(ctx, tenant, in.ID)
			var nf *placement.PlacementNotFoundError
			if errors.As(err, &nf) {
				continue
			}
			if err != nil {
				c.lastErr = fmt.Errorf("read the placement of %s: %w", in.ID, err)
				continue
			}
			if !held.Orphaned {
				continue
			}
			if err := c.releaseID(ctx, tenant, in.ID); err != nil {
				c.lastErr = err
				continue
			}
		}
		lost[in.ID] = true
	}
	if len(lost) == 0 {
		return cur
	}
	now := c.p.now()
	st, _, err := c.p.updateRun(ctx, "run", cur, func(next *JobRun) bool {
		if next.Phase.done() {
			return false
		}
		changed := false
		for i := range next.Instances {
			in := &next.Instances[i]
			if in.Phase.done() || !lost[in.ID] {
				continue
			}
			in.Lost = in.Phase == instanceRunning
			in.Phase, in.Reason, in.FinishedAt = instanceFailed, reasonNodeLost, &now
			changed = true
		}
		return changed
	})
	if err != nil {
		c.lastErr = err
	}
	return st
}

// concludeOrKeep concludes the run, recording placed along with it; a
// conclusion that cannot be written keeps the run going, to be concluded
// at the next poll. cause, when given, is answered as the conclusion's
// cause.
func (c *runController) concludeOrKeep(ctx context.Context, cur *storedRun, placed []JobInstance, phase runPhase, reason string, cause ...error) (*storedRun, error) {
	st, err := c.conclude(ctx, cur, placed, phase, reason)
	if err != nil {
		c.lastErr = err
		if len(placed) > 0 {
			sctx, cancel := settleCtx(ctx)
			defer cancel()
			for _, in := range placed {
				if rerr := c.releaseID(sctx, cur.run.Tenant, in.ID); rerr != nil {
					c.lastErr = errors.Join(c.lastErr, rerr)
				}
			}
		}
		return cur, nil
	}
	return st, errors.Join(cause...)
}

// conclude writes the run's conclusion; an instance not yet launched is
// failed with it, never launched later.
func (c *runController) conclude(ctx context.Context, cur *storedRun, placed []JobInstance, phase runPhase, reason string) (*storedRun, error) {
	now := c.p.now()
	st, _, err := c.p.updateRun(ctx, "run", cur, func(next *JobRun) bool {
		if next.Phase.done() {
			return false
		}
		next.Instances = append(next.Instances, placed...)
		next.Phase, next.Reason, next.FinishedAt = phase, reason, &now
		for i := range next.Instances {
			if in := &next.Instances[i]; in.Phase == instancePlaced {
				in.Phase, in.Reason, in.FinishedAt = instanceFailed, reasonNotLaunched, &now
			}
		}
		return true
	})
	return st, err
}

// place places the instances the run's parallelism leaves room for: first
// the next attempt of each completion whose last attempt failed, then the
// first attempt of each completion not yet begun. It answers the instances
// placed, and the first placement error, after which it places no more.
func (c *runController) place(ctx context.Context, r *JobRun) ([]JobInstance, error) {
	m := &c.job.Manifest
	latest := map[int]JobInstance{}
	done := map[int]bool{}
	active := 0
	for _, in := range r.Instances {
		if l, ok := latest[in.Index]; !ok || in.Attempt > l.Attempt {
			latest[in.Index] = in
		}
		if in.Phase == instanceSucceeded {
			done[in.Index] = true
		}
		if !in.Phase.done() {
			active++
		}
	}
	room := m.parallelismOrDefault() - active
	var out []JobInstance
	add := func(in JobInstance) error {
		if room <= 0 {
			return nil
		}
		// A retry under OnFailure keeps the placement its failed attempt
		// held, unless it was released: then it is placed again.
		if in.Node == "" || c.released[in.ID] {
			req, err := m.PlacementRequest(in.ID)
			if err != nil {
				return err
			}
			res, err := c.p.placer.Place(ctx, r.Tenant, req)
			if err != nil {
				return err
			}
			if res == nil || res.Placement == nil || res.Placement.NodeID == "" {
				return fmt.Errorf("placement of %s answered no node", in.ID)
			}
			in.Node = res.Placement.NodeID
			delete(c.released, in.ID)
		}
		in.Phase = instancePlaced
		out = append(out, in)
		room--
		return nil
	}
	for idx := 0; idx < m.completionsOrDefault() && room > 0; idx++ {
		l, ok := latest[idx]
		if !ok || done[idx] || l.Phase != instanceFailed {
			continue
		}
		next := JobInstance{ID: l.ID, Index: idx, Attempt: l.Attempt + 1, Node: l.Node}
		if m.restartPolicyOrDefault() == RestartNever {
			next.ID, next.Node = instanceID(c.job, r, idx, next.Attempt), ""
		}
		if err := add(next); err != nil {
			return out, err
		}
	}
	for idx := 0; idx < m.completionsOrDefault() && room > 0; idx++ {
		if _, ok := latest[idx]; ok {
			continue
		}
		if err := add(JobInstance{ID: instanceID(c.job, r, idx, 0), Index: idx}); err != nil {
			return out, err
		}
	}
	return out, nil
}

// releaseIdle releases, while the run goes on, the placement of every
// workload id no attempt still needs: every instance under it has exited,
// and none is to be retried on it.
func (c *runController) releaseIdle(ctx context.Context, r *JobRun) {
	onFailure := c.job.Manifest.restartPolicyOrDefault() == RestartOnFailure
	succeeded := map[int]bool{}
	for _, in := range r.Instances {
		if in.Phase == instanceSucceeded {
			succeeded[in.Index] = true
		}
	}
	for id, last := range idle(r) {
		if onFailure && last.Phase == instanceFailed && !succeeded[last.Index] {
			continue
		}
		if err := c.releaseID(ctx, r.Tenant, id); err != nil {
			c.lastErr = err
		}
	}
}

// release releases, once the run concluded, the placement of every
// workload id no instance still runs under. It answers the releases that
// failed.
func (c *runController) release(ctx context.Context, r *JobRun) error {
	var errs []error
	for id := range idle(r) {
		if err := c.releaseID(ctx, r.Tenant, id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// releaseAll repeats release each JobPoll until every placement is
// released or ctx ends; what is then still held is logged.
func (c *runController) releaseAll(ctx context.Context, r *JobRun) {
	tick := time.NewTicker(c.p.jobPoll)
	defer tick.Stop()
	for {
		err := c.release(ctx, r)
		if err == nil {
			return
		}
		select {
		case <-ctx.Done():
			slog.WarnContext(ctx, "serviceplane: a concluded job run still holds placements",
				"tenant", r.Tenant, "job", r.Name, "run", r.ID, "error", err)
			return
		case <-tick.C:
		}
	}
}

// releaseID releases id's placement once; a placement already gone is
// released.
func (c *runController) releaseID(ctx context.Context, tenant, id string) error {
	if c.released[id] {
		return nil
	}
	if err := releasePlacement(ctx, c.p.placer, tenant, id); err != nil {
		return err
	}
	c.released[id] = true
	return nil
}

// releasePlacement releases id's placement; one already gone is released.
func releasePlacement(ctx context.Context, placer Placer, tenant, id string) error {
	err := placer.Release(ctx, tenant, id)
	var nf *placement.PlacementNotFoundError
	if err == nil || errors.As(err, &nf) {
		return nil
	}
	return fmt.Errorf("release the placement of %s: %w", id, err)
}

// idle answers each workload id of the run every instance of which has
// exited, with its last attempt.
func idle(r *JobRun) map[string]JobInstance {
	out := map[string]JobInstance{}
	live := map[string]bool{}
	for _, in := range r.Instances {
		if !in.Phase.done() {
			live[in.ID] = true
		}
		if l, ok := out[in.ID]; !ok || in.Attempt >= l.Attempt {
			out[in.ID] = in
		}
	}
	for id := range live {
		delete(out, id)
	}
	return out
}

// permanentPlacement reports whether a placement error fails the run: the
// engine found no node, refused the request or holds the workload on a
// node it must leave. A store or contention failure is retried.
func permanentPlacement(err error) bool {
	var (
		nf *placement.NoFeasibleNodeError
		ir *placement.InvalidRequestError
		pc *placement.PlacementConflictError
		me *ManifestError
	)
	return errors.As(err, &nf) || errors.As(err, &ir) || errors.As(err, &pc) || errors.As(err, &me)
}

// instanceID is the workload id an instance is placed under: the job's
// full name, the run's id and the completion's index; an attempt after the
// first is suffixed with its number (only RestartNever places one anew).
func instanceID(job *Job, r *JobRun, index, attempt int) string {
	id := fmt.Sprintf("%s-%s-%d", job.Manifest.FullName(), r.ID, index)
	if attempt > 0 {
		id += fmt.Sprintf("-a%d", attempt)
	}
	return id
}

// instanceSlot names an attempt's container slot: one per attempt, so a
// retry never meets the container of the attempt before it.
func instanceSlot(r *JobRun, in *JobInstance) string {
	return fmt.Sprintf("%s-%d-%d", r.ID, in.Index, in.Attempt)
}

// tallyRun counts the run's instances that exited zero and those failed.
func tallyRun(r *JobRun) (succeeded, failed int) {
	for _, in := range r.Instances {
		switch in.Phase {
		case instanceSucceeded:
			succeeded++
		case instanceFailed:
			failed++
		}
	}
	return succeeded, failed
}

// updateRun applies fn to a copy of the run and writes it; losing the
// store's arbitration reads the run again and applies fn to that. fn
// answers false to write nothing. The counts are kept with the instances.
func (p *Plane) updateRun(ctx context.Context, op string, cur *storedRun, fn func(*JobRun) bool) (*storedRun, bool, error) {
	for attempt := 0; ; attempt++ {
		next := *cur.run
		next.Instances = append([]JobInstance(nil), cur.run.Instances...)
		if !fn(&next) {
			return cur, false, nil
		}
		next.Succeeded, next.Failed = tallyRun(&next)
		st, err := p.store.swapRun(ctx, op, cur, &next)
		if err == nil {
			return st, true, nil
		}
		if !errors.Is(err, ErrConflict) || attempt >= runUpdateAttempts {
			return cur, false, err
		}
		fresh, lerr := p.store.loadRun(ctx, op, cur.run.Tenant, cur.run.Name, cur.run.ID)
		if lerr != nil {
			return cur, false, errors.Join(err, lerr)
		}
		cur = fresh
	}
}

// updateInstance applies fn to the instance of attempt attempt under id,
// through updateRun.
func (p *Plane) updateInstance(ctx context.Context, cur *storedRun, id string, attempt int, fn func(*JobRun, *JobInstance) bool) (*storedRun, bool, error) {
	return p.updateRun(ctx, "reconcile", cur, func(r *JobRun) bool {
		for i := range r.Instances {
			if in := &r.Instances[i]; in.ID == id && in.Attempt == attempt {
				return fn(r, in)
			}
		}
		return false
	})
}

// ReconcileJobs is a node's tick of the job runs: it launches the
// instances placed on the plane's Node, writes the exit of each it runs,
// and halts the ones whose run concluded or whose job was undeployed,
// releasing their placements. It halts, too, an instance the run failed
// while this node was lost, which changes nothing of the run's result. It
// touches no instance placed on another node. A plane that runs no jobs has nothing to reconcile.
func (p *Plane) ReconcileJobs(ctx context.Context) error {
	if p.placer == nil {
		return nil
	}
	runs, err := p.store.listAllRuns(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range runs {
		local := false
		for _, in := range r.Instances {
			if in.Node == p.node && (in.Lost || !in.Phase.done()) {
				local = true
				break
			}
		}
		if !local {
			continue
		}
		if err := p.reconcileRun(ctx, r.Tenant, r.Name, r.ID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// reconcileRun acts on the instances of one run that run on this node.
func (p *Plane) reconcileRun(ctx context.Context, tenant, name, id string) error {
	cur, err := p.store.loadRun(ctx, "reconcile", tenant, name, id)
	if err != nil {
		return exportJobErr(err)
	}
	var job *Job
	switch st, err := p.store.loadJob(ctx, "reconcile", tenant, name); {
	case err == nil && st.job.Generation == cur.run.Generation:
		job = st.job
	case err != nil && !errors.Is(err, errJobNotFound):
		return err
	}
	stop := job == nil || cur.run.Phase.done()
	waiter, ok := p.launcher.(ExitWaiter)
	if !ok {
		return p.jobFail("reconcile", tenant, name, id, ErrConfig, errors.New("this plane's launcher reports no exits"))
	}
	var errs []error
	for _, in := range append([]JobInstance(nil), cur.run.Instances...) {
		if in.Node != p.node || (in.Phase.done() && !in.Lost) {
			continue
		}
		svc := p.instanceService(job, cur.run, &in)
		var st *storedRun
		switch {
		case in.Lost:
			if err = p.launcher.Halt(ctx, svc); err != nil {
				err = fmt.Errorf("halt the lost %s: %w", in.ID, err)
				break
			}
			st, _, err = p.updateInstance(ctx, cur, in.ID, in.Attempt, func(_ *JobRun, x *JobInstance) bool {
				was := x.Lost
				x.Lost = false
				return was
			})
		case stop && in.Phase == instancePlaced:
			st, err = p.stopInstance(ctx, cur, &in, reasonNotLaunched)
		case stop:
			if err = p.launcher.Halt(ctx, svc); err != nil {
				err = fmt.Errorf("halt %s: %w", in.ID, err)
				break
			}
			st, err = p.stopInstance(ctx, cur, &in, reasonHalted)
		case in.Phase == instancePlaced:
			st, err = p.launchInstance(ctx, cur, &in, svc)
		default:
			st, err = p.observeInstance(ctx, waiter, cur, &in, svc)
		}
		if st != nil {
			cur = st
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// launchInstance claims a placed instance as running, then launches it. A
// launch that fails is halted, so nothing it left behind stays, and fails
// the instance; the run's controller retries it within the backoff limit.
func (p *Plane) launchInstance(ctx context.Context, cur *storedRun, in *JobInstance, svc *Service) (*storedRun, error) {
	now := p.now()
	st, claimed, err := p.updateInstance(ctx, cur, in.ID, in.Attempt, func(r *JobRun, x *JobInstance) bool {
		if r.Phase.done() || x.Phase != instancePlaced {
			return false
		}
		x.Phase, x.StartedAt = instanceRunning, &now
		return true
	})
	if err != nil || !claimed {
		return st, err
	}
	lerr := p.launchEnforced(ctx, svc)
	if lerr == nil {
		return st, nil
	}
	reason := "launch failed: " + lerr.Error()
	if herr := p.launcher.Halt(ctx, svc); herr != nil {
		// The instance stays running on the record, so the next tick
		// halts what the launch left.
		return st, errors.Join(fmt.Errorf("launch %s: %w", in.ID, lerr), fmt.Errorf("halt %s: %w", in.ID, herr))
	}
	running := *in
	running.Phase = instanceRunning
	st, err = p.settleInstance(ctx, st, &running, instanceFailed, nil, reason)
	return st, errors.Join(fmt.Errorf("launch %s: %w", in.ID, lerr), err)
}

// observeInstance reads a running instance's exit; one that exited is
// halted, which removes its container and credentials, and then its exit
// is written. A halt that fails writes nothing, so the next tick reads the
// exit again and halts again.
func (p *Plane) observeInstance(ctx context.Context, waiter ExitWaiter, cur *storedRun, in *JobInstance, svc *Service) (*storedRun, error) {
	status, err := waiter.Wait(ctx, svc)
	if errors.Is(err, ErrInstanceGone) {
		return p.settleInstance(ctx, cur, in, instanceFailed, nil, reasonGone)
	}
	if err != nil {
		return cur, fmt.Errorf("wait %s: %w", in.ID, err)
	}
	if !status.Exited {
		return cur, nil
	}
	if err := p.launcher.Halt(ctx, svc); err != nil {
		return cur, fmt.Errorf("halt the exited %s: %w", in.ID, err)
	}
	phase := instanceSucceeded
	if status.Code != 0 {
		phase = instanceFailed
	}
	code := status.Code
	return p.settleInstance(ctx, cur, in, phase, &code, fmt.Sprintf("exited %d", code))
}

// settleInstance writes the end of an instance whose run goes on, if it is
// still where in found it. Once the run concluded it writes nothing: the
// instance stays running on the record, and the next tick halts it and
// releases its placement.
func (p *Plane) settleInstance(ctx context.Context, cur *storedRun, in *JobInstance, phase instancePhase, code *int, reason string) (*storedRun, error) {
	return p.writeInstanceEnd(ctx, cur, in, phase, code, reason, false)
}

// stopInstance releases the placement of an instance that no longer runs
// and whose run concluded or whose job is gone, then writes its end. A
// release that fails writes nothing, so the next tick releases it again.
func (p *Plane) stopInstance(ctx context.Context, cur *storedRun, in *JobInstance, reason string) (*storedRun, error) {
	if err := releasePlacement(ctx, p.placer, cur.run.Tenant, in.ID); err != nil {
		return cur, err
	}
	return p.writeInstanceEnd(ctx, cur, in, instanceFailed, nil, reason, true)
}

// writeInstanceEnd writes the instance's end, if it is still where in found
// it. A run that concluded is written only when concluded is true.
func (p *Plane) writeInstanceEnd(ctx context.Context, cur *storedRun, in *JobInstance, phase instancePhase, code *int, reason string, concluded bool) (*storedRun, error) {
	now := p.now()
	st, _, err := p.updateInstance(ctx, cur, in.ID, in.Attempt, func(r *JobRun, x *JobInstance) bool {
		if x.Phase != in.Phase || (r.Phase.done() && !concluded) {
			return false
		}
		x.Phase, x.ExitCode, x.Reason, x.FinishedAt = phase, code, reason, &now
		return true
	})
	return st, err
}

// instanceService is the launcher's view of one attempt: the job's unit
// under the job's tenant and name, in a slot of its own on its node. With
// no job (it was undeployed), only what a halt needs is set.
func (p *Plane) instanceService(job *Job, r *JobRun, in *JobInstance) *Service {
	svc := &Service{
		Tenant: r.Tenant, Name: r.Name, State: StateRunning, Node: in.Node,
		Slot: instanceSlot(r, in), Generation: r.Generation,
	}
	if job != nil {
		svc.Manifest = job.Manifest.Manifest
	} else {
		svc.Manifest.Tenant, svc.Manifest.Name = r.Tenant, r.Name
	}
	return svc
}
