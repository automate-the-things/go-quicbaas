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

package service

import (
	"context"
	"crypto/x509"
	"errors"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"
)

// mutatingCertIssuer issues the fake node identity and then lets the test
// change its parsed certificate.
type mutatingCertIssuer struct {
	fakeCertIssuer
	mutate func(cert *x509.Certificate)
}

func (m *mutatingCertIssuer) IssueFleetNodeCertificate(ctx context.Context, req *FleetNodeCertificateRequest) (*IssuedFleetNodeCertificate, error) {
	issued, err := m.fakeCertIssuer.IssueFleetNodeCertificate(ctx, req)
	if err != nil {
		return nil, err
	}
	m.mutate(issued.ParsedCert)
	return issued, nil
}

func certCheckService(issuer FleetNodeCertIssuer) (*fleetDeployService, *fakeUploader, *fakeFileUploader) {
	up := &fakeUploader{}
	files := newFakeFileUploader()
	svc := &fleetDeployService{
		ssh:         &fakeDialer{},
		upload:      up,
		files:       files,
		systemd:     &fakeSystemd{},
		nohup:       &fakeNohup{},
		renderer:    fakeRenderer{},
		node:        &fakeNode{},
		certIssuer:  issuer,
		now:         time.Now,
		sleep:       func(ctx context.Context, d time.Duration) error { return nil },
		resolveHome: func(ctx context.Context, sess sshSession) (string, error) { return "/home/deploy", nil },
	}
	return svc, up, files
}

// Deploy refuses an issued certificate that lacks the node identity as its
// common name, clientAuth, serverAuth or the node identity as a name the node
// link verifies, with *FleetNodeCertCheckError naming the miss and saying
// redeploy the node, and installs nothing.
func TestDeploy_RefusesCertificateTheNodeLinkCannotUse(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(cert *x509.Certificate)
		missing []string
	}{
		{
			name: "no clientAuth",
			mutate: func(cert *x509.Certificate) {
				cert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
			},
			missing: []string{"clientAuth"},
		},
		{
			name: "no serverAuth",
			mutate: func(cert *x509.Certificate) {
				cert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
			},
			missing: []string{"serverAuth"},
		},
		{
			name: "another node's name",
			mutate: func(cert *x509.Certificate) {
				cert.Subject.CommonName = "agent-other.example.com"
				cert.DNSNames = []string{"other.example.com", "agent-other.example.com"}
			},
			missing: []string{"common name agent-remote.example.com", "node identity agent-remote.example.com"},
		},
		{
			name: "a different common name",
			mutate: func(cert *x509.Certificate) {
				cert.Subject.CommonName = "agent-other.example.com"
			},
			missing: []string{"common name agent-remote.example.com"},
		},
		{
			// The node-link handshake verifies the identity as a name the
			// certificate answers to, which a common name alone is not.
			name: "identity in the common name only",
			mutate: func(cert *x509.Certificate) {
				cert.DNSNames = []string{"remote.example.com"}
			},
			missing: []string{"node identity agent-remote.example.com"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, up, files := certCheckService(&mutatingCertIssuer{mutate: tc.mutate})
			spec := validSpec()
			spec.SkipPreflight = true

			_, err := svc.Deploy(acmeCtx, spec)
			var checkErr *FleetNodeCertCheckError
			if !errors.As(err, &checkErr) {
				t.Fatalf("err = %v, want *FleetNodeCertCheckError", err)
			}
			if !slices.Equal(checkErr.Missing, tc.missing) {
				t.Fatalf("Missing = %q, want %q", checkErr.Missing, tc.missing)
			}
			if !strings.Contains(err.Error(), "redeploy the node") {
				t.Fatalf("err = %q, want it to say redeploy the node", err)
			}
			if checkErr.Identity != "agent-remote.example.com" {
				t.Fatalf("Identity = %q, want agent-remote.example.com", checkErr.Identity)
			}
			if up.calls != 0 {
				t.Fatalf("binary uploaded %d times from a refused certificate", up.calls)
			}
			if len(files.files) != 0 {
				t.Fatalf("files written from a refused certificate: %d", len(files.files))
			}
		})
	}
}

// Deploy installs a certificate carrying clientAuth, serverAuth and the node
// identity.
func TestDeploy_InstallsCertificateTheNodeLinkCanUse(t *testing.T) {
	svc, _, files := certCheckService(&fakeCertIssuer{})
	spec := validSpec()
	spec.SkipPreflight = true

	if _, err := svc.Deploy(acmeCtx, spec); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if len(files.files) == 0 {
		t.Fatal("no identity files written for a good certificate")
	}
}

// checkNodeCert reports every miss at once, and a certificate with no parsed
// form as missing all four.
func TestCheckNodeCert_NamesEveryMiss(t *testing.T) {
	spec := validSpec()
	bare := &x509.Certificate{SerialNumber: big.NewInt(1)}
	err := checkNodeCert(spec, &IssuedFleetNodeCertificate{ParsedCert: bare})
	var checkErr *FleetNodeCertCheckError
	if !errors.As(err, &checkErr) {
		t.Fatalf("err = %v, want *FleetNodeCertCheckError", err)
	}
	want := []string{"common name agent-remote.example.com", "clientAuth", "serverAuth", "node identity agent-remote.example.com"}
	if !slices.Equal(checkErr.Missing, want) {
		t.Fatalf("Missing = %q, want %q", checkErr.Missing, want)
	}
	if err := checkNodeCert(spec, &IssuedFleetNodeCertificate{}); !errors.As(err, &checkErr) || !slices.Equal(checkErr.Missing, want) {
		t.Fatalf("no parsed certificate: err = %v", err)
	}
	good := nodeLinkTestCert(big.NewInt(2), "agent-remote.example.com")
	if err := checkNodeCert(spec, &IssuedFleetNodeCertificate{ParsedCert: good}); err != nil {
		t.Fatalf("good certificate: %v", err)
	}
}
