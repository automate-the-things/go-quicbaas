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
// +build integration

package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	quicli "github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// The hosted xkms module's login routes on a composed node answer with the
// OIDC provider's tokens (pkg/server/xkms_login_platform_token.go): the PIV
// login at /api/v1/auth/login/piv and the passkey login at
// /api/v1/webauthn/login/finish, and the provider's refresh and revocation
// at /api/v1/auth/refresh and /api/v1/auth/logout. These cases drive that
// exchange over the network against the integration cluster and use the
// bearer it hands back with the CLI.

const (
	xkxRequestTimeout = 30 * time.Second
	xkxPasskeyRPID    = "localhost"
	xkxPasskeyOrigin  = "https://localhost:8080"
	xkxPIVLoginRoute  = "/api/v1/auth/login/piv"
	xkxRefreshRoute   = "/api/v1/auth/refresh"
	xkxLogoutRoute    = "/api/v1/auth/logout"
	xkxJWKSRoute      = "/.well-known/jwks.json"
	xkxUserinfoRoute  = "/oauth2/userinfo"

	// xkxRevocationWindow bounds how long a revoked bearer may still be
	// accepted. The stack runs the default hybrid authz mode
	// (security.authz_mode), whose validators cache a positive liveness
	// result for security.liveness_cache_ttl (config.DefaultLivenessCacheTTL):
	// a bearer used within that time, the logout's own authorization
	// included, is accepted until its entry expires. The margin covers the
	// requests' own latency.
	xkxRevocationWindow = config.DefaultLivenessCacheTTL + 15*time.Second
)

// TestXKMSLoginExchangePIVTenantBearer logs a tenant admin in at the xkms
// PIV route with its client certificate and checks the platform bearer the
// exchange answers: its kid is in the JWKS, the CLI reaches the admin's
// tenant with it and is refused another tenant (through the CLI and on the
// tenant REST route directly), refresh rotates both tokens
// and logout revokes them. grpc and unix bind the call's tenant by the
// runner's admin client certificate, not the bearer, and iam commands skip
// QUIC, so the bearer-only identity is observed on rest and mcp.
func TestXKMSLoginExchangePIVTenantBearer(t *testing.T) {
	rest := xkxRESTEndpoint(t)
	tenantA := helpers.TenantAdmin(t, rest, UniqueKey("xkx-a")).Tenant()
	tenantB := helpers.TenantAdmin(t, rest, UniqueKey("xkx-b")).Tenant()

	RunForTransports(t, "XKMSPIVExchange", []Transport{TransportGRPC, TransportUnix, TransportQUIC}, func(t *testing.T, runner *TestRunner) {
		client := helpers.NewHTTPClient(xkxRequestTimeout)

		// a. Login with tenant A's admin certificate.
		login := xkxPIVLogin(t, rest, tenantA.AdminCertPEM, tenantA.AdminKeyPEM)
		access := xkxStringField(t, login, "access_token")
		refresh := xkxStringField(t, login, "refresh_token")

		// b. The token's kid is published.
		xkxRequireKidInJWKS(t, client, rest, access)

		// c. The bearer reaches tenant A and is refused tenant B.
		home := filepath.Join(t.TempDir(), "home")
		xkxWriteToken(t, home, access)
		xkxRequireUserList(t, runner, home, tenantA.TenantID)
		xkxRequireUserListRefused(t, runner, home, tenantB.TenantID)
		xkxRequireTenantREST(t, client, rest, access, tenantA.TenantID, true)
		xkxRequireTenantREST(t, client, rest, access, tenantB.TenantID, false)

		// d. Refresh rotates both tokens; the old refresh token is spent.
		renewedAccess, renewedRefresh := xkxRequireRefreshRotates(t, client, rest, access, refresh)
		xkxWriteToken(t, home, renewedAccess)
		xkxRequireUserList(t, runner, home, tenantA.TenantID)
		xkxRequireTenantREST(t, client, rest, renewedAccess, tenantA.TenantID, true)

		// e. Logout revokes the renewed pair.
		// Under the stack's hybrid authz mode a bearer is refused once its
		// cached liveness result expires (xkxRevocationWindow).
		xkxRequireLogout(t, client, rest, renewedAccess, renewedRefresh)
		xkxAwaitRevoked(t, "the CLI with a logged-out bearer", func() error {
			return xkxUserListRefusal(runner, home, tenantA.TenantID)
		})
		xkxAwaitRevoked(t, "REST with a logged-out bearer", func() error {
			return xkxTenantRESTRefusal(t, client, rest, renewedAccess, tenantA.TenantID)
		})
		xkxRequireRefreshRefused(t, client, rest, renewedRefresh, "a refresh token revoked by logout")
	})
}

