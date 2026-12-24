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

//go:build integration

package iam_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	grpctransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/grpc"
	quictransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/quic"
	resttransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
	unixtransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/unix"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestPEPBatchCheck_MixedItems_AllProtocols sends one PEP batch whose items
// differ in subject, action and resource through the SDK on every network
// transport, and proves each item is decided as itself: an item never takes
// the subject or action of another item (#2745).
func TestPEPBatchCheck_MixedItems_AllProtocols(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()
	admin := cluster.asSystemAdmin()

	tenantID := setupTenantForTests(t, admin)
	defer deleteTenantUnlessShared(admin, tenantID)
	resolver := cluster.asResolver(t, tenantID)

	policy := map[string]interface{}{
		"apiVersion": "abac.quicbaas.io/v1",
		"kind":       "Policy",
		"metadata": map[string]interface{}{
			"name":   "batch-mixed-policy",
			"tenant": tenantID,
		},
		"spec": map[string]interface{}{
			"subjects": map[string]interface{}{
				"users": []string{"batch-reader"},
			},
			"rules": []map[string]interface{}{
				{
					"name":      "allow-read",
					"effect":    "allow",
					"actions":   []string{"read"},
					"resources": []string{"allowed/**"},
				},
			},
		},
	}
	var created iam.Policy
	require.NoError(t, admin.inTenant(t, tenantID).postJSON(fmt.Sprintf("/api/v1/tenants/%s/policies", tenantID), policy, &created))

	bearer, err := resolver.bearer(context.Background())
	require.NoError(t, err, "resolver bearer")

	item := func(subjectID, action, resource string) iamsdk.CheckRequest {
		return iamsdk.CheckRequest{
			TenantID: tenantID,
			Subject:  iamsdk.CheckSubject{ID: subjectID, TenantID: tenantID},
			Action:   action,
			Resource: resource,
		}
	}
	requests := []iamsdk.CheckRequest{
		item("batch-reader", "read", "allowed/a"),
		item("batch-other", "read", "allowed/a"),
		item("batch-reader", "write", "allowed/a"),
		item("batch-reader", "read", "allowed/b"),
	}
	want := []bool{true, false, false, true}

	newTransport := func(t *testing.T, build func(*transport.Config) (transport.Transport, error), address string, quic bool) transport.Transport {
		t.Helper()
		require.NotEmpty(t, address, "endpoint is not configured")
		tlsCfg, err := helpers.IntegrationTLSConfig()
		require.NoError(t, err, "integration TLS config")
		if quic {
			tlsCfg = helpers.QUICTLSConfig(tlsCfg)
		}
		tr, err := build(&transport.Config{
			Address:   address,
			Timeout:   30 * time.Second,
			TLSConfig: tlsCfg,
			AuthToken: bearer,
		})
		require.NoError(t, err, "transport")
		t.Cleanup(func() { _ = tr.Close() })
		return tr
	}

	cases := []struct {
		name    string
		address string
		quic    bool
		build   func(*transport.Config) (transport.Transport, error)
	}{
		{"REST", cluster.httpEndpoint, false, func(c *transport.Config) (transport.Transport, error) { return resttransport.New(c) }},
		{"QUIC", cluster.quicEndpoint, true, func(c *transport.Config) (transport.Transport, error) { return quictransport.New(c) }},
		{"gRPC", cluster.grpcEndpoint, false, func(c *transport.Config) (transport.Transport, error) { return grpctransport.New(c) }},
		{"Unix", cluster.unixSocket, false, func(c *transport.Config) (transport.Transport, error) { return unixtransport.New(c) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pep := iamsdk.NewPEPClient(newTransport(t, tc.build, tc.address, tc.quic))
			ctx := transport.ContextWithTenant(context.Background(), tenantID)

			resp, err := pep.CheckBatch(ctx, &iamsdk.CheckBatchRequest{Requests: requests})
			require.NoError(t, err, "CheckBatch")
			require.NotNil(t, resp)
			require.Len(t, resp.Results, len(want))
			for i, allowed := range want {
				assert.Equal(t, allowed, resp.Results[i].Allowed, "item %d: %s", i, resp.Results[i].Reason)
			}
			assert.False(t, resp.AllAllowed)
			assert.Equal(t, 2, resp.AllowedCount)
			assert.Equal(t, 2, resp.DeniedCount)

			stopped, err := pep.CheckBatch(ctx, &iamsdk.CheckBatchRequest{Requests: requests, StopOnDeny: true})
			require.NoError(t, err, "CheckBatch stop_on_deny")
			require.NotNil(t, stopped)
			// A server may stop at the first denial or answer every item; either
			// way the answer reaches the first denial and keeps request order.
			require.GreaterOrEqual(t, len(stopped.Results), 2, "stop_on_deny answer must reach the first denial")
			require.LessOrEqual(t, len(stopped.Results), len(want))
			for i, r := range stopped.Results {
				assert.Equal(t, want[i], r.Allowed, "stop_on_deny item %d: %s", i, r.Reason)
			}
		})
	}
}
