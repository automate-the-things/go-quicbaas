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
	"crypto/x509"
	"testing"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// A fleet node certificate requested by the fleet node profile through the CA
// service of a server whose CA is adopted verifies both as a client (it
// enrols) and as a server (it serves the node link).
func TestFleetNodeProfile_SignsForBothUsages(t *testing.T) {
	s := newClientCATestServer(t, true)
	adapter, err := newCAServiceAdapter(s.xkmsCA)
	if err != nil {
		t.Fatalf("newCAServiceAdapter: %v", err)
	}
	resp, err := adapter.SignCSR(context.Background(), &xkmstransport.SignCSRRequest{
		CSRPEM:       newCSR(t, "agent-node-profile"),
		Profile:      service.FleetNodeCertProfile,
		ValidityDays: 30,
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
	s := newClientCATestServer(t, true)
	if err := s.registerFleetNodeProfile(); err != nil {
		t.Fatalf("second registration: %v", err)
	}
}
