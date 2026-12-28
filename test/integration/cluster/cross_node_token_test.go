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

//go:build integration && rest && grpc && quic

package cluster

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestClusterCrossNodeToken proves that every node signs and verifies with
// one replicated key (pkg/server/iam_init.go): a bearer issued at the first
// node is accepted, as is, by a protected call at the second node. The call
// is go-qrdb's membership read, which needs admin:peers.
func TestClusterCrossNodeToken(t *testing.T) {
	rest := helpers.GetRESTEndpoints()
	nodes := helpers.GetClusterEndpoints()
	require.GreaterOrEqual(t, len(rest), 2,
		"cross-node token verification needs at least two REST endpoints")
	require.GreaterOrEqual(t, len(nodes), 2,
		"cross-node token verification needs at least two node endpoints")

	// MembershipClient logs in at the first REST endpoint, so the bearer is
	// issued at the first node and presented, unchanged, to the second.
	client := helpers.MembershipClient(t, nodes[1])

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	view, err := helpers.ShardView(ctx, client, 1)
	require.NoError(t, err,
		"node %s refused a bearer issued at node %s", nodes[1], rest[0])
	require.NotEmpty(t, view.Members, "node %s returned no shard members", nodes[1])
}
