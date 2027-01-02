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
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

const (
	restartTenant = "tenant-a"
	restartNode   = "node-a"
)

// nodeSession returns a control plane holding one session that ran on the
// fleet node restartNode, whose backend no longer has the process.
func nodeSession(t *testing.T, persistent bool) (*resumeHarness, string) {
	t.Helper()
	first := newResumeHarness(t, nil)
	sessionID := first.spawnAndConverse(t, restartTenant, "/srv/work", persistent)
	record := storedSession(t, first, sessionID)
	record.BackendLocal = false
	record.HostAffinity = restartNode
	if err := first.store.PutSession(context.Background(), record); err != nil {
		t.Fatalf("PutSession: %v", err)
	}

	h := first.restart(t)
	nodes := make([]*fleetregistry.FleetNode, 0, 2)
	for _, id := range []string{restartNode, "node-b"} {
		node := enrolledAgent(restartTenant, id, "cn-"+id, id+".example:9090", "mock")
		node.Metadata[fleetregistry.FleetNodePrincipalKeyMetadataKey] = "key-" + id
		nodes = append(nodes, node)
	}
	h.service.fleetRegistry = &staticFleetRegistry{byTenant: map[string][]*fleetregistry.FleetNode{restartTenant: nodes}}
	h.service.SetRemoteBackendResolver(func(ctx context.Context, _, _ string) (AgentBackend, bool) {
		return h.backend, HostAffinityFromContext(ctx) == restartNode
	})
	return h, sessionID
}

func storedSession(t *testing.T, h *resumeHarness, sessionID string) *SessionRecord {
	t.Helper()
	record, err := h.store.GetSession(context.Background(), restartTenant, sessionID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	return record
}

// reportFrom is the report node makes of sessionID in the run named runID.
func reportFrom(node, sessionID, runID string) NodeRestartReport {
	return NodeRestartReport{
		TenantID: restartTenant, SessionID: sessionID, RunID: runID,
		NodePrincipal: "cn-" + node, NodeKey: "key-" + node,
	}
}

func takeReport(t *testing.T, h *resumeHarness, report NodeRestartReport) {
	t.Helper()
	ctx := ContextWithTenant(context.Background(), restartTenant)
	if err := h.service.TakeNodeRestartReport(ctx, report); err != nil {
		t.Fatalf("TakeNodeRestartReport: %v", err)
	}
}

func promptSession(h *resumeHarness, sessionID string) error {
	_, err := h.service.PromptSession(ContextWithTenant(context.Background(), restartTenant),
		&PromptSessionRequest{SessionID: sessionID, Prompt: "and of Spain?"})
	return err
}

// closedEvents returns the endings on the session's log.
func closedEvents(t *testing.T, h *resumeHarness, sessionID string) []*SessionClosedPayload {
	t.Helper()
	events, _, err := h.log.Range(context.Background(), restartTenant, sessionID, 0, 1000)
	if err != nil {
		t.Fatalf("read session log: %v", err)
	}
	var closed []*SessionClosedPayload
	for _, event := range events {
		if event.Kind == KindSessionClosed {
			closed = append(closed, event.Closed)
		}
	}
	return closed
}

// TestTakeNodeRestartReport_EndsASessionThatIsNotPersistent: the session ends
// with the reason node restart and a detail that names the node, once, however
// often the report arrives.
func TestTakeNodeRestartReport_EndsASessionThatIsNotPersistent(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, false)
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-2"))

	record := storedSession(t, h, sessionID)
	if record.Status != SessionStateClosed || record.ConclusionReason != ConcludedByNodeRestart {
		t.Fatalf("session is %v (%q), want closed by %q", record.Status, record.ConclusionReason, ConcludedByNodeRestart)
	}
	closed := closedEvents(t, h, sessionID)
	if len(closed) != 1 {
		t.Fatalf("the log has %d endings, want 1", len(closed))
	}
	if closed[0].Reason != ConcludedByNodeRestart.String() ||
		!strings.Contains(closed[0].Detail, restartNode) || !strings.Contains(closed[0].Detail, "restarted") {
		t.Fatalf("ending = %+v, want a detail that names the restart of %s", closed[0], restartNode)
	}
	if err := promptSession(h, sessionID); err == nil || errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("prompt to the ended session = %v, want an error other than session not found", err)
	}
}

