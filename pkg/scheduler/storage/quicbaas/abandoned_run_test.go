package quicbaas

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
)

// abandonedTestConfig ticks and retries fast enough for a test to watch a
// recovered job run again.
func abandonedTestConfig() *scheduler.SchedulerConfig {
	cfg := scheduler.DefaultConfig()
	cfg.TickInterval = 5 * time.Millisecond
	cfg.RetryBackoff = time.Millisecond
	return cfg
}

// deadNodeStore returns a store as a node that died mid-run leaves it: a
// first engine runs a job of each owner, and the store is copied while both
// handlers are still executing, so no outcome was ever written.
func deadNodeStore(t *testing.T, jobs ...*scheduler.Job) *mockKVStore {
	t.Helper()
	live := newMockKVStore()
	engine := scheduler.New(abandonedTestConfig(), NewStorage(live))
	started := make(chan struct{}, len(jobs))
	if err := engine.RegisterHandler("work", func(ctx context.Context, _ *scheduler.Job) (*scheduler.JobResult, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}); err != nil {
		t.Fatalf("RegisterHandler: %v", err)
	}
	startEngine(t, engine)
	for _, job := range jobs {
		if err := engine.ScheduleJob(context.Background(), job); err != nil {
			t.Fatalf("ScheduleJob: %v", err)
		}
	}
	for range jobs {
		waitSignal(t, started, "the first engine never ran its jobs")
	}

	left := newMockKVStore()
	live.mu.Lock()
	defer live.mu.Unlock()
	for key, value := range live.data {
		left.data[key] = append([]byte(nil), value...)
	}
	return left
}

func waitSignal(t *testing.T, ch <-chan struct{}, failure string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatal(failure)
	}
}

func workJob(owner scheduler.OwnerType, ownerID string) *scheduler.Job {
	return &scheduler.Job{
		Name:      "work",
		Type:      scheduler.JobTypeOneShot,
		Handler:   "work",
		OwnerType: owner,
		OwnerID:   ownerID,
		ExecuteAt: time.Now(),
		Timeout:   time.Minute,
	}
}

// TestScheduler_RunOfADeadNodeIsEndedOnceAndRunsAgain: the node running two
// jobs, one of the platform and one of a tenant, stops without a clean end.
// The engine that owns the store next ends each run once, as failed, and
// starts each job again.
func TestScheduler_RunOfADeadNodeIsEndedOnceAndRunsAgain(t *testing.T) {
	system := workJob(scheduler.OwnerTypeSystem, "")
	tenant := workJob(scheduler.OwnerTypeTenant, "acme")
	kv := deadNodeStore(t, system, tenant)
	store := NewStorage(kv)
	for _, job := range []*scheduler.Job{system, tenant} {
		left, err := store.GetJob(context.Background(), job.ID, scheduler.JobTenantID(job))
		if err != nil {
			t.Fatalf("GetJob: %v", err)
		}
		if left.Status != scheduler.JobStatusRunning {
			t.Fatalf("the dead node left job %d %s, want running", job.ID, left.Status)
		}
	}

	next := scheduler.New(abandonedTestConfig(), NewStorage(kv))
	ran := make(chan struct{}, 16)
	if err := next.RegisterHandler("work", func(context.Context, *scheduler.Job) (*scheduler.JobResult, error) {
		ran <- struct{}{}
		return &scheduler.JobResult{Success: true}, nil
	}); err != nil {
		t.Fatalf("RegisterHandler: %v", err)
	}
	startEngine(t, next)
	waitSignal(t, ran, "no job of the dead node ran again")
	waitSignal(t, ran, "only one of the dead node's jobs ran again")

	for _, job := range []*scheduler.Job{system, tenant} {
		tenantID := scheduler.JobTenantID(job)
		var history []*scheduler.JobExecution
		deadline := time.Now().Add(10 * time.Second)
		for len(history) < 2 && time.Now().Before(deadline) {
			var err error
			if history, err = store.GetExecutions(context.Background(), job.ID, tenantID, 10); err != nil {
				t.Fatalf("GetExecutions: %v", err)
			}
			time.Sleep(time.Millisecond)
		}
		var failed, completed int
		for _, exec := range history {
			switch exec.Status {
			case scheduler.JobStatusFailed:
				failed++
				if !strings.Contains(exec.Error, "scheduler start") {
					t.Errorf("job %d: the ended run does not say what observed it: %q", job.ID, exec.Error)
				}
			case scheduler.JobStatusCompleted:
				completed++
			}
		}
		if failed != 1 || completed != 1 || len(history) != 2 {
			t.Errorf("job %d has %d failed and %d completed of %d runs, want the abandoned run ended once and one new run",
				job.ID, failed, completed, len(history))
		}
	}
	if extra := len(ran); extra != 0 {
		t.Errorf("the jobs ran %d more times than the one retry each", extra)
	}
}

