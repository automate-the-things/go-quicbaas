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

// caIssuance names the methods of the re-exported go-xkms CA and TCG CA that
// mint certificates. The MCP transport serves the CA and the TCG verbs from
// one table under either CA name, so both names share the set.
var caIssuance = map[string]bool{
	"SignCSR": true, "IssueCertificate": true,
	"IssueEKCertificate": true, "IssueAKCertificate": true, "SignTCGCSR": true, "EnrollDevice": true,
}

// certificateIssuance names the methods of the certificate service that
// mint certificates.
var certificateIssuance = map[string]bool{
	"SignCSR": true, "IssueCertificate": true, "CrossSign": true, "IssueDeviceIdentity": true,
}

// IsCertificateIssuance reports whether a call mints a certificate. Such a
// call is not idempotent and the server does not deduplicate it, so a
// transport returns its first failure: after a timeout or a lost connection
// the certificate may exist, and a retry would mint another.
//
// It resolves service as the gRPC and MCP transports choose a handler, so
// every spelling they accept is guarded: a name starting with
// quicbaas.TrustedCA or quicbaas.TCGCA, or equal to TrustedCA or TCGCA, is
// the CA; a name starting with quicbaas.Certificate, or whose last
// component is Certificate, is the certificate service.
func IsCertificateIssuance(service, method string) bool {
	if isCAServiceName(service) && caIssuance[method] {
		return true
	}
	return isCertificateServiceName(service) && certificateIssuance[method]
}

// isCAServiceName reports whether a transport dispatches service to the
// re-exported go-xkms CA or TCG CA handler.
func isCAServiceName(service string) bool {
	return strings.HasPrefix(service, "quicbaas.TrustedCA") || service == "TrustedCA" ||
		strings.HasPrefix(service, "quicbaas.TCGCA") || service == "TCGCA"
}

// isCertificateServiceName reports whether a transport dispatches service to
// the certificate service handler.
func isCertificateServiceName(service string) bool {
	if strings.HasPrefix(service, "quicbaas.Certificate") {
		return true
	}
	if idx := strings.LastIndex(service, "."); idx >= 0 {
		service = service[idx+1:]
	}
	return service == "Certificate"
}
