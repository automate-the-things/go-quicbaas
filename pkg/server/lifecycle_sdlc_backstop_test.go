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

package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// countingSweeper records every pass and announces it on a channel, so
// a test waits for a sweep rather than sleeping past one.
type countingSweeper struct {
	passes   atomic.Int64
	swept    chan struct{}
	nudged   int
	err      error
	failures []error
}

func newCountingSweeper() *countingSweeper {
	return &countingSweeper{swept: make(chan struct{}, 16)}
}

// Sweep implements sdlcBackstopSweeper.
func (s *countingSweeper) Sweep(ctx context.Context, _ orchestration.TenantLister) (int, error) {
	s.passes.Add(1)
	select {
	case s.swept <- struct{}{}:
	default:
	}
	if s.err != nil {
		return 0, s.err
	}
	return s.nudged, ctx.Err()
}

// SweepFailures implements sdlcBackstopSweeper: drained, so a failure is reported
// once and not on every later pass.
func (s *countingSweeper) SweepFailures() []error {
	failures := s.failures
	s.failures = nil
	return failures
}

// staticTenantLister is a tenant source for the loop.
type staticTenantLister struct{ ids []string }

func (l *staticTenantLister) ListTenantIDs(context.Context) ([]string, error) {
	return l.ids, nil
}

func awaitBackstopSweep(t *testing.T, what string, s *countingSweeper) {
	t.Helper()
	select {
	case <-s.swept:
	case <-time.After(5 * time.Second):
		t.Fatalf("the %s did not sweep", what)
	}
}

// triageBackstop and reviewFloor build the two backstops the loop drives, so
// a test names only what it is varying.
func triageBackstop(sweeper sdlcBackstopSweeper, interval time.Duration) sdlcBackstop {
	return sdlcBackstop{what: "triage backstop", counted: "nudged", interval: interval, sweeper: sweeper}
}

func reviewFloorBackstop(sweeper sdlcBackstopSweeper, interval time.Duration) sdlcBackstop {
	return sdlcBackstop{what: "review floor", counted: "started a review for", interval: interval, sweeper: sweeper}
}

func unblockBackstop(sweeper sdlcBackstopSweeper, interval time.Duration) sdlcBackstop {
	return sdlcBackstop{what: "unblock sweep", counted: "returned to the queue", interval: interval, sweeper: sweeper}
}

// TestRunSDLCBackstops_SweepBothAtBootAndOnTheirOwnTicks proves the boot pass
// happens for EACH backstop — the deliveries a node missed are exactly the
// ones that arrived while it was down, and that is as true of a pull request
// that went green as of an issue somebody filed — and that one goroutine
// keeps both going on their own cadences.
func TestRunSDLCBackstops_SweepBothAtBootAndOnTheirOwnTicks(t *testing.T) {
	s := testReconcileServer(t)
	triage, review := newCountingSweeper(), newCountingSweeper()

	s.runSDLCBackstops(
		triageBackstop(triage, 10*time.Millisecond),
		reviewFloorBackstop(review, 10*time.Millisecond),
		unblockBackstop(nil, time.Hour),
		sdlcBackstop{what: "security scan", interval: time.Hour},
		&staticTenantLister{ids: []string{"t1"}})
	t.Cleanup(s.stopSDLCBackstops)

	awaitBackstopSweep(t, "triage backstop", triage)
	awaitBackstopSweep(t, "triage backstop", triage)
	awaitBackstopSweep(t, "review floor", review)
	awaitBackstopSweep(t, "review floor", review)
	if triage.passes.Load() < 2 || review.passes.Load() < 2 {
		t.Fatalf("the loop must keep sweeping both, got triage=%d review=%d",
			triage.passes.Load(), review.passes.Load())
	}
}

