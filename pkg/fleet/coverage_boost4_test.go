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

package fleet

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// sendHeartbeat — nil identity early-return path
// =============================================================================

// TestDaemon_SendHeartbeat_NilIdentityIsNoOp verifies that sendHeartbeat
// returns immediately without calling the heartbeat sender when no identity
// has been enrolled yet.
func TestDaemon_SendHeartbeat_NilIdentityIsNoOp(t *testing.T) {
	t.Parallel()

	hb := &fakeHeartbeat{}
	cfg := newTestConfig(t)
	d, err := NewDaemon(cfg, DaemonDeps{
		Runtime:     newTestRuntime(t),
		Enroller:    &fakeEnroller{identity: &orchestration.AgentIdentity{AgentID: "a", TenantID: cfg.TenantID}},
		Heartbeat:   hb,
		SpawnServer: &fakeSpawnServer{addr: "127.0.0.1:0"},
		Logger:      newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}

	// Do NOT call Start — the identity is still nil.
	d.sendHeartbeat(context.Background())

	// Heartbeat sender must NOT have been called.
	if got := hb.ticks.Load(); got != 0 {
		t.Errorf("expected 0 heartbeat ticks with nil identity, got %d", got)
	}
}

// =============================================================================
// removePersistedSession — empty sessionID no-op path
// =============================================================================

// TestRuntime_RemovePersistedSession_EmptyIDIsNoOp verifies that
// removePersistedSession with an empty session ID is a no-op: every record,
// one stored under the empty ID included, stays, and nothing is logged.
func TestRuntime_RemovePersistedSession_EmptyIDIsNoOp(t *testing.T) {
	t.Parallel()
	logger := &capturingLogger{}
	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		Logger:   logger,
		WorkDir:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	seedPersistedSession(t, rt, "tenant-a", "keep")
	// persistSession refuses an empty ID, so this record goes to the store
	// directly. It is the one a remove of the empty ID would delete.
	store, err := rt.sessionRecords()
	if err != nil {
		t.Fatalf("sessionRecords: %v", err)
	}
	if err := store.put(context.Background(), &sessionRecord{TenantID: "tenant-a", Backend: "acp"}); err != nil {
		t.Fatalf("put: %v", err)
	}
	logged := logger.joined()

	rt.removePersistedSession("")

	got := persistedSessionIDs(t, rt)
	_, keptNamed := got["keep"]
	_, keptEmpty := got[""]
	if len(got) != 2 || !keptNamed || !keptEmpty {
		t.Errorf("after removing the empty ID the store holds %+v, want both records", got)
	}
	if after := logger.joined(); after != logged {
		t.Errorf("removing the empty ID logged:\n%s", after)
	}
}

// warnRecorder is a testLogger that keeps the warnings it is given.
type warnRecorder struct {
	*testLogger
	warnMu sync.Mutex
	warned []string
}

func (l *warnRecorder) Warnf(format string, args ...any) {
	l.warnMu.Lock()
	l.warned = append(l.warned, fmt.Sprintf(format, args...))
	l.warnMu.Unlock()
	l.testLogger.Warnf(format, args...)
}

func (l *warnRecorder) warnings() []string {
	l.warnMu.Lock()
	defer l.warnMu.Unlock()
	return append([]string(nil), l.warned...)
}

// sessionRecordFile walks the store at dir and returns the one file that
// holds the record of sessionID.
func sessionRecordFile(t *testing.T, dir, sessionID string) string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(sessionID)) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	if len(found) != 1 {
		t.Fatalf("files holding session %s = %v, want one", sessionID, found)
	}
	return found[0]
}

