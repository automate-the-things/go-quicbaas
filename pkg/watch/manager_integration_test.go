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
// +build integration

package watch

import (
	"sync"
	"testing"
	"time"
)

// The tests in this file cross the manager's delivery goroutines, which makes
// them integration tests rather than pure unit tests. A test waits for the
// deliveries it expects, and sleeps only to see that none arrives.
// The mockWatchStream helper is defined in testing.go for use by both
// integration tests and benchmarks.

// TestWatchManagerExactMatch tests exact key matching
func TestWatchManagerExactMatch(t *testing.T) {
	mgr := NewManager()
	stream := newMockWatchStream()

	// Create watch for specific key
	watch, err := mgr.Add([]byte("test-key"), nil, 0, WatchFilters{}, stream)
	if err != nil {
		t.Fatalf("Failed to add watch: %v", err)
	}

	// Notify PUT event
	mgr.NotifyPut([]byte("test-key"), nil, []byte("test-value"), 1, 1)

	// Verify event was delivered
	responses := stream.waitForResponses(1, mockDeliveryTimeout)
	if len(responses) != 1 {
		t.Fatalf("Expected 1 response, got %d", len(responses))
	}

	resp := responses[0]
	if resp.WatchID != int64(watch.ID) {
		t.Errorf("Expected watch ID %d, got %d", watch.ID, resp.WatchID)
	}
	if len(resp.Events) != 1 {
		t.Fatalf("Expected 1 event, got %d", len(resp.Events))
	}

	event := resp.Events[0]
	if event.Type != PUT {
		t.Errorf("Expected PUT event, got %v", event.Type)
	}
	if string(event.Kv.Key) != "test-key" {
		t.Errorf("Expected key 'test-key', got '%s'", string(event.Kv.Key))
	}
	if string(event.Kv.Value) != "test-value" {
		t.Errorf("Expected value 'test-value', got '%s'", string(event.Kv.Value))
	}
	if event.Revision != 1 {
		t.Errorf("Expected revision 1, got %d", event.Revision)
	}
}

// TestWatchManagerNoMatchDifferentKey tests that events for other keys are not delivered
func TestWatchManagerNoMatchDifferentKey(t *testing.T) {
	mgr := NewManager()
	stream := newMockWatchStream()

	// Create watch for "key-a"
	_, err := mgr.Add([]byte("key-a"), nil, 0, WatchFilters{}, stream)
	if err != nil {
		t.Fatalf("Failed to add watch: %v", err)
	}

	// Notify PUT event for "key-b" (should not match)
	mgr.NotifyPut([]byte("key-b"), nil, []byte("value-b"), 1, 1)

	// Give event delivery time to complete
	time.Sleep(50 * time.Millisecond)

	// Verify no events were delivered
	responses := stream.getResponses()
	if len(responses) != 0 {
		t.Errorf("Expected 0 responses for non-matching key, got %d", len(responses))
	}
}

// TestWatchManagerPrefixMatch tests prefix/range matching
func TestWatchManagerPrefixMatch(t *testing.T) {
	mgr := NewManager()
	stream := newMockWatchStream()

	// Create prefix watch for "/config/"
	// Range end = prefix + 1 byte (e.g., "/config/" -> "/config0")
	rangeEnd := []byte("/config0") // Matches all keys starting with "/config/"
	watch, err := mgr.Add([]byte("/config/"), rangeEnd, 0, WatchFilters{}, stream)
	if err != nil {
		t.Fatalf("Failed to add watch: %v", err)
	}

	// Notify events for keys with matching prefix
	mgr.NotifyPut([]byte("/config/app"), nil, []byte("v1"), 1, 1)
	mgr.NotifyPut([]byte("/config/db"), nil, []byte("v2"), 2, 2)

	// Notify event for key without matching prefix (should not match)
	mgr.NotifyPut([]byte("/other/key"), nil, []byte("v3"), 3, 3)

	// A watch delivers in order, so once this event arrives, one for
	// "/other/key" would have arrived before it.
	mgr.NotifyPut([]byte("/config/last"), nil, []byte("v4"), 4, 4)

	// Verify 3 events were delivered (matching prefix)
	responses := stream.waitForResponses(3, mockDeliveryTimeout)
	if len(responses) != 3 {
		t.Fatalf("Expected 3 responses for prefix match, got %d", len(responses))
	}

	// Verify watch ID
	for _, resp := range responses {
		if resp.WatchID != int64(watch.ID) {
			t.Errorf("Expected watch ID %d, got %d", watch.ID, resp.WatchID)
		}
	}

	// Verify each event, in the order of the notifications
	want := []struct {
		key, value string
		revision   int64
	}{
		{"/config/app", "v1", 1},
		{"/config/db", "v2", 2},
		{"/config/last", "v4", 4},
	}
	for i, w := range want {
		if len(responses[i].Events) != 1 {
			t.Fatalf("Expected 1 event in response %d, got %d", i, len(responses[i].Events))
		}
		event := responses[i].Events[0]
		if string(event.Kv.Key) != w.key || string(event.Kv.Value) != w.value || event.Revision != w.revision {
			t.Errorf("Response %d is %s=%s at revision %d; want %s=%s at %d",
				i, event.Kv.Key, event.Kv.Value, event.Revision, w.key, w.value, w.revision)
		}
	}
}

