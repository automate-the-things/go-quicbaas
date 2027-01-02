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

// certificate_extensions.go implements the three higher-level certificate
// verbs the SDK surfaces through Security().CertificateExt(): CrossSign,
// Chain and IssueDeviceIdentity.
//
// The service layer owns validation, tenant scoping and error typing; every
// cryptographic operation is delegated to go-xkms through the narrow
// CertificateExtensionsCA capability, which the pkg/server caServiceAdapter
// satisfies by composing the xkms TrustedCA / TCGCA it already wraps. No
// certificate is built here.

package service

import (
	"context"
	stderrors "errors"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// CA capability
// =============================================================================

// CertificateExtensionsCA is the narrow capability the certificate-extension
// verbs need from the composed Certificate Authority. The pkg/server
// caServiceAdapter implements it over the xkms TrustedCA / TCGCA it already
// wraps; CertificateService type-asserts its underlying caService to this
// interface and fails closed with ErrCertExtNotSupported when the assertion
// does not hold.
//
// Keeping the capability narrow (and primitive-typed) means the service layer
// never imports xkms certificate types, while the adapter side carries the
// compile-time assertions that pin these signatures to the upstream
// ca.TrustedCA / ca.TCGCA method sets.
type CertificateExtensionsCA interface {
	// CrossSignRoot re-certifies the subject and public key of a foreign root
	// certificate under the local CA and returns the PEM-encoded cross-signed
	// certificate.
	CrossSignRoot(ctx context.Context, foreignRootPEM []byte) ([]byte, error)

	// IssuerChainPEM resolves the issuer chain for certPEM, walking the
	// Authority Information Access extension, and returns the chain ordered
	// issuer-first and root-last. The leaf itself is not included.
	IssuerChainPEM(ctx context.Context, certPEM []byte) ([][]byte, error)

	// IssueDeviceIdentityCert issues a TCG device identity certificate
	// (EK, AK or IDevID) as selected by req.Type.
	IssueDeviceIdentityCert(ctx context.Context, req *DeviceIdentityIssuance) (*IssuedDeviceIdentity, error)
}

// =============================================================================
// Capability request/response types
// =============================================================================

// DeviceIdentityIssuance is the transport-neutral device-identity issuance
// request handed to CertificateExtensionsCA. It mirrors the SDK's
// DeviceIdentityRequest after validation and tenant resolution.
type DeviceIdentityIssuance struct {
	// Type selects the identity flavor: "ek", "ak" or "idevid".
	Type string

	// DeviceID uniquely identifies the device. It becomes the certificate
	// subject Common Name and the TCG PermanentIdentifier extension.
	DeviceID string

	// CSR is the TCG-CSR-IDEVID, either PEM-wrapped or raw packed bytes.
	// Required for the "idevid" flavor and ignored otherwise.
	CSR []byte

	// EKPub is the Endorsement Key public key, PEM- or DER-encoded PKIX.
	// Required for the "ek" flavor.
	EKPub []byte

	// AKPub is the Attestation Key public key, PEM- or DER-encoded PKIX.
	// Required for the "ak" flavor.
	AKPub []byte

	// QualifyingData is empty today: the service refuses a request that
	// carries it (ErrCertExtQualifyingDataUnsupported).
	QualifyingData []byte

	// ValidityDays overrides the profile default validity period.
	ValidityDays int

	// TenantID scopes the issuance to a specific tenant.
	TenantID string
}

// IssuedDeviceIdentity is the certificate produced by a device-identity
// issuance.
type IssuedDeviceIdentity struct {
	CertificatePEM []byte
	// IAKCertificatePEM is the IAK certificate issued with an IDevID; it
	// is empty for the other identity types.
	IAKCertificatePEM []byte
	ChainPEM          []byte
	SerialNumber      string
	NotBefore         time.Time
	NotAfter          time.Time
}

// =============================================================================
// Service request/response types
// =============================================================================

// CrossSignRequest asks the CA to cross-sign an external root certificate.
type CrossSignRequest struct {
	// ForeignRootPEM is the PEM-encoded external root certificate.
	ForeignRootPEM []byte `json:"foreign_root_pem"`

	// TenantID optionally scopes this operation to a specific tenant.
	TenantID string `json:"tenant_id,omitempty"`
}

// CrossSignResponse carries the cross-signed certificate.
type CrossSignResponse struct {
	// CrossSignedPEM is the PEM-encoded cross-signed certificate.
	CrossSignedPEM []byte `json:"cross_signed_pem"`
}

// CertificateChainRequest asks the CA to resolve a certificate's issuer chain.
type CertificateChainRequest struct {
	// CertificatePEM is the PEM-encoded certificate whose chain is resolved.
	CertificatePEM []byte `json:"certificate_pem"`

	// TenantID optionally scopes this operation to a specific tenant.
	TenantID string `json:"tenant_id,omitempty"`
}

// CertificateChainResponse carries the resolved chain, ordered issuer-first
// and root-last.
type CertificateChainResponse struct {
	// ChainPEM holds one PEM-encoded certificate per chain element.
	ChainPEM [][]byte `json:"chain_pem"`
}

// IssueDeviceIdentityRequest asks the CA to issue a TCG device identity
// certificate. The JSON tags match the SDK wire shape field-for-field so the
// QUIC and embedded transports can round-trip the same bytes.
type IssueDeviceIdentityRequest struct {
	Type           string `json:"type"`
	DeviceID       string `json:"device_id"`
	CSRPEM         []byte `json:"csr_pem,omitempty"`
	EKPub          []byte `json:"ek_pub,omitempty"`
	AKPub          []byte `json:"ak_pub,omitempty"`
	QualifyingData []byte `json:"qualifying_data,omitempty"`
	ValidityDays   int    `json:"validity_days,omitempty"`
	TenantID       string `json:"tenant_id,omitempty"`
}

// IssueDeviceIdentityResponse carries the issued device identity certificate.
type IssueDeviceIdentityResponse struct {
	CertificatePEM []byte `json:"certificate_pem"`
	// IAKCertificatePEM is the IAK certificate issued with an IDevID; it
	// is empty for the other identity types.
	IAKCertificatePEM []byte    `json:"iak_certificate_pem,omitempty"`
	ChainPEM          []byte    `json:"chain_pem"`
	SerialNumber      string    `json:"serial_number"`
	NotBefore         time.Time `json:"not_before"`
	NotAfter          time.Time `json:"not_after"`
}

// =============================================================================
// Device identity types
// =============================================================================

// Device identity flavors accepted by IssueDeviceIdentity. They match the SDK
// DeviceIdentityType constants.
const (
	DeviceIdentityTypeEK     = "ek"
	DeviceIdentityTypeAK     = "ak"
	DeviceIdentityTypeIDevID = "idevid"
)

// deviceIdentityValidators maps each device identity flavor to the validation
// applied to its request, giving O(1) dispatch and a single place where a new
// flavor declares its required inputs.
var deviceIdentityValidators = map[string]func(*IssueDeviceIdentityRequest) error{
	DeviceIdentityTypeEK: func(req *IssueDeviceIdentityRequest) error {
		if len(req.EKPub) == 0 {
			return ErrCertExtMissingEKPub
		}
		return nil
	},
	DeviceIdentityTypeAK: func(req *IssueDeviceIdentityRequest) error {
		if len(req.AKPub) == 0 {
			return ErrCertExtMissingAKPub
		}
		return nil
	},
	DeviceIdentityTypeIDevID: func(req *IssueDeviceIdentityRequest) error {
		if len(req.CSRPEM) == 0 {
			return ErrCertExtMissingTCGCSR
		}
		return nil
	},
}

// deviceIdentityIssuable names the flavors the service issues today. EK and
// AK are refused until the request carries evidence that the key is held by
// a TPM: see DeviceIdentityEvidenceRequiredError.
var deviceIdentityIssuable = map[string]bool{
	DeviceIdentityTypeIDevID: true,
}

// deviceIdentityRefusedAuditAction is the audit action of a refused device
// identity request.
const deviceIdentityRefusedAuditAction = "certificate.device_identity.refused"

// =============================================================================
// Typed errors
// =============================================================================

// DeviceIdentityEvidenceRequiredError refuses a direct EK or AK certificate
// request. The request carries only a public key: no manufacturer EK chain
// and no credential-activation or certify proof, so nothing shows the key
// lives in a TPM. Device enrollment carries a TCG-CSR-IDEVID instead and
// stays available.
type DeviceIdentityEvidenceRequiredError struct {
	// Op is the short operation label ("issue ek certificate", ...).
	Op string
}

// Error implements error.
func (e *DeviceIdentityEvidenceRequiredError) Error() string {
	return "xkms ca: " + e.Op + ": unavailable: the request carries no evidence that the key is held by a TPM; use device enrollment"
}

// ErrorCode classifies the refusal as unimplemented: no caller can satisfy it.
func (e *DeviceIdentityEvidenceRequiredError) ErrorCode() errors.ErrorCode {
	return errors.ErrUnimplemented
}

var (
	// ErrCertExtNotSupported is returned when the configured CA service does
	// not implement CertificateExtensionsCA. This is the fail-closed path for
	// interface drift: a CA that no longer satisfies the capability must
	// refuse the operation rather than appear to succeed.
	ErrCertExtNotSupported = &errors.QBError{
		Code: errors.ErrUnimplemented,
		Op:   "CertificateService.Extensions",
		Err:  errCertExtNotSupported,
	}

	// ErrCertExtMissingForeignRoot is returned when CrossSign is called
	// without a foreign root certificate.
	ErrCertExtMissingForeignRoot = &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   "CertificateService.CrossSign",
		Err:  errCertExtMissingForeignRoot,
	}

	// ErrCertExtMissingCertificate is returned when Chain is called without a
	// certificate.
	ErrCertExtMissingCertificate = &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   "CertificateService.Chain",
		Err:  errCertExtMissingCertificate,
	}

	// ErrCertExtMissingDeviceID is returned when IssueDeviceIdentity is called
	// without a device identifier.
	ErrCertExtMissingDeviceID = &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   "CertificateService.IssueDeviceIdentity",
		Err:  errCertExtMissingDeviceID,
	}

	// ErrCertExtUnknownIdentityType is returned when IssueDeviceIdentity is
	// called with a device identity flavor outside {ek, ak, idevid}.
	ErrCertExtUnknownIdentityType = &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   "CertificateService.IssueDeviceIdentity",
		Err:  errCertExtUnknownIdentityType,
	}

	// ErrCertExtMissingEKPub is returned when an EK certificate is requested
	// without the endorsement key public key.
	ErrCertExtMissingEKPub = &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   "CertificateService.IssueDeviceIdentity",
		Err:  errCertExtMissingEKPub,
	}

	// ErrCertExtMissingAKPub is returned when an AK certificate is requested
	// without the attestation key public key.
	ErrCertExtMissingAKPub = &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   "CertificateService.IssueDeviceIdentity",
		Err:  errCertExtMissingAKPub,
	}

	// ErrCertExtMissingTCGCSR is returned when an IDevID certificate is
	// requested without a TCG-CSR-IDEVID.
	ErrCertExtMissingTCGCSR = &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   "CertificateService.IssueDeviceIdentity",
		Err:  errCertExtMissingTCGCSR,
	}

	// ErrCertExtQualifyingDataUnsupported is returned when a device identity
	// request carries qualifying data. No certificate the CA issues is bound
	// to it, so it is refused instead of dropped.
	ErrCertExtQualifyingDataUnsupported = &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   "CertificateService.IssueDeviceIdentity",
		Err:  errCertExtQualifyingDataUnsupported,
	}

	// ErrCertExtDeviceIdentityTenantUnsupported is returned when a caller
	// outside the system tenant asks for a device identity certificate.
	// go-xkms records no issuing tenant on EK, AK or IDevID certificates, so
	// the tenant could never revoke one. The refusal lifts once go-xkms
	// #1764 is pinned.
	ErrCertExtDeviceIdentityTenantUnsupported = &errors.QBError{
		Code: errors.ErrUnimplemented,
		Op:   "CertificateService.IssueDeviceIdentity",
		Err:  errCertExtDeviceIdentityTenantUnsupported,
	}
)

