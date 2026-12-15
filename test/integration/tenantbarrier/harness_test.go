// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

//go:build integration

// Package tenantbarrier provides the integration test matrix for the
// per-tenant barrier REST API exposed by the quicbaas broker
// (POST /api/v1/tenants/{id}/barrier/{init,unseal,unseal-share,seal} and
// GET /api/v1/tenants/{id}/barrier/status).
//
// # Architecture note
//
// Per-tenant cryptographic barriers require the underlying qrdb node to have
// a storage volume pool configured (storage.volume_pools in the qrdb config).
// Without one, any init request for a cryptographic strategy (passphrase,
// shamir) returns an error surfacing the sentinel "volume pool not configured"
// string; the none strategy does not require a volume pool and succeeds
// unconditionally.
//
// # Execution model
//
// Per-tenant barriers REQUIRE the embedded qrdb node's seal subsystem: a node
// booted without a seal: section has SealBarrier == nil and qrdb's fail-closed
// kv tenant service rejects EVERY per-tenant barrier verb with
// tenant.ErrBarrierNotEnabled ("tenant: barrier not enabled (seal subsystem
// disabled)"). The shared integration cluster (test/integration/quicbaas.yaml)
// deliberately runs with the seal subsystem disabled, so this suite does NOT
// run in the default make integration-test lane (the runner excludes this
// package alongside the other special-lane packages).
//
// The matrix instead runs against the seal-ENABLED single-node harness in
// docker-compose.seal.yml (services tenantbarrier-node + tenantbarrier-test,
// config test/integration/quicbaas-tenantbarrier.yaml: seal.enabled=true,
// strategy=passphrase, auto-unsealed at boot via QUICBAAS_SEAL_PASSPHRASE).
// Start it with:
//
//	make integration-test-tenantbarrier
//
// The node keeps the shared cluster's test-node1 hostname + cert material so
// the helpers package defaults (endpoints, PIV admin cert, CA key) apply
// unchanged. The lifecycle matrix makes its REST calls directly via net/http;
// the CLI smoke test runs the quicbaas CLI (built into the test image and
// located by QUICBAAS_BINARY) through the cli package's runner.
//
// Identity model (owner decision): the system-admin bearer (helpers.AuthPIV)
// is a CONTROL-PLANE identity — it provisions tenants and may READ any
// tenant barrier's status, but it is DENIED every tenant-barrier mutation
// (init/unseal/unseal-share/seal). All barrier lifecycle writes are performed
// under a tenant-admin bearer minted via helpers.AuthTenantAdmin, matching
// the locked architecture where tenant admins self-bootstrap their own
// barriers.
//
// Volume-pool availability is detected at runtime by attempting a passphrase
// init against a probe tenant and checking for the canonical "volume pool not
// configured" substring in the error response. When the pool is absent the
// cryptographic strategy cases document themselves and proceed only for the
// none strategy; they do NOT use t.Skip per project rules (CLAUDE.md:
// "NEVER use skip guards or -short flags"). A build-tag gate
// (//go:build integration && tenantbarrier_pool) guards the full pool-required
// matrix so it only compiles and runs when the operator explicitly opts in.
//
// # Transport scope
//
// The seal-enabled node serves all five transports (gRPC, REST, QUIC, MCP and
// the Unix socket). The barrier lifecycle matrix stays on REST; the CLI smoke
// test (cli_transports_test.go) reads a tenant barrier's status with the CLI
// on all five transports via the cli package's runner. The full per-transport
// contract (init/unseal/seal/status) is covered at the unit/make-test layer by
// the per-transport handler tests in pkg/api/{rest,grpc,quic,mcp}.
package tenantbarrier

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// =============================================================================
// Timeouts and retry constants
// =============================================================================

// restTimeout bounds a single REST request to the integration cluster.
const restTimeout = 30 * time.Second

// =============================================================================
// REST client helpers
// =============================================================================

// restBaseURL returns the primary REST node URL. The default matches the
// integration cluster's docker-compose.integration.yml service name.
func restBaseURL() string {
	endpoints := helpers.GetRESTEndpoints()
	if len(endpoints) == 0 {
		return "https://test-node1:8080"
	}
	return endpoints[0]
}

// adminBearer acquires (and memoises) the system-admin bearer token using
// PIV/mTLS against the integration cluster. t.Fatal is called on any error
// so callers never receive an empty token.
func adminBearer(t *testing.T) string {
	t.Helper()
	token := helpers.AuthPIV(t, restBaseURL())
	require.NotEmpty(t, token, "admin bearer token must not be empty")
	return token
}

