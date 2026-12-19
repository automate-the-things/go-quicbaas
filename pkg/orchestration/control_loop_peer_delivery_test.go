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

// roleCommunicationLookup decides each message as the signed hub_and_spoke
// communication kind does, and records what it was asked.
type roleCommunicationLookup struct {
	mu    sync.Mutex
	asked []string
}

func (l *roleCommunicationLookup) DecideCommunication(_ context.Context, _, from, to, action string) (*CommunicationDecision, error) {
	l.mu.Lock()
	l.asked = append(l.asked, from+"/"+to+"/"+action)
	l.mu.Unlock()
	if err := ValidateCommunication(TopologyHubAndSpoke, from, to, action); err != nil {
		return &CommunicationDecision{Reason: err.Error()}, nil
	}
	return &CommunicationDecision{Allow: true}, nil
}

// TestStartPeerDelivery_DecidesEachMessageOnItsSenderAndAction: a peer
// message the tenant's signed communication policy refuses for its real
// sender, recipient and action is never delivered, while one it permits is,
// though the workflow's own topology (peer_to_peer) permits both.
func TestStartPeerDelivery_DecidesEachMessageOnItsSenderAndAction(t *testing.T) {
	t.Parallel()
	lookup := &roleCommunicationLookup{}
	cl, _ := communicationLoop(lookup)
	cl.workflow = &WorkflowDefinition{Settings: WorkflowSettings{Topology: TopologyPeerToPeer}}

	ch := make(chan *PeerMessage, 2)
	cl.SetPeerMessaging(&hookMockPeerMessaging{
		subscribeFn: func(context.Context, string, string) (<-chan *PeerMessage, error) { return ch, nil },
	})
	delivered := make(chan string, 2)
	cl.SetPeerDeliverFn(func(_ context.Context, _ string, msg *PeerMessage) { delivered <- msg.ID })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cl.startPeerDelivery(ctx, cl.workItems)

	ch <- &PeerMessage{ID: "m-worker", From: "agent-worker-test-job", Action: "delegate"}
	ch <- &PeerMessage{ID: "m-lead", From: "agent-lead-test-job", Action: "assign"}

	select {
	case id := <-delivered:
		if id != "m-lead" {
			t.Fatalf("delivered %q first; the worker's delegate must be dropped", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the lead's assignment was never delivered")
	}
	select {
	case id := <-delivered:
		t.Fatalf("delivered %q; only the lead's assignment may be", id)
	case <-time.After(100 * time.Millisecond):
	}
	lookup.mu.Lock()
	defer lookup.mu.Unlock()
	if len(lookup.asked) != 2 || lookup.asked[0] != "worker/worker/delegate" || lookup.asked[1] != "lead/worker/assign" {
		t.Fatalf("lookup asked %v, want each message decided on its sender, recipient and action", lookup.asked)
	}
}
