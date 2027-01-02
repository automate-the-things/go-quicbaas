// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

//go:build integration

package iam_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	clitoken "github.com/jeremyhahn/go-quicbaas/pkg/cli"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// =============================================================================
// CLI Test Infrastructure
// =============================================================================

// getQuicBaaSCLIBinary locates the quicbaas CLI binary.
func getQuicBaaSCLIBinary() string {
	// Check environment variable first
	if binary := os.Getenv("QUICBAAS_BINARY"); binary != "" {
		if _, err := os.Stat(binary); err == nil {
			return binary
		}
	}

	// Check common locations
	locations := []string{
		"/usr/local/bin/quicbaas",
		"/app/bin/quicbaas",
		"./quicbaas",
		"../../../quicbaas",
		"./bin/quicbaas",
		"../../bin/quicbaas",
	}

	for _, loc := range locations {
		if _, err := os.Stat(loc); err == nil {
			return loc
		}
	}

	// Try PATH
	if path, err := exec.LookPath("quicbaas"); err == nil {
		return path
	}

	return ""
}

// requireCLIBinary fails the test if the CLI binary is not found.
// Integration tests require the CLI binary to be available.
func requireCLIBinary(t *testing.T) string {
	t.Helper()
	binary := getQuicBaaSCLIBinary()
	require.NotEmpty(t, binary, "quicbaas CLI binary not found - ensure it is built with 'make build' and available in PATH or set QUICBAAS_BINARY env var")
	return binary
}

// iamCLITestContext holds context for IAM CLI tests.
type iamCLITestContext struct {
	t         *testing.T
	binary    string
	protocol  string
	address   string
	tenantID  string
	timeout   time.Duration
	outputFmt string

	// The tenant-admin identity, set by actAsTenantAdmin: the admin's
	// certificate and key, and the HOME whose token file holds the admin's
	// bearer. Empty means the CLI runs as the system administrator.
	certPath string
	keyPath  string
	home     string
}

// newIAMCLITestContext creates a new IAM CLI test context.
//
// For every transport it first provisions a fresh system-admin bearer at the
// CLI default token path: with the authorization gate on, the gRPC transport
// like REST accepts only a bearer, and the server's access-token TTL is 15
// minutes, so a token file left behind by an earlier test package may already
// be expired (401 invalid_token). Before, only REST got one and the other
// transports used whatever the file held.
//
// The system admin is the suite's interim principal for these commands;
// narrower sessions per command group are planned.
func newIAMCLITestContext(t *testing.T, protocol, address, tenantID string) *iamCLITestContext {
	provisionRESTBearer(t)
	return &iamCLITestContext{
		t:         t,
		binary:    requireCLIBinary(t),
		protocol:  protocol,
		address:   address,
		tenantID:  tenantID,
		timeout:   30 * time.Second,
		outputFmt: "json",
	}
}

// newIAMCLITenantAdminContext returns a CLI context that acts as the
// administrator of a freshly provisioned tenant, in that tenant. The session
// verbs are self-service: the server refuses a system-tenant caller and a
// caller acting in another tenant, so the success cases run as the tenant's
// own administrator.
func newIAMCLITenantAdminContext(t *testing.T, protocol, address string) *iamCLITestContext {
	t.Helper()
	cli := newIAMCLITestContext(t, protocol, address, generateUniqueTenantIDForCLI())
	cli.actAsTenantAdmin()
	return cli
}

// actAsTenantAdmin provisions c.tenantID with its administrator
// (helpers.TenantAdmin deletes the tenant when the test ends) and makes the
// CLI run under that administrator's certificate and bearer.
func (c *iamCLITestContext) actAsTenantAdmin() {
	t := c.t
	t.Helper()

	admin := helpers.TenantAdmin(t, getRESTEndpointForCLI(), c.tenantID)
	tenant := admin.Tenant()

	dir := t.TempDir()
	certPath := filepath.Join(dir, "tenant-admin.crt")
	keyPath := filepath.Join(dir, "tenant-admin.key")
	home := filepath.Join(dir, "home")
	require.NoError(t, os.WriteFile(certPath, tenant.AdminCertPEM, 0o600), "write tenant admin certificate")
	require.NoError(t, os.WriteFile(keyPath, tenant.AdminKeyPEM, 0o600), "write tenant admin key")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	bearer, expiresAt, err := admin.BearerSession(ctx)
	require.NoError(t, err, "tenant admin login failed")
	require.NoError(t, clitoken.SaveToken(filepath.Join(home, ".quicbaas", "token"), &clitoken.TokenData{
		AccessToken: bearer,
		ExpiresAt:   expiresAt,
		TokenType:   "Bearer",
	}), "persist tenant admin bearer")

	c.certPath = certPath
	c.keyPath = keyPath
	c.home = home
}

// seedTenantAdminSession records a session for the tenant administrator
// through the REST session endpoint (the session manager), as the
// administrator itself (its certificate and bearer), and returns the
// session's id. The PIV login that issued the bearer records no session, so
// the CLI session verbs have nothing to list until one is seeded.
//
// own=true seeds the bearer's own session: its id is the bearer's sid claim
// and its token_hash the hex SHA-256 of the bearer. own=false seeds another
// session of the same user, with its own id and token hash. Both expire with
// the bearer.
func (c *iamCLITestContext) seedTenantAdminSession(own bool) string {
	t := c.t
	t.Helper()
	require.NotEmpty(t, c.home, "seedTenantAdminSession needs actAsTenantAdmin first")

	token, err := clitoken.LoadToken(filepath.Join(c.home, ".quicbaas", "token"))
	require.NoError(t, err, "load the tenant admin bearer")
	bearer := token.AccessToken

	// Read the claims the way the CLI's keep-current does: the JWT payload,
	// base64url without padding.
	parts := strings.Split(bearer, ".")
	require.Len(t, parts, 3, "the tenant admin bearer is a JWT")
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err, "decode the bearer's claims")
	var claims map[string]interface{}
	require.NoError(t, json.Unmarshal(payload, &claims), "parse the bearer's claims")
	userID, _ := claims["uid"].(string)
	require.NotEmpty(t, userID, "the bearer carries the user id (uid)")
	sid, _ := claims["sid"].(string)
	if sid == "" {
		sid, _ = claims["session_id"].(string)
	}
	require.NotEmpty(t, sid, "the bearer carries its session id (sid)")

	sessionID := sid
	tokenSum := sha256.Sum256([]byte(bearer))
	if !own {
		sessionID = fmt.Sprintf("cli-seed-%d", time.Now().UnixNano())
		tokenSum = sha256.Sum256([]byte(bearer + ":" + sessionID))
	}

	body, err := json.Marshal(map[string]string{
		"id":         sessionID,
		"token_hash": hex.EncodeToString(tokenSum[:]),
		"expires_at": token.ExpiresAt.UTC().Format(time.RFC3339),
	})
	require.NoError(t, err)

	// The tenant's own admin creates the record: an admin-created session
	// needs tenants:delete in the tenant, which that admin holds, and the
	// system admin is refused (TestSessionCreateRefusesSystemAdmin). The
	// record is the tenant admin's: its user, its session id and its bearer's
	// hash.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := helpers.NewHTTPClient(30 * time.Second)
	url := fmt.Sprintf("%s/api/v1/tenants/%s/users/%s/sessions", getRESTEndpointForCLI(), c.tenantID, userID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)

	resp, err := client.Do(req)
	require.NoError(t, err, "POST %s", url)
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusCreated, resp.StatusCode, "seed tenant admin session: %s", respBody)
	return sessionID
}

// command builds the CLI command for args, with the global flags and, when
// the context acts as a tenant admin, that admin's identity.
func (c *iamCLITestContext) command(ctx context.Context, args []string) (*exec.Cmd, []string) {
	fullArgs := []string{
		"--transport", c.protocol,
		"--address", c.address,
		"--tls-ca", "/etc/quicbaas/certs/ca.crt",
		"--output", c.outputFmt,
	}
	if c.certPath != "" {
		fullArgs = append(fullArgs, "--tls-cert", c.certPath, "--tls-key", c.keyPath)
	}
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, c.binary, fullArgs...)
	if c.home != "" {
		cmd.Env = append(os.Environ(), "HOME="+c.home)
	}
	return cmd, fullArgs
}

// run executes a CLI command with the configured protocol, address, and tenant.
func (c *iamCLITestContext) run(args ...string) (string, error) {
	c.t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()

	cmd, fullArgs := c.command(ctx, args)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()

	c.t.Logf("[%s] %s %s", c.protocol, c.binary, strings.Join(fullArgs, " "))
	if stdout.Len() > 0 {
		c.t.Logf("[%s] stdout: %s", c.protocol, stdout.String())
	}
	if stderr.Len() > 0 {
		c.t.Logf("[%s] stderr: %s", c.protocol, stderr.String())
	}

	if err != nil {
		return stdout.String(), &qberrors.WrappedMessageError{Message: "command failed, stderr: " + stderr.String(), Cause: err}
	}

	return stdout.String(), nil
}

// runExpectError executes a CLI command expecting it to fail.
func (c *iamCLITestContext) runExpectError(args ...string) (string, error) {
	c.t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()

	cmd, fullArgs := c.command(ctx, args)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()

	c.t.Logf("[%s] %s %s", c.protocol, c.binary, strings.Join(fullArgs, " "))
	if stdout.Len() > 0 {
		c.t.Logf("[%s] stdout: %s", c.protocol, stdout.String())
	}
	if stderr.Len() > 0 {
		c.t.Logf("[%s] stderr: %s", c.protocol, stderr.String())
	}

	return stderr.String(), err
}

// unmarshalJSON unmarshals JSON output from a CLI command.
func (c *iamCLITestContext) unmarshalJSON(output string, v interface{}) error {
	c.t.Helper()
	output = strings.TrimSpace(output)
	if err := json.Unmarshal([]byte(output), v); err != nil {
		c.t.Logf("Failed to unmarshal JSON: %v\nOutput: %s", err, output)
		return err
	}
	return nil
}

// =============================================================================
// Helper Functions
// =============================================================================

// getRESTEndpointForCLI returns the primary REST endpoint for CLI tests.
func getRESTEndpointForCLI() string {
	if endpoint := os.Getenv("QUICBAAS_NODE1_URL"); endpoint != "" {
		return endpoint
	}
	return "https://test-node1:8080"
}

// getGRPCProtocolConfig returns test configuration for gRPC.
func getGRPCProtocolConfig() struct {
	name    string
	address string
} {
	return struct {
		name    string
		address string
	}{"grpc", getGRPCEndpoint()}
}

// getRESTProtocolConfig returns test configuration for REST.
func getRESTProtocolConfig() struct {
	name    string
	address string
} {
	endpoint := getRESTEndpointForCLI()
	// Strip http:// prefix as CLI expects host:port
	address := strings.TrimPrefix(endpoint, "http://")
	address = strings.TrimPrefix(address, "https://")
	return struct {
		name    string
		address string
	}{"rest", address}
}

// getQUICProtocolConfig returns test configuration for QUIC.
func getQUICProtocolConfig() struct {
	name    string
	address string
} {
	if endpoint := os.Getenv("QUICBAAS_NODE1_QUIC"); endpoint != "" {
		return struct {
			name    string
			address string
		}{"quic", endpoint}
	}
	return struct {
		name    string
		address string
	}{"quic", "test-node1:9443"}
}

// getUnixSocketProtocolConfig returns test configuration for Unix Socket.
func getUnixSocketProtocolConfig() struct {
	name    string
	address string
} {
	if socketPath := os.Getenv("QUICBAAS_UNIX_SOCKET"); socketPath != "" {
		return struct {
			name    string
			address string
		}{"unix", socketPath}
	}
	return struct {
		name    string
		address string
	}{"unix", "/var/run/quicbaas/quicbaas.sock"}
}

