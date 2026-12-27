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

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// TestEventForwarder_StartAfter: the numbering follows the end of the log and
// is never moved back, and another session keeps its own.
func TestEventForwarder_StartAfter(t *testing.T) {
	t.Parallel()
	forwarder := newQueueOnlyForwarder(t)
	observe := func(sessionID string) {
		forwarder.ObserveEvent(&orchestration.SessionEvent{SessionID: sessionID, Kind: orchestration.KindToolInvocation})
	}
	forwarder.StartAfter("ses-1", 7)
	observe("ses-1")
	forwarder.StartAfter("ses-1", 3)
	observe("ses-1")
	observe("ses-2")

	events := drainForwarderQueue(forwarder)
	if len(events) != 3 {
		t.Fatalf("%d events are queued, want 3", len(events))
	}
	for i, want := range []uint64{8, 9, 1} {
		if events[i].Sequence != want {
			t.Errorf("event %d has sequence %d, want %d", i, events[i].Sequence, want)
		}
	}
}
