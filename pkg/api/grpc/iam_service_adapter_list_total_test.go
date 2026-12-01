package grpc

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// listTotalCase is one paged call against a listing of `want` items: the
// page it returns has `pageLen` items and the total is always `want`.
type listTotalCase struct {
	limit, offset, pageLen int
}

// assertListTotals runs the three-call pattern (first page, last partial
// page, past the end) against list and checks the total never changes.
func assertListTotals(t *testing.T, want int, list func(limit, offset int) (int, int, error)) {
	t.Helper()
	cases := []listTotalCase{
		{limit: 3, offset: 0, pageLen: 3},
		{limit: 3, offset: want - 1, pageLen: 1},
		{limit: 3, offset: want + 3, pageLen: 0},
	}
	for _, c := range cases {
		n, total, err := list(c.limit, c.offset)
		require.NoError(t, err, "limit=%d offset=%d", c.limit, c.offset)
		assert.Equal(t, c.pageLen, n, "page length at limit=%d offset=%d", c.limit, c.offset)
		assert.Equal(t, want, total, "total at limit=%d offset=%d", c.limit, c.offset)
	}
}

func TestAdapter91_ListTotal_Users(t *testing.T) {
	ctx := context.Background()
	a := createTestIAMAdapter91(t)
	for i := 0; i < 7; i++ {
		_, _, _, err := a.CreateUser(ctx, &iam.User{
			TenantID: "tenant-1",
			Email:    fmt.Sprintf("total%d@example.com", i),
			Name:     fmt.Sprintf("Total %d", i),
		}, 0)
		require.NoError(t, err)
	}

	assertListTotals(t, 7, func(limit, offset int) (int, int, error) {
		users, total, err := a.ListUsers(ctx, "tenant-1", limit, offset, nil)
		return len(users), total, err
	})
}

func TestAdapter91_ListTotal_Roles(t *testing.T) {
	ctx := context.Background()
	a := createTestIAMAdapter91(t)
	seeded, _, err := a.ListRoles(ctx, "tenant-1", 1000, 0)
	require.NoError(t, err)
	for i := 0; i < 7; i++ {
		_, err := a.identityStore.CreateRole(ctx, "tenant-1", iam.CreateRoleOptions{
			ID:   fmt.Sprintf("total-role-%d", i),
			Name: fmt.Sprintf("Total Role %d", i),
		})
		require.NoError(t, err)
	}

	assertListTotals(t, len(seeded)+7, func(limit, offset int) (int, int, error) {
		roles, total, err := a.ListRoles(ctx, "tenant-1", limit, offset)
		return len(roles), total, err
	})
}

func TestAdapter91_ListTotal_Apps(t *testing.T) {
	ctx := context.Background()
	a := createTestIAMAdapter91(t)
	for i := 0; i < 7; i++ {
		_, err := a.RegisterApp(ctx, &iam.Application{
			TenantID: "tenant-1", Name: fmt.Sprintf("TotalApp%d", i),
			RedirectURIs: []string{"http://localhost/callback"},
			GrantTypes:   []string{"authorization_code"}, ResponseTypes: []string{"code"},
		})
		require.NoError(t, err)
	}

	assertListTotals(t, 7, func(limit, offset int) (int, int, error) {
		apps, total, err := a.ListApps(ctx, "tenant-1", limit, offset)
		return len(apps), total, err
	})
}

func TestAdapter91_ListTotal_Policies(t *testing.T) {
	ctx := context.Background()
	a := createTestIAMAdapter91(t)
	for i := 0; i < 7; i++ {
		_, err := a.CreatePolicy(ctx, makeTestPolicy91(fmt.Sprintf("total-policy-%d", i), "tenant-1"))
		require.NoError(t, err)
	}

	assertListTotals(t, 7, func(limit, offset int) (int, int, error) {
		policies, total, err := a.ListPolicies(ctx, "tenant-1", limit, offset)
		return len(policies), total, err
	})
}

func TestAdapter91_ListTotal_Tenants(t *testing.T) {
	ctx := context.Background()
	all := make([]*iam.Tenant, 7)
	for i := range all {
		all[i] = &iam.Tenant{ID: fmt.Sprintf("t%d", i), Name: fmt.Sprintf("Tenant %d", i)}
	}
	mgr := &adapter91MockTenantManager{
		listTenantsFunc: func(_ context.Context, opts iam.ListOptions) ([]*iam.Tenant, error) {
			return sliceWindow(all, opts.Limit, opts.Offset), nil
		},
	}
	a := NewIAMServiceAdapter(mgr, nil, nil, nil, nil, nil)

	tenants, total, err := a.ListTenants(ctx, 3, 3)
	require.NoError(t, err)
	assert.Len(t, tenants, 3)
	assert.Equal(t, 7, total)

	assertListTotals(t, 7, func(limit, offset int) (int, int, error) {
		tenants, total, err := a.ListTenants(ctx, limit, offset)
		return len(tenants), total, err
	})
}

// sliceWindow returns items[offset:offset+limit], clamped to the slice.
func sliceWindow[T any](items []T, limit, offset int) []T {
	if offset >= len(items) {
		return nil
	}
	end := len(items)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return items[offset:end]
}

func TestCountListing(t *testing.T) {
	fakeFetch := func(n int, calls *int) func(limit, offset int) (int, error) {
		return func(limit, offset int) (int, error) {
			*calls++
			return len(sliceWindow(make([]struct{}, n), limit, offset)), nil
		}
	}

	for _, n := range []int{1203, 1000, 0} {
		t.Run(fmt.Sprintf("items=%d", n), func(t *testing.T) {
			calls := 0
			total, err := countListing(500, fakeFetch(n, &calls))
			require.NoError(t, err)
			assert.Equal(t, n, total)
			assert.Equal(t, n/500+1, calls)
		})
	}

	t.Run("fetch error", func(t *testing.T) {
		errFetch := errors.New("fetch failed")
		calls := 0
		total, err := countListing(500, func(limit, offset int) (int, error) {
			calls++
			if offset > 0 {
				return 0, errFetch
			}
			return limit, nil
		})
		require.ErrorIs(t, err, errFetch)
		assert.Equal(t, 0, total)
		assert.Equal(t, 2, calls)
	})
}
