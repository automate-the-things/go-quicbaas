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

package secrets

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// Every versioned write takes the per-path write lock from the configured
// Locker, under its own key and the write lease, and releases it
// (go-quicbaas#3439).
func TestManager_StoreVersion_TakesWriteLock(t *testing.T) {
	t.Parallel()
	locker := &fakeLocker{}
	m := newManagerWithLocker(t, locker)

	v, err := m.StoreVersion(context.Background(), "app/db", map[string][]byte{"data": []byte("one")}, nil)
	require.NoError(t, err)
	require.Equal(t, 1, v)
	require.Equal(t, 1, locker.lockCalls)
	require.Equal(t, 1, locker.unlockCalls)
	require.Equal(t, "secrets/write/app/db", locker.lastOpts.Key)
	require.Equal(t, writeLockTTL, locker.lastOpts.TTL)
}

// A Locker that fails fails the write with Unavailable and stores nothing:
// a versioned write never lands unserialized (go-quicbaas#3439).
func TestManager_StoreVersion_LockerDownIsUnavailable(t *testing.T) {
	t.Parallel()
	locker := &fakeLocker{lockErr: stderrors.New("locker down")}
	m := newManagerWithLocker(t, locker)

	_, err := m.StoreVersion(context.Background(), "app/db", map[string][]byte{"data": []byte("one")}, nil)
	var qbErr *qberrors.QBError
	require.True(t, stderrors.As(err, &qbErr), "StoreVersion with the locker down = %v, want a QBError", err)
	require.Equal(t, qberrors.ErrUnavailable, qbErr.Code)
	require.Equal(t, 0, locker.unlockCalls)

	_, _, err = m.Get(context.Background(), "app/db")
	require.Error(t, err, "the write must not have landed")
}
