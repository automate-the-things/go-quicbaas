package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"
)

// listingStorage is a store that can name its running jobs.
type listingStorage struct {
	*mockJobStorage
	err   error
	calls int
	// afterList, when set, runs once a listing is taken and before the
	// engine acts on it.
	afterList func()
}

func (l *listingStorage) ListRunningJobs(ctx context.Context) ([]*Job, error) {
	l.calls++
	if l.err != nil {
		return nil, l.err
	}
	jobs, _, err := l.ListJobs(ctx, &JobQuery{Status: JobStatusRunning})
	listed := make([]*Job, len(jobs))
	for i, job := range jobs {
		snapshot := *job
		listed[i] = &snapshot
	}
	if l.afterList != nil {
		l.afterList()
	}
	return listed, err
}

// TestEarlierRuns_AFailedPassIsRepeatedAndSparesOwnRuns: a pass that cannot
// list the running jobs settles nothing; the next one ends the run left
// behind, spares the run this engine started meanwhile, and is the last.
func TestEarlierRuns_AFailedPassIsRepeatedAndSparesOwnRuns(t *testing.T) {
	storage := &listingStorage{mockJobStorage: newMockJobStorage(), err: errors.New("store unavailable")}
	engine := New(DefaultConfig(), storage)
	left := seedRunningJob(t, storage.mockJobStorage, runningRecoveryJob())

	engine.recoverRunsOfEarlierProcess(context.Background())
	if got := storedJob(t, storage.mockJobStorage, left.ID); got.Status != JobStatusRunning {
		t.Fatalf("after a failed listing the job is %s, want it untouched", got.Status)
	}

	own := runningRecoveryJob()
	own.RunStartedAt = recoveryFiring.Add(time.Second)
	seedRunningJob(t, storage.mockJobStorage, own)
	engine.noteOwnRun(own)

	storage.err = nil
	engine.recoverRunsOfEarlierProcess(context.Background())
	if got := storedJob(t, storage.mockJobStorage, left.ID); got.Status != JobStatusPending || got.FailCount != 1 {
		t.Errorf("the run left behind is %s with %d failures, want pending with 1", got.Status, got.FailCount)
	}
	if got := storedJob(t, storage.mockJobStorage, own.ID); got.Status != JobStatusRunning {
		t.Errorf("this engine's own run is %s, want it left running", got.Status)
	}

	engine.recoverRunsOfEarlierProcess(context.Background())
	if storage.calls != 2 {
		t.Errorf("the running jobs were listed %d times, want 2: nothing is left to find once a pass settled", storage.calls)
	}
}

// TestEarlierRuns_ARunStartedAfterTheListingIsSpared: between the listing and
// the recovery the job was canceled and triggered again under the same
// firing. What was seen of the first run does not end the second.
func TestEarlierRuns_ARunStartedAfterTheListingIsSpared(t *testing.T) {
	storage := &listingStorage{mockJobStorage: newMockJobStorage()}
	engine := New(DefaultConfig(), storage)
	job := runningRecoveryJob()
	job.RunStartedAt = recoveryFiring
	seedRunningJob(t, storage.mockJobStorage, job)
	storage.afterList = func() {
		again := *job
		again.RunStartedAt = recoveryFiring.Add(time.Minute)
		if err := storage.UpdateJob(context.Background(), &again); err != nil {
			t.Fatalf("UpdateJob: %v", err)
		}
	}

	engine.recoverRunsOfEarlierProcess(context.Background())
	if got := storedJob(t, storage.mockJobStorage, job.ID); got.Status != JobStatusRunning || got.FailCount != 0 {
		t.Errorf("the second run is %s with %d failures, want running with none", got.Status, got.FailCount)
	}
}

// TestEarlierRuns_AClusteredEngineEndsNoRunOnItsOwn: another node may hold the
// run, and nothing in the store says whether that node is alive.
func TestEarlierRuns_AClusteredEngineEndsNoRunOnItsOwn(t *testing.T) {
	storage := &listingStorage{mockJobStorage: newMockJobStorage()}
	engine, err := NewWithClustering(DefaultConfig(), storage, "1", nil)
	if err != nil {
		t.Fatalf("NewWithClustering: %v", err)
	}
	job := seedRunningJob(t, storage.mockJobStorage, runningRecoveryJob())

	engine.recoverRunsOfEarlierProcess(context.Background())
	if got := storedJob(t, storage.mockJobStorage, job.ID); got.Status != JobStatusRunning {
		t.Errorf("a run another node may hold is %s, want it left running", got.Status)
	}
	if storage.calls != 0 {
		t.Errorf("a clustered engine listed the running jobs %d times, want none", storage.calls)
	}
}
