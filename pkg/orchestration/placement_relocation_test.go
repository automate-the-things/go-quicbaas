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
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

const relocationTenant = "tenant-reloc"

func testMove(session string) PlacementMove {
	return PlacementMove{
		TenantID: relocationTenant, SpecName: "reviews", SpecGeneration: 1, Role: "review",
		WorkID: session, FromHost: "host-a", ToHost: "host-b",
	}
}

func newTestRelocationStore(t *testing.T) *RelocationStore {
	t.Helper()
	store, err := NewRelocationStore(NewMemoryTaskKV())
	if err != nil {
		t.Fatalf("NewRelocationStore: %v", err)
	}
	return store
}

func mustPlace(t *testing.T, store *RelocationStore, move PlacementMove) *RelocationOrder {
	t.Helper()
	order, err := store.Place(context.Background(), move, time.Minute)
	if err != nil {
		t.Fatalf("Place: %v", err)
	}
	return order
}

func mustTake(t *testing.T, store *RelocationStore, session string) *RelocationOrder {
	t.Helper()
	order, err := store.Take(context.Background(), relocationTenant, session)
	if err != nil || order == nil {
		t.Fatalf("Take = %+v, %v; want the order", order, err)
	}
	return order
}

// fastRelocator waits long enough for a test's job and no longer.
func fastRelocator(t *testing.T, store *RelocationStore, claim, settle time.Duration) *OrderRelocator {
	t.Helper()
	r, err := NewOrderRelocator(store)
	if err != nil {
		t.Fatalf("NewOrderRelocator: %v", err)
	}
	r.claimWait, r.settleWait, r.poll = claim, settle, time.Millisecond
	return r
}

// takeWhenPlaced polls as a job between turns does, and gives up at ctx.
func takeWhenPlaced(ctx context.Context, store *RelocationStore, session string) (*RelocationOrder, error) {
	for {
		order, err := store.Take(ctx, relocationTenant, session)
		if err != nil || order != nil {
			return order, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
}

func TestDriftReport_CarriesTheSpecsProfile(t *testing.T) {
	t.Parallel()
	profile := &FleetJobProfile{CPUCores: 2, MemoryBytes: 1 << 30}
	spec := &PlacementSpec{Name: "reviews", Role: "review", Hosts: []string{"h1"}, Profile: profile}
	report := reportDrift(t, spec, driftFleet(), work("s1", "h1"))
	if report.Profile == nil || *report.Profile != *profile {
		t.Fatalf("profile = %+v, want %+v", report.Profile, profile)
	}
}

func TestRelocationStore_RefusesAStoreWithoutGuardedWrites(t *testing.T) {
	t.Parallel()
	for name, kv := range map[string]interfaces.KVStore{
		"nil": nil, "unguarded": struct{ interfaces.KVStore }{NewMemoryTaskKV()},
	} {
		var unguarded *PlacementStoreUnguardedError
		if store, err := NewRelocationStore(kv); store != nil || !errors.As(err, &unguarded) {
			t.Fatalf("%s: NewRelocationStore = %v, %v; want *PlacementStoreUnguardedError", name, store, err)
		}
	}
	if r, err := NewOrderRelocator(nil); r != nil || err == nil {
		t.Fatalf("NewOrderRelocator(nil) = %v, %v; want a refusal", r, err)
	}
}

func TestRelocationStore_AnOrderIsTakenOnceAndSettled(t *testing.T) {
	t.Parallel()
	store := newTestRelocationStore(t)
	placed := mustPlace(t, store, testMove("s1"))
	if err := store.Settle(context.Background(), placed, nil); err == nil {
		t.Fatal("an order nobody took was settled")
	}
	taken := mustTake(t, store, "s1")
	if taken.Move != testMove("s1") || taken.State != RelocationTaken {
		t.Fatalf("taken = %+v", taken)
	}
	if again, err := store.Take(context.Background(), relocationTenant, "s1"); again != nil || err != nil {
		t.Fatalf("second Take = %+v, %v; want nothing", again, err)
	}
	if err := store.Settle(context.Background(), taken, errors.New("secret detail")); err != nil {
		t.Fatalf("Settle: %v", err)
	}
	stored, err := store.get(context.Background(), relocationTenant, "s1")
	if err != nil || stored.State != RelocationFailed {
		t.Fatalf("stored = %+v, %v; want failed", stored, err)
	}
	if strings.Contains(string(stored.raw), "secret detail") {
		t.Fatal("the raw cause was stored")
	}
}

func TestRelocationStore_AWithdrawnOrderCannotBeTakenNorATakenOneWithdrawn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := newTestRelocationStore(t)

	withdrawn := mustPlace(t, store, testMove("s1"))
	if removed, err := store.remove(ctx, withdrawn); !removed || err != nil {
		t.Fatalf("remove = %v, %v", removed, err)
	}
	if order, err := store.Take(ctx, relocationTenant, "s1"); order != nil || err != nil {
		t.Fatalf("Take after withdrawal = %+v, %v; want nothing", order, err)
	}

	placed := mustPlace(t, store, testMove("s2"))
	mustTake(t, store, "s2")
	if removed, err := store.remove(ctx, placed); removed || err != nil {
		t.Fatalf("remove of a taken order = %v, %v; want it kept", removed, err)
	}
}

func TestRelocationStore_ConcurrentTakesHaveOneWinner(t *testing.T) {
	t.Parallel()
	store := newTestRelocationStore(t)
	mustPlace(t, store, testMove("s1"))
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		wins int
	)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			order, err := store.Take(context.Background(), relocationTenant, "s1")
			if err != nil {
				t.Errorf("Take: %v", err)
			}
			if order != nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d takers won, want one", wins)
	}
}

