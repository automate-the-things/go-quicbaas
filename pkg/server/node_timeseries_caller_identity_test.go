//go:build !integration && vector && timeseries

package server

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestNodeTimeSeriesStorage_ListMetricsCarriesTheCallersContext lists metrics
// as a tenant user bound to that tenant and asserts go-qrdb's client receives
// the user's identity and tenant, not an anonymous context.
func TestNodeTimeSeriesStorage_ListMetricsCarriesTheCallersContext(t *testing.T) {
	srv := withTempServer(t)
	rec := &identityRecorder{}
	node := buildMemoryStandaloneNode(t, rec.binder(srv.bindServicePrincipalWhenAnonymous))
	t.Cleanup(func() { require.NoError(t, node.Close()) })
	srv.setQRDBNode(node)
	rec.reset()

	const tenantID = "tenant-a"
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject:  "alice",
		TenantID: tenantID,
	})
	ctx = tenantctx.WithTenant(ctx, tenantID)

	// The outcome of the call is go-qrdb's to decide; the identity and
	// tenant it receives are what this test pins.
	_, _ = newNodeTimeSeriesStorage(node.Client()).ListMetrics(ctx, "", 10)

	subjects, tenants := rec.seen()
	require.NotEmpty(t, subjects, "the list call never reached go-qrdb's client")
	for i, subject := range subjects {
		require.Equal(t, "alice", subject,
			"a tenant user's list call reached go-qrdb's client as another identity")
		require.Equal(t, tenantID, tenants[i])
	}
}
