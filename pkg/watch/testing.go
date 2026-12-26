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

package watch

import (
	"bytes"
	"context"
	"sync"
	"time"
)

// mockDeliveryTimeout is how long a test waits for the deliveries it expects.
const mockDeliveryTimeout = 10 * time.Second

// mockWatchStream is a test implementation of WatchStream
// Used by both integration tests and benchmarks.
type mockWatchStream struct {
	ctx       context.Context
	responses []*WatchResponse
	mu        sync.Mutex
}

func newMockWatchStream() *mockWatchStream {
	return &mockWatchStream{
		ctx:       context.Background(),
		responses: make([]*WatchResponse, 0),
	}
}

func newMockWatchStreamWithContext(ctx context.Context) *mockWatchStream {
	return &mockWatchStream{
		ctx:       ctx,
		responses: make([]*WatchResponse, 0),
	}
}

// Send records a copy of resp. The manager returns each event to its pool when
// Send returns, and a later notification overwrites it.
func (m *mockWatchStream) Send(resp *WatchResponse) error {
	recorded := *resp
	if resp.Events != nil {
		recorded.Events = make([]*WatchEvent, len(resp.Events))
		for i, event := range resp.Events {
			recorded.Events[i] = copyWatchEvent(event)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.responses = append(m.responses, &recorded)
	return nil
}

// copyWatchEvent copies an event and its key values.
func copyWatchEvent(event *WatchEvent) *WatchEvent {
	if event == nil {
		return nil
	}
	copied := *event
	copied.Kv = copyKeyValue(event.Kv)
	copied.PrevKv = copyKeyValue(event.PrevKv)
	return &copied
}

// copyKeyValue copies a key value and its bytes.
func copyKeyValue(kv *KeyValue) *KeyValue {
	if kv == nil {
		return nil
	}
	copied := *kv
	copied.Key = bytes.Clone(kv.Key)
	copied.Value = bytes.Clone(kv.Value)
	return &copied
}

func (m *mockWatchStream) Context() context.Context {
	return m.ctx
}

func (m *mockWatchStream) getResponses() []*WatchResponse {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]*WatchResponse, len(m.responses))
	copy(result, m.responses)
	return result
}

// waitForResponses returns the responses once at least n have arrived, or
// those that have when the timeout ends.
func (m *mockWatchStream) waitForResponses(n int, timeout time.Duration) []*WatchResponse {
	deadline := time.Now().Add(timeout)
	for {
		responses := m.getResponses()
		if len(responses) >= n || !time.Now().Before(deadline) {
			return responses
		}
		time.Sleep(time.Millisecond)
	}
}
