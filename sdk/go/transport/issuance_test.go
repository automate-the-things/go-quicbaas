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
	} {
		if got := IsCertificateIssuance(tc.service, tc.method); got != tc.want {
			t.Errorf("IsCertificateIssuance(%q, %q) = %v, want %v", tc.service, tc.method, got, tc.want)
		}
	}
}
