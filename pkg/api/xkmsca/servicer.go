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

// Package xkmsca adapts the embedded go-xkms TrustedCA to go-xkms's transport CAService, so every quicbaas transport that serves the CA verbs (REST, MCP) goes through one adapter.
package xkmsca

import (
	"context"
	"crypto"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/xkms"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// xkmsCAServicer adapts an xkmssdk.TrustedCA (native Go types, used by the
// embedded CA) to the transport-level CAService interface shape expected by
// go-xkms's REST CA handlers. The adapter owns ZERO CA logic — every method
// delegates straight to the embedded TrustedCA; only request/response types
// are translated.
//
// This adapter exists because go-quicbaas embeds the CA in-process
// (s.xkmsCA in pkg/server) while the go-xkms REST handlers
// (pkg/api/rest/handlers_ca.go) operate on the transport.*Request/Response
// shapes over the CAService interface. Structurally,
// go-xkms/pkg/api/rest.CAHandlers accepts any type that matches the
// 7-method CAService surface; xkmsCAServicer is that type.
//
// NOTE: We purposefully do NOT reimplement the handler HTTP layer —
// CAHandlers from go-xkms handles validation, error mapping, logging, and
// status codes. Instantiating CAHandlers with this adapter reuses all of
// that production-tested code.
type xkmsCAServicer struct {
	ca xkmssdk.TrustedCA

	// spiffeTrustDomain is the operator-configured SPIFFE trust domain. When
	// non-empty alongside a request TenantID, the adapter instructs the
	// embedded CA to stamp a tenant-scoped SPIFFE URI SAN onto the issued
	// leaf so mTLS/PIV login can derive the tenant from the verified peer
	// certificate. Empty disables SPIFFE SAN synthesis.
	spiffeTrustDomain string

	// refuseServiceKind refuses an issuance that would stamp a service-kind
	// (svc) SPIFFE ID. Set by RefuseServiceKind for transports, MCP and REST,
	// that hold no permission to mint a workload identity.
	refuseServiceKind bool

	// caResolver, when set, names the CA each call uses, so a servicer
	// built once follows a CA rotation. A nil result falls back to ca.
	caResolver func() xkmssdk.TrustedCA
}

// WithCAResolver makes the servicer resolve its CA on every call, falling
// back to the CA passed to New when the resolver returns nil. A long-lived
// servicer (the memoized MCP server) then follows a CA rotation.
func WithCAResolver(resolve func() xkmssdk.TrustedCA) Option {
	return func(a *xkmsCAServicer) { a.caResolver = resolve }
}

// trustedCA returns the CA a call uses: the resolver's non-nil CA, else
// the CA the servicer was built with. Each method reads it once, so one
// call never mixes two CAs across a rotation.
func (a *xkmsCAServicer) trustedCA() xkmssdk.TrustedCA {
	if a.caResolver != nil {
		if ca := a.caResolver(); ca != nil {
			return ca
		}
	}
	return a.ca
}

// Option configures a Servicer built by New.
type Option func(*xkmsCAServicer)

// RefuseServiceKind makes the servicer refuse, with an
// XKMSCAServiceKindRefusedError, a tenant-bound issuance whose profile would
// stamp a service-kind SPIFFE ID. Only user-kind ("client") leaves issue.
func RefuseServiceKind() Option {
	return func(a *xkmsCAServicer) { a.refuseServiceKind = true }
}

// checkServiceKind refuses a service-kind SPIFFE issuance when the
// RefuseServiceKind option is set. It runs before the CA is called.
func (a *xkmsCAServicer) checkServiceKind(op, profile, tenantID string) error {
	if !a.refuseServiceKind || tenantID == "" {
		return nil
	}
	return ServiceKindRefusal(op, a.spiffeTrustDomain, profile)
}

// ServiceKindRefusal returns an XKMSCAServiceKindRefusedError when an
// issuance with profile would stamp a service-kind SPIFFE ID under
// spiffeTrustDomain, and nil otherwise. An empty trust domain stamps no
// SPIFFE ID, so nothing is refused. A transport whose error mapping cannot
// carry the servicer's refusal (the go-xkms REST CA handlers) calls it
// before it hands the request on, so the caller sees the same refusal.
func ServiceKindRefusal(op, spiffeTrustDomain, profile string) error {
	if spiffeTrustDomain == "" {
		return nil
	}
	if service.SPIFFEKindForProfile(profile) == qrdbsdk.SpiffeKindService {
		return &XKMSCAServiceKindRefusedError{Op: op, Profile: profile}
	}
	return nil
}

// Compile-time guarantee that the adapter satisfies the exported
// CAService interface. Because go-xkms's unexported caServicer interface
// (pkg/api/rest/handlers_ca.go) has the IDENTICAL method set, Go's
// structural interface satisfaction accepts this adapter for CAHandlers
// construction.
var _ xkmstransport.CAService = (*xkmsCAServicer)(nil)

// newXKMSCAServicer wires the adapter around an initialized TrustedCA.
// Returns nil when ca is nil so callers can skip handler registration.
func newXKMSCAServicer(ca xkmssdk.TrustedCA, spiffeTrustDomain string) *xkmsCAServicer {
	if ca == nil {
		return nil
	}
	return &xkmsCAServicer{ca: ca, spiffeTrustDomain: spiffeTrustDomain}
}

// New wraps ca in the go-xkms CAService adapter. spiffeTrustDomain is the
// operator's SPIFFE trust domain; empty turns off SPIFFE SAN stamping.
// It returns nil when ca is nil, so a caller can skip wiring the CA verbs.
func New(ca xkmssdk.TrustedCA, spiffeTrustDomain string, opts ...Option) Servicer {
	if ca == nil {
		return nil
	}
	a := newXKMSCAServicer(ca, spiffeTrustDomain)
	for _, opt := range opts {
		if opt != nil {
			opt(a)
		}
	}
	return a
}

// Servicer is the CA surface every transport serves: go-xkms's transport
// CAService plus CRL, the DER CRL go-xkms's REST CA handlers publish.
type Servicer interface {
	xkmstransport.CAService
	CRL(ctx context.Context) ([]byte, error)
}

// GetCABundle returns the CA bundle as PEM bytes plus individual DER
// certificates, matching the go-xkms REST contract.
func (a *xkmsCAServicer) GetCABundle(_ context.Context, req *xkmstransport.GetCABundleRequest) (*xkmstransport.GetCABundleResponse, error) {
	ca := a.trustedCA()
	// The embedded CA serves one bundle; it cannot filter it by key store
	// or algorithm, so a filter is refused rather than silently ignored.
	if req != nil {
		if v := strings.TrimSpace(req.StoreType); v != "" {
			return nil, &XKMSCAInvalidRequestError{Field: "store_type", Value: req.StoreType,
				Reason: "this CA does not filter its bundle by store type"}
		}
		if v := strings.TrimSpace(req.Algorithm); v != "" {
			return nil, &XKMSCAInvalidRequestError{Field: "algorithm", Value: req.Algorithm,
				Reason: "this CA does not filter its bundle by algorithm"}
		}
	}
	bundlePEM, err := ca.CABundle()
	if err != nil {
		return nil, &XKMSCAOperationError{Op: "get bundle", Err: err}
	}

	// Decompose the PEM bundle into individual DER certificates so
	// clients can inspect them without re-parsing PEM.
	certs := make([][]byte, 0, 2)
	rest := bundlePEM
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type == "CERTIFICATE" {
			der := make([]byte, len(block.Bytes))
			copy(der, block.Bytes)
			certs = append(certs, der)
		}
	}

	return &xkmstransport.GetCABundleResponse{
		BundlePEM:    bundlePEM,
		Certificates: certs,
		ContentType:  "application/x-pem-file",
	}, nil
}

