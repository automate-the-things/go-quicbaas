//go:build rag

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

package watcher

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestWatcher_ManualFlushDeliversEventInsideDebounceWindow checks that a batch
// flush delivers every event the debouncer has coalesced, whatever the
// debounce delay.
func TestWatcher_ManualFlushDeliversEventInsideDebounceWindow(t *testing.T) {
	tmpDir := t.TempDir()

	cfg := Config{
		Paths:         []string{tmpDir},
		DebounceDelay: time.Hour,
		BatchInterval: time.Hour,
		BufferSize:    100,
	}

	w, err := New(cfg)
	require.NoError(t, err)
	fw := w.(*fsWatcher)
	fw.manualFlush = make(chan struct{}, 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, w.Start(ctx))
	defer func() { _ = w.Stop() }()

	path := filepath.Join(tmpDir, "batch.txt")
	require.NoError(t, os.WriteFile(path, []byte("content"), 0o644))

	require.Eventually(t, func() bool {
		select {
		case fw.manualFlush <- struct{}{}:
		default:
		}
		for _, ev := range drainEvents(w) {
			if ev.Path == path {
				return true
			}
		}
		return false
	}, 30*time.Second, 10*time.Millisecond, "a batch flush must deliver the event for %s", path)
}
