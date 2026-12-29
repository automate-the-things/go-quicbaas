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

package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// A stored record whose tenant field is missing, or names another tenant than
// its key, is not skipped by the name check: the enrolment is refused and
// neither the record nor any name reservation of the refused node is stored.
func TestRegisterFleetNode_RefusesWhenAStoredRecordsTenantFieldDisagrees(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		tenant any // nil removes the field
	}{
		{name: "tenant field missing", tenant: nil},
		{name: "tenant field names another tenant", tenant: "globex"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			kv := NewMemoryTaskKV()
			registry := NewFleetRegistry(kv, WithFleetControlPlaneNames(func() ([]string, error) {
				return []string{"control.example"}, nil
			}))
			ctx := context.Background()
			const storedID = "agent-acme-agent-node-1.example"
			require.NoError(t, registry.RegisterFleetNode(ctx,
				certAgent(storedID, "agent-node-1.example", "198.51.100.7:9091", "node-1.example")))

			key, err := fleetNodeKey("acme", storedID)
			require.NoError(t, err)
			raw, err := kv.Get(ctx, key)
			require.NoError(t, err)
			record := map[string]any{}
			require.NoError(t, json.Unmarshal(raw, &record))
			if tc.tenant == nil {
				delete(record, "tenant_id")
			} else {
				record["tenant_id"] = tc.tenant
			}
			raw, err = json.Marshal(record)
			require.NoError(t, err)
			require.NoError(t, kv.Put(ctx, key, raw))

			const refusedID = "agent-acme-agent-node-2.example"
			err = registry.RegisterFleetNode(ctx,
				certAgent(refusedID, "agent-node-2.example", "198.51.100.8:9091", "node-2.example"))
			require.Error(t, err)
			assert.True(t, errors.Is(err, fleetregistry.ErrFleetRegistryMarshal), "err = %v, want ErrFleetRegistryMarshal", err)

			_, getErr := registry.GetFleetNode(ctx, "acme", refusedID)
			assert.True(t, errors.Is(getErr, fleetregistry.ErrFleetNodeNotFound), "the refused node was registered: %v", getErr)
			for _, name := range []string{"agent-node-2.example", "node-2.example", "198.51.100.8"} {
				nameKey, keyErr := fleetNodeNameKey("acme", name)
				require.NoError(t, keyErr)
				holder, getErr := kv.Get(ctx, nameKey)
				if getErr != nil {
					require.True(t, qerrors.IsNotFound(getErr), "read the reservation of %q: %v", name, getErr)
				}
				assert.Empty(t, holder, "the refused node's name %q stayed reserved", name)
			}
		})
	}
}
