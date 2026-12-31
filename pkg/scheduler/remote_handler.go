package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// =============================================================================
// Remote handlers (go-quicbaas#1955)
// =============================================================================
//
// A handler registers in-process (RegisterHandler), so a client that reaches
// the scheduler over the wire had nothing to register on: every firing of its
// job failed with HandlerNotFoundError. A remote-backed node renewing its own
// certificate on a schedule never renewed it.
//
// A job whose handler is named RemoteHandlerPrefix+<name> is executed by a
// worker that PULLS its runs instead. The engine fires it as any job — the
// firing claim, the Running transition and the job's timeout are unchanged —
// and then waits for the run's result instead of calling a function:
//
//   - ListRemoteRuns returns the open runs of the named handlers, read from
//     the job store, so a worker can ask any node.
//   - CompleteRemoteRun reports one run's result. On the node that fired the
//     run the result is handed to the waiting execution, which records it
//     exactly as a local handler's (success, error, timeout). On another
//     node of a cluster it is concluded through the run guard (RunConcluder)
//     and recorded there; the firing node's own timeout then loses the guard
//     and writes nothing.
//
// A run is named by its RemoteRunRef — the job, its tenant and its running
// transition — so a result for an earlier run of the job, or one already
// concluded, is refused rather than recorded against the wrong run. The
// firing a run is listed under is never part of its name: a schedule update
// moves the firing of a job while its run is still running.

// RemoteHandlerPrefix marks a job handler executed by a remote worker.
const RemoteHandlerPrefix = "remote:"

// IsRemoteHandler reports whether a job handler name is executed remotely.
func IsRemoteHandler(handler string) bool {
	return strings.HasPrefix(handler, RemoteHandlerPrefix) && len(handler) > len(RemoteHandlerPrefix)
}

// RemoteRunRef names one run of a remotely handled job by its job, tenant
// and running transition (StartedAt). Firing is the firing the run is listed
// under, for the log; it is never compared, because a schedule update moves
// it while the run is still running (the same rule as RunConclusion).
type RemoteRunRef struct {
	JobID     uint64    `json:"job_id"`
	TenantID  string    `json:"tenant_id,omitempty"`
	Firing    time.Time `json:"firing"`
	StartedAt time.Time `json:"started_at"`
}

// RemoteRun is an open run handed to a remote worker.
type RemoteRun struct {
	RemoteRunRef
	Name    string          `json:"name"`
	Handler string          `json:"handler"`
	Payload json.RawMessage `json:"payload,omitempty"`
	// Deadline is when the engine stops waiting and records the run as
	// timed out; a result reported after it is refused.
	Deadline time.Time `json:"deadline"`
}

// ErrRemoteRunNotOpen is returned by CompleteRemoteRun when the named run is
// not open: the job is not running that run, or it was already concluded.
var ErrRemoteRunNotOpen = errors.New("remote run is not open")

// ErrNotRemoteHandler is returned when a name is not a remote handler name.
var ErrNotRemoteHandler = errors.New("handler is not a remote handler")

// RemoteRunNotOpenError carries the run a refused completion named.
type RemoteRunNotOpenError struct {
	Ref    RemoteRunRef
	Reason string
}

func (e RemoteRunNotOpenError) Error() string {
	return "remote run of job " + strconv.FormatUint(e.Ref.JobID, 10) + " is not open: " + e.Reason
}

// Unwrap lets errors.Is match ErrRemoteRunNotOpen.
func (e RemoteRunNotOpenError) Unwrap() error { return ErrRemoteRunNotOpen }

// remoteOutcome is a remote worker's report of a run.
type remoteOutcome struct {
	result *JobResult
	err    error
	reply  chan error // buffered 1; answered once the outcome is recorded
}

// remoteWaiter is the execution of a remote run waiting on its result. It is
// open until it receives a result or its wait ends; a result offered after
// that is refused, so a result is never accepted and then discarded.
type remoteWaiter struct {
	ref      RemoteRunRef
	deadline time.Time // the run's timeout; no completion is accepted after it

	mu       sync.Mutex
	closed   bool
	accepted bool               // a result was delivered (set with closed)
	outcome  chan remoteOutcome // buffered 1
	reply    chan error         // the accepted result's answer channel, until answered
}

