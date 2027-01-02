// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

// The package is external, deliberately: the test needs the REAL tenant-scoped
// storage (storage/quicbaas), which imports pkg/scheduler, and an in-package
// test importing it back would be a cycle. Everything here drives the public
// surface: TriggerJob, Start, RegisterHandler.
package scheduler_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	quicbaasstorage "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/storage/quicbaas"
)

// TestTriggerJob_CarriesTheTenantScopeToTheExecution is the collision the
// scope rule exists for, on the real tenant-scoped store: a SYSTEM job and a
// TENANT job share one numeric id, and a tenant trigger must execute the
// tenant's job — never the system job that happens to share its id, and never
// nothing.
//
// Measured before the fix (Codex review 859 on go-quicbaas#83): TriggerJob
// validated under the caller's scope but queued only the bare id, and the
// drain reloaded with the SYSTEM scope — so this test executed the system
// handler. The failure is silent and total, which is why the collision is
// staged on the real store rather than the mock (the mock keys by id alone
// and cannot hold two jobs with one id).
//
// Mutation evidence: reverting the reload to GetJob(id, "") executes the
// system handler and fails both assertions.
func TestTriggerJob_CarriesTheTenantScopeToTheExecution(t *testing.T) {
	storage := quicbaasstorage.NewStorage(kvstore.NewMemory())
	ctx := context.Background()
	far := time.Now().Add(24 * time.Hour)

	const sharedID = 77
	system := &scheduler.Job{
		ID: sharedID, Name: "system-77", Type: scheduler.JobTypeOneShot, Handler: "system-handler",
		Status: scheduler.JobStatusPending, OwnerType: scheduler.OwnerTypeSystem, NextRun: far, ExecuteAt: far,
	}
	tenant := &scheduler.Job{
		ID: sharedID, Name: "tenant-77", Type: scheduler.JobTypeOneShot, Handler: "tenant-handler",
		Status: scheduler.JobStatusPending, OwnerType: scheduler.OwnerTypeTenant, OwnerID: "acme", NextRun: far, ExecuteAt: far,
	}
	if err := storage.CreateJob(ctx, system); err != nil {
		t.Fatalf("CreateJob(system): %v", err)
	}
	if err := storage.CreateJob(ctx, tenant); err != nil {
		t.Fatalf("CreateJob(tenant): %v", err)
	}

	engine := scheduler.New(scheduler.DefaultConfig(), storage)
	var systemRuns, tenantRuns atomic.Int32
	if err := engine.RegisterHandler("system-handler", func(context.Context, *scheduler.Job) (*scheduler.JobResult, error) {
		systemRuns.Add(1)
		return &scheduler.JobResult{}, nil
	}); err != nil {
		t.Fatalf("RegisterHandler: %v", err)
	}
	if err := engine.RegisterHandler("tenant-handler", func(context.Context, *scheduler.Job) (*scheduler.JobResult, error) {
		tenantRuns.Add(1)
		return &scheduler.JobResult{}, nil
	}); err != nil {
		t.Fatalf("RegisterHandler: %v", err)
	}
	if err := engine.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = engine.Stop(context.Background()) }()

	if err := engine.TriggerJob(ctx, sharedID, "acme"); err != nil {
		t.Fatalf("TriggerJob: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for tenantRuns.Load() == 0 && systemRuns.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("neither handler ran: the trigger found no job in the scope it reloaded with")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := systemRuns.Load(); got != 0 {
		t.Fatalf("the SYSTEM job ran %d time(s) for a tenant trigger: the scope was lost on the queue", got)
	}
	if got := tenantRuns.Load(); got != 1 {
		t.Fatalf("the tenant job ran %d time(s), want 1", got)
	}
}

