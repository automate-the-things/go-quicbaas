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

package grpc

import (
	"context"
	"crypto/tls"
	"strings"
	"sync"

	xkmsv1 "github.com/jeremyhahn/go-xkms/pkg/api/grpc/proto/xkmsv1"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/certificate"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// certificateServicePrefix is the gRPC-style service identifier the SDK
// certificate client routes through. It matches the const used by the
// REST and (forthcoming) QUIC/MCP transports.
const certificateServicePrefix = "quicbaas.Certificate"

// isCertificateService reports whether the service name targets the
// quicbaas.Certificate surface so doRequest can branch into the typed
// certificate handler. The SDK certificate client uses plain Go structs
// that do not implement proto.Message, so the bare conn.Invoke path
// cannot serialize them — they must be converted to the generated proto
// types first.
func isCertificateService(svc string) bool {
	return strings.HasPrefix(svc, certificateServicePrefix)
}

// certificateHandler converts between the SDK certificate client structs
// and the generated CertificateService proto types, then calls the gRPC
// CertificateService registered by the server lifecycle.
type certificateHandler struct {
	conn *grpc.ClientConn
}

// newCertificateHandler creates a new certificate handler bound to conn.
func newCertificateHandler(conn *grpc.ClientConn) *certificateHandler {
	return &certificateHandler{conn: conn}
}

// certificateHandlerMap maps method names to handler functions for O(1)
// dispatch. Only the methods exposed by the CertificateService proto are
// wired here; CA-administration methods that have no proto analogue
// (CAInfo, GetCABundle, ListCertificates, IsRevoked, IsInitialized,
// GenerateCRL) return a clear unimplemented error rather than silently
// falling through to the untyped conn.Invoke path.
var certificateHandlerMap = map[string]func(h *certificateHandler, ctx context.Context, client pb.CertificateServiceClient, req interface{}) (interface{}, error){
	"IssueCertificate":  (*certificateHandler).handleIssueCertificate,
	"SignCSR":           (*certificateHandler).handleSignCSR,
	"RevokeCertificate": (*certificateHandler).handleRevokeCertificate,
	"VerifyCertificate": (*certificateHandler).handleVerifyCertificate,
	"GetCACertificate":  (*certificateHandler).handleGetCACertificate,
	"GetTLSConfig":      (*certificateHandler).handleGetTLSConfig,

	// Certificate extensions — Security().CertificateExt(). See
	// certificate_extensions_handler.go.
	"CrossSign":           (*certificateHandler).handleCrossSign,
	"Chain":               (*certificateHandler).handleChain,
	"IssueDeviceIdentity": (*certificateHandler).handleIssueDeviceIdentity,
}

// handleRequest routes Certificate requests to the appropriate handler
// based on method name.
func (h *certificateHandler) handleRequest(ctx context.Context, _ string, method string, req interface{}) (interface{}, error) {
	client := pb.NewCertificateServiceClient(h.conn)

	handler, ok := certificateHandlerMap[method]
	if !ok {
		return nil, errors.NewUnimplemented("certificateHandler.handleRequest",
			"method not exposed by CertificateService gRPC proto: "+method+
				" (use the REST transport for CA-administration verbs)")
	}

	return handler(h, ctx, client, req)
}

// handleIssueCertificate converts the SDK issue request to proto, calls
// the gRPC CertificateService, and converts the proto response back to the
// SDK response type the certificate client expects.
func (h *certificateHandler) handleIssueCertificate(ctx context.Context, client pb.CertificateServiceClient, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*certificate.IssueCertificateRequest)
	if !ok {
		return nil, errors.NewInvalidInput("certificateHandler.handleIssueCertificate",
			"invalid request type, expected *certificate.IssueCertificateRequest")
	}

	usage, err := certUsageToProto("certificateHandler.handleIssueCertificate", sdkReq.Usage)
	if err != nil {
		return nil, err
	}

	pbReq := &pb.IssueCertificateRequest{
		CommonName:         sdkReq.CommonName,
		Organization:       sdkReq.Organization,
		OrganizationalUnit: sdkReq.OrganizationalUnit,
		Country:            sdkReq.Country,
		Province:           sdkReq.Province,
		Locality:           sdkReq.Locality,
		DnsNames:           sdkReq.DNSNames,
		IpAddresses:        sdkReq.IPAddresses,
		EmailAddresses:     sdkReq.EmailAddresses,
		Uris:               sdkReq.URIs,
		ValidityDays:       int32(sdkReq.ValidityDays),
		Usage:              usage,
		IsCa:               sdkReq.IsCA,
		MaxPathLen:         int32(sdkReq.MaxPathLen),
		KeyAlgorithm:       certKeyAlgToProto(sdkReq.KeyAlgorithm),
		KeySize:            int32(sdkReq.KeySize),
		Metadata:           sdkReq.Metadata,
	}

	pbResp, err := client.IssueCertificate(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "certificateHandler.handleIssueCertificate")
	}

	return &certificate.IssueCertificateResponse{
		CertificatePEM:   pbResp.CertificatePem,
		PrivateKeyPEM:    pbResp.PrivateKeyPem,
		CACertificatePEM: pbResp.CaCertificatePem,
		ChainPEM:         pbResp.ChainPem,
		SerialNumber:     pbResp.SerialNumber,
		NotBefore:        pbResp.NotBefore.AsTime(),
		NotAfter:         pbResp.NotAfter.AsTime(),
	}, nil
}

