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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// interleavedL2 runs afterRead once, between the read of a value and its
// return to the caller.
type interleavedL2 struct {
	*MockL2Cache
	afterRead func()
}

func (l *interleavedL2) Get(ctx context.Context, key string) ([]byte, error) {
	value, err := l.MockL2Cache.Get(ctx, key)
	if hook := l.afterRead; hook != nil {
		l.afterRead = nil
		hook()
	}
	return value, err
}

func TestGet_WarmingKeepsNewerValue(t *testing.T) {
	l2 := &interleavedL2{MockL2Cache: NewMockL2Cache()}
	cm, err := NewManager(Config{
		L1Size: 10, L1TTL: time.Hour, CleanupInterval: time.Hour,
		L2Cache: l2, L2TTL: time.Hour, WritePolicy: WriteThroughSync,
	}, testLogger(t))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, cm.Close()) })

	require.NoError(t, l2.Set(t.Context(), "key", []byte("old"), time.Hour))
	l2.afterRead = func() {
		assert.NoError(t, cm.Set(t.Context(), "key", []byte("new")))
	}

	value, err := cm.Get(t.Context(), "key")
	require.NoError(t, err)
	assert.Equal(t, "old", string(value), "Get returns the value it read")

	entry, ok := cm.l1Cache.Peek("key")
	require.True(t, ok)
	assert.Equal(t, "new", string(entry.Value), "the value read from L2 replaced a newer one in L1")
}