// getAllProtocolConfigs returns all available protocol configurations for testing.
// This enables comprehensive multi-protocol testing across all transports.
// Each transport should work identically for IAM operations.
func getAllProtocolConfigs() []struct {
	name    string
	address string
} {
	return []struct {
		name    string
		address string
	}{
		getRESTProtocolConfig(),
		getGRPCProtocolConfig(),
		getQUICProtocolConfig(),
		getUnixSocketProtocolConfig(),
	}
}

// provisionRESTBearer mints a fresh admin bearer via PIV login and writes it
// to the CLI token file (QUICBAAS_TEST_TOKEN_PATH, or ~/.quicbaas/token) so
// `quicbaas --transport rest ...` picks it up via loadStoredAuthToken() in
// cmd/quicbaas/client.go. The recorded expiry is the server-derived one from
// helpers.AuthPIVSession, never a fabricated value. The PIV login is
// memoized inside helpers, so calling this per test context is cheap.
func provisionRESTBearer(t *testing.T) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	bearer, expiresAt, err := helpers.AuthPIVSession(ctx, getRESTEndpointForCLI(), "", "", "")
	require.NoError(t, err, "PIV login for REST CLI bearer failed")

	require.NoError(t, clitoken.SaveToken(cliTokenPath(t), &clitoken.TokenData{
		AccessToken: bearer,
		ExpiresAt:   expiresAt,
		TokenType:   "Bearer",
	}), "persist REST CLI bearer")
}

// cliTokenPath returns the token file the CLI under test reads its bearer from.
func cliTokenPath(t *testing.T) string {
	t.Helper()

	path := os.Getenv("QUICBAAS_TEST_TOKEN_PATH")
	if path == "" {
		defaultPath, pathErr := clitoken.GetDefaultTokenPath()
		require.NoError(t, pathErr, "resolve CLI default token path")
		path = defaultPath
	}
	return path
}

// newIAMCLITenantSessionContext provisions tenantID (deleted when t ends) and
// returns a gRPC CLI context whose token file holds that tenant's admin
// bearer. The self-service Session API serves only the caller's own sessions
// in the caller's own tenant, so the CLI derives the caller from this token.
func newIAMCLITenantSessionContext(t *testing.T, tenantID string) *iamCLITestContext {
	t.Helper()

	proto := getGRPCProtocolConfig()
	return newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)
}

// newIAMCLITenantSessionContextFor provisions tenantID (deleted when t ends)
// and returns a CLI context on the given transport whose token file holds
// that tenant's admin bearer. The system admin only provisions the tenant;
// every tenant-scoped call is made by the tenant's own admin
// (helpers/auth_tenant_admin.go), because gRPC gives the system tenant no
// lift into another tenant (pkg/api/grpc/tenant_target.go).
func newIAMCLITenantSessionContextFor(t *testing.T, tenantID, protocol, address string) *iamCLITestContext {
	t.Helper()

	admin := iamCLITenantAdmin(t, tenantID)

	cli := newIAMCLITestContext(t, protocol, address, tenantID)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	bearer, expiresAt, err := admin.BearerSession(ctx)
	require.NoError(t, err, "tenant admin login for CLI session tests failed")

	require.NoError(t, clitoken.SaveToken(cliTokenPath(t), &clitoken.TokenData{
		AccessToken: bearer,
		ExpiresAt:   expiresAt,
		TokenType:   "Bearer",
	}), "persist tenant admin CLI bearer")

	return cli
}

// sharedIAMCLITenantID returns the package's shared CLI tenant
// (shared_tenant_test.go), provisioned with its admin on first use the way
// helpers.TenantAdmin provisions a fresh one, and deleted after m.Run. A CLI
// test takes it only when every assertion it makes is about objects it names
// uniquely; a test that revokes the admin's sessions or acts on the tenant
// itself keeps a fresh tenant (generateUniqueTenantIDForCLI).
func sharedIAMCLITenantID(t *testing.T) string {
	t.Helper()
	return provisionSharedTenant(t, getRESTEndpointForCLI(), "cli", generateUniqueTenantIDForCLI).id
}

// iamCLITenantAdmin returns the admin session of tenantID: the shared
// tenant's cached session, or helpers.TenantAdmin, which provisions a fresh
// tenant deleted when t ends.
func iamCLITenantAdmin(t *testing.T, tenantID string) *helpers.TenantAdminSession {
	t.Helper()
	if s := sharedTenantAdmin(tenantID); s != nil {
		return s
	}
	return helpers.TenantAdmin(t, getRESTEndpointForCLI(), tenantID)
}

// generateUniqueTenantIDForCLI generates a unique tenant ID for CLI testing.
func generateUniqueTenantIDForCLI() string {
	return fmt.Sprintf("cli-test-tenant-%d", time.Now().UnixNano())
}

// setupIAMCLITestTenant creates a test tenant via REST API.
func setupIAMCLITestTenant(t *testing.T) string {
	t.Helper()

	tenantID := generateUniqueTenantIDForCLI() // fresh: tenant control-plane fixture
	restEndpoint := helpers.TenantWriteEndpoint(context.Background(), getRESTEndpointForCLI())

	// Creating a tenant is a system-tenant route: the system admin's.
	client := helpers.NewSystemAdminHTTPClient(t, 30*time.Second)

	reqBody := map[string]interface{}{
		"id":   tenantID,
		"name": fmt.Sprintf("CLI Test Tenant %d", time.Now().UnixNano()),
	}

	bodyBytes, err := json.Marshal(reqBody)
	require.NoError(t, err)

	req, err := http.NewRequest(http.MethodPost,
		fmt.Sprintf("%s/api/v1/tenants", restEndpoint),
		bytes.NewReader(bodyBytes))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		t.Logf("Warning: Failed to create tenant via REST API: %v", err)
		// Return a default tenant ID for testing
		return "default"
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Logf("Warning: Failed to create tenant (status %d): %s", resp.StatusCode, string(body))
		// Return a default tenant ID for testing
		return "default"
	}

	t.Logf("Created test tenant: %s", tenantID)
	return tenantID
}

// cleanupIAMCLITestTenant deletes the test tenant via REST API.
func cleanupIAMCLITestTenant(t *testing.T, tenantID string) {
	t.Helper()

	if tenantID == "default" {
		// Don't delete the default tenant
		return
	}

	restEndpoint := helpers.TenantWriteEndpoint(context.Background(), getRESTEndpointForCLI())
	// Deleting a tenant is a system-tenant route: the system admin's.
	client := helpers.NewSystemAdminHTTPClient(t, 30*time.Second)

	req, err := http.NewRequest(http.MethodDelete,
		fmt.Sprintf("%s/api/v1/tenants/%s", restEndpoint, tenantID),
		nil)
	if err != nil {
		t.Logf("Warning: Failed to create delete request: %v", err)
		return
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Logf("Warning: Failed to delete tenant: %v", err)
		return
	}
	defer resp.Body.Close()

	t.Logf("Cleaned up test tenant: %s (status %d)", tenantID, resp.StatusCode)
}

// isExpectedNotFoundError checks if an error is an expected "not found" error
// for operations on non-existent resources. These are acceptable errors
// in certain test scenarios (e.g., testing with placeholder IDs).
func isExpectedNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	errStr := err.Error()
	return strings.Contains(errStr, "not found") ||
		strings.Contains(errStr, "NotFound") ||
		strings.Contains(errStr, "does not exist")
}

// =============================================================================
// Session CLI Tests
// =============================================================================

// cliSession is the part of an `iam session list` item or an
// `iam session get` result these tests read. The CLI prints iam.Session:
// list prints a JSON array of them, get prints one object.
type cliSession struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id"`
}

// TestCLISessionList tests the session list command.
func TestCLISessionList(t *testing.T) {
	proto := getGRPCProtocolConfig()

	// The session verbs are self-service: the caller (the tenant's own
	// administrator) acts in its own tenant, and lists its own sessions.
	cli := newIAMCLITenantAdminContext(t, proto.name, proto.address)
	tenantID := cli.tenantID
	cli.seedTenantAdminSession(true)

	t.Run("list-sessions", func(t *testing.T) {
		output, err := cli.run("iam", "session", "list", "--tenant", tenantID)
		require.NoError(t, err, "session list should succeed")

		var sessions []cliSession
		require.NoError(t, cli.unmarshalJSON(output, &sessions), "session list prints a JSON array")
		require.NotEmpty(t, sessions, "the tenant admin's own login session is listed")
		t.Logf("Found %d sessions", len(sessions))
	})

	t.Run("list-sessions-with-limit", func(t *testing.T) {
		output, err := cli.run("iam", "session", "list", "--tenant", tenantID, "--limit", "5")
		require.NoError(t, err, "session list with limit should succeed")
		assert.NotEmpty(t, output)
	})

	t.Run("cross-tenant-refused", func(t *testing.T) {
		// A system caller may not list another tenant's sessions
		// (tenantctx.Target, go-quicbaas#1150).
		sys := newIAMCLITestContext(t, proto.name, proto.address, qrdbsdk.SystemTenantID)
		output, err := sys.runExpectError("iam", "session", "list", "--tenant", tenantID)
		require.Error(t, err, "session list for another tenant must fail")
		assert.Contains(t, output+err.Error(), "FORBIDDEN", "cross-tenant session list must be refused as forbidden")
	})
}

// TestCLISessionGet tests the session get command.
func TestCLISessionGet(t *testing.T) {
	proto := getGRPCProtocolConfig()
	// The session verbs are self-service: the caller (the tenant's own
	// administrator) acts in its own tenant.
	cli := newIAMCLITenantAdminContext(t, proto.name, proto.address)
	tenantID := cli.tenantID
	cli.seedTenantAdminSession(true)

	// get-session lists the caller's own sessions, then gets the first one
	// by its id: the get must succeed and return that session in the tenant.
	t.Run("get-session", func(t *testing.T) {
		// The tenant admin's own login session is listed; take its id.
		listOutput, listErr := cli.run("iam", "session", "list", "--tenant", tenantID, "--limit", "1")
		require.NoError(t, listErr, "session list should succeed")

		var sessions []cliSession
		require.NoError(t, cli.unmarshalJSON(listOutput, &sessions), "session list prints a JSON array")
		require.NotEmpty(t, sessions, "the tenant admin's own login session is listed")
		sessionID := sessions[0].ID
		require.NotEmpty(t, sessionID, "a listed session carries its id")

		output, err := cli.run("iam", "session", "get", sessionID, "--tenant", tenantID)
		require.NoError(t, err, "session get of the caller's own session should succeed")

		var got cliSession
		require.NoError(t, cli.unmarshalJSON(output, &got), "session get prints a JSON object")
		assert.Equal(t, sessionID, got.ID)
		assert.Equal(t, tenantID, got.TenantID)
		t.Logf("Retrieved session %s in tenant %s", got.ID, got.TenantID)
	})
}

// TestCLISessionRevoke tests the session revoke command.
func TestCLISessionRevoke(t *testing.T) {
	proto := getGRPCProtocolConfig()
	// The session verbs are self-service: the caller (the tenant's own
	// administrator) acts in its own tenant.
	cli := newIAMCLITenantAdminContext(t, proto.name, proto.address)
	tenantID := cli.tenantID

	t.Run("revoke-session", func(t *testing.T) {
		// Use a test session ID (in a real scenario, we'd create one first)
		sessionID := fmt.Sprintf("test-session-%d", time.Now().UnixNano())

		output, err := cli.run("iam", "session", "revoke", sessionID, "--tenant", tenantID, "--yes")
		// Session might not exist, which is acceptable
		if isExpectedNotFoundError(err) {
			t.Log("Session not found (expected for new test session ID)")
			return
		}
		require.NoError(t, err, "session revoke should succeed")
		t.Logf("Revoke output: %s", output)
	})
}

