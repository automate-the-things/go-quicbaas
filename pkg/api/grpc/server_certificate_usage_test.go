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

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// usageRecordingCA records the profile of each request that reaches the CA.
type usageRecordingCA struct {
	xkmstransport.Client
	profiles []string
}

func (c *usageRecordingCA) IssueCertificate(_ context.Context, req *xkmstransport.IssueCertificateRequest) (*xkmstransport.IssueCertificateResponse, error) {
	c.profiles = append(c.profiles, req.Profile)
	return &xkmstransport.IssueCertificateResponse{}, nil
}

func (c *usageRecordingCA) SignCSR(_ context.Context, req *xkmstransport.SignCSRRequest) (*xkmstransport.SignCSRResponse, error) {
	c.profiles = append(c.profiles, req.Profile)
	return &xkmstransport.SignCSRResponse{}, nil
}

func TestServer_CertificateUsage(t *testing.T) {
	calls := map[string]func(*Server, context.Context, pb.CertificateUsage) error{
		"IssueCertificate": func(s *Server, ctx context.Context, usage pb.CertificateUsage) error {
			_, err := s.IssueCertificate(ctx, &pb.IssueCertificateRequest{CommonName: "usage.example.com", Usage: usage})
			return err
		},
		"SignCSR": func(s *Server, ctx context.Context, usage pb.CertificateUsage) error {
			_, err := s.SignCSR(ctx, &pb.SignCSRRequest{CsrPem: "csr", Usage: usage})
			return err
		},
	}
	tests := []struct {
		name     string
		usage    pb.CertificateUsage
		code     codes.Code
		profiles []string
	}{
		{"client", pb.CertificateUsage_CERTIFICATE_USAGE_CLIENT, codes.OK, []string{"client"}},
		{"server", pb.CertificateUsage_CERTIFICATE_USAGE_SERVER, codes.OK, []string{"server"}},
		{"unspecified", pb.CertificateUsage_CERTIFICATE_USAGE_UNSPECIFIED, codes.OK, []string{"server"}},
		{"both", pb.CertificateUsage_CERTIFICATE_USAGE_BOTH, codes.InvalidArgument, nil},
		{"unknown enum number", pb.CertificateUsage(99), codes.InvalidArgument, nil},
	}
	for method, call := range calls {
		for _, tt := range tests {
			t.Run(method+"/"+tt.name, func(t *testing.T) {
				srv, mockSvc := createTestServerWithMockService(t)
				ca := &usageRecordingCA{}
				mockSvc.CertificateSvc = service.NewCertificateService(ca)

				err := call(srv, tenantctx.WithSystem(context.Background()), tt.usage)
				assert.Equal(t, tt.code, status.Code(err), "error: %v", err)
				assert.Equal(t, tt.profiles, ca.profiles)
			})
		}
	}
}
