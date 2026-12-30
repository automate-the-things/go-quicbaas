package scheduler

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const remoteRenew = RemoteHandlerPrefix + "renew-cert/node-a"

func remoteJob(timeout time.Duration) *Job {
	now := time.Now().Truncate(time.Second)
	return &Job{
		Name:      "renew-cert",
		OwnerType: OwnerTypeTenant,
		OwnerID:   "tenant-a",
		Type:      JobTypeRecurring,
		Schedule:  "0 * * * *",
		Handler:   remoteRenew,
		Payload:   []byte(`{"node":"node-a"}`),
		Timeout:   timeout,
		Status:    JobStatusPending,
		NextRun:   now,
		UpdatedAt: now.Add(-time.Minute),
	}
}

// fire runs one execution of job on engine and returns a channel closed when
// the execution has recorded its outcome.
func fire(engine *SchedulerEngine, job *Job) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		engine.executeJob(context.Background(), copyJob(job), time.Time{})
	}()
	return done
}

// openRun polls the engine for the job's open remote run, as a worker does.
func openRun(t *testing.T, engine *SchedulerEngine, jobID uint64) *RemoteRun {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runs, err := engine.ListRemoteRuns(context.Background(), "tenant-a", []string{remoteRenew})
		if err != nil {
			t.Fatalf("ListRemoteRuns: %v", err)
		}
		for _, run := range runs {
			if run.JobID == jobID {
				return run
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("job %d never opened a remote run", jobID)
	return nil
}

func waitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the execution never recorded an outcome")
	}
}

func history(t *testing.T, storage *mockJobStorage, jobID uint64) []*JobExecution {
	t.Helper()
	executions, err := storage.GetExecutions(context.Background(), jobID, "", 10)
	if err != nil {
		t.Fatalf("GetExecutions: %v", err)
	}
	return executions
}

// TestRemoteHandler_TheWorkerCompletesTheRun is go-quicbaas#1955: a job whose
// handler no process of the server registers is run by a worker that pulls
// it. Before, the firing failed with HandlerNotFoundError, every time.
func TestRemoteHandler_TheWorkerCompletesTheRun(t *testing.T) {
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	job := seedRunningJob(t, storage, remoteJob(time.Minute))

	done := fire(engine, job)
	run := openRun(t, engine, job.ID)
	if run.Handler != remoteRenew || string(run.Payload) != `{"node":"node-a"}` || run.TenantID != "tenant-a" {
		t.Fatalf("the worker was handed %+v", run)
	}
	if err := engine.CompleteRemoteRun(context.Background(), run.RemoteRunRef, &JobResult{Success: true, Message: "renewed"}, nil); err != nil {
		t.Fatalf("CompleteRemoteRun: %v", err)
	}
	waitDone(t, done)

	stored := storedJob(t, storage, job.ID)
	if stored.Status != JobStatusPending || stored.RunCount != 1 || stored.FailCount != 0 {
		t.Fatalf("STORED job is %s, %d runs, %d failures: want pending, 1 run, none failed",
			stored.Status, stored.RunCount, stored.FailCount)
	}
	if !stored.NextRun.After(job.NextRun) {
		t.Fatalf("the recurring job did not move on to its next firing: %s", stored.NextRun)
	}
	executions := history(t, storage, job.ID)
	if len(executions) != 1 || executions[0].Status != JobStatusCompleted || executions[0].Output != "renewed" {
		t.Fatalf("history is %+v, want one completed run with the worker's message", executions)
	}
}

