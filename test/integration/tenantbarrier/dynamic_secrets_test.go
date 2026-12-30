//go:build integration

package tenantbarrier

// Dynamic-secrets credential cases on the seal-ENABLED node. The shared
// integration cluster runs seal-disabled, where no `credential` generator is
// registered and role creation refuses (asserted on five transports by
// test/integration/cli/dynamic_secrets_test.go,
// TestDynamicSecretsCredentialRoleRefusedWithoutSeal). This node has the
// credential service, so the end-to-end generate, store, revoke and
// bad-config cases run here over REST as a tenant admin (dynamic_secrets:* is
// tenant-only), each in a tenant whose barrier is initialized (strategy none)
// and unsealed first, so a generated credential is stored in that tenant's
// own barrier. The same cases run through the CLI on all five transports in
// dynamic_secrets_cli_test.go. No test logs a secret value.

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	dynamicSecretsBase = "/api/v1/secrets/dynamic"
	credentialRefPfx   = "credential://"
)

// dynamicGenerateResponse is the REST generate response, reduced to the
// fields the cases assert.
type dynamicGenerateResponse struct {
	CredentialID string            `json:"credential_id"`
	Secret       map[string]string `json:"secret"`
	LeaseID      string            `json:"lease_id"`
}

type dynamicLeaseList struct {
	Leases []struct {
		LeaseID string `json:"lease_id"`
	} `json:"leases"`
}

func dynamicTenant(t *testing.T, prefix string) (string, string) {
	t.Helper()
	tenantID := fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	bearer := tenantAdminBearer(t, tenantID)
	initNoneBarrier(t, tenantID, bearer)
	assertBarrierStatus(t, dynamicCtx(t), tenantID, bearer, false, true, "none")
	return tenantID, bearer
}

func dynamicCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), restTimeout)
	t.Cleanup(cancel)
	return ctx
}

// createDynamicRole creates a `credential` role and registers its cleanup.
func createDynamicRole(t *testing.T, bearer, role string, config map[string]string) {
	t.Helper()
	req := map[string]interface{}{
		"name":           role,
		"generator_type": "credential",
		"default_ttl":    "1h",
		"max_ttl":        "24h",
	}
	if config != nil {
		req["config"] = config
	}
	status, body, err := doREST(dynamicCtx(t), http.MethodPost, dynamicSecretsBase+"/roles", bearer, req)
	require.NoError(t, err)
	require.Truef(t, status >= 200 && status < 300, "role create %s: got %d; body=%s", role, status, body)
	t.Cleanup(func() { cleanupDynamicSecrets(t, bearer, role) })
}

// cleanupDynamicSecrets deletes the role, best effort.
func cleanupDynamicSecrets(t *testing.T, bearer, role string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), restTimeout)
	defer cancel()
	_, _, _ = doREST(ctx, http.MethodDelete, dynamicSecretsBase+"/roles/"+url.PathEscape(role), bearer, nil)
}

// generateDynamicCredential mints one credential from role and checks the
// response carries an ID, a lease, a value and its credential:// reference.
// The value is never logged.
func generateDynamicCredential(t *testing.T, bearer, role string) dynamicGenerateResponse {
	t.Helper()
	status, body, err := doREST(dynamicCtx(t), http.MethodPost,
		dynamicSecretsBase+"/credentials/"+url.PathEscape(role), bearer, map[string]string{})
	require.NoError(t, err)
	require.Truef(t, status >= 200 && status < 300, "generate from %s: got %d", role, status)
	var resp dynamicGenerateResponse
	require.NoError(t, json.Unmarshal(body, &resp), "decode generate response")
	require.NotEmpty(t, resp.CredentialID, "generated credential has an ID")
	require.NotEmpty(t, resp.LeaseID, "generated credential has a lease")
	require.Equal(t, credentialRefPfx+"dynamic-"+resp.CredentialID, resp.Secret["reference"],
		"reference names the stored credential")
	require.NotEmpty(t, resp.Secret["value"], "generated credential has a value")
	return resp
}

