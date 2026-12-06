//go:build vector && qrdb_vector

package server

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cancellingVectorDeleter records each DeleteVectors call and cancels the
// context after its cancelAfter-th call.
type cancellingVectorDeleter struct {
	cancel      context.CancelCauseFunc
	cancelAfter int
	cause       error
	sizes       []int
}

func (d *cancellingVectorDeleter) DeleteVectors(_ context.Context, _ string, ids []uint64) error {
	d.sizes = append(d.sizes, len(ids))
	if len(d.sizes) == d.cancelAfter {
		d.cancel(d.cause)
	}
	return nil
}

// A stored chunk count is not trusted: cleanup of a huge range deletes in
// bounded batches and stops at the first cancellation check after cancel.
func TestQRDBRAGRemoveChunks_BatchesAndStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	cause := errors.New("cleanup cancelled")
	deleter := &cancellingVectorDeleter{cancel: cancel, cancelAfter: 2, cause: cause}

	err := qrdbRAGRemoveChunks(ctx, nil, deleter, "ns", "doc", 0, 1<<40)
	require.ErrorIs(t, err, cause)
	require.Len(t, deleter.sizes, 2)
	for _, n := range deleter.sizes {
		assert.LessOrEqual(t, n, 1000)
		assert.Positive(t, n)
	}
}