// TestRemoteHandler_AListedRunTakesItsResultBeforeItsExecutionWaits: a worker
// can list a run from the moment it is stored as Running, before its execution
// waits on the result. A result reported in between is taken, and recorded
// once.
func TestRemoteHandler_AListedRunTakesItsResultBeforeItsExecutionWaits(t *testing.T) {
	for name, newEngine := range map[string]func(*testing.T) (*SchedulerEngine, *mockJobStorage){
		"standalone": func(*testing.T) (*SchedulerEngine, *mockJobStorage) {
			storage := newMockJobStorage()
			return New(DefaultConfig(), storage), storage
		},
		"clustered": func(t *testing.T) (*SchedulerEngine, *mockJobStorage) {
			storage := newConcludingStorage()
			return clusteredNode(t, storage, "node-1"), storage.mockJobStorage
		},
	} {
		t.Run(name, func(t *testing.T) {
			engine, storage := newEngine(t)
			// The Running write is stored and does not return until release:
			// the run is listed and its execution does not wait on it yet.
			release := make(chan struct{})
			letGo := sync.OnceFunc(func() { close(release) })
			defer letGo()
			storage.afterUpdateJob = func(stored *Job) {
				if stored.Status == JobStatusRunning {
					<-release
				}
			}
			job := seedRunningJob(t, storage, remoteJob(time.Minute))

			done := fire(engine, job)
			run := openRun(t, engine, job.ID)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			result := &JobResult{Success: true, Message: "renewed"}
			reported := make(chan error, 1)
			go func() { reported <- engine.CompleteRemoteRun(ctx, run.RemoteRunRef, result, nil) }()
			for !completionAwaitsJobLock() {
				select {
				case err := <-reported:
					t.Fatalf("a result reported before the execution waits on it: answered %v, want it held until the execution waits", err)
				case <-ctx.Done():
					t.Fatal("the report neither returned nor waited for the execution")
				case <-time.After(time.Millisecond):
				}
			}
			letGo()
			if err := <-reported; err != nil {
				t.Fatalf("a result reported before the execution waits on it: %v, want it recorded", err)
			}
			waitDone(t, done)

			if stored := storedJob(t, storage, job.ID); stored.Status != JobStatusPending || stored.RunCount != 1 {
				t.Fatalf("STORED job is %s with %d runs, want pending with 1", stored.Status, stored.RunCount)
			}
			executions := history(t, storage, job.ID)
			if len(executions) != 1 || executions[0].Status != JobStatusCompleted || executions[0].Output != "renewed" {
				t.Fatalf("history is %+v, want one completed run with the worker's message", executions)
			}
			if err := engine.CompleteRemoteRun(ctx, run.RemoteRunRef, result, nil); !errors.Is(err, ErrRemoteRunNotOpen) {
				t.Fatalf("a second report of the recorded run: %v, want ErrRemoteRunNotOpen", err)
			}
		})
	}
}

// completionAwaitsJobLock reports whether a CompleteRemoteRun call is taking a
// mutex, read from the goroutine stacks. While a test holds an execution under
// its job's stripe lock, that is the lock the call waits for.
func completionAwaitsJobLock() bool {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	for _, stack := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(stack, ").CompleteRemoteRun(") && strings.Contains(stack, "sync.(*Mutex).Lock(") {
			return true
		}
	}
	return false
}

// TestRemoteHandler_AStandaloneEngineReportsAFailedOutcomeWrite: a
// single-node engine whose outcome write fails tells the worker, not
// "recorded".
func TestRemoteHandler_AStandaloneEngineReportsAFailedOutcomeWrite(t *testing.T) {
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	job := seedRunningJob(t, storage, remoteJob(time.Minute))

	done := fire(engine, job)
	run := openRun(t, engine, job.ID)
	storage.errMu.Lock()
	storage.updateJobErr = errors.New("disk full")
	storage.errMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result := &JobResult{Success: true, Message: "renewed"}
	err := engine.CompleteRemoteRun(ctx, run.RemoteRunRef, result, nil)
	var storageErr ErrStorageError
	if !errors.As(err, &storageErr) {
		t.Fatalf("a completion whose outcome failed to write: err = %v, want an ErrStorageError", err)
	}
	if got := storedJob(t, storage, job.ID).Status; got != JobStatusRunning {
		t.Fatalf("job after the failed write is %s, want it still Running", got)
	}
	if got := len(history(t, storage, job.ID)); got != 0 {
		t.Fatalf("history after the failed write has %d records, want none", got)
	}

	// The write failure clears and the worker resubmits the same result:
	// the run is still open for it, and it is recorded once.
	storage.errMu.Lock()
	storage.updateJobErr = nil
	storage.errMu.Unlock()
	if err := engine.CompleteRemoteRun(ctx, run.RemoteRunRef, result, nil); err != nil {
		t.Fatalf("the resubmitted completion: %v, want it recorded", err)
	}
	waitDone(t, done)

	stored := storedJob(t, storage, job.ID)
	if stored.Status != JobStatusPending || stored.RunCount != 1 {
		t.Fatalf("job after the retry is %s with run count %d, want Pending with 1", stored.Status, stored.RunCount)
	}
	executions := history(t, storage, job.ID)
	if len(executions) != 1 || executions[0].Status != JobStatusCompleted || executions[0].Output != "renewed" {
		t.Fatalf("history after the retry = %+v, want one completed record of the result", executions)
	}
	if err := engine.CompleteRemoteRun(ctx, run.RemoteRunRef, result, nil); !errors.Is(err, ErrRemoteRunNotOpen) {
		t.Fatalf("a third completion of the recorded run: %v, want ErrRemoteRunNotOpen", err)
	}
}

