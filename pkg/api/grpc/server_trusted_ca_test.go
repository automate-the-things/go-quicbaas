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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"testing"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// trustedCAFacade answers TrustedCA with the given CA.
type trustedCAFacade struct {
	service.QuicBaaS
	ca service.TrustedCAService
}

func (f *trustedCAFacade) TrustedCA() service.TrustedCAService { return f.ca }

// grpcFakeCA records each go-xkms request and answers fixed responses.
type grpcFakeCA struct{ got interface{} }

func (f *grpcFakeCA) GetCABundle(_ context.Context, r *xkmstransport.GetCABundleRequest) (*xkmstransport.GetCABundleResponse, error) {
	f.got = r
	return &xkmstransport.GetCABundleResponse{BundlePEM: []byte("B"), Certificates: [][]byte{[]byte("D")}, ContentType: "application/x-pem-file"}, nil
}

func (f *grpcFakeCA) GetCACertificate(_ context.Context, r *xkmstransport.GetCACertificateRequest) (*xkmstransport.GetCACertificateResponse, error) {
	f.got = r
	return &xkmstransport.GetCACertificateResponse{CertificatePEM: []byte("C"), IsCA: true, SerialNumber: "01"}, nil
}

func (f *grpcFakeCA) SignCSR(_ context.Context, r *xkmstransport.SignCSRRequest) (*xkmstransport.SignCSRResponse, error) {
	f.got = r
	return &xkmstransport.SignCSRResponse{CertificatePEM: []byte("L"), ChainPEM: []byte("C"), SerialNumber: "0a"}, nil
}

func (f *grpcFakeCA) IssueCertificate(_ context.Context, r *xkmstransport.IssueCertificateRequest) (*xkmstransport.IssueCertificateResponse, error) {
	f.got = r
	return &xkmstransport.IssueCertificateResponse{CertificatePEM: []byte("L"), SerialNumber: "0b"}, nil
}

func (f *grpcFakeCA) RevokeCertificate(_ context.Context, r *xkmstransport.RevokeCertificateRequest) (*xkmstransport.RevokeCertificateResponse, error) {
	f.got = r
	return &xkmstransport.RevokeCertificateResponse{Success: true}, nil
}

func (f *grpcFakeCA) GenerateCRL(_ context.Context, r *xkmstransport.GenerateCRLRequest) (*xkmstransport.GenerateCRLResponse, error) {
	f.got = r
	return &xkmstransport.GenerateCRLResponse{CRLPEM: []byte("CRL")}, nil
}

func (f *grpcFakeCA) IsRevoked(_ context.Context, r *xkmstransport.IsRevokedRequest) (*xkmstransport.IsRevokedResponse, error) {
	f.got = r
	return &xkmstransport.IsRevokedResponse{Revoked: true, Reason: 1}, nil
}