// TestTakeNodeRestartReport_PersistentSessionResumesWithItsTranscript: the
// next prompt after the report brings the session back with what was said, and
// the same report arriving late does not take it down again.
func TestTakeNodeRestartReport_PersistentSessionResumesWithItsTranscript(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	if status := storedSession(t, h, sessionID).Status; status != SessionStateResumable {
		t.Fatalf("reported session is %v, want resumable", status)
	}

	if err := promptSession(h, sessionID); err != nil {
		t.Fatalf("prompt after the report: %v", err)
	}
	if len(h.backend.resumeCalls) != 1 {
		t.Fatalf("the backend was asked for %d resumes, want 1", len(h.backend.resumeCalls))
	}
	transcript := h.backend.resumeCalls[0].Transcript
	if transcript == nil || !strings.Contains(transcript.PrimingMessage(), "capital of France") {
		t.Fatalf("resumed with transcript %+v, want the earlier turn in it", transcript)
	}

	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	if err := promptSession(h, sessionID); err != nil {
		t.Fatalf("prompt after the late copy of the report: %v", err)
	}
	if len(h.backend.resumeCalls) != 1 {
		t.Fatalf("a late copy of the report caused resume number %d", len(h.backend.resumeCalls))
	}
	if closed := closedEvents(t, h, sessionID); len(closed) != 0 {
		t.Fatalf("a persistent session has %d endings on its log", len(closed))
	}
}

// TestPromptSession_AfterANodeRestartIsNeverNotFound: a persistent session
// whose node cannot resume it answers a typed error that names the restart,
// and keeps its record.
func TestPromptSession_AfterANodeRestartIsNeverNotFound(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	// The embedded interface hides the backend's Resume.
	h.service.SetRemoteBackendResolver(func(context.Context, string, string) (AgentBackend, bool) {
		return struct{ AgentBackend }{h.backend}, true
	})
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))

	for range 2 {
		err := promptSession(h, sessionID)
		if !errors.Is(err, ErrSessionResumeUnsupported) || errors.Is(err, ErrSessionNotFound) {
			t.Fatalf("prompt = %v, want ErrSessionResumeUnsupported", err)
		}
		if !strings.Contains(err.Error(), restartNode) || !strings.Contains(err.Error(), "restarted") {
			t.Fatalf("prompt = %q, want the restart of %s named", err, restartNode)
		}
		if status := storedSession(t, h, sessionID).Status; status != SessionStateResumable {
			t.Fatalf("session is %v after the refused prompt, want resumable", status)
		}
	}
}

// TestRemoteACPBackend_PromptErrorNamesTheNodeRestart: a node that says it has
// no process for the session has restarted. Any other "not found", such as the
// one for a backend the node does not serve, is no restart and is kept.
func TestRemoteACPBackend_PromptErrorNamesTheNodeRestart(t *testing.T) {
	t.Parallel()
	backend := &RemoteACPBackend{registration: &fleetregistry.FleetNode{Host: "node-a.example:9090"}}
	err := backend.promptError(context.Background(), "ses-1", SessionProcessMissingStatus("ses-1", "session not found"))
	var gone *SessionProcessGoneError
	if !errors.As(err, &gone) || gone.SessionID != "ses-1" || !errors.Is(err, ErrSessionProcessGone) {
		t.Fatalf("promptError = %v, want *SessionProcessGoneError for ses-1", err)
	}
	if errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("promptError = %v reads as session not found", err)
	}

	err = backend.promptError(context.Background(), "ses-1", grpcstatus.Error(codes.NotFound, `unknown backend "gone"`))
	var rpc *RemoteBackendRPCError
	if errors.Is(err, ErrSessionProcessGone) || !errors.As(err, &rpc) || !strings.Contains(err.Error(), "unknown backend") {
		t.Fatalf("promptError = %v, want the node's own error", err)
	}
}