// TestScheduler_SlowRunOfALiveEngineIsLeftAlone: a run its own engine still
// holds is not ended, however many passes go by while it works.
func TestScheduler_SlowRunOfALiveEngineIsLeftAlone(t *testing.T) {
	store := NewStorage(newMockKVStore())
	engine := scheduler.New(abandonedTestConfig(), store)
	started := make(chan struct{}, 16)
	release := make(chan struct{})
	if err := engine.RegisterHandler("work", func(ctx context.Context, _ *scheduler.Job) (*scheduler.JobResult, error) {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return &scheduler.JobResult{Success: true}, ctx.Err()
	}); err != nil {
		t.Fatalf("RegisterHandler: %v", err)
	}
	startEngine(t, engine)
	slow := workJob(scheduler.OwnerTypeTenant, "acme")
	if err := engine.ScheduleJob(context.Background(), slow); err != nil {
		t.Fatalf("ScheduleJob: %v", err)
	}
	waitSignal(t, started, "the slow job never started")

	// Quick jobs scheduled one after another prove that whole passes ran
	// while the slow one was working.
	for range 5 {
		quick := make(chan struct{}, 1)
		name := "quick-" + time.Now().Format("150405.000000000")
		if err := engine.RegisterHandler(name, func(context.Context, *scheduler.Job) (*scheduler.JobResult, error) {
			quick <- struct{}{}
			return &scheduler.JobResult{Success: true}, nil
		}); err != nil {
			t.Fatalf("RegisterHandler: %v", err)
		}
		job := workJob(scheduler.OwnerTypeSystem, "")
		job.Handler = name
		if err := engine.ScheduleJob(context.Background(), job); err != nil {
			t.Fatalf("ScheduleJob: %v", err)
		}
		waitSignal(t, quick, "a pass did not run its due job")
	}

	held, err := store.GetJob(context.Background(), slow.ID, "acme")
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if held.Status != scheduler.JobStatusRunning || held.FailCount != 0 {
		t.Errorf("the slow job is %s with %d failures, want running with none", held.Status, held.FailCount)
	}
	if len(started) != 0 {
		t.Error("the slow job was started a second time")
	}
	close(release)
}

// TestListRunningJobs_NamesEveryOwnersRunningJobs: the listing covers the
// platform and every tenant, past the first page, and only running jobs.
func TestListRunningJobs_NamesEveryOwnersRunningJobs(t *testing.T) {
	store := NewStorage(newMockKVStore())
	const perOwner = 130
	id := uint64(0)
	want := make(map[uint64]string)
	for _, tenantID := range []string{"", "acme", "globex"} {
		owner := scheduler.OwnerTypeTenant
		if tenantID == "" {
			owner = scheduler.OwnerTypeSystem
		}
		for i := range perOwner + 1 {
			id++
			job := workJob(owner, tenantID)
			job.ID = id
			job.Status = scheduler.JobStatusRunning
			if i == perOwner {
				job.Status = scheduler.JobStatusPending
			} else {
				want[id] = tenantID
			}
			if err := store.CreateJob(context.Background(), job); err != nil {
				t.Fatalf("CreateJob: %v", err)
			}
		}
	}

	running, err := store.ListRunningJobs(context.Background())
	if err != nil {
		t.Fatalf("ListRunningJobs: %v", err)
	}
	for _, job := range running {
		if tenantID, ok := want[job.ID]; !ok || tenantID != scheduler.JobTenantID(job) {
			t.Errorf("job %d of %q is listed (%s), want each running job once under its owner",
				job.ID, scheduler.JobTenantID(job), job.Status)
		}
		delete(want, job.ID)
	}
	if len(want) != 0 {
		t.Errorf("%d running jobs are not listed", len(want))
	}
}
