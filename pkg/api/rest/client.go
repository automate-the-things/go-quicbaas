//go:build rest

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

package rest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// RESTClient implements the QuicBaaS SDK client interfaces using REST API.
type RESTClient struct {
	baseURL string
	// httpClient is the client the options built or supplied, without the
	// credential guard. Requests go out through guardedClient; Close needs
	// this one to reach the transport's idle connections.
	httpClient *http.Client
	// guardedClient is a copy of httpClient that sends a credential neither
	// in clear text nor across a redirect to another address.
	guardedClient *http.Client
	logger        *logger.Logger
	// namedTenant is sent as X-Tenant-ID on every request (WithNamedTenant).
	namedTenant string
	// authToken is sent as a bearer in Authorization on every request
	// (WithAuthToken). It is never logged.
	authToken string
}

// errPlaintextToken refuses a request that would carry a credential, such as
// the session token, over anything but https.
var errPlaintextToken = stderrors.New("rest client: refusing to send a credential over a connection that is not https")

// ClientOption configures the REST client.
type ClientOption func(*RESTClient) error

// NewRESTClient creates a new REST API client with optional configuration.
func NewRESTClient(baseURL string, log *logger.Logger, opts ...ClientOption) (*RESTClient, error) {
	if baseURL == "" {
		return nil, api.NewRequiredFieldError("baseURL")
	}

	if log == nil {
		return nil, api.NewNilInputError("rest.NewRESTClient", "logger")
	}

	client := &RESTClient{
		baseURL:    baseURL,
		httpClient: sdktransport.NewTLS13Client(30 * time.Second),
		logger:     log,
	}

	// Apply options
	for _, opt := range opts {
		if err := opt(client); err != nil {
			return nil, api.NewConfigurationError("rest.NewRESTClient", "apply client option", err)
		}
	}
	client.guardedClient = guardCredentials(client.httpClient)

	return client, nil
}

// guardCredentials returns a copy of c with the SDK's shared credential
// policy: a request that carries a credential is refused over anything but
// https, and follows no redirect to another address. c is not changed.
func guardCredentials(c *http.Client) *http.Client {
	guarded := *c
	guarded.Transport = sdktransport.PlaintextCredentialGuard(unguardedTransport{c}, errPlaintextToken)
	guarded.CheckRedirect = sdktransport.CredentialRedirectPolicy(c.CheckRedirect)
	return &guarded
}

// unguardedTransport sends requests through client's transport, or
// the shared TLS 1.3 transport when it has none.
type unguardedTransport struct{ client *http.Client }

// RoundTrip implements http.RoundTripper.
func (u unguardedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if u.client.Transport == nil {
		return sdktransport.TLS13Transport().RoundTrip(req)
	}
	return u.client.Transport.RoundTrip(req)
}

// WithTimeout sets the HTTP client timeout.
func WithTimeout(timeout time.Duration) ClientOption {
	return func(c *RESTClient) error {
		if timeout <= 0 {
			return api.NewInvalidInputError("timeout must be positive")
		}
		c.httpClient.Timeout = timeout
		return nil
	}
}

// WithTLSConfig sets custom TLS configuration. The client accepts TLS 1.3
// only, whatever version tlsConfig names.
func WithTLSConfig(tlsConfig *tls.Config) ClientOption {
	return func(c *RESTClient) error {
		if tlsConfig == nil {
			return api.NewNilInputError("rest.WithTLSConfig", "tlsConfig")
		}
		c.httpClient.Transport = sdktransport.RefuseBelowTLS13(&http.Transport{
			TLSClientConfig: sdktransport.TLS13ClientConfig(tlsConfig),
		})
		return nil
	}
}

// WithHTTPClient sets a caller-supplied HTTP client, overriding the default
// http.Client the constructor otherwise builds. This is the seam the QUIC
// (HTTP/3) CLI clients use to reuse this REST-dialect client unchanged: they
// supply an *http.Client whose Transport is quic-go's http3.Transport, so
// requests are framed as HTTP/3 while every endpoint mapping, JSON
// marshaling, and error decoding in this file stays identical to plain
// REST.
func WithHTTPClient(client *http.Client) ClientOption {
	return func(c *RESTClient) error {
		if client == nil {
			return api.NewNilInputError("rest.WithHTTPClient", "client")
		}
		c.httpClient = client
		return nil
	}
}

// WithNamedTenant names tenantID in X-Tenant-ID on every request. The server
// runs the request in the caller's own tenant when it names that tenant and
// refuses any other; naming a tenant grants nothing. An empty tenantID names
// no tenant.
func WithNamedTenant(tenantID string) ClientOption {
	return func(c *RESTClient) error {
		c.namedTenant = tenantID
		return nil
	}
}

// setNamedTenant names the client's tenant (WithNamedTenant) in X-Tenant-ID.
func (c *RESTClient) setNamedTenant(req *http.Request) {
	if c.namedTenant != "" {
		req.Header.Set("X-Tenant-ID", c.namedTenant)
	}
}

// WithAuthToken sends token as "Authorization: Bearer <token>" on every
// request, so the server authenticates the caller's session. An empty token
// sends no Authorization header.
func WithAuthToken(token string) ClientOption {
	return func(c *RESTClient) error {
		c.authToken = token
		return nil
	}
}