// TestWatchManagerDeleteEvent tests DELETE event delivery
func TestWatchManagerDeleteEvent(t *testing.T) {
	mgr := NewManager()
	stream := newMockWatchStream()

	// Create watch
	watch, err := mgr.Add([]byte("test-key"), nil, 0, WatchFilters{}, stream)
	if err != nil {
		t.Fatalf("Failed to add watch: %v", err)
	}

	// Notify DELETE event
	mgr.NotifyDelete([]byte("test-key"), []byte("old-value"), 1, 1)

	// Verify event was delivered
	responses := stream.waitForResponses(1, mockDeliveryTimeout)
	if len(responses) != 1 {
		t.Fatalf("Expected 1 response, got %d", len(responses))
	}

	resp := responses[0]
	if resp.WatchID != int64(watch.ID) {
		t.Errorf("Expected watch ID %d, got %d", watch.ID, resp.WatchID)
	}

	event := resp.Events[0]
	if event.Type != DELETE {
		t.Errorf("Expected DELETE event, got %v", event.Type)
	}
	if string(event.Kv.Key) != "test-key" {
		t.Errorf("Expected key 'test-key', got '%s'", string(event.Kv.Key))
	}
	// Previous value should be set for DELETE events
	if event.PrevKv == nil {
		t.Error("Expected PrevKv to be set for DELETE event")
	} else if string(event.PrevKv.Value) != "old-value" {
		t.Errorf("Expected previous value 'old-value', got '%s'", string(event.PrevKv.Value))
	}
}

// TestWatchManagerFilters tests event filtering
func TestWatchManagerFilters(t *testing.T) {
	mgr := NewManager()

	t.Run("NoPut filter", func(t *testing.T) {
		stream := newMockWatchStream()
		filters := WatchFilters{NoPut: true}
		_, err := mgr.Add([]byte("test-key"), nil, 0, filters, stream)
		if err != nil {
			t.Fatalf("Failed to add watch: %v", err)
		}

		// Send PUT event (should be filtered)
		mgr.NotifyPut([]byte("test-key"), nil, []byte("value"), 1, 1)
		time.Sleep(50 * time.Millisecond)

		responses := stream.getResponses()
		if len(responses) != 0 {
			t.Errorf("Expected PUT event to be filtered, got %d responses", len(responses))
		}

		// Send DELETE event (should not be filtered)
		mgr.NotifyDelete([]byte("test-key"), []byte("value"), 2, 2)

		responses = stream.waitForResponses(1, mockDeliveryTimeout)
		if len(responses) != 1 {
			t.Errorf("Expected DELETE event to pass through, got %d responses", len(responses))
		}
	})

	t.Run("NoDelete filter", func(t *testing.T) {
		stream := newMockWatchStream()
		filters := WatchFilters{NoDelete: true}
		_, err := mgr.Add([]byte("test-key-2"), nil, 0, filters, stream)
		if err != nil {
			t.Fatalf("Failed to add watch: %v", err)
		}

		// Send DELETE event (should be filtered)
		mgr.NotifyDelete([]byte("test-key-2"), []byte("value"), 1, 1)
		time.Sleep(50 * time.Millisecond)

		responses := stream.getResponses()
		if len(responses) != 0 {
			t.Errorf("Expected DELETE event to be filtered, got %d responses", len(responses))
		}

		// Send PUT event (should not be filtered)
		mgr.NotifyPut([]byte("test-key-2"), nil, []byte("value"), 2, 2)

		responses = stream.waitForResponses(1, mockDeliveryTimeout)
		if len(responses) != 1 {
			t.Errorf("Expected PUT event to pass through, got %d responses", len(responses))
		}
	})
}