// TestXKMSLoginExchangePasskey has the system tenant's security officer
// create, through REST, a role holding users:list in the system tenant and the
// system admin a system-tenant user holding it, since a user is created with
// at least one role. It enrolls a
// passkey for that user at the system tenant's passkey route, logs in with it
// and checks the platform tokens the exchange answers: token equals
// access_token, the kid is in the JWKS, userinfo accepts the bearer, refresh
// rotates and logout revokes.
func TestXKMSLoginExchangePasskey(t *testing.T) {
	rest := xkxRESTEndpoint(t)

	RunForTransports(t, "XKMSPasskeyExchange", iamTransportsToSkip, func(t *testing.T, _ *TestRunner) {
		client := helpers.NewHTTPClient(xkxRequestTimeout)
		email := UniqueKey("xkx-passkey") + "@example.com"

		officer := helpers.NewSecurityOfficerHTTPClient(t, xkxRequestTimeout)
		roleID := xkxCreateUsersListRole(t, officer, rest, "", tenantctx.SystemTenantID)
		invite := xkxCreateUserWithRole(t, client, rest, helpers.AuthPIV(t, rest), tenantctx.SystemTenantID, email, roleID)

		access, refresh := xkxPasskeyLoginAt(t, client, rest, email, tenantctx.SystemTenantID, invite)

		xkxRequireKidInJWKS(t, client, rest, access)
		xkxRequireUserinfo(t, client, rest, access, true)

		renewedAccess, renewedRefresh := xkxRequireRefreshRotates(t, client, rest, access, refresh)

		xkxRequireLogout(t, client, rest, renewedAccess, renewedRefresh)
		xkxRequireUserinfo(t, client, rest, renewedAccess, false)
		xkxRequireRefreshRefused(t, client, rest, renewedRefresh, "a refresh token revoked by logout")
	})
}

// TestXKMSLoginExchangePasskeyTenantBearer pins that a passkey login by a
// tenant user yields a bearer bound to that user's tenant: its kid is
// published, it reaches the user's own tenant, it is refused another tenant,
// and logout revokes it.
func TestXKMSLoginExchangePasskeyTenantBearer(t *testing.T) {
	rest := xkxRESTEndpoint(t)
	tenantA := helpers.TenantAdmin(t, rest, UniqueKey("xkx-pa")).Tenant()
	tenantB := helpers.TenantAdmin(t, rest, UniqueKey("xkx-pb")).Tenant()

	RunForTransports(t, "XKMSPasskeyTenantExchange", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		client := helpers.NewHTTPClient(xkxRequestTimeout)
		email := UniqueKey("xkx-tenant-passkey") + "@example.com"
		invite := xkxCreateTenantUser(t, client, rest, tenantA, email)

		access, refresh := xkxPasskeyLoginAt(t, client, rest, email, tenantA.TenantID, invite)

		xkxRequireKidInJWKS(t, client, rest, access)
		xkxRequireTenantREST(t, client, rest, access, tenantA.TenantID, true)
		xkxRequireTenantREST(t, client, rest, access, tenantB.TenantID, false)

		xkxRequireLogout(t, client, rest, access, refresh)
		xkxAwaitRevoked(t, "REST with a logged-out bearer", func() error {
			return xkxTenantRESTRefusal(t, client, rest, access, tenantA.TenantID)
		})
		xkxRequireRefreshRefused(t, client, rest, refresh, "a refresh token revoked by logout")
	})
}

