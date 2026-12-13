package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

// TestGRPCClientOptions_NamedTenant checks that a non-empty --tenant adds
// exactly one option (the x-tenant-id metadata) and an empty one adds none.
func TestGRPCClientOptions_NamedTenant(t *testing.T) {
	origTokenFile, origTimeout, origDataDir, origTenant := authTokenFile, globalTimeout, dataDir, globalTenantID
	defer func() {
		authTokenFile, globalTimeout, dataDir, globalTenantID = origTokenFile, origTimeout, origDataDir, origTenant
	}()
	globalTimeout = 5 * time.Second
	dataDir = t.TempDir()
	authTokenFile = filepath.Join(t.TempDir(), "missing.json")

	globalTenantID = ""
	without := grpcClientOptions()
	globalTenantID = "tenant-a"
	with := grpcClientOptions()

	require.Len(t, with, len(without)+1, "--tenant adds exactly the x-tenant-id metadata option")
}

// TestMCPSecretsClient_NamedTenant checks that secrets store and get pass
// --tenant as the tenant_id tool argument, and omit it when --tenant is empty.
func TestMCPSecretsClient_NamedTenant(t *testing.T) {
	origTenant := globalTenantID
	defer func() { globalTenantID = origTenant }()

	for _, tenantID := range []string{"tenant-a", ""} {
		globalTenantID = tenantID
		seen := map[string]interface{}{}
		client := newMockMCPSecretsClient(t, func(_ context.Context, _, method string, req interface{}) (interface{}, error) {
			args, ok := req.(map[string]interface{})
			require.True(t, ok)
			v, present := args["tenant_id"]
			if present {
				seen[method] = v
			}
			return marshalResp(map[string]interface{}{"secret_id": "db/prod", "version": float64(1)}), nil
		})

		_, err := client.StoreSecret(context.Background(), &service.StoreSecretRequest{Name: "db/prod", Data: []byte("s")})
		require.NoError(t, err)
		_, err = client.GetSecret(context.Background(), &service.GetSecretRequest{SecretID: "db/prod"})
		require.NoError(t, err)

		if tenantID == "" {
			assert.Empty(t, seen)
		} else {
			assert.Equal(t, map[string]interface{}{
				"quicbaas_secrets_store": tenantID,
				"quicbaas_secrets_get":   tenantID,
			}, seen)
		}
	}
}