// GetCACertificate returns the issuing CA certificate in PEM form along
// with its subject, issuer, serial, and validity metadata.
func (a *xkmsCAServicer) GetCACertificate(_ context.Context, req *xkmstransport.GetCACertificateRequest) (*xkmstransport.GetCACertificateResponse, error) {
	identity := ""
	if req != nil {
		identity = strings.TrimSpace(req.Identity)
	}
	cert, err := a.caCertificateFor(identity)
	if err != nil {
		return nil, err
	}

	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: cert.Raw,
	})

	return &xkmstransport.GetCACertificateResponse{
		CertificatePEM: certPEM,
		Subject:        cert.Subject.String(),
		Issuer:         cert.Issuer.String(),
		SerialNumber:   cert.SerialNumber.Text(16),
		NotBefore:      cert.NotBefore.UTC().Format("2006-01-02T15:04:05Z"),
		NotAfter:       cert.NotAfter.UTC().Format("2006-01-02T15:04:05Z"),
		IsCA:           cert.IsCA,
	}, nil
}

// caCertificateFor returns the CA's signing certificate for an empty
// identity, or else the certificate in the CA's chain whose subject common
// name is identity. An identity no certificate carries is an
// *XKMSCANotFoundError.
func (a *xkmsCAServicer) caCertificateFor(identity string) (*x509.Certificate, error) {
	ca := a.trustedCA()
	cert, err := ca.CACertificate()
	if err != nil {
		return nil, &XKMSCAOperationError{Op: "get certificate", Err: err}
	}
	if identity == "" || cert.Subject.CommonName == identity {
		return cert, nil
	}
	bundlePEM, err := ca.CABundle()
	if err != nil {
		return nil, &XKMSCAOperationError{Op: "get certificate", Err: err}
	}
	for rest := bundlePEM; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, perr := x509.ParseCertificate(block.Bytes)
		if perr != nil {
			return nil, &XKMSCAOperationError{Op: "get certificate", Err: perr}
		}
		if c.Subject.CommonName == identity {
			return c, nil
		}
	}
	return nil, &XKMSCANotFoundError{Identity: identity}
}