// TestRemoteHandler_AStandaloneEngineKeepsAnAcknowledgedResultPending: the
// outcome write succeeds, then the history write and every later job write
// fail. The outcome committed, so the run is not reopened for the
// worker's report: the report is recorded once, a second one is refused, and
// the result is durable on the job as pending history, so the next flush
// writes it once the storage recovers.
func TestRemoteHandler_AStandaloneEngineKeepsAnAcknowledgedResultPending(t *testing.T) {
	storage := newMockJobStorage()
	var failLater sync.Once
	storage.afterUpdateJob = func(stored *Job) {
		if stored.RunCount == 1 {
			// The outcome is written; every later job write fails.
			failLater.Do(func() {
				storage.errMu.Lock()
				storage.updateJobErr = errors.New("disk full")
				storage.errMu.Unlock()
			})
		}
	}
	engine := New(DefaultConfig(), storage)
	job := seedRunningJob(t, storage, remoteJob(time.Minute))

	done := fire(engine, job)
	run := openRun(t, engine, job.ID)
	storage.errMu.Lock()
	storage.saveExecutionErr = errors.New("disk full")
	storage.errMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result := &JobResult{Success: true, Message: "renewed", Output: []byte("cert-bytes")}
	if err := engine.CompleteRemoteRun(ctx, run.RemoteRunRef, result, nil); err != nil {
		t.Fatalf("a completion whose outcome committed but whose history was lost: %v, want it recorded", err)
	}
	if err := engine.CompleteRemoteRun(ctx, run.RemoteRunRef, result, nil); !errors.Is(err, ErrRemoteRunNotOpen) {
		t.Fatalf("a second report of the committed outcome: %v, want ErrRemoteRunNotOpen", err)
	}
	waitDone(t, done)
	stored := storedJob(t, storage, job.ID)
	if stored.Status != JobStatusPending || stored.RunCount != 1 {
		t.Fatalf("job after the history failure is %s with run count %d, want Pending with 1", stored.Status, stored.RunCount)
	}
	// The acknowledged result was written with the outcome, so it is on
	// the job although every later write failed.
	if len(stored.PendingHistory) != 1 || stored.PendingHistory[0].Output != "renewed" ||
		string(stored.PendingHistory[0].Result) != "cert-bytes" {
		t.Fatalf("pending history after the acknowledgement = %+v, want the one record of the result", stored.PendingHistory)
	}
	if got := len(history(t, storage, job.ID)); got != 0 {
		t.Fatalf("history while the storage fails has %d records, want none", got)
	}

	storage.errMu.Lock()
	storage.saveExecutionErr = nil
	storage.updateJobErr = nil
	storage.errMu.Unlock()
	if err := engine.flushPendingHistory(context.Background(), storedJob(t, storage, job.ID)); err != nil {
		t.Fatalf("flushPendingHistory: %v", err)
	}

	stored = storedJob(t, storage, job.ID)
	if stored.Status != JobStatusPending || stored.RunCount != 1 || stored.FailCount != 0 {
		t.Fatalf("job after the history retry is %s with run count %d and %d failures, want Pending with 1 and 0",
			stored.Status, stored.RunCount, stored.FailCount)
	}
	executions := history(t, storage, job.ID)
	if len(executions) != 1 || executions[0].Status != JobStatusCompleted || executions[0].Output != "renewed" {
		t.Fatalf("history after the retry = %+v, want one completed record of the result", executions)
	}
}

