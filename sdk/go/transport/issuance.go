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

import "strings"

// certificateIssuance names, per service, the methods that mint certificates.
var certificateIssuance = map[string]map[string]bool{
	"TrustedCA":   {"SignCSR": true, "IssueCertificate": true},
	"TCGCA":       {"IssueEKCertificate": true, "IssueAKCertificate": true, "SignTCGCSR": true, "EnrollDevice": true},
	"Certificate": {"SignCSR": true, "IssueCertificate": true, "CrossSign": true, "IssueDeviceIdentity": true},
}

// IsCertificateIssuance reports whether a call mints a certificate. Such a
// call is not idempotent and the server does not deduplicate it, so a
// transport returns its first failure: after a timeout or a lost connection
// the certificate may exist, and a retry would mint another.
func IsCertificateIssuance(service, method string) bool {
	return certificateIssuance[strings.TrimPrefix(service, "quicbaas.")][method]
}