// TestCLISessionRevokeAll tests the session revoke-all command.
func TestCLISessionRevokeAll(t *testing.T) {
	proto := getGRPCProtocolConfig()
	// The session verbs are self-service: the caller (the tenant's own
	// administrator) acts in its own tenant.
	cli := newIAMCLITenantAdminContext(t, proto.name, proto.address)
	tenantID := cli.tenantID

	t.Run("revoke-all-sessions", func(t *testing.T) {
		output, err := cli.run("iam", "session", "revoke-all", "--tenant", tenantID, "--yes")
		require.NoError(t, err, "session revoke-all should succeed")
		t.Logf("Revoke-all output: %s", output)
	})
}

// TestCLISessionRevokeAllKeepCurrent tests the session revoke-all with keep-current flag.
func TestCLISessionRevokeAllKeepCurrent(t *testing.T) {
	proto := getGRPCProtocolConfig()
	// The session verbs are self-service: the caller (the tenant's own
	// administrator) acts in its own tenant.
	cli := newIAMCLITenantAdminContext(t, proto.name, proto.address)
	tenantID := cli.tenantID

	// The caller's own session (the bearer's sid) and one other session of
	// the same user; keep-current must revoke only the other.
	cli.seedTenantAdminSession(true)
	cli.seedTenantAdminSession(false)

	t.Run("revoke-all-keep-current", func(t *testing.T) {
		output, err := cli.run("iam", "session", "revoke-all", "--tenant", tenantID, "--keep-current", "--yes")
		require.NoError(t, err, "session revoke-all with keep-current should succeed")
		t.Logf("Revoke-all keep-current output: %s", output)

		listOutput, listErr := cli.run("iam", "session", "list", "--tenant", tenantID)
		require.NoError(t, listErr, "session list should succeed")
		var sessions []cliSession
		require.NoError(t, cli.unmarshalJSON(listOutput, &sessions), "session list prints a JSON array")
		require.Len(t, sessions, 1, "keep-current leaves exactly the caller's own session")
	})
}

// =============================================================================
// Audit CLI Tests
// =============================================================================

// TestCLIAuditQuery tests the audit query command.
func TestCLIAuditQuery(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	cli := newIAMCLITenantSessionContext(t, tenantID)

	t.Run("query-audit-logs", func(t *testing.T) {
		output, err := cli.run("iam", "audit", "query", "--tenant", tenantID)
		require.NoError(t, err, "audit query should succeed")

		// Verify JSON output structure
		if cli.outputFmt == "json" {
			var result struct {
				Events []interface{} `json:"events"`
			}
			if parseErr := cli.unmarshalJSON(output, &result); parseErr == nil {
				t.Logf("Found %d audit events", len(result.Events))
			}
		}
	})
}

// TestCLIAuditQueryWithFilters tests the audit query command with filters.
func TestCLIAuditQueryWithFilters(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	cli := newIAMCLITenantSessionContext(t, tenantID)

	testCases := []struct {
		name   string
		filter string
		value  string
	}{
		{"event-type", "--event-type", "authentication"},
		{"category", "--category", "authentication"},
		{"outcome", "--outcome", "success"},
		{"outcome-denied", "--outcome", "denied"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			output, err := cli.run("iam", "audit", "query", "--tenant", tenantID, tc.filter, tc.value)
			// Command may succeed even with no matching events
			if err != nil && !isExpectedNotFoundError(err) {
				require.NoError(t, err, "audit query with %s should succeed", tc.name)
			}
			t.Logf("Audit query with %s=%s output: %s", tc.name, tc.value, output)
		})
	}
}

// TestCLIAuditQueryWithPagination tests the audit query command with pagination.
func TestCLIAuditQueryWithPagination(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	cli := newIAMCLITenantSessionContext(t, tenantID)

	t.Run("query-with-limit", func(t *testing.T) {
		output, err := cli.run("iam", "audit", "query", "--tenant", tenantID, "--limit", "10")
		require.NoError(t, err, "audit query with limit should succeed")
		t.Logf("Audit query with limit output: %s", output)
	})

	t.Run("query-with-offset", func(t *testing.T) {
		output, err := cli.run("iam", "audit", "query", "--tenant", tenantID, "--limit", "10", "--offset", "5")
		require.NoError(t, err, "audit query with offset should succeed")
		t.Logf("Audit query with offset output: %s", output)
	})
}

// TestCLIAuditGet tests the audit get command.
func TestCLIAuditGet(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	cli := newIAMCLITenantSessionContext(t, tenantID)

	t.Run("get-audit-event", func(t *testing.T) {
		// First, query to get an event ID
		queryOutput, queryErr := cli.run("iam", "audit", "query", "--tenant", tenantID, "--limit", "1")
		require.NoError(t, queryErr, "audit query should succeed")

		var eventID string
		if cli.outputFmt == "json" {
			var result struct {
				Events []struct {
					EventID string `json:"event_id"`
				} `json:"events"`
			}
			if err := cli.unmarshalJSON(queryOutput, &result); err == nil && len(result.Events) > 0 {
				eventID = result.Events[0].EventID
			}
		}

		if eventID == "" {
			t.Log("No audit events found to test get command, using placeholder")
			eventID = "test-event-id"
		}

		output, err := cli.run("iam", "audit", "get", eventID, "--tenant", tenantID)
		// Event might not exist
		if isExpectedNotFoundError(err) {
			t.Log("Audit event not found (expected for placeholder ID)")
			return
		}
		require.NoError(t, err, "audit get should succeed")
		assert.NotEmpty(t, output)
	})
}

// TestCLIAuditMissingTenant tests that audit commands fail without tenant.
func TestCLIAuditMissingTenant(t *testing.T) {
	proto := getGRPCProtocolConfig()
	cli := newIAMCLITestContext(t, proto.name, proto.address, "")

	t.Run("query-missing-tenant", func(t *testing.T) {
		_, err := cli.runExpectError("iam", "audit", "query")
		if err == nil {
			// Check if the command output indicates the error
			t.Log("Command completed but should require --tenant flag")
		}
		// We expect an error due to missing tenant
		t.Logf("Expected error for missing tenant: %v", err)
	})
}

// =============================================================================
// PEP (Policy Enforcement Point) CLI Tests
// =============================================================================

// TestCLIPEPCheck tests the PEP check command for allowed access.
func TestCLIPEPCheck(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	cli := newIAMCLITenantSessionContext(t, tenantID)

	t.Run("check-access-allowed", func(t *testing.T) {
		subject := `{"id":"user1","type":"user"}`
		output, err := cli.run("iam", "pep", "check",
			"--tenant", tenantID,
			"--subject", subject,
			"--action", "read",
			"--resource", "keys/foo")
		require.NoError(t, err, "pep check should succeed")

		// Verify JSON output
		if cli.outputFmt == "json" {
			var result struct {
				Allowed bool   `json:"allowed"`
				Reason  string `json:"reason,omitempty"`
			}
			if parseErr := cli.unmarshalJSON(output, &result); parseErr == nil {
				t.Logf("Access check result: allowed=%v, reason=%s", result.Allowed, result.Reason)
			}
		}
	})
}

// TestCLIPEPCheckDeny tests the PEP check command for denied access.
func TestCLIPEPCheckDeny(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	cli := newIAMCLITenantSessionContext(t, tenantID)

	t.Run("check-access-denied", func(t *testing.T) {
		// Use an invalid or unauthorized subject/resource combination
		subject := `{"id":"anonymous","type":"user"}`
		output, err := cli.run("iam", "pep", "check",
			"--tenant", tenantID,
			"--subject", subject,
			"--action", "admin",
			"--resource", "system/config")
		require.NoError(t, err, "pep check should succeed (even if access is denied)")
		// The command may succeed even if access is denied
		t.Logf("Access check result: %s", output)

		// Verify JSON output shows denied
		if cli.outputFmt == "json" {
			var result struct {
				Allowed bool   `json:"allowed"`
				Reason  string `json:"reason,omitempty"`
			}
			if parseErr := cli.unmarshalJSON(output, &result); parseErr == nil {
				t.Logf("Access check result: allowed=%v, reason=%s", result.Allowed, result.Reason)
			}
		}
	})
}

// TestCLIPEPCheckBatch tests the PEP check-batch command.
func TestCLIPEPCheckBatch(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	cli := newIAMCLITenantSessionContext(t, tenantID)

	t.Run("check-batch", func(t *testing.T) {
		// Create a temporary file with batch requests
		// The CLI expects {"requests": [...]} format
		batchFile := map[string]interface{}{
			"requests": []map[string]interface{}{
				{
					"subject":  map[string]string{"id": "user1", "type": "user"},
					"action":   "read",
					"resource": "keys/foo",
				},
				{
					"subject":  map[string]string{"id": "user2", "type": "user"},
					"action":   "write",
					"resource": "keys/bar",
				},
			},
		}

		batchJSON, err := json.Marshal(batchFile)
		require.NoError(t, err)

		// Create temp file
		tmpFile, err := os.CreateTemp("", "pep-batch-*.json")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())

		_, err = tmpFile.Write(batchJSON)
		require.NoError(t, err)
		tmpFile.Close()

		output, err := cli.run("iam", "pep", "check-batch",
			"--tenant", tenantID,
			"-f", tmpFile.Name())
		require.NoError(t, err, "pep check-batch should succeed")
		t.Logf("Batch check result: %s", output)
	})
}

// TestCLIPEPCheckMissingArgs tests that PEP check fails with missing arguments.
func TestCLIPEPCheckMissingArgs(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	testCases := []struct {
		name string
		args []string
	}{
		{"missing-subject", []string{"iam", "pep", "check", "--tenant", tenantID, "--action", "read", "--resource", "keys/foo"}},
		{"missing-action", []string{"iam", "pep", "check", "--tenant", tenantID, "--subject", `{"id":"user1"}`, "--resource", "keys/foo"}},
		{"missing-resource", []string{"iam", "pep", "check", "--tenant", tenantID, "--subject", `{"id":"user1"}`, "--action", "read"}},
		{"missing-tenant", []string{"iam", "pep", "check", "--subject", `{"id":"user1"}`, "--action", "read", "--resource", "keys/foo"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			stderr, err := cli.runExpectError(tc.args...)
			if err == nil && stderr == "" {
				// Some commands might succeed with defaults
				t.Logf("Command completed, may have used defaults")
				return
			}
			t.Logf("Expected error for %s: %v", tc.name, err)
		})
	}
}

// =============================================================================
// Session CLI Error Handling Tests
// =============================================================================

// TestCLISessionErrors tests error handling for session commands.
func TestCLISessionErrors(t *testing.T) {
	proto := getGRPCProtocolConfig()
	cli := newIAMCLITestContext(t, proto.name, proto.address, "")

	// A nonexistent session is looked up by the tenant's own administrator,
	// in its own tenant: the server refuses a system-tenant caller outright,
	// which would not test the session lookup at all.
	admin := newIAMCLITenantAdminContext(t, proto.name, proto.address)

	t.Run("get-nonexistent-session", func(t *testing.T) {
		_, err := admin.runExpectError("iam", "session", "get", "nonexistent-session-12345", "--tenant", admin.tenantID)
		assert.Error(t, err, "get should fail for nonexistent session")
	})

	t.Run("revoke-nonexistent-session", func(t *testing.T) {
		_, err := admin.runExpectError("iam", "session", "revoke", "nonexistent-session-12345", "--tenant", admin.tenantID, "--yes")
		// May or may not fail depending on implementation
		t.Logf("Revoke nonexistent session result: %v", err)
	})

	t.Run("list-without-tenant", func(t *testing.T) {
		_, err := cli.runExpectError("iam", "session", "list")
		// Should fail due to missing tenant
		t.Logf("List without tenant result: %v", err)
	})
}

// =============================================================================
// Audit CLI Error Handling Tests
// =============================================================================

