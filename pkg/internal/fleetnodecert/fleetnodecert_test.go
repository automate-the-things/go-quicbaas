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

package fleetnodecert

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"
)

func TestFleetNodeCertificateMisses(t *testing.T) {
	both := []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}
	cert := func(cn string, usages []x509.ExtKeyUsage, dns ...string) *x509.Certificate {
		return &x509.Certificate{Subject: pkix.Name{CommonName: cn}, ExtKeyUsage: usages, DNSNames: dns}
	}
	cases := []struct {
		name      string
		cert      *x509.Certificate
		principal string
		want      []string
	}{
		{"node certificate", cert("node-a", both, "node-a"), "node-a", nil},
		{"ip principal", &x509.Certificate{Subject: pkix.Name{CommonName: "10.0.0.7"}, ExtKeyUsage: both, IPAddresses: []net.IP{net.ParseIP("10.0.0.7")}}, "10.0.0.7", nil},
		{"nil certificate", nil, "node-a", []string{"common name node-a", "clientAuth", "serverAuth", "node identity node-a"}},
		{"no serverAuth", cert("node-a", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, "node-a"), "node-a", []string{"serverAuth"}},
		{"no clientAuth", cert("node-a", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, "node-a"), "node-a", []string{"clientAuth"}},
		{"any usage is not explicit", cert("node-a", []x509.ExtKeyUsage{x509.ExtKeyUsageAny}, "node-a"), "node-a", []string{"clientAuth", "serverAuth"}},
		{"different common name", cert("node-b", both, "node-a", "node-b"), "node-a", []string{"common name node-a"}},
		{"common name differs in case", cert("Node-A", both, "node-a"), "node-a", []string{"common name node-a"}},
		{"principal not a name", cert("node-a", both, "other.example"), "node-a", []string{"node identity node-a"}},
		{"empty principal", cert("", both), "", []string{"common name ", "node identity "}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FleetNodeCertificateMisses(tc.cert, tc.principal); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("FleetNodeCertificateMisses = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	ok := &x509.Certificate{
		Subject:     pkix.Name{CommonName: "node-a"},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{"node-a"},
	}
	if err := Check(ok, "node-a"); err != nil {
		t.Fatalf("Check of a node certificate: %v", err)
	}
	err := Check(&x509.Certificate{Subject: pkix.Name{CommonName: "node-a"}, DNSNames: []string{"node-a"}}, "node-a")
	var refused *Error
	if !errors.As(err, &refused) || !reflect.DeepEqual(refused.Missing, []string{"clientAuth", "serverAuth"}) {
		t.Fatalf("Check without usages = %v, want both usages missing", err)
	}
	if !strings.Contains(err.Error(), Remedy) {
		t.Fatalf("the refusal %q does not say %q", err, Remedy)
	}
}

func TestCallerMetadata(t *testing.T) {
	if got := CallerMetadata(nil); got != nil {
		t.Fatalf("CallerMetadata(nil) = %v, want nil", got)
	}
	in := map[string]string{"backends": "claude", "cert_cn": "forged", "cert_spki": "forged", "zone": "a"}
	got := CallerMetadata(in)
	want := map[string]string{"backends": "claude", "zone": "a"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CallerMetadata = %v, want %v", got, want)
	}
	if _, kept := in["cert_cn"]; !kept {
		t.Fatal("CallerMetadata changed its argument")
	}
}
