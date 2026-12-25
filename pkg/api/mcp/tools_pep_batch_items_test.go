//go:build mcp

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

package mcp

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// mixedBatchDenialError is the denial the mixed-batch authorizer returns.
type mixedBatchDenialError struct{ subject, action, resource string }

func (e *mixedBatchDenialError) Error() string {
	return "denied: " + e.subject + " " + e.action + " " + e.resource
}

// mixedBatchCall is one decision the mixed-batch authorizer was asked for.
type mixedBatchCall struct{ subject, tenant, action, resource string }

// mixedBatchAuthorizer records every decision and allows only alice reading
// a doc- resource.
type mixedBatchAuthorizer struct {
	mu    sync.Mutex
	calls []mixedBatchCall
}

func (a *mixedBatchAuthorizer) Authorize(_ context.Context, subject *iam.Subject, resource, action string) error {
	a.mu.Lock()
	a.calls = append(a.calls, mixedBatchCall{subject: subject.ID, tenant: subject.TenantID, action: action, resource: resource})
	a.mu.Unlock()
	if subject.ID == "alice" && action == "read" && strings.HasPrefix(resource, "doc-") {
		return nil
	}
	return &mixedBatchDenialError{subject: subject.ID, action: action, resource: resource}
}

// TestExecutePEPCheckBatch_MixedItems proves every check of a batch is
// decided with its own principal, action and resource, and answered in order.
func TestExecutePEPCheckBatch_MixedItems(t *testing.T) {
	const tenant = "t1"
	authz := &mixedBatchAuthorizer{}
	engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:        iam.NewMemoryStorage(),
		RBACAuthorizer: authz,
	})
	reg := &ToolRegistry{service: &pepMockService{engine: engine}, logger: newTestLogger(t)}

	check := func(principal, action, resource string) map[string]interface{} {
		return map[string]interface{}{"tenant_id": tenant, "principal": principal, "action": action, "resource": resource}
	}
	args := map[string]interface{}{"checks": []interface{}{
		check("alice", "read", "doc-1"),
		check("bob", "read", "doc-1"),
		check("alice", "delete", "doc-1"),
		check("alice", "read", "doc-2"),
	}}

	ctx := tenantctx.WithTenant(context.Background(), tenant)
	result, err := reg.executePEPCheckBatch(ctx, args)
	require.NoError(t, err)

	resultMap, ok := result.(map[string]interface{})
	require.True(t, ok)
	results, ok := resultMap["results"].([]interface{})
	require.True(t, ok)
	allowed := make([]interface{}, 0, len(results))
	for _, r := range results {
		entry, ok := r.(map[string]interface{})
		require.True(t, ok)
		allowed = append(allowed, entry["allowed"])
	}
	assert.Equal(t, []interface{}{true, false, false, true}, allowed)

	authz.mu.Lock()
	defer authz.mu.Unlock()
	assert.Equal(t, []mixedBatchCall{
		{subject: "alice", tenant: tenant, action: "read", resource: "doc-1"},
		{subject: "bob", tenant: tenant, action: "read", resource: "doc-1"},
		{subject: "alice", tenant: tenant, action: "delete", resource: "doc-1"},
		{subject: "alice", tenant: tenant, action: "read", resource: "doc-2"},
	}, authz.calls)
}
