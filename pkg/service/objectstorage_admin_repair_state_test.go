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

package service

import (
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
)

// TestRepairObject_StateIsRefusedBeforeAnyCopy: a repair of a replicated
// state, asked for by its tenant with the tenant's key or by the system
// scope with the tenant-qualified key, is refused as forbidden and leaves
// both copies as they were, even with a damaged replica named as the
// source; an ordinary object of the tenant is still repaired (#3734).
func TestRepairObject_StateIsRefusedBeforeAnyCopy(t *testing.T) {
	env := createRealCatalogRepairServices(t)
	stateKey := objectscope.StateKeyspace + "prod"
	state := objectscope.WithStateScope(callerOf("tenant-a"))
	_, err := env.svc.PutObject(state, &PutObjectRequest{Key: stateKey, Value: []byte("serial 7")})
	require.NoError(t, err)
	_, err = env.svc.ReplicateObject(state, &ReplicateObjectRequest{Key: stateKey, Targets: []string{"replica"}})
	require.NoError(t, err)
	entry, err := env.catalog.Get(callerOf(qrdbsdk.SystemTenantID), "tenant/tenant-a/"+stateKey)
	require.NoError(t, err)
	require.Len(t, entry.Replicas, 1)
	primaryRef, replicaRef := entry.PrimaryStore.ObjectRef, entry.Replicas[0].ObjectRef
	env.corruptReplica(replicaRef)

	for name, call := range map[string]struct {
		tenant string
		key    string
	}{
		"tenant key":           {tenant: "tenant-a", key: stateKey},
		"system-qualified key": {tenant: qrdbsdk.SystemTenantID, key: "tenant/tenant-a/" + stateKey},
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := env.admin.RepairObject(callerOf(call.tenant), &RepairObjectRequest{Key: call.key, SourceLocation: "replica"})
			require.Error(t, err)
			require.Nil(t, resp)
			require.True(t, IsForbidden(err), "a state repair error = %v, want forbidden", err)

			env.local.mu.RLock()
			primary := append([]byte(nil), env.local.objects[primaryRef]...)
			env.local.mu.RUnlock()
			require.Equal(t, []byte("serial 7"), primary, "the repair wrote over the state's primary copy")
			require.Equal(t, []byte("corrupt"), env.replicaBytes(replicaRef), "the repair wrote over the state's replica")
		})
	}

	ref := env.putAndReplicate(t, "tenant-a", "docs:a", "a's value")
	env.corruptReplica(ref)
	_, err = env.admin.RepairObject(callerOf("tenant-a"), &RepairObjectRequest{Key: "docs:a"})
	require.NoError(t, err)
	require.Equal(t, []byte("a's value"), env.replicaBytes(ref))
}