// setAuthToken sends the client's session token (WithAuthToken) as a bearer.
func (c *RESTClient) setAuthToken(req *http.Request) {
	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}
}

// WithTLS configures TLS with optional client certificates.
func WithTLS(certFile, keyFile, caFile string) ClientOption {
	return func(c *RESTClient) error {
		tlsConfig := &tls.Config{
			MinVersion: tls.VersionTLS13,
		}

		// Load client certificates if provided
		if certFile != "" && keyFile != "" {
			cert, err := tls.LoadX509KeyPair(certFile, keyFile)
			if err != nil {
				return api.NewOperationFailedError("load client certificates", err)
			}
			tlsConfig.Certificates = []tls.Certificate{cert}
		}

		// Load CA certificate if provided
		if caFile != "" {
			caCert, err := os.ReadFile(caFile)
			if err != nil {
				return api.NewOperationFailedError("read CA certificate", err)
			}

			caCertPool := x509.NewCertPool()
			if !caCertPool.AppendCertsFromPEM(caCert) {
				return api.NewInvalidFormatError("CA certificate", nil)
			}
			tlsConfig.RootCAs = caCertPool
		}

		c.httpClient.Transport = sdktransport.RefuseBelowTLS13(&http.Transport{
			TLSClientConfig: tlsConfig,
		})
		return nil
	}
}

// Close closes the REST client's idle connections. The guard in front of the
// transport does not forward that call, so it goes to the unguarded client.
func (c *RESTClient) Close() error {
	c.httpClient.CloseIdleConnections()
	return nil
}

// =============================================================================
// CryptoClient Interface Implementation
// =============================================================================

// KMSEncrypt encrypts plaintext using the specified key.
func (c *RESTClient) KMSEncrypt(ctx context.Context, req *service.EncryptRequest) (*service.EncryptResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.KMSEncrypt", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/kms/encrypt/%s", req.KeyID)

	reqBody := map[string]interface{}{
		"plaintext": req.Plaintext,
	}
	if len(req.Context) > 0 {
		reqBody["context"] = req.Context
	}

	var resp service.EncryptResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, reqBody, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSDecrypt decrypts ciphertext using the specified key.
func (c *RESTClient) KMSDecrypt(ctx context.Context, req *service.DecryptRequest) (*service.DecryptResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.KMSDecrypt", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/kms/decrypt/%s", req.KeyID)

	reqBody := map[string]interface{}{
		"ciphertext": req.Ciphertext,
	}
	if len(req.Context) > 0 {
		reqBody["context"] = req.Context
	}

	var resp service.DecryptResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, reqBody, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSGenerateDataKey generates a new data encryption key.
// Uses the REST-specific DataKeyRESTRequest type.
func (c *RESTClient) KMSGenerateDataKey(ctx context.Context, req *DataKeyRESTRequest) (*DataKeyRESTResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.KMSGenerateDataKey", "request")
	}

	// For data key generation, we need a key name from context or use default
	// The endpoint requires a key name, so we'll use "default" if not specified
	keyName := "default"
	endpoint := fmt.Sprintf("/api/v1/crypto/datakey/%s", keyName)

	var resp DataKeyRESTResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSGenerateDataKeyWithKEK generates a new data encryption key wrapped with specified KEK.
func (c *RESTClient) KMSGenerateDataKeyWithKEK(ctx context.Context, kekName string, req *DataKeyRESTRequest) (*DataKeyRESTResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.KMSGenerateDataKeyWithKEK", "request")
	}

	if kekName == "" {
		return nil, api.NewRequiredFieldError("KEK name")
	}

	endpoint := fmt.Sprintf("/api/v1/crypto/datakey/%s", kekName)

	var resp DataKeyRESTResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// =============================================================================
// KMSClient Interface Implementation
// =============================================================================

// KMSGenerateKey creates a new cryptographic key.
// Uses REST-specific types that don't depend on service.KeySpec.
func (c *RESTClient) KMSGenerateKey(ctx context.Context, req *GenerateKeyRESTRequest) (*GenerateKeyRESTResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.KMSGenerateKey", "request")
	}

	endpoint := "/api/v1/kms/keys"

	var resp GenerateKeyRESTResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSImportKey imports an external key.
// Uses REST-specific types that don't depend on service.KeySpec.
func (c *RESTClient) KMSImportKey(ctx context.Context, req *ImportKeyRESTRequest) (*GenerateKeyRESTResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.KMSImportKey", "request")
	}

	endpoint := "/api/v1/kms/keys/import"

	var resp GenerateKeyRESTResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSGetKey retrieves key metadata by ID.
