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
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestClusterCrossNodeToken proves that every node signs and verifies with
// one replicated key (pkg/server/iam_init.go): a bearer issued at the first
// node is accepted, as is, by a protected REST call at the second node.
func TestClusterCrossNodeToken(t *testing.T) {
	endpoints := helpers.GetRESTEndpoints()
	require.GreaterOrEqual(t, len(endpoints), 2,
		"cross-node token verification needs at least two REST endpoints")

	// Issued at endpoints[0]: the helpers log in at the first REST endpoint.
	// The system admin's, because the route needs admin:topology.
	bearer := helpers.SystemAdminBearer(t)
	require.NotEmpty(t, bearer)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		endpoints[1]+"/api/v1/cluster/status", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+bearer)

	resp, err := helpers.NewHTTPClient(30 * time.Second).Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode,
		"node %s refused a bearer issued at node %s: %s", endpoints[1], endpoints[0], body)
}
