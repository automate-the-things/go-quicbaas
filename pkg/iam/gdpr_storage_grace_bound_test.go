package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// Both deletion stores refuse a grace period outside 0..MaxGracePeriodDays
// with a GracePeriodOutOfRangeError under ErrValidation, and accept the
// bounds themselves.
func TestDeletionStorage_CreateDeletionRequest_GracePeriodBound(t *testing.T) {
	stores := map[string]func() DeletionStorage{
		"memory": func() DeletionStorage { return NewMemoryDeletionStorage() },
		"backend": func() DeletionStorage {
			kv := newRoutingTestKV()
			kv.barrierTenant("acme")
			return NewBackendDeletionStorage(kv, nil)
		},
	}
	for name, newStore := range stores {
		t.Run(name, func(t *testing.T) {
			for _, days := range []int{-1, MaxGracePeriodDays + 1} {
				store := newStore()
				req, err := store.CreateDeletionRequest(context.Background(), CreateDeletionRequestOptions{
					UserID:          30001,
					TenantID:        "acme",
					RequestedBy:     30040,
					GracePeriodDays: days,
				})
				require.Error(t, err, "days=%d", days)
				assert.Nil(t, req)
				assert.Equal(t, dberrors.ErrValidation, dberrors.Code(err))
				var rangeErr *GracePeriodOutOfRangeError
				require.ErrorAs(t, err, &rangeErr)
				assert.Equal(t, days, rangeErr.Days)
				assert.Equal(t, MaxGracePeriodDays, rangeErr.Max)
			}
			for _, days := range []int{0, MaxGracePeriodDays} {
				store := newStore()
				req, err := store.CreateDeletionRequest(context.Background(), CreateDeletionRequestOptions{
					UserID:          30001,
					TenantID:        "acme",
					RequestedBy:     30040,
					GracePeriodDays: days,
				})
				require.NoError(t, err, "days=%d", days)
				assert.Equal(t, DeletionStatusPending, req.Status)
			}
		})
	}
}
