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

package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	qrdbstorage "github.com/jeremyhahn/go-qrdb/sdk/go/storage"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// restartedBackend is a backend that still has the sessions named in held.
type restartedBackend struct {
	*mockBackend
	held []string
}

func (b *restartedBackend) HoldsSession(sessionID string) bool {
	return slices.Contains(b.held, sessionID)
}

// restartControlPlane answers each report with the ack its script names, and
// takes a report the script does not mention.
type restartControlPlane struct {
	pb.UnimplementedOrchestratorServiceServer

	mu      sync.Mutex
	script  map[string][]*pb.PushEventAck
	refuse  string // the session whose report ends the stream, refused
	reports []*pb.PushEventRequest
}

func (c *restartControlPlane) PushEvents(stream pb.OrchestratorService_PushEventsServer) error {
	for {
		req, err := stream.Recv()
		if err != nil {
			return nil
		}
		// The control plane names the event it answers, as the forwarder's
		// streams need to match the answer to their event.
		ack := &pb.PushEventAck{SessionId: req.SessionId, Sequence: req.Sequence, Status: "ok", Detail: orchestration.NodeRestartAckTaken}
		c.mu.Lock()
		c.reports = append(c.reports, req)
		if next := c.script[req.SessionId]; len(next) > 0 {
			ack = next[0]
			c.script[req.SessionId] = next[1:]
		}
		c.mu.Unlock()
		if c.refuse != "" && req.SessionId == c.refuse {
			return orchestration.NodeRestartReportRefusedStatus(req.SessionId, "bound to another node")
		}
		if err := stream.Send(ack); err != nil {
			return err
		}
	}
}

// reported returns the IDs of the sessions reported so far, sorted.
func (c *restartControlPlane) reported() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make([]string, 0, len(c.reports))
	for _, req := range c.reports {
		ids = append(ids, req.SessionId)
	}
	slices.Sort(ids)
	return ids
}

// forwarderTo serves plane in memory and returns a forwarder connected to it.
func forwarderTo(t *testing.T, plane *restartControlPlane) *EventForwarder {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	pb.RegisterOrchestratorServiceServer(srv, plane)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	f := newTestForwarder(t, EventForwarderConfig{})
	f.DialFn = func(context.Context, string) (*grpc.ClientConn, error) {
		return grpc.NewClient("passthrough:///bufnet",
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	}
	return f
}

// restartRuntime builds the runtime of one run of the node over workDir.
func restartRuntime(t *testing.T, workDir string, held ...string) *Runtime {
	t.Helper()
	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"mock": &restartedBackend{mockBackend: &mockBackend{}, held: held}},
		Logger:   newTestLogger(t),
		WorkDir:  workDir,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	return rt
}

// recordSessions writes the record a spawn leaves for each ID.
func recordSessions(t *testing.T, rt *Runtime, ids ...string) {
	t.Helper()
	for _, id := range ids {
		sess := &orchestration.Session{ID: id, WorkDir: "/work", CreatedAt: time.Now().UnixNano()}
		if err := rt.persistSession("tenant-a", "mock", sess); err != nil {
			t.Fatalf("persistSession %s: %v", id, err)
		}
	}
}

// recordedSessions returns the IDs of the records left under rt, sorted.
func recordedSessions(t *testing.T, rt *Runtime) []string {
	t.Helper()
	records, err := rt.LoadPersistedSessions(context.Background())
	if err != nil {
		t.Fatalf("LoadPersistedSessions: %v", err)
	}
	ids := make([]string, 0, len(records))
	for _, record := range records {
		ids = append(ids, record.SessionID)
	}
	slices.Sort(ids)
	return ids
}

// startRestartedDaemon starts a daemon around rt.
func startRestartedDaemon(t *testing.T, cfg *Config, rt *Runtime) {
	t.Helper()
	d, err := NewDaemon(cfg, DaemonDeps{
		Runtime:     rt,
		Enroller:    &fakeEnroller{identity: &orchestration.AgentIdentity{AgentID: "agent-test", TenantID: cfg.TenantID}},
		SpawnServer: &fakeSpawnServer{},
		Logger:      newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	if err := d.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = d.Stop(context.Background()) })
}