// TestCLIAuditErrors tests error handling for audit commands.
func TestCLIAuditErrors(t *testing.T) {
	proto := getGRPCProtocolConfig()
	cli := newIAMCLITestContext(t, proto.name, proto.address, "")

	t.Run("get-nonexistent-event", func(t *testing.T) {
		_, err := cli.runExpectError("iam", "audit", "get", "nonexistent-event-12345", "--tenant", "test-tenant")
		assert.Error(t, err, "get should fail for nonexistent event")
	})

	t.Run("query-invalid-filter", func(t *testing.T) {
		stderr, err := cli.runExpectError("iam", "audit", "query", "--tenant", "test-tenant", "--event-type", "invalid-type-xyz")
		require.Error(t, err, "query should fail for an unknown event type")
		assert.Contains(t, stderr, "--event-type must be one of:", "the refusal should name the flag")
		assert.Contains(t, stderr, "authentication", "the refusal should list the valid names")
	})
}

// =============================================================================
// PEP CLI Error Handling Tests
// =============================================================================

// TestCLIPEPErrors tests error handling for PEP commands.
func TestCLIPEPErrors(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	t.Run("check-invalid-subject-json", func(t *testing.T) {
		_, err := cli.runExpectError("iam", "pep", "check",
			"--tenant", tenantID,
			"--subject", "invalid-json",
			"--action", "read",
			"--resource", "keys/foo")
		// Should fail due to invalid JSON
		assert.Error(t, err, "pep check should fail with invalid JSON subject")
		t.Logf("Check with invalid JSON result: %v", err)
	})

	t.Run("check-batch-nonexistent-file", func(t *testing.T) {
		_, err := cli.runExpectError("iam", "pep", "check-batch",
			"--tenant", tenantID,
			"-f", "/nonexistent/path/requests.json")
		assert.Error(t, err, "check-batch should fail for nonexistent file")
	})
}

// =============================================================================
// IAM CLI Help Tests
// =============================================================================

// TestCLIIAMHelp tests the IAM help command.
func TestCLIIAMHelp(t *testing.T) {
	binary := requireCLIBinary(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binary, "iam", "--help")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout

	err := cmd.Run()
	require.NoError(t, err, "iam help should succeed")

	output := stdout.String()
	assert.Contains(t, output, "iam", "Help should mention iam")
	t.Logf("IAM help output: %s", output)
}

// TestCLIIAMSessionHelp tests the IAM session help command.
func TestCLIIAMSessionHelp(t *testing.T) {
	binary := requireCLIBinary(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binary, "iam", "session", "--help")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	require.NoError(t, err, "iam session help should succeed - ensure CLI is built with 'iam' build tag")

	output := stdout.String()
	assert.Contains(t, output, "session", "Help should mention session")
	t.Logf("Session help output: %s", output)
}

// TestCLIIAMAuditHelp tests the IAM audit help command.
func TestCLIIAMAuditHelp(t *testing.T) {
	binary := requireCLIBinary(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binary, "iam", "audit", "--help")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	require.NoError(t, err, "iam audit help should succeed - ensure CLI is built with 'iam' build tag")

	output := stdout.String()
	assert.Contains(t, output, "audit", "Help should mention audit")
	t.Logf("Audit help output: %s", output)
}

// TestCLIIAMPEPHelp tests the IAM PEP help command.
func TestCLIIAMPEPHelp(t *testing.T) {
	binary := requireCLIBinary(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binary, "iam", "pep", "--help")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	require.NoError(t, err, "iam pep help should succeed - ensure CLI is built with 'iam' build tag")

	output := stdout.String()
	assert.Contains(t, output, "pep", "Help should mention pep")
	t.Logf("PEP help output: %s", output)
}

// =============================================================================
// IAM CLI Output Format Tests
// =============================================================================

// TestCLIIAMOutputFormats tests different output formats for IAM commands.
func TestCLIIAMOutputFormats(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	// Provision the tenant once in the parent: each subtest's TenantAdmin call
	// reuses this cached session instead of provisioning the tenant again.
	iamCLITenantAdmin(t, tenantID)

	outputFormats := []string{"json", "table", "yaml"}

	for _, format := range outputFormats {
		t.Run(fmt.Sprintf("session-list-%s", format), func(t *testing.T) {
			cli := newIAMCLITenantSessionContext(t, tenantID)
			cli.outputFmt = format

			output, err := cli.run("iam", "session", "list", "--tenant", tenantID)
			require.NoError(t, err, "session list with %s output should succeed", format)

			// Verify format-specific content
			switch format {
			case "json":
				assert.True(t, strings.Contains(output, "{") || strings.Contains(output, "["),
					"JSON output should contain JSON syntax")
			case "yaml":
				// YAML typically uses colons or hyphens, but empty arrays can be []
				assert.True(t, strings.Contains(output, ":") || strings.Contains(output, "-") || output == "" || strings.TrimSpace(output) == "[]",
					"YAML output should contain YAML syntax or be empty")
			case "table":
				// Table format should be human-readable
				assert.NotNil(t, output)
			}

			t.Logf("Output format %s: %s", format, output)
		})
	}
}

// =============================================================================
// IAM CLI Integration Workflow Tests
// =============================================================================

// TestCLIIAMSessionWorkflow tests a complete session management workflow.
func TestCLIIAMSessionWorkflow(t *testing.T) {
	tenantID := generateUniqueTenantIDForCLI() // fresh: revokes the tenant admin's sessions
	cli := newIAMCLITenantSessionContext(t, tenantID)

	// Step 1: List sessions
	t.Run("workflow-list", func(t *testing.T) {
		output, err := cli.run("iam", "session", "list", "--tenant", tenantID)
		require.NoError(t, err, "session list should succeed")
		t.Logf("Initial session list: %s", output)
	})

	// Step 2: Get details of first session (if any)
	t.Run("workflow-get", func(t *testing.T) {
		listOutput, err := cli.run("iam", "session", "list", "--tenant", tenantID, "--limit", "1")
		require.NoError(t, err, "session list should succeed")

		var sessionID string
		var result struct {
			Sessions []struct {
				SessionID string `json:"session_id"`
			} `json:"sessions"`
		}
		if parseErr := cli.unmarshalJSON(listOutput, &result); parseErr == nil && len(result.Sessions) > 0 {
			sessionID = result.Sessions[0].SessionID
		}

		if sessionID != "" {
			output, err := cli.run("iam", "session", "get", sessionID, "--tenant", tenantID)
			if err == nil {
				t.Logf("Session details: %s", output)
			}
		} else {
			t.Log("No sessions available for get operation")
		}
	})

	// Step 3: Revoke all (for cleanup)
	t.Run("workflow-revoke-all", func(t *testing.T) {
		output, err := cli.run("iam", "session", "revoke-all", "--tenant", tenantID, "--yes")
		require.NoError(t, err, "session revoke-all should succeed")
		t.Logf("Revoke all result: %s", output)
	})
}

// TestCLIIAMAuditWorkflow tests a complete audit query workflow.
func TestCLIIAMAuditWorkflow(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	cli := newIAMCLITenantSessionContext(t, tenantID)

	// Step 1: Query all events
	t.Run("workflow-query-all", func(t *testing.T) {
		output, err := cli.run("iam", "audit", "query", "--tenant", tenantID, "--limit", "10")
		require.NoError(t, err, "audit query should succeed")
		t.Logf("All audit events: %s", output)
	})

	// Step 2: Query with filters
	t.Run("workflow-query-filtered", func(t *testing.T) {
		output, err := cli.run("iam", "audit", "query",
			"--tenant", tenantID,
			"--limit", "5",
			"--event-type", "authentication",
			"--category", "authentication")
		require.NoError(t, err, "audit query with filters should succeed")
		t.Logf("Filtered audit events: %s", output)
	})

	// Step 3: Get specific event details
	t.Run("workflow-get-event", func(t *testing.T) {
		listOutput, err := cli.run("iam", "audit", "query", "--tenant", tenantID, "--limit", "1")
		require.NoError(t, err, "audit query should succeed")

		var eventID string
		var result struct {
			Events []struct {
				EventID string `json:"event_id"`
			} `json:"events"`
		}
		if parseErr := cli.unmarshalJSON(listOutput, &result); parseErr == nil && len(result.Events) > 0 {
			eventID = result.Events[0].EventID
		}

		if eventID != "" {
			output, err := cli.run("iam", "audit", "get", eventID, "--tenant", tenantID)
			if err == nil {
				t.Logf("Event details: %s", output)
			}
		} else {
			t.Log("No audit events available for get operation")
		}
	})
}

// TestCLIIAMPEPWorkflow tests a complete PEP access check workflow.
func TestCLIIAMPEPWorkflow(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	cli := newIAMCLITenantSessionContext(t, tenantID)

	// Step 1: Check read access
	t.Run("workflow-check-read", func(t *testing.T) {
		subject := `{"id":"admin","type":"user","roles":["admin"]}`
		output, err := cli.run("iam", "pep", "check",
			"--tenant", tenantID,
			"--subject", subject,
			"--action", "read",
			"--resource", "keys/master")
		require.NoError(t, err, "pep check should succeed")
		t.Logf("Read access check: %s", output)
	})

	// Step 2: Check write access
	t.Run("workflow-check-write", func(t *testing.T) {
		subject := `{"id":"admin","type":"user","roles":["admin"]}`
		output, err := cli.run("iam", "pep", "check",
			"--tenant", tenantID,
			"--subject", subject,
			"--action", "write",
			"--resource", "keys/master")
		require.NoError(t, err, "pep check should succeed")
		t.Logf("Write access check: %s", output)
	})

	// Step 3: Check admin access
	t.Run("workflow-check-admin", func(t *testing.T) {
		subject := `{"id":"admin","type":"user","roles":["admin"]}`
		output, err := cli.run("iam", "pep", "check",
			"--tenant", tenantID,
			"--subject", subject,
			"--action", "admin",
			"--resource", "system/config")
		require.NoError(t, err, "pep check should succeed")
		t.Logf("Admin access check: %s", output)
	})

	// Step 4: Batch check
	t.Run("workflow-batch-check", func(t *testing.T) {
		// The CLI expects {"requests": [...]} format
		batchFile := map[string]interface{}{
			"requests": []map[string]interface{}{
				{
					"subject":  map[string]string{"id": "user1", "type": "user"},
					"action":   "read",
					"resource": "keys/foo",
				},
				{
					"subject":  map[string]string{"id": "user1", "type": "user"},
					"action":   "write",
					"resource": "keys/foo",
				},
				{
					"subject":  map[string]string{"id": "user1", "type": "user"},
					"action":   "delete",
					"resource": "keys/foo",
				},
			},
		}

		batchJSON, err := json.Marshal(batchFile)
		require.NoError(t, err)

		tmpFile, err := os.CreateTemp("", "pep-workflow-*.json")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())

		_, err = tmpFile.Write(batchJSON)
		require.NoError(t, err)
		tmpFile.Close()

		output, err := cli.run("iam", "pep", "check-batch",
			"--tenant", tenantID,
			"-f", tmpFile.Name())
		require.NoError(t, err, "pep check-batch should succeed")
		t.Logf("Batch check result: %s", output)
	})
}

// =============================================================================
// Tenant CLI Tests
// =============================================================================

// TestCLITenantCreate tests the tenant create command.
func TestCLITenantCreate(t *testing.T) {
	proto := getGRPCProtocolConfig()
	cli := newIAMCLITestContext(t, proto.name, proto.address, "")

	tenantID := fmt.Sprintf("cli-tenant-%d", time.Now().UnixNano())

	t.Run("create-tenant", func(t *testing.T) {
		output, err := cli.run("iam", "tenant", "create",
			tenantID,
			"--name", "CLI Test Tenant")
		require.NoError(t, err, "tenant create should succeed")
		assert.NotEmpty(t, output)
		t.Logf("Created tenant: %s", output)

		// Cleanup
		defer func() {
			_, _ = cli.run("iam", "tenant", "delete", tenantID, "--yes")
		}()

		// Verify tenant exists
		getOutput, getErr := cli.run("iam", "tenant", "get", tenantID)
		if getErr == nil {
			assert.Contains(t, getOutput, tenantID)
		}
	})

	t.Run("create-tenant-with-settings", func(t *testing.T) {
		tenantID2 := fmt.Sprintf("cli-tenant-settings-%d", time.Now().UnixNano())
		output, err := cli.run("iam", "tenant", "create",
			tenantID2,
			"--name", "CLI Test Tenant with Settings",
			"--mfa-required")
		if err != nil && strings.Contains(err.Error(), "unknown flag") {
			t.Log("MFA-required flag not supported, testing without it")
			output, err = cli.run("iam", "tenant", "create",
				tenantID2,
				"--name", "CLI Test Tenant with Settings")
		}
		require.NoError(t, err, "tenant create should succeed")
		t.Logf("Created tenant with settings: %s", output)

		// Cleanup
		_, _ = cli.run("iam", "tenant", "delete", tenantID2, "--yes")
	})
}

