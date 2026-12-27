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

//go:build integration

package cache

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/poll"
)

// Integration tests for cache manager: TTL expiration, background cleanup
// and concurrency. Expiry is driven by moving an entry's expiry (expireNow),
// not by sleeping past a short TTL, so a slow runner cannot change a verdict.

// waitLimit bounds each wait for background work. It is only reached when the
// awaited state never comes.
const waitLimit = 10 * time.Second

// moveExpiry sets key's L1 expiry to fromNow after now. The replacement goes
// through LRUCache.Add, under the cache's lock, so the cleanup goroutine never
// sees a torn entry.
func moveExpiry(t *testing.T, cm *CacheManager, key string, fromNow time.Duration) {
	t.Helper()
	entry, ok := cm.l1Cache.Peek(key)
	require.True(t, ok, "%s is not in L1", key)
	cm.l1Cache.Add(key, &Entry{
		Value:     entry.Value,
		CachedAt:  entry.CachedAt,
		ExpiresAt: time.Now().Add(fromNow),
	})
}

// expireNow first checks that key's L1 entry expires the configured L1TTL
// after it was cached, then moves its expiry into the past.
func expireNow(t *testing.T, cm *CacheManager, key string) {
	t.Helper()
	entry, ok := cm.l1Cache.Peek(key)
	require.True(t, ok, "%s is not in L1", key)
	ttl := cm.GetConfig().L1TTL
	require.Positive(t, ttl, "%s: the manager has no L1 TTL", key)
	require.False(t, entry.ExpiresAt.Before(entry.CachedAt.Add(ttl)),
		"%s expires at %v, before the configured TTL %v after it was cached at %v",
		key, entry.ExpiresAt, ttl, entry.CachedAt)
	require.False(t, entry.ExpiresAt.After(time.Now().Add(ttl)),
		"%s expires at %v, outliving the configured TTL %v", key, entry.ExpiresAt, ttl)
	moveExpiry(t, cm, key, -time.Second)
}

// waitCleaned waits until the background cleanup has removed key and counted
// more than expiredBefore expired entries. The cleanup removes an entry first
// and counts it after its sweep, so the wait covers both.
func waitCleaned(t *testing.T, cm *CacheManager, key string, expiredBefore int64) {
	t.Helper()
	poll.Until(t, waitLimit, func() bool {
		return !cm.l1Cache.Contains(key) &&
			cm.GetMetrics().Get("l1_expired") > expiredBefore
	}, "the cleanup goroutine never removed and counted %s", key)
}

func TestCacheManager_TTLExpiration(t *testing.T) {
	config := Config{
		L1Size:          10,
		L1TTL:           time.Hour,
		CleanupInterval: 10 * time.Millisecond,
	}

	cm, err := NewManager(config, testLogger(t))
	require.NoError(t, err)
	defer cm.Close()

	ctx := context.Background()

	key := "expire-key"
	value := []byte("expire-value")

	// Set value
	err = cm.Set(ctx, key, value)
	require.NoError(t, err)

	// Should be accessible immediately
	got, err := cm.Get(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, value, got)

	// Past its TTL, Get reports it missing
	expireNow(t, cm, key)
	_, err = cm.Get(ctx, key)
	assert.Error(t, err)
	assert.True(t, errors.IsNotFound(err))

	// An expired entry nobody reads is removed and counted by the cleanup.
	// The cleanup may still be counting the first key, so wait for that count
	// before taking it as the base.
	poll.Until(t, waitLimit, func() bool {
		return cm.GetMetrics().Get("l1_expired") > 0
	}, "the expired entry was never counted")
	require.NoError(t, cm.Set(ctx, "cleanup-key", []byte("v")))
	expiredBefore := cm.GetMetrics().Get("l1_expired")
	expireNow(t, cm, "cleanup-key")
	waitCleaned(t, cm, "cleanup-key", expiredBefore)
}

