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
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"fmt"
)

// pemBegin opens every PEM block.
const pemBegin = "-----BEGIN "

// MemberCABundleError reports why a member-CA bundle is not usable.
type MemberCABundleError struct {
	Reason string
}

// Error implements the error interface.
func (e *MemberCABundleError) Error() string { return e.Reason }

// CheckMemberCABundle reports whether bundle is a nonempty set of PEM-encoded
// CA certificates and nothing else. Every block is a CERTIFICATE without PEM
// headers that parses, is marked a CA and, when it carries a key usage, allows
// certificate signing. Only white space may stand outside the blocks. One bad
// block refuses the whole bundle: a reader that passed over it would take an
// incomplete set for a complete one.
func CheckMemberCABundle(bundle []byte) error {
	rest := bytes.TrimSpace(bundle)
	if len(rest) == 0 {
		return &MemberCABundleError{Reason: "it holds no CA certificate"}
	}
	for n := 1; len(rest) != 0; n++ {
		if !bytes.HasPrefix(rest, []byte(pemBegin)) {
			return &MemberCABundleError{Reason: fmt.Sprintf("it holds text outside its certificates, before block %d", n)}
		}
		block, next := pem.Decode(rest)
		// Decode passes over a block it cannot read and returns a later one.
		if block == nil || bytes.Count(rest[:len(rest)-len(next)], []byte(pemBegin)) != 1 {
			return &MemberCABundleError{Reason: fmt.Sprintf("block %d is not a readable PEM block", n)}
		}
		if block.Type != "CERTIFICATE" {
			return &MemberCABundleError{Reason: fmt.Sprintf("block %d is a %q, not a CERTIFICATE", n, block.Type)}
		}
		if len(block.Headers) != 0 {
			return &MemberCABundleError{Reason: fmt.Sprintf("certificate %d carries PEM headers", n)}
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return &MemberCABundleError{Reason: fmt.Sprintf("certificate %d does not parse: %v", n, err)}
		}
		if !cert.BasicConstraintsValid || !cert.IsCA {
			return &MemberCABundleError{Reason: fmt.Sprintf("not every block is a CA certificate: certificate %d (%q) is not", n, cert.Subject.String())}
		}
		if cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0 {
			return &MemberCABundleError{Reason: fmt.Sprintf("the key usage of certificate %d (%q) does not allow certificate signing", n, cert.Subject.String())}
		}
		rest = bytes.TrimSpace(next)
	}
	return nil
}
