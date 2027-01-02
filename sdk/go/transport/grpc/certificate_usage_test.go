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
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/certificate"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// countingCertificateServer counts the requests that reach the server.
type countingCertificateServer struct {
	fakeCertificateServer
	calls int
}

func (c *countingCertificateServer) IssueCertificate(ctx context.Context, req *pb.IssueCertificateRequest) (*pb.IssueCertificateResponse, error) {
	c.calls++
	return c.fakeCertificateServer.IssueCertificate(ctx, req)
}

func (c *countingCertificateServer) SignCSR(ctx context.Context, req *pb.SignCSRRequest) (*pb.SignCSRResponse, error) {
	c.calls++
	return c.fakeCertificateServer.SignCSR(ctx, req)
}

// TestCertificateHandler_UnknownUsageIsNotSent: an unknown usage is an
// invalid-input error and no request leaves the client.
func TestCertificateHandler_UnknownUsageIsNotSent(t *testing.T) {
	for method, req := range map[string]interface{}{
		"IssueCertificate": &certificate.IssueCertificateRequest{CommonName: "x", Usage: "codesigning"},
		"SignCSR":          &certificate.SignCSRRequest{CSRPEM: "csr", Usage: "codesigning"},
	} {
		t.Run(method, func(t *testing.T) {
			legacy, canonical := &countingCertificateServer{}, &fakeKeystoreServer{}
			srv := newHandlerServer(t, func(s *grpc.Server) {
				pb.RegisterCertificateServiceServer(s, legacy)
				xkmssdk.ProtoRegisterKeystoreServiceServer(s, canonical)
			})
			_, err := newCertificateHandler(srv.dial(t)).handleRequest(context.Background(), "quicbaas.Certificate", method, req)
			if !errors.IsInvalidInput(err) {
				t.Errorf("%s error = %v, want an invalid-input error", method, err)
			}
			if legacy.calls != 0 || canonical.got != nil {
				t.Errorf("%s sent a request with an unknown usage", method)
			}
		})
	}
}

// TestCertificateHandler_SignCSRCanonical_Usage: the canonical signing path
// follows the server's rule. The pinned go-xkms release has no tls-peer
// profile, so both sends nothing.
func TestCertificateHandler_SignCSRCanonical_Usage(t *testing.T) {
	for _, tt := range []struct {
		usage   string
		profile string
		refused bool
	}{
		{usage: "client", profile: "client"},
		{usage: "server", profile: "server"},
		{usage: "", profile: "server"},
		{usage: "both", refused: true},
		{usage: "codesigning", refused: true},
	} {
		t.Run("usage="+tt.usage, func(t *testing.T) {
			fake := &fakeKeystoreServer{}
			srv := newHandlerServer(t, func(s *grpc.Server) {
				xkmssdk.ProtoRegisterKeystoreServiceServer(s, fake)
			})
			_, err := newCertificateHandler(srv.dial(t)).signCSRCanonical(context.Background(),
				&certificate.SignCSRRequest{CSRPEM: "csr", Usage: tt.usage})
			if tt.refused {
				if !errors.IsInvalidInput(err) {
					t.Errorf("error = %v, want an invalid-input error", err)
				}
				if fake.got != nil {
					t.Errorf("a refused usage was sent: %+v", fake.got)
				}
				return
			}
			if err != nil {
				t.Fatalf("signCSRCanonical: %v", err)
			}
			if fake.got.GetProfile() != tt.profile {
				t.Errorf("profile = %q, want %q", fake.got.GetProfile(), tt.profile)
			}
		})
	}
}

// TestCertificateHandler_SignCSR_EmptyUsageIsServer: a server that serves only
// the canonical KeystoreService receives the profile server for an empty
// usage, as the legacy service applies it.
func TestCertificateHandler_SignCSR_EmptyUsageIsServer(t *testing.T) {
	fake := &fakeKeystoreServer{}
	srv := newHandlerServer(t, func(s *grpc.Server) {
		xkmssdk.ProtoRegisterKeystoreServiceServer(s, fake)
	})
	if _, err := newCertificateHandler(srv.dial(t)).handleRequest(context.Background(), "quicbaas.Certificate", "SignCSR",
		&certificate.SignCSRRequest{CSRPEM: "csr"}); err != nil {
		t.Fatalf("SignCSR: %v", err)
	}
	if fake.got == nil {
		t.Fatal("canonical SignCSR was not called")
	}
	if got := fake.got.GetProfile(); got != "server" {
		t.Errorf("profile = %q, want server", got)
	}
}

// TestCertUsageToProfile_BothWithTLSPeer: once the registry carries
// tls-peer, both maps to it.
func TestCertUsageToProfile_BothWithTLSPeer(t *testing.T) {
	registry := xkmssdk.NewDefaultProfileRegistry()
	if err := registry.Register("tls-peer", xkmssdk.NewServerProfile()); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if got, err := certUsageToProfile("op", "both", registry); err != nil || got != "tls-peer" {
		t.Errorf("certUsageToProfile(both) = %q, %v, want tls-peer", got, err)
	}
}