// SignCSR signs a CSR and returns the leaf and chain PEMs. Profile and
// ValidityDays flow into SignOptions so the CA can apply the matching
// certificate profile.
func (a *xkmsCAServicer) SignCSR(ctx context.Context, req *xkmstransport.SignCSRRequest) (*xkmstransport.SignCSRResponse, error) {
	ca := a.trustedCA()
	if req == nil {
		return nil, ErrXKMSCANilRequest
	}
	if len(req.CSRPEM) == 0 {
		return nil, ErrXKMSCAMissingCSR
	}
	// The go-xkms trusted CA has no CSR attestation verification, so an
	// attested request is refused rather than signed unverified.
	if SignCSRCarriesAttestation(req) {
		return nil, ErrXKMSCAAttestationUnsupported
	}

	tenantID, err := a.resolveTenant(ctx, "sign csr", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := a.checkServiceKind("sign csr", req.Profile, tenantID); err != nil {
		return nil, err
	}
	opts := a.signOptionsWithSPIFFE(req.Profile, req.ValidityDays, tenantID, service.CSRCommonName(req.CSRPEM))

	cert, err := ca.SignCSR(ctx, req.CSRPEM, opts)
	if err != nil {
		return nil, &XKMSCAOperationError{Op: "sign csr", Err: err}
	}

	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: cert.Raw,
	})

	// Include the issuing CA cert so the client can build a chain
	// without issuing a second GetCACertificate request.
	var chainPEM []byte
	if caCert, caErr := ca.CACertificate(); caErr == nil {
		chainPEM = pem.EncodeToMemory(&pem.Block{
			Type:  "CERTIFICATE",
			Bytes: caCert.Raw,
		})
	}

	return &xkmstransport.SignCSRResponse{
		CertificatePEM: certPEM,
		ChainPEM:       chainPEM,
		SerialNumber:   cert.SerialNumber.Text(16),
	}, nil
}

// stampKeypairSPIFFE folds the operator-configured SPIFFE trust domain, the
// request tenant, and the profile-derived SPIFFE workload kind onto a keypair-
// issuance CertificateRequest. It is the generate-and-distribute counterpart of
// signOptionsWithSPIFFE: the CA forwards these request fields into the same
// spiffe.BuildURI synthesis site SignCSR uses. When the trust domain or tenant
// is empty no SPIFFE SAN is requested (single-domain / pre-broker mode).
func stampKeypairSPIFFE(certReq *xkmssdk.TrustedCACertificateRequest, profile, tenantID, spiffeTrustDomain string) {
	certReq.TenantID = tenantID
	if spiffeTrustDomain == "" || tenantID == "" {
		return
	}
	certReq.SPIFFETrustDomain = spiffeTrustDomain
	certReq.SPIFFEKind = service.SPIFFEKindForProfile(profile)
	// SPIFFEName stays empty: go-xkms owns the SPIFFE name policy and
	// derives the workload name from the subject CN.
}