func TestRemoteHandler_AStandaloneRunWhoseWriteFailedTimesOutWithoutARetry(t *testing.T) {
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	job := seedRunningJob(t, storage, remoteJob(300*time.Millisecond))

	done := fire(engine, job)
	run := openRun(t, engine, job.ID)
	storage.errMu.Lock()
	storage.updateJobErr = errors.New("disk full")
	storage.errMu.Unlock()
	if err := engine.CompleteRemoteRun(context.Background(), run.RemoteRunRef, &JobResult{Success: true}, nil); err == nil {
		t.Fatal("a completion whose outcome failed to write was reported as recorded")
	}
	storage.errMu.Lock()
	storage.updateJobErr = nil
	storage.errMu.Unlock()

	// No retry comes: the execution still ends at the run's deadline, and
	// the run does not stay Running.
	waitDone(t, done)
	if got := storedJob(t, storage, job.ID).Status; got == JobStatusRunning {
		t.Fatalf("job after the deadline is %s, want the run concluded", got)
	}
}

// TestRemoteHandler_AStandaloneEngineKeepsAFailedHistoryWritePending: a
// failed history write is kept on the job and acknowledged; the record is
// written later.
func TestRemoteHandler_AStandaloneEngineKeepsAFailedHistoryWritePending(t *testing.T) {
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	job := seedRunningJob(t, storage, remoteJob(time.Minute))

	done := fire(engine, job)
	run := openRun(t, engine, job.ID)
	storage.errMu.Lock()
	storage.saveExecutionErr = errors.New("disk full")
	storage.errMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := engine.CompleteRemoteRun(ctx, run.RemoteRunRef, &JobResult{Success: true, Message: "renewed"}, nil); err != nil {
		t.Fatalf("a completion whose history was kept pending: %v", err)
	}
	waitDone(t, done)

	assertHistoryKeptPending(t, storage, job.ID)
	storage.errMu.Lock()
	storage.saveExecutionErr = nil
	storage.errMu.Unlock()
	if err := engine.flushPendingHistory(context.Background(), storedJob(t, storage, job.ID)); err != nil {
		t.Fatalf("flushPendingHistory: %v", err)
	}
	assertPendingHistoryWritten(t, storage, job.ID)
}

// assertHistoryKeptPending checks that the run's completed record is pending
// on the job under a stable ID, and not in history.
func assertHistoryKeptPending(t *testing.T, storage *mockJobStorage, jobID uint64) {
	t.Helper()
	stored := storedJob(t, storage, jobID)
	if len(stored.PendingHistory) != 1 {
		t.Fatalf("job holds %d pending records, want 1", len(stored.PendingHistory))
	}
	rec := stored.PendingHistory[0]
	if rec.Status != JobStatusCompleted || rec.Output != "renewed" || rec.ID == 0 {
		t.Fatalf("pending record is %+v, want the completed run with the worker's message and an ID", rec)
	}
	if executions := history(t, storage, jobID); len(executions) != 0 {
		t.Fatalf("history holds %d records before the pending one was written", len(executions))
	}
}

// assertPendingHistoryWritten checks that the pending record was written to
// history and removed from the job.
func assertPendingHistoryWritten(t *testing.T, storage *mockJobStorage, jobID uint64) {
	t.Helper()
	executions := history(t, storage, jobID)
	if len(executions) != 1 || executions[0].Output != "renewed" {
		t.Fatalf("history is %+v, want the worker's run", executions)
	}
	if pending := storedJob(t, storage, jobID).PendingHistory; len(pending) != 0 {
		t.Fatalf("job still holds %d pending records", len(pending))
	}
}

func TestRemoteHandler_TheWorkersErrorFailsTheRun(t *testing.T) {
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	job := seedRunningJob(t, storage, remoteJob(time.Minute))

	done := fire(engine, job)
	run := openRun(t, engine, job.ID)
	if err := engine.CompleteRemoteRun(context.Background(), run.RemoteRunRef, nil, errors.New("acme order refused")); err != nil {
		t.Fatalf("CompleteRemoteRun: %v", err)
	}
	waitDone(t, done)

	stored := storedJob(t, storage, job.ID)
	if stored.FailCount != 1 || stored.LastError != "acme order refused" {
		t.Fatalf("STORED job has %d failures, last error %q", stored.FailCount, stored.LastError)
	}
}

