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

// A node certificate the deploy issues carries the tenant-scoped SPIFFE SAN
// spiffe://<tenant>/svc/<name> go-qrdb authenticates under the configured
// trust domain, as every other issuance path does.

package service

import (
	"context"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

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
	if got := leaf.URIs[0].String(); !strings.HasPrefix(got, "spiffe://"+testAgentTenant+"/"+qrdbsdk.SpiffeKindService+"/") {
		t.Fatalf("URI SAN %q is not the tenant %q svc SAN", got, testAgentTenant)
	}
	tenant, err := qrdbsdk.TenantFromClientCert(leaf, testAgentTrustDomain)
	if err != nil {
		t.Fatalf("go-qrdb refuses the deploy-issued certificate under the configured trust domain %q: %v", testAgentTrustDomain, err)
	}
	if tenant != testAgentTenant {
		t.Fatalf("certificate tenant = %q, want %q", tenant, testAgentTenant)
	}
}