// TestRunSDLCBackstops_TheSecurityScanSweepsAtBootAndOnItsTick proves the
// weekly scan's pass runs on the same loop: once at boot, so a week that began
// while the node was down is filed, and again on its own ticker.
func TestRunSDLCBackstops_TheSecurityScanSweepsAtBootAndOnItsTick(t *testing.T) {
	s := testReconcileServer(t)
	scan := newCountingSweeper()

	s.runSDLCBackstops(
		triageBackstop(nil, time.Hour),
		reviewFloorBackstop(nil, time.Hour),
		unblockBackstop(nil, time.Hour),
		sdlcBackstop{what: "security scan", counted: "filed the week's scan for", interval: 10 * time.Millisecond, sweeper: scan},
		&staticTenantLister{ids: []string{"t1"}})
	t.Cleanup(s.stopSDLCBackstops)

	awaitBackstopSweep(t, "security scan", scan)
	awaitBackstopSweep(t, "security scan", scan)
}

// scanPorts answers one opted-in binding in the system tenant and its forge.
type scanPorts struct {
	stubSDLCPorts
	forge *scanForge
}

func (scanPorts) ListBindings(_ context.Context, tenantID string) ([]*sdlc.ProjectBinding, error) {
	if tenantID != orchestration.SystemTenantID {
		return nil, nil
	}
	return []*sdlc.ProjectBinding{{
		ProjectID:    "p",
		Forge:        sdlc.ForgeConfig{Type: sdlc.ForgeGitea, BaseURL: "http://forge.test", Owner: "o", Repo: "r"},
		SecurityScan: sdlc.SecurityScanPolicy{Weekly: true},
	}}, nil
}

func (p scanPorts) ForgeFor(context.Context, string, sdlc.ForgeConfig) (sdlc.ForgeBackend, error) {
	return p.forge, nil
}

// scanForge files issues and has every one it filed.
type scanForge struct {
	sdlc.ForgeBackend
	created atomic.Int64
}

func (f *scanForge) CreateIssue(context.Context, sdlc.RepoRef, sdlc.IssueSpec) (*sdlc.ForgeIssue, error) {
	return &sdlc.ForgeIssue{Number: int(f.created.Add(1))}, nil
}

func (f *scanForge) GetIssue(_ context.Context, _ sdlc.RepoRef, number int) (*sdlc.ForgeIssue, error) {
	return &sdlc.ForgeIssue{Number: number}, nil
}

// TestNewSDLCSecurityScan_NodesShareTheModulesStore: the sweepers of two nodes
// keep their filing record in the module's store, so one of them files.
func TestNewSDLCSecurityScan_NodesShareTheModulesStore(t *testing.T) {
	store, err := sdlc.NewStore(&memoryTenantResolver{stores: map[string]qrdbsdk.KVStore{}})
	if err != nil {
		t.Fatal(err)
	}
	ports := scanPorts{forge: &scanForge{}}
	ctx := context.Background()
	for node, want := range []int{1, 0} {
		scan, err := newSDLCSecurityScan(ports, ports, store)
		if err != nil {
			t.Fatal(err)
		}
		n, err := scan.Sweep(ctx, &staticTenantLister{ids: []string{"t1"}})
		if failures := scan.SweepFailures(); err != nil || n != want || len(failures) > 0 {
			t.Fatalf("node %d: Sweep = %d, %v, failures %v, want %d filed", node, n, err, failures, want)
		}
	}
	filing, err := store.GetSecurityScanFiling(ctx, orchestration.SystemTenantID, "p")
	if err != nil || filing == nil || filing.Issue != 1 {
		t.Fatalf("filing = %+v, %v, want issue 1 in the module's store", filing, err)
	}
}

