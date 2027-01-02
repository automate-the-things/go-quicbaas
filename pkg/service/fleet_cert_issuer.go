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

package service

// TODO(quicbaas/xkms-acme): For hardware-backed fleet node identities (TPM EK/AK
// attested enrollment), migrate from NewSDKFleetNodeCertIssuer to an
// ACME-enroll01 / endorse01 flow using go-xkms's ACME client
// (github.com/jeremyhahn/go-xkms/sdk/go/acme). The FleetNodeCertIssuer contract
// stays unchanged — only the concrete implementation swaps out.

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/deploy"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/fleetcertreq"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	secure "github.com/jeremyhahn/go-xkms/sdk/go/secure"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// =============================================================================
// Fleet node Certificate Issuer
// =============================================================================
//
// FleetNodeCertIssuer produces X.509 identity certificates for QuicBaaS fleet node
// daemons. The certificate is presented on the TLS handshake when the daemon
// calls POST /api/v1/fleet/enroll, replacing the legacy one-shot
// enrollment token as the authentication bootstrap.
//
// Production issuance flows through the server-embedded xkmssdk.TrustedCA —
// the same CA that signs the server's TLS certificate. The daemon and the
// control plane therefore share a single trust root without any operator key
// distribution ceremony.

// FleetNodeCertificateSubject captures the optional subject overrides a caller
// can provide. All fields are optional; sensible defaults are applied by
// the issuer when a field is left zero.
type FleetNodeCertificateSubject struct {
	// CommonName overrides the default "agent-<hostname>" CN. Empty falls
	// back to the hostname-derived default.
	CommonName string

	// Organization sets the X.509 O= value. Empty falls back to the tenant
	// identifier, which the server consumes as the daemon's tenant claim.
	Organization string

	// OrganizationalUnit sets the X.509 OU= value of the request. Empty falls
	// back to the tenant identifier: the subject OU carries the tenant on
	// every layer (#1388). The CA replaces the request's OUs with the tenant
	// in any case, so the certificate's only OU is the tenant.
	OrganizationalUnit string
}

// FleetNodeCertificateRequest captures the inputs to IssueFleetNodeCertificate.
type FleetNodeCertificateRequest struct {
	// TenantID is the tenant the daemon serves. Required. Encoded into the
	// certificate's OU (and Organization) fields so the server can extract the tenant
	// claim from the mTLS peer certificate.
	TenantID string

	// Hostname identifies the target host. Used for the default CN and for
	// DNS SANs so the control plane can confirm it is issuing a cert for the
	// advertised host. Required.
	Hostname string

	// Subject optionally overrides the derived subject values. Empty fields
	// fall back to the defaults above.
	Subject FleetNodeCertificateSubject

	// ValidityDays bounds the certificate lifetime. Zero falls back to the
	// default (365 days).
	ValidityDays int

	// ExtraDNSNames are appended to the default DNS SAN list (hostname).
	// Useful when the daemon is reachable under multiple names.
	ExtraDNSNames []string

	// SPIFFETrustDomain is the operator-configured SPIFFE trust domain
	// (config iam.spiffe_trust_domain). When set, the issued certificate
	// carries the tenant-scoped SPIFFE URI SAN
	// spiffe://<TenantID>/svc/<CommonName> (each tenant is its own trust
	// domain).
	//
	// That SAN is not decoration: go-qrdb derives an mTLS identity's TENANT
	// from it, and the OU (the tenant too) must agree with it (go-qrdb#777).
	// Its kind, svc, is what marks the certificate as an agent's (ruling
	// 62(a)). A caller that needs the issued identity to hold authority MUST
	// set this.
	//
	// Empty omits the SAN, which is correct only for a certificate used purely
	// as a TLS credential and never as an authorization principal.
	SPIFFETrustDomain string

	// ReservedNames are names the issued certificate must not carry: the
	// control plane's own names and the names of every other registered fleet
	// node. A node certificate also serves the node link, where the control
	// plane verifies the node by name, so a node holding another party's name
	// could answer for it. Matching is case-insensitive; a request naming one
	// of these is refused with *FleetNodeCertNameTakenError.
	ReservedNames []string

	// clientAuthOnly issues a certificate for client authentication only:
	// its extended key usage is clientAuth alone and it carries no DNS
	// names, so it never serves TLS and never answers for a name. An agent
	// session's MCP credential is issued this way. Only markClientAuthOnly
	// sets it, which the server reaches through pkg/internal/fleetcertreq.
	clientAuthOnly bool
}

func init() {
	fleetcertreq.SetClientAuthOnlyMarker(markClientAuthOnly)
}

