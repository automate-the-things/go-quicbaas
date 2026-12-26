package distribution

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnavailableAttestor_RefusesQuotesAndIssuesNonces(t *testing.T) {
	var a unavailableAttestor
	_, err := a.VerifyQuote(context.Background(), []byte("q"), []byte("s"), []byte("aik"), []byte("n"))
	require.ErrorAs(t, err, &AttestorUnavailableError{})
	require.NotEmpty(t, err.Error())
	nonce, err := a.GenerateNonce(context.Background())
	require.NoError(t, err)
	require.Len(t, nonce, 32)
}

func TestVerifiedWorkloadPolicy(t *testing.T) {
	const t1 = "spiffe://t1/svc/pusher"
	cases := []struct {
		name  string
		input map[string]any
		allow bool
	}{
		{"own repository", map[string]any{"client_id": t1, "repository": "t1/web", "action": "push"}, true},
		{"own tenant as the repository", map[string]any{"client_id": t1, "repository": "t1", "action": "pull"}, true},
		{"nested own repository", map[string]any{"client_id": t1, "repository": "t1/a/b", "action": "delete"}, true},
		{"version check", map[string]any{"client_id": t1, "requested": "/v2/"}, true},
		{"version check without slash", map[string]any{"client_id": t1, "requested": "/v2"}, true},
		{"another tenant's repository", map[string]any{"client_id": t1, "repository": "t2/web", "action": "pull"}, false},
		{"a tenant sharing the prefix", map[string]any{"client_id": t1, "repository": "t1x/web", "action": "pull"}, false},
		{"catalog", map[string]any{"client_id": t1, "requested": "/v2/_catalog"}, false},
		{"no identity", map[string]any{"repository": "t1/web"}, false},
		{"identity with no tenant", map[string]any{"client_id": "spiffe:///svc/pusher", "repository": "t1/web"}, false},
		{"identity that is not SPIFFE", map[string]any{"client_id": "https://t1/svc/p", "repository": "t1/web"}, false},
		{"identity with an empty name", map[string]any{"client_id": "spiffe://t1/svc/", "repository": "t1/web"}, false},
		{"identity with extra segments", map[string]any{"client_id": "spiffe://t1/svc/p/q", "repository": "t1/web"}, false},
		{"identity in the pre-v0.66 tenant path", map[string]any{"client_id": "spiffe://example.org/tenant/t1/svc/p", "repository": "t1/web"}, false},
		{"identity with a port", map[string]any{"client_id": "spiffe://t1:8443/svc/p", "repository": "t1/web"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, err := VerifiedWorkloadPolicy{}.Evaluate(context.Background(), "registry.access", c.input)
			require.NoError(t, err)
			require.Equal(t, c.allow, d.Allow, d.Reason)
			if !c.allow {
				require.NotEmpty(t, d.Reason)
			}
		})
	}
}
