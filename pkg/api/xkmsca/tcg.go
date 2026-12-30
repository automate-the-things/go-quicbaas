// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package xkmsca

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// The adapter also satisfies go-xkms's TCGCAService, so go-xkms's CAHandlers
// serve their TCG routes (EK, AK, TCG-CSR, enroll) over the same CA and
// the other transports reach them through the same adapter (#1330). Like
// the CA verbs, each method only translates types and delegates to the
// wired CA's TCGCA methods.
var _ xkmstransport.TCGCAService = (*xkmsCAServicer)(nil)

// ErrXKMSCATCGNotSupported is returned when the wired CA is not a TCGCA.
var ErrXKMSCATCGNotSupported = errors.New("xkms ca: CA does not support TCG operations")

// ErrXKMSCATCGTenantUnsupported is returned when a tenant other than the
// system tenant asks for a TCG certificate: the pinned go-xkms records no
// issuing tenant on it, so that tenant could never revoke it (go-xkms #1764).
var ErrXKMSCATCGTenantUnsupported = errors.New("xkms ca: TCG certificates are issued in the system tenant only until the CA records the issuing tenant")

// ErrXKMSCAMissingPublicKey is returned when an EK or AK request carries no
// public key.
var ErrXKMSCAMissingPublicKey = errors.New("xkms ca: public key is required")

// ErrXKMSCAMissingTCGCSR is returned when a TCG-CSR request carries no CSR.
var ErrXKMSCAMissingTCGCSR = errors.New("xkms ca: tcg csr is required")

// NewTCG returns the go-xkms TCGCAService adapter the REST
// /api/v1/xkms/ca/tcg/* routes serve, for the server's other transports.
// It returns nil when ca is nil.
func NewTCG(ca xkmssdk.TrustedCA, spiffeTrustDomain string) xkmstransport.TCGCAService {
	s := newXKMSCAServicer(ca, spiffeTrustDomain)
	if s == nil {
		return nil
	}
	return s
}

// tcgRequest checks the TCG preconditions shared by every TCG verb and
// builds the CertificateRequest the TCGCA methods take.
func (a *xkmsCAServicer) tcgRequest(ctx context.Context, op, commonName, organization, tenant string) (xkmssdk.TCGCA, *xkmssdk.TrustedCACertificateRequest, error) {
	tcg, ok := a.trustedCA().(xkmssdk.TCGCA)
	if !ok {
		return nil, nil, ErrXKMSCATCGNotSupported
	}
	if commonName == "" {
		return nil, nil, ErrXKMSCAMissingCommonName
	}
	tenantID, err := a.tcgTenant(ctx, op, tenant)
	if err != nil {
		return nil, nil, err
	}
	return tcg, &xkmssdk.TrustedCACertificateRequest{
		Subject:  xkmssdk.TrustedCASubject{CommonName: commonName, Organization: organization},
		TenantID: tenantID,
	}, nil
}

// tcgTenant resolves the tenant a TCG request issues in and refuses every
// tenant but the system tenant.
func (a *xkmsCAServicer) tcgTenant(ctx context.Context, op, tenant string) (string, error) {
	tenantID, err := a.resolveTenant(ctx, op, tenant)
	if err != nil {
		// An unbound caller is no system tenant either: refuse it as one.
		var missing *tenantctx.MissingTenantError
		if errors.As(err, &missing) {
			return "", fmt.Errorf("%w: %w", ErrXKMSCATCGTenantUnsupported, err)
		}
		return "", err
	}
	// The pinned go-xkms TCG issuers record no issuing tenant on EK, AK,
	// TCG-CSR or IDevID certificates, so BindToIssuingTenant would refuse
	// the issuing tenant's own revocation. Until go-xkms #1764 is pinned only
	// the system tenant may issue them, as CertificateService.IssueDeviceIdentity
	// already requires.
	if !tenantctx.IsSystem(tenantID) {
		return "", ErrXKMSCATCGTenantUnsupported
	}
	return tenantID, nil
}

