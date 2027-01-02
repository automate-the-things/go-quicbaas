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

//go:build integration

package helpers

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"github.com/stretchr/testify/require"
)

const (
	// enrollTestTenant is the tenant every enrollDataPlaneUser test asks for.
	enrollTestTenant = "itest-dp-42"

	// enrollTestAdminBearer is the bearer of that tenant's admin.
	enrollTestAdminBearer = "enroll-test-admin-bearer"

	// enrollTestInvite is the invite token the fake server gives a new user.
	enrollTestInvite = "enroll-test-invite"
)

// fakeEnrollServer answers the routes enrollDataPlaneUser calls: the
// certificate signing, the user create with createStatus, and the invite
// activation. It records what each was asked, and every other request.
type fakeEnrollServer struct {
	createStatus int

	mu          sync.Mutex
	creates     []map[string]any
	bearers     []string
	activations []string
	stranger    []string
}

func (f *fakeEnrollServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/xkms/ca/sign", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.bearers = append(f.bearers, r.Header.Get("Authorization"))
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(&xkmstransport.SignCSRResponse{CertificatePEM: []byte("signed")})
	})
	mux.HandleFunc("POST /api/v1/tenants/"+enrollTestTenant+"/users", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.creates = append(f.creates, body)
		f.bearers = append(f.bearers, r.Header.Get("Authorization"))
		f.mu.Unlock()
		w.WriteHeader(f.createStatus)
		_, _ = w.Write([]byte(`{"id":"7","invite_token":"` + enrollTestInvite + `"}`))
	})
	mux.HandleFunc("POST /api/v1/iam/"+enrollTestTenant+"/invites/{invite}/activate/piv", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.activations = append(f.activations, r.PathValue("invite"))
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.stranger = append(f.stranger, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		http.NotFound(w, r)
	})
	return mux
}

// startFakeEnrollServer serves f over TLS and makes NewHTTPClient trust the
// server's certificate for the test, restoring the integration CA after.
func startFakeEnrollServer(t *testing.T, f *fakeEnrollServer) string {
	t.Helper()
	srv := httptest.NewTLSServer(f.handler())
	t.Cleanup(srv.Close)
	trustOnlyForTest(t, srv.Certificate())
	return srv.URL
}

// trustOnlyForTest points the cached integration CA pool at cert. Loading the
// pool first completes its sync.Once, so the swap is never overwritten; the
// cleanup restores whatever the real load produced (the pool or its error).
func trustOnlyForTest(t *testing.T, cert *x509.Certificate) {
	t.Helper()
	_, _ = IntegrationCertPool()
	savedPool, savedErr := integrationCAPool, integrationCAErr
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	integrationCAPool, integrationCAErr = pool, nil
	t.Cleanup(func() { integrationCAPool, integrationCAErr = savedPool, savedErr })
}

// TestEnrollDataPlaneUser_HoldsTheTenantsOperatorRole covers the plain path:
// the tenant's admin creates one user holding only the tenant's built-in
// Operator role and activates it, and no role is created (a role create would
// be a stranger request).
func TestEnrollDataPlaneUser_HoldsTheTenantsOperatorRole(t *testing.T) {
	f := &fakeEnrollServer{createStatus: http.StatusCreated}
	baseURL := startFakeEnrollServer(t, f)

	certPEM, keyPEM, err := enrollDataPlaneUser(context.Background(), baseURL, enrollTestTenant, enrollTestAdminBearer)

	require.NoError(t, err)
	require.Equal(t, []byte("signed"), certPEM)
	require.NotEmpty(t, keyPEM)
	require.Len(t, f.creates, 1)
	require.Equal(t, []any{qrdbsdk.SystemRoleID(enrollTestTenant, qrdbsdk.RoleNameOperator)}, f.creates[0]["roles"])
	require.Equal(t, []string{"Bearer " + enrollTestAdminBearer, "Bearer " + enrollTestAdminBearer}, f.bearers)
	require.Equal(t, []string{enrollTestInvite}, f.activations)
	require.Empty(t, f.stranger)
}

// TestEnrollDataPlaneUser_RefusedCreateReturnsNoCredential covers a user
// create the server refuses: the error carries the status, and no certificate
// or key returns.
func TestEnrollDataPlaneUser_RefusedCreateReturnsNoCredential(t *testing.T) {
	f := &fakeEnrollServer{createStatus: http.StatusForbidden}
	baseURL := startFakeEnrollServer(t, f)

	certPEM, keyPEM, err := enrollDataPlaneUser(context.Background(), baseURL, enrollTestTenant, enrollTestAdminBearer)

	var status *AuthBadStatusError
	require.ErrorAs(t, err, &status)
	require.Equal(t, http.StatusForbidden, status.Status)
	require.Empty(t, certPEM)
	require.Empty(t, keyPEM)
	require.Empty(t, f.activations)
	require.Empty(t, f.stranger)
}
