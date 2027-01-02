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

package grpc

import (
	"context"
	"errors"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// trustedCAServer serves the generated TrustedCAService on its own type: its
// verbs share names with the CertificateService handlers on *Server. Every
// verb delegates to service.TrustedCA(), the go-xkms CA adapter the REST
// /api/v1/xkms/ca/* routes and the MCP xkms.ca.* tools serve (#1330).
type trustedCAServer struct {
	service service.QuicBaaS
}

var _ pb.TrustedCAServiceServer = (*trustedCAServer)(nil)

// RegisterTrustedCAServiceServer registers the TrustedCAService handlers with
// a gRPC server, the gRPC (and Unix) side of Security().TrustedCA().
func RegisterTrustedCAServiceServer(server *grpc.Server, srv *Server) {
	pb.RegisterTrustedCAServiceServer(server, NewTrustedCAServer(srv))
}

// NewTrustedCAServer returns the TrustedCAService handlers over srv's service
// facade, for a registrar that binds them itself (the quicbaas module).
func NewTrustedCAServer(srv *Server) pb.TrustedCAServiceServer {
	return &trustedCAServer{service: srv.service}
}

// trustedCAService returns the wired go-xkms CA or the gRPC error to answer.
func (s *trustedCAServer) trustedCAService(reqNil bool) (service.TrustedCAService, error) {
	if reqNil {
		return nil, status.Error(codes.InvalidArgument, "request is nil")
	}
	ca := s.service.TrustedCA()
	if ca == nil {
		return nil, status.Error(codes.Unimplemented, "trusted ca not available")
	}
	return ca, nil
}

// trustedCAError converts a CA error to its gRPC status. The CA adapter's
// refusals class themselves (ErrorCode) and are no QBError, which toProtoError
// would answer as Internal.
func trustedCAError(err error) error {
	var coded interface{ ErrorCode() qberrors.ErrorCode }
	if errors.As(err, &coded) {
		return status.Error(errorCodeToGRPCCode(coded.ErrorCode()), err.Error())
	}
	return toProtoError(err)
}

// GetCABundle returns the CA certificate chain.
func (s *trustedCAServer) GetCABundle(ctx context.Context, req *pb.TrustedCAGetCABundleRequest) (*pb.TrustedCAGetCABundleResponse, error) {
	ca, err := s.trustedCAService(req == nil)
	if err != nil {
		return nil, err
	}
	resp, err := ca.GetCABundle(ctx, &xkmstransport.GetCABundleRequest{
		StoreType: req.StoreType, Algorithm: req.Algorithm, TenantID: req.TenantId,
	})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCAGetCABundleResponse{
		BundlePem: resp.BundlePEM, Certificates: resp.Certificates, ContentType: resp.ContentType,
	}, nil
}

// GetCACertificate returns the issuing CA certificate.
func (s *trustedCAServer) GetCACertificate(ctx context.Context, req *pb.TrustedCAGetCACertificateRequest) (*pb.TrustedCAGetCACertificateResponse, error) {
	ca, err := s.trustedCAService(req == nil)
	if err != nil {
		return nil, err
	}
	resp, err := ca.GetCACertificate(ctx, &xkmstransport.GetCACertificateRequest{
		Identity: req.Identity, TenantID: req.TenantId,
	})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCAGetCACertificateResponse{
		CertificatePem: resp.CertificatePEM, Subject: resp.Subject, Issuer: resp.Issuer,
		SerialNumber: resp.SerialNumber, NotBefore: resp.NotBefore, NotAfter: resp.NotAfter, IsCa: resp.IsCA,
	}, nil
}

// SignCSR signs a PKCS#10 certificate signing request.
func (s *trustedCAServer) SignCSR(ctx context.Context, req *pb.TrustedCASignCSRRequest) (*pb.TrustedCASignCSRResponse, error) {
	ca, err := s.trustedCAService(req == nil)
	if err != nil {
		return nil, err
	}
	resp, err := ca.SignCSR(ctx, &xkmstransport.SignCSRRequest{
		CSRPEM: req.CsrPem, Profile: req.Profile, ValidityDays: int(req.ValidityDays), TenantID: req.TenantId,
		AttestationFormat: req.AttestationFormat, AttestationChain: req.AttestationChain,
		AttestationData: req.AttestationData, AttestationSig: req.AttestationSig, AttestationNonce: req.AttestationNonce,
	})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCASignCSRResponse{
		CertificatePem: resp.CertificatePEM, ChainPem: resp.ChainPEM, SerialNumber: resp.SerialNumber,
	}, nil
}

// IssueCertificate generates a key pair in the CA keystore and issues a
// certificate for it.
func (s *trustedCAServer) IssueCertificate(ctx context.Context, req *pb.TrustedCAIssueCertificateRequest) (*pb.TrustedCAIssueCertificateResponse, error) {
	ca, err := s.trustedCAService(req == nil)
	if err != nil {
		return nil, err
	}
	resp, err := ca.IssueCertificate(ctx, &xkmstransport.IssueCertificateRequest{
		Profile: req.Profile, CommonName: req.CommonName, Organization: req.Organization, SANs: req.Sans,
		ValidityDays: int(req.ValidityDays), Algorithm: req.Algorithm, TenantID: req.TenantId,
	})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCAIssueCertificateResponse{
		CertificatePem: resp.CertificatePEM, ChainPem: resp.ChainPEM,
		PrivateKeyPem: resp.PrivateKeyPEM, SerialNumber: resp.SerialNumber,
	}, nil
}

// RevokeCertificate revokes a certificate by serial number.
func (s *trustedCAServer) RevokeCertificate(ctx context.Context, req *pb.TrustedCARevokeCertificateRequest) (*pb.TrustedCARevokeCertificateResponse, error) {
	ca, err := s.trustedCAService(req == nil)
	if err != nil {
		return nil, err
	}
	resp, err := ca.RevokeCertificate(ctx, &xkmstransport.RevokeCertificateRequest{
		SerialNumber: req.SerialNumber, Reason: int(req.Reason), TenantID: req.TenantId,
	})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCARevokeCertificateResponse{Success: resp.Success, Message: resp.Message}, nil
}

// GenerateCRL produces a signed CRL of the revoked certificates.
func (s *trustedCAServer) GenerateCRL(ctx context.Context, req *pb.TrustedCAGenerateCRLRequest) (*pb.TrustedCAGenerateCRLResponse, error) {
	ca, err := s.trustedCAService(req == nil)
	if err != nil {
		return nil, err
	}
	resp, err := ca.GenerateCRL(ctx, &xkmstransport.GenerateCRLRequest{TenantID: req.TenantId})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCAGenerateCRLResponse{CrlPem: resp.CRLPEM}, nil
}

// IsRevoked reports whether a serial number is revoked.
func (s *trustedCAServer) IsRevoked(ctx context.Context, req *pb.TrustedCAIsRevokedRequest) (*pb.TrustedCAIsRevokedResponse, error) {
	ca, err := s.trustedCAService(req == nil)
	if err != nil {
		return nil, err
	}
	resp, err := ca.IsRevoked(ctx, &xkmstransport.IsRevokedRequest{
		SerialNumber: req.SerialNumber, TenantID: req.TenantId,
	})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCAIsRevokedResponse{Revoked: resp.Revoked, Reason: int32(resp.Reason), Message: resp.Message}, nil
}

// trustedTCGCA returns the wired CA's TCG CA or the gRPC error to answer.
func (s *trustedCAServer) trustedTCGCA(reqNil bool) (xkmstransport.TCGCAService, error) {
	ca, err := s.trustedCAService(reqNil)
	if err != nil {
		return nil, err
	}
	tcg, ok := ca.(xkmstransport.TCGCAService)
	if !ok || tcg == nil {
		return nil, status.Error(codes.Unimplemented, "tcg ca not available")
	}
	return tcg, nil
}

// IssueEKCertificate issues a TPM Endorsement Key certificate.
func (s *trustedCAServer) IssueEKCertificate(ctx context.Context, req *pb.TrustedCAIssueEKCertificateRequest) (*pb.TrustedCAIssueEKCertificateResponse, error) {
	tcg, err := s.trustedTCGCA(req == nil)
	if err != nil {
		return nil, err
	}
	resp, err := tcg.IssueEKCertificate(ctx, &xkmstransport.IssueEKCertificateRequest{
		CommonName: req.CommonName, Organization: req.Organization, EKPublicKey: req.EkPublicKey, TenantID: req.TenantId,
	})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCAIssueEKCertificateResponse{
		CertificateDer: resp.CertificateDER, CertificatePem: resp.CertificatePEM, SerialNumber: resp.SerialNumber,
	}, nil
}

// IssueAKCertificate issues a TPM Attestation Key certificate.
func (s *trustedCAServer) IssueAKCertificate(ctx context.Context, req *pb.TrustedCAIssueAKCertificateRequest) (*pb.TrustedCAIssueAKCertificateResponse, error) {
	tcg, err := s.trustedTCGCA(req == nil)
	if err != nil {
		return nil, err
	}
	resp, err := tcg.IssueAKCertificate(ctx, &xkmstransport.IssueAKCertificateRequest{
		CommonName: req.CommonName, Organization: req.Organization, PublicKey: req.PublicKey, TenantID: req.TenantId,
	})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCAIssueAKCertificateResponse{
		CertificateDer: resp.CertificateDER, CertificatePem: resp.CertificatePEM, SerialNumber: resp.SerialNumber,
	}, nil
}

// SignTCGCSR signs a TCG-CSR-IDEVID and returns the IAK and IDevID certificates.
func (s *trustedCAServer) SignTCGCSR(ctx context.Context, req *pb.TrustedCASignTCGCSRRequest) (*pb.TrustedCASignTCGCSRResponse, error) {
	tcg, err := s.trustedTCGCA(req == nil)
	if err != nil {
		return nil, err
	}
	resp, err := tcg.SignTCGCSR(ctx, &xkmstransport.SignTCGCSRRequest{
		CommonName: req.CommonName, Organization: req.Organization, TCGCSR: req.TcgCsr, TenantID: req.TenantId,
	})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCASignTCGCSRResponse{IakCertDer: resp.IAKCertDER, IdevidCertDer: resp.IDevIDCertDER}, nil
}

// EnrollDevice enrolls a TPM device from a packed CSR.
func (s *trustedCAServer) EnrollDevice(ctx context.Context, req *pb.TrustedCAEnrollDeviceRequest) (*pb.TrustedCAEnrollDeviceResponse, error) {
	tcg, err := s.trustedTCGCA(req == nil)
	if err != nil {
		return nil, err
	}
	resp, err := tcg.EnrollDevice(ctx, &xkmstransport.EnrollDeviceRequest{
		CommonName: req.CommonName, Organization: req.Organization, PackedCSR: req.PackedCsr, TenantID: req.TenantId,
	})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCAEnrollDeviceResponse{
		IakCertDer: resp.IAKCertDER, IdevidCertDer: resp.IDevIDCertDER,
		CredentialBlob: resp.CredentialBlob, EncryptedSecret: resp.EncryptedSecret, PlainSecret: resp.PlainSecret,
	}, nil
}

// IssueDeviceIdentity issues an IDevID certificate, and the certificate of the
// IAK its TCG-CSR names, through the CertificateService facade that serves the
// verb on every other transport: it binds the tenant and refuses any but the
// system tenant. An EK or AK is refused before the facade is reached, as
// IssueEKCertificate and IssueAKCertificate refuse it.
// auditSource is the audit log source of the service facade, or nil when the
// facade yields none.
func (s *trustedCAServer) auditSource() service.AuditLoggerSource {
	if source, ok := s.service.(service.AuditLoggerSource); ok {
		return source
	}
	return nil
}

func (s *trustedCAServer) IssueDeviceIdentity(ctx context.Context, req *pb.TrustedCAIssueDeviceIdentityRequest) (*pb.TrustedCAIssueDeviceIdentityResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is nil")
	}
	if req.Type == service.DeviceIdentityTypeEK || req.Type == service.DeviceIdentityTypeAK {
		// The request has no field for the key, so the certificate service
		// is not called: it could only answer for the missing key. The
		// refusal is audited here, once, as every other route audits it.
		refusal := &xkmsca.XKMSCATCGEvidenceRequiredError{Op: "issue " + req.Type + " certificate"}
		xkmsca.AuditBareKeyRefusal(ctx, s.auditSource(), req.Type, req.DeviceId, req.TenantId, refusal)
		return nil, trustedCAError(refusal)
	}
	certs := s.service.Certificate()
	if certs == nil {
		return nil, status.Error(codes.Unimplemented, "certificate service not available")
	}
	resp, err := certs.IssueDeviceIdentity(ctx, &service.IssueDeviceIdentityRequest{
		Type:           req.Type,
		DeviceID:       req.DeviceId,
		CSRPEM:         req.CsrPem,
		QualifyingData: req.QualifyingData,
		ValidityDays:   int(req.ValidityDays),
		TenantID:       req.TenantId,
	})
	if err != nil {
		return nil, trustedCAError(err)
	}
	return &pb.TrustedCAIssueDeviceIdentityResponse{
		CertificatePem:    resp.CertificatePEM,
		IakCertificatePem: resp.IAKCertificatePEM,
		ChainPem:          resp.ChainPEM,
		SerialNumber:      resp.SerialNumber,
		NotBefore:         timestamppb.New(resp.NotBefore),
		NotAfter:          timestamppb.New(resp.NotAfter),
	}, nil
}
