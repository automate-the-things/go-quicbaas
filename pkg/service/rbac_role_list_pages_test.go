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

package service

import (
	"context"
	stderrors "errors"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestRoleStore_ListRoles_CollectsEveryPage lists tenants whose roles end
// before, on and after a page boundary of the store.
func TestRoleStore_ListRoles_CollectsEveryPage(t *testing.T) {
	for _, count := range []int{0, 1, 99, 100, 101, 200, 250} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			svc, ctx, _ := newPagedRoleStoreService(t, "tenant-paged", count)

			resp, err := svc.ListAuthRoles(ctx, &AuthListRolesRequest{})
			require.NoError(t, err)
			require.Equal(t, uint64(count), resp.TotalCount)
			require.Len(t, resp.Roles, count)
			for i, role := range resp.Roles {
				require.Equal(t, roleName(i), role.RoleName)
			}
		})
	}
}

// TestRoleStore_ListRoles_WindowIsOnePage asks for a window: it is answered
// with that window alone.
func TestRoleStore_ListRoles_WindowIsOnePage(t *testing.T) {
	svc, ctx, _ := newPagedRoleStoreService(t, "tenant-paged", 250)

	resp, err := svc.ListAuthRoles(ctx, &AuthListRolesRequest{Limit: 2, Offset: 120})
	require.NoError(t, err)
	require.Len(t, resp.Roles, 2)
	require.Equal(t, roleName(120), resp.Roles[0].RoleName)
	require.Equal(t, roleName(121), resp.Roles[1].RoleName)
}

// scriptedRoleStorage answers every list through list.
type scriptedRoleStorage struct {
	iam.RoleStorage
	list func(opts iam.ListOptions) ([]*iam.Role, error)
}

func (s *scriptedRoleStorage) ListRoles(_ context.Context, _ string, opts iam.ListOptions) ([]*iam.Role, error) {
	return s.list(opts)
}

// rolePage returns count roles, the first of them roleName(from).
func rolePage(from, count int) []*iam.Role {
	page := make([]*iam.Role, 0, count)
	for i := from; i < from+count; i++ {
		page = append(page, &iam.Role{ID: roleName(i), Name: roleName(i), TenantID: "tenant-paged"})
	}
	return page
}

func newScriptedRoleService(t *testing.T, list func(opts iam.ListOptions) ([]*iam.Role, error)) (QuicBaaS, context.Context) {
	t.Helper()
	storage := iam.NewMemoryStorage()
	return newRoleStoreTestServiceWithStore(t, "tenant-paged", iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: storage,
		RoleStorage: &scriptedRoleStorage{RoleStorage: storage, list: list},
	}))
}

// TestRoleStore_ListRoles_StopsWhenNothingIsNew covers a store that answers
// every offset with the same full page: the list ends and names each role once.
func TestRoleStore_ListRoles_StopsWhenNothingIsNew(t *testing.T) {
	svc, ctx := newScriptedRoleService(t, func(iam.ListOptions) ([]*iam.Role, error) {
		return rolePage(0, qrdbDefaultPageSize), nil
	})
	type answer struct {
		resp *AuthListRolesResponse
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		resp, err := svc.ListAuthRoles(ctx, &AuthListRolesRequest{})
		done <- answer{resp, err}
	}()
	select {
	case got := <-done:
		require.NoError(t, got.err)
		require.Len(t, got.resp.Roles, qrdbDefaultPageSize)
		require.Equal(t, uint64(qrdbDefaultPageSize), got.resp.TotalCount)
	case <-time.After(30 * time.Second):
		t.Fatal("the list did not end")
	}
}

// TestRoleStore_ListRoles_ShiftedPageNamesARoleOnce covers a role created
// between two reads, which moves the last role of a page onto the next one.
func TestRoleStore_ListRoles_ShiftedPageNamesARoleOnce(t *testing.T) {
	svc, ctx := newScriptedRoleService(t, func(opts iam.ListOptions) ([]*iam.Role, error) {
		if opts.Offset == 0 {
			return rolePage(0, qrdbDefaultPageSize), nil
		}
		return rolePage(opts.Offset-1, 10), nil
	})
	resp, err := svc.ListAuthRoles(ctx, &AuthListRolesRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Roles, qrdbDefaultPageSize+9)
	require.Equal(t, uint64(qrdbDefaultPageSize+9), resp.TotalCount)
}

// TestRoleStore_ListRoles_LaterPageFails proves a page that cannot be read
// fails the list instead of shortening it.
func TestRoleStore_ListRoles_LaterPageFails(t *testing.T) {
	cause := stderrors.New("page lost")
	svc, ctx := newScriptedRoleService(t, func(opts iam.ListOptions) ([]*iam.Role, error) {
		if opts.Offset == 0 {
			return rolePage(0, qrdbDefaultPageSize), nil
		}
		return nil, cause
	})
	resp, err := svc.ListAuthRoles(ctx, &AuthListRolesRequest{})
	require.ErrorIs(t, err, cause)
	require.True(t, dberrors.Is(err, dberrors.ErrInternal), "want an internal error, got %v", err)
	require.Nil(t, resp)
}
