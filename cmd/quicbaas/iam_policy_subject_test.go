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

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// runPolicyTestWithSubject runs `iam policy test` with the subject JSON for
// tenant_test and returns the request the command sent, or nil when it sent
// none.
func runPolicyTestWithSubject(t *testing.T, subject string) (*iam.SimulateRequest, error) {
	t.Helper()
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	var sent *iam.SimulateRequest
	mockClient.policyClient.SimulateFunc = func(_ context.Context, tenantID string, req *iam.SimulateRequest) (*iam.SimulateResponse, error) {
		assert.Equal(t, "tenant_test", tenantID)
		sent = req
		return &iam.SimulateResponse{Allowed: true}, nil
	}

	cmd := newIAMPolicyTestCommand()
	globalTenantID = "tenant_test"
	iamPolicySubject = subject
	iamPolicyAction = "read"
	iamPolicyResource = "keys/foo"
	iamOutputFormat = "table"

	err := runIAMPolicyTestCommand(cmd, []string{})
	return sent, err
}

func TestIAMPolicyTest_SendsWholeSubject(t *testing.T) {
	sent, err := runPolicyTestWithSubject(t, `{
		"id": "user1",
		"tenant_id": "tenant_test",
		"roles": ["developer", "auditor"],
		"groups": ["engineering", "on-call"],
		"attributes": {"department": "payments"}
	}`)
	require.NoError(t, err)
	require.NotNil(t, sent)
	assert.Equal(t, iam.Subject{
		ID:         "user1",
		TenantID:   "tenant_test",
		Roles:      []string{"developer", "auditor"},
		Groups:     []string{"engineering", "on-call"},
		Attributes: map[string]interface{}{"department": "payments"},
	}, sent.Subject)
	assert.Equal(t, "read", sent.Action)
	assert.Equal(t, "keys/foo", sent.Resource)
}

// A subject with an id is an authenticated one, so stating it changes nothing.
func TestIAMPolicyTest_AuthenticatedSubject(t *testing.T) {
	sent, err := runPolicyTestWithSubject(t, `{"id":"user1","authenticated":true}`)
	require.NoError(t, err)
	require.NotNil(t, sent)
	assert.Equal(t, iam.Subject{ID: "user1"}, sent.Subject)
}

// A key or value the decision request cannot carry is an error that names the
// key, and no decision is asked for.
func TestIAMPolicyTest_RefusesWhatTheRequestCannotCarry(t *testing.T) {
	cases := map[string]struct {
		subject string
		wantKey string
	}{
		"unknown key":             {`{"id":"user1","department":"payments"}`, "department"},
		"type":                    {`{"id":"user1","type":"service"}`, "type"},
		"key in another case":     {`{"id":"user1","Groups":["engineering"]}`, "Groups"},
		"unauthenticated":         {`{"id":"user1","authenticated":false}`, "authenticated"},
		"authenticated is null":   {`{"id":"user1","authenticated":null}`, "authenticated"},
		"id is a number":          {`{"id":7}`, "id"},
		"roles is a string":       {`{"id":"user1","roles":"admin"}`, "roles"},
		"role is a number":        {`{"id":"user1","roles":["admin",7]}`, "roles"},
		"group is a number":       {`{"id":"user1","groups":[7]}`, "groups"},
		"tenant of another":       {`{"id":"user1","tenant_id":"tenant_other"}`, "tenant_id"},
		"attributes is a list":    {`{"id":"user1","attributes":["a"]}`, "attributes"},
		"attribute is a number":   {`{"id":"user1","attributes":{"level":5}}`, "level"},
		"attribute is an object":  {`{"id":"user1","attributes":{"site":{"a":"b"}}}`, "site"},
		"attribute is null":       {`{"id":"user1","attributes":{"site":null}}`, "site"},
		"null among the roles":    {`{"id":"user1","roles":[null]}`, "roles"},
		"null in place of groups": {`{"id":"user1","groups":null}`, "groups"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			sent, err := runPolicyTestWithSubject(t, tc.subject)
			require.Error(t, err)
			assert.Contains(t, err.Error(), `"`+tc.wantKey+`"`)
			assert.Nil(t, sent, "a decision was asked for")
		})
	}
}