// TestNewSDLCSecurityScan_AMissingPortIsAnInitError.
func TestNewSDLCSecurityScan_AMissingPortIsAnInitError(t *testing.T) {
	store, err := sdlc.NewStore(&memoryTenantResolver{stores: map[string]qrdbsdk.KVStore{}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = newSDLCSecurityScan(nil, scanPorts{}, store)
	var initErr *SDLCInitError
	if !errors.As(err, &initErr) || initErr.Component != "security scan" {
		t.Fatalf("newSDLCSecurityScan = %v, want an SDLCInitError naming the security scan", err)
	}
}

// TestRunSDLCBackstops_ABackstopWithNoSweeperIsLeftOut proves a node that
// mounts one half of the module runs that half and does not spin on a ticker
// nothing answers.
func TestRunSDLCBackstops_ABackstopWithNoSweeperIsLeftOut(t *testing.T) {
	s := testReconcileServer(t)
	review := newCountingSweeper()

	s.runSDLCBackstops(
		triageBackstop(nil, 10*time.Millisecond),
		reviewFloorBackstop(review, 10*time.Millisecond),
		unblockBackstop(nil, time.Hour),
		sdlcBackstop{what: "security scan", interval: time.Hour},
		&staticTenantLister{ids: []string{"t1"}})
	t.Cleanup(s.stopSDLCBackstops)

	awaitBackstopSweep(t, "review floor", review)
	awaitBackstopSweep(t, "review floor", review)
}

// TestRunSDLCBackstops_ANonPositiveIntervalTakesTheDefault proves a
// misconfigured interval does not become a hot loop or a dead one.
func TestRunSDLCBackstops_ANonPositiveIntervalTakesTheDefault(t *testing.T) {
	s := testReconcileServer(t)
	triage, review := newCountingSweeper(), newCountingSweeper()

	s.runSDLCBackstops(
		triageBackstop(triage, 0),
		reviewFloorBackstop(review, -time.Second),
		unblockBackstop(nil, time.Hour),
		sdlcBackstop{what: "security scan", interval: time.Hour},
		&staticTenantLister{ids: []string{"t1"}})
	t.Cleanup(s.stopSDLCBackstops)

	awaitBackstopSweep(t, "triage backstop", triage)
	awaitBackstopSweep(t, "review floor", review)
	if s.sdlcBackstops == nil {
		t.Fatal("a non-positive interval started no loop")
	}
}

// TestBackstopInterval_TakesTheDefaultOnlyForNonsense proves the interval
// helper honours what an operator set and substitutes only what it cannot use.
func TestBackstopInterval_TakesTheDefaultOnlyForNonsense(t *testing.T) {
	for name, tc := range map[string]struct {
		configured time.Duration
		want       time.Duration
	}{
		"an operator's interval is kept": {2 * time.Minute, 2 * time.Minute},
		"zero takes the default":         {0, sdlc.DefaultReviewSweepInterval},
		"negative takes the default":     {-time.Hour, sdlc.DefaultReviewSweepInterval},
	} {
		t.Run(name, func(t *testing.T) {
			if got := backstopInterval(tc.configured, sdlc.DefaultReviewSweepInterval); got != tc.want {
				t.Fatalf("backstopInterval(%s) = %s, want %s", tc.configured, got, tc.want)
			}
		})
	}
}

// TestStopSDLCBackstops_EndsTheLoopAndIsIdempotent proves shutdown waits for
// the goroutine and that stopping twice is safe.
func TestStopSDLCBackstops_EndsTheLoopAndIsIdempotent(t *testing.T) {
	s := testReconcileServer(t)
	triage, review := newCountingSweeper(), newCountingSweeper()

	s.runSDLCBackstops(
		triageBackstop(triage, time.Hour),
		reviewFloorBackstop(review, time.Hour),
		unblockBackstop(nil, time.Hour),
		sdlcBackstop{what: "security scan", interval: time.Hour},
		&staticTenantLister{ids: []string{"t1"}})
	awaitBackstopSweep(t, "triage backstop", triage)
	awaitBackstopSweep(t, "review floor", review)

	s.stopSDLCBackstops()
	if s.sdlcBackstops != nil {
		t.Fatal("the loop handle must be cleared")
	}
	s.stopSDLCBackstops()
}

// TestSweepSDLCBackstop_ReportsWhatItCouldNotDo proves a failing pass and a
// per-project failure are both survivable, and that the drained failures do
// not accumulate.
func TestSweepSDLCBackstop_ReportsWhatItCouldNotDo(t *testing.T) {
	tests := []struct {
		name    string
		sweeper *countingSweeper
	}{
		{
			name:    "a pass that could not enumerate tenants",
			sweeper: &countingSweeper{swept: make(chan struct{}, 4), err: errors.New("tenant store down")},
		},
		{
			name: "a pass that skipped one project",
			sweeper: &countingSweeper{
				swept: make(chan struct{}, 4), nudged: 2,
				failures: []error{errors.New("project proj-3 refused")},
			},
		},
		{
			name:    "a clean pass",
			sweeper: &countingSweeper{swept: make(chan struct{}, 4), nudged: 3},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := testReconcileServer(t)
			backstop := reviewFloorBackstop(tc.sweeper, time.Hour)
			s.sweepSDLCBackstop(context.Background(), backstop, &staticTenantLister{ids: []string{"t1"}})
			if tc.sweeper.passes.Load() != 1 {
				t.Fatalf("one pass, got %d", tc.sweeper.passes.Load())
			}
			// A second pass must not re-report the first's failures.
			s.sweepSDLCBackstop(context.Background(), backstop, &staticTenantLister{ids: []string{"t1"}})
			if len(tc.sweeper.failures) != 0 {
				t.Fatalf("failures must be drained, got %d", len(tc.sweeper.failures))
			}
		})
	}

	// A backstop with no sweeper is a no-op rather than a nil dereference.
	s := testReconcileServer(t)
	s.sweepSDLCBackstop(context.Background(), reviewFloorBackstop(nil, time.Hour), &staticTenantLister{ids: []string{"t1"}})
}

// TestStartSDLCBackstops_RefusesQuietlyWithoutItsCollaborators proves a node
// with no tenant manager, or neither sweeper, logs and starts nothing rather
// than refusing the module's boot. The webhook path carries its own tenant and
// is unaffected, so both halves degrade to delivery-driven.
func TestStartSDLCBackstops_RefusesQuietlyWithoutItsCollaborators(t *testing.T) {
	tests := []struct {
		name           string
		triage, review sdlcBackstopSweeper
	}{
		{name: "no sweeper at all"},
		{name: "no tenant manager", triage: newCountingSweeper(), review: newCountingSweeper()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := testReconcileServer(t)
			s.config.SDLC.TriageSweepInterval = time.Hour
			s.config.SDLC.ReviewSweepInterval = time.Hour

			s.startSDLCBackstops(tc.triage, tc.review, nil, nil)
			if s.sdlcBackstops != nil {
				s.stopSDLCBackstops()
				t.Fatal("a node missing a collaborator started a backstop")
			}
		})
	}
	s := testReconcileServer(t)
	if _, ok := s.sdlcBackstopTenants(); ok {
		t.Fatal("a node with no tenant manager offered a tenant lister")
	}
}

