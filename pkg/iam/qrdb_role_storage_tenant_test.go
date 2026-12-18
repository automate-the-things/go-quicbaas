//go:build !integration

package iam

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// An empty tenant is never read as the system tenant: a role call that
// names no tenant is refused with a typed error before go-qrdb is asked.
func TestRoleTenantContext_RefusesAnEmptyTenant(t *testing.T) {
	_, err := roleTenantContext(context.Background(), "")
	var empty *EmptyRoleTenantError
	require.True(t, errors.As(err, &empty), "want *EmptyRoleTenantError, got %v", err)
}

func TestRoleTenantContext_BindsANamedTenant(t *testing.T) {
	ctx, err := roleTenantContext(context.Background(), "tenant-a")
	require.NoError(t, err)
	require.NotNil(t, ctx)
}