// tenantAdminBearer has the system admin provision tenantID (on the first call
// for it) and returns the bearer of the tenant's own admin. Per the owner
// decision, ALL tenant-barrier mutations in this suite run under a
// tenant-admin identity; the system-admin bearer is used only for tenant
// provisioning and the system-admin posture checks.
func tenantAdminBearer(t *testing.T, tenantID string) string {
	t.Helper()
	token := helpers.AuthTenantAdmin(t, restBaseURL(), tenantID)
	require.NotEmptyf(t, token, "tenant-admin bearer for %s must not be empty", tenantID)
	return token
}

// doREST issues a JSON REST call and returns the status code plus the raw
// response body. It trusts the integration cluster CA via helpers.NewHTTPClient
// and injects the supplied bearer. A nil body is safe (maps to an empty POST
// body, correct for seal).
func doREST(ctx context.Context, method, path string, bearer string, reqBody interface{}) (int, []byte, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		data, err := json.Marshal(reqBody)
		if err != nil {
			return 0, nil, fmt.Errorf("doREST: marshal body: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}

	client := helpers.NewHTTPClient(restTimeout)

	url := restBaseURL() + path
	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("doREST: build request %s %s: %w", method, url, err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("doREST: %s %s: %w", method, url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("doREST: read body: %w", err)
	}
	return resp.StatusCode, body, nil
}

// =============================================================================
// Per-tenant barrier REST helpers
// =============================================================================

// barrierPath returns the base path for a tenant's barrier endpoints.
func barrierPath(tenantID, verb string) string {
	return fmt.Sprintf("/api/v1/tenants/%s/barrier/%s", tenantID, verb)
}

// tenantBarrierInitReq is the wire body for POST .../barrier/init.
// Passphrase is base64 on the wire: encoding/json encodes a []byte, as
// go-qrdb's TenantBarrierInitRequest declares it.
type tenantBarrierInitReq struct {
	Strategy   string `json:"strategy,omitempty"`
	Passphrase []byte `json:"passphrase,omitempty"`
	Threshold  int    `json:"threshold,omitempty"`
	Shares     int    `json:"shares,omitempty"`
}

// tenantBarrierInitResp is the 200 body for a Shamir init: metadata only;
// the shares stay sealed to the officers.
type tenantBarrierInitResp struct {
	TenantID    string `json:"tenant_id"`
	Strategy    string `json:"strategy"`
	Threshold   int    `json:"threshold"`
	TotalShares int    `json:"total_shares"`
	ShareCount  int    `json:"share_count"`
}

// tenantBarrierUnsealReq is the wire body for POST .../barrier/unseal.
// Key is base64-encoded by encoding/json.
type tenantBarrierUnsealReq struct {
	Key []byte `json:"key,omitempty"`
}

// tenantBarrierUnsealShareReq is the wire body for POST .../barrier/unseal-share.
type tenantBarrierUnsealShareReq struct {
	Share string `json:"share,omitempty"`
}

// tenantBarrierUnsealShareResp is the 200 body returned by unseal-share.
type tenantBarrierUnsealShareResp struct {
	TenantID  string `json:"tenant_id"`
	Required  int    `json:"required"`
	Submitted int    `json:"submitted"`
	Complete  bool   `json:"complete"`
	Sealed    bool   `json:"sealed"`
}

// tenantBarrierStatusResp is the 200 body returned by GET .../barrier/status.
type tenantBarrierStatusResp struct {
	TenantID        string `json:"tenant_id"`
	Sealed          bool   `json:"sealed"`
	Initialized     bool   `json:"initialized"`
	Strategy        string `json:"strategy"`
	HardwareBacked  bool   `json:"hardware_backed"`
	ShamirThreshold int    `json:"shamir_threshold"`
	ShamirTotal     int    `json:"shamir_total"`
}

// initTenantBarrier calls POST .../barrier/init and decodes the response.
// For none/passphrase strategies the expected status is 204 (no body); for
// shamir it is 200 with a tenantBarrierInitResp carrying metadata only (the
// shares stay sealed to the registered officers). Returns the raw status code
// and body alongside any network error so callers can assert both successes
// and expected failures.
func initTenantBarrier(ctx context.Context, tenantID, bearer string, req tenantBarrierInitReq) (int, *tenantBarrierInitResp, []byte, error) {
	status, body, err := doREST(ctx, http.MethodPost, barrierPath(tenantID, "init"), bearer, req)
	if err != nil {
		return 0, nil, nil, err
	}
	if status == http.StatusOK && len(body) > 0 {
		var resp tenantBarrierInitResp
		if jerr := json.Unmarshal(body, &resp); jerr != nil {
			return status, nil, body, fmt.Errorf("initTenantBarrier: decode 200 body: %w; raw=%s", jerr, body)
		}
		return status, &resp, body, nil
	}
	return status, nil, body, nil
}

// tenantOfficer is a Shamir officer of a tenant barrier: its ECDSA P-256
// key, and the client certificate the cluster CA signs at registration.
type tenantOfficer struct {
	username string
	key      *ecdsa.PrivateKey
	cert     tls.Certificate
}

// newTenantOfficer makes an officer with a fresh ECDSA P-256 key and returns
// it with the PEM of a CSR (subject CN=username) signed by that key.
func newTenantOfficer(t *testing.T, username string) (*tenantOfficer, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoErrorf(t, err, "officer %s: generate key", username)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: username},
	}, key)
	require.NoErrorf(t, err, "officer %s: create CSR", username)
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
	return &tenantOfficer{username: username, key: key}, string(csrPEM)
}