func (c *RESTClient) KMSGetKey(ctx context.Context, keyID string) (*GetKeyRESTResponse, error) {
	if keyID == "" {
		return nil, api.NewRequiredFieldError("keyID")
	}

	endpoint := fmt.Sprintf("/api/v1/kms/keys/%s", keyID)

	var resp GetKeyRESTResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSListKeys lists all keys matching optional filters.
func (c *RESTClient) KMSListKeys(ctx context.Context, limit int, cursor string) (*ListKeysRESTResponse, error) {
	if limit <= 0 {
		limit = 100
	}

	endpoint := fmt.Sprintf("/api/v1/kms/keys?limit=%d", limit)
	if cursor != "" {
		endpoint += "&cursor=" + url.QueryEscape(cursor)
	}

	var resp ListKeysRESTResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSRotateKey creates a new version of an existing key.
func (c *RESTClient) KMSRotateKey(ctx context.Context, keyID string) (*RotateKeyRESTResponse, error) {
	if keyID == "" {
		return nil, api.NewRequiredFieldError("keyID")
	}

	endpoint := fmt.Sprintf("/api/v1/kms/keys/%s/rotate", keyID)

	var resp RotateKeyRESTResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSDeleteKey schedules a key for deletion.
func (c *RESTClient) KMSDeleteKey(ctx context.Context, keyID string) (*DeleteKeyRESTResponse, error) {
	if keyID == "" {
		return nil, api.NewRequiredFieldError("keyID")
	}

	endpoint := fmt.Sprintf("/api/v1/kms/keys/%s", keyID)

	var resp DeleteKeyRESTResponse
	if err := c.doRequest(ctx, http.MethodDelete, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSListKeyVersions lists all versions of a key.
func (c *RESTClient) KMSListKeyVersions(ctx context.Context, keyID string) (*ListKeyVersionsRESTResponse, error) {
	if keyID == "" {
		return nil, api.NewRequiredFieldError("keyID")
	}

	endpoint := fmt.Sprintf("/api/v1/kms/keys/%s/versions", keyID)

	var resp ListKeyVersionsRESTResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSUpdateKeyStatus updates the status of a key.
func (c *RESTClient) KMSUpdateKeyStatus(ctx context.Context, keyID string, req *UpdateKeyStatusRESTRequest) (*UpdateKeyStatusRESTResponse, error) {
	if keyID == "" {
		return nil, api.NewRequiredFieldError("keyID")
	}

	if req == nil {
		return nil, api.NewNilInputError("RESTClient.KMSUpdateKeyStatus", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/kms/keys/%s/status", keyID)

	var resp UpdateKeyStatusRESTResponse
	if err := c.doRequest(ctx, http.MethodPut, endpoint, req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSExportKey exports key material wrapped with a wrapping key.
func (c *RESTClient) KMSExportKey(ctx context.Context, req *service.ExportKeyRequest) (*service.ExportKeyResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.KMSExportKey", "request")
	}

	if req.KeyID == "" {
		return nil, api.NewRequiredFieldError("keyID")
	}

	endpoint := fmt.Sprintf("/api/v1/kms/keys/%s/export", url.PathEscape(req.KeyID))

	var resp service.ExportKeyResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSUnwrapKey imports key material that was wrapped with a wrapping key.
func (c *RESTClient) KMSUnwrapKey(ctx context.Context, req *service.UnwrapKeyRequest) (*service.UnwrapKeyResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.KMSUnwrapKey", "request")
	}

	endpoint := "/api/v1/kms/keys/unwrap"

	var resp service.UnwrapKeyResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSSetKeySafety sets AEAD safety limits for a key.
func (c *RESTClient) KMSSetKeySafety(ctx context.Context, req *service.SetKeySafetyRequest) (*service.SetKeySafetyResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.KMSSetKeySafety", "request")
	}

	if req.KeyID == "" {
		return nil, api.NewRequiredFieldError("keyID")
	}

	endpoint := fmt.Sprintf("/api/v1/kms/keys/%s/safety", url.PathEscape(req.KeyID))

	var resp service.SetKeySafetyResponse
	if err := c.doRequest(ctx, http.MethodPut, endpoint, req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSSafetyCheck checks AEAD safety status for all keys approaching limits.
func (c *RESTClient) KMSSafetyCheck(ctx context.Context, req *service.SafetyCheckRequest) (*service.SafetyCheckResponse, error) {
	if req == nil {
		req = &service.SafetyCheckRequest{}
	}

	endpoint := "/api/v1/kms/safety/check"
	if req.ThresholdPercent > 0 {
		endpoint += fmt.Sprintf("?threshold_percent=%s",
			url.QueryEscape(strconv.FormatFloat(req.ThresholdPercent, 'f', -1, 64)))
	}

	var resp service.SafetyCheckResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// KMSSafetyReport generates a detailed AEAD safety report for all keys.
func (c *RESTClient) KMSSafetyReport(ctx context.Context, req *service.SafetyReportRequest) (*service.SafetyReportResponse, error) {
	if req == nil {
		req = &service.SafetyReportRequest{}
	}

	endpoint := "/api/v1/kms/safety/report"
	if req.IncludeDetails {
		endpoint += "?include_details=true"
	}

	var resp service.SafetyReportResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// =============================================================================
// SecretsClient Interface Implementation
// =============================================================================

// StoreSecret stores a new secret or creates a new version.
func (c *RESTClient) StoreSecret(ctx context.Context, req *service.StoreSecretRequest) (*service.StoreSecretResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.StoreSecret", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/secrets/%s", req.Name)

	var resp service.StoreSecretResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// GetSecret retrieves a secret by name and optional version.
func (c *RESTClient) GetSecret(ctx context.Context, req *service.GetSecretRequest) (*service.GetSecretResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.GetSecret", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/secrets/%s", req.SecretID)
	if req.Version > 0 {
		endpoint += "?version=" + strconv.FormatUint(req.Version, 10)
	}

	var resp service.GetSecretResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// ListSecrets lists all secrets.
func (c *RESTClient) ListSecrets(ctx context.Context, req *service.ListSecretsRequest) (*service.ListSecretsResponse, error) {
	if req == nil {
		req = &service.ListSecretsRequest{}
	}

	endpoint := fmt.Sprintf("/api/v1/secrets?limit=%d", req.Limit)
	if req.Cursor != "" {
		endpoint += "&cursor=" + url.QueryEscape(req.Cursor)
	}
	if req.Prefix != "" {
		endpoint += "&prefix=" + url.QueryEscape(req.Prefix)
	}

	var resp service.ListSecretsResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// DeleteSecret deletes a secret.
func (c *RESTClient) DeleteSecret(ctx context.Context, req *service.DeleteSecretRequest) (*service.DeleteSecretResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.DeleteSecret", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/secrets/%s", req.SecretID)
	if req.PermanentlyDelete {
		endpoint += "?destroy=true"
	}

	var resp service.DeleteSecretResponse
	if err := c.doRequest(ctx, http.MethodDelete, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// ListSecretVersions lists all versions of a secret.
func (c *RESTClient) ListSecretVersions(ctx context.Context, req *service.ListSecretVersionsRequest) (*service.ListSecretVersionsResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.ListSecretVersions", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/secrets/%s/versions", req.SecretID)

	var resp service.ListSecretVersionsResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// RollbackSecret rolls back to a previous version.
func (c *RESTClient) RollbackSecret(ctx context.Context, req *service.RollbackSecretRequest) (*service.RollbackSecretResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.RollbackSecret", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/secrets/%s/rollback", req.SecretID)

	reqBody := map[string]interface{}{
		"version": req.TargetVersion,
	}

	var resp service.RollbackSecretResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, reqBody, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// RotateSecret rotates a secret to a new value.
func (c *RESTClient) RotateSecret(ctx context.Context, req *service.RotateSecretRequest) (*service.RotateSecretResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.RotateSecret", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/secrets/%s/rotate", req.SecretID)

	var resp service.RotateSecretResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// UpdateSecretStatus updates the status of a secret version.
func (c *RESTClient) UpdateSecretStatus(ctx context.Context, req *service.UpdateSecretStatusRequest) (*service.UpdateSecretStatusResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.UpdateSecretStatus", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/secrets/%s/status", req.SecretID)

	var resp service.UpdateSecretStatusResponse
	if err := c.doRequest(ctx, http.MethodPut, endpoint, req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// GetSecretsByPrefix retrieves all secrets matching a path prefix.
func (c *RESTClient) GetSecretsByPrefix(ctx context.Context, req *service.GetSecretsByPrefixRequest) (*service.GetSecretsByPrefixResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.GetSecretsByPrefix", "request")
	}

	if req.Prefix == "" {
		return nil, api.NewRequiredFieldError("prefix")
	}

	endpoint := fmt.Sprintf("/api/v1/secrets/prefix/%s", url.PathEscape(req.Prefix))
	params := url.Values{}
	if !req.IncludeData {
		params.Add("include_data", "false")
	}
	if req.Limit > 0 {
		params.Add("limit", strconv.Itoa(req.Limit))
	}
	if req.Cursor != "" {
		params.Add("cursor", req.Cursor)
	}
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}

	var resp service.GetSecretsByPrefixResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// WatchSecretsByPrefix watches for secret changes matching a prefix.
// Returns a channel that receives secret changes via Server-Sent Events (SSE).
func (c *RESTClient) WatchSecretsByPrefix(ctx context.Context, req *service.WatchSecretsRequest) (<-chan *service.SecretChange, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.WatchSecretsByPrefix", "request")
	}

	if req.Prefix == "" {
		return nil, api.NewRequiredFieldError("prefix")
	}

	endpoint := fmt.Sprintf("/api/v1/secrets/watch/%s", url.PathEscape(req.Prefix))
	if req.StartVersion > 0 {
		endpoint += "?start_version=" + strconv.FormatInt(req.StartVersion, 10)
	}

	fullURL := c.baseURL + endpoint

	// Create request
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, api.NewOperationFailedError("create request", err)
	}

	// Set SSE headers
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Cache-Control", "no-cache")
	httpReq.Header.Set("Connection", "keep-alive")
	c.setNamedTenant(httpReq)
	c.setAuthToken(httpReq)

	// Execute request
	resp, err := c.guardedClient.Do(httpReq)
	if err != nil {
		return nil, api.NewOperationFailedError("HTTP request", err)
	}

	// Check status code
	if resp.StatusCode != http.StatusOK {
		return nil, watchStatusError(resp)
	}

	// The reader goroutine owns the body from here and closes it when the
	// stream ends.
	changes := make(chan *service.SecretChange, 100)
	go readSecretChanges(ctx, resp.Body, changes)

	return changes, nil
}

// watchStatusError closes resp's body and reports its non-OK status, with
// the body as detail when it can be read.
func watchStatusError(resp *http.Response) error {
	defer resp.Body.Close()
	detail, err := io.ReadAll(resp.Body)
	if err != nil {
		detail = []byte(err.Error())
	}
	return api.NewHTTPStatusError("RESTClient.WatchSecretsByPrefix", errorCodeForStatus(resp.StatusCode), resp.StatusCode, string(detail))
}

// readSecretChanges sends each "change" event of the SSE stream in body to
// changes until the stream ends or ctx is done, then closes body and
// changes.
func readSecretChanges(ctx context.Context, body io.ReadCloser, changes chan<- *service.SecretChange) {
	defer close(changes)
	defer body.Close()

	reader := bufio.NewReader(body)
	var eventType string
	var dataBuffer bytes.Buffer

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		line, err := reader.ReadString('\n')
		if err != nil {
			// Connection closed or error
			return
		}

		line = strings.TrimSpace(line)

		if line == "" {
			// Empty line marks end of event
			if eventType == "change" && dataBuffer.Len() > 0 {
				var change service.SecretChange
				if err := json.Unmarshal(dataBuffer.Bytes(), &change); err == nil {
					select {
					case changes <- &change:
					case <-ctx.Done():
						return
					}
				}
			}
			eventType = ""
			dataBuffer.Reset()
			continue
		}

		if strings.HasPrefix(line, "event:") {
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			dataBuffer.WriteString(data)
		}
	}
}

// =============================================================================
// SchedulerClient Interface Implementation
// =============================================================================

// SchedulerCreateJob creates a new scheduled job.
func (c *RESTClient) SchedulerCreateJob(ctx context.Context, req *service.CreateSchedulerJobRequest) (*service.CreateSchedulerJobResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.SchedulerCreateJob", "request")
	}

	endpoint := "/api/v1/scheduler/jobs"

	// Build REST request body
	restReq := &CreateSchedulerJobRESTRequest{
		Name:           req.Name,
		Description:    req.Description,
		OwnerType:      string(req.OwnerType),
		OwnerID:        req.OwnerID,
		TargetTenantID: req.TargetTenantID,
		Type:           string(req.Type),
		Schedule:       req.Schedule,
		Delay:          req.Delay,
		Handler:        req.Handler,
		Payload:        req.Payload,
		Priority:       req.Priority,
		Timeout:        req.Timeout,
		MaxRetries:     req.MaxRetries,
		Labels:         req.Labels,
	}

	// Format ExecuteAt as RFC3339 if set
	if !req.ExecuteAt.IsZero() {
		restReq.ExecuteAt = req.ExecuteAt.Format(time.RFC3339)
	}

	var restResp CreateSchedulerJobRESTResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, restReq, &restResp); err != nil {
		return nil, err
	}

	// Convert REST response to service response
	return &service.CreateSchedulerJobResponse{
		Job:       schedulerJobFromREST(restResp.Job),
		Timestamp: restResp.Timestamp,
	}, nil
}

// SchedulerGetJob retrieves a job by ID.
func (c *RESTClient) SchedulerGetJob(ctx context.Context, req *service.GetSchedulerJobRequest) (*service.GetSchedulerJobResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.SchedulerGetJob", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/scheduler/jobs/%d", req.JobID)
	if req.TenantID != "" {
		endpoint += "?tenant_id=" + url.QueryEscape(req.TenantID)
	}

	var restResp GetSchedulerJobRESTResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &restResp); err != nil {
		return nil, err
	}

	return &service.GetSchedulerJobResponse{
		Job:       schedulerJobFromREST(restResp.Job),
		Timestamp: restResp.Timestamp,
	}, nil
}

// SchedulerUpdateJob updates an existing job.
func (c *RESTClient) SchedulerUpdateJob(ctx context.Context, req *service.UpdateSchedulerJobRequest) (*service.UpdateSchedulerJobResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.SchedulerUpdateJob", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/scheduler/jobs/%d", req.JobID)
	if req.TenantID != "" {
		endpoint += "?tenant_id=" + url.QueryEscape(req.TenantID)
	}

	// Build REST request body
	restReq := &UpdateSchedulerJobRESTRequest{
		Name:           req.Name,
		Description:    req.Description,
		Schedule:       req.Schedule,
		Handler:        req.Handler,
		Payload:        req.Payload,
		Priority:       req.Priority,
		TimeoutSeconds: int64(req.Timeout.Seconds()),
		MaxRetries:     req.MaxRetries,
		Labels:         req.Labels,
	}

	// Format ExecuteAt as RFC3339 if set
	if !req.ExecuteAt.IsZero() {
		restReq.ExecuteAt = req.ExecuteAt.Format(time.RFC3339)
	}

	var restResp UpdateSchedulerJobRESTResponse
	if err := c.doRequest(ctx, http.MethodPut, endpoint, restReq, &restResp); err != nil {
		return nil, err
	}

	return &service.UpdateSchedulerJobResponse{
		Job:       schedulerJobFromREST(restResp.Job),
		Timestamp: restResp.Timestamp,
	}, nil
}

// SchedulerDeleteJob removes a scheduled job.
func (c *RESTClient) SchedulerDeleteJob(ctx context.Context, req *service.DeleteSchedulerJobRequest) (*service.DeleteSchedulerJobResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.SchedulerDeleteJob", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/scheduler/jobs/%d", req.JobID)
	params := url.Values{}
	if req.TenantID != "" {
		params.Add("tenant_id", req.TenantID)
	}
	if req.Force {
		params.Add("force", "true")
	}
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}

	var restResp DeleteSchedulerJobRESTResponse
	if err := c.doRequest(ctx, http.MethodDelete, endpoint, nil, &restResp); err != nil {
		return nil, err
	}

	return &service.DeleteSchedulerJobResponse{
		JobID:     restResp.JobID,
		Deleted:   restResp.Deleted,
		Timestamp: restResp.Timestamp,
	}, nil
}

// SchedulerListJobs returns jobs matching the query criteria.
func (c *RESTClient) SchedulerListJobs(ctx context.Context, req *service.ListSchedulerJobsRequest) (*service.ListSchedulerJobsResponse, error) {
	if req == nil {
		req = &service.ListSchedulerJobsRequest{}
	}

	endpoint := "/api/v1/scheduler/jobs"
	params := url.Values{}

	if req.OwnerType != "" {
		params.Add("owner_type", string(req.OwnerType))
	}
	if req.OwnerID != "" {
		params.Add("owner_id", req.OwnerID)
	}
	if req.TargetTenantID != "" {
		params.Add("target_tenant_id", req.TargetTenantID)
	}
	if req.Status != "" {
		params.Add("status", string(req.Status))
	}
	if req.Handler != "" {
		params.Add("handler", req.Handler)
	}
	if req.Limit > 0 {
		params.Add("limit", strconv.Itoa(req.Limit))
	}
	if req.Cursor != "" {
		params.Add("cursor", req.Cursor)
	}

	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}

	var restResp ListSchedulerJobsRESTResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &restResp); err != nil {
		return nil, err
	}

	// Convert REST jobs to service jobs
	jobs := make([]*service.SchedulerJob, 0, len(restResp.Jobs))
	for _, restJob := range restResp.Jobs {
		jobs = append(jobs, schedulerJobFromREST(restJob))
	}

	return &service.ListSchedulerJobsResponse{
		Jobs:       jobs,
		NextCursor: restResp.NextCursor,
		HasMore:    restResp.HasMore,
		TotalCount: restResp.TotalCount,
		Timestamp:  restResp.Timestamp,
	}, nil
}

// SchedulerTriggerJob immediately executes a job.
func (c *RESTClient) SchedulerTriggerJob(ctx context.Context, req *service.TriggerSchedulerJobRequest) (*service.TriggerSchedulerJobResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.SchedulerTriggerJob", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/scheduler/jobs/%d/trigger", req.JobID)
	if req.TenantID != "" {
		endpoint += "?tenant_id=" + url.QueryEscape(req.TenantID)
	}

	var restResp TriggerSchedulerJobRESTResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, nil, &restResp); err != nil {
		return nil, err
	}

	return &service.TriggerSchedulerJobResponse{
		JobID:     restResp.JobID,
		Status:    service.SchedulerJobStatus(restResp.Status),
		Timestamp: restResp.Timestamp,
	}, nil
}

// SchedulerPauseJob pauses a scheduled job.
func (c *RESTClient) SchedulerPauseJob(ctx context.Context, req *service.PauseSchedulerJobRequest) (*service.PauseSchedulerJobResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.SchedulerPauseJob", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/scheduler/jobs/%d/pause", req.JobID)
	if req.TenantID != "" {
		endpoint += "?tenant_id=" + url.QueryEscape(req.TenantID)
	}

	var restResp PauseSchedulerJobRESTResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, nil, &restResp); err != nil {
		return nil, err
	}

	return &service.PauseSchedulerJobResponse{
		JobID:     restResp.JobID,
		OldStatus: service.SchedulerJobStatus(restResp.OldStatus),
		NewStatus: service.SchedulerJobStatus(restResp.NewStatus),
		Timestamp: restResp.Timestamp,
	}, nil
}