var (
	errCertExtNotSupported = stderrors.New(
		"CA service does not implement the certificate extension capability")
	errCertExtMissingForeignRoot  = stderrors.New("foreign root PEM is required")
	errCertExtMissingCertificate  = stderrors.New("certificate PEM is required")
	errCertExtMissingDeviceID     = stderrors.New("device ID is required")
	errCertExtUnknownIdentityType = stderrors.New(
		"device identity type must be one of: ek, ak, idevid")
	errCertExtMissingEKPub  = stderrors.New("EK public key is required for EK certificates")
	errCertExtMissingAKPub  = stderrors.New("AK public key is required for AK certificates")
	errCertExtMissingTCGCSR = stderrors.New("TCG-CSR-IDEVID is required for IDevID certificates")

	errCertExtQualifyingDataUnsupported = stderrors.New(
		"qualifying_data is not supported: no certificate is bound to it")

	errCertExtDeviceIdentityTenantUnsupported = stderrors.New(
		"device identity certificates are issued to the system tenant only")
)

// =============================================================================
// CertificateService implementation
// =============================================================================

// extensionsCA resolves the certificate-extension capability from the
// configured CA service, returning ErrCertExtNotSupported when the backing
// adapter does not implement it.
func (s *certificateService) extensionsCA() (CertificateExtensionsCA, error) {
	ca, ok := s.caService.(CertificateExtensionsCA)
	if !ok {
		return nil, ErrCertExtNotSupported
	}
	return ca, nil
}

