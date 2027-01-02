// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package grpc

import (
	"context"
	"net"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// The certificate permissions the TrustedCAService RPCs map to.
const (
	certsRead     = permission.Permission("certs:read")
	certsGenerate = permission.Permission("certs:generate")
	certsRevoke   = permission.Permission("certs:revoke")
)

// deviceCertFacade is trustedCAFacade with a certificate service.
type deviceCertFacade struct {
	trustedCAFacade
	certs service.CertificateService
}

func (f *deviceCertFacade) Certificate() service.CertificateService { return f.certs }

// dialTrustedCA serves TrustedCAService on a TCP listener behind the
// authorization interceptor, for a caller that holds only granted.
func dialTrustedCA(t *testing.T, svc service.QuicBaaS, granted permission.Permission) pb.TrustedCAServiceClient {
	t.Helper()
	quicbaaspermission.Register()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer(grpc.UnaryInterceptor(UnaryAuthorizationInterceptor(
		tenantOfToken{}, WithRBACAuthorizer(rbac.New(&secretsVaultRoleServicer{granted: granted})))))
	RegisterTrustedCAServiceServer(server, &Server{service: svc})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewTrustedCAServiceClient(conn)
}

// TestTrustedCAListener_RefusesServiceKind: certs:generate is no grant to mint
// a workload identity, so the registered listener refuses every request whose
// profile would stamp a service-kind SPIFFE ID and serves the client profile.
func TestTrustedCAListener_RefusesServiceKind(t *testing.T) {
	ca := xkmsca.New(testca.New(t, "grpc-ca-listener"), "example.test", xkmsca.RefuseServiceKind())
	client := dialTrustedCA(t, &trustedCAFacade{ca: ca}, certsGenerate)
	ctx := asTenant("acme")
	csr := newGRPCTestCSR(t)

	for _, profile := range []string{"server", ""} {
		_, err := client.SignCSR(ctx, &pb.TrustedCASignCSRRequest{CsrPem: csr, Profile: profile, ValidityDays: 1})
		wantGRPCCode(t, err, codes.PermissionDenied)
		_, err = client.IssueCertificate(ctx, &pb.TrustedCAIssueCertificateRequest{CommonName: "svc", Profile: profile, ValidityDays: 1})
		wantGRPCCode(t, err, codes.PermissionDenied)
	}
	signed, err := client.SignCSR(ctx, &pb.TrustedCASignCSRRequest{CsrPem: csr, Profile: "client", ValidityDays: 1})
	require.NoError(t, err)
	require.NotEmpty(t, signed.CertificatePem)

	reader := dialTrustedCA(t, &trustedCAFacade{ca: ca}, certsRead)
	_, err = reader.SignCSR(ctx, &pb.TrustedCASignCSRRequest{CsrPem: csr, Profile: "client", ValidityDays: 1})
	wantGRPCCode(t, err, codes.PermissionDenied)
}

// TestTrustedCAListener_IssueDeviceIdentity: a TCP peer with certs:generate
// gets the IDevID and its IAK; one without it is refused, and an ek or ak
// request, which has no evidence, never reaches the certificate service.
func TestTrustedCAListener_IssueDeviceIdentity(t *testing.T) {
	// The handler runs on the server's goroutine: the request it captures
	// crosses to the test through an atomic pointer.
	var got atomic.Pointer[service.IssueDeviceIdentityRequest]
	svc := &deviceCertFacade{certs: &mockCertificateService{
		IssueDeviceIdentityFunc: func(_ context.Context, req *service.IssueDeviceIdentityRequest) (*service.IssueDeviceIdentityResponse, error) {
			got.Store(req)
			return &service.IssueDeviceIdentityResponse{CertificatePEM: []byte("IDEVID"), IAKCertificatePEM: []byte("IAK")}, nil
		},
	}}
	req := &pb.TrustedCAIssueDeviceIdentityRequest{Type: "idevid", DeviceId: "dev", CsrPem: []byte("CSR"), TenantId: "acme"}

	_, err := dialTrustedCA(t, svc, certsRead).IssueDeviceIdentity(asTenant("acme"), req)
	wantGRPCCode(t, err, codes.PermissionDenied)
	require.Nil(t, got.Load())

	client := dialTrustedCA(t, svc, certsGenerate)
	for _, kind := range []string{"ek", "ak"} {
		_, err = client.IssueDeviceIdentity(asTenant("acme"), &pb.TrustedCAIssueDeviceIdentityRequest{Type: kind, DeviceId: "dev"})
		wantGRPCCode(t, err, codes.Unimplemented)
	}
	require.Nil(t, got.Load())

	resp, err := client.IssueDeviceIdentity(asTenant("acme"), req)
	require.NoError(t, err)
	require.Equal(t, []byte("IDEVID"), resp.CertificatePem)
	require.Equal(t, []byte("IAK"), resp.IakCertificatePem)
	require.NotNil(t, got.Load())
	require.Equal(t, "dev", got.Load().DeviceID)
	require.Equal(t, "acme", got.Load().TenantID)
}

// TestTrustedCAListener_IssueDeviceIdentityIsSystemTenantOnly runs the real
// certificate service: a tenant caller is refused before its CA is reached.
func TestTrustedCAListener_IssueDeviceIdentityIsSystemTenantOnly(t *testing.T) {
	svc := &deviceCertFacade{certs: service.NewCertificateService(struct{ xkmstransport.Client }{})}
	client := dialTrustedCA(t, svc, certsGenerate)
	for _, tenant := range []string{"", "other"} {
		_, err := client.IssueDeviceIdentity(asTenant("acme"), &pb.TrustedCAIssueDeviceIdentityRequest{
			Type: "idevid", DeviceId: "dev", CsrPem: []byte("CSR"), TenantId: tenant,
		})
		require.Error(t, err)
		require.NotEqual(t, codes.Internal, status.Code(err), "%v", err)
	}
}

// TestTrustedCAListener_ForeignTenantRevoke: naming another tenant on a revoke
// is refused, and the caller's certificate stays unrevoked.
func TestTrustedCAListener_ForeignTenantRevoke(t *testing.T) {
	ca := xkmsca.New(testca.New(t, "grpc-ca-revoke"), "example.test", xkmsca.RefuseServiceKind())
	client := dialTrustedCA(t, &trustedCAFacade{ca: ca}, certsGenerate)
	ctx := asTenant("acme")
	own, err := client.IssueCertificate(ctx, &pb.TrustedCAIssueCertificateRequest{CommonName: "alice", Profile: "client", ValidityDays: 1})
	require.NoError(t, err)

	revoker := dialTrustedCA(t, &trustedCAFacade{ca: ca}, certsRevoke)
	_, err = revoker.RevokeCertificate(ctx, &pb.TrustedCARevokeCertificateRequest{SerialNumber: own.SerialNumber, Reason: 1, TenantId: "other"})
	wantGRPCCode(t, err, codes.PermissionDenied)
	reader := dialTrustedCA(t, &trustedCAFacade{ca: ca}, certsRead)
	is, err := reader.IsRevoked(ctx, &pb.TrustedCAIsRevokedRequest{SerialNumber: own.SerialNumber})
	require.NoError(t, err)
	require.False(t, is.Revoked)

	_, err = revoker.RevokeCertificate(ctx, &pb.TrustedCARevokeCertificateRequest{SerialNumber: own.SerialNumber, Reason: 1, TenantId: "acme"})
	require.NoError(t, err)
	is, err = reader.IsRevoked(ctx, &pb.TrustedCAIsRevokedRequest{SerialNumber: own.SerialNumber})
	require.NoError(t, err)
	require.True(t, is.Revoked)
}