// SchedulerResumeJob resumes a paused job.
func (c *RESTClient) SchedulerResumeJob(ctx context.Context, req *service.ResumeSchedulerJobRequest) (*service.ResumeSchedulerJobResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.SchedulerResumeJob", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/scheduler/jobs/%d/resume", req.JobID)
	if req.TenantID != "" {
		endpoint += "?tenant_id=" + url.QueryEscape(req.TenantID)
	}

	var restResp ResumeSchedulerJobRESTResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, nil, &restResp); err != nil {
		return nil, err
	}

	return &service.ResumeSchedulerJobResponse{
		JobID:     restResp.JobID,
		OldStatus: service.SchedulerJobStatus(restResp.OldStatus),
		NewStatus: service.SchedulerJobStatus(restResp.NewStatus),
		Timestamp: restResp.Timestamp,
	}, nil
}

// SchedulerCancelJob cancels a scheduled job.
func (c *RESTClient) SchedulerCancelJob(ctx context.Context, req *service.CancelSchedulerJobRequest) (*service.CancelSchedulerJobResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.SchedulerCancelJob", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/scheduler/jobs/%d/cancel", req.JobID)
	if req.TenantID != "" {
		endpoint += "?tenant_id=" + url.QueryEscape(req.TenantID)
	}

	// Build request body if reason is provided
	var reqBody interface{}
	if req.Reason != "" {
		reqBody = &CancelSchedulerJobRESTRequest{
			Reason: req.Reason,
		}
	}

	var restResp CancelSchedulerJobRESTResponse
	if err := c.doRequest(ctx, http.MethodPost, endpoint, reqBody, &restResp); err != nil {
		return nil, err
	}

	return &service.CancelSchedulerJobResponse{
		JobID:     restResp.JobID,
		OldStatus: service.SchedulerJobStatus(restResp.OldStatus),
		NewStatus: service.SchedulerJobStatus(restResp.NewStatus),
		Timestamp: restResp.Timestamp,
	}, nil
}

