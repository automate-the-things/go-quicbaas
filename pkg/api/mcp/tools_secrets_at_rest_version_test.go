//go:build mcp

package mcp

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// secretVersionRegistry returns the tools of a node that keeps its secrets in
// backend, with or without a seal.
func secretVersionRegistry(t *testing.T, backend secrets.Backend, sealed bool) *ToolRegistry {
	t.Helper()
	manager, err := secrets.NewManager(&secrets.ManagerOptions{Backend: backend, AtRestEncrypted: sealed})
	require.NoError(t, err)
	svc, err := service.NewServiceBuilder().
		WithConfig(&service.ServiceConfig{NodeID: 1, RequestTimeout: 5 * time.Second}).
		WithRaftNode(&unusedRaftNode{}).
		WithSecretsManager(manager).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, svc.Close()) })
	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)
	return NewToolRegistry(svc, log)
}

// TestSecretsGetTool_VersionRefusedWithoutSeal: the version argument of the
// read tool reaches a stored version on a sealed node and is refused with the
// precondition code on a node without a seal.
func TestSecretsGetTool_VersionRefusedWithoutSeal(t *testing.T) {
	const tool = "quicbaas_secrets_get"
	ctx := tenantctx.WithTenant(t.Context(), "tenant-a")
	backend := secrets.NewMemoryBackend()

	sealed := secretVersionRegistry(t, backend, true)
	for _, value := range []string{"first", "second"} {
		_, err := sealed.service.Secrets().StoreSecret(ctx, &service.StoreSecretRequest{
			SecretID: "app/db", Name: "db", Data: []byte(value),
		})
		require.NoError(t, err)
	}
	got, err := sealed.service.Secrets().GetSecret(ctx, &service.GetSecretRequest{SecretID: "app/db", Version: 1})
	require.NoError(t, err)
	require.Equal(t, "first", string(got.Data))
	args := func(version int) map[string]interface{} {
		return map[string]interface{}{"secret_id": "app/db", "version": float64(version)}
	}
	result, err := sealed.ExecuteTool(ctx, tool, args(1))
	require.NoError(t, err)
	answer, ok := result.(map[string]interface{})
	require.True(t, ok, "the tool answers with %T", result)
	require.InDelta(t, 1, answer["version"], 0, "the tool ignored the version argument")
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte("first")), answer["data"])

	unsealed := secretVersionRegistry(t, backend, false)
	for _, version := range []int{1, 2, 3} { // two stored versions and a missing one
		result, err := unsealed.ExecuteTool(ctx, tool, args(version))
		require.ErrorIs(t, err, secrets.ErrAtRestEncryptionRequired, "version %d", version)
		require.Nil(t, result, "version %d", version)
		require.Equal(t, mcptransport.MCPPreconditionFailed, toolErrorCode(err), "version %d", version)
		require.Contains(t, toolErrorMessage(nil, tool, err), "seal.enabled", "version %d", version)
	}
}