// TestTrustedCAServer_DelegatesToTheWiredCA pins #1330 on the gRPC server:
// each TrustedCAService RPC converts to go-xkms's own request, calls the CA
// the server wired, and converts the response back.
func TestTrustedCAServer_DelegatesToTheWiredCA(t *testing.T) {
	ca := &grpcFakeCA{}
	s := &trustedCAServer{service: &trustedCAFacade{ca: ca}}
	ctx := context.Background()

	bundle, err := s.GetCABundle(ctx, &pb.TrustedCAGetCABundleRequest{StoreType: "tpm2", TenantId: "t1"})
	require.NoError(t, err)
	assert.Equal(t, &xkmstransport.GetCABundleRequest{StoreType: "tpm2", TenantID: "t1"}, ca.got)
	assert.Equal(t, []byte("B"), bundle.BundlePem)
	assert.Len(t, bundle.Certificates, 1)

	cert, err := s.GetCACertificate(ctx, &pb.TrustedCAGetCACertificateRequest{Identity: "root"})
	require.NoError(t, err)
	assert.Equal(t, &xkmstransport.GetCACertificateRequest{Identity: "root"}, ca.got)
	assert.True(t, cert.IsCa)

	signed, err := s.SignCSR(ctx, &pb.TrustedCASignCSRRequest{CsrPem: []byte("PEM"), Profile: "server", ValidityDays: 30})
	require.NoError(t, err)
	assert.Equal(t, &xkmstransport.SignCSRRequest{CSRPEM: []byte("PEM"), Profile: "server", ValidityDays: 30}, ca.got)
	assert.Equal(t, "0a", signed.SerialNumber)

	issued, err := s.IssueCertificate(ctx, &pb.TrustedCAIssueCertificateRequest{CommonName: "node-1", Sans: []string{"node-1"}})
	require.NoError(t, err)
	assert.Equal(t, &xkmstransport.IssueCertificateRequest{CommonName: "node-1", SANs: []string{"node-1"}}, ca.got)
	assert.Equal(t, "0b", issued.SerialNumber)

	revoked, err := s.RevokeCertificate(ctx, &pb.TrustedCARevokeCertificateRequest{SerialNumber: "0a", Reason: 1})
	require.NoError(t, err)
	assert.Equal(t, &xkmstransport.RevokeCertificateRequest{SerialNumber: "0a", Reason: 1}, ca.got)
	assert.True(t, revoked.Success)

	crl, err := s.GenerateCRL(ctx, &pb.TrustedCAGenerateCRLRequest{TenantId: "t1"})
	require.NoError(t, err)
	assert.Equal(t, &xkmstransport.GenerateCRLRequest{TenantID: "t1"}, ca.got)
	assert.Equal(t, []byte("CRL"), crl.CrlPem)

	is, err := s.IsRevoked(ctx, &pb.TrustedCAIsRevokedRequest{SerialNumber: "0a"})
	require.NoError(t, err)
	assert.Equal(t, &xkmstransport.IsRevokedRequest{SerialNumber: "0a"}, ca.got)
	assert.True(t, is.Revoked)
	assert.Equal(t, int32(1), is.Reason)
}

