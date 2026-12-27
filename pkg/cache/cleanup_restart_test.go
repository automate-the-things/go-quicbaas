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

package cache

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/poll"
)

const (
	cleanupTestTick = 5 * time.Millisecond
	cleanupTestWait = 30 * time.Second
)

// newCleanupManager returns a manager with the given cleanup settings, closed
// when the test ends.
func newCleanupManager(t *testing.T, ttl, interval time.Duration) *CacheManager {
	t.Helper()
	cm, err := NewManager(Config{L1Size: 10, L1TTL: ttl, CleanupInterval: interval}, testLogger(t))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, cm.Close()) })
	return cm
}

// updateCleanup changes only the cleanup settings of cm.
func updateCleanup(t *testing.T, cm *CacheManager, ttl, interval time.Duration) {
	t.Helper()
	cfg := cm.GetConfig()
	cfg.L1TTL = ttl
	cfg.CleanupInterval = interval
	require.NoError(t, cm.UpdateConfig(cfg))
}

// addExpired puts an entry that is already expired into L1. Nothing reads it,
// so only the cleanup can remove it.
func addExpired(cm *CacheManager, key string) {
	now := time.Now()
	cm.l1Cache.Add(key, &Entry{
		Value:     []byte("value"),
		CachedAt:  now.Add(-time.Minute),
		ExpiresAt: now.Add(-time.Second),
	})
}

// requireCleaned waits until the cleanup has emptied L1.
func requireCleaned(t *testing.T, cm *CacheManager, when string) {
	t.Helper()
	poll.Until(t, cleanupTestWait, func() bool { return cm.Stats().L1Size == 0 },
		"the expired entry is still in L1 %s", when)
}

// goroutineLive reports whether the manager's cleanup goroutine runs.
func goroutineLive(cm *CacheManager) bool {
	select {
	case <-cm.Done():
		return false
	default:
		return true
	}
}

func TestCleanup_ContinuesAfterIntervalChange(t *testing.T) {
	cm := newCleanupManager(t, time.Hour, cleanupTestTick)
	addExpired(cm, "before")
	requireCleaned(t, cm, "before any change")

	// More than one change: each must leave a cleanup that still runs.
	for i := 1; i <= 5; i++ {
		updateCleanup(t, cm, time.Hour, cleanupTestTick+time.Duration(i)*time.Millisecond)
		addExpired(cm, "after")
		requireCleaned(t, cm, "after the interval changed")
	}
}

func TestCleanup_ContinuesAfterTTLChange(t *testing.T) {
	cm := newCleanupManager(t, time.Hour, cleanupTestTick)
	addExpired(cm, "before")
	requireCleaned(t, cm, "before any change")

	updateCleanup(t, cm, time.Millisecond, cleanupTestTick)
	require.NoError(t, cm.Set(t.Context(), "after", []byte("value")))
	requireCleaned(t, cm, "after the time to live changed")
}

func TestCleanup_ShorterIntervalAppliesAtOnce(t *testing.T) {
	// The first interval never passes in this test, so only the new one can
	// remove the entry.
	cm := newCleanupManager(t, time.Hour, time.Hour)
	addExpired(cm, "key")

	updateCleanup(t, cm, time.Hour, cleanupTestTick)
	requireCleaned(t, cm, "after the interval was shortened")
}

func TestCleanup_OffToOn(t *testing.T) {
	cm := newCleanupManager(t, 0, cleanupTestTick)
	require.False(t, goroutineLive(cm), "a manager without a time to live runs no cleanup")
	addExpired(cm, "key")

	updateCleanup(t, cm, time.Hour, cleanupTestTick)
	require.True(t, goroutineLive(cm), "Done must be open while the cleanup runs")
	requireCleaned(t, cm, "after the cleanup was turned on")
}

func TestCleanup_OnToOffToOn(t *testing.T) {
	// No tick can be under way when the cleanup is turned off: the first
	// interval never passes in this test.
	cm := newCleanupManager(t, time.Hour, time.Hour)
	addExpired(cm, "key")
	updateCleanup(t, cm, 0, cleanupTestTick)

	// A second manager with the same interval cleans up several times in a
	// row. A cleanup that was still on would have run in that time.
	witness := newCleanupManager(t, time.Hour, cleanupTestTick)
	for range 5 {
		addExpired(witness, "key")
		requireCleaned(t, witness, "in the manager whose cleanup is on")
	}
	require.Equal(t, 1, cm.Stats().L1Size, "the cleanup ran although it was turned off")

	updateCleanup(t, cm, time.Hour, cleanupTestTick)
	requireCleaned(t, cm, "after the cleanup was turned on again")
}

func TestCleanup_CloseEndsGoroutine(t *testing.T) {
	tests := []struct {
		name          string
		first, second time.Duration // L1 time to live before and after the change
	}{
		{"interval changed", time.Hour, time.Hour},
		{"turned on", 0, time.Hour},
		{"turned off", time.Hour, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cm, err := NewManager(Config{L1Size: 10, L1TTL: tt.first, CleanupInterval: time.Hour}, testLogger(t))
			require.NoError(t, err)
			updateCleanup(t, cm, tt.second, cleanupTestTick)

			require.NoError(t, cm.Close())
			assert.False(t, goroutineLive(cm), "Close must wait for the cleanup goroutine")

			// A change after Close starts nothing.
			updateCleanup(t, cm, time.Minute, 2*cleanupTestTick)
			assert.False(t, goroutineLive(cm), "a closed manager must not start a cleanup")
		})
	}
}
