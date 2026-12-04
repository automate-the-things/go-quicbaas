package quicbaas

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
)

// TestGetJobsDueForExecution_IncludesTenantJobsFromTheIndex checks that due-job
// discovery returns a tenant's due jobs as well as the system's, and skips
// tenant keys that are not job records.
func TestGetJobsDueForExecution_IncludesTenantJobsFromTheIndex(t *testing.T) {
	ctx := context.Background()
	kv := newMockKVStore()
	storage := NewStorage(kv)
	now := time.Now()

	sysJob := createTestJob("sys-due", scheduler.OwnerTypeSystem, "")
	sysJob.NextRun = now.Add(-time.Hour)
	if err := storage.CreateJob(ctx, sysJob); err != nil {
		t.Fatalf("CreateJob(system): %v", err)
	}

	tenantJob := createTestJob("acme-due", scheduler.OwnerTypeTenant, "acme")
	tenantJob.NextRun = now.Add(-time.Hour)
	if err := storage.CreateJob(ctx, tenantJob); err != nil {
		t.Fatalf("CreateJob(tenant due): %v", err)
	}

	futureJob := createTestJob("acme-future", scheduler.OwnerTypeTenant, "acme")
	futureJob.NextRun = now.Add(time.Hour)
	if err := storage.CreateJob(ctx, futureJob); err != nil {
		t.Fatalf("CreateJob(tenant future): %v", err)
	}

	// Job-shaped records under keys that are not job records.
	decoy := createTestJob("decoy", scheduler.OwnerTypeTenant, "acme")
	decoy.ID = 999
	decoy.NextRun = now.Add(-time.Hour)
	raw, err := json.Marshal(decoy)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if err := kv.Put(ctx, "t:acme:scheduler/executions/1", raw); err != nil {
		t.Fatalf("Put execution: %v", err)
	}
	if err := kv.Put(ctx, "t:acme:data/1", raw); err != nil {
		t.Fatalf("Put data: %v", err)
	}

	due, err := storage.GetJobsDueForExecution(ctx, now, 100, nil)
	if err != nil {
		t.Fatalf("GetJobsDueForExecution: %v", err)
	}
	if len(due) != 2 {
		names := make([]string, 0, len(due))
		for _, j := range due {
			names = append(names, j.Name)
		}
		t.Fatalf("expected 2 due jobs, got %d: %v", len(due), names)
	}
	var sawSys, sawTenant bool
	for _, j := range due {
		switch j.Name {
		case "sys-due":
			sawSys = true
		case "acme-due":
			sawTenant = true
			if j.OwnerID != "acme" {
				t.Errorf("tenant job OwnerID = %q, want %q", j.OwnerID, "acme")
			}
		default:
			t.Errorf("unexpected due job %q", j.Name)
		}
	}
	if !sawSys || !sawTenant {
		t.Errorf("sawSys=%v sawTenant=%v, want both", sawSys, sawTenant)
	}
}

// TestGetJobsDueForExecution_UnreadableTenantJobDoesNotBlockTheBatch: one
// tenant job whose stored record cannot be read must not hold back the other
// due jobs. The healthy batch comes back with an error naming the bad job.
func TestGetJobsDueForExecution_UnreadableTenantJobDoesNotBlockTheBatch(t *testing.T) {
	ctx := context.Background()
	kv := newMockKVStore()
	storage := NewStorage(kv)
	now := time.Now()

	sysJob := createTestJob("sys-due", scheduler.OwnerTypeSystem, "")
	sysJob.NextRun = now.Add(-time.Hour)
	if err := storage.CreateJob(ctx, sysJob); err != nil {
		t.Fatalf("CreateJob(system): %v", err)
	}
	bad := createTestJob("acme-bad", scheduler.OwnerTypeTenant, "acme")
	bad.NextRun = now.Add(-time.Hour)
	if err := storage.CreateJob(ctx, bad); err != nil {
		t.Fatalf("CreateJob(tenant): %v", err)
	}
	if err := kv.Put(ctx, keyForJobByID(bad.ID, "acme"), []byte("{not json")); err != nil {
		t.Fatalf("Put malformed record: %v", err)
	}

	due, err := storage.GetJobsDueForExecution(ctx, now, 100, nil)
	if len(due) != 1 || due[0].Name != "sys-due" {
		t.Fatalf("due = %d jobs, want only the system job", len(due))
	}
	var storageErr *scheduler.ErrStorageError
	if !errors.As(err, &storageErr) || storageErr.Op != "GetJobsDueForExecution.read" {
		t.Fatalf("error = %v, want *ErrStorageError on GetJobsDueForExecution.read", err)
	}
	if !strings.Contains(err.Error(), "job "+strconv.FormatUint(bad.ID, 10)) {
		t.Errorf("error %q does not name the unreadable job %d", err, bad.ID)
	}
}

// TestGetJobsDueForExecution_TenantJobsShareLimit checks that the system
// and tenant scans share one limit.
func TestGetJobsDueForExecution_TenantJobsShareLimit(t *testing.T) {
	ctx := context.Background()
	storage := NewStorage(newMockKVStore())
	now := time.Now()

	for i := 0; i < 3; i++ {
		sys := createTestJob("sys", scheduler.OwnerTypeSystem, "")
		sys.NextRun = now.Add(-time.Hour)
		if err := storage.CreateJob(ctx, sys); err != nil {
			t.Fatalf("CreateJob(system): %v", err)
		}
		ten := createTestJob("acme", scheduler.OwnerTypeTenant, "acme")
		ten.NextRun = now.Add(-time.Hour)
		if err := storage.CreateJob(ctx, ten); err != nil {
			t.Fatalf("CreateJob(tenant): %v", err)
		}
	}

	due, err := storage.GetJobsDueForExecution(ctx, now, 4, nil)
	if err != nil {
		t.Fatalf("GetJobsDueForExecution: %v", err)
	}
	if len(due) != 4 {
		t.Fatalf("expected 4 due jobs, got %d", len(due))
	}
}