// xkxCreateTenantUser creates in tenant a role holding users:list and the
// user email holding it, so the tenant's user list is a route the user's own
// bearer may reach. The tenant's own identities write both, since the system
// tenant has no reach into a tenant's roles or users: a security officer its
// admin enrols creates the role, and its admin creates the user. It returns
// the user's one-time invite token.
func xkxCreateTenantUser(t *testing.T, client *http.Client, rest string, tenant *helpers.ProvisionedTenant, email string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), tenantAdminLoginTimeout)
	defer cancel()
	adminBearer, err := helpers.NewTenantAdminSession(rest, tenant).Bearer(ctx)
	if err != nil {
		t.Fatalf("tenant admin login in %s: %v", tenant.TenantID, err)
	}
	officer, _, err := helpers.EnrollTenantUserIn(ctx, rest, tenant.TenantID, UniqueKey("xkx-so"), adminBearer, qrdbsdk.RoleNameSO)
	if err != nil {
		t.Fatalf("enrol security officer in %s: %v", tenant.TenantID, err)
	}
	officerBearer, err := helpers.NewTenantAdminSession(rest, officer).Bearer(ctx)
	if err != nil {
		t.Fatalf("security officer login in %s: %v", tenant.TenantID, err)
	}
	roleID := xkxCreateUsersListRole(t, client, rest, officerBearer, tenant.TenantID)
	return xkxCreateUserWithRole(t, client, rest, adminBearer, tenant.TenantID, email, roleID)
}

// xkxCreateUsersListRole creates in tenantID through REST a fresh role holding
// users:list and returns its ID. bearer is a security officer's of that
// tenant, whose built-in role holds role writes; it is empty when client
// already sends one.
func xkxCreateUsersListRole(t *testing.T, client *http.Client, rest, bearer, tenantID string) string {
	t.Helper()
	var headers map[string]string
	if bearer != "" {
		headers = map[string]string{"Authorization": "Bearer " + bearer}
	}
	url := rest + "/api/v1/tenants/" + tenantID + "/roles"
	roleID := UniqueKey("xkx-users-list")
	status, _, raw := xkxDo(t, client, http.MethodPost, url, headers, map[string]any{
		"id":          roleID,
		"name":        roleID,
		"permissions": []string{"users:list"},
	})
	if status != http.StatusOK && status != http.StatusCreated {
		t.Fatalf("POST %s: status %d: %s", url, status, raw)
	}
	return roleID
}

// xkxCreateUserWithRole creates in tenantID through REST the user email,
// enabled, holding roleID: a user is created with at least one role. bearer is
// the tenant's own admin's. It returns the invite token the create answer
// carries: the account is pending until its holder activates it with a first
// credential.
func xkxCreateUserWithRole(t *testing.T, client *http.Client, rest, bearer, tenantID, email, roleID string) string {
	t.Helper()
	headers := map[string]string{"Authorization": "Bearer " + bearer}
	base := rest + "/api/v1/tenants/" + tenantID

	// A user is created with a username (3-64 letters, digits, dashes or
	// underscores): the email's unique local part.
	username, _, _ := strings.Cut(email, "@")
	status, _, raw := xkxDo(t, client, http.MethodPost, base+"/users", headers, map[string]any{
		"username": username,
		"email":    email,
		"name":     "XKMS Tenant Passkey",
		"enabled":  true,
		"roles":    []string{roleID},
	})
	if status != http.StatusOK && status != http.StatusCreated {
		t.Fatalf("POST %s/users: status %d: %s", base, status, raw)
	}
	var user map[string]any
	if err := json.Unmarshal(raw, &user); err != nil {
		t.Fatalf("decode user create answer: %v: %s", err, raw)
	}
	return xkxStringField(t, user, "invite_token")
}