// TestTakeNodeRestartReport_RefusesACallerTheSessionIsNotBoundTo: the report
// of another node, of another key under the right name, of a caller with no
// certificate and of another tenant leaves the session as it was.
func TestTakeNodeRestartReport_RefusesACallerTheSessionIsNotBoundTo(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		caller  string
		change  func(*NodeRestartReport)
		refused bool
	}{
		{"another node", restartTenant, func(r *NodeRestartReport) { r.NodePrincipal, r.NodeKey = "cn-node-b", "key-node-b" }, true},
		{"another key", restartTenant, func(r *NodeRestartReport) { r.NodeKey = "key-node-b" }, true},
		{"no certificate", restartTenant, func(r *NodeRestartReport) { r.NodePrincipal, r.NodeKey = "", "" }, true},
		{"another caller tenant", "tenant-b", func(*NodeRestartReport) {}, true},
		// Its own tenant has no such session, so there is nothing to refuse.
		{"another tenant", "tenant-b", func(r *NodeRestartReport) { r.TenantID = "tenant-b" }, false},
	}
	for _, persistent := range []bool{false, true} {
		h, sessionID := nodeSession(t, persistent)
		before := storedSession(t, h, sessionID)
		for _, tc := range cases {
			report := reportFrom(restartNode, sessionID, "run-1")
			tc.change(&report)
			err := h.service.TakeNodeRestartReport(ContextWithTenant(context.Background(), tc.caller), report)
			if errors.Is(err, ErrNodeRestartReportRefused) != tc.refused || (!tc.refused && err != nil) {
				t.Errorf("%s (persistent=%v): err = %v, want refused=%v", tc.name, persistent, err, tc.refused)
			}
			after := storedSession(t, h, sessionID)
			if after.Status != before.Status || after.NodeRestartRun != "" || after.ConclusionReason != before.ConclusionReason {
				t.Errorf("%s (persistent=%v): session changed to %v", tc.name, persistent, after.Status)
			}
		}
		if closed := closedEvents(t, h, sessionID); len(closed) != 0 {
			t.Errorf("persistent=%v: %d endings on the log, want none", persistent, len(closed))
		}
	}
}

// TestTakeNodeRestartReport_WaitsForTheNodesRegistration: a node reports as
// soon as it is up, which can be before its registration is back. That report
// is not refused, changes nothing and is taken once the node is registered.
func TestTakeNodeRestartReport_WaitsForTheNodesRegistration(t *testing.T) {
	t.Parallel()
	for _, persistent := range []bool{false, true} {
		h, sessionID := nodeSession(t, persistent)
		registered := h.service.fleetRegistry
		h.service.fleetRegistry = &staticFleetRegistry{}
		before := storedSession(t, h, sessionID).Status

		err := h.service.TakeNodeRestartReport(ContextWithTenant(context.Background(), restartTenant),
			reportFrom(restartNode, sessionID, "run-1"))
		if err == nil || errors.Is(err, ErrNodeRestartReportRefused) || !errors.Is(err, ErrAgentServiceUnavailable) {
			t.Fatalf("persistent=%v: early report = %v, want ErrAgentServiceUnavailable", persistent, err)
		}
		if after := storedSession(t, h, sessionID); after.Status != before || after.NodeRestartRun != "" {
			t.Fatalf("persistent=%v: the early report changed the session to %v", persistent, after.Status)
		}

		h.service.fleetRegistry = registered
		takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
		want := SessionStateClosed
		if persistent {
			want = SessionStateResumable
		}
		if status := storedSession(t, h, sessionID).Status; status != want {
			t.Fatalf("persistent=%v: session is %v once the node is registered, want %v", persistent, status, want)
		}
	}
}

// TestPromptSession_AResumeTheNodeDidNotAnswerIsTriedAgain: a node that is not
// reached costs the session nothing. The next prompt resumes it.
func TestPromptSession_AResumeTheNodeDidNotAnswerIsTriedAgain(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	for _, code := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded} {
		h.backend.resumeErr = &SessionResumeError{SessionID: sessionID, Cause: &RemoteBackendRPCError{
			Op: "ResumeSession", Err: wrapRemoteSpawnFault("ResumeSession", grpcstatus.Error(code, "no answer"))}}
		if err := promptSession(h, sessionID); !errors.Is(err, ErrSessionResumeFailed) {
			t.Fatalf("%v: prompt = %v, want ErrSessionResumeFailed", code, err)
		}
		if status := storedSession(t, h, sessionID).Status; status != SessionStateResumable {
			t.Fatalf("%v: session is %v, want resumable", code, status)
		}
	}
	h.backend.resumeErr = nil
	if err := promptSession(h, sessionID); err != nil {
		t.Fatalf("prompt once the node answers: %v", err)
	}
	if status := storedSession(t, h, sessionID).Status; status != SessionStateIdle {
		t.Fatalf("session is %v, want idle", status)
	}
}