// TestDaemon_RestartReportsTheSessionsItsPredecessorLeft: a daemon started
// over the work directory of an earlier run reports each session that has no
// process any more, and leaves alone the one its runtime still holds.
func TestDaemon_RestartReportsTheSessionsItsPredecessorLeft(t *testing.T) {
	t.Parallel()
	cfg := newTestConfig(t)
	recordSessions(t, restartRuntime(t, cfg.WorkDir), "ses-1", "ses-2", "ses-held")

	next := restartRuntime(t, cfg.WorkDir, "ses-held")
	startRestartedDaemon(t, cfg, next)
	plane := &restartControlPlane{}
	next.ReportSessionsLostToRestart(context.Background(), forwarderTo(t, plane))

	if got := plane.reported(); !slices.Equal(got, []string{"ses-1", "ses-2"}) {
		t.Fatalf("reported %v, want ses-1 and ses-2 and not the held session", got)
	}
	var runID string
	for _, req := range plane.reports {
		var event orchestration.SessionEvent
		if err := json.Unmarshal(req.PayloadJson, &event); err != nil {
			t.Fatalf("payload: %v", err)
		}
		if req.TenantId != "tenant-a" || event.Kind != orchestration.KindSessionProcessGone ||
			event.NodeRestart == nil || event.NodeRestart.RunID == "" {
			t.Fatalf("report = tenant %q kind %q run %+v", req.TenantId, event.Kind, event.NodeRestart)
		}
		if runID != "" && runID != event.NodeRestart.RunID {
			t.Fatal("two reports of one run name different runs")
		}
		runID = event.NodeRestart.RunID
	}
	if got := recordedSessions(t, next); !slices.Equal(got, []string{"ses-held"}) {
		t.Fatalf("records left = %v, want only the held session's", got)
	}
}

// TestDaemon_RestartKeepsTheIdentityOfASessionItStillHolds: a session whose
// process is still there after the start belongs to its tenant and its backend
// again, so the events of its next turn and its end are booked as theirs.
func TestDaemon_RestartKeepsTheIdentityOfASessionItStillHolds(t *testing.T) {
	t.Parallel()
	cfg := newTestConfig(t)
	const tenant = "tenant-held"
	sess := &orchestration.Session{ID: "ses-held", WorkDir: "/work", CreatedAt: time.Now().UnixNano()}
	if err := restartRuntime(t, cfg.WorkDir).persistSession(tenant, "mock", sess); err != nil {
		t.Fatalf("persistSession: %v", err)
	}

	plane := &restartControlPlane{}
	forwarder := forwarderTo(t, plane)
	next, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{
			"mock": &restartedBackend{mockBackend: &mockBackend{}, held: []string{"ses-held"}}},
		Logger:         newTestLogger(t),
		WorkDir:        cfg.WorkDir,
		EventForwarder: forwarder,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	startRestartedDaemon(t, cfg, next)
	if got := next.backendForSession("ses-held"); got != "mock" {
		t.Fatalf("the held session's backend is %q, want mock", got)
	}
	active := ActiveSessions.WithLabelValues(tenant, "mock")
	if got := testutil.ToFloat64(active); got != 1 {
		t.Fatalf("active sessions of %s = %v, want 1", tenant, got)
	}

	forwarder.Start(context.Background())
	t.Cleanup(func() { _ = forwarder.Stop(context.Background()) })
	if _, err := next.Prompt(context.Background(), "mock",
		&orchestration.PromptRequest{SessionID: "ses-held", Prompt: "still there?"}); err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(plane.reported()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no event of the held session reached the control plane")
		}
		time.Sleep(5 * time.Millisecond)
	}
	plane.mu.Lock()
	got := plane.reports[0].TenantId
	plane.mu.Unlock()
	if got != tenant {
		t.Fatalf("the event names tenant %q, want %q", got, tenant)
	}

	if err := next.Close(context.Background(), "mock", "ses-held"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := testutil.ToFloat64(active); got != 0 {
		t.Fatalf("active sessions of %s after the close = %v, want 0", tenant, got)
	}
}

