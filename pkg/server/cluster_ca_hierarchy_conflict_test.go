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

package server

import (
	"crypto/x509"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAdoptStagedClusterCACerts_EnrolledConflictStoresNothing: the staged
// set and the hierarchy the enrollment delivered name different
// intermediates. The conflict refuses start-up before anything staged is
// stored.
func TestAdoptStagedClusterCACerts_EnrolledConflictStoresNothing(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, inter := h.stagedCerts(t)
	other := h.reissueIntermediate(t, root)

	srv := writeStagedCerts(t, h, root, inter)
	_, pair := newTestSelfSigned(t, "Cluster Node")
	pair.Certificate = append(pair.Certificate, other.Raw)
	var err error
	srv.clusterEnrollment, err = newClusterEnrollmentMaterial(certPEM(root), nil, nil, &pair)
	require.NoError(t, err)

	local := newTestCertStore(t, "node")
	err = srv.adoptStagedClusterCACerts(local, h.cfg.Identity, []*x509.Certificate{root}, h.verifySigners())
	require.ErrorIs(t, err, errClusterCAHierarchyConflict)
	for _, cn := range []string{h.rootCN, h.interCN} {
		_, getErr := local.GetCertificate(cn)
		assert.True(t, isCertNotFound(getErr), "nothing staged is stored for %q: %v", cn, getErr)
	}
}

// TestAdoptEnrolledClusterCAHierarchy_SameNameDifferentCertificatesRefused:
// two candidates with the same common name that differ are a conflict;
// neither is chosen and nothing is stored.
func TestAdoptEnrolledClusterCAHierarchy_SameNameDifferentCertificatesRefused(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, inter := h.stagedCerts(t)
	other := h.reissueIntermediate(t, root)

	local := newTestCertStore(t, "joiner")
	imported, err := adoptEnrolledClusterCAHierarchy(h.cfg.Identity, []*x509.Certificate{root, inter, other}, local, []*x509.Certificate{root}, h.verifySigners())
	require.ErrorIs(t, err, errClusterCAHierarchyConflict)
	assert.False(t, imported)
	for _, cn := range []string{h.rootCN, h.interCN} {
		_, getErr := local.GetCertificate(cn)
		assert.True(t, isCertNotFound(getErr), "nothing is stored for %q: %v", cn, getErr)
	}
}
