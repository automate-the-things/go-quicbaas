//go:build rest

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
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

const dcrKeySetURI = "https://client.example/jwks.json"

// dcrKeySet makes a JWK Set with one self-signed certificate.
func dcrKeySet(t *testing.T) json.RawMessage {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "client.example"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	set, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: cert.PublicKey, Certificates: []*x509.Certificate{cert}},
	}})
	require.NoError(t, err)
	return set
}

// dcrSelfSignedBody is a self_signed_tls_client_auth registration that also
// carries the members of extra. A certificate client is granted
// client_credentials alone, so it names no redirect address and no response
// type; a test that sends a secret method through extra gives the grants it
// needs.
func dcrSelfSignedBody(t *testing.T, extra map[string]any) []byte {
	t.Helper()
	members := map[string]any{
		"client_name":                "Certificate Client",
		"grant_types":                []string{iam.GrantTypeClientCredentials},
		"token_endpoint_auth_method": iam.AuthMethodSelfSignedTLSClientAuth,
	}
	for name, value := range extra {
		members[name] = value
	}
	body, err := json.Marshal(members)
	require.NoError(t, err)
	return body
}

// TestDynamicClient_KeySetLifecycle registers a client with its certificates
// (RFC 7591 §2 jwks, a JSON object), reads it back, replaces the set and then
// moves it to an address (RFC 7592 §2.2): each answer is what is stored.
func TestDynamicClient_KeySetLifecycle(t *testing.T) {
	handler, cleanup := setupDCRLifecycleHandler(t)
	defer cleanup()
	first, second := dcrKeySet(t), dcrKeySet(t)

	w := httptest.NewRecorder()
	handler.RegisterDynamicClient(w, dcrRegisterRequest(string(dcrSelfSignedBody(t, map[string]any{"jwks": first}))))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created DynamicClientResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	assert.JSONEq(t, string(first), string(created.JWKS))
	assert.Empty(t, created.JWKSURI)

	read := func() DynamicClientResponse {
		w := httptest.NewRecorder()
		handler.GetDynamicClient(w, dcrManagementRequest(http.MethodGet, created.ClientID, created.RegistrationAccessToken, nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var got DynamicClientResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		return got
	}
	update := func(extra map[string]any) {
		body := dcrSelfSignedBody(t, extra)
		w := httptest.NewRecorder()
		handler.UpdateDynamicClient(w, dcrManagementRequest(http.MethodPut, created.ClientID, created.RegistrationAccessToken, body))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	assert.JSONEq(t, string(first), string(read().JWKS))

	update(map[string]any{"jwks": second})
	assert.JSONEq(t, string(second), string(read().JWKS))

	update(map[string]any{"jwks_uri": dcrKeySetURI})
	moved := read()
	assert.Equal(t, dcrKeySetURI, moved.JWKSURI)
	assert.Empty(t, moved.JWKS)
	apps := dcrStoredApps(t, handler)
	require.Len(t, apps, 1)
	assert.Equal(t, dcrKeySetURI, apps[0].JWKSURI)
	assert.Empty(t, apps[0].JWKS)
}

// TestUpdateDynamicClient_OmittedCertificatesAreReplaced: the RFC 7592 PUT is
// the client's whole metadata. One that keeps self_signed_tls_client_auth but
// sends neither jwks nor jwks_uri would leave the method without a
// certificate, so it is refused, and the registered set is left as it was
// rather than silently kept authorized by an update that dropped it.
func TestUpdateDynamicClient_OmittedCertificatesAreReplaced(t *testing.T) {
	handler, cleanup := setupDCRLifecycleHandler(t)
	defer cleanup()
	first := dcrKeySet(t)

	w := httptest.NewRecorder()
	handler.RegisterDynamicClient(w, dcrRegisterRequest(string(dcrSelfSignedBody(t, map[string]any{"jwks": first}))))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created DynamicClientResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	w = httptest.NewRecorder()
	handler.UpdateDynamicClient(w, dcrManagementRequest(http.MethodPut, created.ClientID, created.RegistrationAccessToken, dcrSelfSignedBody(t, nil)))
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "invalid_client_metadata")
	apps := dcrStoredApps(t, handler)
	require.Len(t, apps, 1)
	assert.JSONEq(t, string(first), apps[0].JWKS)

	// The client holds no secret, so its own switch to a secret method is
	// refused and its certificates stay.
	w = httptest.NewRecorder()
	handler.UpdateDynamicClient(w, dcrManagementRequest(http.MethodPut, created.ClientID, created.RegistrationAccessToken,
		dcrSelfSignedBody(t, map[string]any{"token_endpoint_auth_method": iam.AuthMethodClientSecretBasic})))
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "invalid_client_metadata")
	apps = dcrStoredApps(t, handler)
	require.Len(t, apps, 1)
	assert.Equal(t, iam.AuthMethodSelfSignedTLSClientAuth, apps[0].TokenEndpointAuthMethod)
	assert.JSONEq(t, string(first), apps[0].JWKS)
}

// TestUpdateDynamicClient_CertificateClientKeepsItsMethod: a client registered
// with a certificate holds no secret, so its own PUT may not switch it to
// either secret method; the answer says how an administrator can, and nothing
// is written. Its switch between the certificate methods stays possible.
func TestUpdateDynamicClient_CertificateClientKeepsItsMethod(t *testing.T) {
	handler, cleanup := setupDCRLifecycleHandler(t)
	defer cleanup()
	first := dcrKeySet(t)

	w := httptest.NewRecorder()
	handler.RegisterDynamicClient(w, dcrRegisterRequest(string(dcrSelfSignedBody(t, map[string]any{"jwks": first}))))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created DynamicClientResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.Empty(t, created.ClientSecret)

	for _, method := range []string{iam.AuthMethodClientSecretBasic, iam.AuthMethodClientSecretPost} {
		w := httptest.NewRecorder()
		handler.UpdateDynamicClient(w, dcrManagementRequest(http.MethodPut, created.ClientID, created.RegistrationAccessToken,
			dcrSelfSignedBody(t, map[string]any{"token_endpoint_auth_method": method})))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		var refused DCRError
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &refused))
		assert.Equal(t, DCRErrorInvalidClientMetadata, refused.Error)
		assert.Contains(t, refused.ErrorDescription, "an administrator can change the method and then rotate the secret")
		apps := dcrStoredApps(t, handler)
		require.Len(t, apps, 1)
		assert.Equal(t, iam.AuthMethodSelfSignedTLSClientAuth, apps[0].TokenEndpointAuthMethod, method)
		assert.JSONEq(t, string(first), apps[0].JWKS, method)
	}

	w = httptest.NewRecorder()
	handler.UpdateDynamicClient(w, dcrManagementRequest(http.MethodPut, created.ClientID, created.RegistrationAccessToken,
		dcrSelfSignedBody(t, map[string]any{"token_endpoint_auth_method": iam.AuthMethodTLSClientAuth})))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	apps := dcrStoredApps(t, handler)
	require.Len(t, apps, 1)
	assert.Equal(t, iam.AuthMethodTLSClientAuth, apps[0].TokenEndpointAuthMethod)
}