// TestScheduler_RunsDueTenantJobAutomatically checks that the scheduler,
// over the real store, runs a tenant-owned job when it comes due.
func TestScheduler_RunsDueTenantJobAutomatically(t *testing.T) {
	cfg := scheduler.DefaultConfig()
	cfg.TickInterval = 10 * time.Millisecond
	engine := scheduler.New(cfg, NewStorage(newMockKVStore()))

	ran := make(chan *scheduler.Job, 4)
	engine.RegisterHandler("noop", func(_ context.Context, job *scheduler.Job) (*scheduler.JobResult, error) {
		ran <- job
		return &scheduler.JobResult{}, nil
	})
	startEngine(t, engine)

	job := &scheduler.Job{
		Name:           "acme-oneshot",
		OwnerType:      scheduler.OwnerTypeTenant,
		OwnerID:        "acme",
		TargetTenantID: "acme",
		Type:           scheduler.JobTypeOneShot,
		Handler:        "noop",
		Timeout:        time.Minute,
		ExecuteAt:      time.Now().Add(50 * time.Millisecond),
	}
	if err := engine.ScheduleJob(context.Background(), job); err != nil {
		t.Fatalf("ScheduleJob: %v", err)
	}

	select {
	case got := <-ran:
		if got.OwnerID != "acme" {
			t.Errorf("job OwnerID = %q, want %q", got.OwnerID, "acme")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("tenant job was not run within 10s")
	}
}

// TestClusteredScheduler_ForeignAffinityJobsDoNotStarveOtherTenants pins the
// fix for a tenant that fills every due-job batch with jobs pinned to a node
// that does not exist: this node can never run them, so they must not crowd
// out another tenant's due job.
func TestClusteredScheduler_ForeignAffinityJobsDoNotStarveOtherTenants(t *testing.T) {
	kv := newMockKVStore()
	store := newClusteredStoreOver(t, kv)

	cfg := scheduler.DefaultConfig()
	cfg.TickInterval = 10 * time.Millisecond
	cfg.MaxConcurrentJobs = 2

	engine, err := scheduler.NewWithClustering(cfg, store, "node-a", nil)
	if err != nil {
		t.Fatalf("NewWithClustering: %v", err)
	}
	ran := make(chan uint64, 16)
	engine.RegisterHandler("noop", func(_ context.Context, job *scheduler.Job) (*scheduler.JobResult, error) {
		ran <- job.ID
		return &scheduler.JobResult{}, nil
	})
	startEngine(t, engine)

	ctx := context.Background()
	past := time.Now().Add(-time.Hour)
	ghosts := map[uint64]bool{}
	for i := 0; i < 2; i++ {
		j := createTestJob("aaa-pinned", scheduler.OwnerTypeTenant, "aaa")
		j.Handler = "noop"
		j.ExecuteAt = past
		j.NextRun = past
		j.NodeAffinity = "node-ghost"
		if err := store.CreateJob(ctx, j); err != nil {
			t.Fatalf("CreateJob(aaa): %v", err)
		}
		ghosts[j.ID] = true
	}
	z := createTestJob("zzz-job", scheduler.OwnerTypeTenant, "zzz")
	z.Handler = "noop"
	z.ExecuteAt = past
	z.NextRun = past
	if err := store.CreateJob(ctx, z); err != nil {
		t.Fatalf("CreateJob(zzz): %v", err)
	}

	deadline := time.After(5 * time.Second)
	for {
		select {
		case id := <-ran:
			if ghosts[id] {
				t.Fatalf("job %d pinned to node-ghost ran on node-a", id)
			}
			if id == z.ID {
				return
			}
		case <-deadline:
			t.Fatal("zzz tenant job was not run within 5s")
		}
	}
}

// TestGetJobsDueForExecution_IneligibleJobsDoNotConsumeLimit checks that a
// job the eligible predicate rejects is skipped without using up the limit.
func TestGetJobsDueForExecution_IneligibleJobsDoNotConsumeLimit(t *testing.T) {
	ctx := context.Background()
	storage := NewStorage(newMockKVStore())
	now := time.Now()

	for i := 0; i < 2; i++ {
		j := createTestJob("aaa-pinned", scheduler.OwnerTypeTenant, "aaa")
		j.NextRun = now.Add(-time.Hour)
		j.NodeAffinity = "node-ghost"
		if err := storage.CreateJob(ctx, j); err != nil {
			t.Fatalf("CreateJob(aaa): %v", err)
		}
	}
	z := createTestJob("zzz-job", scheduler.OwnerTypeTenant, "zzz")
	z.NextRun = now.Add(-time.Hour)
	if err := storage.CreateJob(ctx, z); err != nil {
		t.Fatalf("CreateJob(zzz): %v", err)
	}

	due, err := storage.GetJobsDueForExecution(ctx, now, 2, func(j *scheduler.Job) bool { return j.NodeAffinity == "" })
	if err != nil {
		t.Fatalf("GetJobsDueForExecution: %v", err)
	}
	if len(due) != 1 || due[0].ID != z.ID {
		t.Fatalf("expected only the zzz job, got %d jobs", len(due))
	}
}
