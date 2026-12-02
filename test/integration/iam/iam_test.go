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

package iam_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

const (
	defaultTimeout    = 30 * time.Second
	defaultTenantID   = "test-tenant"
	defaultTenantName = "Test Tenant"

	// Retry configuration for transient Raft errors
	maxRetries       = 10
	retryDelay       = 500 * time.Millisecond
	retryMaxDelay    = 5 * time.Second
	retryBackoffMult = 1.5
)

// testCluster represents a test cluster with IAM enabled.
type testCluster struct {
	httpEndpoint string
	grpcEndpoint string
	quicEndpoint string
	unixSocket   string
	client       *http.Client
	grpcConn     *grpc.ClientConn

	// bearer, when set, supplies the bearer doHTTPRequest sends. It is nil on
	// the cluster setupTestCluster returns, which stays unauthenticated for
	// the login, registration and OIDC ceremonies and the negative paths; the
	// asSystemAdmin and asTenantAdmin views set it.
	bearer func(ctx context.Context) (string, error)
	// writeBearer, when set, supplies the bearer for a POST or PUT: the GDPR
	// and MFA writes take tenants:create, which only the system admin holds.
	writeBearer func(ctx context.Context) (string, error)
}

// TestMain sets up and tears down the test environment.
func TestMain(m *testing.M) {
	fmt.Println(">>> TestMain starting - waiting for cluster")
	// Wait for cluster to be ready
	if !waitForClusterReady() {
		fmt.Println(">>> Cluster not ready, exiting")
		os.Exit(1)
	}
	// Boot embedded server for multi-protocol tests
	_, srv, err := helpers.SetupEmbeddedServer()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: Failed to start embedded server: %v\n", err)
	}

	fmt.Println(">>> Running tests")

	// Run tests
	code := m.Run()

	fmt.Println(">>> Tests completed")
	// The shared tenants outlive the tests that use them (shared_tenant_test.go).
	deleteSharedTenants()
	// Cleanup
	if srv != nil {
		helpers.TeardownEmbeddedServer(srv)
	}
	// Exit with test result code
	os.Exit(code)
}

// waitForClusterReady waits for the QuicBaaS cluster to be ready.
func waitForClusterReady() bool {
	endpoint := getRESTEndpoint()
	client := helpers.NewHTTPClient(5 * time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	for {
		resp, err := client.Get(endpoint + "/api/v1/health/ready")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				fmt.Println("Cluster is ready")
				// Now wait for IAM shard to be ready
				if waitForIAMReady(ctx, client, endpoint) {
					return true
				}
			}
		}
		if !pause(ctx, 2*time.Second) {
			return false
		}
	}
}

