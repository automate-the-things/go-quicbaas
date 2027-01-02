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

package service

import (
	"context"
	stderrors "errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestClusterService_RefusalIsForbidden: go-qrdb's refusal of the topology or
// shard state read is a permission refusal, and every other failure of the
// read stays a Raft error.
func TestClusterService_RefusalIsForbidden(t *testing.T) {
	for name, tc := range map[string]struct {
		cause error
		want  errors.ErrorCode
	}{
		"refused":     {fmt.Errorf("admin: %w", &qrdbsdk.PermissionDeniedError{}), errors.ErrForbidden},
		"unreachable": {stderrors.New("no leader available"), errors.ErrRaft},
	} {
		t.Run(name, func(t *testing.T) {
			provider := newSvcBoostMockQRDBProviderFull(&svcBoostMockTransport{topologyErr: tc.cause, shardStateErr: tc.cause})
			svc := createTestService(t, withQRDBClientProvider(provider))
			defer svc.Close()
			ctx := tenantctx.WithSystem(context.Background())

			_, statusErr := svc.ClusterStatus(ctx, &ClusterStatusRequest{})
			_, leaderErr := svc.GetLeader(ctx, &GetLeaderRequest{ShardID: 1})
			for verb, err := range map[string]error{"ClusterStatus": statusErr, "GetLeader": leaderErr} {
				var qbErr *errors.QBError
				require.ErrorAs(t, err, &qbErr, verb)
				assert.Equal(t, tc.want, qbErr.Code, verb)
				assert.ErrorIs(t, err, tc.cause, "%s keeps the cause", verb)
			}
		})
	}
}