// markClientAuthOnly sets clientAuthOnly on req, a
// *FleetNodeCertificateRequest. It reports false for any other value.
func markClientAuthOnly(req any) bool {
	r, ok := req.(*FleetNodeCertificateRequest)
	if !ok || r == nil {
		return false
	}
	r.clientAuthOnly = true
	return true
}

// Validate checks that the request carries the minimum required fields.
func (r *FleetNodeCertificateRequest) Validate() error {
	if r == nil {
		return ErrFleetNodeCertRequestNil
	}
	if strings.TrimSpace(r.TenantID) == "" {
		return &FleetNodeCertRequestFieldError{Field: "tenant_id"}
	}
	if strings.TrimSpace(r.Hostname) == "" {
		return &FleetNodeCertRequestFieldError{Field: "hostname"}
	}
	return nil
}

// IssuedFleetNodeCertificate is the output of a successful IssueFleetNodeCertificate.
//
// CertPEM and CAPEM are plain []byte — they are not secrets. PrivateKey is
// held in a *secure.Buffer so the caller can upload it and then call
// Destroy() to zero the mlocked page immediately, leaving no plaintext key
// material on the operator's machine.
type IssuedFleetNodeCertificate struct {
	// CertPEM is the PEM-encoded leaf certificate.
	CertPEM []byte

	// PrivateKey is the PEM-encoded private key material, wrapped in a
	// mlocked Buffer. Callers MUST defer Destroy() the moment the key has
	// been written to its destination (file upload, in-memory keystore,
	// etc.) so the plaintext never lingers in resident memory.
	PrivateKey *secure.Buffer

	// CAPEM is the PEM-encoded CA bundle (root + any intermediates) the
	// daemon must trust when validating the server's TLS handshake. It is
	// the same bundle the server itself publishes via TrustedCA.CABundle.
	CAPEM []byte

	// ParsedCert exposes the parsed x509.Certificate for callers that need
	// to log the serial number, SANs, etc. without re-parsing CertPEM.
	ParsedCert *x509.Certificate
}

// FleetNodeCertIssuer produces mTLS client identities for fleet node daemons.
type FleetNodeCertIssuer interface {
	// IssueFleetNodeCertificate generates a fresh keypair and signs a client
	// certificate for the fleet node. The private key is returned in a
	// *secure.Buffer that the caller MUST destroy once the material has
	// been persisted at its destination.
	IssueFleetNodeCertificate(ctx context.Context, req *FleetNodeCertificateRequest) (*IssuedFleetNodeCertificate, error)
}

// =============================================================================
// XKMS-backed implementation
// =============================================================================

// DefaultFleetNodeCertValidityDays is the default cert lifetime when the caller
// does not set ValidityDays. 365 days balances rotation cadence against the
// deploy-service UX (operators should not have to re-deploy every week).
const DefaultFleetNodeCertValidityDays = 365

// XKMSFleetNodeCertIssuer implements FleetNodeCertIssuer on top of the server-
// embedded xkmssdk.TrustedCA. The CA is injected through the constructor so
// unit tests can substitute a stub without touching disk.
type XKMSFleetNodeCertIssuer struct {
	ca xkmssdk.TrustedCA
}

// Compile-time interface check.
var (
	_ FleetNodeCertIssuer = (*XKMSFleetNodeCertIssuer)(nil)
	_ FleetCABundleSource = (*XKMSFleetNodeCertIssuer)(nil)
)

// NewXKMSFleetNodeCertIssuer wires the issuer around the provided CA instance.
// The CA must already be initialized (Load() or Init() returned success) —
// the issuer never calls those lifecycle methods itself.
func NewXKMSFleetNodeCertIssuer(ca xkmssdk.TrustedCA) (*XKMSFleetNodeCertIssuer, error) {
	if ca == nil {
		return nil, ErrFleetNodeCertIssuerNilCA
	}
	return &XKMSFleetNodeCertIssuer{ca: ca}, nil
}

