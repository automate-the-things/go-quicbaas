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
	"time"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestSecretsVersionsTool_MissingSecretIsNotFound drives the tool over the
// real secrets service and manager.
func TestSecretsVersionsTool_MissingSecretIsNotFound(t *testing.T) {
	const tool = "quicbaas_secrets_versions"
	manager, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend(), AtRestEncrypted: true})
	require.NoError(t, err)
	store := qrdbsdk.NewMemoryKVStore()
	svc, err := service.NewServiceBuilder().
		WithConfig(&service.ServiceConfig{NodeID: 1, RequestTimeout: 5 * time.Second}).
		WithRaftNode(&kmsScopeRaftNode{}).
		WithSecretsManager(manager).
		WithKVStoreProvider(func(uint64) interface{} { return store }).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, svc.Close()) })
	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)
	registry := NewToolRegistry(svc, log)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	_, err = svc.Secrets().StoreSecret(ctx, &service.StoreSecretRequest{Name: "db-password", Data: []byte("v")})
	require.NoError(t, err)
	_, err = registry.ExecuteTool(ctx, tool, map[string]interface{}{"secret_id": "db-password"})
	require.NoError(t, err)

	_, err = registry.ExecuteTool(ctx, tool, map[string]interface{}{"secret_id": "no-such-secret"})
	require.Error(t, err)
	result := ToolErrorResult(nil, tool, err)
	require.True(t, result.IsError)
	require.Equal(t, mcptransport.ToolError{Code: mcptransport.MCPResourceNotFound}, result.StructuredContent, "error: %v", err)
}
