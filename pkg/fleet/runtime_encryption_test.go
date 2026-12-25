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
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// TestRuntime_LoadPersistedSessions_RoundTrip asserts that a session written
// by one Runtime can be read back by a fresh Runtime sharing the same workDir.
func TestRuntime_LoadPersistedSessions_RoundTrip(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		Logger:   &testLogger{t: t},
		WorkDir:  workDir,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	sess, err := rt.Spawn(context.Background(), "tenant-a", nil, "acp",
		&orchestration.SpawnRequest{WorkDir: filepath.Join(workDir, "project")})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	// Simulate daemon restart by constructing a fresh Runtime with the same work directory.
	rt2, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		Logger:   &testLogger{t: t},
		WorkDir:  workDir,
	})
	if err != nil {
		t.Fatalf("NewRuntime rt2: %v", err)
	}
	loaded, err := rt2.LoadPersistedSessions(context.Background())
	if err != nil {
		t.Fatalf("LoadPersistedSessions: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("loaded count: got %d want 1", len(loaded))
	}
	got := loaded[0]
	if got.SessionID != sess.ID {
		t.Fatalf("session id: got %q want %q", got.SessionID, sess.ID)
	}
	if got.TenantID != "tenant-a" {
		t.Fatalf("tenant id: got %q", got.TenantID)
	}
	if got.Backend != "acp" {
		t.Fatalf("backend: got %q", got.Backend)
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("created_at should be populated")
	}
}

// TestRuntime_Close_RemovesPersistedSession asserts that Close removes the
// on-disk session record.
func TestRuntime_Close_RemovesPersistedSession(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		Logger:   &testLogger{t: t},
		WorkDir:  workDir,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	sess, err := rt.Spawn(context.Background(), "tenant-a", nil, "acp",
		&orchestration.SpawnRequest{WorkDir: workDir})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if _, ok := persistedSessionIDs(t, rt)[sess.ID]; !ok {
		t.Fatalf("expected a persisted record for %s", sess.ID)
	}

	if err := rt.Close(context.Background(), "acp", sess.ID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, ok := persistedSessionIDs(t, rt)[sess.ID]; ok {
		t.Fatalf("expected the persisted record of %s removed after Close", sess.ID)
	}
}

// TestRuntime_LoadPersistedSessions_NoWorkDirNoOp verifies that an empty
// WorkDir makes LoadPersistedSessions a no-op.
func TestRuntime_LoadPersistedSessions_NoWorkDirNoOp(t *testing.T) {
	t.Parallel()

	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		Logger:   &testLogger{t: t},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	sessions, err := rt.LoadPersistedSessions(context.Background())
	if err != nil {
		t.Fatalf("LoadPersistedSessions: %v", err)
	}
	if sessions != nil {
		t.Fatalf("expected nil sessions with no WorkDir, got %+v", sessions)
	}
}

// helper to silence unused-import warnings in edge cases where a test only
// depends on a subset of time symbols.
var _ = time.Now