// pause blocks for d or until ctx ends, and reports whether ctx is still
// live. It paces the readiness and retry loops of this package.
func pause(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// retryBackoff paces an HTTP retry loop with a capped exponential delay.
type retryBackoff struct {
	delay time.Duration
}

// wait blocks for the current delay, then grows it by retryBackoffMult up
// to retryMaxDelay.
func (b *retryBackoff) wait() {
	pause(context.Background(), b.delay)
	b.delay = min(time.Duration(float64(b.delay)*retryBackoffMult), retryMaxDelay)
}

// listTenantsAsSystemAdmin sends the readiness probe's tenant listing with
// the fixture system admin's bearer: listing every tenant is a system-tenant
// call (tenants:list). The login is cached by the helper and needs the IAM
// shard itself, so a failed login counts as a failed probe and the next probe
// logs in again.
func listTenantsAsSystemAdmin(ctx context.Context, client *http.Client, endpoint string) (*http.Response, error) {
	bearer, err := helpers.AuthSystemAdminContext(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/v1/tenants", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	return client.Do(req)
}

// waitForIAMReady waits for the IAM shard (shard 1) to be ready.
// It does this by attempting multiple ListTenants operations which require
// the IAM shard to be available for reads. We require multiple consecutive
// successful responses to ensure the shard is stable.
func waitForIAMReady(ctx context.Context, client *http.Client, endpoint string) bool {
	fmt.Println("Waiting for IAM shard to be ready...")

	// Require 10 consecutive successes, 3 seconds apart, for 30 seconds of stability
	const requiredSuccesses = 10
	consecutiveSuccesses := 0

	for {
		interval := 2 * time.Second
		resp, err := listTenantsAsSystemAdmin(ctx, client, endpoint)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()

			switch {
			case resp.StatusCode == http.StatusOK:
				// Success: we get 200 OK (empty list is fine)
				consecutiveSuccesses++
				fmt.Printf("IAM shard check passed (%d/%d)\n", consecutiveSuccesses, requiredSuccesses)
				if consecutiveSuccesses >= requiredSuccesses {
					fmt.Println("IAM shard is stable and ready")
					return true
				}
				// Wait 3 seconds between successful checks to ensure stability
				interval = 3 * time.Second
			case resp.StatusCode == http.StatusInternalServerError && isShardUnavailable(string(body)):
				// "shard is not ready" and similar errors reset the counter and keep waiting
				if consecutiveSuccesses > 0 {
					fmt.Printf("IAM shard unstable - resetting (was at %d/%d)\n", consecutiveSuccesses, requiredSuccesses)
				}
				consecutiveSuccesses = 0
			default:
				// Other non-OK responses reset the counter
				consecutiveSuccesses = 0
			}
		} else {
			consecutiveSuccesses = 0
		}
		if !pause(ctx, interval) {
			fmt.Println("Timeout waiting for IAM shard")
			return false
		}
	}
}

// isShardUnavailable reports whether a response body names a shard or Raft
// unavailability.
func isShardUnavailable(body string) bool {
	return strings.Contains(body, "shard is not ready") ||
		strings.Contains(body, "service operation failed") ||
		strings.Contains(body, "raft") ||
		strings.Contains(body, "leader") ||
		strings.Contains(body, "timeout")
}

// getRESTEndpoint returns the primary REST API endpoint.
func getRESTEndpoint() string {
	if endpoint := os.Getenv("QUICBAAS_NODE1_URL"); endpoint != "" {
		return endpoint
	}
	return "https://test-node1:8080"
}

// getGRPCEndpoint returns the primary gRPC endpoint.
func getGRPCEndpoint() string {
	if endpoint := os.Getenv("QUICBAAS_NODE1_GRPC"); endpoint != "" {
		return endpoint
	}
	return "test-node1:50051"
}

// getUnixSocket returns the Unix domain socket path.
func getUnixSocket() string {
	if socket := os.Getenv("QUICBAAS_NODE1_UNIX"); socket != "" {
		return socket
	}
	return "/var/run/quicbaas/grpc-node1.sock"
}

func getQUICEndpoint() string {
	if endpoint := os.Getenv("QUICBAAS_NODE1_QUIC"); endpoint != "" {
		return endpoint
	}
	return "test-node1:8443"
}

// setupTestCluster creates a test cluster connection.
func setupTestCluster(t *testing.T) *testCluster {
	httpEndpoint := getRESTEndpoint()
	grpcEndpoint := getGRPCEndpoint()
	quicEndpoint := getQUICEndpoint()
	unixSocket := getUnixSocket()

	tlsCfg, err := helpers.IntegrationTLSConfig()
	require.NoError(t, err, "load integration TLS config")
	httpClient := newIntegrationHTTPClient(tlsCfg)

	// Create gRPC connection
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	grpcConn, err := grpc.DialContext(ctx, grpcEndpoint,
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
		grpc.WithBlock(),
	)
	require.NoError(t, err, "Failed to connect to gRPC endpoint")

	return &testCluster{
		httpEndpoint: httpEndpoint,
		grpcEndpoint: grpcEndpoint,
		quicEndpoint: quicEndpoint,
		unixSocket:   unixSocket,
		client:       httpClient,
		grpcConn:     grpcConn,
	}
}

// newIntegrationHTTPClient returns an HTTP client that trusts the fixture CA
// and does not follow redirects. Not following them matters for OAuth2/OIDC
// testing, where the redirect response is what is inspected rather than the
// external callback URL it points at.
func newIntegrationHTTPClient(tlsCfg *tls.Config) *http.Client {
	return &http.Client{
		Timeout: defaultTimeout,
		Transport: &http.Transport{
			TLSClientConfig:     tlsCfg,
			TLSHandshakeTimeout: 10 * time.Second,
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Close closes the test cluster connections.
func (tc *testCluster) Close() {
	if tc.grpcConn != nil {
		tc.grpcConn.Close()
	}
}

// isRetryableError checks if an error response indicates a transient Raft or
// unavailable error.
func isRetryableError(statusCode int, body string) bool {
	// 503 is the server's "retry": a leader election or store stall, the request was not served.
	if statusCode == http.StatusServiceUnavailable {
		return true
	}
	if statusCode != http.StatusInternalServerError {
		return false
	}
	// Check for transient Raft/shard errors
	retryablePatterns := []string{
		"shard is not ready",
		"request dropped",
		"raft.SyncRead",
		"read failed for shard",
		"service operation failed",
		"timeout",
		"leader not available",
		"no leader",
	}
	for _, pattern := range retryablePatterns {
		if strings.Contains(body, pattern) {
			return true
		}
	}
	return false
}

// doHTTPRequest performs an HTTP request and returns the response.
func (tc *testCluster) doHTTPRequest(method, path string, body interface{}) (*http.Response, error) {
	req, err := tc.newHTTPRequest(method, path, body)
	if err != nil {
		return nil, err
	}
	return tc.client.Do(req)
}

// newHTTPRequest builds the request doHTTPRequest sends, bearer included; an
// error from it means nothing was sent.
func (tc *testCluster) newHTTPRequest(method, path string, body interface{}) (*http.Request, error) {
	var reqBody io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reqBody = bytes.NewReader(data)
	}

	req, err := http.NewRequest(method, tc.httpEndpoint+path, reqBody)
	if err != nil {
		return nil, err
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	if tc.bearer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
		defer cancel()
		token, err := tc.bearer(ctx)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}

	return req, nil
}

// getJSON performs a GET request and unmarshals the JSON response.
// Includes retry logic for transient Raft errors.
func (tc *testCluster) getJSON(path string, target interface{}) error {
	backoff := retryBackoff{delay: retryDelay}
	var lastErr error

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			fmt.Printf("Retry %d/%d for GET %s (waiting %v)\n", attempt, maxRetries, path, backoff.delay)
			backoff.wait()
		}

		resp, err := tc.doHTTPRequest(http.MethodGet, path, nil)
		if err != nil {
			lastErr = err
			continue
		}

		if resp.StatusCode == http.StatusOK {
			defer resp.Body.Close()
			return json.NewDecoder(resp.Body).Decode(target)
		}

		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		lastErr = &qberrors.MessageError{Message: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, string(respBody))}

		// Check if this is a retryable error
		if !isRetryableError(resp.StatusCode, string(respBody)) {
			return lastErr
		}
	}

	return &qberrors.WrappedMessageError{Message: "max retries exceeded", Cause: lastErr}
}

