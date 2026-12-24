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

// A node certificate the deploy issues carries the configured SPIFFE trust
// domain, as every other issuance path does.

package service

import (
	"context"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/deploy"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

func TestFleetDeploy_IssueNodeCert_CarriesTheSPIFFETrustDomain(t *testing.T) {
	issuer, err := NewXKMSFleetNodeCertIssuer(xkmsca.New(t, "Deploy SPIFFE Root CA"))
	if err != nil {
		t.Fatalf("NewXKMSFleetNodeCertIssuer: %v", err)
	}
	svc := NewFleetDeployService(FleetDeployServiceDeps{
		CertIssuer:        issuer,
		SPIFFETrustDomain: testAgentTrustDomain,
	}).(*fleetDeployService)

	issued, err := svc.issueNodeCert(context.Background(), &deploy.Spec{Tenant: testAgentTenant, Host: "node-9.example"})
	if err != nil {
		t.Fatalf("issueNodeCert: %v", err)
	}
	defer issued.PrivateKey.Destroy()
	leaf := issued.ParsedCert
	if len(leaf.URIs) == 0 {
		t.Fatal("the deploy-issued node certificate carries no SPIFFE URI SAN")
	}
	// The certificate names its tenant as the SPIFFE trust domain.
	if got := leaf.URIs[0].String(); !strings.HasPrefix(got, "spiffe://"+testAgentTenant+"/svc/") {
		t.Fatalf("URI SAN %q is not a service name of tenant %q", got, testAgentTenant)
	}
}
