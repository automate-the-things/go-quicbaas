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
	"testing"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// TestEventForwarder_StartAfter: the numbering follows the end of the log and
// is never moved back, and another session keeps its own. An event gets its
// number in the log when it is sent, so the test reads the numbers the events
// arrive with.
func TestEventForwarder_StartAfter(t *testing.T) {
	t.Parallel()
	control := &scriptedControlPlane{}
	control.handlers = []func(int, pb.OrchestratorService_PushEventsServer) error{control.answerAll}
	forwarder := startScriptedForwarder(t, 8, control)
	observe := func(sessionID string) {
		forwarder.ObserveEvent(&orchestration.SessionEvent{SessionID: sessionID, TenantID: "tenant-a", Kind: orchestration.KindToolInvocation})
	}
	forwarder.StartAfter("ses-1", 7)
	observe("ses-1")
	forwarder.StartAfter("ses-1", 3)
	observe("ses-1")
	observe("ses-2")

	waitFor(t, "the three events", func() bool { return len(control.received(0)) == 3 })
	control.mu.Lock()
	defer control.mu.Unlock()
	numbers := map[string][]uint64{}
	for _, req := range control.streams[0] {
		numbers[req.GetSessionId()] = append(numbers[req.GetSessionId()], req.GetSequence())
	}
	if got := numbers["ses-1"]; len(got) != 2 || got[0] != 8 || got[1] != 9 {
		t.Errorf("the events of ses-1 are sent under %v, want [8 9]", got)
	}
	if got := numbers["ses-2"]; len(got) != 1 || got[0] != 1 {
		t.Errorf("the event of ses-2 is sent under %v, want [1]", got)
	}
}
