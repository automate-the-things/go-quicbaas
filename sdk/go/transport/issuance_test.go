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

package transport

import "testing"

func TestIsCertificateIssuance(t *testing.T) {
	for _, tc := range []struct {
		service, method string
		want            bool
	}{
		{"quicbaas.TrustedCA", "SignCSR", true},
		{"TrustedCA", "IssueCertificate", true},
		{"quicbaas.TCGCA", "EnrollDevice", true},
		{"quicbaas.Certificate", "IssueDeviceIdentity", true},
		{"quicbaas.TrustedCA", "IsRevoked", false},
		{"quicbaas.TrustedCA", "RevokeCertificate", false},
		{"quicbaas.KV", "SignCSR", false},
		{"quicbaas.Trust", "SignCSR", false},
		{"quicbaas.CertificateAuthorityFoo", "RevokeCertificate", false},
	} {
		if got := IsCertificateIssuance(tc.service, tc.method); got != tc.want {
			t.Errorf("IsCertificateIssuance(%q, %q) = %v, want %v", tc.service, tc.method, got, tc.want)
		}
	}
}

// Every spelling the gRPC and MCP transports dispatch to the CA, TCG CA or
// certificate handler is guarded: the gRPC transport takes any name that
// starts with quicbaas.TrustedCA, quicbaas.TCGCA or quicbaas.Certificate,
// and the MCP transport any name whose last component is Certificate, and
// serves the CA and TCG verbs from one table under either CA name.
func TestIsCertificateIssuance_EveryAcceptedSpelling(t *testing.T) {
	ca := []string{"quicbaas.TrustedCA", "quicbaas.TrustedCAService", "quicbaas.TrustedCA.v1", "TrustedCA",
		"quicbaas.TCGCA", "quicbaas.TCGCAService", "TCGCA"}
	caMethods := []string{"SignCSR", "IssueCertificate", "IssueEKCertificate", "IssueAKCertificate", "SignTCGCSR", "EnrollDevice"}
	certs := []string{"quicbaas.Certificate", "quicbaas.CertificateService", "quicbaas.CertificateExt", "Certificate", "client.Certificate"}
	certMethods := []string{"SignCSR", "IssueCertificate", "CrossSign", "IssueDeviceIdentity"}
	for _, group := range []struct {
		services, methods []string
	}{{ca, caMethods}, {certs, certMethods}} {
		for _, service := range group.services {
			for _, method := range group.methods {
				if !IsCertificateIssuance(service, method) {
					t.Errorf("IsCertificateIssuance(%q, %q) = false, want true", service, method)
				}
			}
			for _, read := range []string{"GetCABundle", "IsRevoked", "RevokeCertificate", "Chain"} {
				if IsCertificateIssuance(service, read) {
					t.Errorf("IsCertificateIssuance(%q, %q) = true, want false", service, read)
				}
			}
		}
	}
}