// TestPromptSession_AFailedNodeResumeIsTriedAgain: a resume the node refused
// is recorded as the failure it is, and the next prompt asks for it again
// instead of prompting a process that is not there.
func TestPromptSession_AFailedNodeResumeIsTriedAgain(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	h.backend.resumeErr = &SessionResumeError{SessionID: sessionID, Cause: errors.New("no image")}
	if err := promptSession(h, sessionID); !errors.Is(err, ErrSessionResumeFailed) {
		t.Fatalf("prompt = %v, want ErrSessionResumeFailed", err)
	}
	if status := storedSession(t, h, sessionID).Status; status != SessionStateError {
		t.Fatalf("session is %v, want error", status)
	}
	h.backend.resumeErr = nil
	if err := promptSession(h, sessionID); err != nil {
		t.Fatalf("second prompt: %v", err)
	}
	if len(h.backend.resumeCalls) != 2 {
		t.Fatalf("the node was asked for %d resumes, want 2", len(h.backend.resumeCalls))
	}
}

// TestPromptSession_ASessionTheNodeAlreadyRunsIsPrompted: a node that holds
// the session and resumed nothing refuses a resume as already live. The prompt
// goes to the process that is there.
func TestPromptSession_ASessionTheNodeAlreadyRunsIsPrompted(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	h.backend.liveSessions = map[string]bool{sessionID: true}
	h.backend.resumeErr = &SessionResumeError{
		SessionID: sessionID, Cause: &SessionAlreadyLiveError{SessionID: sessionID}}
	for range 2 {
		if err := promptSession(h, sessionID); err != nil {
			t.Fatalf("prompt: %v", err)
		}
	}
	if len(h.backend.resumeCalls) != 1 {
		t.Fatalf("the node was asked for %d resumes, want 1", len(h.backend.resumeCalls))
	}
	if status := storedSession(t, h, sessionID).Status; status != SessionStateIdle {
		t.Fatalf("session is %v, want idle", status)
	}
}

// TestPromptSession_APolicyRefusalStartsNothingOnTheNode: the tenant's current
// policy is asked before the node is.
func TestPromptSession_APolicyRefusalStartsNothingOnTheNode(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	recordContainerSandbox(t, h.service, restartTenant, sessionID)
	h.service.SetTenantPolicyProvider(&networkLookupPolicies{
		decision: &SandboxNetworkDecision{Reason: "the default network is not kept"}})
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	var denied *TenantSandboxNetworkDeniedError
	if err := promptSession(h, sessionID); !errors.As(err, &denied) {
		t.Fatalf("prompt = %v, want *TenantSandboxNetworkDeniedError", err)
	}
	if len(h.backend.resumeCalls) != 0 {
		t.Fatalf("the node was asked for %d resumes after the refusal", len(h.backend.resumeCalls))
	}
}

// TestResumeSession_RecordsTheNewGrantAndContainer: the resume delivered
// the credential again, and the session's ending has to find that grant.
func TestResumeSession_RecordsTheNewGrantAndContainer(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	h.service.SetRemoteBackendResolver(func(context.Context, string, string) (AgentBackend, bool) {
		return grantingBackend{h.backend}, true
	})
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	if err := promptSession(h, sessionID); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	record := storedSession(t, h, sessionID)
	if !slices.Contains(record.CredentialLeaseIDs, "lease-2") || record.ContainerID != "ctr-2" {
		t.Errorf("record has grants %v and container %q, want lease-2 and ctr-2",
			record.CredentialLeaseIDs, record.ContainerID)
	}
	mem, ok := h.service.liveSessionRecord(sessionID)
	if !ok || !slices.Contains(mem.CredentialLeaseIDs(), "lease-2") {
		t.Error("the live session does not name the grant lease-2")
	}
}

// grantingBackend resumes a session under a new grant in a new container.
type grantingBackend struct{ *recordingResumeBackend }

func (b grantingBackend) Resume(ctx context.Context, req *ResumeRequest) (*ResumeResult, error) {
	result, err := b.recordingResumeBackend.Resume(ctx, req)
	if err == nil {
		result.Session.CredentialLeaseID, result.Session.ContainerID = "lease-2", "ctr-2"
	}
	return result, err
}

// TestRotateByResume_LeavesASessionOnAFleetNodeAlone: a node of an older
// version could refuse the resume only after the close, so nothing is closed.
func TestRotateByResume_LeavesASessionOnAFleetNodeAlone(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	h.backend.liveSessions = map[string]bool{sessionID: true}
	record := storedSession(t, h, sessionID)
	_, err := h.service.rotateByResume(ContextWithTenant(context.Background(), restartTenant),
		h.backend, record, spawnRequestFromRecord(record))
	if !errors.Is(err, ErrSessionResumeUnsupported) || !h.backend.liveSessions[sessionID] {
		t.Fatalf("rotateByResume = %v, live = %v; want it refused with the session live",
			err, h.backend.liveSessions[sessionID])
	}
}
