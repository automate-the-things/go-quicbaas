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

package rest

import (
	"context"
	"crypto/x509"
	"net"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// recordedFleetNodeCerts stands in for the fleet node registry the CA's sign
// path records into: the tests' CA fixtures record every fleet node
// certificate they sign here, keyed by tenant and SPKI thumbprint.
var recordedFleetNodeCerts sync.Map

func fleetNodeCertRecordKey(tenantID string, cert *x509.Certificate) string {
	return tenantID + "|" + qrdbsdk.ComputeSPKIThumbprint(cert)
}

// recordTestFleetNodeCert records cert as a fleet node certificate of
// tenantID, as the CA sign path does when it signs one.
func recordTestFleetNodeCert(tenantID string, cert *x509.Certificate) {
	recordedFleetNodeCerts.Store(fleetNodeCertRecordKey(tenantID, cert), struct{}{})
}

// fleetTestClusterTrustDomain is the cluster SPIFFE trust domain the fleet
// node certificates of these tests are issued under. No tenant of these tests
// equals it.
const fleetTestClusterTrustDomain = "cluster.test"

// asFleetNodeCert completes tmpl as a fleet node certificate: clientAuth and
// serverAuth in its extended key usage and its common name as a name it
// verifies for.
func asFleetNodeCert(tmpl *x509.Certificate) *x509.Certificate {
	tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}
	cn := tmpl.Subject.CommonName
	if ip := net.ParseIP(cn); ip != nil {
		tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
	} else if cn != "" {
		tmpl.DNSNames = append(tmpl.DNSNames, cn)
	}
	return tmpl
}

// issueFleetNodePeerCert issues a fleet node certificate for tenantID through
// the control plane's own issuer over a real go-xkms CA, so the certificate
// is one production can hold: the CA stamps the tenant as its only OU and
// names it spiffe://<tenant>/svc/<cn>. org overrides the Organization, which
// the issuer otherwise sets to the tenant.
func issueFleetNodePeerCert(t *testing.T, tenantID, org, cn string) *x509.Certificate {
	t.Helper()
	return issueFleetNodePeerCertIn(t, fleetTestClusterTrustDomain, tenantID, org, cn)
}

// issueFleetNodePeerCertIn is issueFleetNodePeerCert under trustDomain; an
// empty trustDomain issues without a SPIFFE SAN, as the issuer does for a
// deployment that configures none.
func issueFleetNodePeerCertIn(t *testing.T, trustDomain, tenantID, org, cn string) *x509.Certificate {
	t.Helper()
	issuer, err := service.NewXKMSFleetNodeCertIssuer(testca.NewCAService(t, "fleet node test CA").TrustedCA())
	require.NoError(t, err)
	issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &service.FleetNodeCertificateRequest{
		TenantID:          tenantID,
		Hostname:          cn,
		Subject:           service.FleetNodeCertificateSubject{CommonName: cn, Organization: org},
		SPIFFETrustDomain: trustDomain,
	})
	require.NoError(t, err)
	issued.PrivateKey.Destroy()
	// The control plane's CA records every fleet node certificate it signs.
	recordTestFleetNodeCert(tenantID, issued.ParsedCert)
	return issued.ParsedCert
}

// caSignedFleetNodeCert signs a fleet node certificate for tenantID with a real
// go-xkms CA from a request naming exactly subject, with the issuer's extended
// key usages and SPIFFE kind, for a subject the issuer itself never requests
// (no Organization).
func caSignedFleetNodeCert(t *testing.T, tenantID string, subject xkmssdk.TrustedCASubject) *x509.Certificate {
	t.Helper()
	cert := caSignedFleetNodeCertOfKind(t, tenantID, subject, qrdbsdk.SpiffeKindService)
	// The control plane's CA records every fleet node certificate it signs.
	recordTestFleetNodeCert(tenantID, cert)
	return cert
}

// caSignedFleetNodeCertOfKind is caSignedFleetNodeCert with the SPIFFE kind
// given, and records nothing.
func caSignedFleetNodeCertOfKind(t *testing.T, tenantID string, subject xkmssdk.TrustedCASubject, kind string) *x509.Certificate {
	t.Helper()
	return caSignedFleetNodeCertNamed(t, tenantID, subject, kind, subject.CommonName)
}

// caSignedFleetNodeCertNamed is caSignedFleetNodeCertOfKind with the SPIFFE
// name given apart from the common name, for a common name the CA would not
// accept as a SPIFFE path segment.
func caSignedFleetNodeCertNamed(t *testing.T, tenantID string, subject xkmssdk.TrustedCASubject, kind, spiffeName string) *x509.Certificate {
	t.Helper()
	ca := testca.NewCAService(t, "fleet node test CA").TrustedCA()
	signer, _, err := dbxkms.GenerateRequesterKey(dbxkms.KeyAlgorithmECDSAP256)
	require.NoError(t, err)
	csrPEM, err := xkmssdk.CreateCSRWithKey(&xkmssdk.TrustedCACertificateRequest{
		Subject: subject,
		SANS:    &xkmssdk.TrustedCASubjectAlternativeNames{DNS: []string{subject.CommonName}},
	}, signer)
	require.NoError(t, err)
	cert, err := ca.SignCSR(context.Background(), csrPEM, &xkmssdk.TrustedCASignOptions{
		ExtKeyUsage:       service.FleetNodeCertExtKeyUsages(),
		TenantID:          tenantID,
		SPIFFETrustDomain: fleetTestClusterTrustDomain,
		SPIFFEKind:        kind,
		SPIFFEName:        spiffeName,
	})
	require.NoError(t, err)
	return cert
}