// TestRetriggerStrandedFiring_IsBoundToTheObservedFiring is the double-fire
// guard for the repair path (Codex 879 #1 on go-quicbaas#83): between the
// checker's "no run is executing this firing" and the dispatch actually
// running, the legitimate execution can begin, or the job can complete onto
// a new firing. The bound dispatch must decline both; only a job still
// Pending on exactly the observed firing runs.
//
// Mutation evidence: passing time.Time{} through the trigger queue (the old
// unbound dispatch) runs the handler in both stale cases and fails the
// zero-run assertions.
func TestRetriggerStrandedFiring_IsBoundToTheObservedFiring(t *testing.T) {
	storage := quicbaasstorage.NewStorage(kvstore.NewMemory())
	ctx := context.Background()
	firing := time.Now().Add(24 * time.Hour)

	job := &scheduler.Job{
		Name: "stranded", Type: scheduler.JobTypeRecurring, Schedule: distantSchedule(), Handler: "stranded-handler",
		Status: scheduler.JobStatusPending, OwnerType: scheduler.OwnerTypeSystem, NextRun: firing, UpdatedAt: firing,
	}
	if err := storage.CreateJob(ctx, job); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	engine := scheduler.New(scheduler.DefaultConfig(), storage)
	var runs atomic.Int32
	release := make(chan struct{})
	// The first execution is the live one, started by the engine itself and
	// held until the test releases it; runs counts every execution after it.
	var calls atomic.Int32
	live := newHeldHandler()
	if err := engine.RegisterHandler("stranded-handler", func(ctx context.Context, j *scheduler.Job) (*scheduler.JobResult, error) {
		if calls.Add(1) == 1 {
			return live.run(ctx, j)
		}
		runs.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return &scheduler.JobResult{}, nil
	}); err != nil {
		t.Fatalf("RegisterHandler: %v", err)
	}
	if err := engine.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		live.release()
		close(release)
		_ = engine.Stop(context.Background())
	}()

	// Stale observation at queue time: the firing has moved on.
	if err := engine.RetriggerStrandedFiring(ctx, job.ID, "", firing.Add(-time.Minute)); err == nil {
		t.Fatal("a repair bound to a firing the job is no longer pending on was accepted")
	}
	// Zero binding is refused outright.
	if err := engine.RetriggerStrandedFiring(ctx, job.ID, "", time.Time{}); err == nil {
		t.Fatal("a repair bound to no firing was accepted")
	}

	// The firing's execution begins: the engine itself runs the job. It is
	// not stored as Running before Start, nor written Running by the test:
	// the run loop's first step ends every run this engine did not start, and
	// would put such a job back to Pending at a moment the test does not
	// control. A repair observed before the execution began is refused at
	// queue time, where the job is seen Running; the binding in executeJob is
	// not reached here.
	if err := engine.TriggerJob(ctx, job.ID, ""); err != nil {
		t.Fatalf("TriggerJob (live execution): %v", err)
	}
	live.waitStarted(t, "live")
	if err := engine.RetriggerStrandedFiring(ctx, job.ID, "", firing); err == nil {
		t.Fatal("a repair for a job already running was accepted")
	}
	if got := runs.Load(); got != 0 {
		t.Fatalf("the handler ran %d time(s) beside the live execution", got)
	}
	live.release()
	waitNotRunning(t, storage, job.ID)
	requireNoFiringDue(t, storage, job.ID)
	if got := runs.Load(); got != 0 {
		t.Fatalf("the handler ran %d time(s) beside the live execution", got)
	}

	// The honest case: pending on the observed firing end to end.
	job.Status = scheduler.JobStatusPending
	if err := storage.UpdateJob(ctx, job); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}
	if err := engine.RetriggerStrandedFiring(ctx, job.ID, "", firing); err != nil {
		t.Fatalf("RetriggerStrandedFiring: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for runs.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the bound repair never ran the handler")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("the handler ran %d time(s), want 1", got)
	}
}