// TestSDLCTriageForwarder_DeclaresItsShapeWithoutARuntime proves the parts
// the engine reads at REGISTRATION time answer before any module is mounted.
//
// The lease policy especially: it is read when a job takes its lease, which
// can happen before this node's module finished starting, and a triage job
// that took an on-budget lease because the policy was not yet readable would
// spend a worker slot for its whole run.
func TestSDLCTriageForwarder_DeclaresItsShapeWithoutARuntime(t *testing.T) {
	var runner orchestration.JobRunner = sdlcTriageForwarder{}

	if runner.Name() != sdlc.TriageRunnerName {
		t.Fatalf("name: want %q, got %q", sdlc.TriageRunnerName, runner.Name())
	}
	if len(runner.States()) == 0 {
		t.Fatal("the states must be readable before the module is mounted")
	}
	policy, ok := runner.(orchestration.JobLeasePolicy)
	if !ok {
		t.Fatal("the forwarder must declare the lease policy, not only the live runner")
	}
	if !policy.OffProjectBudget() {
		t.Fatal("triage must be off the project's worker budget")
	}
	want := sdlc.TriageLeaseSubject("proj-1")
	if got := policy.LeaseSubject(&orchestration.JobConfig{ProjectID: "proj-1"}); got != want {
		t.Fatalf("lease subject: want %q, got %q", want, got)
	}
	if got := policy.LeaseSubject(nil); got != "" {
		t.Fatalf("a nil config names no subject, got %q", got)
	}
	if got := policy.LeaseSubject(&orchestration.JobConfig{}); got != "" {
		t.Fatalf("a config with no project names no subject, got %q", got)
	}
}