// retrieveCredential reads a stored credential's value over REST. It returns
// the HTTP status and the decoded value; the value is never logged.
func retrieveCredential(ctx context.Context, bearer, name string) (int, []byte, error) {
	status, body, err := doREST(ctx, http.MethodGet, "/v1/credentials/"+url.PathEscape(name)+"/value", bearer, nil)
	if err != nil || status < 200 || status >= 300 {
		return status, nil, err
	}
	var wire struct {
		Value  []byte `json:"value"`
		Result *struct {
			Value []byte `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return status, nil, fmt.Errorf("decode credential value: %w", err)
	}
	if wire.Result != nil && len(wire.Result.Value) > 0 {
		return status, wire.Result.Value, nil
	}
	return status, wire.Value, nil
}

func TestDynamicSecretsCredentialGenerate(t *testing.T) {
	_, bearer := dynamicTenant(t, "tb-ds-gen")
	role := fmt.Sprintf("ds-gen-%d", time.Now().UnixNano())
	createDynamicRole(t, bearer, role, nil)

	first := generateDynamicCredential(t, bearer, role)
	second := generateDynamicCredential(t, bearer, role)

	for i, c := range []dynamicGenerateResponse{first, second} {
		v := c.Secret["value"]
		require.Falsef(t, strings.HasSuffix(v, "="), "credential %d value is unpadded", i)
		raw, err := base64.RawURLEncoding.DecodeString(v)
		require.NoErrorf(t, err, "credential %d value is unpadded base64url", i)
		require.Equalf(t, 32, len(raw), "credential %d value decodes to the default 32 bytes", i)
	}
	require.NotEqual(t, first.CredentialID, second.CredentialID, "each generation has its own ID")
	require.False(t, first.Secret["value"] == second.Secret["value"], "each generation has its own value")
}

func TestDynamicSecretsCredentialHexConfig(t *testing.T) {
	_, bearer := dynamicTenant(t, "tb-ds-hex")
	role := fmt.Sprintf("ds-hex-%d", time.Now().UnixNano())
	createDynamicRole(t, bearer, role, map[string]string{"length": "48", "encoding": "hex"})

	c := generateDynamicCredential(t, bearer, role)
	v := c.Secret["value"]
	require.Equal(t, 96, len(v), "48 bytes hex-encode to 96 characters")
	_, err := hex.DecodeString(v)
	require.NoError(t, err, "value decodes as hex")
}

func TestDynamicSecretsCredentialLivesInStoreUntilRevoked(t *testing.T) {
	_, bearer := dynamicTenant(t, "tb-ds-store")
	role := fmt.Sprintf("ds-store-%d", time.Now().UnixNano())
	createDynamicRole(t, bearer, role, nil)

	c := generateDynamicCredential(t, bearer, role)
	name := "dynamic-" + c.CredentialID

	status, value, err := retrieveCredential(dynamicCtx(t), bearer, name)
	require.NoError(t, err)
	require.Truef(t, status >= 200 && status < 300, "credential retrieve %s: got %d", name, status)
	require.True(t, string(value) == c.Secret["value"], "the credential store holds the generated value")

	status, body, err := doREST(dynamicCtx(t), http.MethodGet, dynamicSecretsBase+"/leases", bearer, nil)
	require.NoError(t, err)
	require.Truef(t, status >= 200 && status < 300, "lease list: got %d; body=%s", status, body)
	var leases dynamicLeaseList
	require.NoError(t, json.Unmarshal(body, &leases), "decode lease list")
	found := false
	for _, l := range leases.Leases {
		if l.LeaseID == c.LeaseID {
			found = true
		}
	}
	require.Truef(t, found, "lease list shows lease %s", c.LeaseID)

	status, body, err = doREST(dynamicCtx(t), http.MethodDelete,
		dynamicSecretsBase+"/leases/"+url.PathEscape(c.LeaseID), bearer, nil)
	require.NoError(t, err)
	require.Truef(t, status >= 200 && status < 300, "lease revoke %s: got %d; body=%s", c.LeaseID, status, body)

	deadline := time.Now().Add(15 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), restTimeout)
		status, _, err = retrieveCredential(ctx, bearer, name)
		cancel()
		if err == nil && status == http.StatusNotFound {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("credential %s not reported not-found 15s after its lease was revoked (last status %d, err %v)",
				name, status, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func TestDynamicSecretsCredentialRoleRejectsBadConfig(t *testing.T) {
	_, bearer := dynamicTenant(t, "tb-ds-bad")
	for _, cfg := range []map[string]string{
		{"length": "8"},
		{"colour": "blue"},
	} {
		role := fmt.Sprintf("ds-bad-%d", time.Now().UnixNano())
		req := map[string]interface{}{
			"name":           role,
			"generator_type": "credential",
			"config":         cfg,
			"default_ttl":    "1h",
			"max_ttl":        "24h",
		}
		status, body, err := doREST(dynamicCtx(t), http.MethodPost, dynamicSecretsBase+"/roles", bearer, req)
		cleanupDynamicSecrets(t, bearer, role)
		require.NoError(t, err)
		require.Falsef(t, status >= 200 && status < 300, "role create with config %v must fail; got %d", cfg, status)
		require.Containsf(t, string(body), "credstore: ",
			"config %v is refused by the generator's config check, not authz; body=%s", cfg, body)
	}
}
