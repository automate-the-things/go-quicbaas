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

//go:build integration

package helpers

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// ensureFixtureRoleForTest makes the fixture role call EnsureFixtureRole makes
// once it has logged in.
func ensureFixtureRoleForTest(ctx context.Context, baseURL string) (string, error) {
	return ensureTenantRoleRetrying(ctx, baseURL, roleTestTenant, roleTestBearer, fixtureRoleName, fixtureRolePermissions)
}

// TestEnsureFixtureRoleCreates covers the create: the role carries the id
// FixtureRoleID names and exactly the fixture permissions.
func TestEnsureFixtureRoleCreates(t *testing.T) {
	f := &fakeRoleServer{createStatus: http.StatusCreated}
	baseURL := startFakeRoleServer(t, f)

	roleID, err := ensureFixtureRoleForTest(context.Background(), baseURL)

	require.NoError(t, err)
	require.Equal(t, FixtureRoleID(roleTestTenant), roleID)
	require.Len(t, f.creates, 1)
	require.Equal(t, roleID, f.creates[0]["id"])
	require.ElementsMatch(t, fixtureRolePermissions, f.creates[0]["permissions"])
	require.Empty(t, f.lookups)
	require.Empty(t, f.stranger)
}

// TestEnsureFixtureRoleReusesExisting covers the second user of a tenant: the
// role exists, so its id is reused.
func TestEnsureFixtureRoleReusesExisting(t *testing.T) {
	f := &fakeRoleServer{
		createStatus: http.StatusConflict,
		lookupStatus: http.StatusOK,
		lookupBody:   roleJSON(t, roleTestTenant, fixtureRolePermissions),
	}
	baseURL := startFakeRoleServer(t, f)

	roleID, err := ensureFixtureRoleForTest(context.Background(), baseURL)

	require.NoError(t, err)
	require.Equal(t, FixtureRoleID(roleTestTenant), roleID)
	require.Equal(t, []string{roleTestTenant + "/" + roleID}, f.lookups)
}

// TestEnsureFixtureRoleRefused covers a create the role ceiling refuses: the
// 403 returns at once, with no role id.
func TestEnsureFixtureRoleRefused(t *testing.T) {
	f := &fakeRoleServer{createStatus: http.StatusForbidden}
	baseURL := startFakeRoleServer(t, f)

	roleID, err := ensureFixtureRoleForTest(context.Background(), baseURL)

	require.Empty(t, roleID, "a refused create must not return a usable role id")
	require.Equal(t, []int{http.StatusForbidden}, badStatuses(err))
	require.Len(t, f.creates, 1)
}

// TestEnsureFixtureRoleRetriesUnavailable covers a server that keeps answering
// 503: the create is sent again until ctx is done, then the 503 returns with
// no role id.
func TestEnsureFixtureRoleRetriesUnavailable(t *testing.T) {
	f := &fakeRoleServer{createStatus: http.StatusServiceUnavailable}
	baseURL := startFakeRoleServer(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()

	roleID, err := ensureFixtureRoleForTest(ctx, baseURL)

	require.Empty(t, roleID)
	require.Error(t, err)
	require.Greater(t, len(f.creates), 1, "a 503 must be retried")
}