// TestTrustedCAServer_Unavailable answers Unimplemented before a CA is wired
// and InvalidArgument for a nil request.
func TestTrustedCAServer_Unavailable(t *testing.T) {
	ctx := context.Background()
	_, err := (&trustedCAServer{service: &trustedCAFacade{}}).IsRevoked(ctx, &pb.TrustedCAIsRevokedRequest{SerialNumber: "0a"})
	assert.Equal(t, codes.Unimplemented, status.Code(err))

	_, err = (&trustedCAServer{service: &trustedCAFacade{ca: &grpcFakeCA{}}}).SignCSR(ctx, nil)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

// TestTrustedCAService_PermissionsMapped keeps every TrustedCAService RPC
// under the exhaustive gRPC permission guard.
func TestTrustedCAService_PermissionsMapped(t *testing.T) {
	found := false
	for _, desc := range brokerServiceDescs {
		if desc.ServiceName == pb.TrustedCAService_ServiceDesc.ServiceName {
			found = true
		}
	}
	require.True(t, found, "TrustedCAService must be listed in brokerServiceDescs")
	for _, m := range pb.TrustedCAService_ServiceDesc.Methods {
		_, _, mapped := grpcResourceAndAction("/" + pb.TrustedCAService_ServiceDesc.ServiceName + "/" + m.MethodName)
		assert.True(t, mapped, "%s is not mapped", m.MethodName)
	}
}

func (f *grpcFakeCA) IssueEKCertificate(_ context.Context, req *xkmstransport.IssueEKCertificateRequest) (*xkmstransport.IssueEKCertificateResponse, error) {
	f.got = req
	return &xkmstransport.IssueEKCertificateResponse{CertificateDER: []byte("EKDER"), CertificatePEM: []byte("EKPEM"), SerialNumber: "0e"}, nil
}

func (f *grpcFakeCA) IssueAKCertificate(_ context.Context, req *xkmstransport.IssueAKCertificateRequest) (*xkmstransport.IssueAKCertificateResponse, error) {
	f.got = req
	return &xkmstransport.IssueAKCertificateResponse{CertificateDER: []byte("AKDER"), CertificatePEM: []byte("AKPEM"), SerialNumber: "0f"}, nil
}

func (f *grpcFakeCA) SignTCGCSR(_ context.Context, req *xkmstransport.SignTCGCSRRequest) (*xkmstransport.SignTCGCSRResponse, error) {
	f.got = req
	return &xkmstransport.SignTCGCSRResponse{IAKCertDER: []byte("IAK"), IDevIDCertDER: []byte("IDEVID")}, nil
}

func (f *grpcFakeCA) EnrollDevice(_ context.Context, req *xkmstransport.EnrollDeviceRequest) (*xkmstransport.EnrollDeviceResponse, error) {
	f.got = req
	return &xkmstransport.EnrollDeviceResponse{
		IAKCertDER: []byte("IAK"), IDevIDCertDER: []byte("IDEVID"),
		CredentialBlob: []byte("BLOB"), EncryptedSecret: []byte("ENC"), PlainSecret: []byte("PLAIN"),
	}, nil
}

// TestTrustedCAServer_TCGDelegatesToTheWiredCA proves the four TCG verbs
// reach the wired CA's TCGCAService with every field mapped both ways, and
// that each takes certs:generate, as REST does.
func TestTrustedCAServer_TCGDelegatesToTheWiredCA(t *testing.T) {
	ca := &grpcFakeCA{}
	s := &trustedCAServer{service: &trustedCAFacade{ca: ca}}
	ctx := context.Background()

	ek, err := s.IssueEKCertificate(ctx, &pb.TrustedCAIssueEKCertificateRequest{
		CommonName: "ek", Organization: "org", EkPublicKey: []byte("EKPUB"), TenantId: "t1",
	})
	require.NoError(t, err)
	assert.Equal(t, &xkmstransport.IssueEKCertificateRequest{
		CommonName: "ek", Organization: "org", EKPublicKey: []byte("EKPUB"), TenantID: "t1",
	}, ca.got)
	assert.Equal(t, &pb.TrustedCAIssueEKCertificateResponse{
		CertificateDer: []byte("EKDER"), CertificatePem: []byte("EKPEM"), SerialNumber: "0e",
	}, ek)

	ak, err := s.IssueAKCertificate(ctx, &pb.TrustedCAIssueAKCertificateRequest{
		CommonName: "ak", Organization: "org", PublicKey: []byte("AKPUB"), TenantId: "t1",
	})
	require.NoError(t, err)
	assert.Equal(t, &xkmstransport.IssueAKCertificateRequest{
		CommonName: "ak", Organization: "org", PublicKey: []byte("AKPUB"), TenantID: "t1",
	}, ca.got)
	assert.Equal(t, &pb.TrustedCAIssueAKCertificateResponse{
		CertificateDer: []byte("AKDER"), CertificatePem: []byte("AKPEM"), SerialNumber: "0f",
	}, ak)

	signed, err := s.SignTCGCSR(ctx, &pb.TrustedCASignTCGCSRRequest{
		CommonName: "dev", Organization: "org", TcgCsr: []byte("CSR"), TenantId: "t1",
	})
	require.NoError(t, err)
	assert.Equal(t, &xkmstransport.SignTCGCSRRequest{
		CommonName: "dev", Organization: "org", TCGCSR: []byte("CSR"), TenantID: "t1",
	}, ca.got)
	assert.Equal(t, &pb.TrustedCASignTCGCSRResponse{IakCertDer: []byte("IAK"), IdevidCertDer: []byte("IDEVID")}, signed)

	enrolled, err := s.EnrollDevice(ctx, &pb.TrustedCAEnrollDeviceRequest{
		CommonName: "dev", Organization: "org", PackedCsr: []byte("PACKED"), TenantId: "t1",
	})
	require.NoError(t, err)
	assert.Equal(t, &xkmstransport.EnrollDeviceRequest{
		CommonName: "dev", Organization: "org", PackedCSR: []byte("PACKED"), TenantID: "t1",
	}, ca.got)
	assert.Equal(t, &pb.TrustedCAEnrollDeviceResponse{
		IakCertDer: []byte("IAK"), IdevidCertDer: []byte("IDEVID"),
		CredentialBlob: []byte("BLOB"), EncryptedSecret: []byte("ENC"), PlainSecret: []byte("PLAIN"),
	}, enrolled)

	for _, m := range []string{"IssueEKCertificate", "IssueAKCertificate", "SignTCGCSR", "EnrollDevice"} {
		resource, action, mapped := grpcResourceAndAction("/" + pb.TrustedCAService_ServiceDesc.ServiceName + "/" + m)
		require.True(t, mapped, "%s is not mapped", m)
		assert.Equal(t, "certs", resource, m)
		assert.Equal(t, "generate", action, m)
	}
}

// nonTCGCA exposes only the CAService half of the fake, so the wired CA
// has no TCG CA.
type nonTCGCA struct{ service.TrustedCAService }

func TestTrustedCAServer_TCGUnavailable(t *testing.T) {
	ctx := context.Background()
	s := &trustedCAServer{service: &trustedCAFacade{ca: nonTCGCA{&grpcFakeCA{}}}}

	_, err := s.IssueEKCertificate(ctx, &pb.TrustedCAIssueEKCertificateRequest{CommonName: "ek"})
	assert.Equal(t, codes.Unimplemented, status.Code(err))
	_, err = s.IssueAKCertificate(ctx, &pb.TrustedCAIssueAKCertificateRequest{CommonName: "ak"})
	assert.Equal(t, codes.Unimplemented, status.Code(err))
	_, err = s.SignTCGCSR(ctx, &pb.TrustedCASignTCGCSRRequest{CommonName: "dev"})
	assert.Equal(t, codes.Unimplemented, status.Code(err))
	_, err = s.EnrollDevice(ctx, &pb.TrustedCAEnrollDeviceRequest{CommonName: "dev"})
	assert.Equal(t, codes.Unimplemented, status.Code(err))

	// No CA at all is Unimplemented too, and a nil request is refused.
	_, err = (&trustedCAServer{service: &trustedCAFacade{}}).SignTCGCSR(ctx, &pb.TrustedCASignTCGCSRRequest{})
	assert.Equal(t, codes.Unimplemented, status.Code(err))
	_, err = (&trustedCAServer{service: &trustedCAFacade{ca: &grpcFakeCA{}}}).EnrollDevice(ctx, nil)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

// newGRPCTestCSR returns a PEM certificate request for the tenant tests.
func newGRPCTestCSR(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "alice"},
	}, key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
}