// IssueFleetNodeCertificate implements FleetNodeCertIssuer.IssueFleetNodeCertificate.
func (i *XKMSFleetNodeCertIssuer) IssueFleetNodeCertificate(ctx context.Context, req *FleetNodeCertificateRequest) (*IssuedFleetNodeCertificate, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}

	cn := strings.TrimSpace(req.Subject.CommonName)
	if cn == "" {
		cn = "agent-" + strings.TrimSpace(req.Hostname)
	}

	org := strings.TrimSpace(req.Subject.Organization)
	if org == "" {
		org = req.TenantID
	}

	// The subject OU carries the tenant on every layer (#1388, owner
	// ruling f518455), and must agree with the SPIFFE SAN (go-qrdb#777).
	ou := strings.TrimSpace(req.Subject.OrganizationalUnit)
	if ou == "" {
		ou = req.TenantID
	}

	validity := req.ValidityDays
	if validity <= 0 {
		validity = DefaultFleetNodeCertValidityDays
	}

	dns, err := FleetNodeDNSNames(req, cn)
	if err != nil {
		return nil, err
	}

	// The fleet node's key pair is the AGENT's credential, not platform key material,
	// so it is created at the point of custody and the CA only ever sees the CSR
	// -- go-xkms's own rule for this shape of issuance (pkg/init
	// firstboot_adapter.go GenerateAdminCert), and the only shape that can work:
	// TrustedCA.IssueCertificate keeps the key it generates inside the keystore
	// as a non-exportable opaque handle and returns IssuedCertificate
	// .PrivateKeyPEM as nil on every backend. This issuer previously called it
	// and then required that field, so it failed on every invocation against a
	// real CA -- silently, because its only caller logs and continues
	// (go-quicbaas#910).
	//
	// Every crypto step is go-xkms's: the key comes from the single audited
	// generator in pkg/xkms (go-xkms FIPS RNG), the CSR from go-xkms
	// CreateCSRWithKey, the signature from the go-xkms CA, and the key encoding
	// from go-xkms EncodePrivateKeyPEM.
	signer, keyAlgorithm, err := dbxkms.GenerateRequesterKey(dbxkms.KeyAlgorithmECDSAP256)
	if err != nil {
		return nil, &FleetNodeCertIssueError{Op: "generate agent keypair", Cause: err}
	}

	csrPEM, err := xkmssdk.CreateCSRWithKey(&xkmssdk.TrustedCACertificateRequest{
		Subject: xkmssdk.TrustedCASubject{
			CommonName:         cn,
			Organization:       org,
			OrganizationalUnit: ou,
		},
		SANS: fleetNodeSANs(dns),
	}, signer)
	if err != nil {
		return nil, &FleetNodeCertIssueError{Op: "build agent csr", Cause: err}
	}

	// ExtKeyUsage is set explicitly rather than by naming a profile so the issued
	// certificate carries exactly the two usages of the node link
	// (FleetNodeCertExtKeyUsages): clientAuth, which the control plane's
	// register handler requires of a fleet node identity, and serverAuth, which
	// the control plane requires when it dials the node.
	//
	// Bind the certificate to its tenant with a SPIFFE URI SAN when the operator
	// has declared a trust domain. The CA owns the single synthesis site
	// (go-xkms pkg/ca signCSR -> spiffe.BuildURI); we only forward the inputs,
	// so this path and every other CSR-sign path cannot drift.
	//
	// The workload kind is "svc": a fleet node is a machine identity, which is
	// exactly what go-qrdb's spiffe.KindService names. Nothing in the stack keys
	// off the kind -- TenantFromCert accepts either -- so the choice is about
	// what the SAN SAYS to whoever reads it.
	//
	// The tenant is named on every request: the CA stamps it as the leaf's
	// first subject OU and refuses a leaf request that names none.
	signOpts := &xkmssdk.TrustedCASignOptions{
		ValidityDays: validity,
		ExtKeyUsage:  req.extKeyUsages(),
		TenantID:     req.TenantID,
	}
	if trustDomain := strings.TrimSpace(req.SPIFFETrustDomain); trustDomain != "" {
		signOpts.SPIFFETrustDomain = trustDomain
		signOpts.SPIFFEKind = qrdbsdk.SpiffeKindService
		signOpts.SPIFFEName = cn
	}

	cert, err := i.ca.SignCSR(ctx, csrPEM, signOpts)
	if err != nil {
		return nil, &FleetNodeCertIssueError{Op: "issue agent certificate", Cause: err}
	}
	if cert == nil {
		return nil, &FleetNodeCertIssueError{Op: "issue agent certificate", Cause: errors.New("ca returned nil certificate")}
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})

	keyPEM, err := xkmssdk.EncodePrivateKeyPEM(signer, keyAlgorithm, nil)
	if err != nil {
		return nil, &FleetNodeCertIssueError{Op: "encode agent private key", Cause: err}
	}

	// Move the PEM into an mlocked buffer immediately; NewBufferFromBytes wipes
	// the source slice so the raw key never lingers on the heap.
	keyBuf, err := secure.NewBufferFromBytes(keyPEM)
	if err != nil {
		return nil, &FleetNodeCertIssueError{Op: "secure private key", Cause: err}
	}

	// Assemble the CA bundle the daemon must trust. The CA's CABundle() returns
	// the full chain (root + intermediates); fall back to the CA's own
	// certificate when it cannot produce a bundle (e.g. single-identity test
	// CAs).
	caPEM, bundleErr := i.ca.CABundle()
	if bundleErr != nil || len(caPEM) == 0 {
		caPEM = i.caCertificatePEM()
	}
	if len(caPEM) == 0 {
		keyBuf.Destroy()
		return nil, &FleetNodeCertIssueError{Op: "resolve ca bundle", Cause: errors.New("ca bundle is empty")}
	}

	return &IssuedFleetNodeCertificate{
		CertPEM:    certPEM,
		PrivateKey: keyBuf,
		CAPEM:      append([]byte(nil), caPEM...),
		ParsedCert: cert,
	}, nil
}

