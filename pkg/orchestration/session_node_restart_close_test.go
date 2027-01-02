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
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// secondMember returns another cluster member over the store of h that reaches
// the same fleet node. It holds the sessions that are open now.
func secondMember(t *testing.T, h *resumeHarness) *resumeHarness {
	t.Helper()
	next := h.restart(t)
	next.backend = h.backend
	next.service.fleetRegistry = h.service.fleetRegistry
	next.service.SetRemoteBackendResolver(h.service.remoteResolver)
	return next
}

// closeSession closes sessionID as its tenant's operator does.
func closeSession(h *resumeHarness, sessionID string) error {
	_, err := h.service.CloseSession(ContextWithTenant(context.Background(), restartTenant),
		&CloseSessionRequest{SessionID: sessionID})
	return err
}

// useNodeBackend makes backend the one the node of h answers with.
func useNodeBackend(h *resumeHarness, backend AgentBackend) {
	h.service.SetRemoteBackendResolver(func(context.Context, string, string) (AgentBackend, bool) {
		return backend, true
	})
}

// revokedLeases records the grants that were withdrawn. It fails the first
// failRevokes withdrawals.
type revokedLeases struct {
	AccountCredentialLeaser
	ids         []string
	failRevokes int
}

var errRevoke = errors.New("the grant could not be withdrawn")

func (l *revokedLeases) Revoke(_ context.Context, leaseID string) error {
	if l.failRevokes > 0 {
		l.failRevokes--
		return errRevoke
	}
	l.ids = append(l.ids, leaseID)
	return nil
}

// interruptedStore runs another writer once, between a caller's read and its
// next step (afterGet) or just before the closed record is written
// (beforeConclude).
type interruptedStore struct {
	AgentStore
	afterGet, beforeConclude func()
	get, conclude            sync.Once
}

func (s *interruptedStore) GetSession(ctx context.Context, tenantID, sessionID string) (*SessionRecord, error) {
	record, err := s.AgentStore.GetSession(ctx, tenantID, sessionID)
	if s.afterGet != nil {
		s.get.Do(s.afterGet)
	}
	return record, err
}

func (s *interruptedStore) TransitionSession(
	ctx context.Context, tenantID, sessionID string, apply func(*SessionRecord) bool) (*SessionRecord, error) {
	if s.beforeConclude != nil {
		record, err := s.AgentStore.GetSession(ctx, tenantID, sessionID)
		if err == nil && apply(record) && record.Status == SessionStateClosed {
			s.conclude.Do(s.beforeConclude)
		}
	}
	return s.AgentStore.TransitionSession(ctx, tenantID, sessionID, apply)
}

func (s *interruptedStore) ConcludeSession(
	ctx context.Context, tenantID, sessionID string, reason SessionConclusionReason) error {
	if s.beforeConclude != nil {
		s.conclude.Do(s.beforeConclude)
	}
	return s.AgentStore.ConcludeSession(ctx, tenantID, sessionID, reason)
}

// interruptedResume grants like grantingBackend and runs during while the node
// is starting the process.
type interruptedResume struct {
	grantingBackend
	during func()
}

func (b interruptedResume) Resume(ctx context.Context, req *ResumeRequest) (*ResumeResult, error) {
	b.during()
	return b.grantingBackend.Resume(ctx, req)
}

// TestTakeNodeRestartReport_DoesNotUndoAnotherWriter: what another cluster
// member committed after the report read the record stays: a close, and a
// field the report does not own.
func TestTakeNodeRestartReport_DoesNotUndoAnotherWriter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	h, sessionID := nodeSession(t, true)
	h.service.store = &interruptedStore{AgentStore: h.store, afterGet: func() {
		if err := h.store.ConcludeSession(ctx, restartTenant, sessionID, ConcludedByOperator); err != nil {
			t.Errorf("ConcludeSession: %v", err)
		}
	}}
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	if record := storedSession(t, h, sessionID); record.Status != SessionStateClosed {
		t.Errorf("the closed session is %v after the report, want closed", record.Status)
	}

	h, sessionID = nodeSession(t, true)
	h.service.store = &interruptedStore{AgentStore: h.store, afterGet: func() {
		record := storedSession(t, h, sessionID)
		record.AddCredentialLease("lease-9")
		if err := h.store.PutSession(ctx, record); err != nil {
			t.Errorf("PutSession: %v", err)
		}
	}}
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	record := storedSession(t, h, sessionID)
	if record.Status != SessionStateResumable || !slices.Contains(record.CredentialLeaseIDs, "lease-9") {
		t.Errorf("session is %v with grants %v, want resumable with lease-9", record.Status, record.CredentialLeaseIDs)
	}
}

