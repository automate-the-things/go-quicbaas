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

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// plainBackend is a real memory backend seen only through Backend, so it
// offers neither versioned writes nor pruning.
type plainBackend struct {
	Backend
}

func requireQBCode(t *testing.T, err error, code errors.ErrorCode) {
	t.Helper()
	var qb *errors.QBError
	require.True(t, stderrors.As(err, &qb), "not a QBError: %v", err)
	require.Equal(t, code, qb.Code, "error: %v", err)
}

func newPruneTestManager(t *testing.T, b Backend) *Manager {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	m, err := NewManager(&ManagerOptions{Backend: b, Logger: logger.NewAdapter(log), AtRestEncrypted: true})
	require.NoError(t, err)
	return m
}

// TestManager_PruneRefusesABackendThatCannotPrune proves both prunes refuse
// with ErrPruneUnsupported on a backend without the capability, and a
// conditional write refuses with ErrConditionalWriteUnsupported.
func TestManager_PruneRefusesABackendThatCannotPrune(t *testing.T) {
	ctx := context.Background()
	m := newPruneTestManager(t, plainBackend{NewMemoryBackend()})

	_, err := m.PruneVersions(ctx, "app/s", 1)
	require.ErrorIs(t, err, ErrPruneUnsupported)
	requireQBCode(t, err, errors.ErrInternal)

	_, err = m.PruneVersionsIfCurrent(ctx, "app/s", ReadVersion{Version: 1}, 1)
	require.ErrorIs(t, err, ErrPruneUnsupported)
	requireQBCode(t, err, errors.ErrInternal)

	_, err = m.StoreVersionIfCurrent(ctx, "app/s", ReadVersion{Version: 1}, map[string][]byte{"k": []byte("v")}, nil)
	require.ErrorIs(t, err, ErrConditionalWriteUnsupported)
	requireQBCode(t, err, errors.ErrInternal)
}

// TestManager_PruneVersionsMapsErrors proves Manager.PruneVersions prunes the
// history and maps a missing secret to not-found and bad arguments to invalid
// input, on every pruning backend.
func TestManager_PruneVersionsMapsErrors(t *testing.T) {
	ctx := context.Background()
	for name, b := range pruneBackends(t) {
		t.Run(name, func(t *testing.T) {
			m := newPruneTestManager(t, b)
			for _, v := range []string{"v1", "v2", "v3"} {
				require.NoError(t, m.Store(ctx, "app/s", map[string][]byte{"k": []byte(v)}, nil))
			}
			removed, err := m.PruneVersions(ctx, "app/s", 1)
			require.NoError(t, err)
			require.Equal(t, 2, removed)
			_, _, err = b.GetVersion(ctx, "app/s", 1)
			require.Error(t, err, "a pruned version must not read back")

			_, err = m.PruneVersions(ctx, "app/missing", 1)
			requireQBCode(t, err, errors.ErrNotFound)
			_, err = m.PruneVersions(ctx, "", 1)
			requireQBCode(t, err, errors.ErrInvalidInput)
			_, err = m.PruneVersions(ctx, "app/s", 0)
			requireQBCode(t, err, errors.ErrInvalidInput)
		})
	}
}

// TestManager_PruneVersionsIfCurrentMapsErrors proves the conditional prune
// prunes while the expected record is current, refuses a stale expectation as
// a conflict that removes nothing, and maps a missing secret and bad
// arguments.
func TestManager_PruneVersionsIfCurrentMapsErrors(t *testing.T) {
	ctx := context.Background()
	for name, b := range pruneBackends(t) {
		if _, ok := b.(ConditionalVersionPruner); !ok {
			continue
		}
		t.Run(name, func(t *testing.T) {
			m := newPruneTestManager(t, b)
			for _, v := range []string{"v1", "v2"} {
				require.NoError(t, m.Store(ctx, "app/s", map[string][]byte{"k": []byte(v)}, nil))
			}
			stale := readCurrent(t, b, "app/s", 2)
			require.NoError(t, m.Store(ctx, "app/s", map[string][]byte{"k": []byte("v3")}, nil))

			_, err := m.PruneVersionsIfCurrent(ctx, "app/s", stale, 1)
			require.ErrorIs(t, err, ErrWriteConflict)
			requireQBCode(t, err, errors.ErrConflict)
			_, _, err = b.GetVersion(ctx, "app/s", 1)
			require.NoError(t, err, "a refused prune removes nothing")

			current := readCurrent(t, b, "app/s", 3)
			removed, err := m.PruneVersionsIfCurrent(ctx, "app/s", current, 1)
			require.NoError(t, err)
			require.Equal(t, 2, removed)

			// A missing secret is refused: not-found, or a conflict on a
			// backend that reads it as a moved record (the interface allows both).
			removed, err = m.PruneVersionsIfCurrent(ctx, "app/missing", ReadVersion{Version: 1}, 1)
			require.Zero(t, removed)
			if stderrors.Is(err, ErrSecretNotFound) {
				requireQBCode(t, err, errors.ErrNotFound)
			} else {
				require.ErrorIs(t, err, ErrWriteConflict)
				requireQBCode(t, err, errors.ErrConflict)
			}
			_, err = m.PruneVersionsIfCurrent(ctx, "", current, 1)
			requireQBCode(t, err, errors.ErrInvalidInput)
			_, err = m.PruneVersionsIfCurrent(ctx, "app/s", current, 0)
			requireQBCode(t, err, errors.ErrInvalidInput)
		})
	}
}