// TestRuntime_RemovePersistedSession_UnremovableFileIsLogged verifies that
// a record file that cannot be removed does not return an error but logs a
// warning, and that the record is kept.
func TestRuntime_RemovePersistedSession_UnremovableFileIsLogged(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	logger := &warnRecorder{testLogger: newTestLogger(t)}
	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		Logger:   logger,
		WorkDir:  workDir,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	sessID := "unremovable-sess"
	if err := rt.persistSession("tenant-a", "acp", &orchestration.Session{ID: sessID}); err != nil {
		t.Fatalf("persistSession: %v", err)
	}

	// Move the record's directory out of the store and link to it. The store
	// still reads the record through the link, but it removes files only
	// beneath its own root, so the delete fails for every user, root included.
	recordDir := filepath.Dir(sessionRecordFile(t, filepath.Join(workDir, "sessions"), sessID))
	movedDir := filepath.Join(t.TempDir(), "record")
	if err := os.Rename(recordDir, movedDir); err != nil {
		t.Fatalf("move record dir: %v", err)
	}
	if err := os.Symlink(movedDir, recordDir); err != nil {
		t.Fatalf("link record dir: %v", err)
	}

	// Must not panic: the failure is logged, and the record is still there.
	rt.removePersistedSession(sessID)
	if warned := logger.warnings(); len(warned) != 1 || !strings.Contains(warned[0], sessID) {
		t.Fatalf("warnings after a failed remove = %q, want one naming %s", warned, sessID)
	}

	// Listing does not follow links, so put the directory back to read it.
	if err := os.Remove(recordDir); err != nil {
		t.Fatalf("unlink record dir: %v", err)
	}
	if err := os.Rename(movedDir, recordDir); err != nil {
		t.Fatalf("restore record dir: %v", err)
	}
	loaded, err := rt.LoadPersistedSessions(context.Background())
	if err != nil || len(loaded) != 1 || loaded[0].SessionID != sessID {
		t.Fatalf("after a failed remove the store holds %+v, %v; want %s", loaded, err, sessID)
	}
}

// =============================================================================
// persistSession — MkdirAll failure path
// =============================================================================

// TestRuntime_PersistSession_SessionsDirFailure exercises the MkdirAll
// failure inside persistSession when the sessions directory cannot be created.
func TestRuntime_PersistSession_SessionsDirFailure(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root bypasses permission checks")
	}

	workDir := t.TempDir()
	// Make workDir itself read-only so creating the sessions subdirectory fails.
	if err := os.Chmod(workDir, 0o555); err != nil {
		t.Fatalf("chmod workDir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(workDir, 0o755) })

	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		Logger:   newTestLogger(t),
		WorkDir:  workDir,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	// persistSession is called inside Spawn and errors are non-fatal.
	sess, spawnErr := rt.Spawn(context.Background(), "tenant-dir-fail", nil, "acp",
		&orchestration.SpawnRequest{WorkDir: workDir})
	if spawnErr != nil {
		t.Fatalf("Spawn: expected non-fatal persist error, got %v", spawnErr)
	}
	if sess.ID == "" {
		t.Fatal("expected non-empty session ID")
	}
}

// =============================================================================
// NewDaemon — Heartbeat can be nil (valid — optional dependency)
// =============================================================================

// TestNewDaemon_NilHeartbeatIsAccepted verifies that a nil Heartbeat dep
// is accepted (heartbeat is optional — the daemon runs without one).
func TestNewDaemon_NilHeartbeatIsAccepted(t *testing.T) {
	t.Parallel()
	cfg := newTestConfig(t)
	d, err := NewDaemon(cfg, DaemonDeps{
		Runtime:     newTestRuntime(t),
		Enroller:    &fakeEnroller{identity: &orchestration.AgentIdentity{AgentID: "a", TenantID: cfg.TenantID}},
		SpawnServer: &fakeSpawnServer{addr: "127.0.0.1:0"},
		Logger:      newTestLogger(t),
		Heartbeat:   nil, // optional
	})
	if err != nil {
		t.Fatalf("NewDaemon with nil Heartbeat: %v", err)
	}
	if err := d.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := d.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}
