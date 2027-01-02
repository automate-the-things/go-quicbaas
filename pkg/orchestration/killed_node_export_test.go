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
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

// KilledNodeAdmission is a surviving node over the store of a node whose
// process admitted a turn and was ended by SIGKILL while it held the
// admission, for tests that reach the orphaned-admission command from outside
// this package.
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

const (
	// killedNodeDirEnv names the store directory TestKilledNodeHelperProcess
	// opens in a child process of the test binary.
	killedNodeDirEnv = "QUICBAAS_TEST_KILLED_NODE_DIR"
	// killedNodeReady starts the line the child prints once it holds the
	// admission; the admission's holder follows.
	killedNodeReady = "admitted "
	// killedNodePresenceTTL keeps node A present after its admission has
	// expired, so a test sees the clear refused between the two.
	killedNodePresenceTTL = time.Hour
	// killedNodeStartTimeout bounds the wait for the child's line.
	killedNodeStartTimeout = 2 * time.Minute
)

// openNodeLedger opens the on-disk store in dir and returns the ledger a node
// keeps in it, and the engine, which the caller closes. The store decides a
// guarded create, without which the ledger admits no turn.
func openNodeLedger(t *testing.T, dir string) (ConsumptionLedger, qrdbsdk.Storage) {
	t.Helper()
	engine, err := qrdbsdk.NewFileStorage(dir)
	if err != nil {
		t.Fatalf("open the node store: %v", err)
	}
	return NewConsumptionLedger(kvstore.NewEntityStore(engine)), engine
}

// TestKilledNodeHelperProcess is not a test of its own: run as a child
// process with killedNodeDirEnv set, it is node A. It beats its presence,
// admits a turn whose renewal runs, says so on standard output and waits to
// be killed. It ends by itself only when its standard input closes, which is
// the end of the parent.
func TestKilledNodeHelperProcess(t *testing.T) {
	dir := os.Getenv(killedNodeDirEnv)
	if dir == "" {
		t.Skip("helper process only")
	}
	ledger, _ := openNodeLedger(t, dir)
	node := orphanNode(t, ledger, KilledNodeName)
	node.leaseTTL = killedNodePresenceTTL
	ctx := ContextWithTenant(context.Background(), KilledNodeTenant)
	if err := node.beatNodePresence(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("node A presence: %v", err)
	}
	pooledSession(node, KilledNodeSession, KilledNodeTenant, "proj-1", KilledNodeAccount)
	hold, err := node.admitTurn(ctx, KilledNodeSession, KilledNodeTurn)
	if err != nil || hold == nil {
		t.Fatalf("node A admit: hold %v err %v", hold, err)
	}
	if _, err := os.Stdout.WriteString(killedNodeReady + heldAdmission(t, ledger, KilledNodeSession).Holder + "\n"); err != nil {
		t.Fatalf("node A write its line: %v", err)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	t.Fatal("node A was not killed")
}

// killNodeHoldingAdmission runs node A as a process over dir, kills it with
// SIGKILL once it holds the admission, and returns the holder it named. It
// returns only after the process is gone and the signal is what ended it.
func killNodeHoldingAdmission(t *testing.T, dir string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), killedNodeStartTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestKilledNodeHelperProcess$")
	cmd.Env = append(os.Environ(), killedNodeDirEnv+"="+dir)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("node A stdin: %v", err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("node A stdout: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start node A: %v", err)
	}

	var holder string
	var said []string
	for lines := bufio.NewScanner(stdout); holder == "" && lines.Scan(); {
		said = append(said, lines.Text())
		if named, ok := strings.CutPrefix(lines.Text(), killedNodeReady); ok {
			holder = named
		}
	}
	if holder == "" {
		_ = cmd.Process.Kill()
		err := cmd.Wait()
		t.Fatalf("node A ended without an admission: %v\nstdout: %s\nstderr: %s", err, strings.Join(said, "\n"), stderr.String())
	}
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("kill node A: %v", err)
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		t.Fatalf("node A was ended by the test's deadline: %v", ctx.Err())
	}
	status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("node A ended with %v (%v), want it ended by SIGKILL", cmd.ProcessState, err)
	}
	return holder
}

// NewKilledNodeAdmission kills node A's process while it holds the admission
// of a real turn, and then opens its store as node B. Everything node A left
// there it wrote itself. Node B's clock reads a time at which the admission
// has expired and node A's last presence beat has not.
func NewKilledNodeAdmission(t *testing.T) *KilledNodeAdmission {
	t.Helper()
	dir := t.TempDir()
	holder := killNodeHoldingAdmission(t, dir)

	ledger, engine := openNodeLedger(t, dir)
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Errorf("close the node store: %v", err)
		}
	})
	nodeB := orphanNode(t, ledger, "node-b")
	audit := &recordingAuditor{}
	nodeB.SetStoreAuditor(audit)

	held := heldAdmission(t, ledger, KilledNodeSession)
	if held.Holder != holder {
		t.Fatalf("stored holder = %q, want %q, the process that was killed", held.Holder, holder)
	}
	presence, found, err := ledger.(*kvConsumptionLedger).ReadNodePresence(context.Background(), KilledNodeName)
	if err != nil || !found {
		t.Fatalf("read node A presence: found %v err %v", found, err)
	}
	expired := held.ExpiresAt.Add(time.Second)
	if !presence.ExpiresAt.After(expired) {
		t.Fatalf("node A is present until %v, want later than its admission's expiry %v", presence.ExpiresAt, held.ExpiresAt)
	}
	nodeB.orphanClock = func() time.Time { return expired }
	return &KilledNodeAdmission{NodeB: nodeB, nodeB: nodeB, audit: audit, presentUntil: presence.ExpiresAt}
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
