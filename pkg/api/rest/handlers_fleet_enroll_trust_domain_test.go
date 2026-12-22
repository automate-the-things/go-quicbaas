//go:build rest

package rest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/url"
	"testing"
	"time"
)

func trustDomainTestLeaf(t *testing.T, san string) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(san)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "agent-1", OrganizationalUnit: []string{"acme"}},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		URIs:         []*url.URL{u},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

// Enrollment and heartbeat recovery refuse a trusted certificate whose
// service SAN names a SPIFFE trust domain that is neither its tenant's (each
// tenant is its own trust domain, named by the certificate's OU) nor the
// configured cluster's.
func TestAssertCertAuthenticatesInto_RefusesAForeignTrustDomain(t *testing.T) {
	const configured = "quicbaas.test"
	own := trustDomainTestLeaf(t, "spiffe://acme/svc/agent-1")
	foreign := trustDomainTestLeaf(t, "spiffe://elsewhere.test/svc/agent-1")

	if err := assertCertAuthenticatesInto(own, "acme", configured); err != nil {
		t.Fatalf("certificate from the configured domain: %v", err)
	}
	if err := assertCertAuthenticatesInto(foreign, "acme", configured); err == nil {
		t.Fatal("certificate from another trust domain was accepted")
	}

	recoverer, err := NewIAMHeartbeatRecoverer(IAMHeartbeatRecovererDeps{
		Registrar:   &recoverTestRegistrar{},
		Logger:      &recoverTestLogger{t: t},
		TrustDomain: configured,
	})
	if err != nil {
		t.Fatalf("NewIAMHeartbeatRecoverer: %v", err)
	}
	if recoverer.trustDomain != configured {
		t.Fatalf("recoverer trust domain = %q; want %q", recoverer.trustDomain, configured)
	}
}
