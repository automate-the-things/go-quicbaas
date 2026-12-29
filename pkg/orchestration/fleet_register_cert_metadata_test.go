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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// A registration stores none of the cert_ metadata keys a caller sends; those
// belong to the enrolling certificate. The caller's other keys are kept.
func TestRegisterFleetNode_StoresNoCallerCertMetadata(t *testing.T) {
	t.Parallel()
	impl := newTestService(t)
	registry := fleetregistry.NewInMemoryFleetRegistry()
	impl.SetFleetRegistry(registry)
	ctx := context.Background()

	resp, err := impl.RegisterFleetNode(ctx, &fleetregistry.RegisterFleetNodeRequest{
		TenantID: "tenant-1", Name: "n", Host: "n:1", NodeType: "agent-runtime",
		Metadata: map[string]string{
			fleetregistry.FleetNodePrincipalMetadataKey: "agent-forged",
			"cert_fingerprint":                          "forged",
			"zone":                                      "a",
		},
	})
	require.NoError(t, err)

	stored, err := registry.GetFleetNode(ctx, "tenant-1", resp.Node.ID)
	require.NoError(t, err)
	for _, meta := range []map[string]string{resp.Node.Metadata, stored.Metadata} {
		for k := range meta {
			require.False(t, strings.HasPrefix(k, "cert_"), "stored caller key %q", k)
		}
		require.Equal(t, "a", meta["zone"])
	}
}
