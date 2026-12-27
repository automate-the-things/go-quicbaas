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

// Package fleetnodecert decides whether a certificate is the certificate of a
// fleet node, and which registration metadata keys belong to that
// certificate. Deploy, enrolment and heartbeat recovery all ask it, so a node
// is held to one list of checks wherever it presents its certificate.
package fleetnodecert

import (
	"crypto/x509"
	"strconv"
	"strings"
)

// MetadataPrefix prefixes the registration metadata keys the node's
// certificate fills (cert_serial, cert_cn, cert_names and the key
// thumbprint). A caller never sets one.
const MetadataPrefix = "cert_"

// CallerMetadata returns a copy of meta without the keys the certificate
// fills (MetadataPrefix). Nil when meta is nil.
func CallerMetadata(meta map[string]string) map[string]string {
	if meta == nil {
		return nil
	}
	out := make(map[string]string, len(meta))
	for k, v := range meta {
		if strings.HasPrefix(k, MetadataPrefix) {
			continue
		}
		out[k] = v
	}
	return out
}

// MemberCAFilename is the basename, inside the node's data directory, of the
// bundle deploy writes with the CA certificates of the cluster members that
// may dial the node link. The deployed daemon names it with --member-ca and
// verifies a runtime caller against it alone.
const MemberCAFilename = "member-ca.crt"

// Remedy is what a refused node does: a deploy issues it a certificate that
// passes every check.
const Remedy = "redeploy the node"

// FleetNodeCertificateMisses reports what cert lacks to be the certificate of
// the fleet node principal: principal as its exact common name, clientAuth
// (the node enrols with it) and serverAuth (it serves the node link with it),
// each named explicitly in its extended key usage, and principal as a name the
// certificate verifies for, which the node-link handshake checks. It returns
// nil when nothing is missing; a nil cert misses everything.
func FleetNodeCertificateMisses(cert *x509.Certificate, principal string) []string {
	cnMiss := "common name " + principal
	nameMiss := "node identity " + principal
	if cert == nil {
		return []string{cnMiss, "clientAuth", "serverAuth", nameMiss}
	}
	var missing []string
	if principal == "" || cert.Subject.CommonName != principal {
		missing = append(missing, cnMiss)
	}
	var client, server bool
	for _, usage := range cert.ExtKeyUsage {
		switch usage {
		case x509.ExtKeyUsageClientAuth:
			client = true
		case x509.ExtKeyUsageServerAuth:
			server = true
		}
	}
	if !client {
		missing = append(missing, "clientAuth")
	}
	if !server {
		missing = append(missing, "serverAuth")
	}
	if principal == "" || cert.VerifyHostname(principal) != nil {
		missing = append(missing, nameMiss)
	}
	return missing
}

// Error refuses a certificate that is not the certificate of the fleet node
// Principal; Missing names each check it fails.
type Error struct {
	Principal string
	Missing   []string
}

// Error implements the error interface.
func (e *Error) Error() string {
	return "the certificate of fleet node " + strconv.Quote(e.Principal) + " lacks " +
		strings.Join(e.Missing, ", ") + ": " + Remedy
}

// Check returns *Error when cert is not the certificate of the fleet node
// principal (FleetNodeCertificateMisses), nil when it is.
func Check(cert *x509.Certificate, principal string) error {
	if missing := FleetNodeCertificateMisses(cert, principal); len(missing) > 0 {
		return &Error{Principal: principal, Missing: missing}
	}
	return nil
}
