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

package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

// drainTestGrace is how long a drain test waits for a step that must happen
// promptly. It bounds a wait on a channel, never a sleep between steps.
const drainTestGrace = 5 * time.Second

// drainTestBound is the drain window a test gives a job that will not finish.
const drainTestBound = 100 * time.Millisecond

// startBlockedJob launches a job whose runner blocks until release is
// called, so a test can hold a control loop open across a shutdown. The
// runner is released and its goroutine waited for at the end of the test,
// so no job outlives the test that started it.
func startBlockedJob(t *testing.T, svc *agentServiceImpl, name string) (jobID string, release func()) {
	t.Helper()
	held := make(chan struct{})
	running := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(held) }) }

	runner := &fakeRunner{name: name, run: func(ctx context.Context, _ *JobRun) error {
		close(running)
		select {
		case <-held:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	registerJobRunnerForTest(t, runner)

	jobID, err := svc.launchJob(context.Background(), &JobConfig{
		TenantID: "acme", Description: "held open across shutdown", Runner: name,
	}, "", nil)
	if err != nil {
		t.Fatalf("launchJob: %v", err)
	}
	select {
	case <-running:
	case <-time.After(drainTestGrace):
		t.Fatal("the job's runner never started")
	}

	t.Cleanup(func() {
		release()
		select {
		case <-waitGroupDone(&svc.jobsInFlight):
		case <-time.After(drainTestGrace):
			t.Error("the job goroutine did not return after the runner was released")
		}
	})
	return jobID, release
}

// TestShutdown_DrainsARunningJobBeforeItReturns proves the drain waits: the
// daemon does not reach the store close while a control loop is still
// writing, which is the whole point of having one.
func TestShutdown_DrainsARunningJobBeforeItReturns(t *testing.T) {
	svc := newTestService(t)
	_, release := startBlockedJob(t, svc, "drain-waits-for-me")

	drained := make(chan error, 1)
	go func() { drained <- svc.Shutdown(context.Background()) }()

	// The drain must still be waiting while the loop runs.
	holding := time.NewTimer(50 * time.Millisecond)
	defer holding.Stop()
	select {
	case err := <-drained:
		t.Fatalf("Shutdown returned %v while a control loop was still running", err)
	case <-holding.C:
	}

	release()
	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("Shutdown() = %v, want nil once the loop finished", err)
		}
	case <-time.After(drainTestGrace):
		t.Fatal("Shutdown did not return after the loop finished")
	}
}

// TestShutdown_LeavesAJobItCouldNotDrainForRecovery proves the OWNER DECISION
// on #571: a loop still mid-turn when the bound expires is NOT cancelled and
// failed. Its record stays non-terminal, which is what RecoverJobs resumes
// from on the next start — the same disposition as being killed today.
func TestShutdown_LeavesAJobItCouldNotDrainForRecovery(t *testing.T) {
	svc := newTestService(t)
	jobID, _ := startBlockedJob(t, svc, "drain-cannot-finish-me")

	ctx, cancel := context.WithTimeout(context.Background(), drainTestBound)
	defer cancel()

	err := svc.Shutdown(ctx)

	var timedOut *DrainTimeoutError
	if !errors.As(err, &timedOut) {
		t.Fatalf("Shutdown() = %v, want a DrainTimeoutError", err)
	}
	if !errors.Is(err, ErrDrainTimeout) {
		t.Fatalf("Shutdown() = %v, want it to match ErrDrainTimeout", err)
	}
	if len(timedOut.Running) == 0 {
		t.Fatal("a drain that timed out must name the loops it left running")
	}
	found := false
	for _, id := range timedOut.Running {
		if id == "acme/"+jobID {
			found = true
		}
	}
	if !found {
		t.Fatalf("DrainTimeoutError running = %v, want it to name %q", timedOut.Running, "acme/"+jobID)
	}

	status, statusErr := svc.GetJobStatus(ContextWithTenant(context.Background(), "acme"), "acme", jobID)
	if statusErr != nil {
		t.Fatalf("GetJobStatus after a timed-out drain: %v", statusErr)
	}
	if IsTerminalJobState(status.State) {
		t.Fatalf("job state = %s: a loop the drain could not finish is left for RecoverJobs, not failed", status.State)
	}
}

// TestShutdown_RefusesToStartNewWork proves the drain is a one-way door: a
// job launched after it began would be work the daemon has no time left to
// do, and the transports are still accepting requests at that point.
// waitForRunningJobs polls until the service lists exactly want as running.
func waitForRunningJobs(t *testing.T, svc *agentServiceImpl, want []string) {
	t.Helper()
	deadline := time.NewTimer(drainTestGrace)
	defer deadline.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for {
		got := svc.runningJobIDs()
		if slices.Equal(got, want) {
			return
		}
		select {
		case <-poll.C:
		case <-deadline.C:
			t.Fatalf("runningJobIDs() = %v, want %v", got, want)
		}
	}
}