func TestRelocationStore_OnlyAnExpiredOrderIsReplaced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := newTestRelocationStore(t)
	now := time.Now().UTC()
	store.now = func() time.Time { return now }
	mustPlace(t, store, testMove("s1"))
	if _, err := store.Place(ctx, testMove("s1"), time.Minute); !errors.Is(err, ErrRelocationPending) {
		t.Fatalf("second Place = %v, want ErrRelocationPending", err)
	}
	now = now.Add(2 * time.Minute)
	if order, err := store.Take(ctx, relocationTenant, "s1"); order != nil || err != nil {
		t.Fatalf("Take of an expired order = %+v, %v; want nothing", order, err)
	}
	next := testMove("s1")
	next.ToHost = "host-c"
	mustPlace(t, store, next)
	if taken := mustTake(t, store, "s1"); taken.Move.ToHost != "host-c" {
		t.Fatalf("taken = %+v, want the replacement", taken)
	}
}

func TestRelocationStore_RefusesAMoveWithoutBothHostsOrIDs(t *testing.T) {
	t.Parallel()
	store := newTestRelocationStore(t)
	for name, edit := range map[string]func(*PlacementMove){
		"from":    func(m *PlacementMove) { m.FromHost = "" },
		"to":      func(m *PlacementMove) { m.ToHost = "" },
		"tenant":  func(m *PlacementMove) { m.TenantID = "" },
		"session": func(m *PlacementMove) { m.WorkID = "" },
	} {
		move := testMove("s1")
		edit(&move)
		if order, err := store.Place(context.Background(), move, time.Minute); order != nil || err == nil {
			t.Fatalf("a move without its %s was placed: %+v", name, order)
		}
	}
}

func TestRelocationStore_AnotherTenantsOrderIsNotTaken(t *testing.T) {
	t.Parallel()
	store := newTestRelocationStore(t)
	mustPlace(t, store, testMove("s1"))
	if order, err := store.Take(context.Background(), "tenant-other", "s1"); order != nil || err != nil {
		t.Fatalf("Take by another tenant = %+v, %v; want nothing", order, err)
	}
	mustTake(t, store, "s1")
}