// FleetCABundle implements FleetCABundleSource: the same bundle
// IssueFleetNodeCertificate hands the daemon, without issuing anything.
func (i *XKMSFleetNodeCertIssuer) FleetCABundle(_ context.Context, _ string) ([]byte, error) {
	caPEM, err := i.ca.CABundle()
	if err != nil || len(caPEM) == 0 {
		caPEM = i.caCertificatePEM()
	}
	if len(caPEM) == 0 {
		return nil, &FleetNodeCertIssueError{Op: "resolve ca bundle", Cause: errors.New("ca bundle is empty")}
	}
	return caPEM, nil
}

// caCertificatePEM returns the CA's own certificate PEM, or nil when the CA
// cannot produce one. Used only as the CABundle fallback.
func (i *XKMSFleetNodeCertIssuer) caCertificatePEM() []byte {
	caCert, err := i.ca.CACertificate()
	if err != nil || caCert == nil {
		return nil
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caCert.Raw})
}

// =============================================================================
// SDK-backed implementation
// =============================================================================

// SDKFleetNodeCertIssuer implements FleetNodeCertIssuer by calling an xkmssdk.Client
// CA service (CAService interface from go-xkms/pkg/api/transport). Unlike
// XKMSFleetNodeCertIssuer (which holds a direct TrustedCA reference), this
// variant is transport-agnostic — it works the same whether the SDK client
// is speaking gRPC, REST, QUIC, Unix socket, MCP, or the embedded backend.
//
// Use SDKFleetNodeCertIssuer from CLI / remote fleet node-deploy workflows that only
// have an SDK client handle (no in-process CA). Use XKMSFleetNodeCertIssuer
// from code paths that already embed the CA (desktop/Wails GUI, platformd).
type SDKFleetNodeCertIssuer struct {
	ca xkmstransport.CAService
}

// Compile-time interface check.
var (
	_ FleetNodeCertIssuer = (*SDKFleetNodeCertIssuer)(nil)
	_ FleetCABundleSource = (*SDKFleetNodeCertIssuer)(nil)
)

// NewSDKFleetNodeCertIssuer wires the SDK-backed issuer around any
// CAService-capable client. xkmssdk.Client satisfies this via its embedded
// CAService methods, so callers can pass the whole SDK client directly.
func NewSDKFleetNodeCertIssuer(ca xkmstransport.CAService) (*SDKFleetNodeCertIssuer, error) {
	if ca == nil {
		return nil, ErrFleetNodeCertIssuerNilCA
	}
	return &SDKFleetNodeCertIssuer{ca: ca}, nil
}

