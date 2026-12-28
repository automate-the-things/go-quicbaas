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

package orchestration

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// transitionStore runs another writer once after a transition that left the
// session in the state after, and fails the first transition that makes it
// active when failActive is set.
type transitionStore struct {
	AgentStore
	after      SessionState
	then       func()
	once       sync.Once
	failActive bool
}

var errStoreDown = errors.New("the store is down")

func (s *transitionStore) TransitionSession(
	ctx context.Context, tenantID, sessionID string, apply func(*SessionRecord) bool) (*SessionRecord, error) {
	if s.failActive {
		probe, err := s.AgentStore.GetSession(ctx, tenantID, sessionID)
		if err != nil {
			return nil, err
		}
		if apply(probe.Clone()) && probe.NodeResumePending {
			next := probe.Clone()
			apply(next)
			if next.Status == SessionStateActive {
				s.failActive = false
				return nil, errStoreDown
			}
		}
	}
	record, err := s.AgentStore.TransitionSession(ctx, tenantID, sessionID, apply)
	if err == nil && s.then != nil && record.Status == s.after {
		s.once.Do(s.then)
	}
	return record, err
}

// resumedEvents counts the session_resumed messages on the session's log.
func resumedEvents(t *testing.T, h *resumeHarness, sessionID string) int {
	t.Helper()
	events, _, err := h.log.Range(context.Background(), restartTenant, sessionID, 1, 0)
	if err != nil {
		t.Fatalf("Range: %v", err)
	}
	count := 0
	for _, event := range events {
		if event.Kind == KindSessionResumed {
			count++
		}
	}
	return count
}

// TestTakeNodeRestartReport_ALateReportDoesNotReopenTheLog: another member
// closes the session after the report changed its record and before the report
// reaches the log. The log stays closed and takes no further event.
func TestTakeNodeRestartReport_ALateReportDoesNotReopenTheLog(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, sessionID := nodeSession(t, true)
	other := secondMember(t, h)
	h.service.store = &transitionStore{AgentStore: h.store, after: SessionStateResumable, then: func() {
		if err := closeSession(other, sessionID); err != nil {
			t.Errorf("CloseSession: %v", err)
		}
	}}

	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))

	meta, err := h.log.GetMeta(ctx, restartTenant, sessionID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if meta.Status != SessionStateClosed {
		t.Errorf("the log is %v after the late report, want closed", meta.Status)
	}
	if err := AppendNextSessionEvent(ctx, h.log, &SessionEvent{
		SessionID: sessionID, TenantID: restartTenant, Timestamp: time.Now().UTC(),
		Source: "test", Kind: KindSystemMessage, System: &SystemMessagePayload{Level: "info", Message: "late"},
	}); !errors.Is(err, ErrSessionLogConcluded) {
		t.Errorf("an event after the ending = %v, want ErrSessionLogConcluded", err)
	}
}

// TestPromptSession_ANodeThatRestartsAgainIsResumedAgain: the node reports a
// second restart to another member while the answer to the first resume is on
// its way. That answer names a process that is gone, so the session is resumed
// again and every grant stays on its record.
func TestPromptSession_ANodeThatRestartsAgainIsResumedAgain(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	other := secondMember(t, h)
	var once sync.Once
	resumes := 0
	useNodeBackend(h, interruptedResume{grantingBackend{h.backend}, func() {
		resumes++
		once.Do(func() { takeReport(t, other, reportFrom(restartNode, sessionID, "run-2")) })
	}})
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))

	if err := promptSession(h, sessionID); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if resumes != 2 {
		t.Errorf("the node was asked to resume %d time(s), want 2", resumes)
	}
	record := storedSession(t, h, sessionID)
	if record.NodeRestartRun != "run-2" || record.NodeResumePending || record.Status == SessionStateResumable {
		t.Errorf("record = %v run %q pending %v, want resumed under run-2",
			record.Status, record.NodeRestartRun, record.NodeResumePending)
	}
	if !slices.Contains(record.CredentialLeaseIDs, "lease-2") {
		t.Errorf("grants = %v, want lease-2", record.CredentialLeaseIDs)
	}
	if got := resumedEvents(t, h, sessionID); got != 1 {
		t.Errorf("%d session_resumed events, want 1", got)
	}
}

// TestPromptSession_AResumeThatIsNotRecordedRunsNoTurn: the write that commits
// the resume fails. The prompt fails with that error, the log says nothing of
// a resume, and the next prompt finds the session still waiting for one.
func TestPromptSession_AResumeThatIsNotRecordedRunsNoTurn(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	h.service.store = &transitionStore{AgentStore: h.store, failActive: true}

	if err := promptSession(h, sessionID); !errors.Is(err, errStoreDown) {
		t.Fatalf("prompt = %v, want the store's error", err)
	}
	if record := storedSession(t, h, sessionID); record.Status != SessionStateResumable || !record.NodeResumePending {
		t.Errorf("session is %v (pending %v), want resumable", record.Status, record.NodeResumePending)
	}
	if got := resumedEvents(t, h, sessionID); got != 0 {
		t.Errorf("%d session_resumed events for a resume that was not recorded", got)
	}

	if err := promptSession(h, sessionID); err != nil {
		t.Fatalf("the next prompt: %v", err)
	}
	if got := resumedEvents(t, h, sessionID); got != 1 {
		t.Errorf("%d session_resumed events, want 1", got)
	}
}