// TestRemoteHandler_AnUnreportedRunTimesOut: a worker that never reports
// costs the run its timeout, as a hung local handler does, and its late
// result is refused rather than recorded over the timeout.
func TestRemoteHandler_AnUnreportedRunTimesOut(t *testing.T) {
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	job := seedRunningJob(t, storage, remoteJob(50*time.Millisecond))

	done := fire(engine, job)
	run := openRun(t, engine, job.ID)
	waitDone(t, done)

	if stored := storedJob(t, storage, job.ID); stored.FailCount != 1 {
		t.Fatalf("STORED job has %d failures after a timed-out run, want 1", stored.FailCount)
	}
	err := engine.CompleteRemoteRun(context.Background(), run.RemoteRunRef, &JobResult{Success: true}, nil)
	if !errors.Is(err, ErrRemoteRunNotOpen) {
		t.Fatalf("a late result: err = %v, want ErrRemoteRunNotOpen", err)
	}
	if executions := history(t, storage, job.ID); len(executions) != 1 {
		t.Fatalf("history holds %d records for one run", len(executions))
	}
}

// TestRemoteHandler_AResultForAnotherRunIsRefused: the run reference names a
// run, not a job, so a result for any other run of the job (or another
// tenant's) never lands on the open one.
func TestRemoteHandler_AResultForAnotherRunIsRefused(t *testing.T) {
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	job := seedRunningJob(t, storage, remoteJob(time.Minute))

	done := fire(engine, job)
	run := openRun(t, engine, job.ID)

	earlier := run.RemoteRunRef
	earlier.StartedAt = earlier.StartedAt.Add(-time.Hour)
	otherTenant := run.RemoteRunRef
	otherTenant.TenantID = "tenant-b"
	for name, ref := range map[string]RemoteRunRef{"an earlier run": earlier, "another tenant": otherTenant} {
		err := engine.CompleteRemoteRun(context.Background(), ref, &JobResult{Success: true}, nil)
		if !errors.Is(err, ErrRemoteRunNotOpen) {
			t.Fatalf("%s: err = %v, want ErrRemoteRunNotOpen", name, err)
		}
	}
	if err := engine.CompleteRemoteRun(context.Background(), run.RemoteRunRef, &JobResult{Success: true}, nil); err != nil {
		t.Fatalf("the open run, after the refusals: %v", err)
	}
	waitDone(t, done)
	if stored := storedJob(t, storage, job.ID); stored.RunCount != 1 {
		t.Fatalf("STORED run count is %d, want 1", stored.RunCount)
	}
}

func TestListRemoteRuns_ListsOnlyTheTenantsOpenRunsOfRemoteHandlers(t *testing.T) {
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	running := remoteJob(time.Minute)
	running.Status = JobStatusRunning
	running.RunStartedAt = time.Now().Truncate(time.Second)
	seedRunningJob(t, storage, running)
	pending := remoteJob(time.Minute)
	seedRunningJob(t, storage, pending)
	foreign := remoteJob(time.Minute)
	foreign.Status = JobStatusRunning
	foreign.OwnerID = "tenant-b"
	seedRunningJob(t, storage, foreign)

	runs, err := engine.ListRemoteRuns(context.Background(), "tenant-a", []string{remoteRenew})
	if err != nil {
		t.Fatalf("ListRemoteRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].JobID != running.ID {
		t.Fatalf("listed %d runs, want only job %d's", len(runs), running.ID)
	}
	if want := running.RunStartedAt.Add(time.Minute); !runs[0].Deadline.Equal(want) {
		t.Fatalf("deadline %s, want %s", runs[0].Deadline, want)
	}

	if _, err := engine.ListRemoteRuns(context.Background(), "tenant-a", []string{"sdlc.reconcile"}); !errors.Is(err, ErrNotRemoteHandler) {
		t.Fatalf("a local handler name: err = %v, want ErrNotRemoteHandler", err)
	}
}

// TestRemoteRunDeadlineSurvivesTimeoutUpdate: a remote run keeps the deadline
// it started with when the job's Timeout is changed while it runs, both when
// the timeout is lengthened and when it is shortened.
func TestRemoteRunDeadlineSurvivesTimeoutUpdate(t *testing.T) {
	for name, tc := range map[string]struct{ started, updated time.Duration }{
		"lengthened": {started: time.Minute, updated: time.Hour},
		"shortened":  {started: time.Hour, updated: time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			storage := newMockJobStorage()
			engine := New(DefaultConfig(), storage)
			engine.running.Store(true)
			job := seedRunningJob(t, storage, remoteJob(tc.started))

			done := fire(engine, job)
			run := openRun(t, engine, job.ID)
			started := storedJob(t, storage, job.ID)
			if started.Status != JobStatusRunning || started.RunStartedAt.IsZero() {
				t.Fatalf("job is %s with run start %s, want a started Running run", started.Status, started.RunStartedAt)
			}
			want := started.RunStartedAt.Add(tc.started)
			if !run.Deadline.Equal(want) {
				t.Fatalf("deadline before the update %s, want %s", run.Deadline, want)
			}

			if _, err := engine.UpdateJob(context.Background(), job.ID, "tenant-a", &JobUpdateParams{Timeout: tc.updated}); err != nil {
				t.Fatalf("UpdateJob: %v", err)
			}
			updated := storedJob(t, storage, job.ID)
			if updated.Timeout != tc.updated {
				t.Fatalf("STORED timeout %s, want the update's %s", updated.Timeout, tc.updated)
			}
			if got := openRun(t, engine, job.ID).Deadline; !got.Equal(want) {
				t.Fatalf("listed deadline after the update %s, want the started %s", got, want)
			}
			// The deadline a report is checked against is the started one.
			if got := engine.runDeadline(updated); !got.Equal(want) {
				t.Fatalf("report deadline after the update %s, want the started %s", got, want)
			}

			if err := engine.CompleteRemoteRun(context.Background(), run.RemoteRunRef, &JobResult{Success: true}, nil); err != nil {
				t.Fatalf("CompleteRemoteRun: %v", err)
			}
			waitDone(t, done)
		})
	}
}