// IssueFleetNodeCertificate implements FleetNodeCertIssuer.IssueFleetNodeCertificate by
// creating the fleet node's key pair at the point of custody and asking the CA
// service to sign a CSR for it.
//
// It does NOT call CAService.IssueCertificate, and it must not: that route
// generates inside the go-xkms keystore, where the key is a non-exportable
// opaque handle, so its response carries no private key on any backend or
// transport and a fleet node cannot be enrolled from it. This issuer used to call it
// and then require IssueCertificateResponse.PrivateKeyPEM, which no served
// implementation populates -- the same defect go-quicbaas#910 fixed in
// XKMSFleetNodeCertIssuer, on the same interface.
//
// Every cryptographic step is go-xkms's: the key comes from the single audited
// generator in pkg/xkms, the CSR from go-xkms CreateCSRWithKey, the signature
// from the remote go-xkms CA, and the key encoding from go-xkms
// EncodePrivateKeyPEM. The private key never crosses the network.
//
// req.SPIFFETrustDomain is NOT forwarded here and must not be: the transport's
// SignCSRRequest carries no trust-domain field, because on this path the SERVER
// owns it. The CA service adapter folds its own operator-configured trust domain
// into the signing options for the request's TenantID (pkg/server
// caServiceAdapter.signOptionsWithSPIFFE), so a client cannot name the trust
// domain its certificate is bound under.
//
// The returned certificate is checked against the fleet enrollment identity
// rule (CheckFleetNodeCertIdentity), and a provider that cannot issue a
// svc-kind tenant SPIFFE SAN gets *FleetNodeCertKindUnavailableError.
func (i *SDKFleetNodeCertIssuer) IssueFleetNodeCertificate(ctx context.Context, req *FleetNodeCertificateRequest) (*IssuedFleetNodeCertificate, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	if req.clientAuthOnly {
		// The CA service signs under the fleet node profile, which also
		// allows serving TLS; a client-only certificate is not issued here.
		return nil, &FleetNodeCertIssueError{Op: "issue agent certificate", Cause: errors.New("a client-only certificate is not issued through the CA service")}
	}

	cn := strings.TrimSpace(req.Subject.CommonName)
	if cn == "" {
		cn = "agent-" + strings.TrimSpace(req.Hostname)
	}

	org := strings.TrimSpace(req.Subject.Organization)
	if org == "" {
		org = req.TenantID
	}

	// The subject OU carries the tenant on every layer (#1388, owner ruling
	// f518455), and must agree with the SPIFFE SAN (go-qrdb#777); the CA
	// stamps the tenant as the certificate's only OU whatever the request
	// asks for.
	ou := strings.TrimSpace(req.Subject.OrganizationalUnit)
	if ou == "" {
		ou = req.TenantID
	}

	validity := req.ValidityDays
	if validity <= 0 {
		validity = DefaultFleetNodeCertValidityDays
	}

	// The SANs go in the CSR, which is where the CA reads them from on this
	// path; there is no prefixed-string list to build.
	dns, err := FleetNodeDNSNames(req, cn)
	if err != nil {
		return nil, err
	}

	signer, keyAlgorithm, err := dbxkms.GenerateRequesterKey(dbxkms.KeyAlgorithmECDSAP256)
	if err != nil {
		return nil, &FleetNodeCertIssueError{Op: "generate agent keypair", Cause: err}
	}

	csrPEM, err := xkmssdk.CreateCSRWithKey(&xkmssdk.TrustedCACertificateRequest{
		Subject: xkmssdk.TrustedCASubject{
			CommonName:         cn,
			Organization:       org,
			OrganizationalUnit: ou,
		},
		SANS: fleetNodeSANs(dns),
	}, signer)
	if err != nil {
		return nil, &FleetNodeCertIssueError{Op: "build agent csr", Cause: err}
	}

	resp, err := i.ca.SignCSR(ctx, &xkmstransport.SignCSRRequest{
		CSRPEM:       csrPEM,
		Profile:      FleetNodeCertProfile,
		ValidityDays: validity,
		TenantID:     req.TenantID,
	})
	if err != nil {
		return nil, &FleetNodeCertIssueError{Op: "issue agent certificate", Cause: err}
	}
	if resp == nil {
		return nil, &FleetNodeCertIssueError{Op: "issue agent certificate", Cause: errors.New("ca returned nil response")}
	}
	if len(resp.CertificatePEM) == 0 {
		return nil, &FleetNodeCertIssueError{Op: "issue agent certificate", Cause: errors.New("ca returned empty certificate PEM")}
	}

	keyPEM, err := xkmssdk.EncodePrivateKeyPEM(signer, keyAlgorithm, nil)
	if err != nil {
		return nil, &FleetNodeCertIssueError{Op: "encode agent private key", Cause: err}
	}

	// Move the PEM into an mlocked buffer immediately; NewBufferFromBytes wipes
	// the source slice so the raw key never lingers on the heap.
	keyBuf, err := secure.NewBufferFromBytes(keyPEM)
	if err != nil {
		return nil, &FleetNodeCertIssueError{Op: "secure private key", Cause: err}
	}

	// Resolve the CA trust bundle. Prefer the dedicated GetCABundle call
	// (always complete chain). Fall back to the issued cert's ChainPEM
	// when the service implementation does not expose GetCABundle.
	caPEM, bundleErr := i.fetchCABundle(ctx, req.TenantID)
	if bundleErr != nil || len(caPEM) == 0 {
		caPEM = resp.ChainPEM
	}
	if len(caPEM) == 0 {
		keyBuf.Destroy()
		return nil, &FleetNodeCertIssueError{Op: "resolve ca bundle", Cause: errors.New("ca bundle is empty")}
	}

	// Parse the leaf certificate so callers can log serial/SAN details.
	parsed, parseErr := parseLeafCertPEM(resp.CertificatePEM)
	if parseErr != nil {
		keyBuf.Destroy()
		return nil, &FleetNodeCertIssueError{Op: "parse issued certificate", Cause: parseErr}
	}
	if err := CheckFleetNodeCertIdentity(parsed, req.TenantID); err != nil {
		keyBuf.Destroy()
		return nil, err
	}

	return &IssuedFleetNodeCertificate{
		CertPEM:    append([]byte(nil), resp.CertificatePEM...),
		PrivateKey: keyBuf,
		CAPEM:      append([]byte(nil), caPEM...),
		ParsedCert: parsed,
	}, nil
}

