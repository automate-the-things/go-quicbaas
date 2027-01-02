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

package watch

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/messaging"
)

// heldStream is a stream whose Send hands over the event it was given, waits
// for release, and only then reads the event, as a slow client does.
type heldStream struct {
	ctx     context.Context
	entered chan *WatchEvent
	release chan struct{}
	read    chan int64
}

func newHeldStream(ctx context.Context) *heldStream {
	return &heldStream{
		ctx:     ctx,
		entered: make(chan *WatchEvent, 16),
		release: make(chan struct{}),
		read:    make(chan int64, 16),
	}
}

func (s *heldStream) Send(resp *WatchResponse) error {
	s.entered <- resp.Events[0]
	<-s.release
	s.read <- resp.Events[0].Revision
	return nil
}

func (s *heldStream) Context() context.Context { return s.ctx }

// receive waits for the next value of a channel.
func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(mockDeliveryTimeout):
		require.FailNow(t, "no delivery in time")
		panic("unreachable")
	}
}

// TestNotify_HeldWatchKeepsItsEvent holds one of two watches in its send while
// a second event is delivered to the other: the held watch still reads the
// first event.
func TestNotify_HeldWatchKeepsItsEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager()
	key := []byte("key")

	fast, slow := newHeldStream(ctx), newHeldStream(ctx)
	for _, stream := range []*heldStream{fast, slow} {
		w, err := mgr.Add(key, nil, 0, WatchFilters{}, stream)
		require.NoError(t, err)
		defer mgr.Remove(w.ID)
	}

	mgr.NotifyPut(key, nil, []byte("one"), 1, 1)
	// Both are held, so neither event is back in the pool. Compare the
	// addresses only: the events belong to the streams.
	if receive(t, fast.entered) == receive(t, slow.entered) {
		t.Error("two watches were given the same event")
	}
	close(fast.release)
	assert.Equal(t, int64(1), receive(t, fast.read))

	mgr.NotifyPut(key, nil, []byte("two"), 2, 2)
	assert.Equal(t, int64(2), receive(t, fast.read))

	close(slow.release)
	assert.Equal(t, int64(1), receive(t, slow.read), "the held watch reads the event it was given")
	assert.Equal(t, int64(2), receive(t, slow.read))
}

// TestNotify_ReusedEventKeepsNoOldField proves a reused event carries nothing
// of its earlier delivery, such as the delta of a delta-mode watch.
func TestNotify_ReusedEventKeepsNoOldField(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager()
	mgr.eventPool.New = func() any {
		return &WatchEvent{Type: DELETE, PrevKv: &KeyValue{}, Delta: &messaging.DeltaPayload{}, Revision: 9}
	}
	key := []byte("key")
	w, err := mgr.addInternal(key, nil, 0, WatchFilters{}, newHeldStream(ctx), &watchOptions{}, true)
	require.NoError(t, err)
	defer mgr.Remove(w.ID)

	mgr.NotifyPut(key, nil, []byte("one"), 1, 1)
	want := &WatchEvent{
		Type:     PUT,
		Kv:       &KeyValue{Key: key, Value: []byte("one"), ModRevision: 1, Version: 1},
		Revision: 1,
	}
	assert.Equal(t, want, receive(t, w.Events))
}
