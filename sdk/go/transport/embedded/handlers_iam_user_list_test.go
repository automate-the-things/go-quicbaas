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

package embedded

import (
	"context"
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// seedUsers creates n active users u000..u(n-1) in tenant.
func seedUsers(t *testing.T, store *iam.IdentityStore, tenant string, n int) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < n; i++ {
		_, err := store.CreateUser(ctx, tenant, iam.CreateUserOptions{
			Email:     fmt.Sprintf("u%03d@acme.test", i),
			Username:  fmt.Sprintf("u%03d", i),
			Name:      "U",
			Lifecycle: iam.LifecycleActive,
		})
		require.NoError(t, err)
	}
}

func TestEmbeddedIAMUser_ListPagesAllUsers(t *testing.T) {
	client, store := newUserClient(t)
	seedUsers(t, store, "t-1", 120)
	ctx := context.Background()

	seen := map[string]bool{}
	tok := ""
	done := false
	for call := 0; call < 10; call++ {
		resp, err := client.List(ctx, "t-1", &iamsdk.ListUsersRequest{PageSize: 50, PageToken: tok})
		require.NoError(t, err)
		require.LessOrEqual(t, len(resp.Users), 50, "a page holds at most PageSize users")
		if call == 0 {
			require.Equal(t, 50, len(resp.Users), "the first page is full")
			require.NotEmpty(t, resp.Pagination.NextPageToken, "the first page carries a next-page token")
		}
		for _, u := range resp.Users {
			require.False(t, seen[u.ID], "user %s returned twice", u.ID)
			seen[u.ID] = true
		}
		tok = resp.Pagination.NextPageToken
		if tok == "" {
			done = true
			break
		}
	}
	require.True(t, done, "the walk must end with an empty next-page token")
	assert.Len(t, seen, 120)
}

func TestEmbeddedIAMUser_ListDefaultPageSize(t *testing.T) {
	client, store := newUserClient(t)
	seedUsers(t, store, "t-1", 120)
	ctx := context.Background()

	first, err := client.List(ctx, "t-1", &iamsdk.ListUsersRequest{})
	require.NoError(t, err)
	require.Equal(t, 100, len(first.Users))
	require.NotEmpty(t, first.Pagination.NextPageToken)

	second, err := client.List(ctx, "t-1", &iamsdk.ListUsersRequest{PageToken: first.Pagination.NextPageToken})
	require.NoError(t, err)
	assert.Equal(t, 20, len(second.Users))
	assert.Empty(t, second.Pagination.NextPageToken)
}

func TestEmbeddedIAMUser_ListClampsHugePageSize(t *testing.T) {
	client, store := newUserClient(t)
	seedUsers(t, store, "t-1", 3)
	ctx := context.Background()

	var resp *iamsdk.ListUsersResponse
	require.NotPanics(t, func() {
		var err error
		resp, err = client.List(ctx, "t-1", &iamsdk.ListUsersRequest{PageSize: math.MaxInt, PageToken: "1"})
		require.NoError(t, err)
	})
	assert.Len(t, resp.Users, 2, "the users after offset 1 are returned")
	assert.Equal(t, 1000, resp.Pagination.PageSize, "the page size is clamped to the maximum")
	assert.Empty(t, resp.Pagination.NextPageToken)
}

func TestEmbeddedIAMUser_ListRefusesBadPageToken(t *testing.T) {
	client, store := newUserClient(t)
	seedUsers(t, store, "t-1", 3)
	ctx := context.Background()

	for _, tok := range []string{"bogus", "-1"} {
		_, err := client.List(ctx, "t-1", &iamsdk.ListUsersRequest{PageToken: tok})
		require.Error(t, err, "page token %q must be refused", tok)
		assert.Contains(t, err.Error(), "INVALID_INPUT", "page token %q", tok)
	}
}

func TestEmbeddedIAMUser_GetByEmailBeyondFirstListPage(t *testing.T) {
	client, store := newUserClient(t)
	seedUsers(t, store, "t-1", 120)
	ctx := context.Background()
	_, err := store.CreateUser(ctx, "t-2", iam.CreateUserOptions{
		Email:     "other@acme.test",
		Username:  "other",
		Name:      "Other",
		Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)

	got, err := client.GetByEmail(ctx, "t-1", "u119@acme.test")
	require.NoError(t, err)
	assert.Equal(t, "u119@acme.test", got.Email)

	_, err = client.GetByEmail(ctx, "t-1", "other@acme.test")
	assert.Error(t, err, "another tenant's user must not resolve")
	_, err = client.GetByEmail(ctx, "t-1", "nobody@acme.test")
	assert.Error(t, err, "an unknown email must not resolve")
}