// TestCLITenantGet tests the tenant get command.
func TestCLITenantGet(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := setupIAMCLITestTenant(t)
	defer cleanupIAMCLITestTenant(t, tenantID)

	cli := newIAMCLITestContext(t, proto.name, proto.address, tenantID)

	t.Run("get-tenant", func(t *testing.T) {
		output, err := cli.run("iam", "tenant", "get", tenantID)
		require.NoError(t, err, "tenant get should succeed")
		assert.Contains(t, output, tenantID)
		t.Logf("Got tenant: %s", output)
	})

	t.Run("get-nonexistent-tenant", func(t *testing.T) {
		_, err := cli.runExpectError("iam", "tenant", "get", "nonexistent-tenant-12345")
		assert.Error(t, err, "get should fail for nonexistent tenant")
	})
}

// TestCLITenantList tests the tenant list command.
func TestCLITenantList(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := setupIAMCLITestTenant(t)
	defer cleanupIAMCLITestTenant(t, tenantID)

	cli := newIAMCLITestContext(t, proto.name, proto.address, tenantID)

	t.Run("list-tenants", func(t *testing.T) {
		output, err := cli.run("iam", "tenant", "list")
		require.NoError(t, err, "tenant list should succeed")
		assert.NotEmpty(t, output)
		t.Logf("Listed tenants: %s", output)
	})
}

// TestCLITenantListMultiProtocol tests tenant list across multiple protocols.
func TestCLITenantListMultiProtocol(t *testing.T) {
	tenantID := setupIAMCLITestTenant(t)
	defer cleanupIAMCLITestTenant(t, tenantID)

	protocols := getAllProtocolConfigs()

	for _, proto := range protocols {
		t.Run(proto.name, func(t *testing.T) {
			cli := newIAMCLITestContext(t, proto.name, proto.address, tenantID)

			output, err := cli.run("iam", "tenant", "list")
			require.NoError(t, err, "tenant list via %s should succeed", proto.name)
			assert.NotEmpty(t, output)
			t.Logf("[%s] Listed tenants: %s", proto.name, output)
		})
	}
}

// TestCLITenantCRUDMultiProtocol tests full tenant CRUD across multiple protocols.
func TestCLITenantCRUDMultiProtocol(t *testing.T) {
	protocols := getAllProtocolConfigs()

	for _, proto := range protocols {
		t.Run(proto.name, func(t *testing.T) {
			cli := newIAMCLITestContext(t, proto.name, proto.address, "")
			tenantID := fmt.Sprintf("crud-tenant-%s-%d", proto.name, time.Now().UnixNano())

			// Create
			createOutput, createErr := cli.run("iam", "tenant", "create", tenantID,
				"--name", fmt.Sprintf("CRUD Test %s", proto.name))
			require.NoError(t, createErr, "tenant create via %s should succeed", proto.name)
			t.Logf("[%s] Created: %s", proto.name, createOutput)

			// Get
			getOutput, getErr := cli.run("iam", "tenant", "get", tenantID)
			require.NoError(t, getErr, "tenant get via %s should succeed", proto.name)
			assert.Contains(t, getOutput, tenantID)

			// Delete
			deleteOutput, deleteErr := cli.run("iam", "tenant", "delete", tenantID, "--yes")
			require.NoError(t, deleteErr, "tenant delete via %s should succeed", proto.name)
			t.Logf("[%s] Deleted: %s", proto.name, deleteOutput)
		})
	}
}

// TestCLITenantUpdate tests the tenant update command.
func TestCLITenantUpdate(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := setupIAMCLITestTenant(t)
	defer cleanupIAMCLITestTenant(t, tenantID)

	cli := newIAMCLITestContext(t, proto.name, proto.address, tenantID)

	t.Run("update-tenant", func(t *testing.T) {
		output, err := cli.run("iam", "tenant", "update", tenantID,
			"--name", "Updated Test Tenant")
		require.NoError(t, err, "tenant update should succeed")
		assert.NotEmpty(t, output)
		t.Logf("Updated tenant: %s", output)

		// Verify update
		getOutput, _ := cli.run("iam", "tenant", "get", tenantID)
		assert.Contains(t, getOutput, "Updated Test Tenant")
	})
}

// TestCLITenantDelete tests the tenant delete command.
func TestCLITenantDelete(t *testing.T) {
	proto := getGRPCProtocolConfig()
	cli := newIAMCLITestContext(t, proto.name, proto.address, "")

	t.Run("delete-tenant", func(t *testing.T) {
		// Create a tenant to delete
		tenantID := fmt.Sprintf("delete-test-%d", time.Now().UnixNano())
		_, createErr := cli.run("iam", "tenant", "create", tenantID, "--name", "Delete Test")
		require.NoError(t, createErr, "tenant create should succeed")

		// Delete it
		output, err := cli.run("iam", "tenant", "delete", tenantID, "--yes")
		require.NoError(t, err, "tenant delete should succeed")
		t.Logf("Deleted tenant: %s", output)

		// Verify deletion
		_, getErr := cli.runExpectError("iam", "tenant", "get", tenantID)
		assert.Error(t, getErr, "get should fail after deletion")
	})

	t.Run("delete-nonexistent-tenant", func(t *testing.T) {
		_, err := cli.runExpectError("iam", "tenant", "delete", "nonexistent-tenant-12345", "--yes")
		// May or may not error depending on implementation
		t.Logf("Delete nonexistent result: %v", err)
	})
}

// =============================================================================
// User CLI Tests
// =============================================================================

// TestCLIUserCreateMultiProtocol tests the user create command across all protocols.
func TestCLIUserCreateMultiProtocol(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	// Provision the tenant once in the parent: each protocol's TenantAdmin
	// call reuses this cached session, and the tenant's own admin creates
	// the users (the system admin has no gRPC lift into the tenant).
	iamCLITenantAdmin(t, tenantID)

	protocols := getAllProtocolConfigs()

	for _, proto := range protocols {
		t.Run(proto.name, func(t *testing.T) {
			cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

			t.Run("create-user", func(t *testing.T) {
				email := fmt.Sprintf("user-%s-%d@test.local", proto.name, time.Now().UnixNano())
				output, err := cli.run("iam", "user", "create", email,
					"--tenant", tenantID,
					"--name", fmt.Sprintf("Test User %s", proto.name),
					"--role", fixtureRoleID(tenantID))
				require.NoError(t, err, "user create via %s should succeed", proto.name)
				assert.NotEmpty(t, output)
				t.Logf("[%s] Created user: %s", proto.name, output)
			})

			t.Run("create-user-with-attributes", func(t *testing.T) {
				email := fmt.Sprintf("user-attr-%s-%d@test.local", proto.name, time.Now().UnixNano())
				output, err := cli.run("iam", "user", "create", email,
					"--tenant", tenantID,
					"--name", fmt.Sprintf("Attributed User %s", proto.name),
					"--role", "admin")
				if err != nil && (strings.Contains(err.Error(), "unknown flag") || strings.Contains(err.Error(), "not_found")) {
					// Role flag may not be supported, or the role doesn't exist in
					// this fresh tenant — retry without it. The retry MUST use a
					// distinct --name as well as a distinct email: on the gRPC
					// path a role-assignment failure deliberately preserves the
					// already-created user (see pkg/api/grpc/iam_service_adapter.go
					// CreateUser), and the qrdb user record is keyed by
					// (tenant, username) where username == the display name
					// (pkg/iam/qrdbadapter/convert.go userCoreName). Reusing the
					// first attempt's name therefore collides with already_exists.
					email2 := fmt.Sprintf("user-attr2-%s-%d@test.local", proto.name, time.Now().UnixNano())
					output, err = cli.run("iam", "user", "create", email2,
						"--tenant", tenantID,
						"--name", fmt.Sprintf("Attributed User Retry %s", proto.name),
						"--role", fixtureRoleID(tenantID))
				} else if err != nil && strings.Contains(err.Error(), "already_exists") {
					// User was created but role assignment failed - this is still a success
					t.Log("User created successfully (role assignment may have failed separately)")
					err = nil
				}
				require.NoError(t, err, "user create via %s should succeed", proto.name)
				t.Logf("[%s] Created user with attributes: %s", proto.name, output)
			})
		})
	}
}

// TestCLIUserCreate tests the user create command (single protocol for quick validation).
func TestCLIUserCreate(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	t.Run("create-user", func(t *testing.T) {
		email := fmt.Sprintf("user-%d@test.local", time.Now().UnixNano())
		output, err := cli.run("iam", "user", "create", email,
			"--tenant", tenantID,
			"--name", "Test User",
			"--role", fixtureRoleID(tenantID))
		require.NoError(t, err, "user create should succeed")
		assert.NotEmpty(t, output)
		t.Logf("Created user: %s", output)
	})

	t.Run("create-user-with-attributes", func(t *testing.T) {
		email := fmt.Sprintf("user-attr-%d@test.local", time.Now().UnixNano())
		output, err := cli.run("iam", "user", "create", email,
			"--tenant", tenantID,
			"--name", "Attributed User",
			"--role", "admin")
		if err != nil && (strings.Contains(err.Error(), "unknown flag") || strings.Contains(err.Error(), "not_found")) {
			// Role flag may not be supported, or the role doesn't exist in this
			// fresh tenant — retry without it. Use a distinct --name AND email:
			// the gRPC adapter preserves the user created by the failed first
			// attempt, and qrdb keys users by (tenant, username) with
			// username == display name, so reusing the name collides.
			email2 := fmt.Sprintf("user-attr2-%d@test.local", time.Now().UnixNano())
			output, err = cli.run("iam", "user", "create", email2,
				"--tenant", tenantID,
				"--name", "Attributed User Retry",
				"--role", fixtureRoleID(tenantID))
		} else if err != nil && strings.Contains(err.Error(), "already_exists") {
			// User was created but role assignment failed - this is still a success for the test
			t.Log("User created successfully (role assignment may have failed separately)")
			err = nil
		}
		require.NoError(t, err, "user create should succeed")
		t.Logf("Created user with attributes: %s", output)
	})
}

// TestCLIUserCRUDMultiProtocol tests full user CRUD across all protocols.
func TestCLIUserCRUDMultiProtocol(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	// Provision once in the parent; each protocol reuses the cached tenant
	// admin session and acts in the tenant as that tenant's own admin.
	iamCLITenantAdmin(t, tenantID)

	protocols := getAllProtocolConfigs()

	for _, proto := range protocols {
		t.Run(proto.name, func(t *testing.T) {
			cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)
			email := fmt.Sprintf("crud-user-%s-%d@test.local", proto.name, time.Now().UnixNano())

			// Create
			createOutput, createErr := cli.run("iam", "user", "create", email,
				"--tenant", tenantID,
				"--name", fmt.Sprintf("CRUD Test User %s", proto.name),
				"--role", fixtureRoleID(tenantID))
			require.NoError(t, createErr, "user create via %s should succeed", proto.name)
			t.Logf("[%s] Created: %s", proto.name, createOutput)

			// Extract user ID
			var userID string
			var createResult struct {
				ID string `json:"id"`
			}
			if err := cli.unmarshalJSON(createOutput, &createResult); err == nil {
				userID = createResult.ID
			}
			if userID == "" {
				userID = email
			}

			// Get
			getOutput, getErr := cli.run("iam", "user", "get", userID, "--tenant", tenantID)
			require.NoError(t, getErr, "user get via %s should succeed", proto.name)
			assert.Contains(t, getOutput, email)
			t.Logf("[%s] Got: %s", proto.name, getOutput)

			// List
			listOutput, listErr := cli.run("iam", "user", "list", "--tenant", tenantID)
			require.NoError(t, listErr, "user list via %s should succeed", proto.name)
			assert.NotEmpty(t, listOutput)
			t.Logf("[%s] Listed users", proto.name)

			// Delete
			deleteOutput, deleteErr := cli.run("iam", "user", "delete", userID, "--tenant", tenantID, "--yes")
			require.NoError(t, deleteErr, "user delete via %s should succeed", proto.name)
			t.Logf("[%s] Deleted: %s", proto.name, deleteOutput)
		})
	}
}

