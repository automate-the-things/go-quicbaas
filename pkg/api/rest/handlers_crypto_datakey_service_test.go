//go:build rest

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

package rest

import (
	"context"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/xkmssign"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

const (
	dataKeyOwner   = "tenant-a"
	dataKeyOther   = "tenant-b"
	dataKeyKeyName = "wrapping-key"
)

// dataKeyRaftNode satisfies the builder's raft node requirement; the key and
// crypto verbs never reach it.
type dataKeyRaftNode struct {
	interfaces.RaftNode
}

// dataKeyHarness drives HandleCryptoDataKey of a real service over a software
// key backend. dataKeyOwner owns dataKeyKeyName and its policy signing key;
// dataKeyOther owns no key.
type dataKeyHarness struct {
	t      *testing.T
	svc    service.QuicBaaS
	server *Server
}

func newDataKeyHarness(t *testing.T) *dataKeyHarness {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)

	keyStorage, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	certStorage, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	keyNames, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	software, err := xkmssdk.NewSoftwareBackend(&xkmssdk.SoftwareBackendConfig{KeyStorage: keyStorage})
	require.NoError(t, err)
	backend, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{Backend: software, CertStorage: certStorage})
	require.NoError(t, err)

	dbxkms.Reset()
	t.Cleanup(dbxkms.Reset)
	require.NoError(t, dbxkms.Initialize(&dbxkms.Config{
		DefaultBackend: "software",
		Backends:       map[string]xkmssdk.ServiceBackend{"software": backend},
		Logger:         logger.NewAdapter(log),
	}))
	keys, err := kms.NewXKMSBackend(&kms.XKMSBackendConfig{
		BackendType:  config.BackendTypeSoftware,
		Logger:       logger.NewAdapter(log),
		KeyNameStore: keyNames,
	})
	require.NoError(t, err)
	registry := kms.NewBackendRegistry(nil)
	require.NoError(t, registry.Register("software", keys, 100))
	manager, err := kms.NewKMSService(&kms.KMSServiceOptions{Registry: registry})
	require.NoError(t, err)

	store := qrdbsdk.NewMemoryKVStore()
	svc, err := service.NewServiceBuilder().
		WithConfig(&service.ServiceConfig{NodeID: 1, RequestTimeout: 5 * time.Second}).
		WithRaftNode(&dataKeyRaftNode{}).
		WithKMSManager(manager).
		WithCryptoManager(crypto.NewMemoryCryptoManager(manager)).
		WithKVStoreProvider(func(uint64) interface{} { return store }).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, svc.Close()) })

	serverConfig := DefaultConfig()
	serverConfig.Address = ":0"
	server, err := NewServer(svc, serverConfig, log)
	require.NoError(t, err)
	t.Cleanup(func() { server.Close() })

	h := &dataKeyHarness{t: t, svc: svc, server: server}
	_, err = svc.KMS().GenerateKey(h.ctx(dataKeyOwner), &service.GenerateKeyRequest{
		Name:          dataKeyKeyName,
		KeyAttributes: &xkmssdk.KeyAttributes{CN: dataKeyKeyName, KeyType: xkmssdk.KeyTypeEncryption, SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM},
		Usage:         []service.KeyUsage{service.KeyUsageEncrypt, service.KeyUsageDecrypt},
	})
	require.NoError(t, err)
	_, err = manager.GenerateKey(h.ctx(dataKeyOwner), &xkmssdk.KeyAttributes{
		CN:            xkmssign.DefaultKeyFor(dataKeyOwner),
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.ECDSA,
		ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
	})
	require.NoError(t, err)
	return h
}

// ctx is a request context as the REST auth middleware makes it.
func (h *dataKeyHarness) ctx(tenant string) context.Context {
	return injectPrincipal(h.t.Context(), interfaces.Subject{ID: "caller", TenantID: tenant, Authenticated: true}, nil)
}

func (h *dataKeyHarness) post(tenant, keyName, body string) *httptest.ResponseRecorder {
	h.t.Helper()
	route := chi.NewRouteContext()
	route.URLParams.Add("name", keyName)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/crypto/datakey/name", strings.NewReader(body))
	req = req.WithContext(context.WithValue(h.ctx(tenant), chi.RouteCtxKey, route))
	w := httptest.NewRecorder()
	h.server.HandleCryptoDataKey(w, req)
	return w
}

// open unwraps a data key as the owner.
func (h *dataKeyHarness) open(wrapped []byte, aad string) ([]byte, error) {
	opened, err := h.svc.Crypto().Decrypt(h.ctx(dataKeyOwner), &service.DecryptRequest{
		KeyID: dataKeyKeyName, Ciphertext: wrapped, Context: []byte(aad),
	})
	if err != nil {
		return nil, err
	}
	return opened.Plaintext, nil
}

func TestHandleCryptoDataKey_UsesTheTenantsKey(t *testing.T) {
	h := newDataKeyHarness(t)
	for _, tc := range []struct {
		name, body, aad string
		wantBytes       int
	}{
		{name: "default size", wantBytes: 32},
		{name: "smallest size", body: `{"key_size_bits":8}`, wantBytes: 1},
		{name: "128 bits", body: `{"key_size_bits":128}`, wantBytes: 16},
		{name: "512 bits", body: `{"key_size_bits":512}`, wantBytes: 64},
		{name: "largest size", body: `{"key_size_bits":2048}`, wantBytes: 256},
		{name: "with a context", body: `{"context":"Y3R4"}`, aad: "ctx", wantBytes: 32},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := h.post(dataKeyOwner, dataKeyKeyName, tc.body)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var resp DataKeyRESTResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			require.Equal(t, dataKeyKeyName, resp.KeyID)
			require.Len(t, resp.Plaintext, tc.wantBytes)
			require.NotZero(t, resp.Timestamp)

			opened, err := h.open(resp.CiphertextBlob, tc.aad)
			require.NoError(t, err)
			require.Equal(t, resp.Plaintext, opened)
			_, err = h.open(resp.CiphertextBlob, "another")
			require.Error(t, err, "the wrapped key opens only with the context of the request")
		})
	}
}

func TestHandleCryptoDataKey_AnotherTenantsKeyIsNotFound(t *testing.T) {
	h := newDataKeyHarness(t)
	for _, keyName := range []string{dataKeyKeyName, "tenant/" + dataKeyOwner + "/" + dataKeyKeyName} {
		t.Run(keyName, func(t *testing.T) {
			w := h.post(dataKeyOther, keyName, "")
			require.Equal(t, http.StatusNotFound, w.Code)
		})
	}
}

func TestHandleCryptoDataKey_PolicySigningKeyIsRefused(t *testing.T) {
	h := newDataKeyHarness(t)
	w := h.post(dataKeyOwner, xkmssign.KeyName(dataKeyOwner), "")
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "policy signing key")
}
