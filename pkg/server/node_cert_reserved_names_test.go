//go:build !integration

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

// The server's node certificates (the embedded node's and every session's)
// never carry the control plane's names, nor the host or identity of another
// registered node.

package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// controlPlaneTLS returns a server TLS configuration whose certificate is
// named control.example and localhost.
func controlPlaneTLS(t *testing.T) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject:      pkix.Name{CommonName: "control.example"},
		DNSNames:     []string{"control.example", "localhost"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
}

// reservedNamesServer returns a server serving controlPlaneTLS with two nodes
// registered in tenant "acme".
func reservedNamesServer(t *testing.T) *Server {
	t.Helper()
	registry := orchestration.NewFleetRegistry(orchestration.NewMemoryTaskKV())
	for _, node := range []*fleetregistry.FleetNode{
		{ID: "n1", Host: "node-1.example:7443", Metadata: map[string]string{fleetregistry.FleetNodePrincipalMetadataKey: "agent-node-1"}},
		{ID: "n2", Host: "node-2.example:7443", Metadata: map[string]string{fleetregistry.FleetNodePrincipalMetadataKey: "agent-node-2"}},
	} {
		node.TenantID, node.Name, node.NodeType, node.Status = "acme", node.ID, "worker", fleetregistry.FleetNodeStatusRunning
		if err := registry.RegisterFleetNode(context.Background(), node); err != nil {
			t.Fatalf("RegisterFleetNode: %v", err)
		}
	}
	return &Server{tlsConfig: controlPlaneTLS(t), fleetRegistry: registry}
}

func TestServer_NodeCertReservedNames(t *testing.T) {
	s := reservedNamesServer(t)
	got, err := s.nodeCertReservedNames(context.Background(), "acme", "agent-node-1")
	if err != nil {
		t.Fatalf("nodeCertReservedNames: %v", err)
	}
	want := []string{"control.example", "localhost", "agent-node-2", "node-2.example"}
	if !slices.Equal(got, want) {
		t.Errorf("reserved = %q, want %q", got, want)
	}
}

func TestServer_NodeCertReservedNames_NameTakenIsRefused(t *testing.T) {
	s := reservedNamesServer(t)
	issuer, err := service.NewXKMSFleetNodeCertIssuer(xkmsca.New(t, "Server Reserved Names Root CA"))
	if err != nil {
		t.Fatalf("NewXKMSFleetNodeCertIssuer: %v", err)
	}
	// A taken extra name or identity is asked for by name: refused. (A taken
	// hostname is left out: TestServer_NodeCertReservedNames_TakenHostnameLeftOut.)
	for _, tc := range []struct {
		name  string
		host  string
		cn    string
		extra []string
		taken string
	}{
		{"extra another node's identity", "node-3.example", "", []string{"agent-node-2"}, "agent-node-2"},
		{"extra another node's host", "node-3.example", "", []string{"node-2.example"}, "node-2.example"},
		{"extra the control plane's name", "node-3.example", "", []string{"control.example"}, "control.example"},
		{"identity the control plane's name", "node-4.example", "control.example", nil, "control.example"},
		{"identity localhost", "node-4.example", "localhost", nil, "localhost"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			self := tc.cn
			if self == "" {
				self = "agent-" + tc.host
			}
			reserved, err := s.nodeCertReservedNames(context.Background(), "acme", self)
			if err != nil {
				t.Fatalf("nodeCertReservedNames: %v", err)
			}
			issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &service.FleetNodeCertificateRequest{
				TenantID: "acme", Hostname: tc.host, ExtraDNSNames: tc.extra, ReservedNames: reserved,
				Subject: service.FleetNodeCertificateSubject{CommonName: tc.cn},
			})
			if issued != nil {
				issued.PrivateKey.Destroy()
				t.Fatal("a certificate was issued for a taken name")
			}
			var taken *service.FleetNodeCertNameTakenError
			if !errors.As(err, &taken) || taken.Name != tc.taken {
				t.Fatalf("err = %v, want *FleetNodeCertNameTakenError for %q", err, tc.taken)
			}
		})
	}
}

// A node deployed on a host whose name is taken (the control plane's own
// host, as with --local, or another node's) is issued a certificate without
// that name: the node link verifies it by its identity, which it carries.
func TestServer_NodeCertReservedNames_TakenHostnameLeftOut(t *testing.T) {
	s := reservedNamesServer(t)
	issuer, err := service.NewXKMSFleetNodeCertIssuer(xkmsca.New(t, "Server Reserved Hostname Root CA"))
	if err != nil {
		t.Fatalf("NewXKMSFleetNodeCertIssuer: %v", err)
	}
	for _, host := range []string{"control.example", "localhost", "node-2.example"} {
		t.Run(host, func(t *testing.T) {
			self := "agent-" + host
			reserved, err := s.nodeCertReservedNames(context.Background(), "acme", self)
			if err != nil {
				t.Fatalf("nodeCertReservedNames: %v", err)
			}
			issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &service.FleetNodeCertificateRequest{
				TenantID: "acme", Hostname: host, ReservedNames: reserved,
			})
			if err != nil {
				t.Fatalf("IssueFleetNodeCertificate on the taken host %q: %v", host, err)
			}
			defer issued.PrivateKey.Destroy()
			names := issued.ParsedCert.DNSNames
			if slices.Contains(names, host) {
				t.Errorf("DNS names = %q, want the taken hostname %q left out", names, host)
			}
			if !slices.Contains(names, self) {
				t.Errorf("DNS names = %q, want the identity %q", names, self)
			}
		})
	}
}

// A session certificate is for client authentication only: it carries
// clientAuth alone and no DNS name, so it can never serve TLS or answer for a
// name the control plane or a registered node answers to.
func TestAgentMCPPresetResolver_SessionCertificateIsClientOnly(t *testing.T) {
	issuer, err := service.NewXKMSFleetNodeCertIssuer(xkmsca.New(t, "Session Client Only Root CA"))
	if err != nil {
		t.Fatalf("NewXKMSFleetNodeCertIssuer: %v", err)
	}
	store, _ := newSessionIdentityStore(t)
	r, err := NewAgentMCPPresetResolver(AgentMCPPresetResolverConfig{
		Issuer:            issuer,
		Identities:        staticIdentityStore(store),
		EndpointURL:       "https://127.0.0.1:11443/mcp",
		Hostname:          "host-1",
		DefaultTenant:     "system",
		SPIFFETrustDomain: testTrustDomain,
		Logger:            makeNoopLogger(),
	})
	if err != nil {
		t.Fatalf("NewAgentMCPPresetResolver: %v", err)
	}
	_, env, cleanup, err := r.Resolve(context.Background(), "ses-1", "tenant-7")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	defer cleanup()
	cert := parseCertFile(t, env[mcpCertEnvVar])
	if !slices.Equal(cert.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}) {
		t.Errorf("ExtKeyUsage = %v, want client auth only", cert.ExtKeyUsage)
	}
	if len(cert.UnknownExtKeyUsage) != 0 {
		t.Errorf("UnknownExtKeyUsage = %v, want none", cert.UnknownExtKeyUsage)
	}
	if len(cert.DNSNames) != 0 || len(cert.IPAddresses) != 0 {
		t.Errorf("the session certificate names %q %v, want no DNS or IP name", cert.DNSNames, cert.IPAddresses)
	}
	if cert.Subject.CommonName != "agent-ses-1" {
		t.Errorf("CommonName = %q, want agent-ses-1", cert.Subject.CommonName)
	}
}