// CrossSign cross-signs an external root certificate with the local CA and
// returns the PEM-encoded cross-signed certificate.
func (s *certificateService) CrossSign(ctx context.Context, req *CrossSignRequest) (*CrossSignResponse, error) {
	if req == nil {
		return nil, ErrCertNilRequest
	}
	if len(req.ForeignRootPEM) == 0 {
		return nil, ErrCertExtMissingForeignRoot
	}
	if _, err := prepareTenantContext(ctx); err != nil {
		return nil, err
	}

	ca, err := s.extensionsCA()
	if err != nil {
		return nil, err
	}

	crossSignedPEM, err := ca.CrossSignRoot(ctx, req.ForeignRootPEM)
	if err != nil {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "CertificateService.CrossSign",
			Err:  err,
		}
	}
	return &CrossSignResponse{CrossSignedPEM: crossSignedPEM}, nil
}

// Chain resolves the issuer chain for the supplied certificate, walking the
// Authority Information Access extension. The chain is ordered issuer-first
// and root-last and excludes the leaf.
func (s *certificateService) Chain(ctx context.Context, req *CertificateChainRequest) (*CertificateChainResponse, error) {
	if req == nil {
		return nil, ErrCertNilRequest
	}
	if len(req.CertificatePEM) == 0 {
		return nil, ErrCertExtMissingCertificate
	}
	if _, err := prepareTenantContext(ctx); err != nil {
		return nil, err
	}

	ca, err := s.extensionsCA()
	if err != nil {
		return nil, err
	}

	chain, err := ca.IssuerChainPEM(ctx, req.CertificatePEM)
	if err != nil {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "CertificateService.Chain",
			Err:  err,
		}
	}
	return &CertificateChainResponse{ChainPEM: chain}, nil
}