// handleSignCSR converts the SDK sign-CSR request to proto, calls the
// gRPC CertificateService, and converts the proto response back.
func (h *certificateHandler) handleSignCSR(ctx context.Context, client pb.CertificateServiceClient, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*certificate.SignCSRRequest)
	if !ok {
		return nil, errors.NewInvalidInput("certificateHandler.handleSignCSR",
			"invalid request type, expected *certificate.SignCSRRequest")
	}

	usage, err := certUsageToProto("certificateHandler.handleSignCSR", sdkReq.Usage)
	if err != nil {
		return nil, err
	}

	pbReq := &pb.SignCSRRequest{
		CsrPem:       sdkReq.CSRPEM,
		ValidityDays: int32(sdkReq.ValidityDays),
		Usage:        usage,
	}

	pbResp, err := client.SignCSR(ctx, pbReq)
	if status.Code(err) == codes.Unimplemented {
		// The node serves the legacy CertificateService to Unix-socket peers
		// only; a TCP peer signs through go-xkms's canonical KeystoreService
		// on the same server.
		return h.signCSRCanonical(ctx, sdkReq)
	}
	if err != nil {
		return nil, convertGRPCError(err, "certificateHandler.handleSignCSR")
	}

	return &certificate.SignCSRResponse{
		CertificatePEM:   pbResp.CertificatePem,
		CACertificatePEM: pbResp.CaCertificatePem,
		ChainPEM:         pbResp.ChainPem,
		SerialNumber:     pbResp.SerialNumber,
		NotBefore:        pbResp.NotBefore.AsTime(),
		NotAfter:         pbResp.NotAfter.AsTime(),
	}, nil
}

// signCSRCanonical signs the CSR through go-xkms's canonical
// xkms.v1.KeystoreService/SignCSR. That RPC returns no CA certificate and
// no validity times, so those response fields stay empty. The node records
// the authenticated caller as the issuing tenant, so the tenant can revoke
// what it signed.
func (h *certificateHandler) signCSRCanonical(ctx context.Context, sdkReq *certificate.SignCSRRequest) (interface{}, error) {
	profile, err := certUsageToProfile("certificateHandler.handleSignCSR", sdkReq.Usage, builtinCertProfiles())
	if err != nil {
		return nil, err
	}

	resp, err := xkmsv1.NewKeystoreServiceClient(h.conn).SignCSR(ctx, &xkmsv1.SignCSRRequest{
		CsrPem:       []byte(sdkReq.CSRPEM),
		Profile:      profile,
		ValidityDays: int32(sdkReq.ValidityDays),
	})
	if err != nil {
		return nil, convertGRPCError(err, "certificateHandler.handleSignCSR")
	}
	return &certificate.SignCSRResponse{
		CertificatePEM: string(resp.GetCertificatePem()),
		ChainPEM:       string(resp.GetChainPem()),
		SerialNumber:   resp.GetSerialNumber(),
	}, nil
}

// profileTLSPeer is the go-xkms profile for server and client authentication.
const profileTLSPeer = "tls-peer"

// builtinCertProfiles returns the built-in profiles of the go-xkms release
// the SDK pins. The registry is built once, on first use.
var builtinCertProfiles = sync.OnceValue(xkmssdk.NewDefaultProfileRegistry)

// certUsageToProfile maps the SDK usage string to the CA profile name, as
// the server's legacy SignCSR does: both is the tls-peer profile and is an
// invalid-input error when profiles does not carry it, and so is an unknown
// usage. An empty usage is server, the documented default.
func certUsageToProfile(op, usage string, profiles xkmssdk.ProfileRegistry) (string, error) {
	switch usage {
	case "client", "server":
		return usage, nil
	case "":
		return "server", nil
	case "both":
		if _, err := profiles.Get(profileTLSPeer); err != nil {
			return "", errors.NewInvalidInput(op,
				"certificate usage both is refused: the SDK's go-xkms release has no profile for both usages")
		}
		return profileTLSPeer, nil
	default:
		return "", unknownCertUsage(op)
	}
}

// unknownCertUsage is the error for a usage other than client, server and both.
func unknownCertUsage(op string) error {
	return errors.NewInvalidInput(op, "unknown certificate usage: must be client, server or both")
}

// handleRevokeCertificate converts the SDK revoke request to proto, calls
// the gRPC CertificateService, and converts the proto response back.
func (h *certificateHandler) handleRevokeCertificate(ctx context.Context, client pb.CertificateServiceClient, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*certificate.RevokeCertificateRequest)
	if !ok {
		return nil, errors.NewInvalidInput("certificateHandler.handleRevokeCertificate",
			"invalid request type, expected *certificate.RevokeCertificateRequest")
	}

	pbReq := &pb.RevokeCertificateRequest{
		SerialNumber: sdkReq.SerialNumber,
	}

	pbResp, err := client.RevokeCertificate(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "certificateHandler.handleRevokeCertificate")
	}

	return &certificate.RevokeCertificateResponse{
		Success: pbResp.Success,
	}, nil
}

