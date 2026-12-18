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
	"os"
	"path/filepath"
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

// TestSealedListener_DamagedGeneratedAPIKeyRefused: a restarted node whose
// generated API key cannot be loaded refuses to start with an error naming
// the key file, and never serves its enrollment certificate instead.
func TestSealedListener_DamagedGeneratedAPIKeyRefused(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, keyFile string){
		"corrupt": func(t *testing.T, keyFile string) {
			require.NoError(t, os.WriteFile(keyFile, []byte("not a key"), 0o600))
		},
		"missing": func(t *testing.T, keyFile string) {
			require.NoError(t, os.Remove(keyFile))
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newSealedListenerTestServer(t)
			require.NotNil(t, srv.clusterEnrollment, "the node holds an enrollment certificate")
			srv.config.Security.TLSCertFile, srv.config.Security.TLSKeyFile = "", ""
			apiCert, apiPair := newTestSelfSigned(t, "Generated API")
			certFile, keyFile := srv.generatedAPICertificatePaths()
			require.NoError(t, os.MkdirAll(filepath.Dir(certFile), 0o700))
			writeTestPair(t, filepath.Dir(certFile), "server", apiCert, apiPair)
			damage(t, keyFile)

			err := srv.deferClusterCAUntilUnseal()
			require.Error(t, err, "a damaged generated key pair refuses start-up")
			assert.Contains(t, err.Error(), keyFile, "the error names the key file")
			assert.Nil(t, srv.sealedTLSConfig, "nothing is served")
		})
	}
}