func TestRelocationStore_ARecordThatDoesNotMatchItsKeyIsRefused(t *testing.T) {
	t.Parallel()
	ctx := fleetTenantContext(context.Background(), relocationTenant)
	store := newTestRelocationStore(t)
	foreign := mustPlace(t, store, testMove("s2"))
	key, err := relocationKey(testMove("s1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.kv.Put(ctx, key, foreign.raw); err != nil {
		t.Fatal(err)
	}
	if order, err := store.Take(ctx, relocationTenant, "s1"); order != nil || !errors.Is(err, ErrRelocationIncoherent) {
		t.Fatalf("Take = %+v, %v; want ErrRelocationIncoherent", order, err)
	}
	if err := store.kv.Put(ctx, key, []byte("{")); err != nil {
		t.Fatal(err)
	}
	if order, err := store.Take(ctx, relocationTenant, "s1"); order != nil || err == nil {
		t.Fatalf("Take of an undecodable record = %+v, %v; want an error", order, err)
	}
}

func TestOrderRelocator_ReportsWhatTheJobDid(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		moveErr error
		want    error
	}{
		"moved":  {nil, nil},
		"failed": {errors.New("no room"), ErrRelocationFailed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			store := newTestRelocationStore(t)
			job := make(chan error, 1)
			go func() {
				order, err := takeWhenPlaced(ctx, store, "s1")
				if err == nil {
					err = store.Settle(ctx, order, tc.moveErr)
				}
				job <- err
			}()
			err := fastRelocator(t, store, 20*time.Second, 20*time.Second).Relocate(ctx, testMove("s1"))
			if !errors.Is(err, tc.want) {
				t.Fatalf("Relocate = %v, want %v", err, tc.want)
			}
			if err := <-job; err != nil {
				t.Fatalf("job: %v", err)
			}
			if left, err := store.get(ctx, relocationTenant, "s1"); left != nil || err != nil {
				t.Fatalf("order left behind = %+v, %v", left, err)
			}
		})
	}
}

func TestOrderRelocator_AnUntakenOrderIsWithdrawn(t *testing.T) {
	t.Parallel()
	store := newTestRelocationStore(t)
	err := fastRelocator(t, store, 20*time.Millisecond, time.Second).Relocate(context.Background(), testMove("s1"))
	if !errors.Is(err, ErrRelocationNotTaken) {
		t.Fatalf("Relocate = %v, want ErrRelocationNotTaken", err)
	}
	if order, err := store.Take(context.Background(), relocationTenant, "s1"); order != nil || err != nil {
		t.Fatalf("Take after withdrawal = %+v, %v; want nothing", order, err)
	}
}

func TestOrderRelocator_ACancelledCallerWithdrawsItsOrder(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := newTestRelocationStore(t)
	seen := make(chan error, 1)
	go func() {
		// The caller ends only once its order is stored.
		defer cancel()
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if order, err := store.get(context.Background(), relocationTenant, "s1"); err != nil || order != nil {
				seen <- err
				return
			}
		}
		seen <- errors.New("no order was placed")
	}()
	err := fastRelocator(t, store, time.Minute, time.Minute).Relocate(ctx, testMove("s1"))
	if seenErr := <-seen; seenErr != nil {
		t.Fatal(seenErr)
	}
	if !errors.Is(err, ErrRelocationNotTaken) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Relocate = %v, want not taken and cancelled", err)
	}
	if left, err := store.get(context.Background(), relocationTenant, "s1"); left != nil || err != nil {
		t.Fatalf("order left behind = %+v, %v", left, err)
	}
}

func TestOrderRelocator_ATakenOrderThatNeverSettlesIsNotAMove(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store := newTestRelocationStore(t)
	job := make(chan error, 1)
	go func() {
		_, err := takeWhenPlaced(ctx, store, "s1")
		job <- err
	}()
	err := fastRelocator(t, store, 20*time.Second, 20*time.Millisecond).Relocate(ctx, testMove("s1"))
	if !errors.Is(err, ErrRelocationUnsettled) {
		t.Fatalf("Relocate = %v, want ErrRelocationUnsettled", err)
	}
	if err := <-job; err != nil {
		t.Fatalf("job: %v", err)
	}
	if _, err := store.Place(ctx, testMove("s1"), time.Minute); !errors.Is(err, ErrRelocationPending) {
		t.Fatalf("Place over a move in progress = %v, want ErrRelocationPending", err)
	}
}