// IssueDeviceIdentity issues an IDevID certificate for the requested device.
// An EK or AK request is validated and refused with
// DeviceIdentityEvidenceRequiredError, and the refusal is audited: a bare
// public key is no evidence that the key is held by a TPM.
func (s *certificateService) IssueDeviceIdentity(ctx context.Context, req *IssueDeviceIdentityRequest) (*IssueDeviceIdentityResponse, error) {
	if req == nil {
		return nil, ErrCertNilRequest
	}
	if req.DeviceID == "" {
		return nil, ErrCertExtMissingDeviceID
	}
	validate, known := deviceIdentityValidators[req.Type]
	if !known {
		return nil, ErrCertExtUnknownIdentityType
	}
	if err := validate(req); err != nil {
		return nil, err
	}
	refuse := !deviceIdentityIssuable[req.Type]

	// A device identity is issued in the caller's own tenant only. A request
	// naming another tenant is refused, the system tenant included: go-qrdb
	// v0.28 lets no caller mint another tenant's certificates.
	target, err := tenantctx.Target(ctx, "CertificateService.IssueDeviceIdentity", req.TenantID)
	if err != nil {
		return nil, err
	}
	// Until go-xkms records the issuing tenant on device identity
	// certificates (go-xkms #1764), a tenant could not revoke one issued to
	// it, so only the system tenant may issue them.
	// An EK or AK request refused here is audited as the evidence refusal
	// below is: the tenant refusal is a refusal of the same request.
	if !tenantctx.IsSystem(target) {
		if refuse {
			s.auditDeviceIdentityRefusal(ctx, req, target, ErrCertExtDeviceIdentityTenantUnsupported)
		}
		return nil, ErrCertExtDeviceIdentityTenantUnsupported
	}
	// An EK or AK request carries a bare public key: nothing shows the key
	// lives in a TPM, so it is refused on every transport until the evidence
	// flow exists. The refusal is audited.
	if refuse {
		refusal := &errors.QBError{
			Code: errors.ErrUnimplemented,
			Op:   "CertificateService.IssueDeviceIdentity",
			Err:  &DeviceIdentityEvidenceRequiredError{Op: "issue " + req.Type + " certificate"},
		}
		s.auditDeviceIdentityRefusal(ctx, req, target, refusal)
		return nil, refusal
	}
	if len(req.QualifyingData) > 0 {
		return nil, ErrCertExtQualifyingDataUnsupported
	}

	ca, err := s.extensionsCA()
	if err != nil {
		return nil, err
	}

	issued, err := ca.IssueDeviceIdentityCert(ctx, &DeviceIdentityIssuance{
		Type:           req.Type,
		DeviceID:       req.DeviceID,
		CSR:            req.CSRPEM,
		EKPub:          req.EKPub,
		AKPub:          req.AKPub,
		QualifyingData: req.QualifyingData,
		ValidityDays:   req.ValidityDays,
		// The CA stamps this tenant into the certificate and refuses none,
		// so the literal system tenant is named, not the services' ""
		// platform scope prepareTenantContext maps it to.
		TenantID: target,
	})
	if err != nil {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "CertificateService.IssueDeviceIdentity",
			Err:  err,
		}
	}
	if issued == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "CertificateService.IssueDeviceIdentity",
			Err:  errCertExtNotSupported,
		}
	}

	return &IssueDeviceIdentityResponse{
		CertificatePEM:    issued.CertificatePEM,
		IAKCertificatePEM: issued.IAKCertificatePEM,
		ChainPEM:          issued.ChainPEM,
		SerialNumber:      issued.SerialNumber,
		NotBefore:         issued.NotBefore,
		NotAfter:          issued.NotAfter,
	}, nil
}