// TestShutdown_NamesOnlyJobsThatStillRun proves a finished job, whose record
// the service keeps, is not reported as one the drain left running.
func TestShutdown_NamesOnlyJobsThatStillRun(t *testing.T) {
	svc := newTestService(t)
	firstID, releaseFirst := startBlockedJob(t, svc, "drain-finished-before")
	secondID, _ := startBlockedJob(t, svc, "drain-still-running")
	want := []string{"acme/" + secondID}

	releaseFirst()
	waitForRunningJobs(t, svc, want)

	ctx, cancel := context.WithTimeout(context.Background(), drainTestBound)
	defer cancel()
	err := svc.Shutdown(ctx)

	var timedOut *DrainTimeoutError
	if !errors.As(err, &timedOut) {
		t.Fatalf("Shutdown() = %v, want a DrainTimeoutError", err)
	}
	if !slices.Equal(timedOut.Running, want) {
		t.Fatalf("DrainTimeoutError running = %v, want exactly %v", timedOut.Running, want)
	}

	status, err := svc.GetJobStatus(ContextWithTenant(context.Background(), "acme"), "acme", firstID)
	if err != nil {
		t.Fatalf("GetJobStatus of the finished job: %v", err)
	}
	if status.JobID != firstID {
		t.Fatalf("GetJobStatus returned job %q, want %q", status.JobID, firstID)
	}
}