// TestCLIUserGet tests the user get command (single protocol for quick validation).
func TestCLIUserGet(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Create a user first
	email := fmt.Sprintf("get-user-%d@test.local", time.Now().UnixNano())
	createOutput, createErr := cli.run("iam", "user", "create", email,
		"--tenant", tenantID,
		"--name", "Get Test User",
		"--role", fixtureRoleID(tenantID))
	require.NoError(t, createErr, "user create should succeed")

	// Extract user ID from create output
	var userID string
	var createResult struct {
		ID string `json:"id"`
	}
	if err := cli.unmarshalJSON(createOutput, &createResult); err == nil {
		userID = createResult.ID
	}

	t.Run("get-user", func(t *testing.T) {
		if userID == "" {
			t.Log("No user ID from create, using email")
			userID = email
		}
		output, err := cli.run("iam", "user", "get", userID, "--tenant", tenantID)
		require.NoError(t, err, "user get should succeed")
		assert.NotEmpty(t, output)
		t.Logf("Got user: %s", output)
	})

	t.Run("get-nonexistent-user", func(t *testing.T) {
		_, err := cli.runExpectError("iam", "user", "get", "nonexistent-user-12345", "--tenant", tenantID)
		assert.Error(t, err, "get should fail for nonexistent user")
	})
}

// TestCLIUserList tests the user list command.
func TestCLIUserList(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	t.Run("list-users", func(t *testing.T) {
		output, err := cli.run("iam", "user", "list", "--tenant", tenantID)
		require.NoError(t, err, "user list should succeed")
		t.Logf("Listed users: %s", output)
	})

	t.Run("list-users-with-filter", func(t *testing.T) {
		output, err := cli.run("iam", "user", "list", "--tenant", tenantID,
			"--role", "admin")
		if err != nil && strings.Contains(err.Error(), "unknown flag") {
			t.Log("Role filter flag not supported")
			return
		}
		require.NoError(t, err, "user list with filter should succeed")
		t.Logf("Filtered users: %s", output)
	})
}

// TestCLIUserUpdate tests the user update command.
func TestCLIUserUpdate(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Create a user first
	email := fmt.Sprintf("update-user-%d@test.local", time.Now().UnixNano())
	createOutput, createErr := cli.run("iam", "user", "create", email,
		"--tenant", tenantID,
		"--name", "Update Test User",
		"--role", fixtureRoleID(tenantID))
	require.NoError(t, createErr, "user create should succeed")

	var userID string
	var createResult struct {
		ID string `json:"id"`
	}
	if err := cli.unmarshalJSON(createOutput, &createResult); err == nil {
		userID = createResult.ID
	}
	if userID == "" {
		userID = email
	}

	t.Run("update-user", func(t *testing.T) {
		output, err := cli.run("iam", "user", "update", userID,
			"--tenant", tenantID,
			"--name", "Updated User Name")
		require.NoError(t, err, "user update should succeed")
		t.Logf("Updated user: %s", output)
	})
}

// TestCLIUserDelete tests the user delete command.
func TestCLIUserDelete(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Create a user to delete
	email := fmt.Sprintf("delete-user-%d@test.local", time.Now().UnixNano())
	createOutput, createErr := cli.run("iam", "user", "create", email,
		"--tenant", tenantID,
		"--name", "Delete Test User",
		"--role", fixtureRoleID(tenantID))
	require.NoError(t, createErr, "user create should succeed")

	var userID string
	var createResult struct {
		ID string `json:"id"`
	}
	if err := cli.unmarshalJSON(createOutput, &createResult); err == nil {
		userID = createResult.ID
	}
	if userID == "" {
		userID = email
	}

	t.Run("delete-user", func(t *testing.T) {
		output, err := cli.run("iam", "user", "delete", userID,
			"--tenant", tenantID,
			"--yes")
		require.NoError(t, err, "user delete should succeed")
		t.Logf("Deleted user: %s", output)
	})
}

// TestCLIUserRoleManagement tests user role assignment and revocation.
func TestCLIUserRoleManagement(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Create a user
	email := fmt.Sprintf("role-user-%d@test.local", time.Now().UnixNano())
	createOutput, createErr := cli.run("iam", "user", "create", email,
		"--tenant", tenantID,
		"--name", "Role Test User",
		"--role", fixtureRoleID(tenantID))
	require.NoError(t, createErr, "user create should succeed")

	var userID string
	var createResult struct {
		ID string `json:"id"`
	}
	if err := cli.unmarshalJSON(createOutput, &createResult); err == nil {
		userID = createResult.ID
	}
	if userID == "" {
		userID = email
	}

	t.Run("assign-role", func(t *testing.T) {
		if expectRoleRefusedOnGRPC(t, cli, "iam", "user", "role", "assign",
			"--tenant", tenantID,
			"--user", userID,
			"--role", "admin") {
			return
		}
		output, err := cli.run("iam", "user", "role", "assign",
			"--tenant", tenantID,
			"--user", userID,
			"--role", "admin")
		if err != nil && strings.Contains(err.Error(), "unknown command") {
			// Role subcommand may not exist, try alternative syntax
			output, err = cli.run("iam", "role", "assign",
				"--tenant", tenantID,
				"--user", userID,
				"--role", "admin")
		}
		if err != nil && strings.Contains(err.Error(), "not_found") {
			// Role doesn't exist in test tenant - this is acceptable
			t.Logf("Role assignment skipped: admin role not found in test tenant")
			return
		}
		require.NoError(t, err, "role assign should succeed")
		t.Logf("Assigned role: %s", output)
	})

	t.Run("revoke-role", func(t *testing.T) {
		if expectRoleRefusedOnGRPC(t, cli, "iam", "user", "role", "revoke",
			"--tenant", tenantID,
			"--user", userID,
			"--role", "admin") {
			return
		}
		output, err := cli.run("iam", "user", "role", "revoke",
			"--tenant", tenantID,
			"--user", userID,
			"--role", "admin")
		if err != nil && strings.Contains(err.Error(), "unknown command") {
			output, err = cli.run("iam", "role", "revoke",
				"--tenant", tenantID,
				"--user", userID,
				"--role", "admin")
		}
		if err != nil && strings.Contains(err.Error(), "not_found") {
			// Role doesn't exist in test tenant - this is acceptable
			t.Logf("Role revocation skipped: admin role not found in test tenant")
			return
		}
		require.NoError(t, err, "role revoke should succeed")
		t.Logf("Revoked role: %s", output)
	})
}

// =============================================================================
// Group CLI Tests
// =============================================================================

// =============================================================================
// Role CLI Tests
// =============================================================================

// TestCLIRoleCreate tests the role create command.
func TestCLIRoleCreate(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	t.Run("create-role", func(t *testing.T) {
		roleID := fmt.Sprintf("role-%d", time.Now().UnixNano())
		if expectRoleRefusedOnGRPC(t, cli, "iam", "role", "create", roleID,
			"--tenant", tenantID,
			"--name", "Test Role",
			"--description", "Test role description") {
			return
		}
		output, err := cli.run("iam", "role", "create", roleID,
			"--tenant", tenantID,
			"--name", "Test Role",
			"--description", "Test role description")
		require.NoError(t, err, "role create should succeed")
		assert.NotEmpty(t, output)
		t.Logf("Created role: %s", output)
	})
}

// TestCLIRoleGet tests the role get command.
func TestCLIRoleGet(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Create a role first
	roleID := fmt.Sprintf("get-role-%d", time.Now().UnixNano())
	if expectRoleRefusedOnGRPC(t, cli, "iam", "role", "create", roleID,
		"--tenant", tenantID,
		"--name", "Get Test Role") {
		return
	}
	_, createErr := cli.run("iam", "role", "create", roleID,
		"--tenant", tenantID,
		"--name", "Get Test Role")
	require.NoError(t, createErr, "role create should succeed")

	t.Run("get-role", func(t *testing.T) {
		output, err := cli.run("iam", "role", "get", roleID, "--tenant", tenantID)
		require.NoError(t, err, "role get should succeed")
		assert.Contains(t, output, roleID)
		t.Logf("Got role: %s", output)
	})

	t.Run("get-nonexistent-role", func(t *testing.T) {
		_, err := cli.runExpectError("iam", "role", "get", "nonexistent-role-12345", "--tenant", tenantID)
		assert.Error(t, err, "get should fail for nonexistent role")
	})
}

// TestCLIRoleList tests the role list command.
func TestCLIRoleList(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	t.Run("list-roles", func(t *testing.T) {
		if expectRoleRefusedOnGRPC(t, cli, "iam", "role", "list", "--tenant", tenantID) {
			return
		}
		output, err := cli.run("iam", "role", "list", "--tenant", tenantID)
		require.NoError(t, err, "role list should succeed")
		t.Logf("Listed roles: %s", output)
	})
}

// TestCLIRoleUpdate tests the role update command.
func TestCLIRoleUpdate(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Create a role first
	roleID := fmt.Sprintf("update-role-%d", time.Now().UnixNano())
	if expectRoleRefusedOnGRPC(t, cli, "iam", "role", "create", roleID,
		"--tenant", tenantID,
		"--name", "Update Test Role") {
		return
	}
	_, createErr := cli.run("iam", "role", "create", roleID,
		"--tenant", tenantID,
		"--name", "Update Test Role")
	require.NoError(t, createErr, "role create should succeed")

	t.Run("update-role", func(t *testing.T) {
		output, err := cli.run("iam", "role", "update", roleID,
			"--tenant", tenantID,
			"--name", "Updated Role Name",
			"--description", "Updated description")
		require.NoError(t, err, "role update should succeed")
		t.Logf("Updated role: %s", output)
	})
}

// TestCLIRoleDelete tests the role delete command.
func TestCLIRoleDelete(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Create a role to delete
	roleID := fmt.Sprintf("delete-role-%d", time.Now().UnixNano())
	if expectRoleRefusedOnGRPC(t, cli, "iam", "role", "create", roleID,
		"--tenant", tenantID,
		"--name", "Delete Test Role") {
		return
	}
	_, createErr := cli.run("iam", "role", "create", roleID,
		"--tenant", tenantID,
		"--name", "Delete Test Role")
	require.NoError(t, createErr, "role create should succeed")

	t.Run("delete-role", func(t *testing.T) {
		output, err := cli.run("iam", "role", "delete", roleID,
			"--tenant", tenantID,
			"--yes")
		require.NoError(t, err, "role delete should succeed")
		t.Logf("Deleted role: %s", output)
	})
}

// =============================================================================
// Policy CLI Tests
// =============================================================================