// KeypairCertificateRequest builds the go-xkms certificate request of the
// generate-and-distribute (keypair) path: the subject, the parsed SANs, the
// validity and the tenant-scoped SPIFFE fields. The servicer's
// IssueCertificate and the server's tenant binding share it, so both issue
// the same request for the same input.
func KeypairCertificateRequest(commonName, organization string, sans []string, validityDays int, profile, tenantID, spiffeTrustDomain string) *xkmssdk.TrustedCACertificateRequest {
	certReq := &xkmssdk.TrustedCACertificateRequest{
		Subject: xkmssdk.TrustedCASubject{
			CommonName:   commonName,
			Organization: organization,
		},
		SANS:  parseSANs(sans),
		Valid: validityDays,
	}
	stampKeypairSPIFFE(certReq, profile, tenantID, spiffeTrustDomain)
	return certReq
}

// signOptionsWithSPIFFE builds the TrustedCASignOptions for a CSR signing
// operation, folding in the operator-configured SPIFFE trust domain, the
// request tenant, and the SPIFFE workload kind derived from the certificate
// profile. When the trust domain or tenant is empty the CA omits the SPIFFE
// SAN (single-domain / pre-broker mode).
func (a *xkmsCAServicer) signOptionsWithSPIFFE(profile string, validityDays int, tenantID, commonName string) *xkmssdk.TrustedCASignOptions {
	opts := &xkmssdk.TrustedCASignOptions{
		Profile:      profile,
		ValidityDays: validityDays,
		TenantID:     tenantID,
	}
	if a.spiffeTrustDomain != "" && tenantID != "" {
		opts.SPIFFETrustDomain = a.spiffeTrustDomain
		opts.SPIFFEKind = service.SPIFFEKindForProfile(profile)
		// SPIFFEName stays empty: go-xkms owns the SPIFFE name policy and
		// derives the workload name from the subject CN (commonName).
	}
	return opts
}

// resolveTenant returns the tenant SignCSR and IssueCertificate stamp into
// the SPIFFE URI SAN. The request's tenant_id is caller-supplied, so it is
// resolved against the tenant bound to ctx (tenantctx.Target): empty means
// the caller's own tenant, and a foreign one is refused. A request that
// names no tenant while SPIFFE synthesis is off needs no tenant, because
// nothing is stamped.
func (a *xkmsCAServicer) resolveTenant(ctx context.Context, op, requested string) (string, error) {
	if requested == "" && a.spiffeTrustDomain == "" {
		// Nothing to stamp and no tenant named, but issuance still needs a
		// bound tenant: an unbound call is refused rather than issued as the
		// default tenant. System issuance binds tenantctx.WithSystem. The
		// bound tenant is recorded as the issuing tenant, so the revoke
		// binding lets that tenant revoke the certificate later.
		tenantID, err := tenantctx.FromContext(ctx, op)
		if err != nil {
			return "", &XKMSCATenantError{Op: op, Err: err}
		}
		return tenantID, nil
	}
	tenantID, err := tenantctx.Target(ctx, op, requested)
	if err != nil {
		return "", &XKMSCATenantError{Op: op, Err: err}
	}
	return tenantID, nil
}

