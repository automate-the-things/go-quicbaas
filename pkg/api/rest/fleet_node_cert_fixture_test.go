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
	"crypto/x509"
	"net"
)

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