// TestShutdown_NamesACancelledJobThatHasNotReturned proves a cancelled job is
// named for as long as its goroutine holds the drain, although its record is
// already gone.
func TestShutdown_NamesACancelledJobThatHasNotReturned(t *testing.T) {
	svc := newTestService(t)
	held := make(chan struct{})
	running := make(chan struct{})
	runner := &fakeRunner{name: "drain-ignores-cancel", run: func(context.Context, *JobRun) error {
		close(running)
		<-held
		return nil
	}}
	registerJobRunnerForTest(t, runner)
	t.Cleanup(func() {
		close(held)
		select {
		case <-waitGroupDone(&svc.jobsInFlight):
		case <-time.After(drainTestGrace):
			t.Error("the job goroutine did not return after the runner was released")
		}
	})

	jobID, err := svc.launchJob(context.Background(), &JobConfig{
		TenantID: "acme", Description: "ignores its cancellation", Runner: runner.Name(),
	}, "", nil)
	if err != nil {
		t.Fatalf("launchJob: %v", err)
	}
	select {
	case <-running:
	case <-time.After(drainTestGrace):
		t.Fatal("the job's runner never started")
	}
	if err := svc.CancelJob(ContextWithTenant(context.Background(), "acme"), "acme", jobID); err != nil {
		t.Fatalf("CancelJob: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), drainTestBound)
	defer cancel()
	err = svc.Shutdown(ctx)

	var timedOut *DrainTimeoutError
	if !errors.As(err, &timedOut) {
		t.Fatalf("Shutdown() = %v, want a DrainTimeoutError", err)
	}
	if want := []string{"acme/" + jobID}; !slices.Equal(timedOut.Running, want) {
		t.Fatalf("DrainTimeoutError running = %v, want %v", timedOut.Running, want)
	}
}

// subscribeForTest subscribes to a job's events until the test ends.
func subscribeForTest(t *testing.T, svc *agentServiceImpl, tenantID, jobID string) <-chan *JobEvent {
	t.Helper()
	ctx, cancel := context.WithCancel(ContextWithTenant(context.Background(), tenantID))
	t.Cleanup(cancel)
	events, err := svc.SubscribeJobEvents(ctx, tenantID, jobID)
	if err != nil {
		t.Fatalf("SubscribeJobEvents: %v", err)
	}
	return events
}

// closedWithin reports whether events is closed before the bound expires,
// reading past any event that is delivered first.
func closedWithin(events <-chan *JobEvent, bound time.Duration) bool {
	deadline := time.NewTimer(bound)
	defer deadline.Stop()
	for {
		select {
		case _, open := <-events:
			if !open {
				return true
			}
		case <-deadline.C:
			return false
		}
	}
}

// newStoredJobService builds a service that knows one job, in the given
// state, from its stored record only.
func newStoredJobService(t *testing.T, state JobState) (svc *agentServiceImpl, tenantID, jobID string) {
	t.Helper()
	kv := newMockKVStore()
	status := &JobStatus{JobID: "job-stored", TenantID: "tenant-1", State: state}
	data, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal the stored job: %v", err)
	}
	if err := kv.Put(context.Background(), jobPersistenceKey(status.TenantID, status.JobID), data); err != nil {
		t.Fatalf("store the job: %v", err)
	}
	return &agentServiceImpl{kvStore: kv, logger: &controlLoopMockLogger{}}, status.TenantID, status.JobID
}

// TestSubscribeJobEvents_FinishedJobEndsAtOnce proves a subscriber that
// arrives after the job concluded is ended, not left waiting for a cleanup
// that has already run.
func TestSubscribeJobEvents_FinishedJobEndsAtOnce(t *testing.T) {
	svc := newTestService(t)
	jobID, release := startBlockedJob(t, svc, "subscribe-after-finish")
	release()
	select {
	case <-waitGroupDone(&svc.jobsInFlight):
	case <-time.After(drainTestGrace):
		t.Fatal("the job goroutine did not return after the runner was released")
	}

	if !closedWithin(subscribeForTest(t, svc, "acme", jobID), drainTestGrace) {
		t.Fatal("the channel of a finished job was not closed")
	}
}

// TestSubscribeJobEvents_StoredTerminalJobEndsAtOnce proves the same for a
// finished job known only from its stored record.
func TestSubscribeJobEvents_StoredTerminalJobEndsAtOnce(t *testing.T) {
	svc, tenantID, jobID := newStoredJobService(t, JobStateCompleted)
	if !closedWithin(subscribeForTest(t, svc, tenantID, jobID), drainTestGrace) {
		t.Fatal("the channel of a stored completed job was not closed")
	}
}

// TestSubscribeJobEvents_StoredExecutingJobStaysOpen proves a stored job that
// is not over keeps its subscriber.
func TestSubscribeJobEvents_StoredExecutingJobStaysOpen(t *testing.T) {
	svc, tenantID, jobID := newStoredJobService(t, JobStateExecuting)
	if closedWithin(subscribeForTest(t, svc, tenantID, jobID), drainTestBound) {
		t.Fatal("the channel of a stored executing job was closed")
	}
}

// TestSubscribeJobEvents_RunningJobStaysOpenUntilItEnds proves a running
// job's subscriber is kept while the job runs and ended when it concludes.
func TestSubscribeJobEvents_RunningJobStaysOpenUntilItEnds(t *testing.T) {
	svc := newTestService(t)
	jobID, release := startBlockedJob(t, svc, "subscribe-while-running")
	events := subscribeForTest(t, svc, "acme", jobID)
	if closedWithin(events, drainTestBound) {
		t.Fatal("the channel was closed while the job was still running")
	}

	release()
	if !closedWithin(events, drainTestGrace) {
		t.Fatal("the channel was not closed after the job finished")
	}
}

// TestSubscribeJobEvents_PublishWhileSubscriptionsClose proves events
// published while clients come and go never reach a closed channel: such a
// send panics and takes the process down.
// TestEventSubscriber_SendAfterCloseIsDropped proves an event sent before the
// close is still read, and one sent after it is dropped without a panic.
func TestEventSubscriber_SendAfterCloseIsDropped(t *testing.T) {
	t.Parallel()
	sub := &eventSubscriber{ch: make(chan *JobEvent, 2), done: make(chan struct{})}
	before := &JobEvent{Type: "before"}
	sub.send(before)
	sub.closeChannel()
	sub.send(&JobEvent{Type: "after"})

	if got, open := <-sub.ch; !open || got != before {
		t.Fatalf("first read = %v (open=%t), want the event sent before the close", got, open)
	}
	if got, open := <-sub.ch; open {
		t.Fatalf("second read = %v, want a closed channel", got)
	}
}

func TestSubscribeJobEvents_PublishWhileSubscriptionsClose(t *testing.T) {
	const publishers, subscribers = 4, 4
	svc := newTestService(t)
	jobID, _ := startBlockedJob(t, svc, "publish-while-closing")
	tenantCtx := ContextWithTenant(context.Background(), "acme")
	stop, cancel := context.WithTimeout(tenantCtx, time.Second)
	defer cancel()

	var workers sync.WaitGroup
	for range publishers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for stop.Err() == nil {
				svc.publishEvent(tenantCtx, "acme", "progress", map[string]string{"job_id": jobID})
			}
		}()
	}
	for range subscribers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for stop.Err() == nil {
				ctx, leave := context.WithCancel(tenantCtx)
				events, err := svc.SubscribeJobEvents(ctx, "acme", jobID)
				leave()
				if err != nil {
					t.Errorf("SubscribeJobEvents: %v", err)
					return
				}
				if !closedWithin(events, drainTestGrace) {
					t.Error("the channel of a cancelled subscription was not closed")
					return
				}
			}
		}()
	}
	workers.Wait()
}