// IssueCertificate asks the CA to generate a keypair and sign a certificate for
// it. Mirrors XKMSService.IssueCertificate in go-xkms so REST clients see a
// consistent surface — including the part that surprises people: the key is
// generated INSIDE the CA's keystore as a non-exportable opaque handle, so
// PrivateKeyPEM comes back EMPTY on every go-xkms backend. This route hands the
// caller a certificate, not a credential.
//
// A caller that needs to hold the private key uses the CSR-sign route
// (/api/v1/xkms/ca/sign-csr) with a key it generated itself, which is what
// `quicbaas fleet deploy` does, or the quicbaas certificate service
// (Security().Certificate().IssueCertificate), which owns the
// generate-and-distribute contract. See pkg/xkms/keygen.go for why the split
// exists (go-quicbaas#910).
func (a *xkmsCAServicer) IssueCertificate(ctx context.Context, req *xkmstransport.IssueCertificateRequest) (*xkmstransport.IssueCertificateResponse, error) {
	ca := a.trustedCA()
	if req == nil {
		return nil, ErrXKMSCANilRequest
	}
	if req.CommonName == "" {
		return nil, ErrXKMSCAMissingCommonName
	}
	tenantID, err := a.resolveTenant(ctx, "issue certificate", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := a.checkServiceKind("issue certificate", req.Profile, tenantID); err != nil {
		return nil, err
	}

	// The keypair request carries the tenant-scoped SPIFFE fields, symmetric
	// with signOptionsWithSPIFFE on the CSR-sign path; the CA forwards them
	// into the same spiffe.BuildURI synthesis site SignCSR uses, so both
	// paths emit the identical canonical SAN.
	certReq := KeypairCertificateRequest(req.CommonName, req.Organization, req.SANs, req.ValidityDays, req.Profile, tenantID, a.spiffeTrustDomain)

	// Honour the requested key algorithm, or refuse it before the CA is
	// called.
	certReq.KeyAttributes, err = KeyAttributesForAlgorithm(req.Algorithm, req.CommonName)
	if err != nil {
		return nil, err
	}

	// Route through IssueCertificateWithProfile when a profile is named so
	// the CA picks up the profile's KeyUsage/ExtKeyUsage/validity defaults.
	// Otherwise fall back to IssueCertificate, which uses the CA's
	// built-in heuristics (server cert when DNS SANs exist, client when
	// only email SANs, etc.).
	var issued *xkmssdk.TrustedCAIssuedCertificate
	if strings.TrimSpace(req.Profile) != "" {
		issued, err = ca.IssueCertificateWithProfile(ctx, certReq, req.Profile)
	} else {
		issued, err = ca.IssueCertificate(ctx, certReq)
	}
	if err != nil {
		return nil, &XKMSCAOperationError{Op: "issue certificate", Err: err}
	}
	if issued == nil {
		return nil, &XKMSCAOperationError{Op: "issue certificate", Err: errors.New("ca returned nil certificate")}
	}

	// The chain is the issuing CA certificate; ChainPEM is the fallback for
	// a CA that leaves CACertificatePEM empty.
	chain := issued.CACertificatePEM
	if len(chain) == 0 {
		chain = issued.ChainPEM
	}
	return &xkmstransport.IssueCertificateResponse{
		CertificatePEM: append([]byte(nil), issued.CertificatePEM...),
		ChainPEM:       append([]byte(nil), chain...),
		PrivateKeyPEM:  append([]byte(nil), issued.PrivateKeyPEM...),
		SerialNumber:   issued.SerialNumber.Text(16),
	}, nil
}

// KeyAttributesForAlgorithm returns the key attributes that make the CA
// generate commonName's key with the requested algorithm. A blank algorithm
// returns nil, so the CA's own default (ECDSA P-256) applies. An unknown one
// is an error, so a caller never gets back a certificate for a key type it did
// not ask for.
func KeyAttributesForAlgorithm(algorithm, commonName string) (*xkmssdk.KeyAttributes, error) {
	algorithm = strings.TrimSpace(algorithm)
	if algorithm == "" {
		return nil, nil
	}
	canonical, err := xkms.CanonicalKeyAlgorithm(algorithm)
	if err != nil {
		return nil, err
	}
	return keyAttributesFor(canonical, commonName), nil
}

// keyAttributesFor maps a canonical key algorithm (see
// xkms.CanonicalKeyAlgorithm) to the key attributes the CA generates the
// certificate's key pair with. It mirrors the CA's own nil-attributes default
// (software store, TLS key type, CN = common name) and changes only the
// algorithm, its parameters and the matching hash. stampKeypairSPIFFE sets
// request-level fields only, so these attributes reach the CA unchanged.
func keyAttributesFor(canonical, commonName string) *xkmssdk.KeyAttributes {
	attrs := &xkmssdk.KeyAttributes{
		CN:        commonName,
		StoreType: xkmssdk.StoreSoftware,
		KeyType:   xkmssdk.KeyTypeTLS,
		Hash:      crypto.SHA256,
	}
	switch canonical {
	case xkms.KeyAlgorithmECDSAP384:
		attrs.KeyAlgorithm = x509.ECDSA
		attrs.ECCAttributes = &xkmssdk.ECCAttributes{Curve: elliptic.P384()}
		attrs.Hash = crypto.SHA384
	case xkms.KeyAlgorithmRSA2048:
		attrs.KeyAlgorithm = x509.RSA
		attrs.RSAAttributes = &xkmssdk.RSAAttributes{KeySize: 2048}
	case xkms.KeyAlgorithmRSA3072:
		attrs.KeyAlgorithm = x509.RSA
		attrs.RSAAttributes = &xkmssdk.RSAAttributes{KeySize: 3072}
	case xkms.KeyAlgorithmRSA4096:
		attrs.KeyAlgorithm = x509.RSA
		attrs.RSAAttributes = &xkmssdk.RSAAttributes{KeySize: 4096}
	case xkms.KeyAlgorithmEd25519:
		attrs.KeyAlgorithm = x509.Ed25519
	default: // xkms.KeyAlgorithmECDSAP256
		attrs.KeyAlgorithm = x509.ECDSA
		attrs.ECCAttributes = &xkmssdk.ECCAttributes{Curve: elliptic.P256()}
	}
	return attrs
}

// RevokeCertificate marks a serial as revoked using the RFC 5280 reason
// code supplied by the caller.
func (a *xkmsCAServicer) RevokeCertificate(ctx context.Context, req *xkmstransport.RevokeCertificateRequest) (*xkmstransport.RevokeCertificateResponse, error) {
	ca := a.trustedCA()
	if req == nil {
		return nil, ErrXKMSCANilRequest
	}
	if req.SerialNumber == "" {
		return nil, ErrXKMSCAMissingSerial
	}

	serial, err := parseHexSerial(req.SerialNumber)
	if err != nil {
		return nil, err
	}

	// A named tenant is the caller's own or the request is refused, whoever
	// owns the certificate; an empty one is not checked, as in GenerateCRL.
	if req.TenantID != "" {
		if _, err := a.resolveTenant(ctx, "revoke", req.TenantID); err != nil {
			return nil, err
		}
	}

	if err := service.BindToIssuingTenant(ctx, ca, serial); err != nil {
		return nil, err
	}

	if err := ca.Revoke(ctx, serial, req.Reason); err != nil {
		return nil, &XKMSCAOperationError{Op: "revoke", Err: err}
	}

	return &xkmstransport.RevokeCertificateResponse{
		Success: true,
		Message: "certificate " + req.SerialNumber + " revoked",
	}, nil
}

// GenerateCRL produces a signed PEM-encoded CRL covering all currently
// revoked certificates. The CRL is the CA's whole list, whichever tenant asks.
// A request that names a tenant other than the caller's is refused before the
// CA is called; a nil request or an empty tenant is not checked.
func (a *xkmsCAServicer) GenerateCRL(ctx context.Context, req *xkmstransport.GenerateCRLRequest) (*xkmstransport.GenerateCRLResponse, error) {
	if req != nil && req.TenantID != "" {
		if _, err := a.resolveTenant(ctx, "generate crl", req.TenantID); err != nil {
			return nil, err
		}
	}
	ca := a.trustedCA()
	crlDER, err := ca.GenerateCRL(ctx)
	if err != nil {
		return nil, &XKMSCAOperationError{Op: "generate crl", Err: err}
	}

	crlPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "X509 CRL",
		Bytes: crlDER,
	})

	return &xkmstransport.GenerateCRLResponse{
		CRLPEM: crlPEM,
	}, nil
}