// An update to Handler or Payload during a run applies to the next run: the
// open run is offered only to the workers of the handler it started with,
// with the payload it started with, so no second worker executes it.
func TestRemoteRunKeepsItsHandlerAndPayloadThroughAnUpdate(t *testing.T) {
	const other = "remote:other"
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	engine.running.Store(true)
	job := seedRunningJob(t, storage, remoteJob(time.Minute))

	done := fire(engine, job)
	run := openRun(t, engine, job.ID) // the first worker pulls the run

	if _, err := engine.UpdateJob(context.Background(), job.ID, "tenant-a", &JobUpdateParams{
		Handler: other,
		Payload: []byte(`{"node":"node-b"}`),
	}); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}
	if updated := storedJob(t, storage, job.ID); updated.Handler != other {
		t.Fatalf("STORED handler %q, want the update's %q", updated.Handler, other)
	}

	runs, err := engine.ListRemoteRuns(context.Background(), "tenant-a", []string{other})
	if err != nil {
		t.Fatalf("ListRemoteRuns: %v", err)
	}
	for _, r := range runs {
		if r.JobID == job.ID {
			t.Fatalf("the open run was offered to the updated handler's workers: %+v", r)
		}
	}
	again := openRun(t, engine, job.ID)
	if again.Handler != remoteRenew || string(again.Payload) != `{"node":"node-a"}` || !again.RemoteRunRef.same(run.RemoteRunRef) {
		t.Fatalf("the run after the update = %+v, want the started run with its handler and payload", again)
	}

	if err := engine.CompleteRemoteRun(context.Background(), run.RemoteRunRef, &JobResult{Success: true}, nil); err != nil {
		t.Fatalf("CompleteRemoteRun: %v", err)
	}
	waitDone(t, done)
}

// A local run whose job is changed to a remote handler is not offered to a
// remote worker: it is already executing locally.
func TestALocalRunIsNotOfferedToRemoteWorkersAfterAnUpdate(t *testing.T) {
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	engine.running.Store(true)
	started, release := make(chan struct{}), make(chan struct{})
	if err := engine.RegisterHandler("local-renew", func(ctx context.Context, _ *Job) (*JobResult, error) {
		close(started)
		<-release
		return &JobResult{Success: true}, nil
	}); err != nil {
		t.Fatalf("RegisterHandler: %v", err)
	}
	local := remoteJob(time.Minute)
	local.Handler = "local-renew"
	job := seedRunningJob(t, storage, local)

	done := fire(engine, job)
	<-started
	if _, err := engine.UpdateJob(context.Background(), job.ID, "tenant-a", &JobUpdateParams{Handler: remoteRenew}); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}
	runs, err := engine.ListRemoteRuns(context.Background(), "tenant-a", []string{remoteRenew})
	if err != nil {
		t.Fatalf("ListRemoteRuns: %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("the local run was offered to remote workers: %+v", runs[0])
	}
	close(release)
	waitDone(t, done)
}

