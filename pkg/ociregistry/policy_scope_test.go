package ociregistry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestAuthorizeIdentity_PolicyInputCarriesScope checks that the policy sees
// the repository and action a request's context carries (WithPolicyScope),
// and "" for both when it carries none.
func TestAuthorizeIdentity_PolicyInputCarriesScope(t *testing.T) {
	var got map[string]any
	policy := &mockPolicyEngine{evaluateFunc: func(_ context.Context, _ string, input map[string]any) (*PolicyDecision, error) {
		got = input
		return &PolicyDecision{Allow: true}, nil
	}}
	h, err := NewRegistryAuthHandler(&mockAttestor{}, policy, newMockQuicBaaSClient())
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodDelete, "/v2/t1/web/manifests/latest", nil)
	req = req.WithContext(WithPolicyScope(req.Context(), PolicyScope{Repository: "t1/web", Action: PolicyActionDelete}))
	require.NoError(t, h.AuthorizeIdentity(context.Background(), "spiffe://example.org/tenant/t1/svc/a", req))
	require.Equal(t, "t1/web", got["repository"])
	require.Equal(t, PolicyActionDelete, got["action"])
	require.Equal(t, "/v2/t1/web/manifests/latest", got["requested"])
	require.Equal(t, http.MethodDelete, got["method"])

	require.NoError(t, h.AuthorizeIdentity(context.Background(), "spiffe://example.org/tenant/t1/svc/a", httptest.NewRequest(http.MethodGet, "/v2/", nil)))
	require.Equal(t, "", got["repository"])
	require.Equal(t, "", got["action"])
}