// CRL returns the CA's current DER-encoded CRL. The CA regenerates and
// persists it first only when none has been published yet or the published
// one's NextUpdate has passed; otherwise it serves the persisted artifact
// without signing.
func (a *xkmsCAServicer) CRL(ctx context.Context) ([]byte, error) {
	ca := a.trustedCA()
	crlDER, err := ca.CRL(ctx)
	if err != nil {
		return nil, &XKMSCAOperationError{Op: "get crl", Err: err}
	}
	return crlDER, nil
}

// IsRevoked reports whether the given serial number has been revoked.
func (a *xkmsCAServicer) IsRevoked(_ context.Context, req *xkmstransport.IsRevokedRequest) (*xkmstransport.IsRevokedResponse, error) {
	ca := a.trustedCA()
	if req == nil {
		return nil, ErrXKMSCANilRequest
	}
	if req.SerialNumber == "" {
		return nil, ErrXKMSCAMissingSerial
	}

	serial, err := parseHexSerial(req.SerialNumber)
	if err != nil {
		return nil, err
	}

	revoked, err := ca.IsRevoked(serial)
	if err != nil {
		return nil, &XKMSCAOperationError{Op: "is revoked", Err: err}
	}

	resp := &xkmstransport.IsRevokedResponse{
		Revoked: revoked,
	}
	if revoked {
		resp.Message = "certificate is revoked"
	} else {
		resp.Message = "certificate is not revoked"
	}
	return resp, nil
}