func TestCacheManager_ConcurrentStress(t *testing.T) {
	config := Config{
		L1Size: 50,
		L1TTL:  5 * time.Minute,
	}

	cm, err := NewManager(config, testLogger(t))
	require.NoError(t, err)
	defer cm.Close()

	ctx := context.Background()

	const numGoroutines = 100
	const numOperations = 1000

	var wg sync.WaitGroup
	errChan := make(chan error, numGoroutines*3)

	// Writers
	wg.Add(numGoroutines)
	for i := 0; i < numGoroutines; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < numOperations; j++ {
				key := fmt.Sprintf("key-%d", j%100) // Reuse keys to create contention
				value := []byte(fmt.Sprintf("value-%d-%d", id, j))
				if err := cm.Set(ctx, key, value); err != nil {
					errChan <- err
					return
				}
			}
		}(i)
	}

	// Readers
	wg.Add(numGoroutines)
	for i := 0; i < numGoroutines; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < numOperations; j++ {
				key := fmt.Sprintf("key-%d", j%100)
				cm.Get(ctx, key) // Ignore errors - may not exist
			}
		}(i)
	}

	// Deleters
	wg.Add(numGoroutines)
	for i := 0; i < numGoroutines; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < numOperations; j++ {
				key := fmt.Sprintf("key-%d", j%100)
				if err := cm.Delete(ctx, key); err != nil {
					errChan <- err
					return
				}
			}
		}(i)
	}

	wg.Wait()
	close(errChan)

	// Check for errors
	for err := range errChan {
		t.Errorf("Concurrent operation error: %v", err)
	}

	// Verify cache is in valid state
	stats := cm.Stats()
	assert.LessOrEqual(t, stats.L1Size, stats.L1Capacity)
	assert.GreaterOrEqual(t, stats.L1Size, 0)

	// Verify metrics were updated
	metrics := cm.GetMetrics()
	assert.Greater(t, metrics.Get("l1_sets"), int64(0))
}

func TestCacheManager_TTLBoundaryConditions(t *testing.T) {
	t.Run("zero TTL means no expiration", func(t *testing.T) {
		config := Config{
			L1Size: 10,
			L1TTL:  0, // No expiration
		}

		cm, err := NewManager(config, testLogger(t))
		require.NoError(t, err)
		defer cm.Close()

		ctx := context.Background()

		// Set value
		err = cm.Set(ctx, "key", []byte("value"))
		require.NoError(t, err)

		// No TTL: the entry carries no expiry and no cleanup goroutine runs,
		// so no amount of elapsed time removes it.
		entry, ok := cm.l1Cache.Peek("key")
		require.True(t, ok)
		assert.True(t, entry.ExpiresAt.IsZero(), "an entry without TTL got an expiry")
		requireNoCleanup(t, cm)

		// Should still be accessible
		val, err := cm.Get(ctx, "key")
		require.NoError(t, err)
		assert.Equal(t, []byte("value"), val)
	})

	t.Run("very short TTL", func(t *testing.T) {
		config := Config{
			L1Size:          10,
			L1TTL:           1 * time.Millisecond,
			CleanupInterval: 10 * time.Millisecond,
		}

		cm, err := NewManager(config, testLogger(t))
		require.NoError(t, err)
		defer cm.Close()

		ctx := context.Background()

		// Set value
		err = cm.Set(ctx, "key", []byte("value"))
		require.NoError(t, err)

		// Once the clock passes the TTL, Get reports the key missing
		poll.Until(t, waitLimit, func() bool {
			_, err = cm.Get(ctx, "key")
			return err != nil
		}, "key never expired")
		assert.True(t, errors.IsNotFound(err))
	})

	t.Run("expiration exactly at boundary", func(t *testing.T) {
		config := Config{
			L1Size:          10,
			L1TTL:           time.Hour,
			CleanupInterval: time.Hour, // only Get may remove the entry
		}

		cm, err := NewManager(config, testLogger(t))
		require.NoError(t, err)
		defer cm.Close()

		ctx := context.Background()

		// Set value
		err = cm.Set(ctx, "key", []byte("value"))
		require.NoError(t, err)

		// Before its expiry
		moveExpiry(t, cm, "key", time.Minute)

		// Should still be accessible
		_, err = cm.Get(ctx, "key")
		assert.NoError(t, err)

		// Just past its expiry
		moveExpiry(t, cm, "key", -time.Nanosecond)

		// Should be expired
		_, err = cm.Get(ctx, "key")
		assert.True(t, errors.IsNotFound(err), "key is past its expiry: %v", err)
	})

	t.Run("multiple entries with different expiration times", func(t *testing.T) {
		config := Config{
			L1Size:          10,
			L1TTL:           time.Hour,
			CleanupInterval: 10 * time.Millisecond,
		}

		cm, err := NewManager(config, testLogger(t))
		require.NoError(t, err)
		defer cm.Close()

		ctx := context.Background()

		require.NoError(t, cm.Set(ctx, "key1", []byte("value1")))
		require.NoError(t, cm.Set(ctx, "key2", []byte("value2")))

		// Each entry carries its own expiry: only key1 passes its own
		expireNow(t, cm, "key1")

		// key1 should be expired
		_, err = cm.Get(ctx, "key1")
		assert.True(t, errors.IsNotFound(err), "key1 is past its TTL: %v", err)

		// key2 should still exist
		_, err = cm.Get(ctx, "key2")
		assert.NoError(t, err)
	})
}

