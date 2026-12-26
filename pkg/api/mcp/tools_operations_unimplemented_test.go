//go:build mcp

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

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// refusingOperationsMock refuses the operations verbs as the service does.
type refusingOperationsMock struct {
	mockService
}

func (m *refusingOperationsMock) MigrateData(_ context.Context, _ *service.MigrateDataRequest) (*service.MigrateDataResponse, error) {
	return nil, api.NewUnimplementedOperationError("service.MigrateData", "MigrateData")
}

func (m *refusingOperationsMock) GetMigrationProgress(_ context.Context, _ *service.GetMigrationProgressRequest) (*service.GetMigrationProgressResponse, error) {
	return nil, api.NewUnimplementedOperationError("service.GetMigrationProgress", "GetMigrationProgress")
}

func (m *refusingOperationsMock) ReplaceNode(_ context.Context, _ *service.ReplaceNodeRequest) (*service.ReplaceNodeResponse, error) {
	return nil, api.NewUnimplementedOperationError("service.ReplaceNode", "ReplaceNode")
}

func (m *refusingOperationsMock) UpgradeNode(_ context.Context, _ *service.UpgradeNodeRequest) (*service.UpgradeNodeResponse, error) {
	return nil, api.NewUnimplementedOperationError("service.UpgradeNode", "UpgradeNode")
}

// TestOperationsTools_RefusedAsUnimplemented calls each operations tool with
// valid arguments while the service refuses it: the tool returns no result,
// and the client sees an error with the MCPUnimplemented code.
func TestOperationsTools_RefusedAsUnimplemented(t *testing.T) {
	cases := map[string]struct {
		verb string
		args map[string]interface{}
	}{
		"quicbaas_migrate_data": {"MigrateData", map[string]interface{}{
			"sourceShard": float64(1), "targetShard": float64(2),
		}},
		"quicbaas_migration_progress": {"GetMigrationProgress", map[string]interface{}{
			"migrationID": "migration-1",
		}},
		"quicbaas_replace_node": {"ReplaceNode", map[string]interface{}{
			"shardID": float64(1), "oldNodeID": float64(1), "newNodeID": float64(4), "newAddress": "node4:50051",
		}},
		"quicbaas_upgrade_node": {"UpgradeNode", map[string]interface{}{
			"nodeID": float64(1), "targetVersion": "v2.0.0",
		}},
	}
	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)
	reg := NewToolRegistry(&refusingOperationsMock{}, log)

	for tool, tc := range cases {
		t.Run(tool, func(t *testing.T) {
			result, err := reg.ExecuteTool(context.Background(), tool, tc.args)
			require.ErrorContains(t, err, tc.verb)
			require.Nil(t, result)

			answer := ToolErrorResult(nil, tool, err)
			require.True(t, answer.IsError)
			require.Equal(t, mcptransport.ToolError{Code: mcptransport.MCPUnimplemented}, answer.StructuredContent)
		})
	}
}