// parseSANs splits prefixed SAN strings ("DNS:x", "IP:y", "Email:z",
// "URI:u") into a TrustedCASubjectAlternativeNames struct. Entries with
// no prefix default to DNS, matching the go-xkms behaviour.
func parseSANs(raw []string) *xkmssdk.TrustedCASubjectAlternativeNames {
	if len(raw) == 0 {
		return nil
	}
	sans := &xkmssdk.TrustedCASubjectAlternativeNames{}
	for _, s := range raw {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
			kind := strings.ToLower(trimmed[:idx])
			value := trimmed[idx+1:]
			switch kind {
			case "dns":
				sans.DNS = append(sans.DNS, value)
			case "ip":
				sans.IPs = append(sans.IPs, value)
			case "email":
				sans.Email = append(sans.Email, value)
			case "uri":
				sans.URIs = append(sans.URIs, value)
			default:
				sans.DNS = append(sans.DNS, trimmed)
			}
			continue
		}
		sans.DNS = append(sans.DNS, trimmed)
	}
	return sans
}

// parseHexSerial parses a hex serial number string, stripping optional
// 0x/0X prefix and returning a typed error on malformed input.
func parseHexSerial(s string) (*big.Int, error) {
	serialStr := strings.TrimPrefix(s, "0x")
	serialStr = strings.TrimPrefix(serialStr, "0X")
	serial := new(big.Int)
	if _, ok := serial.SetString(serialStr, 16); !ok {
		return nil, &XKMSCAInvalidSerialError{Value: s}
	}
	return serial, nil
}

// =============================================================================
// Typed errors
// =============================================================================

// ErrXKMSCANilRequest is returned when a CA operation receives a nil request.
var ErrXKMSCANilRequest = errors.New("xkms ca: request is required")

// ErrXKMSCAMissingCSR is returned when SignCSR is called with empty CSR PEM.
var ErrXKMSCAMissingCSR = errors.New("xkms ca: csr pem is required")

// ErrXKMSCAMissingCommonName is returned when IssueCertificate is called
// without a common name.
var ErrXKMSCAMissingCommonName = errors.New("xkms ca: common name is required")

// ErrXKMSCAMissingSerial is returned when a revocation operation is called
// without a serial number.
var ErrXKMSCAMissingSerial = errors.New("xkms ca: serial number is required")

// ErrXKMSCAAttestationUnsupported is returned when a CSR signing request
// carries key attestation: the go-xkms trusted CA cannot verify it.
var ErrXKMSCAAttestationUnsupported = errors.New("xkms ca: csr attestation is not supported by this CA")