// relocatingAgents records the workspaces a move discards.
type relocatingAgents struct {
	AgentService
	discarded []string
}

func (a *relocatingAgents) DiscardWorkspace(_ context.Context, ws *SessionWorkspace) error {
	a.discarded = append(a.discarded, ws.Pin.AgentHost)
	return nil
}

func (a *relocatingAgents) DiscardJobWorkspaces(context.Context, string, []string) error { return nil }

type relocationJob struct {
	run    *JobRun
	agents *relocatingAgents
	orders *RelocationStore
	audits []string
	// pinErr refuses the durable write of a status, by its pin.
	pinErr func(pin *WorkspacePlacement) error
	// hosts is every host a respawn was asked for, "" being unordered.
	hosts []string
}

// newRelocationJob is a job whose session s1 has its workspace on host-a.
func newRelocationJob(t *testing.T) *relocationJob {
	t.Helper()
	j := &relocationJob{agents: &relocatingAgents{}, orders: newTestRelocationStore(t)}
	j.run = NewJobRun(JobRunConfig{
		JobID: "job-1", Config: &JobConfig{TenantID: relocationTenant, ProjectID: "p1"},
		Agents: j.agents, Logger: &agentTestLogger{}, Relocations: j.orders,
		AuditFn: func(eventType, _ string) { j.audits = append(j.audits, eventType) },
		StoreFn: func(status *JobStatus) error {
			if j.pinErr != nil {
				return j.pinErr(status.WorkspacePin)
			}
			return nil
		},
	})
	j.run.snapshot(JobStateExecuting)
	if err := j.run.recordWorkspace(WorkspacePlacement{AgentHost: "host-a", Key: "k", Dir: "/w"}); err != nil {
		t.Fatalf("recordWorkspace: %v", err)
	}
	return j
}

// respawn provisions on the host asked for, or on the pinned one, and answers
// refuse for its host.
func (j *relocationJob) respawn(refuse map[string]error) RespawnFunc {
	return func(_ context.Context, host string) error {
		j.hosts = append(j.hosts, host)
		if pin := j.run.WorkspacePin(); host == "" && pin != nil {
			host = pin.AgentHost
		}
		if err := j.run.recordWorkspace(WorkspacePlacement{AgentHost: host, Key: "k", Dir: "/w"}); err != nil {
			return err
		}
		return refuse[host]
	}
}

func (j *relocationJob) wantState(t *testing.T, want RelocationState) {
	t.Helper()
	order, err := j.orders.get(context.Background(), relocationTenant, "s1")
	if err != nil || order == nil || order.State != want {
		t.Fatalf("order = %+v, %v; want %s", order, err, want)
	}
}

func TestJobRun_RelocateSessionMovesTheSessionAndItsPin(t *testing.T) {
	t.Parallel()
	j := newRelocationJob(t)
	mustPlace(t, j.orders, testMove("s1"))
	if err := j.run.RelocateSession(context.Background(), "s1", j.respawn(nil)); err != nil {
		t.Fatalf("RelocateSession: %v", err)
	}
	if len(j.hosts) != 1 || j.hosts[0] != "host-b" {
		t.Fatalf("respawns = %q, want host-b once", j.hosts)
	}
	if pin := j.run.Status().WorkspacePin; pin == nil || pin.AgentHost != "host-b" {
		t.Fatalf("published pin = %+v, want host-b", pin)
	}
	if len(j.agents.discarded) != 1 || j.agents.discarded[0] != "host-a" {
		t.Fatalf("discarded = %q, want the workspace left on host-a", j.agents.discarded)
	}
	if len(j.audits) != 1 || j.audits[0] != AuditSessionRelocated {
		t.Fatalf("audits = %q", j.audits)
	}
	j.wantState(t, RelocationMoved)
}