// TestCloseSession_EndsAProcessAnotherMemberResumed: the member that took the
// report closes the session after another one resumed it. The process ends and
// the grant of the resume is withdrawn.
func TestCloseSession_EndsAProcessAnotherMemberResumed(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	useNodeBackend(h, grantingBackend{h.backend})
	leases := &revokedLeases{}
	h.service.accountLeases = leases
	other := secondMember(t, h)
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	if err := promptSession(other, sessionID); err != nil {
		t.Fatalf("prompt on the other member: %v", err)
	}

	if err := closeSession(h, sessionID); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	if h.backend.liveSessions[sessionID] {
		t.Error("the resumed process outlived the close")
	}
	if !slices.Contains(leases.ids, "lease-2") {
		t.Errorf("withdrawn grants = %v, want lease-2", leases.ids)
	}
	if err := promptSession(other, sessionID); !errors.Is(err, ErrSessionClosed) {
		t.Errorf("prompt on the other member after the close = %v, want ErrSessionClosed", err)
	}
}

// TestCloseSession_OnAMemberThatNeverHeldTheSession: a member started before
// the session was spawned elsewhere has no entry for it. Its close still ends
// the process on the node.
func TestCloseSession_OnAMemberThatNeverHeldTheSession(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	h.backend.liveSessions = map[string]bool{sessionID: true}
	other := secondMember(t, h)
	other.service.sessions.Delete(sessionID)

	if err := closeSession(other, sessionID); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	if h.backend.liveSessions[sessionID] {
		t.Error("the process outlived the close")
	}
	if status := storedSession(t, h, sessionID).Status; status != SessionStateClosed {
		t.Errorf("session is %v, want closed", status)
	}
}

// unreadableStore fails every read of a session while err is set.
type unreadableStore struct {
	AgentStore
	err error
}

func (s *unreadableStore) GetSession(ctx context.Context, tenantID, sessionID string) (*SessionRecord, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.AgentStore.GetSession(ctx, tenantID, sessionID)
}

// TestCloseSession_WaitsForANodeThatCannotBeAddressed: on a member that never
// held the session, a store that does not answer and a node that cannot be
// addressed both fail the close and leave the session open. The next close
// ends the process. A node that left the fleet has none to end.
func TestCloseSession_WaitsForANodeThatCannotBeAddressed(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	h.backend.liveSessions = map[string]bool{sessionID: true}
	other := secondMember(t, h)
	other.service.sessions.Delete(sessionID)
	store := &unreadableStore{AgentStore: other.store, err: errors.New("the store did not answer")}
	other.service.store = store

	if err := closeSession(other, sessionID); !errors.Is(err, store.err) {
		t.Errorf("close without a store = %v, want the store's error", err)
	}
	if err := promptSession(other, sessionID); !errors.Is(err, store.err) {
		t.Errorf("prompt without a store = %v, want the store's error", err)
	}
	store.err = nil

	reachable := h.service.remoteResolver
	other.service.SetRemoteBackendResolver(func(context.Context, string, string) (AgentBackend, bool) { return nil, false })
	if err := closeSession(other, sessionID); !errors.Is(err, ErrSessionHostUnavailable) {
		t.Errorf("close without the node = %v, want ErrSessionHostUnavailable", err)
	}
	if status := storedSession(t, h, sessionID).Status; status == SessionStateClosed {
		t.Fatal("the session is closed while its process runs")
	}

	other.service.SetRemoteBackendResolver(reachable)
	if err := closeSession(other, sessionID); err != nil {
		t.Fatalf("the second close: %v", err)
	}
	if h.backend.liveSessions[sessionID] || storedSession(t, h, sessionID).Status != SessionStateClosed {
		t.Error("the second close left the process or the session open")
	}
}

// TestCloseSession_OfANodeThatLeftTheFleet: nothing can reach the process of a
// node that is not enrolled any more, so the close goes through.
func TestCloseSession_OfANodeThatLeftTheFleet(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	h.service.sessions.Delete(sessionID)
	h.service.SetRemoteBackendResolver(func(context.Context, string, string) (AgentBackend, bool) { return nil, false })
	h.service.fleetRegistry = &staticFleetRegistry{byTenant: map[string][]*fleetregistry.FleetNode{restartTenant: {
		enrolledAgent(restartTenant, "node-b", "cn-node-b", "node-b.example:9090", "mock")}}}
	if err := closeSession(h, sessionID); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	if status := storedSession(t, h, sessionID).Status; status != SessionStateClosed {
		t.Errorf("session is %v, want closed", status)
	}
}

