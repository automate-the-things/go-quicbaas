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

package service

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"slices"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/internal/fleetcertreq"
)

// A request marked through fleetcertreq is issued for client authentication
// alone by the XKMS issuer and refused by the SDK issuer, whose CA profile
// also allows serving TLS.
func TestFleetNodeCertificate_ClientAuthOnlyThroughMarker(t *testing.T) {
	for name, issuer := range nodeLinkIssuers(t) {
		t.Run(name, func(t *testing.T) {
			req := &FleetNodeCertificateRequest{
				TenantID: testAgentTenant,
				Hostname: "session-1.example",
			}
			if !fleetcertreq.MarkClientAuthOnly(req) {
				t.Fatal("MarkClientAuthOnly refused a *FleetNodeCertificateRequest")
			}
			issued, err := issuer.IssueFleetNodeCertificate(context.Background(), req)
			if name == "sdk" {
				if err == nil {
					issued.PrivateKey.Destroy()
					t.Fatal("the SDK issuer issued a client-only certificate")
				}
				return
			}
			if err != nil {
				t.Fatalf("IssueFleetNodeCertificate: %v", err)
			}
			defer issued.PrivateKey.Destroy()
			block, _ := pem.Decode(issued.CertPEM)
			if block == nil {
				t.Fatal("issued certificate is not PEM")
			}
			leaf, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				t.Fatalf("parse issued certificate: %v", err)
			}
			if !slices.Equal(leaf.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}) {
				t.Fatalf("ExtKeyUsage = %v, want clientAuth alone", leaf.ExtKeyUsage)
			}
			if len(leaf.DNSNames) != 0 {
				t.Fatalf("DNSNames = %v, want none", leaf.DNSNames)
			}
		})
	}
}

// An unmarked request keeps the fleet node usages; the marker refuses a value
// that is not a request.
func TestMarkClientAuthOnly_OnlyMarksRequests(t *testing.T) {
	req := &FleetNodeCertificateRequest{}
	if !slices.Equal(req.extKeyUsages(), FleetNodeCertExtKeyUsages()) {
		t.Fatalf("unmarked usages = %v, want %v", req.extKeyUsages(), FleetNodeCertExtKeyUsages())
	}
	var nilReq *FleetNodeCertificateRequest
	for _, v := range []any{nil, nilReq, FleetNodeCertificateRequest{}, "request"} {
		if fleetcertreq.MarkClientAuthOnly(v) {
			t.Fatalf("MarkClientAuthOnly(%#v) = true", v)
		}
	}
	if !fleetcertreq.MarkClientAuthOnly(req) {
		t.Fatal("MarkClientAuthOnly refused a *FleetNodeCertificateRequest")
	}
	if !slices.Equal(req.extKeyUsages(), []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}) {
		t.Fatalf("marked usages = %v, want clientAuth alone", req.extKeyUsages())
	}
}