// TestRemoteHandler_AStandaloneEngineRefusesARunItIsNotWaitingOn: with no
// run guard there is no other node that could have fired the run, so a
// result for a run no execution here waits on is refused, not written.
func TestRemoteHandler_AStandaloneEngineRefusesARunItIsNotWaitingOn(t *testing.T) {
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	job := remoteJob(time.Minute)
	job.Status = JobStatusRunning
	seedRunningJob(t, storage, job)

	err := engine.CompleteRemoteRun(context.Background(), runRefOf(job), &JobResult{Success: true}, nil)
	if !errors.Is(err, ErrRemoteRunNotOpen) {
		t.Fatalf("err = %v, want ErrRemoteRunNotOpen", err)
	}
	if stored := storedJob(t, storage, job.ID); stored.Status != JobStatusRunning || stored.RunCount != 0 {
		t.Fatalf("a refused result wrote: STORED %s with %d runs", stored.Status, stored.RunCount)
	}
}

// TestRemoteHandler_AStandaloneEngineRefusesAResultForADeletedJob: the job
// of a remote run is deleted while the worker holds the run. The worker's
// result is refused as no longer open, and no history is written for the
// deleted job, which stays deleted.
func TestRemoteHandler_AStandaloneEngineRefusesAResultForADeletedJob(t *testing.T) {
	storage := newMockJobStorage()
	engine := New(DefaultConfig(), storage)
	job := seedRunningJob(t, storage, remoteJob(time.Minute))

	done := fire(engine, job)
	run := openRun(t, engine, job.ID)
	if err := storage.DeleteJob(context.Background(), job.ID, "tenant-a"); err != nil {
		t.Fatalf("DeleteJob: %v", err)
	}
	before := storage.saveExecutionCount.Load()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := engine.CompleteRemoteRun(ctx, run.RemoteRunRef, &JobResult{Success: true, Message: "renewed"}, nil)
	if !errors.Is(err, ErrRemoteRunNotOpen) {
		t.Fatalf("CompleteRemoteRun for a deleted job = %v, want ErrRemoteRunNotOpen", err)
	}
	waitDone(t, done)

	storage.mu.RLock()
	_, present := storage.jobs[job.ID]
	storage.mu.RUnlock()
	if present {
		t.Fatal("the deleted job was recreated")
	}
	if after := storage.saveExecutionCount.Load(); after != before {
		t.Fatalf("%d history records were written for the deleted job", after-before)
	}
}

// TestRemoteHandler_ClusteredCompletionOnAnotherNode: the worker reports to a
// node other than the one that fired the run. That node concludes it through
// the run guard and records it; the firing node's wait then times out, loses
// the guard and writes nothing — one run, one outcome.
func TestRemoteHandler_ClusteredCompletionOnAnotherNode(t *testing.T) {
	storage := newConcludingStorage()
	firing := clusteredNode(t, storage, "node-1")
	other := clusteredNode(t, storage, "node-2")
	job := seedRunningJob(t, storage.mockJobStorage, remoteJob(200*time.Millisecond))

	done := fire(firing, job)
	run := openRun(t, other, job.ID)
	if err := other.CompleteRemoteRun(context.Background(), run.RemoteRunRef, &JobResult{Success: true}, nil); err != nil {
		t.Fatalf("CompleteRemoteRun on another node: %v", err)
	}
	if stored := storedJob(t, storage.mockJobStorage, job.ID); stored.RunCount != 1 || stored.Status != JobStatusPending {
		t.Fatalf("STORED job is %s with %d runs after the completion, want pending with 1", stored.Status, stored.RunCount)
	}
	waitDone(t, done)

	stored := storedJob(t, storage.mockJobStorage, job.ID)
	if stored.RunCount != 1 || stored.FailCount != 0 {
		t.Fatalf("the firing node's timeout overwrote the completion: %d runs, %d failures", stored.RunCount, stored.FailCount)
	}
	if executions := history(t, storage.mockJobStorage, job.ID); len(executions) != 1 {
		t.Fatalf("history holds %d records for one run, want 1", len(executions))
	}
	if again := other.CompleteRemoteRun(context.Background(), run.RemoteRunRef, &JobResult{Success: true}, nil); !errors.Is(again, ErrRemoteRunNotOpen) {
		t.Fatalf("a second result for the concluded run: err = %v, want ErrRemoteRunNotOpen", again)
	}
}