// SchedulerGetJobHistory returns execution history for a job.
func (c *RESTClient) SchedulerGetJobHistory(ctx context.Context, req *service.GetSchedulerJobHistoryRequest) (*service.GetSchedulerJobHistoryResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.SchedulerGetJobHistory", "request")
	}

	endpoint := fmt.Sprintf("/api/v1/scheduler/jobs/%d/history", req.JobID)
	params := url.Values{}

	if req.TenantID != "" {
		params.Add("tenant_id", req.TenantID)
	}
	if req.Limit > 0 {
		params.Add("limit", strconv.Itoa(req.Limit))
	}
	if req.Cursor != "" {
		params.Add("cursor", req.Cursor)
	}

	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}

	var restResp GetSchedulerJobHistoryRESTResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &restResp); err != nil {
		return nil, err
	}

	// Convert REST executions to service executions
	executions := make([]*service.SchedulerJobExecution, 0, len(restResp.Executions))
	for _, restExec := range restResp.Executions {
		executions = append(executions, schedulerExecutionFromREST(restExec))
	}

	return &service.GetSchedulerJobHistoryResponse{
		Executions: executions,
		NextCursor: restResp.NextCursor,
		HasMore:    restResp.HasMore,
		Timestamp:  restResp.Timestamp,
	}, nil
}