// losingReplaceStorage is an application store whose conditional replace
// always loses to another writer.
type losingReplaceStorage struct {
	*iam.BackendStorage
}

func (s *losingReplaceStorage) ReplaceAppIf(ctx context.Context, tenantID, clientID string, owned func(*iam.Application) bool, _ *iam.Application) (bool, error) {
	current, err := s.GetAppByTenant(ctx, tenantID, clientID)
	if err != nil {
		return false, err
	}
	owned(current)
	return false, nil
}

// TestUpdateDynamicClient_LostUpdateIsAConflict: an update that loses its
// guarded write on every try answers 409 with a description that names no
// storage detail.
func TestUpdateDynamicClient_LostUpdateIsAConflict(t *testing.T) {
	handler, cleanup := setupDCRLifecycleHandler(t)
	defer cleanup()
	svc, ok := handler.server.service.(*appMockService)
	require.True(t, ok)
	svc.manager = iam.NewAppManager(&losingReplaceStorage{BackendStorage: iam.NewBackendStorage(newIntrospectMemKV())}, nil)

	w := httptest.NewRecorder()
	handler.RegisterDynamicClient(w, dcrRegisterRequest(string(dcrSelfSignedBody(t, map[string]any{"jwks": dcrKeySet(t)}))))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created DynamicClientResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	w = httptest.NewRecorder()
	handler.UpdateDynamicClient(w, dcrManagementRequest(http.MethodPut, created.ClientID, created.RegistrationAccessToken,
		dcrSelfSignedBody(t, map[string]any{"jwks": dcrKeySet(t), "client_name": "Renamed"})))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	var conflict DCRError
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &conflict))
	assert.Equal(t, dcrConflictDescription, conflict.ErrorDescription)
	assert.NotContains(t, w.Body.String(), created.ClientID)
	assert.NotContains(t, w.Body.String(), "tries")
}

// TestRegisterDynamicClient_KeySetRefusals: metadata the registration rules
// refuse answers invalid_client_metadata and stores nothing.
func TestRegisterDynamicClient_KeySetRefusals(t *testing.T) {
	cases := map[string]map[string]any{
		"set and address together": {"jwks": dcrKeySet(t), "jwks_uri": dcrKeySetURI},
		"address without https":    {"jwks_uri": "http://client.example/jwks.json"},
		"set without certificate":  {"jwks": map[string]any{"keys": []any{}}},
		"set with another method": {
			"jwks":                       dcrKeySet(t),
			"token_endpoint_auth_method": iam.AuthMethodClientSecretBasic,
		},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			handler, cleanup := setupDCRLifecycleHandler(t)
			defer cleanup()
			w := httptest.NewRecorder()
			handler.RegisterDynamicClient(w, dcrRegisterRequest(string(dcrSelfSignedBody(t, extra))))
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "invalid_client_metadata")
			assert.Empty(t, dcrStoredApps(t, handler))
		})
	}
}