// FleetCABundle implements FleetCABundleSource: the tenant's CA bundle, the
// one IssueFleetNodeCertificate hands the daemon, without issuing anything.
func (i *SDKFleetNodeCertIssuer) FleetCABundle(ctx context.Context, tenantID string) ([]byte, error) {
	caPEM, err := i.fetchCABundle(ctx, tenantID)
	if err != nil {
		return nil, &FleetNodeCertIssueError{Op: "resolve ca bundle", Cause: err}
	}
	if len(caPEM) == 0 {
		return nil, &FleetNodeCertIssueError{Op: "resolve ca bundle", Cause: errors.New("ca bundle is empty")}
	}
	return caPEM, nil
}

// fetchCABundle retrieves the CA bundle for the tenant. Uses the caller's
// context so retries/timeouts are propagated correctly.
func (i *SDKFleetNodeCertIssuer) fetchCABundle(ctx context.Context, tenantID string) ([]byte, error) {
	resp, err := i.ca.GetCABundle(ctx, &xkmstransport.GetCABundleRequest{
		TenantID: tenantID,
	})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("ca returned nil bundle response")
	}
	return resp.BundlePEM, nil
}

// parseLeafCertPEM parses the certificate in the first PEM block of certPEM.
// Later blocks are ignored. Input without a PEM block is an error, and a first
// block of any type other than CERTIFICATE is an *UnexpectedPEMTypeError.
func parseLeafCertPEM(certPEM []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return nil, errors.New("no PEM block found in certificate")
	}
	if block.Type != "CERTIFICATE" {
		return nil, &UnexpectedPEMTypeError{PEMType: block.Type}
	}
	return x509.ParseCertificate(block.Bytes)
}

// =============================================================================
// Typed errors
// =============================================================================

// FleetNodeCertProfile is the CA profile a fleet node certificate is signed
// under when it is requested by name (the CA service's SignCSR): the
// extended key usages of FleetNodeCertExtKeyUsages, so the certificate can
// both enrol and serve the node link. The control plane registers it on its
// CA (pkg/server registerFleetNodeProfile).
const FleetNodeCertProfile = "fleet-node"

// FleetNodeCertExtKeyUsages returns the extended key usages of a fleet node
// certificate: clientAuth, as the node presents it when it enrols, and
// serverAuth, as it presents it when the control plane dials its node link.
func FleetNodeCertExtKeyUsages() []x509.ExtKeyUsage {
	return []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}
}

// extKeyUsages returns the extended key usages the requested certificate
// carries: clientAuth alone for a client-auth-only request, otherwise those of
// a fleet node certificate (FleetNodeCertExtKeyUsages).
func (req *FleetNodeCertificateRequest) extKeyUsages() []x509.ExtKeyUsage {
	if req.clientAuthOnly {
		return []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	return FleetNodeCertExtKeyUsages()
}

// FleetNodeDNSNames returns the DNS names a fleet node certificate carries:
// the hostname, every extra name, and the node's identity cn, which the
// control plane verifies the node by when it dials the node link (whatever
// address it dials). A hostname in req.ReservedNames is left out rather than
// refused -- a node deployed on the control plane's own host (--local)
// shares its hostname, and the node link verifies the node by cn, not by
// hostname. An extra name or cn in req.ReservedNames is refused
// (FleetNodeCertNameTakenError): the request asked for it by name.
func FleetNodeDNSNames(req *FleetNodeCertificateRequest, cn string) ([]string, error) {
	if req.clientAuthOnly {
		// A client-only certificate is never dialed at a name.
		return nil, nil
	}
	reserved := make(map[string]string, len(req.ReservedNames))
	for _, name := range req.ReservedNames {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			reserved[strings.ToLower(trimmed)] = trimmed
		}
	}
	candidates := make([]string, 0, 2+len(req.ExtraDNSNames))
	candidates = append(candidates, strings.TrimSpace(req.Hostname))
	candidates = append(candidates, req.ExtraDNSNames...)
	candidates = append(candidates, cn)
	seen := make(map[string]bool, len(candidates))
	dns := make([]string, 0, len(candidates))
	for i, name := range candidates {
		trimmed := strings.TrimSpace(name)
		key := strings.ToLower(trimmed)
		if trimmed == "" || seen[key] {
			continue
		}
		if taken, ok := reserved[key]; ok {
			if i == 0 {
				// The hostname: left out, not refused.
				continue
			}
			return nil, &FleetNodeCertNameTakenError{Name: taken}
		}
		seen[key] = true
		dns = append(dns, trimmed)
	}
	return dns, nil
}

