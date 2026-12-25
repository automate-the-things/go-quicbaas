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
	"time"
)

// KilledNodeAdmission is a two-node cluster over one ledger in which node A
// admitted a turn and was killed mid-turn: the state
// TestClearOrphanedTurnAdmission_KilledNodeIsClearedThroughTheCommand builds,
// for tests that reach the command from outside this package.
type KilledNodeAdmission struct {
	// NodeB is the surviving node's agent service.
	NodeB AgentService

	nodeB *agentServiceImpl
	audit *recordingAuditor
	// presentUntil is when node A's last presence beat expires.
	presentUntil time.Time
}

// The admission node A holds when it is killed.
const (
	KilledNodeTenant  = "tenant-a"
	KilledNodeAccount = "acct-1"
	KilledNodeSession = "sess-1"
	KilledNodeTurn    = "turn-1"
	KilledNodeName    = "node-a"
)

// NewKilledNodeAdmission admits a real turn on node A and stops its renewal
// without a release. Node B's clock reads a time at which the admission has
// expired and node A's last presence beat has not.
func NewKilledNodeAdmission(t *testing.T) *KilledNodeAdmission {
	t.Helper()
	ledger := NewConsumptionLedger(NewMemoryTaskKV())
	nodeA := orphanNode(t, ledger, KilledNodeName)
	nodeB := orphanNode(t, ledger, "node-b")
	audit := &recordingAuditor{}
	nodeB.SetStoreAuditor(audit)
	ctx := ContextWithTenant(context.Background(), KilledNodeTenant)

	pooledSession(nodeA, KilledNodeSession, KilledNodeTenant, "proj-1", KilledNodeAccount)
	hold, err := nodeA.admitTurn(ctx, KilledNodeSession, KilledNodeTurn)
	if err != nil || hold == nil {
		t.Fatalf("node A admit: hold %v err %v", hold, err)
	}
	hold.stopRenewal()

	expired := time.Now().UTC().Add(time.Hour)
	if err := nodeA.beatNodePresence(ctx, expired); err != nil {
		t.Fatalf("node A presence: %v", err)
	}
	nodeB.orphanClock = func() time.Time { return expired }
	return &KilledNodeAdmission{
		NodeB: nodeB, nodeB: nodeB, audit: audit,
		presentUntil: expired.Add(nodeA.nodePresenceTTL()),
	}
}

// ExpirePresence moves node B's clock past node A's last presence beat, so
// node A is gone.
func (k *KilledNodeAdmission) ExpirePresence() {
	gone := k.presentUntil.Add(time.Second)
	k.nodeB.orphanClock = func() time.Time { return gone }
}

// AuditEvents returns what node B recorded.
func (k *KilledNodeAdmission) AuditEvents() []StoreAuditEvent { return k.audit.all() }

// NextTurnRefused reports whether the killed node's record refuses the
// session's next turn. It asks the ledger, because an admission waits while
// another holds the session.
func (k *KilledNodeAdmission) NextTurnRefused() bool {
	ctx := ContextWithTenant(context.Background(), KilledNodeTenant)
	_, err := k.nodeB.ledger.(turnAdmissionStore).AcquireTurnAdmission(
		ctx, KilledNodeTenant, KilledNodeAccount, KilledNodeSession, "node-b/turn-2", k.nodeB.orphanNow())
	return errors.Is(err, errTurnAdmissionUnrecorded)
}

// AdmitNextTurn admits the session's next turn on node B and releases it.
// An admission still held after ten seconds is an error.
func (k *KilledNodeAdmission) AdmitNextTurn(t *testing.T) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(ContextWithTenant(context.Background(), KilledNodeTenant), 10*time.Second)
	defer cancel()
	pooledSession(k.nodeB, KilledNodeSession, KilledNodeTenant, "proj-1", KilledNodeAccount)
	hold, err := k.nodeB.admitTurn(ctx, KilledNodeSession, "turn-2")
	if err != nil {
		return err
	}
	if hold == nil {
		t.Fatal("node B admitted the next turn without a hold")
	}
	hold.release(ctx)
	return nil
}