// registerTenantOfficer registers o with the tenant barrier from csrPEM,
// keeps the client certificate the cluster signs, and returns the officer's
// share index.
func registerTenantOfficer(t *testing.T, ctx context.Context, tenantID, bearer string, o *tenantOfficer, csrPEM string) int {
	t.Helper()
	path := fmt.Sprintf("/v1/tenants/%s/barrier/officers", tenantID)
	status, body, err := doREST(ctx, http.MethodPost, path, bearer, map[string]string{
		"username":           o.username,
		"csr_pem":            csrPEM,
		"authenticator_type": "software",
	})
	require.NoErrorf(t, err, "register officer %s", o.username)
	require.Equalf(t, http.StatusOK, status, "register officer %s: status=%d body=%s", o.username, status, body)

	var resp struct {
		CertPEM    string `json:"cert_pem"`
		ShareIndex int    `json:"share_index"`
	}
	require.NoErrorf(t, json.Unmarshal(body, &resp), "register officer %s: decode status=%d body=%s", o.username, status, body)
	require.NotEmptyf(t, resp.CertPEM, "register officer %s: no cert_pem; status=%d body=%s", o.username, status, body)

	keyDER, err := x509.MarshalECPrivateKey(o.key)
	require.NoErrorf(t, err, "register officer %s: marshal key", o.username)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cert, err := tls.X509KeyPair([]byte(resp.CertPEM), keyPEM)
	require.NoErrorf(t, err, "register officer %s: key pair; status=%d body=%s", o.username, status, body)
	o.cert = cert
	return resp.ShareIndex
}

// claimTenantOfficerShare claims o's sealed share over a connection that
// presents o's client certificate: begin returns a nonce, complete takes the
// officer's ECDSA signature over SHA-256 of the decoded nonce and returns the
// share. It returns the share's value, the string the unseal-share call takes.
func claimTenantOfficerShare(t *testing.T, ctx context.Context, tenantID, bearer string, o *tenantOfficer) string {
	t.Helper()
	step, status, body, value := tryClaimTenantOfficerShare(t, ctx, tenantID, bearer, o)
	require.Equalf(t, http.StatusOK, status, "claim %s %s: status=%d body=%s", o.username, step, status, body)
	require.NotEmptyf(t, value, "claim %s complete: empty share value; status=%d body=%s", o.username, status, body)
	return value
}