// SchedulerGetStatus returns scheduler status and statistics.
func (c *RESTClient) SchedulerGetStatus(ctx context.Context) (*service.GetSchedulerStatusResponse, error) {
	endpoint := "/api/v1/scheduler/status"

	var restResp GetSchedulerStatusRESTResponse
	if err := c.doRequest(ctx, http.MethodGet, endpoint, nil, &restResp); err != nil {
		return nil, err
	}

	var stats *service.SchedulerStats
	if restResp.Stats != nil {
		stats = &service.SchedulerStats{
			JobCount:     restResp.Stats.JobCount,
			RunningJobs:  restResp.Stats.RunningJobs,
			SuccessCount: restResp.Stats.SuccessCount,
			FailureCount: restResp.Stats.FailureCount,
			LastTickTime: restResp.Stats.LastTickTime,
			StartedAt:    restResp.Stats.StartedAt,
		}
	}

	return &service.GetSchedulerStatusResponse{
		Running:   restResp.Running,
		Stats:     stats,
		Timestamp: restResp.Timestamp,
	}, nil
}

// =============================================================================
// Scheduler Conversion Helpers
// =============================================================================

// schedulerJobFromREST converts a REST SchedulerJobRESTResponse to service.SchedulerJob.
func schedulerJobFromREST(restJob *SchedulerJobRESTResponse) *service.SchedulerJob {
	if restJob == nil {
		return nil
	}

	return &service.SchedulerJob{
		ID:             restJob.ID,
		Name:           restJob.Name,
		Description:    restJob.Description,
		OwnerType:      service.SchedulerOwnerType(restJob.OwnerType),
		OwnerID:        restJob.OwnerID,
		TargetTenantID: restJob.TargetTenantID,
		CreatedBy:      restJob.CreatedBy,
		Type:           service.SchedulerJobType(restJob.Type),
		Schedule:       restJob.Schedule,
		ExecuteAt:      restJob.ExecuteAt,
		Delay:          restJob.Delay,
		Handler:        restJob.Handler,
		Payload:        restJob.Payload,
		Priority:       restJob.Priority,
		Timeout:        restJob.Timeout,
		MaxRetries:     restJob.MaxRetries,
		Status:         service.SchedulerJobStatus(restJob.Status),
		LastRun:        restJob.LastRun,
		NextRun:        restJob.NextRun,
		RunCount:       restJob.RunCount,
		FailCount:      restJob.FailCount,
		LastError:      restJob.LastError,
		Labels:         restJob.Labels,
		CreatedAt:      restJob.CreatedAt,
		UpdatedAt:      restJob.UpdatedAt,
	}
}