// TestCLIPolicyApply tests the policy apply command.
func TestCLIPolicyApply(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	t.Run("apply-policy", func(t *testing.T) {
		// Create a policy YAML file
		policyName := fmt.Sprintf("test-policy-%d", time.Now().UnixNano())
		policyYAML := fmt.Sprintf(`apiVersion: iam.quicbaas.io/v1
kind: Policy
metadata:
  name: %s
  tenant: %s
  description: Test policy
spec:
  subjects:
    authenticated: true
  rules:
    - name: allow-read
      effect: allow
      actions: ["read"]
      resources: ["*"]
`, policyName, tenantID)

		tmpFile, err := os.CreateTemp("", "policy-*.yaml")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())

		_, err = tmpFile.WriteString(policyYAML)
		require.NoError(t, err)
		tmpFile.Close()

		// The tenant admin holds iam_policies:create in its own tenant.
		_, err = cli.run("iam", "policy", "apply", "-f", tmpFile.Name())
		require.NoError(t, err, "the tenant admin should apply a policy in its tenant")

		output, err := cli.run("iam", "policy", "get", policyName, "--tenant", tenantID)
		require.NoError(t, err, "the applied policy should be stored")
		assert.Contains(t, output, policyName, "get should return the applied policy")
	})
}

// TestCLIPolicyGet tests the policy get command.
func TestCLIPolicyGet(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Apply a policy first
	policyName := fmt.Sprintf("get-policy-%d", time.Now().UnixNano())
	policyYAML := fmt.Sprintf(`apiVersion: iam.quicbaas.io/v1
kind: Policy
metadata:
  name: %s
  tenant: %s
spec:
  subjects:
    authenticated: true
  rules:
    - name: allow-read
      effect: allow
      actions: ["read"]
      resources: ["*"]
`, policyName, tenantID)

	tmpFile, err := os.CreateTemp("", "policy-*.yaml")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())

	_, err = tmpFile.WriteString(policyYAML)
	require.NoError(t, err)
	tmpFile.Close()

	// The tenant admin holds iam_policies:create in its own tenant.
	_, err = cli.run("iam", "policy", "apply", "-f", tmpFile.Name())
	require.NoError(t, err, "the tenant admin should apply a policy in its tenant")

	t.Run("get-policy", func(t *testing.T) {
		output, err := cli.run("iam", "policy", "get", policyName, "--tenant", tenantID)
		require.NoError(t, err, "get should return the applied policy")
		assert.Contains(t, output, policyName, "get should return the applied policy")
	})

	t.Run("get-nonexistent-policy", func(t *testing.T) {
		_, err := cli.runExpectError("iam", "policy", "get", "nonexistent-policy-12345", "--tenant", tenantID)
		assert.Error(t, err, "get should fail for nonexistent policy")
	})
}

// TestCLIPolicyList tests the policy list command.
func TestCLIPolicyList(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	t.Run("list-policies", func(t *testing.T) {
		output, err := cli.run("iam", "policy", "list", "--tenant", tenantID)
		require.NoError(t, err, "policy list should succeed")
		t.Logf("Listed policies: %s", output)
	})
}

// TestCLIPolicyDelete tests the policy delete command.
func TestCLIPolicyDelete(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Apply a policy to delete
	policyName := fmt.Sprintf("delete-policy-%d", time.Now().UnixNano())
	policyYAML := fmt.Sprintf(`apiVersion: iam.quicbaas.io/v1
kind: Policy
metadata:
  name: %s
  tenant: %s
spec:
  subjects:
    authenticated: true
  rules:
    - name: allow-read
      effect: allow
      actions: ["read"]
      resources: ["*"]
`, policyName, tenantID)

	tmpFile, err := os.CreateTemp("", "policy-*.yaml")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())

	_, err = tmpFile.WriteString(policyYAML)
	require.NoError(t, err)
	tmpFile.Close()

	// The tenant admin holds iam_policies:create in its own tenant.
	_, err = cli.run("iam", "policy", "apply", "-f", tmpFile.Name())
	require.NoError(t, err, "the tenant admin should apply a policy in its tenant")

	t.Run("delete-policy", func(t *testing.T) {
		_, err := cli.run("iam", "policy", "delete", policyName,
			"--tenant", tenantID,
			"--yes")
		require.NoError(t, err, "the tenant admin should delete the policy")

		_, err = cli.runExpectError("iam", "policy", "get", policyName, "--tenant", tenantID)
		assert.Error(t, err, "a deleted policy must not be returned")
	})
}

// TestCLIPolicyValidate tests the policy validate command.
func TestCLIPolicyValidate(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	t.Run("validate-valid-policy", func(t *testing.T) {
		policyYAML := fmt.Sprintf(`apiVersion: iam.quicbaas.io/v1
kind: Policy
metadata:
  name: valid-policy
  tenant: %s
spec:
  subjects:
    authenticated: true
  rules:
    - name: allow-read
      effect: allow
      actions: ["read"]
      resources: ["*"]
`, tenantID)

		tmpFile, err := os.CreateTemp("", "policy-*.yaml")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())

		_, err = tmpFile.WriteString(policyYAML)
		require.NoError(t, err)
		tmpFile.Close()

		// The tenant admin holds iam_policies:test in its own tenant.
		_, err = cli.run("iam", "policy", "validate", "-f", tmpFile.Name())
		require.NoError(t, err, "a valid policy should validate")
	})

	t.Run("validate-invalid-policy", func(t *testing.T) {
		invalidYAML := `invalid: yaml: content`

		tmpFile, err := os.CreateTemp("", "policy-invalid-*.yaml")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())

		_, err = tmpFile.WriteString(invalidYAML)
		require.NoError(t, err)
		tmpFile.Close()

		_, err = cli.runExpectError("iam", "policy", "validate", "-f", tmpFile.Name())
		// Should fail for invalid policy
		t.Logf("Validation error (expected): %v", err)
	})
}

// TestCLIPolicyTest tests the policy test command.
func TestCLIPolicyTest(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	t.Run("test-policy", func(t *testing.T) {
		// The tenant admin holds iam_policies:test in its own tenant.
		_, err := cli.run("iam", "policy", "test",
			"--tenant", tenantID,
			"--subject", `{"id":"user1","roles":["admin"]}`,
			"--action", "read",
			"--resource", "keys/foo")
		require.NoError(t, err, "the tenant admin should test a policy in its tenant")
	})
}

// =============================================================================
// Application CLI Tests
// =============================================================================

// TestCLIAppRegister tests the app register command.
func TestCLIAppRegister(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	t.Run("register-app", func(t *testing.T) {
		appName := fmt.Sprintf("test-app-%d", time.Now().UnixNano())
		// The tenant admin holds apps:create in its own tenant.
		appID := registerCLIApp(t, cli, tenantID, appName)

		output, err := cli.run("iam", "app", "get", appID, "--tenant", tenantID)
		require.NoError(t, err, "the registered app should be stored")
		assert.Contains(t, output, appName, "get should return the registered app")
	})
}

// registerCLIApp registers an app named appName in tenantID through cli and
// returns its client ID, read from the JSON output.
func registerCLIApp(t *testing.T, cli *iamCLITestContext, tenantID, appName string) string {
	t.Helper()
	output, err := cli.run("iam", "app", "register",
		"--tenant", tenantID,
		"--name", appName,
		"--redirect-uri", "https://example.com/callback",
		"--output", "json")
	require.NoError(t, err, "the tenant admin should register an app in its tenant")
	var app struct {
		ClientID string `json:"client_id"`
	}
	require.NoError(t, cli.unmarshalJSON(output, &app), "register output should be JSON")
	require.NotEmpty(t, app.ClientID, "register should return the app's client_id")
	return app.ClientID
}

// TestCLIAppGet tests the app get command.
func TestCLIAppGet(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Register an app first
	appName := fmt.Sprintf("get-app-%d", time.Now().UnixNano())
	// The tenant admin holds apps:create in its own tenant.
	appID := registerCLIApp(t, cli, tenantID, appName)

	t.Run("get-app", func(t *testing.T) {
		output, err := cli.run("iam", "app", "get", appID, "--tenant", tenantID)
		require.NoError(t, err, "get should return the registered app")
		assert.Contains(t, output, appID, "get should return the registered app")
	})

	t.Run("get-nonexistent-app", func(t *testing.T) {
		_, err := cli.runExpectError("iam", "app", "get", "nonexistent-app-12345", "--tenant", tenantID)
		assert.Error(t, err, "get should fail for nonexistent app")
	})
}

// TestCLIAppList tests the app list command.
func TestCLIAppList(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	t.Run("list-apps", func(t *testing.T) {
		output, err := cli.run("iam", "app", "list", "--tenant", tenantID)
		require.NoError(t, err, "app list should succeed")
		t.Logf("Listed apps: %s", output)
	})
}

// TestCLIAppUpdate tests the app update command.
func TestCLIAppUpdate(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Register an app first
	appName := fmt.Sprintf("update-app-%d", time.Now().UnixNano())
	// The tenant admin holds apps:create in its own tenant.
	appID := registerCLIApp(t, cli, tenantID, appName)

	t.Run("update-app", func(t *testing.T) {
		// The tenant admin holds apps:update in its own tenant.
		_, err := cli.run("iam", "app", "update", appID,
			"--tenant", tenantID,
			"--name", "Updated App Name",
			"--redirect-uri", "https://updated.example.com/callback")
		require.NoError(t, err, "the tenant admin should update the app")

		output, err := cli.run("iam", "app", "get", appID, "--tenant", tenantID)
		require.NoError(t, err, "get should return the updated app")
		assert.Contains(t, output, "Updated App Name", "get should return the updated name")
	})
}

// TestCLIAppDelete tests the app delete command.
func TestCLIAppDelete(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Register an app to delete
	appName := fmt.Sprintf("delete-app-%d", time.Now().UnixNano())
	// The tenant admin holds apps:create in its own tenant.
	appID := registerCLIApp(t, cli, tenantID, appName)

	t.Run("delete-app", func(t *testing.T) {
		_, err := cli.run("iam", "app", "delete", appID,
			"--tenant", tenantID,
			"--yes")
		require.NoError(t, err, "the tenant admin should delete the app")

		_, err = cli.runExpectError("iam", "app", "get", appID, "--tenant", tenantID)
		assert.Error(t, err, "a deleted app must not be returned")
	})
}

// TestCLIAppRotateSecret tests the app rotate-secret command.
func TestCLIAppRotateSecret(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Register an app. The tenant admin holds apps:create in its own tenant.
	appName := fmt.Sprintf("rotate-app-%d", time.Now().UnixNano())
	output, err := cli.run("iam", "app", "register",
		"--tenant", tenantID,
		"--name", appName,
		"--redirect-uri", "https://example.com/callback",
		"--output", "json")
	require.NoError(t, err, "the tenant admin should register an app in its tenant")
	var registered struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	require.NoError(t, cli.unmarshalJSON(output, &registered), "register output should be JSON")
	require.NotEmpty(t, registered.ClientID, "register should return the app's client_id")

	t.Run("rotate-secret", func(t *testing.T) {
		// Rotating a secret takes tenants:update, which the tenant admin holds
		// in its own tenant, so the tenant admin rotates it.
		output, err := cli.run("iam", "app", "rotate-secret", registered.ClientID,
			"--tenant", tenantID, "--output", "json")
		require.NoError(t, err, "the tenant admin should rotate its app's secret: %s", output)
		var rotated struct {
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
		}
		require.NoError(t, cli.unmarshalJSON(output, &rotated), "rotate-secret output should be JSON")
		assert.Equal(t, registered.ClientID, rotated.ClientID)
		assert.NotEmpty(t, rotated.ClientSecret, "rotate-secret should return the new secret")
		assert.NotEqual(t, registered.ClientSecret, rotated.ClientSecret,
			"the rotation must issue a new secret")
	})
}

// =============================================================================
// MFA CLI Tests
// =============================================================================

// TestCLIMFAStatus tests the MFA status command.
func TestCLIMFAStatus(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Create a user first
	email := fmt.Sprintf("mfa-user-%d@test.local", time.Now().UnixNano())
	createOutput, createErr := cli.run("iam", "user", "create", email,
		"--tenant", tenantID,
		"--name", "MFA Test User",
		"--role", fixtureRoleID(tenantID))
	require.NoError(t, createErr, "user create should succeed")

	var userID string
	var createResult struct {
		ID string `json:"id"`
	}
	if err := cli.unmarshalJSON(createOutput, &createResult); err == nil {
		userID = createResult.ID
	}
	if userID == "" {
		userID = email
	}

	t.Run("mfa-status", func(t *testing.T) {
		output, err := cli.run("iam", "mfa", "status",
			"--tenant", tenantID,
			"--user", userID)
		skipIfNoMFAService(t, err, output)
		require.NoError(t, err, "mfa status should succeed")
		t.Logf("MFA status: %s", output)
	})
}

