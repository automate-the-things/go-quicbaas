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

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// captureUserCreate runs `iam user create` against the mock client with the
// given --auth-methods value and returns the request the client received.
func captureUserCreate(t *testing.T, authMethods []string) *iam.CreateUserRequest {
	t.Helper()
	mockClient, cleanup := setupIAMMock(t)
	t.Cleanup(cleanup)
	cleanupLog := testInitLogger(t)
	t.Cleanup(cleanupLog)

	origName, origTenant, origOutput := iamUserName, globalTenantID, iamOutputFormat
	origRoles, origRole, origMethods := iamUserRoles, iamUserRole, iamUserAuthMethods
	t.Cleanup(func() {
		iamUserName, globalTenantID, iamOutputFormat = origName, origTenant, origOutput
		iamUserRoles, iamUserRole, iamUserAuthMethods = origRoles, origRole, origMethods
	})

	var captured *iam.CreateUserRequest
	mockClient.userClient.CreateFunc = func(_ context.Context, tenantID string, req *iam.CreateUserRequest) (*iam.User, error) {
		captured = req
		return &iam.User{ID: "user_new", Email: req.Email, TenantID: tenantID}, nil
	}

	cmd := newIAMUserCreateCommand()
	iamUserName = "PIV User"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"
	iamUserRoles = []string{}
	iamUserRole = "role_test"
	iamUserAuthMethods = authMethods

	require.NoError(t, runIAMUserCreateCommand(cmd, []string{"piv@example.com"}))
	require.NotNil(t, captured, "the client must receive a create request")
	return captured
}

func TestIAMUserCreate_AuthMethodsPassedThrough(t *testing.T) {
	req := captureUserCreate(t, []string{"piv"})
	assert.Equal(t, []string{"piv"}, req.AuthMethods)
}

func TestIAMUserCreate_AuthMethodsDefaultEmpty(t *testing.T) {
	req := captureUserCreate(t, nil)
	assert.Empty(t, req.AuthMethods, "no --auth-methods leaves the SDK default in force")
}

func TestNewIAMUserCreateCommand_AuthMethodsFlag(t *testing.T) {
	cmd := newIAMUserCreateCommand()
	flag := cmd.Flags().Lookup("auth-methods")
	require.NotNil(t, flag, "iam user create must declare --auth-methods")
	assert.Equal(t, "[]", flag.DefValue)
}