// schedulerExecutionFromREST converts a REST SchedulerJobExecutionRESTResponse to service.SchedulerJobExecution.
func schedulerExecutionFromREST(restExec *SchedulerJobExecutionRESTResponse) *service.SchedulerJobExecution {
	if restExec == nil {
		return nil
	}

	return &service.SchedulerJobExecution{
		ID:        restExec.ID,
		JobID:     restExec.JobID,
		Status:    service.SchedulerJobStatus(restExec.Status),
		StartedAt: restExec.StartedAt,
		EndedAt:   restExec.EndedAt,
		Duration:  restExec.Duration,
		Error:     restExec.Error,
		Output:    restExec.Output,
		Result:    restExec.Result,
	}
}

// =============================================================================
// HTTP Request Helper
// =============================================================================

// doRequest performs an HTTP request and handles JSON marshaling/unmarshaling.
func (c *RESTClient) doRequest(ctx context.Context, method, path string, reqBody, respBody interface{}) error {
	// Build URL
	fullURL := c.baseURL + path

	// Marshal request body if provided
	var bodyReader io.Reader
	if reqBody != nil {
		jsonData, err := json.Marshal(reqBody)
		if err != nil {
			return api.NewEncodeError("rest", "request", err)
		}
		bodyReader = bytes.NewReader(jsonData)
	}

	// Create request
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return api.NewOperationFailedError("create request", err)
	}

	// Set headers
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	c.setNamedTenant(req)
	c.setAuthToken(req)

	// Execute request
	resp, err := c.guardedClient.Do(req)
	if err != nil {
		return api.NewOperationFailedError("HTTP request", err)
	}
	defer resp.Body.Close()

	// Read response body
	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		return api.NewReadError("rest", "response", err)
	}

	// Check status code
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Try to parse error response
		var errResp ErrorResponse
		if err := json.Unmarshal(respData, &errResp); err == nil {
			return c.convertErrorResponse(&errResp, resp.StatusCode)
		}

		// Fallback to generic error
		return api.NewHTTPStatusError("RESTClient.doRequest", errorCodeForStatus(resp.StatusCode), resp.StatusCode, string(respData))
	}

	// Unmarshal response body if output is provided
	if respBody != nil && len(respData) > 0 {
		if err := json.Unmarshal(respData, respBody); err != nil {
			return api.NewDecodeError("rest", "response", err)
		}
	}

	return nil
}

