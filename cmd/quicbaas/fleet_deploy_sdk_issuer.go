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

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmssecure "github.com/jeremyhahn/go-xkms/sdk/go/secure"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// sdkFleetNodeCertIssuer satisfies service.FleetNodeCertIssuer by composing
// the go-xkms CA REST surface that quicbaasd now mounts at
// /api/v1/xkms/ca/*. Every cryptographic step is go-xkms's: the key
// pair comes from the single audited generator in pkg/xkms (go-xkms
// FIPS RNG), the PKCS#10 CSR from go-xkms CreateCSRWithKey, and the
// signature from the production-tested go-xkms HandleSignCSR handler
// this issuer POSTs to at /api/v1/xkms/ca/sign-csr.
//
// The key is created HERE and not asked of the server, deliberately:
// it is the deployed agent's own credential, the CA sees only the CSR,
// and the private key never crosses the network. The response contains
// only public material (cert + chain); the private key bytes are
// mlocked in a *secure.Buffer before the raw PEM leaves our stack
// frame.
type sdkFleetNodeCertIssuer struct {
	baseURL    string
	httpClient *http.Client
	// authToken is the CLI's stored session token, sent as the bearer of
	// every CA call; empty sends none.
	authToken string
}

// ErrInvalidCABundle is returned when --tls-ca contents cannot be
// parsed as PEM-encoded certificates.
var ErrInvalidCABundle = errors.New("agent deploy: invalid CA bundle in --tls-ca")

// ErrEmptyCABundle is returned when the server's CA bundle endpoint
// responded successfully but produced an empty PEM payload.
var ErrEmptyCABundle = errors.New("agent deploy: CA bundle is empty")

// newSDKFleetNodeCertIssuer derives the HTTP transport from the top-level
// CLI flags. It reuses --address, --tls, --tls-ca, --tls-cert and
// --tls-key exactly like the SDK client does.
func newSDKFleetNodeCertIssuer() (*sdkFleetNodeCertIssuer, error) {
	addr, err := resolveServerBaseURL()
	if err != nil {
		return nil, err
	}
	origin, err := url.Parse(addr)
	if err != nil {
		return nil, &issuerAddressError{Address: address, Reason: err.Error()}
	}
	tlsCfg, err := buildIssuerTLSConfig()
	if err != nil {
		return nil, err
	}
	return &sdkFleetNodeCertIssuer{
		baseURL:   addr,
		authToken: issuerAuthToken(),
		httpClient: &http.Client{
			Transport:     &http.Transport{TLSClientConfig: tlsCfg},
			CheckRedirect: sameOriginRedirects(origin),
		},
	}, nil
}

// issuerAuthToken returns the CLI's stored session token, the bearer the
// SDK client sends (buildSDKClientOptions). A variable so tests can stand in
// a token.
var issuerAuthToken = loadStoredAuthToken

// authorize stamps the CLI's session token on req as its bearer.
func (i *sdkFleetNodeCertIssuer) authorize(req *http.Request) {
	if i.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+i.authToken)
	}
}

// issuerAddressError refuses an --address the CA calls cannot use: the
// calls carry trust anchors and the session token, so they go only over
// verified HTTPS.
type issuerAddressError struct {
	Address string
	Reason  string
}

// Error implements the error interface.
func (e *issuerAddressError) Error() string {
	return fmt.Sprintf("agent deploy: --address %q cannot reach the QuicBaaS CA: %s", e.Address, e.Reason)
}

// issuerRedirectError refuses a redirect that leaves the CA's HTTPS origin.
type issuerRedirectError struct {
	Location string
}

// Error implements the error interface.
func (e *issuerRedirectError) Error() string {
	return "agent deploy: the QuicBaaS CA redirected to " + e.Location + ", outside its https origin"
}

// issuerMaxRedirects bounds the redirects a CA call follows within its origin.
const issuerMaxRedirects = 10

// sameOriginRedirects follows a redirect only to the same https host the CA
// calls were addressed to, so neither the trust a deploy installs nor the
// bearer token leaves the authenticated origin.
func sameOriginRedirects(origin *url.URL) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || !strings.EqualFold(req.URL.Host, origin.Host) {
			return &issuerRedirectError{Location: req.URL.Redacted()}
		}
		if len(via) >= issuerMaxRedirects {
			return &issuerRedirectError{Location: req.URL.Redacted() + " (too many redirects)"}
		}
		return nil
	}
}

