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
	"sync"
	"testing"
	"time"
)

// roleCommunicationLookup decides each message as the signed hybrid
// communication kind does, and records what it was asked.
type roleCommunicationLookup struct {
	mu    sync.Mutex
	asked []string
}

func (l *roleCommunicationLookup) DecideCommunication(_ context.Context, _, from, to, action string) (*CommunicationDecision, error) {
	l.mu.Lock()
	l.asked = append(l.asked, from+"/"+to+"/"+action)
	l.mu.Unlock()
	if err := ValidateCommunication(TopologyHybrid, from, to, action); err != nil {
		return &CommunicationDecision{Reason: err.Error()}, nil
	}
	return &CommunicationDecision{Allow: true}, nil
}

// TestStartPeerDelivery_DecidesEachMessageOnItsSenderAndAction: a peer
// message the tenant's signed communication policy (hybrid) refuses is never
// delivered, though the workflow's own topology (peer_to_peer) permits it;
// one it permits is. A message that names the lead as its sender is decided
// as a worker's, since the sender writes From itself.
func TestStartPeerDelivery_DecidesEachMessageOnItsSenderAndAction(t *testing.T) {
	t.Parallel()
	lookup := &roleCommunicationLookup{}
	cl, _ := communicationLoop(lookup)
	cl.workflow = &WorkflowDefinition{Settings: WorkflowSettings{Topology: TopologyPeerToPeer}}

	ch := make(chan *PeerMessage, 3)
	cl.SetPeerMessaging(&hookMockPeerMessaging{
		subscribeFn: func(context.Context, string, string) (<-chan *PeerMessage, error) { return ch, nil },
	})
	delivered := make(chan string, 3)
	cl.SetPeerDeliverFn(func(_ context.Context, _ string, msg *PeerMessage) { delivered <- msg.ID })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cl.startPeerDelivery(ctx, cl.workItems)

	ch <- &PeerMessage{ID: "m-delegate", From: "agent-worker-test-job", Action: "delegate"}
	ch <- &PeerMessage{ID: "m-forged-lead", From: "agent-lead-test-job", Action: "assign"}
	ch <- &PeerMessage{ID: "m-advisory", From: "agent-worker-test-job", Action: "advisory"}

	select {
	case id := <-delivered:
		if id != "m-advisory" {
			t.Fatalf("delivered %q first; only the worker's advisory may be", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the worker's advisory was never delivered")
	}
	select {
	case id := <-delivered:
		t.Fatalf("delivered %q; only the worker's advisory may be", id)
	case <-time.After(100 * time.Millisecond):
	}
	lookup.mu.Lock()
	defer lookup.mu.Unlock()
	want := []string{"worker/worker/delegate", "worker/worker/assign", "worker/worker/advisory"}
	if len(lookup.asked) != len(want) {
		t.Fatalf("lookup asked %v, want %v", lookup.asked, want)
	}
	for i := range want {
		if lookup.asked[i] != want[i] {
			t.Fatalf("lookup asked %v, want %v", lookup.asked, want)
		}
	}
}

// The run's communication topology is the workflow's, or hub_and_spoke when
// there is no workflow or it names none; never an empty topology.
func TestControlLoop_CommunicationTopologyDefaults(t *testing.T) {
	t.Parallel()
	cl, _ := communicationLoop(&roleCommunicationLookup{})
	if got := cl.communicationTopology(); got != TopologyHubAndSpoke {
		t.Fatalf("no workflow: %q, want hub_and_spoke", got)
	}
	cl.workflow = &WorkflowDefinition{}
	if got := cl.communicationTopology(); got != TopologyHubAndSpoke {
		t.Fatalf("no topology: %q, want hub_and_spoke", got)
	}
	cl.workflow.Settings.Topology = TopologyHybrid
	if got := cl.communicationTopology(); got != TopologyHybrid {
		t.Fatalf("hybrid workflow: %q", got)
	}
}