// TestManualTrigger_NeverRunsBesideALiveExecution: an operator's "run now"
// carries no firing, and used to slip past every status gate onto a job whose
// execution had begun after the trigger-time precheck. Both gates are driven
// here against an execution the engine itself is running, its handler held
// until the test releases it:
//
//   - TriggerJob's precheck refuses a trigger for the running job;
//   - a trigger whose precheck passed while the job was still Pending reaches
//     executeJob only after the live execution has begun, and the Running
//     refusal there declines it as a stale dispatch.
//
// The engine runs the execution itself, and does not find it stored as
// running, because the run loop's first step ends every run this engine did
// not start: a job stored as Running before Start is a run an earlier process
// left, and it goes back to Pending at a moment the test does not control.
func TestManualTrigger_NeverRunsBesideALiveExecution(t *testing.T) {
	storage := quicbaasstorage.NewStorage(kvstore.NewMemory())
	ctx := context.Background()
	far := time.Now().Add(24 * time.Hour)
	job := &scheduler.Job{
		Name: "busy", Type: scheduler.JobTypeRecurring, Schedule: distantSchedule(), Handler: "busy-handler",
		Status: scheduler.JobStatusPending, OwnerType: scheduler.OwnerTypeSystem, NextRun: far, UpdatedAt: far,
	}
	if err := storage.CreateJob(ctx, job); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	// Two hold jobs fill both execution slots, so that both triggers for the
	// busy job are queued while it is still Pending and nothing can run it.
	holdA := &scheduler.Job{
		Name: "hold-a", Type: scheduler.JobTypeOneShot, Handler: "hold-a-handler",
		Status: scheduler.JobStatusPending, OwnerType: scheduler.OwnerTypeSystem, NextRun: far, ExecuteAt: far,
	}
	holdB := &scheduler.Job{
		Name: "hold-b", Type: scheduler.JobTypeOneShot, Handler: "hold-b-handler",
		Status: scheduler.JobStatusPending, OwnerType: scheduler.OwnerTypeSystem, NextRun: far, ExecuteAt: far,
	}
	for _, j := range []*scheduler.Job{holdA, holdB} {
		if err := storage.CreateJob(ctx, j); err != nil {
			t.Fatalf("CreateJob(%s): %v", j.Name, err)
		}
	}

	config := scheduler.DefaultConfig()
	config.MaxConcurrentJobs = 2
	engine := scheduler.New(config, storage)
	busy, gateA, gateB := newHeldHandler(), newHeldHandler(), newHeldHandler()
	for name, h := range map[string]*heldHandler{"busy-handler": busy, "hold-a-handler": gateA, "hold-b-handler": gateB} {
		if err := engine.RegisterHandler(name, h.run); err != nil {
			t.Fatalf("RegisterHandler(%s): %v", name, err)
		}
	}
	if err := engine.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Every handler is released whatever assertion fails, before Stop waits
	// for them.
	defer func() {
		gateA.release()
		gateB.release()
		busy.release()
		_ = engine.Stop(context.Background())
	}()

	for _, j := range []*scheduler.Job{holdA, holdB} {
		if err := engine.TriggerJob(ctx, j.ID, ""); err != nil {
			t.Fatalf("TriggerJob(%s): %v", j.Name, err)
		}
	}
	gateA.waitStarted(t, "hold-a")
	gateB.waitStarted(t, "hold-b")

	// Both triggers pass the precheck: the job is Pending and no slot is free
	// to run it. The second is the stale one.
	if err := engine.TriggerJob(ctx, job.ID, ""); err != nil {
		t.Fatalf("TriggerJob (live): %v", err)
	}
	if err := engine.TriggerJob(ctx, job.ID, ""); err != nil {
		t.Fatalf("TriggerJob (stale precheck): %v", err)
	}

	// Freeing one slot starts the live execution; the stale dispatch waits
	// for the other.
	gateA.release()
	busy.waitStarted(t, "busy")

	if err := engine.TriggerJob(ctx, job.ID, ""); err == nil {
		t.Fatal("a manual trigger for a running job was accepted at the precheck")
	}

	// The stale dispatch reaches executeJob while the execution is live.
	gateB.release()
	deadline := time.Now().Add(5 * time.Second)
	for engine.StaleDispatches() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the dispatch whose precheck went stale never reached the executeJob gate")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := engine.StaleDispatches(); got != 1 {
		t.Fatalf("%d stale dispatches declined, want 1", got)
	}
	if got := busy.calls.Load(); got != 1 {
		t.Fatalf("the handler ran %d time(s) beside the live execution", got-1)
	}

	busy.release()
	waitNotRunning(t, storage, job.ID)
	requireNoFiringDue(t, storage, job.ID)
	if got := busy.calls.Load(); got != 1 {
		t.Fatalf("the handler ran %d time(s), want 1", got)
	}
	if err := engine.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

// heldHandler is a job handler that holds every execution until it is
// released, or the engine cancels the execution.
type heldHandler struct {
	calls    atomic.Int32
	started  chan struct{}
	released chan struct{}
	once     sync.Once
}

func newHeldHandler() *heldHandler {
	return &heldHandler{started: make(chan struct{}, 1), released: make(chan struct{})}
}

func (h *heldHandler) run(ctx context.Context, _ *scheduler.Job) (*scheduler.JobResult, error) {
	h.calls.Add(1)
	select {
	case h.started <- struct{}{}:
	default:
	}
	select {
	case <-h.released:
	case <-ctx.Done():
	}
	return &scheduler.JobResult{}, nil
}

func (h *heldHandler) release() { h.once.Do(func() { close(h.released) }) }

func (h *heldHandler) waitStarted(t *testing.T, what string) {
	t.Helper()
	select {
	case <-h.started:
	case <-time.After(5 * time.Second):
		t.Fatalf("the %s handler never started", what)
	}
}

// waitNotRunning waits, bounded, until the job's record no longer says Running.
func waitNotRunning(t *testing.T, storage *quicbaasstorage.Storage, id uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		current, err := storage.GetJob(context.Background(), id, "")
		if err != nil {
			t.Fatalf("GetJob: %v", err)
		}
		if current.Status != scheduler.JobStatusRunning {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the released execution never concluded")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// distantSchedule is a cron schedule whose next firing is always months away.
// A concluded run of a recurring job moves the job on to its schedule's next
// firing, so with a frequent schedule the engine's own sweep could run the
// handler again before a test's last assertion on the number of runs.
func distantSchedule() string {
	now := time.Now()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 6, 0).Month()
	return fmt.Sprintf("0 0 1 %d *", month)
}

// requireNoFiringDue fails the test unless the job's next firing is too far
// away for the engine's sweep to run it while the test is still asserting.
func requireNoFiringDue(t *testing.T, storage *quicbaasstorage.Storage, id uint64) {
	t.Helper()
	current, err := storage.GetJob(context.Background(), id, "")
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if wait := time.Until(current.NextRun); wait < time.Hour {
		t.Fatalf("the job fires again in %s: its handler can run before the test's last assertion", wait)
	}
}