// convertErrorResponse converts REST error to QBError.
func (c *RESTClient) convertErrorResponse(errResp *ErrorResponse, statusCode int) error {
	return api.NewRemoteError("RESTClient", errorCodeForStatus(statusCode), errResp.Error)
}

// errorCodeForStatus returns the error code of an HTTP error status.
func errorCodeForStatus(statusCode int) errors.ErrorCode {
	switch statusCode {
	case http.StatusBadRequest:
		return errors.ErrInvalidInput
	case http.StatusUnauthorized:
		return errors.ErrUnauthorized
	case http.StatusForbidden:
		return errors.ErrForbidden
	case http.StatusNotFound:
		return errors.ErrNotFound
	case http.StatusConflict:
		return errors.ErrAlreadyExists
	case http.StatusPreconditionFailed:
		return errors.ErrPreconditionFailed
	case http.StatusRequestTimeout:
		return errors.ErrTimeout
	case http.StatusTooManyRequests:
		return errors.ErrResourceExhausted
	case http.StatusServiceUnavailable:
		return errors.ErrLeaderNotAvailable
	case http.StatusNotImplemented:
		return errors.ErrNotImplemented
	default:
		return errors.ErrInternal
	}
}

// TSWritePoint writes a single time series data point.
func (c *RESTClient) TSWritePoint(ctx context.Context, req *cli.WritePointRequest) (*cli.WritePointResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.TSWritePoint", "request")
	}

	var resp cli.WritePointResponse
	if err := c.doRequest(ctx, http.MethodPost, "/api/v1/timeseries/write", req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// TSQuery queries time series data.
func (c *RESTClient) TSQuery(ctx context.Context, req *cli.TSQueryRequest) (*cli.TSQueryResponse, error) {
	if req == nil {
		return nil, api.NewNilInputError("RESTClient.TSQuery", "request")
	}

	var resp cli.TSQueryResponse
	if err := c.doRequest(ctx, http.MethodPost, "/api/v1/timeseries/query", req, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// ClusterStatus returns the current cluster status.
func (c *RESTClient) ClusterStatus(ctx context.Context) (*cli.ClusterStatusResponse, error) {
	var resp ClusterStatusResponse
	if err := c.doRequest(ctx, http.MethodGet, "/api/v1/cluster/status", nil, &resp); err != nil {
		return nil, err
	}

	// Convert LeaderID from string to uint64
	var leaderID uint64
	if resp.LeaderID != "" {
		leaderID, _ = strconv.ParseUint(resp.LeaderID, 10, 64)
	}

	// Convert to CLI response
	cliResp := &cli.ClusterStatusResponse{
		Healthy:    resp.Healthy,
		LeaderID:   leaderID,
		NodeCount:  resp.TotalNodes,
		ReadyNodes: resp.TotalNodes, // Assume all nodes are ready
	}

	return cliResp, nil
}

// Ping checks server connectivity and health.
func (c *RESTClient) Ping(ctx context.Context) error {
	var resp HealthResponse
	if err := c.doRequest(ctx, http.MethodGet, "/api/v1/health", nil, &resp); err != nil {
		return err
	}

	if resp.Status != "healthy" {
		return api.NewServiceUnavailableError("server (unhealthy: " + resp.Status + ")")
	}

	return nil
}
