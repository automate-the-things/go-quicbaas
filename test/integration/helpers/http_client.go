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

package helpers

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
)

// IntegrationCAPath is the in-container path to the integration cluster's CA
// certificate. The docker-compose mounts ./certs:/etc/quicbaas/certs:ro on
// every container, so this path is stable for any test process running inside
// the integration suite.
const IntegrationCAPath = "/etc/quicbaas/certs/ca.crt"

// IntegrationCAFileEnv names a host file holding the integration CA; when set
// it replaces IntegrationCAPath, so a host-side test trusts a stack whose CA is
// not installed at the in-container path.
const IntegrationCAFileEnv = "QUICBAAS_INTEGRATION_CA_FILE"

// integrationCAFile returns the CA file to trust: IntegrationCAFileEnv when
// set, IntegrationCAPath otherwise.
func integrationCAFile() string {
	if path := os.Getenv(IntegrationCAFileEnv); path != "" {
		return path
	}
	return IntegrationCAPath
}

var (
	integrationCAOnce sync.Once
	integrationCAPool *x509.CertPool
	integrationCAErr  error
)

// IntegrationCertPool loads the integration cluster's CA chain once and
// returns a *x509.CertPool that trusts it. Subsequent calls reuse the cached
// pool. Returns an error if the CA file is missing or unparseable; callers
// must treat that as a fatal test-environment misconfiguration (QuicBaaS
// bans InsecureSkipVerify so falling back to no-trust is not an option).
func IntegrationCertPool() (*x509.CertPool, error) {
	integrationCAOnce.Do(func() {
		path := integrationCAFile()
		pem, err := os.ReadFile(path)
		if err != nil {
			integrationCAErr = fmt.Errorf("read integration CA %s: %w", path, err)
			return
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			integrationCAErr = fmt.Errorf("integration CA %s: no PEM certificates", path)
			return
		}
		integrationCAPool = pool
	})
	return integrationCAPool, integrationCAErr
}

// IntegrationTLSConfig returns a *tls.Config that trusts the integration
// cluster's CA. Use this anywhere an HTTP / gRPC / QUIC client needs to dial
// a node in the integration cluster. Never InsecureSkipVerify.
func IntegrationTLSConfig() (*tls.Config, error) {
	pool, err := IntegrationCertPool()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		RootCAs:    pool,
		MinVersion: tls.VersionTLS13,
	}, nil
}

// NewHTTPClient returns an HTTP client configured for integration tests with
// explicit CA trust. The CA is loaded from IntegrationCAPath, or from the
// file IntegrationCAFileEnv names when that is set; if it cannot be loaded
// the returned client returns errors on every request.
func NewHTTPClient(timeout time.Duration) *http.Client {
	tlsCfg, err := IntegrationTLSConfig()
	if err != nil {
		// Return a client that always fails — better than silently
		// falling back to insecure mode (which would violate the
		// project-wide no-insecure-TLS rule).
		return &http.Client{
			Timeout:   timeout,
			Transport: errorRoundTripper{err: fmt.Errorf("integration HTTP client: %w", err)},
		}
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: NewLeaderRetryTransport(newHelperTransport(tlsCfg)),
	}
}

// helperIdleConnTimeout is how long a helper client keeps an idle connection.
// The helpers build many short-lived clients, and a node limits the open
// connections of one peer address, so an idle one must not wait for the
// server to close it.
const helperIdleConnTimeout = time.Second

// newHelperTransport returns the transport of the integration helpers' HTTP
// clients: bounded dial and handshake, and idle connections closed soon.
func newHelperTransport(tlsCfg *tls.Config) *http.Transport {
	return &http.Transport{
		TLSClientConfig:     tlsCfg,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     helperIdleConnTimeout,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
	}
}

// errorRoundTripper returns the same error on every request. Used to surface
// CA-loading failures at request time rather than at client construction.
type errorRoundTripper struct{ err error }

func (e errorRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, e.err
}