// fleetNodeSANs places each of a fleet node's names in the SAN it is: an
// address as an IP SAN, anything else as a DNS name. The node link verifies a
// node whose name is an address against the certificate's IP SANs, and the CA
// carries the CSR's SANs as they are requested.
func fleetNodeSANs(names []string) *xkmssdk.TrustedCASubjectAlternativeNames {
	sans := &xkmssdk.TrustedCASubjectAlternativeNames{}
	for _, name := range names {
		if ip := net.ParseIP(name); ip != nil {
			sans.IPs = append(sans.IPs, ip.String())
			continue
		}
		sans.DNS = append(sans.DNS, name)
	}
	return sans
}

// RegisteredFleetNodeName is what a registered fleet node answers to on the
// node link: the host it registered and the identity its registration
// records (empty for a registration an operator created).
type RegisteredFleetNodeName struct {
	// Host is the node's registered host, with or without a port.
	Host string
	// Identity is the node's recorded certificate identity.
	Identity string
}

// FleetNodeReservedNames returns the names a certificate issued for the node
// identity self must not carry: every control plane name, and the host and
// identity of every registered node other than self. A registration whose
// identity is self is the node being re-issued, so its names stay free.
// Names are trimmed, empty ones dropped and duplicates (case-insensitive)
// listed once.
func FleetNodeReservedNames(controlPlane []string, self string, nodes []RegisteredFleetNodeName) []string {
	self = strings.TrimSpace(self)
	seen := make(map[string]bool, len(controlPlane)+2*len(nodes))
	reserved := make([]string, 0, len(controlPlane)+2*len(nodes))
	add := func(name string) {
		trimmed := strings.TrimSpace(name)
		key := strings.ToLower(trimmed)
		if trimmed == "" || seen[key] {
			return
		}
		seen[key] = true
		reserved = append(reserved, trimmed)
	}
	for _, name := range controlPlane {
		add(name)
	}
	for _, node := range nodes {
		identity := strings.TrimSpace(node.Identity)
		if self != "" && strings.EqualFold(identity, self) {
			continue
		}
		add(identity)
		add(deploy.Hostname(strings.TrimSpace(node.Host)))
	}
	return reserved
}

// CertificateNames returns the names a certificate answers to: its subject
// common name, every DNS name and every IP address. It returns nil for a nil
// certificate.
func CertificateNames(cert *x509.Certificate) []string {
	if cert == nil {
		return nil
	}
	names := make([]string, 0, 1+len(cert.DNSNames)+len(cert.IPAddresses))
	if cn := strings.TrimSpace(cert.Subject.CommonName); cn != "" {
		names = append(names, cn)
	}
	names = append(names, cert.DNSNames...)
	for _, ip := range cert.IPAddresses {
		if ip != nil {
			names = append(names, ip.String())
		}
	}
	return names
}

// FleetNodeCertNameTakenError reports a fleet node certificate request naming
// a name another party holds: the control plane's, or another registered
// node's. No certificate is issued.
type FleetNodeCertNameTakenError struct {
	// Name is the reserved name the request carried.
	Name string
}

// Error implements the error interface.
func (e *FleetNodeCertNameTakenError) Error() string {
	return fmt.Sprintf("agent cert issuer: the name %q belongs to another party", e.Name)
}

// FleetNodeReservedNamesError reports that the names a node certificate must
// not carry could not be listed: the registered nodes of Tenant could not be
// read. No certificate is issued.
type FleetNodeReservedNamesError struct {
	// Tenant is the tenant whose nodes were listed.
	Tenant string
	// Cause is the listing's error.
	Cause error
}

// Error implements the error interface.
func (e *FleetNodeReservedNamesError) Error() string {
	return fmt.Sprintf("agent cert issuer: list the registered nodes of tenant %q: %v", e.Tenant, e.Cause)
}

// Unwrap returns the listing's error.
func (e *FleetNodeReservedNamesError) Unwrap() error { return e.Cause }

// ErrFleetNodeCertIssuerNilCA is returned by NewXKMSFleetNodeCertIssuer when called
// with a nil CA. Treating this as a programming error (fail-fast at wiring)
// is safer than constructing an issuer that will panic on the first call.
var ErrFleetNodeCertIssuerNilCA = errors.New("agent cert issuer: CA is required")

// ErrFleetNodeCertRequestNil is returned by FleetNodeCertificateRequest.Validate
// when the receiver is nil.
var ErrFleetNodeCertRequestNil = errors.New("agent cert issuer: request is nil")

// FleetNodeCertRequestFieldError identifies a missing required field in
// FleetNodeCertificateRequest.
type FleetNodeCertRequestFieldError struct {
	// Field is the snake_case name of the missing or invalid field.
	Field string
}

// Error implements the error interface.
func (e *FleetNodeCertRequestFieldError) Error() string {
	return fmt.Sprintf("agent cert issuer: field %s is required", e.Field)
}

