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

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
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
	tenantID, err := a.resolveTenant(ctx, op, tenant)
	if err != nil {
		// An unbound caller is no system tenant either: refuse it as one.
		var missing *tenantctx.MissingTenantError
		if errors.As(err, &missing) {
			return nil, nil, fmt.Errorf("%w: %w", ErrXKMSCATCGTenantUnsupported, err)
		}
		return nil, nil, err
	}
	// The pinned go-xkms TCG issuers record no issuing tenant on EK, AK,
	// TCG-CSR or IDevID certificates, so BindToIssuingTenant would refuse
	// the issuing tenant's own revocation. Until go-xkms #1764 is pinned only
	// the system tenant may issue them, as CertificateService.IssueDeviceIdentity
	// already requires.
	if !tenantctx.IsSystem(tenantID) {
		return nil, nil, ErrXKMSCATCGTenantUnsupported
	}
	return tcg, &xkmssdk.TrustedCACertificateRequest{
		Subject:  xkmssdk.TrustedCASubject{CommonName: commonName, Organization: organization},
		TenantID: tenantID,
	}, nil
}

// XKMSCATCGEvidenceRequiredError refuses a direct EK or AK certificate
// request. The go-xkms wire request carries only a public key: no manufacturer
// EK chain and no credential-activation or certify proof, so nothing shows the
// key lives in a TPM. Device enrollment (EnrollDevice, SignTCGCSR) carries a
// TCG-CSR-IDEVID instead and stays available.
type XKMSCATCGEvidenceRequiredError struct {
	// Op is the short operation label ("issue ek certificate", ...).
	Op string
}

// Error implements error.
func (e *XKMSCATCGEvidenceRequiredError) Error() string {
	return "xkms ca: " + e.Op + ": unavailable: the request carries no evidence that the key is held by a TPM; use device enrollment"
}

// ErrorCode classifies the refusal as unimplemented: no caller can satisfy it.
func (e *XKMSCATCGEvidenceRequiredError) ErrorCode() qberrors.ErrorCode {
	return qberrors.ErrUnimplemented
}

// refuseBareKey checks an EK or AK request like every TCG verb and then
// refuses it: see XKMSCATCGEvidenceRequiredError.
func (a *xkmsCAServicer) refuseBareKey(ctx context.Context, op, commonName, organization, tenant string, pubDER []byte) error {
	if _, _, err := a.tcgRequest(ctx, op, commonName, organization, tenant); err != nil {
		return err
	}
	if len(pubDER) == 0 {
		return ErrXKMSCAMissingPublicKey
	}
	if _, err := x509.ParsePKIXPublicKey(pubDER); err != nil {
		return &XKMSCAOperationError{Op: op, Err: err}
	}
	return &XKMSCATCGEvidenceRequiredError{Op: op}
}

// IssueEKCertificate validates the request and refuses it: a bare EK public
// key is no evidence of a TPM. The CA is not called.
func (a *xkmsCAServicer) IssueEKCertificate(ctx context.Context, req *xkmstransport.IssueEKCertificateRequest) (*xkmstransport.IssueEKCertificateResponse, error) {
	if req == nil {
		return nil, ErrXKMSCANilRequest
	}
	return nil, a.refuseBareKey(ctx, "issue ek certificate", req.CommonName, req.Organization, req.TenantID, req.EKPublicKey)
}

// IssueAKCertificate validates the request and refuses it: a bare AK public
// key is no evidence of a TPM. The CA is not called.
func (a *xkmsCAServicer) IssueAKCertificate(ctx context.Context, req *xkmstransport.IssueAKCertificateRequest) (*xkmstransport.IssueAKCertificateResponse, error) {
	if req == nil {
		return nil, ErrXKMSCANilRequest
	}
	return nil, a.refuseBareKey(ctx, "issue ak certificate", req.CommonName, req.Organization, req.TenantID, req.PublicKey)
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
