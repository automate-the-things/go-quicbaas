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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// =============================================================================
// IssueCertificate Tests
// =============================================================================

func TestServer_IssueCertificate(t *testing.T) {
	t.Run("nil_request", func(t *testing.T) {
		srv, _ := createTestServerWithMockService(t)
		_, err := srv.IssueCertificate(context.Background(), nil)
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("empty_common_name", func(t *testing.T) {
		srv, _ := createTestServerWithMockService(t)
		_, err := srv.IssueCertificate(context.Background(), &pb.IssueCertificateRequest{
			CommonName: "",
		})
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("certificate_service_not_available", func(t *testing.T) {
		srv, mockSvc := createTestServerWithMockService(t)
		// Certificate() returns nil by default
		mockSvc.CertificateSvc = nil
		_, err := srv.IssueCertificate(context.Background(), &pb.IssueCertificateRequest{
			CommonName: "test.example.com",
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unimplemented, status.Code(err))
	})
}

// =============================================================================
// SignCSR Tests
// =============================================================================

func TestServer_SignCSR(t *testing.T) {
	t.Run("nil_request", func(t *testing.T) {
		srv, _ := createTestServerWithMockService(t)
		_, err := srv.SignCSR(context.Background(), nil)
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("empty_csr_pem", func(t *testing.T) {
		srv, _ := createTestServerWithMockService(t)
		_, err := srv.SignCSR(context.Background(), &pb.SignCSRRequest{
			CsrPem: "",
		})
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("service_not_available", func(t *testing.T) {
		srv, mockSvc := createTestServerWithMockService(t)
		mockSvc.CertificateSvc = nil
		_, err := srv.SignCSR(context.Background(), &pb.SignCSRRequest{
			CsrPem: "-----BEGIN CERTIFICATE REQUEST-----\ntest\n-----END CERTIFICATE REQUEST-----",
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unimplemented, status.Code(err))
	})
}

// =============================================================================
// RevokeCertificate Tests
// =============================================================================

func TestServer_RevokeCertificate(t *testing.T) {
	t.Run("nil_request", func(t *testing.T) {
		srv, _ := createTestServerWithMockService(t)
		_, err := srv.RevokeCertificate(context.Background(), nil)
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("empty_serial_number", func(t *testing.T) {
		srv, _ := createTestServerWithMockService(t)
		_, err := srv.RevokeCertificate(context.Background(), &pb.RevokeCertificateRequest{
			SerialNumber: "",
		})
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("service_not_available", func(t *testing.T) {
		srv, mockSvc := createTestServerWithMockService(t)
		mockSvc.CertificateSvc = nil
		_, err := srv.RevokeCertificate(context.Background(), &pb.RevokeCertificateRequest{
			SerialNumber: "12345",
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unimplemented, status.Code(err))
	})
}

// =============================================================================
// VerifyCertificate Tests
// =============================================================================

func TestServer_VerifyCertificate(t *testing.T) {
	t.Run("nil_request", func(t *testing.T) {
		srv, _ := createTestServerWithMockService(t)
		_, err := srv.VerifyCertificate(context.Background(), nil)
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("empty_certificate_pem", func(t *testing.T) {
		srv, _ := createTestServerWithMockService(t)
		_, err := srv.VerifyCertificate(context.Background(), &pb.VerifyCertificateRequest{
			CertificatePem: "",
		})
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("service_not_available", func(t *testing.T) {
		srv, mockSvc := createTestServerWithMockService(t)
		mockSvc.CertificateSvc = nil
		_, err := srv.VerifyCertificate(context.Background(), &pb.VerifyCertificateRequest{
			CertificatePem: "-----BEGIN CERTIFICATE-----\ntest\n-----END CERTIFICATE-----",
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unimplemented, status.Code(err))
	})
}

// =============================================================================
// GetCACertificate Tests
// =============================================================================

func TestServer_GetCACertificate(t *testing.T) {
	t.Run("nil_request", func(t *testing.T) {
		srv, _ := createTestServerWithMockService(t)
		_, err := srv.GetCACertificate(context.Background(), nil)
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("service_not_available", func(t *testing.T) {
		srv, mockSvc := createTestServerWithMockService(t)
		mockSvc.CertificateSvc = nil
		_, err := srv.GetCACertificate(context.Background(), &pb.GetCACertificateRequest{})
		require.Error(t, err)
		assert.Equal(t, codes.Unimplemented, status.Code(err))
	})
}

// =============================================================================
// GetTLSConfig Tests
// =============================================================================

func TestServer_GetTLSConfig(t *testing.T) {
	t.Run("nil_request", func(t *testing.T) {
		srv, _ := createTestServerWithMockService(t)
		_, err := srv.GetTLSConfig(context.Background(), nil)
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("service_not_available", func(t *testing.T) {
		srv, mockSvc := createTestServerWithMockService(t)
		mockSvc.CertificateSvc = nil
		_, err := srv.GetTLSConfig(context.Background(), &pb.GetTLSConfigRequest{
			ServerName: "test.example.com",
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unimplemented, status.Code(err))
	})
}

// =============================================================================
// Certificate Conversion Helper Tests
// =============================================================================

func TestProtoCertUsageToString(t *testing.T) {
	tests := []struct {
		name     string
		usage    pb.CertificateUsage
		expected string
	}{
		{name: "client", usage: pb.CertificateUsage_CERTIFICATE_USAGE_CLIENT, expected: "client"},
		{name: "server", usage: pb.CertificateUsage_CERTIFICATE_USAGE_SERVER, expected: "server"},
		{name: "both", usage: pb.CertificateUsage_CERTIFICATE_USAGE_BOTH, expected: "both"},
		{name: "unspecified", usage: pb.CertificateUsage_CERTIFICATE_USAGE_UNSPECIFIED, expected: ""},
		{name: "unknown number", usage: pb.CertificateUsage(99), expected: "99"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := protoCertUsageToString(tt.usage)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestProtoCertKeyAlgToString(t *testing.T) {
	tests := []struct {
		name     string
		alg      pb.CertKeyAlgorithm
		expected string
	}{
		{name: "ecdsa", alg: pb.CertKeyAlgorithm_CERT_KEY_ALG_ECDSA, expected: "ecdsa"},
		{name: "rsa", alg: pb.CertKeyAlgorithm_CERT_KEY_ALG_RSA, expected: "rsa"},
		{name: "unspecified_defaults_to_ecdsa", alg: pb.CertKeyAlgorithm_CERT_KEY_ALG_UNSPECIFIED, expected: "ecdsa"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := protoCertKeyAlgToString(tt.alg)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestServer_GetTLSConfig_RefusesMinVersion(t *testing.T) {
	// withUnknown returns a request that carries raw as its unknown bytes, the
	// way a client built from an older proto sends a field this one lacks.
	withUnknown := func(raw []byte) *pb.GetTLSConfigRequest {
		req := &pb.GetTLSConfigRequest{ServerName: "test.example.com"}
		req.ProtoReflect().SetUnknown(raw)
		return req
	}
	minVersion := protowire.AppendVarint(
		protowire.AppendTag(nil, retiredTLSConfigMinVersionField, protowire.VarintType), 1)

	t.Run("min_version_refused", func(t *testing.T) {
		srv, mockSvc := createTestServerWithMockService(t)
		mockCertSvc := &mockCertificateService{}
		mockSvc.CertificateSvc = mockCertSvc

		_, err := srv.GetTLSConfig(context.Background(), withUnknown(minVersion))
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
		assert.Contains(t, status.Convert(err).Message(), "min_version")
		mockCertSvc.AssertNotCalled(t, "GetTLSConfig", mock.Anything, mock.Anything)
	})

	t.Run("malformed_unknown_bytes_refused", func(t *testing.T) {
		srv, mockSvc := createTestServerWithMockService(t)
		mockCertSvc := &mockCertificateService{}
		mockSvc.CertificateSvc = mockCertSvc

		// A tag for field 99 with a length that runs past the end of the bytes.
		malformed := protowire.AppendVarint(protowire.AppendTag(nil, 99, protowire.BytesType), 10)
		_, err := srv.GetTLSConfig(context.Background(), withUnknown(malformed))
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
		mockCertSvc.AssertNotCalled(t, "GetTLSConfig", mock.Anything, mock.Anything)
	})

	t.Run("other_unknown_field_accepted", func(t *testing.T) {
		srv, mockSvc := createTestServerWithMockService(t)
		mockCertSvc := &mockCertificateService{}
		mockSvc.CertificateSvc = mockCertSvc
		mockCertSvc.On("GetTLSConfig", mock.Anything, mock.Anything).Return(&service.GetTLSConfigResponse{
			Config: &tls.Config{MinVersion: tls.VersionTLS13},
		}, nil).Once()

		other := protowire.AppendString(protowire.AppendTag(nil, 99, protowire.BytesType), "later")
		resp, err := srv.GetTLSConfig(context.Background(), withUnknown(other))
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "test.example.com", resp.GetServerName())
		mockCertSvc.AssertExpectations(t)
	})
}

func TestConvertTLSConfigToPEM(t *testing.T) {
	t.Run("nil_response", func(t *testing.T) {
		err := convertTLSConfigToPEM(nil)
		assert.NoError(t, err)
	})

	t.Run("nil_config", func(t *testing.T) {
		err := convertTLSConfigToPEM(&service.GetTLSConfigResponse{Config: nil})
		assert.NoError(t, err)
	})
}

// --- Merged from server_handlers_boost_test.go (certificate tests) ---
