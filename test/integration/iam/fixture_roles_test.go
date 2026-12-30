//go:build integration
// +build integration

package iam_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// fixtureRoleID creates tenantID's fixture role when it is missing and returns
// its id (helpers.EnsureFixtureRole). It is the role a fixture user is created
// holding when the test does not exercise a role of its own: user create
// refuses a user with no role. The tenant must exist.
func fixtureRoleID(t *testing.T, tenantID string) string {
	t.Helper()
	roleID, err := helpers.EnsureFixtureRole(context.Background(), getRESTEndpoint(), tenantID)
	require.NoError(t, err, "create the fixture role of tenant %s", tenantID)
	return roleID
}

// fixtureRoles is the roles field of a fixture user create body.
func fixtureRoles(t *testing.T, tenantID string) []string {
	t.Helper()
	return []string{fixtureRoleID(t, tenantID)}
}
