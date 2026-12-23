//go:build rest

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestRESTClient_NamedTenant checks the CLI's QUIC secrets client names its
// tenant (WithNamedTenant) in X-Tenant-ID on secret reads, writes and
// deletions, so the server can refuse a foreign target, and names none
// without the option.
func TestRESTClient_NamedTenant(t *testing.T) {
	for _, tenantID := range []string{"tenant-a", ""} {
		t.Run("tenant="+tenantID, func(t *testing.T) {
			var got [][]string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = append(got, r.Header.Values("X-Tenant-ID"))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"forbidden","code":"forbidden"}`))
			}))
			defer server.Close()

			log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stderr"})
			require.NoError(t, err)
			client, err := NewRESTClient(server.URL, log, WithHTTPClient(server.Client()), WithNamedTenant(tenantID))
			require.NoError(t, err)

			ctx := context.Background()
			_, storeErr := client.StoreSecret(ctx, &service.StoreSecretRequest{Name: "app/key", Data: []byte("v")})
			_, getErr := client.GetSecret(ctx, &service.GetSecretRequest{SecretID: "app/key"})
			_, deleteErr := client.DeleteSecret(ctx, &service.DeleteSecretRequest{SecretID: "app/key"})
			require.Error(t, storeErr)
			require.Error(t, getErr)
			require.Error(t, deleteErr)

			require.Len(t, got, 3, "every call reached the server")
			for _, values := range got {
				if tenantID == "" {
					assert.Empty(t, values)
				} else {
					assert.Equal(t, []string{tenantID}, values)
				}
			}
		})
	}
}