// TCGTenantRefusal returns ErrXKMSCATCGTenantUnsupported when the servicer
// would refuse a TCG request with it: the caller's tenant resolves and is not
// the system tenant. Every other outcome returns nil, a tenant the caller may
// not act for or no bound tenant included, so the caller hands the request on
// and the servicer answers it. The CA is not called. spiffeTrustDomain is the
// one the servicer was built with. A transport whose error mapping cannot
// carry the refusal (the go-xkms REST CA handlers) calls it before it hands
// the request on, as it calls ServiceKindRefusal.
func TCGTenantRefusal(ctx context.Context, op, spiffeTrustDomain, tenant string) error {
	a := &xkmsCAServicer{spiffeTrustDomain: spiffeTrustDomain}
	if _, err := a.resolveTenant(ctx, op, tenant); err != nil {
		return nil
	}
	if _, err := a.tcgTenant(ctx, op, tenant); errors.Is(err, ErrXKMSCATCGTenantUnsupported) {
		return err
	}
	return nil
}

// BareKeyRefusal returns the refusal the servicer answers an EK or AK request
// with before it calls the CA: TCGTenantRefusal's, or, in the system tenant
// and for a public key that parses, an XKMSCATCGEvidenceRequiredError. Every
// other outcome returns nil, so the caller hands the request on. The CA is
// not called.
func BareKeyRefusal(ctx context.Context, op, spiffeTrustDomain, tenant string, pubDER []byte) error {
	if err := TCGTenantRefusal(ctx, op, spiffeTrustDomain, tenant); err != nil {
		return err
	}
	a := &xkmsCAServicer{spiffeTrustDomain: spiffeTrustDomain}
	if _, err := a.tcgTenant(ctx, op, tenant); err != nil {
		return nil
	}
	var evidence *XKMSCATCGEvidenceRequiredError
	if err := bareKeyRefusal(op, pubDER); errors.As(err, &evidence) {
		return err
	}
	return nil
}

// XKMSCATCGEvidenceRequiredError refuses a direct EK or AK certificate
// request. The go-xkms wire request carries only a public key: no manufacturer
// EK chain and no credential-activation or certify proof, so nothing shows the
// key lives in a TPM. Device enrollment (EnrollDevice, SignTCGCSR) carries a
// TCG-CSR-IDEVID instead and stays available. It is the error
// CertificateService.IssueDeviceIdentity refuses EK and AK requests with, so
// every route refuses them alike.
type XKMSCATCGEvidenceRequiredError = service.DeviceIdentityEvidenceRequiredError

// refuseBareKey checks an EK or AK request like every TCG verb and then
// refuses it: see XKMSCATCGEvidenceRequiredError.
func (a *xkmsCAServicer) refuseBareKey(ctx context.Context, op, commonName, organization, tenant string, pubDER []byte) error {
	if _, _, err := a.tcgRequest(ctx, op, commonName, organization, tenant); err != nil {
		return err
	}
	return bareKeyRefusal(op, pubDER)
}

// bareKeyRefusal checks the public key of an EK or AK request and refuses
// the request: see XKMSCATCGEvidenceRequiredError.
func bareKeyRefusal(op string, pubDER []byte) error {
	if len(pubDER) == 0 {
		return ErrXKMSCAMissingPublicKey
	}
	if _, err := x509.ParsePKIXPublicKey(pubDER); err != nil {
		return &XKMSCAOperationError{Op: op, Err: err}
	}
	return &XKMSCATCGEvidenceRequiredError{Op: op}
}

// AuditBareKeyRefusal records the refusal of an EK or AK request, the
// evidence refusal or the refusal of a tenant other than the system tenant,
// through service.AuditDeviceIdentityRefusal: the event names the calling
// principal, the identity flavor ("ek" or "ak"), the requested common name
// and the requested tenant binding. Any other outcome, a validation error
// included, records nothing. Every route that refuses an EK or AK request,
// this servicer and the REST pre-check, records it here.
func AuditBareKeyRefusal(ctx context.Context, source service.AuditLoggerSource, identityType, commonName, tenant string, refusal error) {
	if refusal == nil || source == nil {
		return
	}
	var evidence *XKMSCATCGEvidenceRequiredError
	if !errors.As(refusal, &evidence) && !errors.Is(refusal, ErrXKMSCATCGTenantUnsupported) {
		return
	}
	service.AuditDeviceIdentityRefusal(ctx, source, service.DeviceIdentityRefusal{
		Type:            identityType,
		Subject:         commonName,
		RequestedTenant: tenant,
		Cause:           refusal,
	})
}