// TestSDLCTriageForwarder_RefusesWithoutALiveModule proves the half that
// DOES need the runtime says so, rather than half-driving a job.
func TestSDLCTriageForwarder_RefusesWithoutALiveModule(t *testing.T) {
	live := sdlcModule.live.Load()
	sdlcModule.live.Store(nil)
	t.Cleanup(func() { sdlcModule.live.Store(live) })

	forwarder := sdlcTriageForwarder{}
	if err := forwarder.Validate(context.Background(), &orchestration.JobConfig{ProjectID: "p"}); !errors.Is(err, ErrSDLCUnavailable) {
		t.Fatalf("want ErrSDLCUnavailable, got %v", err)
	}
	if err := forwarder.Run(context.Background(), nil); !errors.Is(err, ErrSDLCUnavailable) {
		t.Fatalf("want ErrSDLCUnavailable, got %v", err)
	}
}

// TestSDLCPreflightForwarder_DeclaresItsShapeWithoutARuntime proves the
// preflight's name, states and lease policy are readable before the module
// is mounted, for the reason the triage forwarder's are.
func TestSDLCPreflightForwarder_DeclaresItsShapeWithoutARuntime(t *testing.T) {
	var runner orchestration.JobRunner = sdlcPreflightForwarder{}

	if runner.Name() != sdlc.PreflightRunnerName {
		t.Fatalf("name: want %q, got %q", sdlc.PreflightRunnerName, runner.Name())
	}
	if len(runner.States()) == 0 {
		t.Fatal("the states must be readable before the module is mounted")
	}
	policy, ok := runner.(orchestration.JobLeasePolicy)
	if !ok {
		t.Fatal("the forwarder must declare the lease policy, not only the live runner")
	}
	if want := sdlc.PreflightLeaseSubject("proj-1"); policy.LeaseSubject(&orchestration.JobConfig{ProjectID: "proj-1"}) != want {
		t.Fatalf("lease subject: want %q", want)
	}
	if got := policy.LeaseSubject(&orchestration.JobConfig{}); got != "" {
		t.Fatalf("a config with no project names no subject, got %q", got)
	}
}

// TestSDLCPreflightForwarder_RefusesWithoutALiveModule proves the half that
// needs the runtime says so.
func TestSDLCPreflightForwarder_RefusesWithoutALiveModule(t *testing.T) {
	live := sdlcModule.live.Load()
	sdlcModule.live.Store(nil)
	t.Cleanup(func() { sdlcModule.live.Store(live) })

	forwarder := sdlcPreflightForwarder{}
	if err := forwarder.Validate(context.Background(), &orchestration.JobConfig{ProjectID: "p"}); !errors.Is(err, ErrSDLCUnavailable) {
		t.Fatalf("want ErrSDLCUnavailable, got %v", err)
	}
	if err := forwarder.Run(context.Background(), nil); !errors.Is(err, ErrSDLCUnavailable) {
		t.Fatalf("want ErrSDLCUnavailable, got %v", err)
	}
}
