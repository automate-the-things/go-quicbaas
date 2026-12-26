//go:build !integration && raft && local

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

package server

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
)

// TestPrincipalGrantsPinned holds the whole authority of the service
// principal. A permission is added here only with the platform task that needs
// it, and leaves with the task.
func TestPrincipalGrantsPinned(t *testing.T) {
	want := []string{
		"roles:create",
		"roles:read",
		"roles:update",
		"roles:delete",
		"roles:list",
		"permissions:resolve",
		"users:get_by_cert_thumbprint",
		"admin:topology",
		"admin:peers",
		"admin:capabilities",
		"timeseries:list_metrics",
		"timeseries:set_retention",
		"vector:namespace_create",
		"vector:namespace_update",
		"vector:namespace_delete",
		"vector:namespace_list",
		"vector:namespace_info",
		"vector:upsert",
		"vector:get",
		"vector:delete",
		"vector:batch_upsert",
		"vector:batch_delete",
		"vector:list",
		"vector:get_index_stats",
		"vector:compact",
		"vector:get_compaction_progress",
		"kv:put",
		"kv:get",
		"kv:delete",
		"kv:list",
		"kv:exists",
		"kv:range",
		"batch:execute",
		"transaction:execute",
		"watch:watch",
		"watch:watch_prefix",
		"lease:grant",
		"lease:revoke",
		"lease:keepalive",
		"lease:ttl",
		"lease:list",
		"locks:acquire",
		"locks:release",
		"locks:extend",
		"locks:status",
		"locks:list",
	}
	got := make([]string, len(quicbaasServicePrincipalPermissions))
	for i, p := range quicbaasServicePrincipalPermissions {
		got[i] = string(p)
	}
	require.ElementsMatch(t, want, got)
}

// TestServicePrincipal_ReadsMembersAndCapabilities proves the node's own tasks
// read the shard's members and the node's capabilities as the service
// principal, and that a permission outside its list is still refused.
func TestServicePrincipal_ReadsMembersAndCapabilities(t *testing.T) {
	srv := newEnforcingNode(t)
	client := srv.GetQRDBNodeClient()
	ctx, err := srv.getQRDBNode().ServiceContext(context.Background())
	require.NoError(t, err)

	t.Run("members", func(t *testing.T) {
		var denied *qrdbsdk.PermissionDeniedError

		// A lone node keeps no membership view, so the answer past the
		// permission check may be that the shard is not in it.
		_, err := client.Cluster().Members(ctx, qbshards.PlatformShardID)
		require.False(t, errors.As(err, &denied), "the service principal is refused the members: %v", err)

		nobody := qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "4242", TenantID: qrdbsdk.IdentityFromContext(ctx).TenantID})
		_, err = client.Cluster().Members(nobody, qbshards.PlatformShardID)
		require.ErrorAs(t, err, &denied, "an identity without admin:peers reads the members")
	})
	t.Run("capabilities", func(t *testing.T) {
		caps, err := client.Admin().Capabilities(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, caps.Mode)
	})
	t.Run("a permission outside the list is refused", func(t *testing.T) {
		_, err := client.TimeSeries().TSGetRetention(ctx, &transport.TSGetRetentionRequest{Metric: "m"})
		var denied *qrdbsdk.PermissionDeniedError
		require.ErrorAs(t, err, &denied)
	})
}