// tryClaimTenantOfficerShare runs the claim of claimTenantOfficerShare and
// stops at the first step that does not answer 200. It returns that step
// ("begin" or "complete"), its status and body, and the share value when
// both steps answered 200.
func tryClaimTenantOfficerShare(t *testing.T, ctx context.Context, tenantID, bearer string, o *tenantOfficer) (string, int, []byte, string) {
	t.Helper()
	cfg, err := helpers.IntegrationTLSConfig()
	require.NoError(t, err, "integration TLS config")
	cfg.Certificates = []tls.Certificate{o.cert}
	client := &http.Client{Timeout: restTimeout, Transport: &http.Transport{TLSClientConfig: cfg}}
	base := fmt.Sprintf("%s/v1/tenants/%s/barrier/officers/%s/claim/", restBaseURL(), tenantID, o.username)

	post := func(step string, reqBody interface{}) (int, []byte) {
		data, merr := json.Marshal(reqBody)
		require.NoErrorf(t, merr, "claim %s %s: marshal body", o.username, step)
		req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, base+step, bytes.NewReader(data))
		require.NoErrorf(t, rerr, "claim %s %s: build request", o.username, step)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+bearer)
		resp, derr := client.Do(req)
		require.NoErrorf(t, derr, "claim %s %s", o.username, step)
		defer resp.Body.Close()
		body, berr := io.ReadAll(resp.Body)
		require.NoErrorf(t, berr, "claim %s %s: read body; status=%d", o.username, step, resp.StatusCode)
		return resp.StatusCode, body
	}

	status, body := post("begin", map[string]string{})
	if status != http.StatusOK {
		return "begin", status, body, ""
	}
	var begin struct {
		NonceHex string `json:"nonce_hex"`
	}
	require.NoErrorf(t, json.Unmarshal(body, &begin), "claim %s begin: decode status=%d body=%s", o.username, status, body)
	nonce, err := hex.DecodeString(begin.NonceHex)
	require.NoErrorf(t, err, "claim %s begin: nonce_hex; status=%d body=%s", o.username, status, body)
	require.NotEmptyf(t, nonce, "claim %s begin: empty nonce; status=%d body=%s", o.username, status, body)

	digest := sha256.Sum256(nonce)
	sig, err := ecdsa.SignASN1(rand.Reader, o.key, digest[:])
	require.NoErrorf(t, err, "claim %s: sign nonce", o.username)

	status, body = post("complete", map[string]string{
		"nonce_hex": begin.NonceHex,
		"signature": base64.StdEncoding.EncodeToString(sig),
	})
	if status != http.StatusOK {
		return "complete", status, body, ""
	}
	var complete struct {
		ShareIndex int    `json:"share_index"`
		ShareBytes string `json:"share_bytes"`
	}
	require.NoErrorf(t, json.Unmarshal(body, &complete), "claim %s complete: decode status=%d body=%s", o.username, status, body)
	shareJSON, err := base64.StdEncoding.DecodeString(complete.ShareBytes)
	require.NoErrorf(t, err, "claim %s complete: share_bytes; status=%d body=%s", o.username, status, body)
	var share struct {
		Value string `json:"value"`
	}
	require.NoErrorf(t, json.Unmarshal(shareJSON, &share), "claim %s complete: share JSON; status=%d body=%s", o.username, status, body)
	return "complete", status, body, share.Value
}

// sealTenantBarrier calls POST .../barrier/seal. Expected status 204.
func sealTenantBarrier(ctx context.Context, tenantID, bearer string) (int, []byte, error) {
	return doREST(ctx, http.MethodPost, barrierPath(tenantID, "seal"), bearer, nil)
}

// unsealTenantBarrier calls POST .../barrier/unseal with a base64-encoded key.
// Expected status 204.
func unsealTenantBarrier(ctx context.Context, tenantID, bearer string, key []byte) (int, []byte, error) {
	return doREST(ctx, http.MethodPost, barrierPath(tenantID, "unseal"), bearer, tenantBarrierUnsealReq{Key: key})
}

// unsealShareTenantBarrier submits one Shamir share via POST .../barrier/unseal-share
// and decodes the progress response. Expected status 200.
func unsealShareTenantBarrier(ctx context.Context, tenantID, bearer, share string) (int, *tenantBarrierUnsealShareResp, []byte, error) {
	status, body, err := doREST(ctx, http.MethodPost, barrierPath(tenantID, "unseal-share"), bearer,
		tenantBarrierUnsealShareReq{Share: share})
	if err != nil {
		return 0, nil, nil, err
	}
	if status == http.StatusOK && len(body) > 0 {
		var resp tenantBarrierUnsealShareResp
		if jerr := json.Unmarshal(body, &resp); jerr != nil {
			return status, nil, body, fmt.Errorf("unsealShareTenantBarrier: decode body: %w; raw=%s", jerr, body)
		}
		return status, &resp, body, nil
	}
	return status, nil, body, nil
}

