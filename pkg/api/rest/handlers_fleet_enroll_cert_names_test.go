//go:build rest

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

package rest

import (
	"crypto/x509"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// The registration records the names the certificate answers to besides its
// common name, which the registry checks for a collision.
func TestMergeRegisterMetadata_RecordsTheCertificateNames(t *testing.T) {
	t.Parallel()

	cert := agentOAuthSignedPeerCert(t, "acme", "agent01")
	cert.DNSNames = []string{"node-1.example", " ", "agent01"}
	cert.IPAddresses = []net.IP{net.ParseIP("198.51.100.7")}
	meta := mergeRegisterMetadata(&fleetEnrollRequest{Hostname: "agent01"}, cert)

	assert.Equal(t, "node-1.example,agent01,198.51.100.7", meta[orchestration.FleetNodeCertNamesMetadataKey])
}

// A certificate with no DNS name or IP address records no certificate names.
func TestFleetNodeCertAltNames_None(t *testing.T) {
	t.Parallel()

	assert.Empty(t, fleetNodeCertAltNames(&x509.Certificate{}))
	meta := mergeRegisterMetadata(&fleetEnrollRequest{Hostname: "agent01"}, nil)
	assert.NotContains(t, meta, orchestration.FleetNodeCertNamesMetadataKey)
}
