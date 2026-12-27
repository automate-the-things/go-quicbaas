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