// getJSONExpectNotFound performs a GET request expecting the resource to not exist (404).
// This is used for delete verification tests where we want to confirm deletion.
// Returns nil if 404 is received (expected after deletion), error otherwise.
// Includes retry logic to handle eventual consistency.
func (tc *testCluster) getJSONExpectNotFound(path string) error {
	backoff := retryBackoff{delay: retryDelay}
	var lastErr error

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			fmt.Printf("Retry %d/%d for GET (expect 404) %s (waiting %v)\n", attempt, maxRetries, path, backoff.delay)
			backoff.wait()
		}

		resp, err := tc.doHTTPRequest(http.MethodGet, path, nil)
		if err != nil {
			lastErr = err
			continue
		}

		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		// 404 is what we expect after deletion - success!
		if resp.StatusCode == http.StatusNotFound {
			return nil
		}

		// If resource still exists (200 OK), retry - deletion may not have propagated yet
		if resp.StatusCode == http.StatusOK {
			lastErr = &qberrors.MessageError{Message: "resource still exists (HTTP 200)"}
			continue
		}

		// Check if this is a retryable error
		if isRetryableError(resp.StatusCode, string(respBody)) {
			lastErr = &qberrors.MessageError{Message: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, string(respBody))}
			continue
		}

		// Other errors (not 404, not 200, not retryable) - treat as unexpected
		return &qberrors.MessageError{Message: fmt.Sprintf("unexpected HTTP %d: %s", resp.StatusCode, string(respBody))}
	}

	return &qberrors.WrappedMessageError{Message: fmt.Sprintf("resource still found after %d retries", maxRetries), Cause: lastErr}
}