// deliver hands the waiting execution its result, reporting false when the
// wait has already ended.
func (w *remoteWaiter) deliver(o remoteOutcome) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return false
	}
	w.closed = true
	w.accepted = true
	w.reply = o.reply
	w.outcome <- o
	return true
}

// answer tells the completion whose result was delivered how its recording
// ended. It answers at most once.
func (w *remoteWaiter) answer(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.reply != nil {
		w.reply <- err
		w.reply = nil
	}
}

// close ends the wait; it reports false when a result was delivered first.
func (w *remoteWaiter) close() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return false
	}
	w.closed = true
	return true
}

// delivered reports whether the wait ended with a result rather than by
// close.
func (w *remoteWaiter) delivered() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.accepted
}

func runRefOf(job *Job) RemoteRunRef {
	return RemoteRunRef{JobID: job.ID, TenantID: JobTenantID(job), Firing: job.NextRun, StartedAt: runStartedAt(job)}
}

// runStartedAt is the identity of the job's current run: the instant of its
// Running transition. A record written before RunStartedAt existed falls back
// to UpdatedAt, the only evidence it has.
// remoteRunPageSize is how many running jobs ListRemoteRuns reads from
// storage per page.
const remoteRunPageSize = 100

func runStartedAt(job *Job) time.Time {
	if !job.RunStartedAt.IsZero() {
		return job.RunStartedAt
	}
	return job.UpdatedAt
}

func (r RemoteRunRef) names(job *Job) bool {
	return job.ID == r.JobID && runStartedAt(job).Equal(r.StartedAt)
}

func (r RemoteRunRef) same(o RemoteRunRef) bool {
	return r.JobID == o.JobID && r.TenantID == o.TenantID && r.StartedAt.Equal(o.StartedAt)
}

// openRemoteRun registers the waiting execution of the run job is now
// Running. It is called after the Running write, under the stripe lock that
// write was made under. A worker reads the store without that lock, so it can
// see the run before it is registered here; a completion that finds no waiter
// looks again under the lock (waiterOf), and then finds the run open.
func (s *SchedulerEngine) openRemoteRun(job *Job) *remoteWaiter {
	w := &remoteWaiter{ref: runRefOf(job), deadline: s.runDeadline(job), outcome: make(chan remoteOutcome, 1)}
	s.remoteRuns.Store(runKeyOf(job), w)
	return w
}

// remoteHandler is the JobHandler of a remote run: it waits for the worker's
// result until the execution's context ends (the job's timeout, or the
// engine stopping), and then returns what the existing outcome paths record.
// executeJob also ends the wait itself, before it records a timeout or an
// interruption, so a result is never accepted after the run's outcome was
// decided; this goroutine's own close is then a no-op.
func (s *SchedulerEngine) remoteHandler(w *remoteWaiter) JobHandler {
	return func(ctx context.Context, _ *Job) (*JobResult, error) {
		defer s.remoteRuns.CompareAndDelete(runKey{TenantID: w.ref.TenantID, JobID: w.ref.JobID}, w)
		select {
		case o := <-w.outcome:
			return o.result, o.err
		case <-ctx.Done():
			// executeJob may have closed the wait first, with no result:
			// receive only when a result was actually delivered, or this
			// goroutine (and the deferred cleanup) would block forever.
			w.close()
			if w.delivered() {
				o := <-w.outcome
				return o.result, o.err
			}
			return nil, ctx.Err()
		}
	}
}