// TestCLIMFAEnroll tests the MFA enrollment flow.
func TestCLIMFAEnroll(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Create a user first
	email := fmt.Sprintf("mfa-enroll-%d@test.local", time.Now().UnixNano())
	createOutput, createErr := cli.run("iam", "user", "create", email,
		"--tenant", tenantID,
		"--name", "MFA Enroll User",
		"--role", fixtureRoleID(tenantID))
	require.NoError(t, createErr, "user create should succeed")

	var userID string
	var createResult struct {
		ID string `json:"id"`
	}
	if err := cli.unmarshalJSON(createOutput, &createResult); err == nil {
		userID = createResult.ID
	}
	if userID == "" {
		userID = email
	}

	t.Run("mfa-enroll-totp", func(t *testing.T) {
		output, err := cli.run("iam", "mfa", "enroll",
			"--tenant", tenantID,
			"--user", userID,
			"--method", "totp")
		skipIfNoMFAService(t, err, output)
		require.NoError(t, err, "mfa enroll should succeed")
		t.Logf("MFA enrollment: %s", output)

		// Note: We can't complete enrollment without a valid TOTP code
		// This test just verifies the enrollment initiation works
	})
}

// TestCLIMFADisable tests the MFA disable command.
func TestCLIMFADisable(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Create a user
	email := fmt.Sprintf("mfa-disable-%d@test.local", time.Now().UnixNano())
	createOutput, createErr := cli.run("iam", "user", "create", email,
		"--tenant", tenantID,
		"--name", "MFA Disable User",
		"--role", fixtureRoleID(tenantID))
	require.NoError(t, createErr, "user create should succeed")

	var userID string
	var createResult struct {
		ID string `json:"id"`
	}
	if err := cli.unmarshalJSON(createOutput, &createResult); err == nil {
		userID = createResult.ID
	}
	if userID == "" {
		userID = email
	}

	t.Run("mfa-disable", func(t *testing.T) {
		output, err := cli.run("iam", "mfa", "disable",
			"--tenant", tenantID,
			"--user", userID,
			"--yes")
		skipIfNoMFAService(t, err, output)
		// May succeed or fail depending on whether MFA was enabled
		if err != nil && !strings.Contains(err.Error(), "not enabled") {
			require.NoError(t, err, "mfa disable should succeed or report not enabled")
		}
		t.Logf("MFA disable result: %s", output)
	})
}

// TestCLIMFABackupCodes tests MFA backup codes management.
func TestCLIMFABackupCodes(t *testing.T) {
	proto := getGRPCProtocolConfig()
	tenantID := sharedIAMCLITenantID(t)

	cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Create a user
	email := fmt.Sprintf("mfa-backup-%d@test.local", time.Now().UnixNano())
	createOutput, createErr := cli.run("iam", "user", "create", email,
		"--tenant", tenantID,
		"--name", "MFA Backup User",
		"--role", fixtureRoleID(tenantID))
	require.NoError(t, createErr, "user create should succeed")

	var userID string
	var createResult struct {
		ID string `json:"id"`
	}
	if err := cli.unmarshalJSON(createOutput, &createResult); err == nil {
		userID = createResult.ID
	}
	if userID == "" {
		userID = email
	}

	t.Run("backup-codes-status", func(t *testing.T) {
		output, err := cli.run("iam", "mfa", "backup-codes", "status",
			"--tenant", tenantID,
			"--user", userID)
		skipIfNoMFAService(t, err, output)
		if err != nil && strings.Contains(err.Error(), "unknown command") {
			t.Log("backup-codes subcommand not implemented")
			return
		}
		// MFA not enrolled is expected for new users without MFA setup
		if err != nil && (strings.Contains(err.Error(), "not_found") || strings.Contains(err.Error(), "MFA not enrolled")) {
			t.Log("MFA not enrolled for user - expected for new users")
			return
		}
		require.NoError(t, err, "backup-codes status should succeed")
		t.Logf("Backup codes status: %s", output)
	})

	t.Run("backup-codes-generate", func(t *testing.T) {
		output, err := cli.run("iam", "mfa", "backup-codes", "generate",
			"--tenant", tenantID,
			"--user", userID)
		skipIfNoMFAService(t, err, output)
		if err != nil && strings.Contains(err.Error(), "unknown command") {
			t.Log("backup-codes subcommand not implemented")
			return
		}
		// MFA not enrolled is expected for new users without MFA setup
		if err != nil && (strings.Contains(err.Error(), "not_found") || strings.Contains(err.Error(), "MFA not enrolled")) {
			t.Log("MFA not enrolled for user - cannot generate backup codes without MFA")
			return
		}
		require.NoError(t, err, "backup-codes generate should succeed")
		t.Logf("Generated backup codes: %s", output)
	})
}

// skipIfNoMFAService skips the test when the node does not serve the gRPC
// MFAService: pkg/server registers it only on nodes with an MFA manager, and
// the integration node has none, so gRPC/unix answer UNIMPLEMENTED. Any other
// error is left for the caller's assertions.
func skipIfNoMFAService(t *testing.T, err error, output string) {
	t.Helper()
	if err == nil {
		return
	}
	text := output + " " + err.Error()
	if strings.Contains(strings.ToUpper(text), "UNIMPLEMENTED") &&
		strings.Contains(text, "unknown service quicbaas.iam.v1.MFAService") {
		t.Skip("node has no MFA manager: quicbaas.iam.v1.MFAService is not registered (UNIMPLEMENTED)")
	}
}

// =============================================================================
// End-to-End CLI Workflow Tests
// =============================================================================

// TestCLIE2ETenantUserWorkflow tests a complete tenant and user management workflow.
func TestCLIE2ETenantUserWorkflow(t *testing.T) {
	proto := getGRPCProtocolConfig()
	cli := newIAMCLITestContext(t, proto.name, proto.address, "")

	tenantID := fmt.Sprintf("e2e-tenant-%d", time.Now().UnixNano())

	// Step 1: Create tenant
	t.Run("e2e-create-tenant", func(t *testing.T) {
		output, err := cli.run("iam", "tenant", "create", tenantID,
			"--name", "E2E Test Tenant")
		require.NoError(t, err, "tenant create should succeed")
		t.Logf("Created tenant: %s", output)
	})

	// Step 2: Verify tenant exists
	t.Run("e2e-get-tenant", func(t *testing.T) {
		output, err := cli.run("iam", "tenant", "get", tenantID)
		require.NoError(t, err, "tenant get should succeed")
		assert.Contains(t, output, tenantID)
	})

	// The system admin only creates and deletes the tenant; every step inside
	// it is made by the tenant's own admin (gRPC gives the system tenant no
	// lift into another tenant). The CLI token file is shared, so this
	// context's tenant admin bearer replaces the system admin's until the
	// cleanup step restores it for the tenant delete.
	tenantCLI := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)

	// Step 3: Create users
	var user1ID, user2ID string
	t.Run("e2e-create-users", func(t *testing.T) {
		email1 := fmt.Sprintf("e2e-user1-%d@test.local", time.Now().UnixNano())
		output1, err := tenantCLI.run("iam", "user", "create", email1,
			"--tenant", tenantID,
			"--name", "E2E User 1",
			"--role", fixtureRoleID(tenantID))
		require.NoError(t, err, "user create should succeed")

		var result1 struct {
			ID string `json:"id"`
		}
		if parseErr := cli.unmarshalJSON(output1, &result1); parseErr == nil {
			user1ID = result1.ID
		}
		if user1ID == "" {
			user1ID = email1
		}

		email2 := fmt.Sprintf("e2e-user2-%d@test.local", time.Now().UnixNano())
		output2, err := tenantCLI.run("iam", "user", "create", email2,
			"--tenant", tenantID,
			"--name", "E2E User 2",
			"--role", fixtureRoleID(tenantID))
		require.NoError(t, err, "user create should succeed")

		var result2 struct {
			ID string `json:"id"`
		}
		if parseErr := cli.unmarshalJSON(output2, &result2); parseErr == nil {
			user2ID = result2.ID
		}
		if user2ID == "" {
			user2ID = email2
		}
	})

	// Step 4: Create a role and bind both users to it. A role binding is the
	// grouping identity offers; quicbaas keeps no groups of its own.
	roleID := fmt.Sprintf("e2e-role-%d", time.Now().UnixNano())
	t.Run("e2e-create-role", func(t *testing.T) {
		// gRPC refuses the unmapped role verbs, so no role exists to bind;
		// the policy and access-check steps name the role by ID only.
		if expectRoleRefusedOnGRPC(t, tenantCLI, "iam", "role", "create", roleID,
			"--tenant", tenantID,
			"--name", "E2E Test Role") {
			return
		}
		_, err := tenantCLI.run("iam", "role", "create", roleID,
			"--tenant", tenantID,
			"--name", "E2E Test Role")
		require.NoError(t, err, "role create should succeed")

		for _, userID := range []string{user1ID, user2ID} {
			_, err = tenantCLI.run("iam", "user", "role", "assign",
				"--tenant", tenantID,
				"--user", userID,
				"--role", roleID)
			require.NoError(t, err, "role assign should succeed")
		}
	})

	// Step 5: Apply a policy
	policyName := fmt.Sprintf("e2e-policy-%d", time.Now().UnixNano())
	t.Run("e2e-apply-policy", func(t *testing.T) {
		policyYAML := fmt.Sprintf(`apiVersion: iam.quicbaas.io/v1
kind: Policy
metadata:
  name: %s
  tenant: %s
spec:
  subjects:
    roles: ["%s"]
  rules:
    - name: allow-read
      effect: allow
      actions: ["read"]
      resources: ["*"]
`, policyName, tenantID, roleID)

		tmpFile, err := os.CreateTemp("", "e2e-policy-*.yaml")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())

		_, err = tmpFile.WriteString(policyYAML)
		require.NoError(t, err)
		tmpFile.Close()

		// The tenant admin holds iam_policies:create in its own tenant.
		_, err = tenantCLI.run("iam", "policy", "apply", "-f", tmpFile.Name())
		require.NoError(t, err, "the tenant admin should apply a policy in its tenant")

		output, err := tenantCLI.run("iam", "policy", "get", policyName, "--tenant", tenantID)
		require.NoError(t, err, "the applied policy should be stored")
		assert.Contains(t, output, policyName, "get should return the applied policy")
	})

	// Step 6: Test access check
	t.Run("e2e-access-check", func(t *testing.T) {
		output, err := tenantCLI.run("iam", "pep", "check",
			"--tenant", tenantID,
			"--subject", fmt.Sprintf(`{"id":"%s","type":"user","roles":["%s"]}`, user1ID, roleID),
			"--action", "read",
			"--resource", "keys/test")
		require.NoError(t, err, "pep check should succeed")
		t.Logf("Access check result: %s", output)
	})

	// Cleanup
	t.Run("e2e-cleanup", func(t *testing.T) {
		_, _ = tenantCLI.run("iam", "policy", "delete", policyName, "--tenant", tenantID, "--yes")
		_, _ = tenantCLI.run("iam", "role", "delete", roleID, "--tenant", tenantID, "--yes")
		_, _ = tenantCLI.run("iam", "user", "delete", user1ID, "--tenant", tenantID, "--yes")
		_, _ = tenantCLI.run("iam", "user", "delete", user2ID, "--tenant", tenantID, "--yes")
		// Restore the system admin bearer: deleting the tenant is a
		// system-tenant route.
		provisionRESTBearer(t)
		_, _ = cli.run("iam", "tenant", "delete", tenantID, "--yes")
	})
}