// TestTrustedCAServer_TenantCannotUseAnotherTenantsCA drives the gRPC CA
// service against a real CA: a tenant cannot issue or sign in another
// tenant's name, nor revoke another tenant's certificate. Naming another
// tenant is refused as PermissionDenied; the revoke refusal is checked by its
// effect, since the certificate stays unrevoked until its own tenant revokes
// it.
func TestTrustedCAServer_TenantCannotUseAnotherTenantsCA(t *testing.T) {
	s := &trustedCAServer{service: &trustedCAFacade{ca: xkmsca.New(testca.New(t, "grpc-ca-tenant"), "example.test")}}
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")
	ctxB := tenantctx.WithTenant(context.Background(), "tenant-b")

	issued, err := s.IssueCertificate(ctxA, &pb.TrustedCAIssueCertificateRequest{
		Profile: "client", CommonName: "bob", ValidityDays: 1, TenantId: "tenant-b",
	})
	require.Error(t, err)
	assert.Nil(t, issued)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "IssueCertificate for another tenant: %v", err)

	signed, err := s.SignCSR(ctxA, &pb.TrustedCASignCSRRequest{
		CsrPem: newGRPCTestCSR(t), Profile: "client", ValidityDays: 1, TenantId: "tenant-b",
	})
	require.Error(t, err)
	assert.Nil(t, signed)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "SignCSR for another tenant: %v", err)

	crl, err := s.GenerateCRL(ctxA, &pb.TrustedCAGenerateCRLRequest{TenantId: "tenant-b"})
	require.Error(t, err)
	assert.Nil(t, crl)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "GenerateCRL for another tenant: %v", err)
	for _, tenantID := range []string{"tenant-a", ""} {
		crl, err = s.GenerateCRL(ctxA, &pb.TrustedCAGenerateCRLRequest{TenantId: tenantID})
		require.NoError(t, err, "GenerateCRL with tenant_id %q", tenantID)
		assert.NotEmpty(t, crl.CrlPem)
	}

	own, err := s.IssueCertificate(ctxA, &pb.TrustedCAIssueCertificateRequest{
		Profile: "client", CommonName: "alice", ValidityDays: 1, TenantId: "tenant-a",
	})
	require.NoError(t, err)
	require.NotEmpty(t, own.SerialNumber)

	revoked, err := s.RevokeCertificate(ctxB, &pb.TrustedCARevokeCertificateRequest{SerialNumber: own.SerialNumber, Reason: 1})
	require.Error(t, err)
	assert.Nil(t, revoked)
	assert.NotEqual(t, codes.OK, status.Code(err), "RevokeCertificate of another tenant's certificate: %v", err)
	t.Logf("RevokeCertificate of another tenant's certificate: %s", status.Code(err))

	is, err := s.IsRevoked(ctxA, &pb.TrustedCAIsRevokedRequest{SerialNumber: own.SerialNumber})
	require.NoError(t, err)
	assert.False(t, is.Revoked, "another tenant's revoke took effect")

	revoked, err = s.RevokeCertificate(ctxA, &pb.TrustedCARevokeCertificateRequest{SerialNumber: own.SerialNumber, Reason: 1})
	require.NoError(t, err)
	assert.True(t, revoked.Success)
}