// TestPromptSession_ACloseDuringTheResumeWins: a session closed while its
// process is being started ends closed, with no process and no grant left,
// whether the close commits before the resume or after it.
func TestPromptSession_ACloseDuringTheResumeWins(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, h *resumeHarness, sessionID string, leases *revokedLeases) {
		t.Helper()
		record := storedSession(t, h, sessionID)
		if record.Status != SessionStateClosed || record.ConclusionReason != ConcludedByOperator {
			t.Errorf("session is %v (%q), want closed by the operator", record.Status, record.ConclusionReason)
		}
		if h.backend.liveSessions[sessionID] {
			t.Error("a process is left on the node")
		}
		if !slices.Contains(leases.ids, "lease-2") {
			t.Errorf("withdrawn grants = %v, want lease-2", leases.ids)
		}
	}

	t.Run("the close commits first", func(t *testing.T) {
		t.Parallel()
		h, sessionID := nodeSession(t, true)
		other := secondMember(t, h)
		leases := &revokedLeases{}
		h.service.accountLeases = leases
		useNodeBackend(h, interruptedResume{grantingBackend{h.backend}, func() {
			if err := closeSession(other, sessionID); err != nil {
				t.Errorf("CloseSession: %v", err)
			}
		}})
		takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
		if err := promptSession(h, sessionID); !errors.Is(err, ErrSessionClosed) {
			t.Errorf("prompt = %v, want ErrSessionClosed", err)
		}
		check(t, h, sessionID, leases)
	})

	t.Run("the resume commits first", func(t *testing.T) {
		t.Parallel()
		h, sessionID := nodeSession(t, true)
		useNodeBackend(h, grantingBackend{h.backend})
		other := secondMember(t, h)
		leases := &revokedLeases{}
		h.service.accountLeases = leases
		h.service.store = &interruptedStore{AgentStore: h.store, beforeConclude: func() {
			if err := promptSession(other, sessionID); err != nil {
				t.Errorf("prompt on the other member: %v", err)
			}
		}}
		takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
		if err := closeSession(h, sessionID); err != nil {
			t.Fatalf("CloseSession: %v", err)
		}
		check(t, h, sessionID, leases)
	})
}

// TestPromptSession_AFailedNodeResumeIsTriedAgainOnAnotherMember: that a
// session still waits for a resume is in its record, so a member that never
// took the report, and one started after the failure, try it again.
func TestPromptSession_AFailedNodeResumeIsTriedAgainOnAnotherMember(t *testing.T) {
	t.Parallel()
	for _, startedAfter := range []bool{false, true} {
		h, sessionID := nodeSession(t, true)
		var other *resumeHarness
		if !startedAfter {
			other = secondMember(t, h)
		}
		takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
		h.backend.resumeErr = &SessionResumeError{SessionID: sessionID, Cause: errors.New("no image")}
		if err := promptSession(h, sessionID); !errors.Is(err, ErrSessionResumeFailed) {
			t.Fatalf("prompt = %v, want ErrSessionResumeFailed", err)
		}
		if startedAfter {
			other = secondMember(t, h)
		}
		if record := storedSession(t, h, sessionID); record.Status != SessionStateError || record.ResumeError == "" {
			t.Errorf("startedAfter=%v: session is %v (%q), want the failure kept", startedAfter, record.Status, record.ResumeError)
		}

		h.backend.resumeErr = nil
		if err := promptSession(other, sessionID); err != nil {
			t.Errorf("startedAfter=%v: prompt on the other member: %v", startedAfter, err)
		}
		if len(h.backend.resumeCalls) != 2 {
			t.Errorf("startedAfter=%v: the node was asked for %d resumes, want 2", startedAfter, len(h.backend.resumeCalls))
		}
	}
}

// stuckClose is a backend whose Close waits and then fails.
type stuckClose struct {
	*recordingResumeBackend
	entered, release chan struct{}
}

func (b stuckClose) Close(context.Context, string) error {
	close(b.entered)
	<-b.release
	return errors.New("the node did not answer")
}

// TestTakeNodeRestartReport_IsNotTakenByAnUnfinishedClose: a report that finds
// a close at work is answered as one to send again, because that close may
// fail. The copy sent later ends the session.
func TestTakeNodeRestartReport_IsNotTakenByAnUnfinishedClose(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, false)
	stuck := stuckClose{h.backend, make(chan struct{}), make(chan struct{})}
	useNodeBackend(h, stuck)
	closed := make(chan error, 1)
	go func() { closed <- closeSession(h, sessionID) }()
	<-stuck.entered

	report := reportFrom(restartNode, sessionID, "run-1")
	err := h.service.TakeNodeRestartReport(ContextWithTenant(context.Background(), restartTenant), report)
	if err == nil || errors.Is(err, ErrNodeRestartReportRefused) {
		t.Errorf("report during the close = %v, want an error that lets it be sent again", err)
	}
	close(stuck.release)
	if err := <-closed; err == nil {
		t.Fatal("the close of a node that did not answer succeeded")
	}
	if status := storedSession(t, h, sessionID).Status; status == SessionStateClosed {
		t.Fatal("the session is closed over a failed teardown")
	}

	takeReport(t, h, report)
	if record := storedSession(t, h, sessionID); record.Status != SessionStateClosed ||
		record.ConclusionReason != ConcludedByNodeRestart {
		t.Errorf("session is %v (%q) after the second copy, want closed by the restart", record.Status, record.ConclusionReason)
	}
}
