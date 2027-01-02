//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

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

package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"net"
	"strings"
	"testing"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// A fleet node certificate requested by the fleet node profile through the CA
// service of a server whose CA is adopted verifies both as a client (it
// enrols) and as a server (it serves the node link).
func TestFleetNodeProfile_SignsForBothUsages(t *testing.T) {
	s := newClientCATestServer(t, true, "")
	adapter, err := newCAServiceAdapter(s.xkmsCA)
	if err != nil {
		t.Fatalf("newCAServiceAdapter: %v", err)
	}
	resp, err := adapter.SignCSR(context.Background(), &xkmstransport.SignCSRRequest{
		CSRPEM:       newCSR(t, "agent-node-profile"),
		Profile:      service.FleetNodeCertProfile,
		ValidityDays: 30,
		TenantID:     "acme",
	})
	if err != nil {
		t.Fatalf("SignCSR under the fleet node profile: %v", err)
	}
	leaf := parseLeaf(t, resp.CertificatePEM)

	bundle, err := s.xkmsCA.CABundle()
	if err != nil {
		t.Fatalf("CABundle: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(bundle) {
		t.Fatal("the platform CA bundle holds no certificate")
	}
	for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth} {
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
			t.Errorf("the fleet node certificate does not verify for usage %v: %v", usage, err)
		}
	}
}

// Registering the profile is idempotent: the CA is adopted again on restart.
func TestFleetNodeProfile_RegisterTwice(t *testing.T) {
	s := newClientCATestServer(t, true, "")
	if err := s.registerFleetNodeProfile(); err != nil {
		t.Fatalf("second registration: %v", err)
	}
}

// The CA refuses to sign, under the fleet node profile, a certificate that
// names the control plane, whether the name is the common name or a DNS name.
// The reserved names come from the server's own TLS certificate.
func TestFleetNodeProfile_RefusesControlPlaneNames(t *testing.T) {
	s := newClientCATestServer(t, true, "")
	reserved, err := s.controlPlaneCertNames()
	if err != nil {
		t.Fatalf("controlPlaneCertNames: %v", err)
	}
	if len(reserved) == 0 {
		t.Fatal("the test server serves no certificate names")
	}
	adapter, err := newCAServiceAdapter(s.xkmsCA)
	if err != nil {
		t.Fatalf("newCAServiceAdapter: %v", err)
	}
	for _, name := range reserved {
		for label, csr := range map[string][]byte{
			"common name": fleetNodeTestCSR(t, name, nil),
			"dns name":    fleetNodeTestCSR(t, "agent-node-profile", []string{"node.example", strings.ToUpper(name)}),
		} {
			_, err := adapter.SignCSR(context.Background(), &xkmstransport.SignCSRRequest{
				CSRPEM:       csr,
				Profile:      service.FleetNodeCertProfile,
				ValidityDays: 30,
				TenantID:     "acme",
			})
			if err == nil {
				t.Errorf("the CA signed a fleet node certificate whose %s is the control-plane name %q", label, name)
			}
		}
	}
}

// The check covers a subject alternative name extension handed to the CA
// pre-encoded, and refuses when the reserved names can not be read.
func TestFleetNodeProfile_ValidateTemplate(t *testing.T) {
	ext, err := asn1.Marshal([]asn1.RawValue{
		{Class: asn1.ClassContextSpecific, Tag: 2, Bytes: []byte("node.example")},
		{Class: asn1.ClassContextSpecific, Tag: 7, Bytes: net.ParseIP("10.0.0.9").To4()},
	})
	if err != nil {
		t.Fatalf("marshal SAN: %v", err)
	}
	tmpl := &x509.Certificate{ExtraExtensions: []pkix.Extension{{Id: oidSubjectAltName, Value: ext}}}

	p := &fleetNodeProfile{reserved: func() ([]string, error) { return []string{"10.0.0.9"}, nil }}
	var taken *orchestration.FleetNodeNameTakenError
	if err := p.ValidateTemplate(tmpl); !errors.As(err, &taken) || taken.Name != "10.0.0.9" {
		t.Fatalf("pre-encoded IP SAN: got %v, want the name taken by the control plane", err)
	}

	p.reserved = func() ([]string, error) { return []string{"control.example"}, nil }
	if err := p.ValidateTemplate(tmpl); err != nil {
		t.Fatalf("a template naming no control-plane name: %v", err)
	}

	lookup := errors.New("names unavailable")
	p.reserved = func() ([]string, error) { return nil, lookup }
	if err := p.ValidateTemplate(tmpl); !errors.Is(err, lookup) {
		t.Fatalf("unreadable reserved names: got %v, want the lookup error", err)
	}
}

// The fleet node profile refuses a template naming a wildcard, whether the
// name is in the subject, the template's SANs or a pre-encoded SAN extension,
// with or without reserved names.
func TestFleetNodeProfile_RefusesWildcardNames(t *testing.T) {
	ext, err := asn1.Marshal([]asn1.RawValue{
		{Class: asn1.ClassContextSpecific, Tag: 2, Bytes: []byte("node.example")},
		{Class: asn1.ClassContextSpecific, Tag: 2, Bytes: []byte("*.example")},
	})
	if err != nil {
		t.Fatalf("marshal SAN: %v", err)
	}
	cases := map[string]*x509.Certificate{
		"subject":          {Subject: pkix.Name{CommonName: "*.nodes.example"}},
		"template SANs":    {Subject: pkix.Name{CommonName: "agent-node"}, DNSNames: []string{"node.example", "*.example"}},
		"extra extensions": {Subject: pkix.Name{CommonName: "agent-node"}, ExtraExtensions: []pkix.Extension{{Id: oidSubjectAltName, Value: ext}}},
	}
	for label, tmpl := range cases {
		for _, reserved := range [][]string{nil, {"control.example"}} {
			p := &fleetNodeProfile{reserved: func() ([]string, error) { return reserved, nil }}
			var wildcard *fleetNodeWildcardNameError
			if err := p.ValidateTemplate(tmpl); !errors.As(err, &wildcard) {
				t.Errorf("%s with reserved %v: got %v, want the wildcard refused", label, reserved, err)
			}
		}
	}
}

func fleetNodeTestCSR(t *testing.T, cn string, dnsNames []string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: cn},
		DNSNames: dnsNames,
	}, key)
	if err != nil {
		t.Fatalf("create CSR: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
}