// xkxPasskeyLoginAt activates the pending account email of tenantID with a
// software passkey through its invite and logs in with that passkey on the
// tenant's WebAuthn ceremony routes. The account exists before its first
// credential, so the public registration ceremony refuses it (go-xkms#1294):
// its holder enrolls the first passkey by redeeming the invite.
func xkxPasskeyLoginAt(t *testing.T, client *http.Client, rest, email, tenantID, invite string) (access, refresh string) {
	t.Helper()
	passkey, err := helpers.NewSoftwarePasskey(xkxPasskeyRPID, xkxPasskeyOrigin)
	if err != nil {
		t.Fatalf("software passkey: %v", err)
	}

	// Enroll the account's first passkey through its invite.
	activate := "/api/v1/iam/" + tenantID + "/invites/" + invite + "/activate/fido2"
	options, _ := xkxCeremony(t, client, rest, activate+"/begin", "", map[string]any{})
	encoded, err := json.Marshal(options)
	if err != nil {
		t.Fatalf("encode creation options: %v", err)
	}
	attestation, err := passkey.Register(encoded)
	if err != nil {
		t.Fatalf("passkey register: %v", err)
	}
	_, _ = xkxCeremony(t, client, rest, activate+"/finish", "", map[string]any{"credential": attestation})

	// Log in with it.
	base := "/api/v1/iam/" + tenantID + "/webauthn"
	options, session := xkxCeremony(t, client, rest, base+"/login/begin", "", map[string]any{"email": email})
	encoded, err = json.Marshal(options)
	if err != nil {
		t.Fatalf("encode request options: %v", err)
	}
	assertionJSON, err := passkey.Assert(string(encoded))
	if err != nil {
		t.Fatalf("passkey assert: %v", err)
	}
	var assertion map[string]any
	if err := json.Unmarshal([]byte(assertionJSON), &assertion); err != nil {
		t.Fatalf("decode assertion: %v", err)
	}
	answer, _ := xkxCeremony(t, client, rest, base+"/login/finish", session, assertion)

	access = xkxStringField(t, answer, "access_token")
	if token := xkxStringField(t, answer, "token"); token != access {
		t.Fatalf("the passkey login's token is not its access_token")
	}
	return access, xkxStringField(t, answer, "refresh_token")
}

func xkxRESTEndpoint(t *testing.T) string {
	t.Helper()
	endpoints := helpers.GetRESTEndpoints()
	if len(endpoints) == 0 {
		t.Fatal("no REST endpoints configured")
	}
	return endpoints[0]
}

// xkxPIVLogin posts an empty body to the xkms PIV login route with certPEM
// and keyPEM as the TLS client certificate and returns the 200 answer.
func xkxPIVLogin(t *testing.T, rest string, certPEM, keyPEM []byte) map[string]any {
	t.Helper()
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("load client certificate: %v", err)
	}
	caPEM, err := os.ReadFile(runnerCAPath())
	if err != nil {
		t.Fatalf("read integration CA: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		t.Fatalf("integration CA %s holds no certificate", runnerCAPath())
	}
	client := &http.Client{
		Timeout: xkxRequestTimeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				Certificates: []tls.Certificate{pair},
				RootCAs:      roots,
				MinVersion:   tls.VersionTLS13,
			},
			TLSHandshakeTimeout: 10 * time.Second,
		},
	}
	defer client.CloseIdleConnections()

	status, _, body := xkxDo(t, client, http.MethodPost, rest+xkxPIVLoginRoute, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("POST %s: status %d: %s", xkxPIVLoginRoute, status, body)
	}
	var answer map[string]any
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("decode PIV login answer: %v: %s", err, body)
	}
	return answer
}

// xkxDo sends one request bounded by a context deadline and returns the
// status, headers and body. A nil body sends none; any other body is sent
// as JSON.
func xkxDo(t *testing.T, client *http.Client, method, url string, headers map[string]string, body any) (int, http.Header, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode %s body: %v", url, err)
		}
		reader = bytes.NewReader(encoded)
	}
	ctx, cancel := context.WithTimeout(context.Background(), xkxRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, url, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, url, err)
	}
	return resp.StatusCode, resp.Header, raw
}

// xkxCeremony posts one WebAuthn ceremony step from the passkey origin,
// carrying session in X-Session-Id, requires 200 and returns the answer and
// the session the server names for the next step.
func xkxCeremony(t *testing.T, client *http.Client, rest, route, session string, body any) (map[string]any, string) {
	t.Helper()
	headers := map[string]string{"Origin": xkxPasskeyOrigin}
	if session != "" {
		headers["X-Session-Id"] = session
	}
	status, header, raw := xkxDo(t, client, http.MethodPost, rest+route, headers, body)
	if status != http.StatusOK {
		t.Fatalf("POST %s: status %d: %s", route, status, raw)
	}
	var answer map[string]any
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("decode %s answer: %v: %s", route, err, raw)
	}
	return answer, header.Get("X-Session-Id")
}

func xkxStringField(t *testing.T, answer map[string]any, field string) string {
	t.Helper()
	value, _ := answer[field].(string)
	if value == "" {
		t.Fatalf("the answer has no %s", field)
	}
	return value
}