// handleVerifyCertificate converts the SDK verify request to proto, calls
// the gRPC CertificateService, and converts the proto response back.
func (h *certificateHandler) handleVerifyCertificate(ctx context.Context, client pb.CertificateServiceClient, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*certificate.VerifyCertificateRequest)
	if !ok {
		return nil, errors.NewInvalidInput("certificateHandler.handleVerifyCertificate",
			"invalid request type, expected *certificate.VerifyCertificateRequest")
	}

	pbReq := &pb.VerifyCertificateRequest{
		CertificatePem: sdkReq.CertificatePEM,
	}

	pbResp, err := client.VerifyCertificate(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "certificateHandler.handleVerifyCertificate")
	}

	return &certificate.VerifyCertificateResponse{
		Valid:        pbResp.Valid,
		ErrorMessage: pbResp.ErrorMessage,
	}, nil
}

// handleGetCACertificate calls the gRPC CertificateService and converts
// the proto response to the SDK GetCACertificateResponse.
func (h *certificateHandler) handleGetCACertificate(ctx context.Context, client pb.CertificateServiceClient, req interface{}) (interface{}, error) {
	// The SDK request carries no fields; tolerate either the typed empty
	// request or a nil request.
	if req != nil {
		if _, ok := req.(*certificate.GetCACertificateRequest); !ok {
			return nil, errors.NewInvalidInput("certificateHandler.handleGetCACertificate",
				"invalid request type, expected *certificate.GetCACertificateRequest")
		}
	}

	pbResp, err := client.GetCACertificate(ctx, &pb.GetCACertificateRequest{})
	if err != nil {
		return nil, convertGRPCError(err, "certificateHandler.handleGetCACertificate")
	}

	return &certificate.GetCACertificateResponse{
		CACertificatePEM: pbResp.CaCertificatePem,
		CABundlePEM:      pbResp.CaBundlePem,
		Identity:         pbResp.Identity,
	}, nil
}

// handleGetTLSConfig calls the gRPC CertificateService GetTLSConfig RPC.
// The server does not serialize a tls.Config over the wire: the gRPC response
// carries only the echoed configuration parameters. The SDK response Config
// is built client-side from the request, as the REST handler builds it, and is
// TLS 1.3 only.
func (h *certificateHandler) handleGetTLSConfig(ctx context.Context, client pb.CertificateServiceClient, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*certificate.GetTLSConfigRequest)
	if !ok {
		return nil, errors.NewInvalidInput("certificateHandler.handleGetTLSConfig",
			"invalid request type, expected *certificate.GetTLSConfigRequest")
	}

	pbReq := &pb.GetTLSConfigRequest{
		ServerName:        sdkReq.ServerName,
		RequireClientCert: sdkReq.RequireClientCert,
		IsServer:          sdkReq.IsServer,
	}

	if _, err := client.GetTLSConfig(ctx, pbReq); err != nil {
		return nil, convertGRPCError(err, "certificateHandler.handleGetTLSConfig")
	}

	cfg := &tls.Config{
		ServerName: sdkReq.ServerName,
		MinVersion: tls.VersionTLS13,
	}
	if sdkReq.IsServer && sdkReq.RequireClientCert {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	}
	return &certificate.GetTLSConfigResponse{Config: cfg}, nil
}

// =============================================================================
// Conversion helpers
// =============================================================================

// certUsageToProto converts the SDK usage string to the proto enum. An empty
// usage is UNSPECIFIED; an unknown one is an invalid-input error, because
// UNSPECIFIED would ask the server for its default instead.
func certUsageToProto(op, usage string) (pb.CertificateUsage, error) {
	switch usage {
	case "":
		return pb.CertificateUsage_CERTIFICATE_USAGE_UNSPECIFIED, nil
	case "client":
		return pb.CertificateUsage_CERTIFICATE_USAGE_CLIENT, nil
	case "server":
		return pb.CertificateUsage_CERTIFICATE_USAGE_SERVER, nil
	case "both":
		return pb.CertificateUsage_CERTIFICATE_USAGE_BOTH, nil
	default:
		return pb.CertificateUsage_CERTIFICATE_USAGE_UNSPECIFIED, unknownCertUsage(op)
	}
}

// certKeyAlgToProto converts the SDK key-algorithm string to the proto enum.
func certKeyAlgToProto(alg string) pb.CertKeyAlgorithm {
	switch alg {
	case "ecdsa":
		return pb.CertKeyAlgorithm_CERT_KEY_ALG_ECDSA
	case "rsa":
		return pb.CertKeyAlgorithm_CERT_KEY_ALG_RSA
	default:
		return pb.CertKeyAlgorithm_CERT_KEY_ALG_UNSPECIFIED
	}
}
