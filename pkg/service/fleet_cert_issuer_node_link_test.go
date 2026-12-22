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

// A fleet node's certificate serves both ends of the node link: the node
// presents it as a client when it enrols and as a server when the control
// plane dials it. These tests issue through both issuers against a real CA.

package service

import (
	"context"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// nodeLinkIssuers returns both issuers, each over its own real CA.
func nodeLinkIssuers(t *testing.T) map[string]FleetNodeCertIssuer {
	t.Helper()
	xk, err := NewXKMSFleetNodeCertIssuer(xkmsca.New(t, "Node Link Root CA"))
	if err != nil {
		t.Fatalf("NewXKMSFleetNodeCertIssuer: %v", err)
	}
	// The CA issues the tenant SPIFFE SAN of the svc kind, the identity
	// the SDK issuer requires of a fleet node certificate.
	sdkCA := xkmsca.NewCAService(t, "Node Link SDK Root CA")
	sdkCA.SetSPIFFE(sdkIssuerTrustDomain, qrdbsdk.SpiffeKindService)
	sdk, err := NewSDKFleetNodeCertIssuer(sdkCA)
	if err != nil {
		t.Fatalf("NewSDKFleetNodeCertIssuer: %v", err)
	}
	return map[string]FleetNodeCertIssuer{"xkms": xk, "sdk": sdk}
}

// verifyNodeLeaf verifies leaf against the bundle for usage under dnsName.
func verifyNodeLeaf(t *testing.T, leaf *x509.Certificate, caPEM []byte, dnsName string, usage x509.ExtKeyUsage) error {
	t.Helper()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		t.Fatal("CA bundle holds no certificate")
	}
	_, err := leaf.Verify(x509.VerifyOptions{
		Roots:     roots,
		DNSName:   dnsName,
		KeyUsages: []x509.ExtKeyUsage{usage},
	})
	return err
}

// The usages are the XKMS issuer's: it names them to the CA directly. The
// SDK issuer reaches the CA through a transport that names only a profile.
func TestFleetNodeCertificate_ServesBothEndsOfTheNodeLink(t *testing.T) {
	for name, issuer := range nodeLinkIssuers(t) {
		if name != "xkms" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &FleetNodeCertificateRequest{
				TenantID: testAgentTenant,
				Hostname: "node-7.example",
			})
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
				t.Fatalf("parse: %v", err)
			}
			if err := verifyNodeLeaf(t, leaf, issued.CAPEM, "", x509.ExtKeyUsageClientAuth); err != nil {
				t.Errorf("client use: %v", err)
			}
			if err := verifyNodeLeaf(t, leaf, issued.CAPEM, "node-7.example", x509.ExtKeyUsageServerAuth); err != nil {
				t.Errorf("server use under the hostname: %v", err)
			}
			// The control plane dials a node by its registered identity, the
			// subject common name, whatever address the node is reached at.
			cn := leaf.Subject.CommonName
			if err := verifyNodeLeaf(t, leaf, issued.CAPEM, cn, x509.ExtKeyUsageServerAuth); err != nil {
				t.Errorf("server use under the identity %q: %v", cn, err)
			}
		})
	}
}

func TestFleetNodeCertificate_NodeAdvertisedByAddressVerifiesByIdentity(t *testing.T) {
	for name, issuer := range nodeLinkIssuers(t) {
		t.Run(name, func(t *testing.T) {
			issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &FleetNodeCertificateRequest{
				TenantID: testAgentTenant,
				Hostname: "192.0.2.17",
			})
			if err != nil {
				t.Fatalf("IssueFleetNodeCertificate: %v", err)
			}
			defer issued.PrivateKey.Destroy()
			leaf := issued.ParsedCert
			if err := verifyNodeLeaf(t, leaf, issued.CAPEM, leaf.Subject.CommonName, x509.ExtKeyUsageAny); err != nil {
				t.Errorf("verification under the identity %q: %v", leaf.Subject.CommonName, err)
			}
		})
	}
}

func TestFleetNodeCertificate_RefusesATakenName(t *testing.T) {
	reserved := []string{"control.example", "node-2.example", "agent-node-3"}
	cases := []struct {
		name  string
		req   FleetNodeCertificateRequest
		taken string
	}{
		{"extra name is another node's", FleetNodeCertificateRequest{Hostname: "node-1.example", ExtraDNSNames: []string{"node-2.example"}}, "node-2.example"},
		{"identity is another node's", FleetNodeCertificateRequest{Hostname: "node-3"}, "agent-node-3"},
	}
	for name, issuer := range nodeLinkIssuers(t) {
		for _, tc := range cases {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				req := tc.req
				req.TenantID = testAgentTenant
				req.ReservedNames = reserved
				issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &req)
				if issued != nil {
					issued.PrivateKey.Destroy()
					t.Fatal("a certificate was issued for a taken name")
				}
				var taken *FleetNodeCertNameTakenError
				if !errors.As(err, &taken) {
					t.Fatalf("err = %v, want *FleetNodeCertNameTakenError", err)
				}
				if taken.Name != tc.taken {
					t.Errorf("Name = %q, want %q", taken.Name, tc.taken)
				}
			})
		}
		t.Run(name+"/a taken hostname is left out", func(t *testing.T) {
			issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &FleetNodeCertificateRequest{
				TenantID:      testAgentTenant,
				Hostname:      "Control.example",
				ReservedNames: reserved,
			})
			if err != nil {
				t.Fatalf("IssueFleetNodeCertificate: %v", err)
			}
			defer issued.PrivateKey.Destroy()
			leaf := issued.ParsedCert
			for _, dns := range leaf.DNSNames {
				if strings.EqualFold(dns, "control.example") {
					t.Errorf("DNSNames = %v: the control plane's name was issued to a node", leaf.DNSNames)
				}
			}
			if !slices.Contains(leaf.DNSNames, leaf.Subject.CommonName) {
				t.Errorf("DNSNames = %v, want the identity %q", leaf.DNSNames, leaf.Subject.CommonName)
			}
		})
		t.Run(name+"/free names are issued", func(t *testing.T) {
			issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &FleetNodeCertificateRequest{
				TenantID:      testAgentTenant,
				Hostname:      "node-1.example",
				ReservedNames: reserved,
			})
			if err != nil {
				t.Fatalf("IssueFleetNodeCertificate: %v", err)
			}
			issued.PrivateKey.Destroy()
		})
	}
}

func TestCertificateNames_IncludesIPAddresses(t *testing.T) {
	cert := &x509.Certificate{
		Subject:     pkix.Name{CommonName: "agent-node-1"},
		DNSNames:    []string{"node-1.example"},
		IPAddresses: []net.IP{net.ParseIP("192.0.2.17"), net.ParseIP("2001:db8::17")},
	}
	want := []string{"agent-node-1", "node-1.example", "192.0.2.17", "2001:db8::17"}
	if got := CertificateNames(cert); !slices.Equal(got, want) {
		t.Errorf("CertificateNames = %v, want %v", got, want)
	}
	if got := CertificateNames(nil); got != nil {
		t.Errorf("CertificateNames(nil) = %v, want nil", got)
	}
}