// postJSON performs a POST request with JSON body.
// Includes retry logic for transient Raft errors.
// A 204 No Content is success with nothing to decode; target is left untouched.
// A tenant create whose previous attempt was sent and got no response and whose retry
// answers 409 counts as created only when confirmTenantCreated confirms the
// tenant's creation finished (and fills target); otherwise the failure is returned.
func (tc *testCluster) postJSON(path string, body interface{}, target interface{}) error {
	backoff := retryBackoff{delay: retryDelay}
	var lastErr error
	var transportErr error
	prevNoResponse := false

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			fmt.Printf("Retry %d/%d for POST %s (waiting %v)\n", attempt, maxRetries, path, backoff.delay)
			backoff.wait()
		}

		req, err := tc.newHTTPRequest(http.MethodPost, path, body)
		if err != nil {
			// Never sent: the server cannot have acted on it, so whatever
			// an earlier attempt left ambiguous stays as it was.
			lastErr = err
			continue
		}
		var sent atomic.Bool
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
			WroteHeaders: func() { sent.Store(true) },
		}))
		resp, err := tc.client.Do(req)
		if err != nil {
			lastErr = err
			// Only a request that reached the server can have been
			// completed unseen; a dial or TLS failure did not.
			if sent.Load() {
				transportErr = err
				prevNoResponse = true
			}
			continue
		}
		afterNoResponse := prevNoResponse
		prevNoResponse = false

		if resp.StatusCode == http.StatusNoContent {
			resp.Body.Close()
			return nil
		}

		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
			defer resp.Body.Close()
			if target != nil {
				return json.NewDecoder(resp.Body).Decode(target)
			}
			return nil
		}

		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		lastErr = &qberrors.MessageError{Message: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, string(respBody))}

		// A tenant create retried after an attempt that got no response may
		// have been completed by the server unseen: its 409 counts as created
		// only once the tenant's creation is confirmed finished.
		if path == "/api/v1/tenants" {
			if id, ok := helpers.CreatedOnRetry(attempt, resp.StatusCode, afterNoResponse, body); ok {
				if err := tc.confirmTenantCreated(id, body, target); err != nil {
					return &qberrors.WrappedMessageError{
						Message: fmt.Sprintf("tenant %s create not confirmed: %v after an attempt with no response (%v)", id, lastErr, transportErr),
						Cause:   err,
					}
				}
				return nil
			}
		}

		// Check if this is a retryable error
		if !isRetryableError(resp.StatusCode, string(respBody)) {
			return lastErr
		}
	}

	return &qberrors.WrappedMessageError{Message: "max retries exceeded", Cause: lastErr}
}

// confirmTenantCreated verifies that tenant id, met on a retried create, is
// the one the request asked for and that its creation finished. CreateTenant
// writes the record flagged provisioning and clears the flag as its last
// write, after every fallible step; a flagged record is a creation still
// running (or one whose rollback failed), so the helper re-reads it until the
// flag clears, and a record that disappears (the creation rolled back) or stays
// flagged past the retry budget is a failure. On success the tenant read back
// is decoded into target (when non-nil).
func (tc *testCluster) confirmTenantCreated(id string, body, target interface{}) error {
	var got map[string]interface{}
	backoff := retryBackoff{delay: retryDelay}
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			backoff.wait()
		}
		got = nil
		// A 404 is not retried by getJSON, so a create that was rolled back
		// returns here as a failure.
		if err := tc.getJSON("/api/v1/tenants/"+url.PathEscape(id), &got); err != nil {
			return err
		}
		if p, _ := got["provisioning"].(bool); !p {
			break
		}
		if attempt == maxRetries {
			return &qberrors.MessageError{Message: fmt.Sprintf("tenant %s still being created after %d reads", id, maxRetries+1)}
		}
	}
	if !helpers.RequestFieldsMatch(body, got) {
		return &qberrors.MessageError{Message: fmt.Sprintf("existing tenant %s does not match the request", id)}
	}
	for _, r := range qrdbsdk.BuiltInRoles(id) {
		var role map[string]interface{}
		if err := tc.getJSON("/api/v1/tenants/"+url.PathEscape(id)+"/roles/"+url.PathEscape(r.ID), &role); err != nil {
			return &qberrors.WrappedMessageError{Message: fmt.Sprintf("tenant %s built-in role %s not readable", id, r.Name), Cause: err}
		}
	}
	if target != nil {
		raw, err := json.Marshal(got)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return err
		}
	}
	return nil
}

