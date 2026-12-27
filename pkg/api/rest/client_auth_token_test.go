//go:build rest

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestRESTClient_AuthToken checks the CLI's QUIC secrets client sends its
// session token (WithAuthToken) as exactly one bearer on secret writes,
// reads, deletions and prefix watches, so the server authenticates the
// caller, and sends no Authorization header with an empty token.
func TestRESTClient_AuthToken(t *testing.T) {
	const token = "session-token-for-test"
	for _, tc := range []struct {
		name  string
		token string
		want  []string
	}{
		{name: "token", token: token, want: []string{"Bearer " + token}},
		{name: "empty", token: "", want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu  sync.Mutex
				got = map[string][]string{}
			)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				got[r.Method+" "+r.URL.Path] = r.Header.Values("Authorization")
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"forbidden","code":"forbidden"}`))
			}))
			defer server.Close()

			log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stderr"})
			require.NoError(t, err)
			client, err := NewRESTClient(server.URL, log, WithHTTPClient(server.Client()), WithAuthToken(tc.token))
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, storeErr := client.StoreSecret(ctx, &service.StoreSecretRequest{Name: "app/key", Data: []byte("v")})
			_, getErr := client.GetSecret(ctx, &service.GetSecretRequest{SecretID: "app/key"})
			_, deleteErr := client.DeleteSecret(ctx, &service.DeleteSecretRequest{SecretID: "app/key"})
			_, watchErr := client.WatchSecretsByPrefix(ctx, &service.WatchSecretsRequest{Prefix: "app/"})
			require.Error(t, storeErr)
			require.Error(t, getErr)
			require.Error(t, deleteErr)
			require.Error(t, watchErr)

			mu.Lock()
			defer mu.Unlock()
			require.Len(t, got, 4, "every call reached the server: %v", got)
			for call, values := range got {
				if tc.want == nil {
					assert.Empty(t, values, call)
				} else {
					assert.Equal(t, tc.want, values, call)
				}
			}
		})
	}
}