// SignCSRCarriesAttestation reports whether req carries any CSR key
// attestation field.
func SignCSRCarriesAttestation(req *xkmstransport.SignCSRRequest) bool {
	return req != nil && (req.AttestationFormat != "" || len(req.AttestationChain) > 0 || len(req.AttestationData) > 0 || len(req.AttestationSig) > 0 || len(req.AttestationNonce) > 0)
}

// XKMSCAOperationError wraps an underlying CA failure with the operation
// name for operator diagnostics.
type XKMSCAOperationError struct {
	// Op is the short operation label ("sign csr", "issue certificate", ...).
	Op string

	// Err is the underlying CA error. Always non-nil.
	Err error
}

// Error implements the error interface.
func (e *XKMSCAOperationError) Error() string {
	return "xkms ca: " + e.Op + ": " + e.Err.Error()
}

// Unwrap exposes the underlying error for errors.Is / errors.As.
func (e *XKMSCAOperationError) Unwrap() error {
	return e.Err
}

// XKMSCAInvalidSerialError is returned when a serial-number hex string
// cannot be decoded.
// XKMSCATenantError reports that SignCSR or IssueCertificate refused the
// request's tenant: the caller named a tenant other than its own
// (tenantctx.CrossTenantError), or no tenant is bound to the call
// (tenantctx.MissingTenantError). Like go-xkms's own tenant binding it
// renders and unwraps to qrdbsdk.ErrTenantMissing, which go-xkms's CA
// handlers answer with their not-found status, so a probe cannot tell a
// foreign tenant from a nonexistent one. The typed cause stays reachable
// through errors.As.
type XKMSCATenantError struct {
	// Op is the short operation label ("sign csr", "issue certificate").
	Op string

	// Err is the tenantctx refusal. Always non-nil.
	Err error
}

// Error returns qrdbsdk.ErrTenantMissing's message verbatim.
func (e *XKMSCATenantError) Error() string {
	return qrdbsdk.ErrTenantMissing.Error()
}

// Unwrap exposes both the tenantctx refusal and qrdbsdk.ErrTenantMissing.
func (e *XKMSCATenantError) Unwrap() []error {
	return []error{e.Err, qrdbsdk.ErrTenantMissing}
}

type XKMSCAInvalidSerialError struct {
	// Value is the malformed serial string.
	Value string
}

// Error implements the error interface.
func (e *XKMSCAInvalidSerialError) Error() string {
	return "xkms ca: invalid serial number format: " + e.Value
}

// XKMSCAInvalidRequestError is returned when a CA request carries a field
// value this CA cannot honour, such as a bundle filter it does not support.
type XKMSCAInvalidRequestError struct {
	// Field is the request field ("store_type", "algorithm", ...).
	Field string
	// Value is the refused value.
	Value string
	// Reason says why the value is refused.
	Reason string
}

// Error implements the error interface.
func (e *XKMSCAInvalidRequestError) Error() string {
	return "xkms ca: invalid " + e.Field + " " + strconv.Quote(e.Value) + ": " + e.Reason
}

// XKMSCANotFoundError is returned when a requested CA identity matches no
// certificate this CA holds.
type XKMSCANotFoundError struct {
	// Identity is the requested CA identity (a certificate common name).
	Identity string
}

// XKMSCAServiceKindRefusedError is returned when a servicer built with
// RefuseServiceKind is asked for a tenant-bound issuance whose profile would
// stamp a service-kind SPIFFE ID. The CA is not called.
type XKMSCAServiceKindRefusedError struct {
	// Op is the short operation label ("sign csr", "issue certificate").
	Op string
	// Profile is the requested certificate profile.
	Profile string
}

// Error implements error.
func (e *XKMSCAServiceKindRefusedError) Error() string {
	return fmt.Sprintf("xkms ca %s: profile %q would issue a service-kind SPIFFE identity, which this transport may not mint; use the client profile", e.Op, e.Profile)
}

// ErrorCode classifies the refusal as forbidden.
func (e *XKMSCAServiceKindRefusedError) ErrorCode() qberrors.ErrorCode {
	return qberrors.ErrForbidden
}

// Error implements the error interface.
func (e *XKMSCANotFoundError) Error() string {
	return "xkms ca: no CA certificate with identity " + strconv.Quote(e.Identity)
}