func TestShutdown_RefusesToStartNewWork(t *testing.T) {
	svc := newTestService(t)
	if err := svc.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown with nothing running: %v", err)
	}

	runner := &fakeRunner{name: "refused-after-shutdown"}
	registerJobRunnerForTest(t, runner)
	_, err := svc.launchJob(context.Background(), &JobConfig{
		TenantID: "acme", Description: "too late", Runner: runner.Name(),
	}, "", nil)

	var shuttingDown *ServiceShuttingDownError
	if !errors.As(err, &shuttingDown) {
		t.Fatalf("launchJob after Shutdown = %v, want a ServiceShuttingDownError", err)
	}
	if !errors.Is(err, ErrServiceShuttingDown) {
		t.Fatalf("launchJob after Shutdown = %v, want it to match ErrServiceShuttingDown", err)
	}
	count := 0
	svc.jobs.Range(func(_, _ any) bool { count++; return true })
	if count != 0 {
		t.Fatalf("a refused job must not be registered, found %d", count)
	}
}

// TestShutdown_WithNothingRunningIsCleanAndIdempotent proves the ordinary
// case — a daemon stopping with no work in flight — and that a second call
// is harmless, because Server.Shutdown may be reached more than once.
func TestShutdown_WithNothingRunningIsCleanAndIdempotent(t *testing.T) {
	svc := newTestService(t)
	if err := svc.Shutdown(context.Background()); err != nil {
		t.Fatalf("first Shutdown() = %v, want nil", err)
	}
	if err := svc.Shutdown(context.Background()); err != nil {
		t.Fatalf("second Shutdown() = %v, want nil", err)
	}
}

// TestShutdown_OnAnAlreadyExpiredContextStillReportsWhatItLeft proves the
// invalid-input path: a caller that hands the drain no time at all gets the
// typed timeout rather than a hang or a nil error.
func TestShutdown_OnAnAlreadyExpiredContextStillReportsWhatItLeft(t *testing.T) {
	svc := newTestService(t)
	_, _ = startBlockedJob(t, svc, "drain-no-budget")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var timedOut *DrainTimeoutError
	if err := svc.Shutdown(ctx); !errors.As(err, &timedOut) {
		t.Fatalf("Shutdown on a cancelled context = %v, want a DrainTimeoutError", err)
	}
}

// TestDrainTimeoutError_MessageNamesThePhaseAndWhatWasLeft proves the error
// says what an operator needs: which drain phase gave up, after how long,
// and what is still running.
func TestDrainTimeoutError_MessageNamesThePhaseAndWhatWasLeft(t *testing.T) {
	t.Parallel()
	err := &DrainTimeoutError{Phase: "jobs", Waited: 10 * time.Second, Running: []string{"acme/job-1", "acme/job-2"}}
	const want = "orchestration: drain timed out: phase=jobs waited=10s running=acme/job-1,acme/job-2"
	if err.Error() != want {
		t.Fatalf("Error() = %q, want %q", err.Error(), want)
	}
	if !errors.Is(err, ErrDrainTimeout) {
		t.Fatal("a DrainTimeoutError matches ErrDrainTimeout")
	}

	bare := &DrainTimeoutError{Phase: "turns", Waited: time.Second}
	if bare.Error() != "orchestration: drain timed out: phase=turns waited=1s" {
		t.Fatalf("Error() = %q, want the running list omitted when empty", bare.Error())
	}
}

// TestServiceShuttingDownError_NamesTheOperationRefused proves the refusal
// says which operation was refused, and matches its sentinel.
func TestServiceShuttingDownError_NamesTheOperationRefused(t *testing.T) {
	t.Parallel()
	err := &ServiceShuttingDownError{Operation: "launch job"}
	const want = "orchestration: service is shutting down: launch job"
	if err.Error() != want {
		t.Fatalf("Error() = %q, want %q", err.Error(), want)
	}
	if !errors.Is(err, ErrServiceShuttingDown) {
		t.Fatal("a ServiceShuttingDownError matches ErrServiceShuttingDown")
	}

	bare := &ServiceShuttingDownError{}
	if bare.Error() != "orchestration: service is shutting down" {
		t.Fatalf("Error() = %q, want the operation omitted when unknown", bare.Error())
	}
}