// TestWatchManagerRemove tests watch removal
func TestWatchManagerRemove(t *testing.T) {
	mgr := NewManager()
	stream := newMockWatchStream()

	// Create watch
	watch, err := mgr.Add([]byte("test-key"), nil, 0, WatchFilters{}, stream)
	if err != nil {
		t.Fatalf("Failed to add watch: %v", err)
	}

	// Remove watch
	mgr.Remove(watch.ID)

	// Notify event after removal (should not be delivered)
	mgr.NotifyPut([]byte("test-key"), nil, []byte("value"), 1, 1)
	time.Sleep(50 * time.Millisecond)

	// Verify no events were delivered
	responses := stream.getResponses()
	if len(responses) != 0 {
		t.Errorf("Expected 0 responses after watch removal, got %d", len(responses))
	}
}

// TestWatchManagerMultipleWatches tests multiple watches on the same key
func TestWatchManagerMultipleWatches(t *testing.T) {
	mgr := NewManager()
	stream1 := newMockWatchStream()
	stream2 := newMockWatchStream()

	// Create two watches for the same key
	watch1, err := mgr.Add([]byte("shared-key"), nil, 0, WatchFilters{}, stream1)
	if err != nil {
		t.Fatalf("Failed to add watch1: %v", err)
	}

	watch2, err := mgr.Add([]byte("shared-key"), nil, 0, WatchFilters{}, stream2)
	if err != nil {
		t.Fatalf("Failed to add watch2: %v", err)
	}

	// Notify event
	mgr.NotifyPut([]byte("shared-key"), nil, []byte("value"), 1, 1)

	// Verify both watches received the event
	responses1 := stream1.waitForResponses(1, mockDeliveryTimeout)
	if len(responses1) != 1 {
		t.Errorf("Expected 1 response for watch1, got %d", len(responses1))
	} else if responses1[0].WatchID != int64(watch1.ID) {
		t.Errorf("Expected watch ID %d for watch1, got %d", watch1.ID, responses1[0].WatchID)
	}

	responses2 := stream2.waitForResponses(1, mockDeliveryTimeout)
	if len(responses2) != 1 {
		t.Errorf("Expected 1 response for watch2, got %d", len(responses2))
	} else if responses2[0].WatchID != int64(watch2.ID) {
		t.Errorf("Expected watch ID %d for watch2, got %d", watch2.ID, responses2[0].WatchID)
	}
}

// TestWatchManagerStats tests watch statistics
func TestWatchManagerStats(t *testing.T) {
	mgr := NewManager()
	stream1 := newMockWatchStream()
	stream2 := newMockWatchStream()

	// Create exact watch
	_, err := mgr.Add([]byte("key1"), nil, 0, WatchFilters{}, stream1)
	if err != nil {
		t.Fatalf("Failed to add exact watch: %v", err)
	}

	// Create prefix watch
	_, err = mgr.Add([]byte("/prefix/"), []byte("/prefix0"), 0, WatchFilters{}, stream2)
	if err != nil {
		t.Fatalf("Failed to add prefix watch: %v", err)
	}

	// Get stats
	stats := mgr.GetStats()
	if stats.TotalWatches != 2 {
		t.Errorf("Expected 2 total watches, got %d", stats.TotalWatches)
	}
	if stats.ExactWatches != 1 {
		t.Errorf("Expected 1 exact watch, got %d", stats.ExactWatches)
	}
	if stats.PrefixWatches != 1 {
		t.Errorf("Expected 1 prefix watch, got %d", stats.PrefixWatches)
	}
}

// TestWatchManagerConcurrentNotifications tests concurrent event notifications
func TestWatchManagerConcurrentNotifications(t *testing.T) {
	mgr := NewManager()
	stream := newMockWatchStream()

	// Create watch
	_, err := mgr.Add([]byte("concurrent-key"), nil, 0, WatchFilters{}, stream)
	if err != nil {
		t.Fatalf("Failed to add watch: %v", err)
	}

	// Send multiple events concurrently
	const numEvents = 100
	var wg sync.WaitGroup
	wg.Add(numEvents)

	for i := 0; i < numEvents; i++ {
		go func(rev int64) {
			defer wg.Done()
			mgr.NotifyPut([]byte("concurrent-key"), nil, []byte("value"), rev, rev)
		}(int64(i + 1))
	}

	wg.Wait()

	// Verify all events were delivered
	responses := stream.waitForResponses(numEvents, mockDeliveryTimeout)
	if len(responses) != numEvents {
		t.Errorf("Expected %d responses, got %d", numEvents, len(responses))
	}
}