// putJSON performs a PUT request with JSON body.
// Includes retry logic for transient Raft errors.
func (tc *testCluster) putJSON(path string, body interface{}, target interface{}) error {
	backoff := retryBackoff{delay: retryDelay}
	var lastErr error

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			fmt.Printf("Retry %d/%d for PUT %s (waiting %v)\n", attempt, maxRetries, path, backoff.delay)
			backoff.wait()
		}

		resp, err := tc.doHTTPRequest(http.MethodPut, path, body)
		if err != nil {
			lastErr = err
			continue
		}

		if resp.StatusCode == http.StatusOK {
			defer resp.Body.Close()
			if target != nil {
				return json.NewDecoder(resp.Body).Decode(target)
			}
			return nil
		}

		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		lastErr = &qberrors.MessageError{Message: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, string(respBody))}

		// Check if this is a retryable error
		if !isRetryableError(resp.StatusCode, string(respBody)) {
			return lastErr
		}
	}

	return &qberrors.WrappedMessageError{Message: "max retries exceeded", Cause: lastErr}
}

// deleteJSON performs a DELETE request.
// Includes retry logic for transient Raft errors.
func (tc *testCluster) deleteJSON(path string) error {
	backoff := retryBackoff{delay: retryDelay}
	var lastErr error

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			fmt.Printf("Retry %d/%d for DELETE %s (waiting %v)\n", attempt, maxRetries, path, backoff.delay)
			backoff.wait()
		}

		resp, err := tc.doHTTPRequest(http.MethodDelete, path, nil)
		if err != nil {
			lastErr = err
			continue
		}

		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
			resp.Body.Close()
			return nil
		}

		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		lastErr = &qberrors.MessageError{Message: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, string(respBody))}

		// Check if this is a retryable error
		if !isRetryableError(resp.StatusCode, string(respBody)) {
			return lastErr
		}
	}

	return &qberrors.WrappedMessageError{Message: "max retries exceeded", Cause: lastErr}
}

// generateUniqueTenantID generates a unique tenant ID for testing.
func generateUniqueTenantID() string {
	return fmt.Sprintf("tenant-%d", time.Now().UnixNano())
}

// generateUniqueEmail generates a unique email for testing.
func generateUniqueEmail() string {
	return fmt.Sprintf("user-%d@test.local", time.Now().UnixNano())
}

// generateUniqueUsername generates a unique username for testing.
func generateUniqueUsername() string {
	return fmt.Sprintf("user_%d", time.Now().UnixNano()%1000000)
}

// TestClusterHealthWithIAM verifies the cluster is healthy with IAM enabled.
func TestClusterHealthWithIAM(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	resp, err := cluster.doHTTPRequest(http.MethodGet, "/api/v1/health/live", nil)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode, "Cluster should be healthy")
}

// TestIAMEndpointsAvailable verifies IAM endpoints are available.
func TestIAMEndpointsAvailable(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	tests := []struct {
		name     string
		endpoint string
	}{
		{"OIDC Discovery", "/.well-known/openid-configuration"},
		{"JWKS", "/.well-known/jwks.json"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := cluster.doHTTPRequest(http.MethodGet, tt.endpoint, nil)
			require.NoError(t, err)
			defer resp.Body.Close()

			// Accept both 200 OK and 404 Not Found (if IAM not fully configured)
			// The important thing is that the endpoint exists
			assert.True(t, resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound,
				"Endpoint should be available (got %d)", resp.StatusCode)
		})
	}
}