// xkxRequireKidInJWKS reads the kid from token's JWT header and requires the
// node's JWKS to publish a key with it.
func xkxRequireKidInJWKS(t *testing.T, client *http.Client, rest, token string) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("the access token is not a compact JWT (%d parts)", len(parts))
	}
	rawHeader, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode JWT header: %v", err)
	}
	var header struct {
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(rawHeader, &header); err != nil {
		t.Fatalf("parse JWT header: %v", err)
	}
	if header.Kid == "" {
		t.Fatal("the access token's header names no kid")
	}

	status, _, raw := xkxDo(t, client, http.MethodGet, rest+xkxJWKSRoute, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", xkxJWKSRoute, status, raw)
	}
	var jwks struct {
		Keys []struct {
			Kid string `json:"kid"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &jwks); err != nil {
		t.Fatalf("decode JWKS: %v", err)
	}
	for _, key := range jwks.Keys {
		if key.Kid == header.Kid {
			return
		}
	}
	t.Fatalf("kid %q is not in the JWKS (%d keys)", header.Kid, len(jwks.Keys))
}

// xkxWriteToken saves bearer as the CLI's token under home.
func xkxWriteToken(t *testing.T, home, bearer string) {
	t.Helper()
	path := filepath.Join(home, ".quicbaas", "token")
	token := &quicli.TokenData{AccessToken: bearer, ExpiresAt: time.Now().Add(time.Hour).UTC(), TokenType: "Bearer"}
	if err := quicli.SaveToken(path, token); err != nil {
		t.Fatalf("save token: %v", err)
	}
}

func xkxUserListCommand(home, tenantID string) CommandDef {
	return CommandDef{
		Name: "iam user list " + tenantID,
		Args: []string{"iam", "user", "list", "--tenant", tenantID, "--output", "json"},
		Env:  []string{"HOME=" + home},
	}
}

func xkxRequireUserList(t *testing.T, runner *TestRunner, home, tenantID string) {
	t.Helper()
	cmd := xkxUserListCommand(home, tenantID)
	if stdout, stderr, err := runner.Run(cmd); err != nil {
		t.Fatalf("[%s] %s with the platform bearer: %v\nstdout: %s\nstderr: %s", runner.transport, cmd.Name, err, stdout, stderr)
	}
}

func xkxRequireUserListRefused(t *testing.T, runner *TestRunner, home, tenantID string) {
	t.Helper()
	if err := xkxUserListRefusal(runner, home, tenantID); err != nil {
		t.Fatal(err)
	}
}

// xkxUserListRefusal runs the CLI's user list in tenantID and reports nil
// when it is refused for authorization, or why it was not.
func xkxUserListRefusal(runner *TestRunner, home, tenantID string) error {
	cmd := xkxUserListCommand(home, tenantID)
	stdout, stderr, err := runner.Run(cmd)
	if err == nil {
		return fmt.Errorf("[%s] %s succeeded; want a refusal\nstdout: %s", runner.transport, cmd.Name, stdout)
	}
	output := stdout + stderr
	if strings.Contains(output, "FORBIDDEN") || strings.Contains(output, "UNAUTHORIZED") {
		return nil
	}
	// MCP refuses a revoked bearer at session initialize, before any tool
	// runs: the server answers 401 and the client reports it as this.
	if runner.transport == "mcp" && strings.Contains(output, "authorization required") {
		return nil
	}
	for _, indicator := range authRefusalIndicators {
		if strings.Contains(output, indicator) {
			return nil
		}
	}
	return fmt.Errorf("[%s] %s failed without an authorization refusal: %v\nstdout: %s\nstderr: %s", runner.transport, cmd.Name, err, stdout, stderr)
}

// xkxRequireTenantREST calls the tenant's REST user list,
// GET /api/v1/tenants/{tenant_id}/users/, with the bearer alone. When accept
// is true it requires 200; otherwise it requires a refusal, 401 or 403.
func xkxRequireTenantREST(t *testing.T, client *http.Client, rest, access, tenantID string, accept bool) {
	t.Helper()
	if !accept {
		if err := xkxTenantRESTRefusal(t, client, rest, access, tenantID); err != nil {
			t.Fatal(err)
		}
		return
	}
	url := rest + "/api/v1/tenants/" + tenantID + "/users/"
	headers := map[string]string{"Authorization": "Bearer " + access}
	status, _, raw := xkxDo(t, client, http.MethodGet, url, headers, nil)
	if status != http.StatusOK {
		t.Fatalf("GET %s: status %d, want 200: %s", url, status, raw)
	}
}

// xkxTenantRESTRefusal lists tenantID's users over REST with access and
// reports nil when the answer is 401 or 403, or the answer it got.
func xkxTenantRESTRefusal(t *testing.T, client *http.Client, rest, access, tenantID string) error {
	t.Helper()
	url := rest + "/api/v1/tenants/" + tenantID + "/users/"
	headers := map[string]string{"Authorization": "Bearer " + access}
	status, _, raw := xkxDo(t, client, http.MethodGet, url, headers, nil)
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		return fmt.Errorf("GET %s: status %d, want 401 or 403: %s", url, status, raw)
	}
	return nil
}

// xkxAwaitRevoked retries check, a refusal of a revoked bearer, until it
// passes, and fails the test when the bearer is still accepted once
// xkxRevocationWindow has passed since the revocation.
func xkxAwaitRevoked(t *testing.T, what string, check func() error) {
	t.Helper()
	deadline := time.Now().Add(xkxRevocationWindow)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: not refused %s after its revocation: %v", what, xkxRevocationWindow, err)
		}
		time.Sleep(time.Second)
	}
}

// xkxRefresh posts refreshToken to the xkms refresh route.
func xkxRefresh(t *testing.T, client *http.Client, rest, refreshToken string) (int, map[string]any, []byte) {
	t.Helper()
	status, _, raw := xkxDo(t, client, http.MethodPost, rest+xkxRefreshRoute, nil, map[string]string{"refresh_token": refreshToken})
	var answer map[string]any
	if status == http.StatusOK {
		if err := json.Unmarshal(raw, &answer); err != nil {
			t.Fatalf("decode refresh answer: %v: %s", err, raw)
		}
	}
	return status, answer, raw
}

// xkxRequireRefreshRotates redeems refresh, requires a new access and
// refresh token, and requires the spent refresh token to be refused.
func xkxRequireRefreshRotates(t *testing.T, client *http.Client, rest, access, refresh string) (string, string) {
	t.Helper()
	status, answer, raw := xkxRefresh(t, client, rest, refresh)
	if status != http.StatusOK {
		t.Fatalf("POST %s: status %d: %s", xkxRefreshRoute, status, raw)
	}
	renewedAccess := xkxStringField(t, answer, "access_token")
	renewedRefresh := xkxStringField(t, answer, "refresh_token")
	if renewedAccess == access {
		t.Fatal("refresh answered the same access token")
	}
	if renewedRefresh == refresh {
		t.Fatal("refresh answered the same refresh token")
	}
	xkxRequireRefreshRefused(t, client, rest, refresh, "a replayed refresh token")
	return renewedAccess, renewedRefresh
}

func xkxRequireRefreshRefused(t *testing.T, client *http.Client, rest, refresh, what string) {
	t.Helper()
	if status, _, _ := xkxRefresh(t, client, rest, refresh); status == http.StatusOK {
		t.Fatalf("POST %s with %s answered 200", xkxRefreshRoute, what)
	}
}

// xkxRequireLogout revokes access and refresh at the xkms logout route.
func xkxRequireLogout(t *testing.T, client *http.Client, rest, access, refresh string) {
	t.Helper()
	headers := map[string]string{"Authorization": "Bearer " + access}
	status, _, raw := xkxDo(t, client, http.MethodPost, rest+xkxLogoutRoute, headers, map[string]string{"refresh_token": refresh})
	if status != http.StatusNoContent {
		t.Fatalf("POST %s: status %d, want 204: %s", xkxLogoutRoute, status, raw)
	}
}

// xkxRequireUserinfo calls userinfo with bearer and requires a 200 when
// accepted is true and any other status when it is false.
func xkxRequireUserinfo(t *testing.T, client *http.Client, rest, bearer string, accepted bool) {
	t.Helper()
	headers := map[string]string{"Authorization": "Bearer " + bearer}
	status, _, raw := xkxDo(t, client, http.MethodGet, rest+xkxUserinfoRoute, headers, nil)
	if accepted && status != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", xkxUserinfoRoute, status, raw)
	}
	if !accepted && status == http.StatusOK {
		t.Fatalf("GET %s with a revoked bearer answered 200", xkxUserinfoRoute)
	}
}
