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

package objectstore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

func newLocal(t *testing.T) *QrdbStore {
	t.Helper()
	s, err := New("local", map[string]string{"path": t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestQrdbStore_LocalRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newLocal(t)

	require.NoError(t, s.PutWithContext(ctx, "a/b.txt", bytes.NewReader([]byte("hello"))))
	rc, err := s.GetWithContext(ctx, "a/b.txt")
	require.NoError(t, err)
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	assert.Equal(t, []byte("hello"), got)

	require.NoError(t, s.DeleteWithContext(ctx, "a/b.txt"))
	_, err = s.GetWithContext(ctx, "a/b.txt")
	assert.True(t, dberrors.IsNotFound(err), "want not-found after delete, got %v", err)
}

func TestQrdbStore_GetMissing(t *testing.T) {
	_, err := newLocal(t).GetWithContext(context.Background(), "missing")
	require.Error(t, err)
	assert.True(t, dberrors.IsNotFound(err), "want not-found, got %v", err)
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestQrdbStore_PutReadErrorOp(t *testing.T) {
	ctx := context.Background()
	s := newLocal(t)

	err := s.PutWithContext(ctx, "unread", failingReader{})
	require.Error(t, err)
	var qbErr *dberrors.QBError
	require.True(t, errors.As(err, &qbErr), "want *QBError, got %T", err)
	assert.Equal(t, "objectstore.QrdbStore.Put", qbErr.Op)

	_, err = s.GetWithContext(ctx, "unread")
	require.Error(t, err)
	assert.True(t, dberrors.IsNotFound(err), "want not-found, got %v", err)
}

func TestQrdbStore_ListByPrefix(t *testing.T) {
	ctx := context.Background()
	s := newLocal(t)
	for _, k := range []string{"keys/one", "keys/two", "other/three"} {
		require.NoError(t, s.PutWithContext(ctx, k, bytes.NewReader([]byte(k))))
	}

	keys, err := s.ListWithContext(ctx, "keys/")
	require.NoError(t, err)
	sort.Strings(keys)
	assert.Equal(t, []string{"keys/one", "keys/two"}, keys)
}

func TestQrdbStore_CanceledContext(t *testing.T) {
	s := newLocal(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	assert.ErrorIs(t, s.PutWithContext(ctx, "k", bytes.NewReader([]byte("v"))), context.Canceled)
	_, err := s.GetWithContext(ctx, "k")
	assert.ErrorIs(t, err, context.Canceled)
	assert.ErrorIs(t, s.DeleteWithContext(ctx, "k"), context.Canceled)
	_, err = s.ListWithContext(ctx, "")
	assert.ErrorIs(t, err, context.Canceled)

	_, err = s.GetWithContext(context.Background(), "k")
	assert.True(t, dberrors.IsNotFound(err), "a canceled put wrote its object: %v", err)
}