// IssueEKCertificate validates the request and refuses it: a bare EK public
// key is no evidence of a TPM. The CA is not called. The refusal is audited.
func (a *xkmsCAServicer) IssueEKCertificate(ctx context.Context, req *xkmstransport.IssueEKCertificateRequest) (*xkmstransport.IssueEKCertificateResponse, error) {
	if req == nil {
		return nil, ErrXKMSCANilRequest
	}
	err := a.refuseBareKey(ctx, "issue ek certificate", req.CommonName, req.Organization, req.TenantID, req.EKPublicKey)
	AuditBareKeyRefusal(ctx, a.audit, service.DeviceIdentityTypeEK, req.CommonName, req.TenantID, err)
	return nil, err
}

// IssueAKCertificate validates the request and refuses it: a bare AK public
// key is no evidence of a TPM. The CA is not called. The refusal is audited.
func (a *xkmsCAServicer) IssueAKCertificate(ctx context.Context, req *xkmstransport.IssueAKCertificateRequest) (*xkmstransport.IssueAKCertificateResponse, error) {
	if req == nil {
		return nil, ErrXKMSCANilRequest
	}
	err := a.refuseBareKey(ctx, "issue ak certificate", req.CommonName, req.Organization, req.TenantID, req.PublicKey)
	AuditBareKeyRefusal(ctx, a.audit, service.DeviceIdentityTypeAK, req.CommonName, req.TenantID, err)
	return nil, err
}

// SignTCGCSR signs a packed TCG-CSR-IDEVID and returns the IAK and IDevID
// certificates.
func (a *xkmsCAServicer) SignTCGCSR(ctx context.Context, req *xkmstransport.SignTCGCSRRequest) (*xkmstransport.SignTCGCSRResponse, error) {
	if req == nil {
		return nil, ErrXKMSCANilRequest
	}
	tcg, certReq, err := a.tcgRequest(ctx, "sign tcg csr", req.CommonName, req.Organization, req.TenantID)
	if err != nil {
		return nil, err
	}
	if len(req.TCGCSR) == 0 {
		return nil, ErrXKMSCAMissingTCGCSR
	}
	csr, err := xkmssdk.UnmarshalIDevIDCSR(req.TCGCSR)
	if err != nil {
		return nil, &XKMSCAOperationError{Op: "sign tcg csr", Err: err}
	}
	iak, idevid, err := tcg.SignTCGCSRIDevID(ctx, csr, certReq)
	if err != nil {
		return nil, &XKMSCAOperationError{Op: "sign tcg csr", Err: err}
	}
	return &xkmstransport.SignTCGCSRResponse{IAKCertDER: iak, IDevIDCertDER: idevid}, nil
}

// EnrollDevice runs TCG device enrollment for a packed TCG-CSR-IDEVID and
// returns the certificates with the credential-activation challenge.
func (a *xkmsCAServicer) EnrollDevice(ctx context.Context, req *xkmstransport.EnrollDeviceRequest) (*xkmstransport.EnrollDeviceResponse, error) {
	if req == nil {
		return nil, ErrXKMSCANilRequest
	}
	tcg, certReq, err := a.tcgRequest(ctx, "enroll device", req.CommonName, req.Organization, req.TenantID)
	if err != nil {
		return nil, err
	}
	if len(req.PackedCSR) == 0 {
		return nil, ErrXKMSCAMissingTCGCSR
	}
	res, err := tcg.EnrollDevice(ctx, req.PackedCSR, certReq)
	if err != nil {
		return nil, &XKMSCAOperationError{Op: "enroll device", Err: err}
	}
	if res == nil {
		return nil, &XKMSCAOperationError{Op: "enroll device", Err: errors.New("ca returned nil enrollment")}
	}
	return &xkmstransport.EnrollDeviceResponse{
		IAKCertDER: res.IAKCertDER, IDevIDCertDER: res.IDevIDCertDER,
		CredentialBlob: res.CredentialBlob, EncryptedSecret: res.EncryptedSecret, PlainSecret: res.PlainSecret,
	}, nil
}
