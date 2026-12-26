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

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/certificate"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

func TestIsCertificateService(t *testing.T) {
	tests := []struct {
		service  string
		expected bool
	}{
		{"quicbaas.Certificate", true},
		{"quicbaas.Certificate.Admin", true},
		{"quicbaas.Crypto", false},
		{"quicbaas.KMS", false},
		{"", false},
	}

	for _, tt := range tests {
		if got := isCertificateService(tt.service); got != tt.expected {
			t.Errorf("isCertificateService(%q) = %v, want %v", tt.service, got, tt.expected)
		}
	}
}

func TestCertificateHandlerHandleRequest_UnsupportedMethod(t *testing.T) {
	handler := newCertificateHandler(nil)

	// CA-administration verbs have no proto analogue and must return a
	// clear unimplemented error rather than panicking on a nil conn.
	_, err := handler.handleRequest(nil, "quicbaas.Certificate", "CAInfo", nil)
	if err == nil {
		t.Fatal("expected error for method not exposed by CertificateService proto")
	}
}

func TestCertificateHandlerHandleIssueCertificate_InvalidRequestType(t *testing.T) {
	handler := newCertificateHandler(nil)

	_, err := handler.handleIssueCertificate(nil, nil, "invalid")
	if err == nil {
		t.Error("expected error for invalid request type")
	}
}

func TestCertificateHandlerHandleSignCSR_InvalidRequestType(t *testing.T) {
	handler := newCertificateHandler(nil)

	_, err := handler.handleSignCSR(nil, nil, 42)
	if err == nil {
		t.Error("expected error for invalid request type")
	}
}

func TestCertificateHandlerHandleRevokeCertificate_InvalidRequestType(t *testing.T) {
	handler := newCertificateHandler(nil)

	_, err := handler.handleRevokeCertificate(nil, nil, "invalid")
	if err == nil {
		t.Error("expected error for invalid request type")
	}
}

func TestCertificateHandlerHandleVerifyCertificate_InvalidRequestType(t *testing.T) {
	handler := newCertificateHandler(nil)

	_, err := handler.handleVerifyCertificate(nil, nil, struct{}{})
	if err == nil {
		t.Error("expected error for invalid request type")
	}
}

func TestCertificateHandlerHandleGetCACertificate_InvalidRequestType(t *testing.T) {
	handler := newCertificateHandler(nil)

	// A non-nil request of the wrong type must be rejected before any
	// network call.
	_, err := handler.handleGetCACertificate(nil, nil, "invalid")
	if err == nil {
		t.Error("expected error for invalid request type")
	}
}

func TestCertificateHandlerHandleGetTLSConfig_InvalidRequestType(t *testing.T) {
	handler := newCertificateHandler(nil)

	_, err := handler.handleGetTLSConfig(nil, nil, "invalid")
	if err == nil {
		t.Error("expected error for invalid request type")
	}
}

func TestCertUsageToProto(t *testing.T) {
	cases := map[string]pb.CertificateUsage{
		"client": pb.CertificateUsage_CERTIFICATE_USAGE_CLIENT,
		"server": pb.CertificateUsage_CERTIFICATE_USAGE_SERVER,
		"both":   pb.CertificateUsage_CERTIFICATE_USAGE_BOTH,
		"":       pb.CertificateUsage_CERTIFICATE_USAGE_UNSPECIFIED,
	}
	for in, want := range cases {
		if got, err := certUsageToProto("op", in); err != nil || got != want {
			t.Errorf("certUsageToProto(%q) = %v, %v, want %v", in, got, err, want)
		}
	}
	if _, err := certUsageToProto("op", "unknown"); !errors.IsInvalidInput(err) {
		t.Errorf("certUsageToProto(unknown) error = %v, want an invalid-input error", err)
	}
}

func TestCertKeyAlgToProto(t *testing.T) {
	cases := map[string]pb.CertKeyAlgorithm{
		"ecdsa":   pb.CertKeyAlgorithm_CERT_KEY_ALG_ECDSA,
		"rsa":     pb.CertKeyAlgorithm_CERT_KEY_ALG_RSA,
		"":        pb.CertKeyAlgorithm_CERT_KEY_ALG_UNSPECIFIED,
		"unknown": pb.CertKeyAlgorithm_CERT_KEY_ALG_UNSPECIFIED,
	}
	for in, want := range cases {
		if got := certKeyAlgToProto(in); got != want {
			t.Errorf("certKeyAlgToProto(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestCertificateHandler_GetTLSConfig_ReturnsTLS13(t *testing.T) {
	h := newCertificateHandlerWithServer(t, false)

	cases := []struct {
		name       string
		req        *certificate.GetTLSConfigRequest
		clientAuth tls.ClientAuthType
	}{
		{"server name only", &certificate.GetTLSConfigRequest{ServerName: "host"}, tls.NoClientCert},
		{"server requiring a client certificate",
			&certificate.GetTLSConfigRequest{ServerName: "host", IsServer: true, RequireClientCert: true},
			tls.RequireAndVerifyClientCert},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := h.handleRequest(context.Background(), "quicbaas.Certificate", "GetTLSConfig", tc.req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			resp, ok := out.(*certificate.GetTLSConfigResponse)
			if !ok || resp.Config == nil {
				t.Fatalf("expected a GetTLSConfigResponse with a Config, got %#v", out)
			}
			if resp.Config.MinVersion != tls.VersionTLS13 {
				t.Errorf("MinVersion = %#x, want TLS 1.3 (%#x)", resp.Config.MinVersion, tls.VersionTLS13)
			}
			if resp.Config.ServerName != "host" {
				t.Errorf("ServerName = %q, want %q", resp.Config.ServerName, "host")
			}
			if resp.Config.ClientAuth != tc.clientAuth {
				t.Errorf("ClientAuth = %v, want %v", resp.Config.ClientAuth, tc.clientAuth)
			}
		})
	}
}

// Ensure the certificate handler map covers exactly the proto-exposed
// methods and nothing more.
func TestCertificateHandlerMap_Coverage(t *testing.T) {
	want := []string{
		"IssueCertificate",
		"SignCSR",
		"RevokeCertificate",
		"VerifyCertificate",
		"GetCACertificate",
		"GetTLSConfig",

		// Certificate extensions — Security().CertificateExt(). See
		// certificate_extensions_handler.go.
		"CrossSign",
		"Chain",
		"IssueDeviceIdentity",
	}
	if len(certificateHandlerMap) != len(want) {
		t.Fatalf("certificateHandlerMap has %d entries, want %d", len(certificateHandlerMap), len(want))
	}
	for _, m := range want {
		if _, ok := certificateHandlerMap[m]; !ok {
			t.Errorf("certificateHandlerMap missing method %q", m)
		}
	}
}

// Compile-time guard: the SDK certificate response types referenced by the
// handler exist with the fields the handler writes. This keeps the test
// package honest if the SDK request/response shapes change.
var (
	_ = certificate.IssueCertificateResponse{}
	_ = certificate.GetCACertificateResponse{}
)
