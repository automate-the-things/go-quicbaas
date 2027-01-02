//go:build !integration && rest

package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The node registers quicbaas REST routes only in rest builds (pkg/apimodule/module_http.go), so this test needs the tag.
//
// TestPIVLogin_TenantBearerReachesIAMAsItsTenant sends the bearer the
// way the integration helpers do: bearer only, no client certificate, to the
// node's own REST listener. The IAM role route has to bind the bearer's tenant
// rather than refuse it 403 "no tenant is bound to the request" (#2134). The
// node runs with authorization enforced, as the integration cluster does,
// because a node with RequireAuthz off has no auth middleware and refuses
// every IAM request 403 for want of a tenant.
func TestPIVLogin_TenantBearerReachesIAMAsItsTenant(t *testing.T) {
	srv, components, root := newOperatorTLSIntegrationNode(t)
	adminCert := provisionCertModeTenant(t, components, "acme")

	status, body := postPIVLoginOverTLS(t, srv, root, adminCert)
	require.Equal(t, http.StatusOK, status, body)

	var tokens struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &tokens))
	require.NotEmpty(t, tokens.AccessToken)

	// Compose the service layer so the node's REST module serves the IAM
	// routes rather than answering 503 "still composing". startService opens
	// the seal store itself, so the fixture's handle is closed first.
	require.NoError(t, srv.dataPlaneBarrierCloser.Close(), "closing the fixture's data-plane barrier")
	srv.dataPlaneBarrierCloser = nil
	t.Cleanup(func() { closeStartedService(t, srv) })
	require.NoError(t, srv.startService(), "compose the quicbaas service")

	// The node-level authenticator is what projects a qrdb identity for a
	// bearer with no client certificate; without one the IAM handler sees
	// an anonymous request and urlTenant refuses it 403.
	identity, err := newPlatformBearerAuthenticator(srv).(*platformBearerAuthenticator).
		authenticateAuthorization(context.Background(), "Bearer "+tokens.AccessToken)
	if assert.NoError(t, err, "the node authenticator must accept the PIV login bearer") {
		assert.Equal(t, "acme", identity.TenantID)
	}

	status, body = postBearerOnlyToNodeREST(t, srv, root, "/api/v1/tenants/acme/roles",
		tokens.AccessToken, `{"name":"itest-role"}`)
	t.Logf("POST /api/v1/tenants/acme/roles: %d %s", status, body)
	// The tenant's administrator holds roles:create, the permission the route
	// asks, so the role is created, and in the bearer's own tenant.
	require.Equal(t, http.StatusCreated, status, body)
	var role struct {
		TenantID string `json:"tenant_id"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &role))
	assert.Equal(t, "acme", role.TenantID, "the bearer must reach IAM bound to its tenant")

	// The call runs as that administrator: a role with a permission the
	// administrator does not hold is refused by the RBAC check.
	status, body = postBearerOnlyToNodeREST(t, srv, root, "/api/v1/tenants/acme/roles",
		tokens.AccessToken, `{"name":"itest-data-role","permissions":["kv:get"]}`)
	require.Equal(t, http.StatusForbidden, status, body)
	assert.NotContains(t, body, "no tenant is bound", "the bearer must reach IAM bound to its tenant")
	assert.Contains(t, body, "cannot grant kv:get", "the refusal must come from the RBAC check")

	// Another tenant's roles stay out of its reach.
	status, body = postBearerOnlyToNodeREST(t, srv, root, "/api/v1/tenants/globex/roles",
		tokens.AccessToken, `{"name":"itest-role"}`)
	require.Equal(t, http.StatusForbidden, status, body)
}

// postBearerOnlyToNodeREST posts body to path on the qrdb node's own REST
// listener with the bearer and no client certificate: the TLS config carries
// RootCAs only, as test/integration/helpers NewHTTPClient does.
func postBearerOnlyToNodeREST(t *testing.T, srv *Server, root *x509.Certificate, path, bearer, body string) (int, string) {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(root)
	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs:    roots,
			ServerName: "localhost",
			MinVersion: tls.VersionTLS13,
		}},
	}
	t.Cleanup(client.CloseIdleConnections)

	url := fmt.Sprintf("https://127.0.0.1:%d%s", srv.config.Server.REST.Port, path)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(respBody)
}