func TestJobRun_RelocateSessionGoesBackWhenTheDestinationFails(t *testing.T) {
	t.Parallel()
	j := newRelocationJob(t)
	mustPlace(t, j.orders, testMove("s1"))
	if err := j.run.RelocateSession(context.Background(), "s1", j.respawn(map[string]error{"host-b": errors.New("no room")})); err != nil {
		t.Fatalf("RelocateSession = %v, want the job to keep going", err)
	}
	if len(j.hosts) != 2 || j.hosts[0] != "host-b" || j.hosts[1] != "" {
		t.Fatalf("respawns = %q, want host-b and then back", j.hosts)
	}
	if pin := j.run.WorkspacePin(); pin == nil || pin.AgentHost != "host-a" {
		t.Fatalf("pin = %+v, want host-a restored", pin)
	}
	if len(j.agents.discarded) != 1 || j.agents.discarded[0] != "host-b" {
		t.Fatalf("discarded = %q, want the failed destination's workspace", j.agents.discarded)
	}
	if len(j.audits) != 1 || j.audits[0] != AuditSessionRelocationFailed {
		t.Fatalf("audits = %q", j.audits)
	}
	j.wantState(t, RelocationFailed)
}

func TestJobRun_RelocateSessionFailsTheJobLeftWithNoSession(t *testing.T) {
	t.Parallel()
	j := newRelocationJob(t)
	mustPlace(t, j.orders, testMove("s1"))
	noRoom, gone := errors.New("no room"), errors.New("origin gone")
	err := j.run.RelocateSession(context.Background(), "s1", j.respawn(map[string]error{"host-b": noRoom, "host-a": gone}))
	if !errors.Is(err, noRoom) || !errors.Is(err, gone) {
		t.Fatalf("RelocateSession = %v, want both failures", err)
	}
	j.wantState(t, RelocationFailed)
}

func TestJobRun_RelocateSessionKeepsTheSessionWhenItsPinCannotBeDropped(t *testing.T) {
	t.Parallel()
	j := newRelocationJob(t)
	mustPlace(t, j.orders, testMove("s1"))
	j.pinErr = func(pin *WorkspacePlacement) error {
		if pin == nil {
			return errors.New("kv: quorum lost")
		}
		return nil
	}
	if err := j.run.RelocateSession(context.Background(), "s1", j.respawn(nil)); err != nil {
		t.Fatalf("RelocateSession: %v", err)
	}
	if len(j.hosts) != 0 {
		t.Fatalf("respawned on %q with the old pin still durable", j.hosts)
	}
	if pin := j.run.Status().WorkspacePin; pin == nil || pin.AgentHost != "host-a" {
		t.Fatalf("published pin = %+v, want host-a", pin)
	}
	j.wantState(t, RelocationFailed)
}

func TestJobRun_RelocateSessionLeavesASessionWithNoReadableOrder(t *testing.T) {
	t.Parallel()
	ctx := fleetTenantContext(context.Background(), relocationTenant)
	j := newRelocationJob(t)
	mustPlace(t, j.orders, testMove("s2"))
	if err := j.run.RelocateSession(ctx, "s1", j.respawn(nil)); err != nil {
		t.Fatalf("RelocateSession with no order: %v", err)
	}
	key, err := relocationKey(testMove("s1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := j.orders.kv.Put(ctx, key, []byte("{")); err != nil {
		t.Fatal(err)
	}
	if err := j.run.RelocateSession(ctx, "s1", j.respawn(nil)); err != nil {
		t.Fatalf("RelocateSession with an unreadable order: %v", err)
	}
	if len(j.hosts) != 0 || len(j.audits) != 0 {
		t.Fatalf("respawns = %q audits = %q, want the session untouched", j.hosts, j.audits)
	}
}