// TestReportSessionsLostToRestart_KeepsARecordUntilItsReportIsTaken: a record
// goes only with an answer that says the report was taken. A refused report
// and one an older control plane calls a duplicate keep theirs, so the next
// start makes them again; one answered with a retry is sent again at once.
func TestReportSessionsLostToRestart_KeepsARecordUntilItsReportIsTaken(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()
	recordSessions(t, restartRuntime(t, workDir), "ses-duplicate", "ses-refused", "ses-retry", "ses-taken")
	plane := &restartControlPlane{script: map[string][]*pb.PushEventAck{
		"ses-duplicate": {{Status: "ok", Detail: "duplicate"}},
		"ses-refused":   {{Status: "rejected", Detail: "bound to another node"}},
		"ses-retry":     {{Status: orchestration.NodeRestartAckRetry}},
	}}
	forwarder := forwarderTo(t, plane)

	first := restartRuntime(t, workDir)
	if lost, err := first.FindSessionsLostToRestart(context.Background()); err != nil || lost != 4 {
		t.Fatalf("FindSessionsLostToRestart = %d, %v, want 4", lost, err)
	}
	first.ReportSessionsLostToRestart(context.Background(), forwarder)
	want := []string{"ses-duplicate", "ses-refused", "ses-retry", "ses-retry", "ses-taken"}
	if got := plane.reported(); !slices.Equal(got, want) {
		t.Fatalf("first start reported %v, want %v", got, want)
	}
	left := []string{"ses-duplicate", "ses-refused"}
	if got := recordedSessions(t, first); !slices.Equal(got, left) {
		t.Fatalf("records left = %v, want %v", got, left)
	}

	second := restartRuntime(t, workDir)
	if lost, err := second.FindSessionsLostToRestart(context.Background()); err != nil || lost != 2 {
		t.Fatalf("FindSessionsLostToRestart at the next start = %d, %v, want 2", lost, err)
	}
	second.ReportSessionsLostToRestart(context.Background(), forwarder)
	if got := recordedSessions(t, second); len(got) != 0 {
		t.Fatalf("records left after the next start = %v, want none", got)
	}
}

// TestReportSessionsLostToRestart_ARefusedReportHoldsUpNoOther: a refusal ends
// the stream it was made on. The node sends that report no more in this run
// and the ones after it at once, and the refused record stays for the next
// start.
func TestReportSessionsLostToRestart_ARefusedReportHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	for _, refused := range []string{"ses-1", "ses-2", "ses-3"} {
		t.Run(refused, func(t *testing.T) {
			t.Parallel()
			workDir := t.TempDir()
			recordSessions(t, restartRuntime(t, workDir), "ses-1", "ses-2", "ses-3")
			plane := &restartControlPlane{refuse: refused}
			rt := restartRuntime(t, workDir)
			if lost, err := rt.FindSessionsLostToRestart(context.Background()); err != nil || lost != 3 {
				t.Fatalf("FindSessionsLostToRestart = %d, %v, want 3", lost, err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*lostSessionReportBackoff)
			defer cancel()
			rt.ReportSessionsLostToRestart(ctx, forwarderTo(t, plane))
			if ctx.Err() != nil {
				t.Error("the reporter was still at work")
			}
			if got := plane.reported(); !slices.Equal(got, []string{"ses-1", "ses-2", "ses-3"}) {
				t.Errorf("reported %v, want each session once", got)
			}
			if got := recordedSessions(t, rt); !slices.Equal(got, []string{refused}) {
				t.Errorf("records left = %v, want only %s", got, refused)
			}
		})
	}
}

// TestDaemon_StartsBesideAnUnreadableSessionRecord: a record that cannot be
// read costs its own report. The daemon starts and reports the others.
func TestDaemon_StartsBesideAnUnreadableSessionRecord(t *testing.T) {
	t.Parallel()
	failing := &failingGetStorage{err: errors.New("record file cannot be read")}
	store, _, stg := openHookedSessionStore(t, func(inner qrdbstorage.Storage) qrdbstorage.Storage {
		failing.Storage = inner
		return failing
	})
	putSessions(t, store, 3)
	key := string(recordKey(t, stg, "ses-1"))
	failing.failKey.Store(&key)

	cfg := newTestConfig(t)
	rt := restartRuntime(t, cfg.WorkDir)
	rt.sessionStore = store
	startRestartedDaemon(t, cfg, rt)
	plane := &restartControlPlane{}
	rt.ReportSessionsLostToRestart(context.Background(), forwarderTo(t, plane))
	if got := plane.reported(); !slices.Equal(got, []string{"ses-0", "ses-2"}) {
		t.Fatalf("reported %v, want the readable ses-0 and ses-2", got)
	}
}