// requireNoCleanup fails the test while cm's cleanup goroutine is live.
func requireNoCleanup(t *testing.T, cm *CacheManager) {
	t.Helper()
	select {
	case <-cm.Done():
	default:
		t.Fatal("the manager has a live cleanup goroutine")
	}
}

func TestCacheManager_CleanupLifecycle(t *testing.T) {
	t.Run("cleanup goroutine starts with TTL", func(t *testing.T) {
		config := Config{
			L1Size:          10,
			L1TTL:           time.Hour,
			CleanupInterval: 10 * time.Millisecond,
		}

		cm, err := NewManager(config, testLogger(t))
		require.NoError(t, err)

		ctx := context.Background()

		// Add an expired entry
		require.NoError(t, cm.Set(ctx, "key1", []byte("value1")))
		expireNow(t, cm, "key1")

		// Nobody reads it, so only the cleanup can remove and count it
		waitCleaned(t, cm, "key1", 0)

		cm.Close()
	})

	t.Run("cleanup does not start without TTL", func(t *testing.T) {
		config := Config{
			L1Size: 10,
			L1TTL:  0, // No TTL
		}

		cm, err := NewManager(config, testLogger(t))
		require.NoError(t, err)
		defer cm.Close()

		ctx := context.Background()

		// Add entries
		require.NoError(t, cm.Set(ctx, "key1", []byte("value1")))

		// No goroutine runs that could remove it later
		requireNoCleanup(t, cm)

		// Entry should still exist
		_, err = cm.Get(ctx, "key1")
		assert.NoError(t, err)
	})

	t.Run("cleanup stops on close", func(t *testing.T) {
		config := Config{
			L1Size:          10,
			L1TTL:           1 * time.Second,
			CleanupInterval: 50 * time.Millisecond,
		}

		cm, err := NewManager(config, testLogger(t))
		require.NoError(t, err)

		select {
		case <-cm.Done():
			t.Fatal("the cleanup goroutine is not running before Close")
		default:
		}

		// Close immediately
		err = cm.Close()
		assert.NoError(t, err)

		// Close returns only after the cleanup goroutine has stopped
		requireNoCleanup(t, cm)
	})

	t.Run("multiple cleanup cycles", func(t *testing.T) {
		config := Config{
			L1Size:          10,
			L1TTL:           time.Hour,
			CleanupInterval: 10 * time.Millisecond,
		}

		cm, err := NewManager(config, testLogger(t))
		require.NoError(t, err)
		defer cm.Close()

		ctx := context.Background()

		// Each entry is added after the one before it was cleaned up, so each
		// needs a cleanup cycle of its own
		for i := 0; i < 5; i++ {
			key := fmt.Sprintf("key-%d", i)
			require.NoError(t, cm.Set(ctx, key, []byte(fmt.Sprintf("value-%d", i))))
			expireNow(t, cm, key)
			waitCleaned(t, cm, key, int64(i))
		}

		// All should be cleaned up
		assert.Equal(t, 0, cm.l1Cache.Len())
		assert.Equal(t, int64(5), cm.GetMetrics().Get("l1_expired"))
	})
}

func TestCacheManager_CleanupTickerReplacement(t *testing.T) {
	config := Config{
		L1Size:          10,
		L1TTL:           time.Hour,
		CleanupInterval: 10 * time.Millisecond,
	}

	cm, err := NewManager(config, testLogger(t))
	require.NoError(t, err)
	defer cm.Close()

	ctx := context.Background()

	currentTicker := func() *time.Ticker {
		cm.mu.RLock()
		defer cm.mu.RUnlock()
		return cm.cleanupTicker
	}

	// Add an entry and wait for the cleanup cycle that removes it
	require.NoError(t, cm.Set(ctx, "key1", []byte("value1")))
	expireNow(t, cm, "key1")
	waitCleaned(t, cm, "key1", 0)
	oldTicker := currentTicker()
	require.NotNil(t, oldTicker)

	// Update config to trigger ticker replacement
	newConfig := &Config{
		L1Size:          10,
		L1TTL:           2 * time.Hour,
		CleanupInterval: 20 * time.Millisecond, // Changed interval
	}

	err = cm.UpdateConfig(newConfig)
	assert.NoError(t, err)

	// UpdateConfig replaces the ticker before it returns. This does not check
	// that the cleanup goroutine goes on with the new ticker.
	assert.NotSame(t, oldTicker, currentTicker(), "the cleanup ticker was not replaced")

	// Verify the new config is in force
	got := cm.GetConfig()
	require.NotNil(t, got)
	assert.Equal(t, newConfig.L1TTL, got.L1TTL)
	assert.Equal(t, newConfig.CleanupInterval, got.CleanupInterval)
}