// statusTenantBarrier calls GET .../barrier/status and decodes the response.
func statusTenantBarrier(ctx context.Context, tenantID, bearer string) (int, *tenantBarrierStatusResp, []byte, error) {
	status, body, err := doREST(ctx, http.MethodGet, barrierPath(tenantID, "status"), bearer, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	if status == http.StatusOK && len(body) > 0 {
		var resp tenantBarrierStatusResp
		if jerr := json.Unmarshal(body, &resp); jerr != nil {
			return status, nil, body, fmt.Errorf("statusTenantBarrier: decode body: %w; raw=%s", jerr, body)
		}
		return status, &resp, body, nil
	}
	return status, nil, body, nil
}

// =============================================================================
// Tenant provisioning helpers
// =============================================================================

// =============================================================================
// Volume-pool probe
// =============================================================================

// volumePoolAvailable probes whether the integration cluster's embedded qrdb
// node has a storage volume pool configured. It does so by creating a
// transient probe tenant and calling barrier/init with strategy=passphrase.
// If the error body contains "volume pool not configured", the pool is absent.
// If the call succeeds (204), the pool is present.
//
// The probe tenant is deleted when the calling test ends (helpers.TenantAdmin
// registers the cleanup). A unique ID avoids collision across parallel test
// runs.
//
// Returns true when a volume pool is configured.
//
// The probe init runs under a tenant-admin bearer for the probe tenant:
// barrier init is a tenant-barrier mutation and system-tenant callers are
// denied (403) before the volume-pool check would ever be reached.
func volumePoolAvailable(t *testing.T) bool {
	t.Helper()
	probeTenantID := fmt.Sprintf("tb-probe-%d", time.Now().UnixNano())
	probeBearer := tenantAdminBearer(t, probeTenantID)

	ctx, cancel := context.WithTimeout(context.Background(), restTimeout)
	defer cancel()

	status, _, body, err := initTenantBarrier(ctx, probeTenantID, probeBearer, tenantBarrierInitReq{
		Strategy:   "passphrase",
		Passphrase: []byte("probe-passphrase"),
	})
	if err != nil {
		t.Logf("volumePoolAvailable: probe init network error (treating as absent): %v", err)
		return false
	}
	if status == http.StatusNoContent || status == http.StatusOK {
		t.Logf("volumePoolAvailable: probe init succeeded (status=%d) → pool is configured", status)
		return true
	}
	// Surface the error body for diagnostics, then check for the canonical sentinels.
	bodyStr := strings.ToLower(string(body))
	t.Logf("volumePoolAvailable: probe init returned status=%d body=%s", status, body)
	// qrdb's fail-closed tenant service rejects every per-tenant barrier verb
	// with tenant.ErrBarrierNotEnabled when the node's seal subsystem is
	// disabled. That is strictly stronger than "no volume pool": no
	// cryptographic strategy can work at all, so the probe must report
	// not-available instead of mis-classifying the failure as pool presence.
	if strings.Contains(bodyStr, "barrier not enabled") ||
		strings.Contains(bodyStr, "seal subsystem disabled") {
		t.Logf("volumePoolAvailable: the cluster's seal subsystem is DISABLED — " +
			"per-tenant barriers are unavailable on this cluster; run this suite " +
			"against the seal-enabled harness (make integration-test-tenantbarrier)")
		return false
	}
	return !strings.Contains(bodyStr, "volume pool not configured") &&
		!strings.Contains(bodyStr, "pool not configured")
}

// =============================================================================
// Assertion helpers
// =============================================================================

// assertBarrierStatus fetches the barrier status for tenantID and asserts the
// expected (sealed, initialized, strategy) tuple. Pass expectedStrategy=""
// to skip the strategy assertion.
func assertBarrierStatus(t *testing.T, ctx context.Context, tenantID, bearer string,
	wantSealed bool, wantInitialized bool, wantStrategy string) *tenantBarrierStatusResp {
	t.Helper()
	status, resp, body, err := statusTenantBarrier(ctx, tenantID, bearer)
	require.NoErrorf(t, err, "assertBarrierStatus %s: network error", tenantID)
	require.Equalf(t, http.StatusOK, status,
		"assertBarrierStatus %s: expected 200 got %d body=%s", tenantID, status, body)
	require.NotNilf(t, resp, "assertBarrierStatus %s: nil response", tenantID)

	if resp.Sealed != wantSealed {
		t.Errorf("assertBarrierStatus %s: sealed=%v want %v (body=%s)", tenantID, resp.Sealed, wantSealed, body)
	}
	if resp.Initialized != wantInitialized {
		t.Errorf("assertBarrierStatus %s: initialized=%v want %v (body=%s)", tenantID, resp.Initialized, wantInitialized, body)
	}
	if wantStrategy != "" && resp.Strategy != wantStrategy {
		t.Errorf("assertBarrierStatus %s: strategy=%q want %q (body=%s)", tenantID, resp.Strategy, wantStrategy, body)
	}
	return resp
}

// =============================================================================
// encodedKey converts a plaintext passphrase to the base64 encoding that the
// REST unseal body expects.
// =============================================================================

func encodedKey(passphrase string) []byte {
	return []byte(base64.StdEncoding.EncodeToString([]byte(passphrase)))
}