// lostAnswerBackend starts the process of a resume on the node and loses the
// answer when loseAnswer is set. It fails the first failCloses closes.
type lostAnswerBackend struct {
	grantingBackend
	loseAnswer bool
	failCloses int
}

var errNodeClose = errors.New("the node could not end the process")

func (b *lostAnswerBackend) Resume(ctx context.Context, req *ResumeRequest) (*ResumeResult, error) {
	result, err := b.grantingBackend.Resume(ctx, req)
	if err == nil && b.loseAnswer {
		return nil, &SessionResumeError{SessionID: req.SessionID, Cause: ErrFleetNodeUnreachable}
	}
	return result, err
}

func (b *lostAnswerBackend) Close(ctx context.Context, sessionID string) error {
	if b.failCloses > 0 {
		b.failCloses--
		return errNodeClose
	}
	return b.grantingBackend.Close(ctx, sessionID)
}

func (b *lostAnswerBackend) heldResume(_ context.Context, sessionID string) (string, bool, error) {
	return "lease-2", b.liveSessions[sessionID], nil
}

// checkCloseIsRetried closes a session whose node fails the first close, and
// again: the first close leaves the session open and the second ends the
// process and the grant.
func checkCloseIsRetried(t *testing.T, h *resumeHarness, sessionID string) {
	t.Helper()
	leases := &revokedLeases{}
	h.service.accountLeases = leases
	if err := closeSession(h, sessionID); !errors.Is(err, errNodeClose) {
		t.Fatalf("the first close = %v, want the node's error", err)
	}
	if record := storedSession(t, h, sessionID); record.Status == SessionStateClosed {
		t.Fatal("the session is closed while its process runs")
	}
	if err := closeSession(h, sessionID); err != nil {
		t.Fatalf("the second close: %v", err)
	}
	if record := storedSession(t, h, sessionID); record.Status != SessionStateClosed {
		t.Errorf("session is %v after the second close, want closed", record.Status)
	}
	if h.backend.liveSessions[sessionID] {
		t.Error("a process is left on the node")
	}
	if !slices.Contains(leases.ids, "lease-2") {
		t.Errorf("withdrawn grants = %v, want lease-2", leases.ids)
	}
}

// TestCloseSession_AResumeWhoseAnswerIsLostIsEndedOnItsNode: the node started
// the process of a resume and its answer never arrived, so no record names the
// process or its grant. A close ends both, and is retried until it did.
func TestCloseSession_AResumeWhoseAnswerIsLostIsEndedOnItsNode(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	useNodeBackend(h, &lostAnswerBackend{
		grantingBackend: grantingBackend{h.backend}, loseAnswer: true, failCloses: 1})
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	if err := promptSession(h, sessionID); !errors.Is(err, ErrFleetNodeUnreachable) {
		t.Fatalf("prompt = %v, want ErrFleetNodeUnreachable", err)
	}

	checkCloseIsRetried(t, h, sessionID)
}

// TestCloseSession_AProcessResumedUnderTheCloseEndsBeforeTheRecordCloses:
// another member resumes the session after the teardown found no process. The
// node fails to end that process, and the session stays open for a retry.
func TestCloseSession_AProcessResumedUnderTheCloseEndsBeforeTheRecordCloses(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	useNodeBackend(h, &lostAnswerBackend{grantingBackend: grantingBackend{h.backend}, failCloses: 1})
	other := secondMember(t, h)
	h.service.store = &interruptedStore{AgentStore: h.store, beforeConclude: func() {
		if err := promptSession(other, sessionID); err != nil {
			t.Errorf("prompt on the other member: %v", err)
		}
	}}
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))

	checkCloseIsRetried(t, h, sessionID)
}

// TestCloseSession_AGrantResumedUnderTheCloseIsWithdrawnBeforeTheRecordCloses:
// another member resumes the session after the teardown found no process, and
// the grant of that resume cannot be withdrawn at first. The session stays open
// until a later close, on either member, has withdrawn it.
func TestCloseSession_AGrantResumedUnderTheCloseIsWithdrawnBeforeTheRecordCloses(t *testing.T) {
	t.Parallel()
	for name, onOther := range map[string]bool{"the same member": false, "another member": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, sessionID := nodeSession(t, true)
			useNodeBackend(h, grantingBackend{h.backend})
			other := secondMember(t, h)
			leases := &revokedLeases{failRevokes: 1}
			h.service.accountLeases = leases
			other.service.accountLeases = leases
			h.service.store = &interruptedStore{AgentStore: h.store, beforeConclude: func() {
				if err := promptSession(other, sessionID); err != nil {
					t.Errorf("prompt on the other member: %v", err)
				}
			}}
			takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))

			if err := closeSession(h, sessionID); err == nil || !strings.Contains(err.Error(), errRevoke.Error()) {
				t.Fatalf("the first close = %v, want %v", err, errRevoke)
			}
			if record := storedSession(t, h, sessionID); record.Status == SessionStateClosed {
				t.Fatal("the session is closed while its grant is live")
			}

			retry := h
			if onOther {
				retry = other
			}
			if err := closeSession(retry, sessionID); err != nil {
				t.Fatalf("the second close: %v", err)
			}
			if !slices.Contains(leases.ids, "lease-2") {
				t.Errorf("withdrawn grants = %v, want lease-2", leases.ids)
			}
			if h.backend.liveSessions[sessionID] {
				t.Error("a process is left on the node")
			}
			if record := storedSession(t, h, sessionID); record.Status != SessionStateClosed {
				t.Errorf("session is %v after the second close, want closed", record.Status)
			}
		})
	}
}
