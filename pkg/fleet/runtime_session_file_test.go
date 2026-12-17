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
	"os"
	"path/filepath"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

func TestRuntime_RemovePersistedSession_ValidatesSessionID(t *testing.T) {
	t.Parallel()
	workDir := filepath.Join(t.TempDir(), "w")
	if err := os.MkdirAll(filepath.Join(workDir, "sessions"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		Logger:   &testLogger{t: t},
		WorkDir:  workDir,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	kept := filepath.Join(workDir, "kept.json")
	real := filepath.Join(workDir, "sessions", "real.json")
	for _, p := range []string{kept, real} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	for _, id := range []string{"../kept", "a/../../kept", ".."} {
		rt.removePersistedSession(id)
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("session ID %q removed a file outside the sessions directory: %v", id, err)
		}
	}

	rt.removePersistedSession("real")
	if _, err := os.Stat(real); !os.IsNotExist(err) {
		t.Fatalf("session record for a valid ID was not removed: %v", err)
	}
}
