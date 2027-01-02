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
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// communicationLookupService is the control loop's mock agent service with a
// tenant communication policy behind it.
type communicationLookupService struct {
	*controlLoopMockService
	lookup TenantCommunicationLookup
}

func (s *communicationLookupService) TenantCommunicationLookup() TenantCommunicationLookup {
	return s.lookup
}

func communicationLoop(lookup TenantCommunicationLookup) (*ControlLoop, *controlLoopMockService) {
	mock := &controlLoopMockService{
		backends: newTestBackendsWithPersistent(),
		agents: []*fleetregistry.FleetNode{{
			ID: "agent-1", TenantID: "test-tenant", Name: "claude-worker",
			Backend: "claude", Status: fleetregistry.FleetNodeStatusIdle,
		}},
	}
	cl := NewControlLoop(&communicationLookupService{controlLoopMockService: mock, lookup: lookup}, &controlLoopMockLogger{})
	cl.job.Config = newTestConfig()
	cl.job.JobID = "test-job"
	cl.job.TenantID = "test-tenant"
	cl.workItems = []*WorkItem{{ID: "w1", Title: "Task 1", Backend: "claude"}}
	cl.executionPlan = &ExecutionPlan{Waves: [][]*WorkItem{cl.workItems, {{ID: "w2", Title: "Task 2"}}}}
	return cl, mock
}

// TestHandleAssign_CommunicationRefusalPublishesNothing: an assignment the
// tenant's communication policy refuses, or one whose policy cannot be read,
// spawns no worker and creates and claims no task.
func TestHandleAssign_CommunicationRefusalPublishesNothing(t *testing.T) {
	t.Parallel()
	for name, lookup := range map[string]*communicationLookupPolicies{
		"refused": {decision: &CommunicationDecision{Reason: "the lead may not assign"}},
		"failed":  {err: errors.New("signature does not verify")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cl, mock := communicationLoop(lookup)

			state, err := cl.handleAssign(context.Background())
			if err == nil || state != JobStateFailed {
				t.Fatalf("handleAssign = %q, %v; want the job failed", state, err)
			}
			if len(mock.createdTasks) != 0 || len(cl.taskIDs) != 0 || len(cl.workerSessions) != 0 {
				t.Fatalf("tasks=%d taskIDs=%d sessions=%d, want nothing published before the refusal",
					len(mock.createdTasks), len(cl.taskIDs), len(cl.workerSessions))
			}
			if lookup.calls == 0 || lookup.gotFrom != "lead" || lookup.gotAction != "assign" {
				t.Fatalf("the lookup must be asked about the lead's assignment: %+v", lookup)
			}
		})
	}
}

// TestHandleExecute_CommunicationRefusalFailsTheWave: a refused or failed
// communication authorization fails the wave; no worker is prompted and the
// wave is not recorded as run.
func TestHandleExecute_CommunicationRefusalFailsTheWave(t *testing.T) {
	t.Parallel()
	for name, lookup := range map[string]*communicationLookupPolicies{
		"refused": {decision: &CommunicationDecision{Reason: "the lead may not assign"}},
		"failed":  {err: errors.New("signature does not verify")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cl, mock := communicationLoop(lookup)
			cl.taskIDs = []string{"task-1"}
			cl.workerSessions["worker/claude"] = "session-1"
			cl.currentWave = 0

			state, err := cl.handleExecute(context.Background())
			if err == nil || state != JobStateFailed {
				t.Fatalf("handleExecute = %q, %v; want the wave failed", state, err)
			}
			if cl.currentWave != 0 {
				t.Fatalf("currentWave = %d, want the wave not advanced", cl.currentWave)
			}
			if mock.promptCalls.Load() != 0 {
				t.Fatalf("%d worker prompts, want none", mock.promptCalls.Load())
			}
		})
	}
}