// awaitRemoteRetry keeps a remote run open after the write of a worker's
// outcome failed on a standalone engine, which has no other path to conclude
// it: the stored job is still Running, so the worker's retry of the same
// result is delivered here, under the run's identity and deadline, and
// recorded from the run as it started (base). It returns once an outcome is
// durable, or at the deadline (the run times out) or when the engine stops
// (the run is interrupted), with no retry delivered. w is the run's waiter,
// already installed (reopenRemoteRun) before the failed report was answered.
func (s *SchedulerEngine) awaitRemoteRetry(ctx context.Context, base Job, startedAt time.Time, w *remoteWaiter, timeout time.Duration) {
	key := runKey{TenantID: w.ref.TenantID, JobID: w.ref.JobID}
	for {
		timer := time.NewTimer(time.Until(w.deadline))
		var (
			o   remoteOutcome
			got bool
		)
		select {
		case o = <-w.outcome:
			got = true
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
		if !got {
			// A result delivered as the wait ended is still the outcome.
			w.close()
			if w.delivered() {
				o, got = <-w.outcome, true
			}
		}
		s.remoteRuns.CompareAndDelete(key, w)

		job := base
		exec := &JobExecution{JobID: job.ID, TenantID: JobTenantID(&job), Status: JobStatusRunning, StartedAt: startedAt}
		res := &ownRunResult{}
		// A standalone engine has no guard: its write is the outcome.
		own, _ := ctx.Value(ownRunKey{}).(ownRun)
		res.won = own.run == nil
		own.result = res
		runCtx := withOwnRun(ctx, own)
		switch {
		case !got && ctx.Err() != nil:
			s.handleInterruptedRun(runCtx, &job, exec)
			return
		case !got:
			s.handleJobTimeout(runCtx, &job, exec, timeout)
			return
		case o.err != nil:
			s.handleJobError(runCtx, &job, exec, o.err)
		default:
			s.handleJobSuccess(runCtx, &job, exec, o.result)
		}
		if res.err == nil {
			w.answer(remoteAnswer(w.ref, res, false))
			return
		}
		// The run is reopened before the failed report is answered, so a
		// worker that retries the moment it is told finds the run open.
		next := s.reopenRemoteRun(w)
		w.answer(remoteAnswer(w.ref, res, false))
		w = next
	}
}

// reopenRemoteRun installs a fresh waiter for the run prev waited on, with
// the same reference and deadline, for a report that is to be taken again.
func (s *SchedulerEngine) reopenRemoteRun(prev *remoteWaiter) *remoteWaiter {
	w := &remoteWaiter{ref: prev.ref, deadline: prev.deadline, outcome: make(chan remoteOutcome, 1)}
	s.remoteRuns.Store(runKey{TenantID: prev.ref.TenantID, JobID: prev.ref.JobID}, w)
	return w
}

// ListRemoteRuns returns the open runs of the named remote handlers in a
// tenant. An empty tenant lists system-owned runs.
func (s *SchedulerEngine) ListRemoteRuns(ctx context.Context, tenantID string, handlers []string) ([]*RemoteRun, error) {
	wanted := make(map[string]bool, len(handlers))
	for _, handler := range handlers {
		if !IsRemoteHandler(handler) {
			return nil, ErrNotRemoteHandler
		}
		wanted[handler] = true
	}
	if len(wanted) == 0 {
		return nil, nil
	}
	// The tenant's own namespace: storage scans a tenant's jobs only when the
	// query names its owner, and the system namespace otherwise. The query
	// does not filter on the job's Handler: a run is offered by the handler
	// it started with (runHandlerOf), which an update to Handler during the
	// run does not change.
	query := &JobQuery{Status: JobStatusRunning, Limit: remoteRunPageSize}
	if tenantID != "" {
		query.OwnerType, query.OwnerID = OwnerTypeTenant, tenantID
	}
	var runs []*RemoteRun
	// Page through every running job: expired runs ahead of live ones in
	// storage order must not hide the live ones.
	for {
		jobs, cursor, err := s.ListJobsWithCursor(ctx, query)
		if err != nil {
			return nil, err
		}
		for _, job := range jobs {
			handler := runHandlerOf(job)
			if job.Status != JobStatusRunning || !wanted[handler] || JobTenantID(job) != tenantID {
				continue
			}
			deadline := s.runDeadline(job)
			if time.Now().After(deadline) {
				continue // expired: no completion of it would be accepted
			}
			runs = append(runs, &RemoteRun{
				RemoteRunRef: runRefOf(job),
				Name:         job.Name,
				Handler:      handler,
				Payload:      runPayloadOf(job),
				Deadline:     deadline,
			})
		}
		if cursor == "" {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		query.Cursor = cursor
	}
	return runs, nil
}

// runHandlerOf is the handler the job's current run executes: the one fixed
// at its Running transition, or the job's Handler on a record written before
// RunHandler existed.
func runHandlerOf(job *Job) string {
	if job.RunHandler != "" {
		return job.RunHandler
	}
	return job.Handler
}

// runPayloadOf is the payload the job's current run executes, fixed with
// its handler at the Running transition.
func runPayloadOf(job *Job) json.RawMessage {
	if job.RunHandler != "" {
		return job.RunPayload
	}
	return job.Payload
}

// CompleteRemoteRun reports the result of one remote run: result on success,
// or runErr when the worker's handler failed. A refused completion returns a
// RemoteRunNotOpenError, and records nothing. On the firing node the call
// returns once the run's outcome is written, with that write's result: a
// refusal when another writer concluded the run, and a storage error when
// the write failed.
func (s *SchedulerEngine) CompleteRemoteRun(ctx context.Context, ref RemoteRunRef, result *JobResult, runErr error) error {
	outcome := remoteOutcome{result: result, err: runErr}
	w, err := s.waiterOf(ref)
	if err != nil {
		return err
	}
	if w == nil {
		return s.completeRemoteRunElsewhere(ctx, ref, outcome)
	}
	if time.Now().After(w.deadline) {
		return RemoteRunNotOpenError{Ref: ref, Reason: "the run's deadline passed"}
	}
	outcome.reply = make(chan error, 1)
	if !w.deliver(outcome) {
		return RemoteRunNotOpenError{Ref: ref, Reason: "the run already ended"}
	}
	select {
	case err := <-outcome.reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// waiterOf returns the execution on this engine that waits on the run ref
// names, or nil when none does. The Running write and the registration of the
// waiter happen under the job's stripe lock, so when the first lookup finds
// none, a second one under that lock finds the waiter of every run that was
// already stored as Running. The lock is released before the caller delivers
// a result: the execution takes it to record the outcome.
func (s *SchedulerEngine) waiterOf(ref RemoteRunRef) (*remoteWaiter, error) {
	w, err := s.registeredWaiter(ref)
	if w != nil || err != nil {
		return w, err
	}
	lock := s.jobLock(ref.JobID)
	lock.Lock()
	defer lock.Unlock()
	return s.registeredWaiter(ref)
}

// registeredWaiter is the waiter registered for the run ref names, or nil
// when the job has none or it waits on another run.
func (s *SchedulerEngine) registeredWaiter(ref RemoteRunRef) (*remoteWaiter, error) {
	v, ok := s.remoteRuns.Load(runKey{TenantID: ref.TenantID, JobID: ref.JobID})
	if !ok {
		return nil, nil
	}
	w, ok := v.(*remoteWaiter)
	if !ok {
		return nil, fmt.Errorf("scheduler: open remote run of job %d is a %T, not a *remoteWaiter", ref.JobID, v)
	}
	if !w.ref.same(ref) {
		return nil, nil
	}
	return w, nil
}

// completeRemoteRunElsewhere concludes a run another node fired. Only a
// clustered engine with the run guard can: without it there is no other node
// to have fired the run, and nothing could arbitrate this write against the
// firing node's own.
func (s *SchedulerEngine) completeRemoteRunElsewhere(ctx context.Context, ref RemoteRunRef, o remoteOutcome) error {
	if s.concluder == nil {
		return RemoteRunNotOpenError{Ref: ref, Reason: "no execution on this engine is waiting on it"}
	}
	// The job is read, validated and concluded under the stripe lock
	// persistJobOutcome concludes under, so this result never races that
	// conclusion, or another completion, on the same node.
	lock := s.jobLock(ref.JobID)
	lock.Lock()
	job, err := s.storage.GetJob(ctx, ref.JobID, ref.TenantID)
	if err != nil || job == nil {
		lock.Unlock()
		if err == nil || isJobNotFound(err) {
			return RemoteRunNotOpenError{Ref: ref, Reason: "the job does not exist"}
		}
		s.storageErrors.Add(1)
		return ErrStorageError{Op: "CompleteRemoteRun", Cause: err}
	}
	if job.Status != JobStatusRunning || !IsRemoteHandler(runHandlerOf(job)) || !ref.names(job) {
		lock.Unlock()
		return RemoteRunNotOpenError{Ref: ref, Reason: "the job is not running that run"}
	}
	if time.Now().After(s.runDeadline(job)) {
		lock.Unlock()
		return RemoteRunNotOpenError{Ref: ref, Reason: "the run's deadline passed"}
	}
	// The firing node's own execution still owns the run while its started
	// run is recorded: its wait ended (the timeout) and it is concluding the
	// run now.
	if v, ok := s.startedRuns.Load(runKeyOf(job)); ok {
		started, ok := v.(RunConclusion)
		if !ok {
			lock.Unlock()
			return fmt.Errorf("scheduler: started run of job %d is a %T, not a RunConclusion", job.ID, v)
		}
		if started.StartedAt.Equal(ref.StartedAt) {
			lock.Unlock()
			return RemoteRunNotOpenError{Ref: ref, Reason: "the run already ended"}
		}
	}
	lock.Unlock()
	// The outcome is written by the guarded transition (persistJobOutcome),
	// which concludes the run once: a repeated completion, the firing node's
	// own conclusion or a recovery that got there first finds the run
	// concluded and loses, and a deleted job is not recreated.
	res := &ownRunResult{}
	ctx = withOwnRun(ctx, ownRun{
		run:    &RunConclusion{JobID: job.ID, TenantID: JobTenantID(job), Firing: ref.Firing, StartedAt: ref.StartedAt},
		result: res,
	})
	exec := &JobExecution{JobID: job.ID, TenantID: JobTenantID(job), Status: JobStatusRunning, StartedAt: ref.StartedAt}
	if o.err != nil {
		s.handleJobError(ctx, job, exec, o.err)
	} else {
		s.handleJobSuccess(ctx, job, exec, o.result)
	}
	return remoteAnswer(ref, res, false)
}

// remoteAnswer is what a remote completion is told once its result was
// recorded: res is the guarded conclusion's outcome (nil only when no worker
// waits on the run); its err is a write of the outcome or its history that
// failed, and a history record kept pending on the job is recorded. And
// interrupted means the engine
// stopped before the result could be recorded.
func remoteAnswer(ref RemoteRunRef, res *ownRunResult, interrupted bool) error {
	switch {
	case interrupted:
		return RemoteRunNotOpenError{Ref: ref, Reason: "the engine stopped before the result was recorded"}
	case res == nil:
		return nil
	case res.err != nil:
		return ErrStorageError{Op: "CompleteRemoteRun", Cause: res.err}
	case !res.won:
		return RemoteRunNotOpenError{Ref: ref, Reason: "another writer concluded the run"}
	}
	return nil
}

// runDeadline is when the job's current run times out: its start plus the
// effective timeout fixed at its Running transition. The deadline is fixed for
// the run: an update to the job's Timeout while it runs does not move it.
func (s *SchedulerEngine) runDeadline(job *Job) time.Time {
	return runStartedAt(job).Add(s.runTimeout(job))
}

// runTimeout is the effective timeout of the job's current run: the one fixed
// at its Running transition, or, on a record written before that was kept,
// the job's Timeout or the engine default.
func (s *SchedulerEngine) runTimeout(job *Job) time.Duration {
	if job.RunTimeout > 0 {
		return job.RunTimeout
	}
	if job.Timeout != 0 {
		return job.Timeout
	}
	return s.config.DefaultTimeout
}
