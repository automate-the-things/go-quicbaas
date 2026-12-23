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

package fleet

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
)

// oidNodeLinkControlPlane marks a certificate the control plane dials the
// node link with. A cluster member's CA writes it only into the credential it
// mints for itself in-process: a certificate signing request cannot carry it
// into an issued certificate, so no enrolled node, session or agent
// certificate holds it, whatever names that certificate carries.
var oidNodeLinkControlPlane = asn1.ObjectIdentifier{2, 25, 3651, 1677, 1}

// nullValue is the DER encoding of ASN.1 NULL, the marker's value.
var nullValue = []byte{0x05, 0x00}

// NodeLinkControlPlaneExtension is the non-critical extension that makes a
// certificate the control plane's node-link client credential. Only a
// cluster member's own CA adds it, to the credential it issues itself.
func NodeLinkControlPlaneExtension() pkix.Extension {
	return pkix.Extension{Id: oidNodeLinkControlPlane, Value: append([]byte(nil), nullValue...)}
}

// IsNodeLinkControlPlaneCertificate reports whether a certificate carries the
// control plane's node-link marker and may authenticate as a TLS client.
func IsNodeLinkControlPlaneCertificate(leaf *x509.Certificate) bool {
	if leaf == nil {
		return false
	}
	marked := false
	for _, ext := range leaf.Extensions {
		if ext.Id.Equal(oidNodeLinkControlPlane) {
			marked = true
			break
		}
	}
	if !marked {
		return false
	}
	if len(leaf.ExtKeyUsage) == 0 && len(leaf.UnknownExtKeyUsage) == 0 {
		return true
	}
	for _, usage := range leaf.ExtKeyUsage {
		if usage == x509.ExtKeyUsageClientAuth || usage == x509.ExtKeyUsageAny {
			return true
		}
	}
	return false
}