// FleetNodeCertIssueError wraps a failure from the underlying CA. The Op field
// labels the stage for operator diagnostics; Cause carries the CA's error.
type FleetNodeCertIssueError struct {
	// Op is a short human-readable stage label ("issue fleet node certificate",
	// "secure private key", "resolve ca bundle").
	Op string

	// Cause is the wrapped CA/underlying error. Always non-nil.
	Cause error
}

// Error implements the error interface.
func (e *FleetNodeCertIssueError) Error() string {
	return fmt.Sprintf("agent cert issuer: %s: %v", e.Op, e.Cause)
}

// Unwrap exposes the underlying cause for errors.Is / errors.As.
func (e *FleetNodeCertIssueError) Unwrap() error {
	return e.Cause
}

// FleetNodeCertKindUnavailableError reports that the certificate provider
// issued a fleet node certificate the fleet enrollment endpoint would refuse:
// its tenant SPIFFE SAN is missing, names another tenant, or names a kind
// other than svc. The pinned go-xkms CSR-signing request carries no SPIFFE
// kind (#1772), so a remote provider cannot be asked for svc; the deploy
// refuses before anything is installed rather than install a daemon that
// can never enroll.
type FleetNodeCertKindUnavailableError struct {
	// TenantID is the tenant the node was being deployed into.
	TenantID string
	// CertificateTenant and Kind are what the issued SAN named; empty when
	// it had none.
	CertificateTenant string
	Kind              string
	// Cause is the SAN parse error, when there was one.
	Cause error
}

func (e *FleetNodeCertKindUnavailableError) Error() string {
	msg := fmt.Sprintf("agent cert issuer: the certificate provider cannot issue a fleet node certificate for tenant %q: issued SPIFFE tenant %q kind %q, want kind %q",
		e.TenantID, e.CertificateTenant, e.Kind, qrdbsdk.SpiffeKindService)
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

func (e *FleetNodeCertKindUnavailableError) Unwrap() error {
	return e.Cause
}

// CheckFleetNodeCertIdentity applies the fleet enrollment endpoint's identity
// rule to an issued leaf: a tenant SPIFFE SAN for tenantID, kind svc.
func CheckFleetNodeCertIdentity(leaf *x509.Certificate, tenantID string) error {
	// The workload SAN first: go-qrdb's TenantFromCert applies the subject OU
	// rule itself, so reading the tenant through it would hide which carrier
	// is wrong.
	id, err := qrdbsdk.WorkloadFromCert(leaf)
	if err != nil {
		if errors.Is(err, qrdbsdk.ErrSpiffeNoTenantID) {
			err = nil
		}
		return &FleetNodeCertKindUnavailableError{TenantID: tenantID, Cause: err}
	}
	if id.TrustDomain != tenantID || id.Kind != qrdbsdk.SpiffeKindService {
		return &FleetNodeCertKindUnavailableError{TenantID: tenantID, CertificateTenant: id.TrustDomain, Kind: id.Kind}
	}
	// Enrollment reads the tenant from the subject OU too, so a leaf whose
	// issuer dropped or rewrote it would install and then fail to enroll.
	var ou string
	if len(leaf.Subject.OrganizationalUnit) > 0 {
		ou = strings.TrimSpace(leaf.Subject.OrganizationalUnit[0])
	}
	if ou != tenantID {
		return &FleetNodeCertOUError{TenantID: tenantID, OU: ou}
	}
	// Then go-qrdb's full certificate-to-tenant rule, which enrollment applies.
	if _, err := qrdbsdk.TenantFromCert(leaf, ""); err != nil {
		return &FleetNodeCertKindUnavailableError{TenantID: tenantID, CertificateTenant: id.TrustDomain, Kind: id.Kind, Cause: err}
	}
	return nil
}

// FleetNodeCertOUError reports an issued fleet node certificate whose subject
// OU does not name the tenant it was requested for.
type FleetNodeCertOUError struct {
	// TenantID is the tenant the node was being deployed into.
	TenantID string
	// OU is the first subject OU of the issued certificate; empty when it
	// had none.
	OU string
}

func (e *FleetNodeCertOUError) Error() string {
	return fmt.Sprintf("agent cert issuer: the issued fleet node certificate's subject OU is %q, want tenant %q", e.OU, e.TenantID)
}

// UnexpectedPEMTypeError indicates a PEM block had an unexpected type when a
// CERTIFICATE block was required.
type UnexpectedPEMTypeError struct {
	PEMType string
}

// Error implements the error interface.
func (e *UnexpectedPEMTypeError) Error() string {
	return fmt.Sprintf("unexpected PEM type %q", e.PEMType)
}