// auditDeviceIdentityRefusal records a refused device identity request
// against the principal that made it, through AuditDeviceIdentityRefusal.
func (s *certificateService) auditDeviceIdentityRefusal(ctx context.Context, req *IssueDeviceIdentityRequest, tenantID string, cause error) {
	AuditDeviceIdentityRefusal(ctx, s.audit, DeviceIdentityRefusal{
		Type:            req.Type,
		Subject:         req.DeviceID,
		TenantID:        tenantID,
		RequestedTenant: req.TenantID,
		Cause:           cause,
	})
}

// DeviceIdentityRefusal describes a refused EK, AK or IDevID request for
// AuditDeviceIdentityRefusal.
type DeviceIdentityRefusal struct {
	// Type is the requested identity flavor (ek, ak, idevid).
	Type string
	// Subject names the device: its device ID or certificate common name.
	Subject string
	// TenantID is the tenant the event is recorded in. Empty records the
	// caller's tenant, when the context carries one.
	TenantID string
	// RequestedTenant is the tenant binding the request named; empty asks
	// for the caller's own tenant.
	RequestedTenant string
	// Cause is the refusal the caller sees.
	Cause error
}

// AuditDeviceIdentityRefusal records a refused device identity request
// against the principal that made it, with the binding the request named.
// Every route that refuses an EK or AK certificate (the certificate service
// and the trusted CA adapter alike) records it here. It is best effort: the
// refusal stands whether or not source yields an audit log.
func AuditDeviceIdentityRefusal(ctx context.Context, source AuditLoggerSource, refusal DeviceIdentityRefusal) {
	if source == nil || refusal.Cause == nil {
		return
	}
	logger, err := source.GetAuditLogger(ctx)
	if err != nil || logger == nil {
		return
	}
	tenantID := refusal.TenantID
	if tenantID == "" {
		if caller, err := tenantctx.FromContext(ctx, "audit.device_identity.refused"); err == nil {
			tenantID = caller
		}
	}
	event := &iam.AuditEvent{
		ID:        uuid.New().String(),
		Timestamp: time.Now().UTC(),
		TenantID:  tenantID,
		EventType: iam.AuditEventAppEvent,
		Category:  iam.AuditCategorySecurity,
		Action:    deviceIdentityRefusedAuditAction,
		Outcome:   iam.AuditOutcomeDenied,
		Resource:  &iam.AuditResource{Type: "device_identity", ID: refusal.Subject, Name: refusal.Type},
		Details: map[string]interface{}{
			"type":             refusal.Type,
			"requested_tenant": refusal.RequestedTenant,
			"error":            refusal.Cause.Error(),
		},
	}
	if subject, ok := auth.SubjectFromContext(ctx); ok {
		event.Actor = &iam.AuditActor{Username: subject.Username, Roles: subject.Roles}
		if subject.UserID != 0 {
			event.Actor.UserID = strconv.FormatUint(subject.UserID, 10)
		}
		if event.Actor.Username == "" {
			event.Actor.Username = subject.ID
		}
	}
	logger.LogAsync(event)
}
