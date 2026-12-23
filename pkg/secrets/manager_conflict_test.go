package secrets

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// A stale expectation through the Manager is a conflict the caller lost, not
// an internal fault, and the chain still names ErrWriteConflict.
func TestManager_StaleStoreVersionIfCurrentIsAConflict(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	m, err := NewManager(&ManagerOptions{Backend: b, AtRestEncrypted: true})
	require.NoError(t, err)

	require.NoError(t, m.Store(ctx, "app/s", map[string][]byte{"k": []byte("v1")}, nil))
	stale := readCurrent(t, b, "app/s", 1)
	require.NoError(t, m.Store(ctx, "app/s", map[string][]byte{"k": []byte("v2")}, nil))

	_, err = m.StoreVersionIfCurrent(ctx, "app/s", stale, stale.Data, nil)
	require.Error(t, err)
	require.True(t, stderrors.Is(err, ErrWriteConflict), "the chain lost ErrWriteConflict: %v", err)
	var qb *errors.QBError
	require.True(t, stderrors.As(err, &qb))
	require.Equal(t, errors.ErrConflict, qb.Code)
}