// resolveServerBaseURL returns the HTTPS origin of the CA calls from
// --address: an https:// URL as given, a bare host:port as https. Any other
// scheme, plain http:// included, is refused: the calls read the trust
// anchors a deploy installs and carry the session token, so they are made
// only over TLS verified under --tls-ca (or the system roots).
func resolveServerBaseURL() (string, error) {
	addr := strings.TrimSpace(address)
	if addr == "" {
		return "", errors.New("agent deploy: --address is required to reach the QuicBaaS CA")
	}
	if addr[0] == '/' {
		return "", errors.New("agent deploy: Unix socket address not supported for REST CA calls — use https://host:port")
	}
	if !strings.Contains(addr, "://") {
		addr = "https://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil {
		return "", &issuerAddressError{Address: address, Reason: err.Error()}
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", &issuerAddressError{Address: address, Reason: "the CA is read only over https, never " + u.Scheme}
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", &issuerAddressError{Address: address, Reason: "want https://host:port or host:port"}
	}
	return "https://" + u.Host + strings.TrimRight(u.Path, "/"), nil
}

// buildIssuerTLSConfig mirrors the SDK client's TLS resolution rules so the
// CA-issuer HTTP client respects the same --tls* flag surface. It auto-
// discovers the daemon's CA chain from --data-dir/certs/ca-chain.crt when
// no explicit --tls-ca is given. QuicBaaS bans insecure TLS — a CA must be
// resolvable (explicit or auto-discovered) when TLS is requested.
func buildIssuerTLSConfig() (*tls.Config, error) {
	caFile := tlsCA
	if caFile == "" && dataDir != "" {
		autoCA := filepath.Join(dataDir, "certs", "ca-chain.crt")
		if _, statErr := os.Stat(autoCA); statErr == nil {
			caFile = autoCA
		}
	}

	// No TLS-related flag given and no auto-discovered CA: leave the HTTP
	// transport at its zero value (system roots).
	if !tlsEnabled && caFile == "" && tlsCert == "" {
		return nil, nil
	}

	cfg := &tls.Config{MinVersion: tls.VersionTLS13}
	if caFile != "" {
		caPEM, err := os.ReadFile(caFile)
		if err != nil {
			return nil, &OpError{Op: fmt.Sprintf("read CA cert %s", caFile), Cause: err}
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, ErrInvalidCABundle
		}
		cfg.RootCAs = pool
	}
	if tlsCert != "" && tlsKey != "" {
		cert, err := tls.LoadX509KeyPair(tlsCert, tlsKey)
		if err != nil {
			return nil, &OpError{Op: "load --tls-cert/--tls-key", Cause: err}
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	return cfg, nil
}

// xkmsSignCSRRequest mirrors go-xkms pkg/api/transport.SignCSRRequest.
type xkmsSignCSRRequest struct {
	CSRPEM       []byte `json:"csr_pem"`
	Profile      string `json:"profile,omitempty"`
	ValidityDays int    `json:"validity_days,omitempty"`
	TenantID     string `json:"tenant_id,omitempty"`
}

// xkmsSignCSRResponse mirrors go-xkms pkg/api/transport.SignCSRResponse.
type xkmsSignCSRResponse struct {
	CertificatePEM []byte `json:"certificate_pem"`
	ChainPEM       []byte `json:"chain_pem"`
	SerialNumber   string `json:"serial_number"`
}

// xkmsCABundleResponse mirrors go-xkms pkg/api/transport.GetCABundleResponse.
type xkmsCABundleResponse struct {
	BundlePEM []byte `json:"bundle_pem"`
}

// IssueFleetNodeCertificate creates an ECDSA-P256 keypair through the audited
// go-quicbaas pkg/xkms generator, builds a CSR with the agent's subject
// and SANs using the go-xkms CSR builder, and POSTs it to the CA for
// signing. The server sees only the public key; the private key is
// mlocked throughout.
func (i *sdkFleetNodeCertIssuer) IssueFleetNodeCertificate(ctx context.Context, req *service.FleetNodeCertificateRequest) (*service.IssuedFleetNodeCertificate, error) {
	if req == nil {
		return nil, service.ErrFleetNodeCertRequestNil
	}
	if req.TenantID == "" {
		return nil, &service.FleetNodeCertRequestFieldError{Field: "tenant_id"}
	}
	if req.Hostname == "" {
		return nil, &service.FleetNodeCertRequestFieldError{Field: "hostname"}
	}

	subject := req.Subject
	cn := subject.CommonName
	if cn == "" {
		cn = "agent-" + req.Hostname
	}
	org := subject.Organization
	if org == "" {
		org = req.TenantID
	}
	ou := subject.OrganizationalUnit
	if ou == "" {
		// The subject OU carries the tenant, as the fleet enrollment endpoint requires.
		ou = req.TenantID
	}
	ttl := req.ValidityDays
	if ttl <= 0 {
		ttl = 365
	}

	// The same names the service's issuers request: the hostname (left out
	// when reserved), the extra names and the identity cn, which the control
	// plane verifies the node by on the node link.
	dnsNames, err := service.FleetNodeDNSNames(req, cn)
	if err != nil {
		return nil, err
	}
	// A fleet node certificate answers for exactly the names it holds: the
	// fleet node profile signs no wildcard, so none is requested.
	for _, name := range append([]string{cn}, dnsNames...) {
		if strings.Contains(name, "*") {
			return nil, &fleetNodeWildcardNameError{Name: name}
		}
	}

	signer, keyAlgorithm, err := dbxkms.GenerateRequesterKey(dbxkms.KeyAlgorithmECDSAP256)
	if err != nil {
		return nil, &OpError{Op: "agent deploy: generate keypair", Cause: err}
	}

	csrPEM, err := xkmssdk.CreateCSRWithKey(&xkmssdk.TrustedCACertificateRequest{
		Subject: xkmssdk.TrustedCASubject{
			CommonName:         cn,
			Organization:       org,
			OrganizationalUnit: ou,
		},
		SANS: &xkmssdk.TrustedCASubjectAlternativeNames{DNS: dnsNames},
	}, signer)
	if err != nil {
		return nil, &OpError{Op: "agent deploy: build CSR", Cause: err}
	}

	signedCert, chainPEM, err := i.signCSR(ctx, &xkmsSignCSRRequest{
		CSRPEM:       csrPEM,
		Profile:      service.FleetNodeCertProfile,
		ValidityDays: ttl,
		TenantID:     req.TenantID,
	})
	if err != nil {
		return nil, err
	}

	caPEM := chainPEM
	if len(caPEM) == 0 {
		caPEM, err = i.fetchCABundle(ctx)
		if err != nil {
			return nil, &OpError{Op: "agent deploy: fetch CA bundle", Cause: err}
		}
	}

	privKeyPEM, err := xkmssdk.EncodePrivateKeyPEM(signer, keyAlgorithm, nil)
	if err != nil {
		return nil, &OpError{Op: "agent deploy: encode private key", Cause: err}
	}

	// NewBufferFromBytes wipes the source slice, so the plaintext key bytes are
	// unreachable from the heap the moment this returns.
	keyBuf, err := xkmssecure.NewBufferFromBytes(privKeyPEM)
	if err != nil {
		return nil, &OpError{Op: "agent deploy: secure private key", Cause: err}
	}

	parsed, err := x509.ParseCertificate(decodeFirstPEMBlock(signedCert))
	if err != nil {
		keyBuf.Destroy()
		return nil, &OpError{Op: "agent deploy: parse issued certificate", Cause: err}
	}
	if err := service.CheckFleetNodeCertIdentity(parsed, req.TenantID); err != nil {
		keyBuf.Destroy()
		return nil, err
	}

	return &service.IssuedFleetNodeCertificate{
		CertPEM:    append([]byte(nil), signedCert...),
		PrivateKey: keyBuf,
		CAPEM:      append([]byte(nil), caPEM...),
		ParsedCert: parsed,
	}, nil
}

// decodeFirstPEMBlock returns the DER bytes of the first PEM block in p,
// or nil when no block is present.
// fleetNodeWildcardNameError refuses a fleet node certificate request that
// names a wildcard.
type fleetNodeWildcardNameError struct {
	Name string
}

// Error implements the error interface.
func (e *fleetNodeWildcardNameError) Error() string {
	return "agent deploy: a fleet node certificate carries no wildcard name: " + strconv.Quote(e.Name)
}

func decodeFirstPEMBlock(p []byte) []byte {
	block, _ := pem.Decode(p)
	if block == nil {
		return nil
	}
	return block.Bytes
}

// signCSR POSTs the CSR to /api/v1/xkms/ca/sign-csr and returns the signed
// leaf certificate PEM along with any chain PEM the CA included.
func (i *sdkFleetNodeCertIssuer) signCSR(ctx context.Context, req *xkmsSignCSRRequest) ([]byte, []byte, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, nil, &OpError{Op: "agent deploy: marshal sign-csr", Cause: err}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, i.baseURL+"/api/v1/xkms/ca/sign", bytes.NewReader(body))
	if err != nil {
		return nil, nil, &OpError{Op: "agent deploy: build sign-csr request", Cause: err}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	i.authorize(httpReq)
	resp, err := i.httpClient.Do(httpReq)
	if err != nil {
		return nil, nil, &OpError{Op: "agent deploy: sign-csr call", Cause: err}
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, &OpError{Op: "agent deploy: read sign-csr response", Cause: err}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, &MessageError{Message: fmt.Sprintf("agent deploy: sign-csr HTTP %d: %s", resp.StatusCode, string(respBody))}
	}
	var out xkmsSignCSRResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, nil, &OpError{Op: "agent deploy: decode sign-csr response", Cause: err}
	}
	return out.CertificatePEM, out.ChainPEM, nil
}

// FleetCABundle implements service.FleetCABundleSource: the CA bundle the
// deploy installs as server-ca.crt, read without issuing anything so
// preflight can verify the control plane against it.
func (i *sdkFleetNodeCertIssuer) FleetCABundle(ctx context.Context, _ string) ([]byte, error) {
	return i.fetchCABundle(ctx)
}

var _ service.FleetCABundleSource = (*sdkFleetNodeCertIssuer)(nil)

// fetchCABundle retrieves the CA bundle from /api/v1/xkms/ca/bundle. Used
// when the sign-csr response did not embed a chain PEM.
func (i *sdkFleetNodeCertIssuer) fetchCABundle(ctx context.Context) ([]byte, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, i.baseURL+"/api/v1/xkms/ca/bundle", nil)
	if err != nil {
		return nil, &OpError{Op: "build ca-bundle request", Cause: err}
	}
	httpReq.Header.Set("Accept", "application/json")
	i.authorize(httpReq)
	resp, err := i.httpClient.Do(httpReq)
	if err != nil {
		return nil, &OpError{Op: "ca-bundle call", Cause: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &OpError{Op: "read ca-bundle", Cause: err}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &MessageError{Message: fmt.Sprintf("ca-bundle HTTP %d: %s", resp.StatusCode, string(body))}
	}
	var out xkmsCABundleResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, &OpError{Op: "decode ca-bundle", Cause: err}
	}
	if len(out.BundlePEM) == 0 {
		return nil, ErrEmptyCABundle
	}
	return out.BundlePEM, nil
}