// TestTrustedCAServer_TCGRefusesATenant: the CA issues TCG certificates in
// the system tenant only, so each TCG verb called as a tenant is refused.
func TestTrustedCAServer_TCGRefusesATenant(t *testing.T) {
	s := &trustedCAServer{service: &trustedCAFacade{ca: xkmsca.New(testca.New(t, "grpc-ca-tcg-tenant"), "example.test")}}
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	want := xkmsca.ErrXKMSCATCGTenantUnsupported.Error()

	ek, err := s.IssueEKCertificate(ctx, &pb.TrustedCAIssueEKCertificateRequest{CommonName: "ek", EkPublicKey: []byte("EKPUB")})
	require.Error(t, err)
	assert.Nil(t, ek)
	assert.Contains(t, err.Error(), want, "IssueEKCertificate")
	t.Logf("IssueEKCertificate: %s", status.Code(err))

	ak, err := s.IssueAKCertificate(ctx, &pb.TrustedCAIssueAKCertificateRequest{CommonName: "ak", PublicKey: []byte("AKPUB")})
	require.Error(t, err)
	assert.Nil(t, ak)
	assert.Contains(t, err.Error(), want, "IssueAKCertificate")
	t.Logf("IssueAKCertificate: %s", status.Code(err))

	signed, err := s.SignTCGCSR(ctx, &pb.TrustedCASignTCGCSRRequest{CommonName: "dev", TcgCsr: []byte("CSR")})
	require.Error(t, err)
	assert.Nil(t, signed)
	assert.Contains(t, err.Error(), want, "SignTCGCSR")
	t.Logf("SignTCGCSR: %s", status.Code(err))

	enrolled, err := s.EnrollDevice(ctx, &pb.TrustedCAEnrollDeviceRequest{CommonName: "dev", PackedCsr: []byte("PACKED")})
	require.Error(t, err)
	assert.Nil(t, enrolled)
	assert.Contains(t, err.Error(), want, "EnrollDevice")
	t.Logf("EnrollDevice: %s", status.Code(err))
}
