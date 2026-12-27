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

package iam

import (
	"crypto/x509"
	"testing"
)

// The PIV activator and the tls_client_auth authenticator read a roots
// source at each verification, so a trust set that changes while the server
// runs is the one a chain is verified against; without a pool from the
// source they keep the fixed roots.
func TestTrustedRoots_FollowTheRootsSource(t *testing.T) {
	fixed, current := x509.NewCertPool(), x509.NewCertPool()
	var served *x509.CertPool
	source := func() *x509.CertPool { return served }

	piv := &PIVActivator{roots: fixed, rootsSource: source}
	pki := NewPKIClientAuthFromSource(fixed, source, nil).(*pkiClientAuth)
	if piv.trustedRoots() != fixed || pki.trustedRoots() != fixed {
		t.Fatal("a source with no pool must keep the fixed roots")
	}
	served = current
	if piv.trustedRoots() != current {
		t.Error("the PIV activator did not read the roots source's current pool")
	}
	if pki.trustedRoots() != current {
		t.Error("tls_client_auth did not read the roots source's current pool")
	}
}