// fetchNodeLinkTrust reads the control-plane members' CAs from
// /api/v1/xkms/ca/node-link-trust. A 503 is the server reporting the set
// incomplete (or not yet available), returned as an ordinary error so the
// deploy reads again; a failed call or any other refusal is an unavailable
// source, which the deploy refuses at once.
func (i *sdkFleetNodeCertIssuer) fetchNodeLinkTrust(ctx context.Context) ([]byte, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, i.baseURL+"/api/v1/xkms/ca/node-link-trust", nil)
	if err != nil {
		return nil, &deployNodeLinkTrustUnavailableError{Cause: err}
	}
	httpReq.Header.Set("Accept", "application/json")
	i.authorize(httpReq)
	resp, err := i.httpClient.Do(httpReq)
	if err != nil {
		return nil, &deployNodeLinkTrustUnavailableError{Cause: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, &deployNodeLinkTrustUnavailableError{Cause: err}
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusServiceUnavailable:
		return nil, &MessageError{Message: fmt.Sprintf("node-link-trust HTTP %d: %s", resp.StatusCode, string(body))}
	default:
		return nil, &deployNodeLinkTrustUnavailableError{Cause: &MessageError{Message: fmt.Sprintf("node-link-trust HTTP %d: %s", resp.StatusCode, string(body))}}
	}
	var out xkmsCABundleResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, &deployNodeLinkTrustUnavailableError{Cause: err}
	}
	return out.BundlePEM, nil
}
