//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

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
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	clustercasdk "github.com/jeremyhahn/go-xkms/sdk/go/clusterca"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// newRESTCAUpdateTestServer returns a server whose lazy REST build is
// allowed and that has adopted first.
func newRESTCAUpdateTestServer(t *testing.T, first xkmssdk.TrustedCA) *Server {
	t.Helper()
	s := newClientCATestServer(t, true)
	s.caWired.Store(true)
	s.quicBaaSService = testutil.NewMockQuicBaaS()
	s.iamReady.Store(true)
	if err := s.UpdateCA(first); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	return s
}

// restSignedLeaf posts a CSR to rs's /api/v1/xkms/ca/sign handler and
// returns the certificate_pem of its typed answer, after checking it holds
// the CSR's key; the caller checks its issuer.
func restSignedLeaf(t *testing.T, rs *restapi.Server) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "alice"},
	}, key)
	if err != nil {
		t.Fatalf("create csr: %v", err)
	}
	payload, err := json.Marshal(&xkmstransport.SignCSRRequest{
		CSRPEM:   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}),
		Profile:  "client",
		TenantID: "tenant-a",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/xkms/ca/sign", bytes.NewReader(payload))
	r = r.WithContext(tenantctx.WithTenant(r.Context(), "tenant-a"))
	w := httptest.NewRecorder()
	rs.HandleXKMSSignCSR(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("sign: status %d; body=%s", w.Code, w.Body.String())
	}
	var resp xkmstransport.SignCSRResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode the sign response: %v", err)
	}
	block, rest := pem.Decode(resp.CertificatePEM)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		t.Fatalf("certificate_pem is not one certificate: %s", w.Body.String())
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse the signed certificate: %v", err)
	}
	if !key.PublicKey.Equal(leaf.PublicKey) {
		t.Fatal("the signed certificate does not hold the CSR's key")
	}
	return leaf
}

// restLeafSignedBy reports whether ca's bundle verifies leaf.
func restLeafSignedBy(t *testing.T, leaf *x509.Certificate, ca xkmssdk.TrustedCA) bool {
	t.Helper()
	pool, err := ca.CABundleCertPool()
	if err != nil {
		t.Fatalf("CABundleCertPool: %v", err)
	}
	_, err = leaf.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	return err == nil
}

// TestRESTCA_SignsWithTheCAUpdateCAAdopted builds the module REST server
// under one CA, replaces the CA with UpdateCA, and checks that the REST sign
// handler then signs with the new CA.
func TestRESTCA_SignsWithTheCAUpdateCAAdopted(t *testing.T) {
	first := xkmsca.New(t, "REST CA first "+t.Name())
	next := xkmsca.New(t, "REST CA next "+t.Name())
	s := newRESTCAUpdateTestServer(t, first)

	rs := s.ModuleRESTServer()
	if rs == nil {
		t.Fatal("ModuleRESTServer built no server")
	}
	if leaf := restSignedLeaf(t, rs); !restLeafSignedBy(t, leaf, first) {
		t.Fatal("before UpdateCA the REST sign handler did not sign with the adopted CA")
	}

	if err := s.UpdateCA(next); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	leaf := restSignedLeaf(t, rs)
	if restLeafSignedBy(t, leaf, first) {
		t.Fatal("after UpdateCA the REST sign handler signed with the replaced CA")
	}
	if !restLeafSignedBy(t, leaf, next) {
		t.Fatal("after UpdateCA the REST sign handler did not sign with the adopted CA")
	}
}

// TestRESTCA_LazyBuildRacingUpdateCA_TPMKEK builds the module REST server on
// first use, under the tpm-kek cluster CA key strategy, while UpdateCA
// replaces the CA. Run under -race it checks that the build reads the CA
// only through clientCASnapshot, and that once both are done the REST sign
// handler signs with the last CA.
func TestRESTCA_LazyBuildRacingUpdateCA_TPMKEK(t *testing.T) {
	cas := make([]xkmssdk.TrustedCA, 4)
	for i := range cas {
		cas[i] = xkmsca.New(t, fmt.Sprintf("REST CA race %d %s", i, t.Name()))
	}
	s := newRESTCAUpdateTestServer(t, cas[0])
	strategy, err := clustercasdk.NewClusterCAKeyStrategy(clustercasdk.KeyStrategyTPMKEK)
	if err != nil {
		t.Fatalf("NewClusterCAKeyStrategy: %v", err)
	}
	if _, ok := clustercasdk.EnrollmentSecretStrategyOf(strategy); !ok {
		t.Fatal("the tpm-kek strategy delivers no enrollment material")
	}
	s.clusterCAKeyStrategy = strategy

	// UpdateCA rotates through the CAs for as long as the build runs, so
	// every read the build makes falls inside a rotation.
	var rotator sync.WaitGroup
	done := make(chan struct{})
	rotator.Add(1)
	go func() {
		defer rotator.Done()
		for i := 1; ; i++ {
			select {
			case <-done:
				return
			default:
			}
			if err := s.UpdateCA(cas[i%(len(cas)-1)]); err != nil {
				t.Errorf("UpdateCA: %v", err)
				return
			}
		}
	}()
	rs := s.ModuleRESTServer()
	close(done)
	rotator.Wait()
	if rs == nil {
		t.Fatal("ModuleRESTServer built no server")
	}

	last := cas[len(cas)-1]
	if err := s.UpdateCA(last); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	if leaf := restSignedLeaf(t, rs); !restLeafSignedBy(t, leaf, last) {
		t.Fatal("the REST sign handler does not sign with the last CA UpdateCA adopted")
	}
}
