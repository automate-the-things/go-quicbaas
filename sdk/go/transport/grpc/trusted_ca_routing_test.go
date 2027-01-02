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
	"testing"
	"time"

	"google.golang.org/grpc"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

func caTestTransport(conn *grpc.ClientConn, at transport.AddressType) *Transport {
	return &Transport{cfg: &transport.Config{Timeout: 5 * time.Second, AddressType: at}, conn: conn}
}

// TestTrustedCARouting_EveryAddressUsesTrustedCAService checks the CA verbs
// reach TrustedCAService on Unix and TCP, with and without a tenant: the node
// serves TrustedCAService to every gRPC peer.
func TestTrustedCARouting_EveryAddressUsesTrustedCAService(t *testing.T) {
	for _, tc := range []struct {
		name   string
		at     transport.AddressType
		tenant string
	}{
		{"unix with tenant", transport.AddressTypeUnix, "t1"},
		{"unix without tenant", transport.AddressTypeUnix, ""},
		{"tcp with tenant", transport.AddressTypeTCP, "t1"},
		{"tcp without tenant", transport.AddressTypeTCP, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &recordingTrustedCAServer{}
			tr := caTestTransport(startTrustedCAServer(t, srv), tc.at)
			resp, err := tr.Request(context.Background(), "quicbaas.TrustedCA", "GetCABundle",
				&xkmstransport.GetCABundleRequest{StoreType: "tpm2", TenantID: tc.tenant})
			if err != nil {
				t.Fatalf("GetCABundle: %v", err)
			}
			if got, ok := resp.(*xkmstransport.GetCABundleResponse); !ok || string(got.BundlePEM) != "B" {
				t.Errorf("GetCABundle response = %#v", resp)
			}
			g, ok := srv.got.(*pb.TrustedCAGetCABundleRequest)
			if !ok {
				t.Fatalf("TrustedCAService got %#v, want a TrustedCAGetCABundleRequest", srv.got)
			}
			if g.StoreType != "tpm2" || g.TenantId != tc.tenant {
				t.Errorf("TrustedCAService request = %+v, want store tpm2 and tenant %q", g, tc.tenant)
			}
		})
	}
}

// TestTrustedCARouting_TCGVerbsUseTrustedCAService checks the same for a TCG
// verb, which TrustedCAService serves beside the CA verbs.
func TestTrustedCARouting_TCGVerbsUseTrustedCAService(t *testing.T) {
	for name, at := range map[string]transport.AddressType{"unix": transport.AddressTypeUnix, "tcp": transport.AddressTypeTCP} {
		t.Run(name, func(t *testing.T) {
			srv := &recordingTrustedCAServer{}
			tr := caTestTransport(startTrustedCAServer(t, srv), at)
			out, err := tr.Request(context.Background(), "quicbaas.TCGCA", "IssueEKCertificate",
				&xkmstransport.IssueEKCertificateRequest{CommonName: "ek", Organization: "org", EKPublicKey: []byte("EK")})
			if err != nil {
				t.Fatalf("IssueEKCertificate: %v", err)
			}
			got, ok := srv.got.(*pb.TrustedCAIssueEKCertificateRequest)
			if !ok {
				t.Fatalf("TrustedCAService got %#v, want a TrustedCAIssueEKCertificateRequest", srv.got)
			}
			if got.CommonName != "ek" || got.Organization != "org" || string(got.EkPublicKey) != "EK" || got.TenantId != "" {
				t.Errorf("TrustedCAService got %+v", got)
			}
			if resp, ok := out.(*xkmstransport.IssueEKCertificateResponse); !ok || resp.SerialNumber != "0e" {
				t.Errorf("IssueEKCertificate = %#v", out)
			}
		})
	}
}
