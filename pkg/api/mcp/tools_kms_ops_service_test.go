//go:build mcp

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

package mcp

import (
	"context"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	stderrors "errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/xkmssign"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

const (
	kmsOpsOwner   = "tenant-a"
	kmsOpsOther   = "tenant-b"
	kmsOpsKeyName = "ops-key"
)

// kmsOpsHarness drives the KMS operation tools of a real service over a
// software key backend. kmsOpsOwner owns kmsOpsKeyName and its policy
// signing key; kmsOpsOther owns no key.
type kmsOpsHarness struct {
	t   *testing.T
	svc service.QuicBaaS
	reg *ToolRegistry
}

func newKMSOpsHarness(t *testing.T) *kmsOpsHarness {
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
		WithRaftNode(&unusedRaftNode{}).
		WithKMSManager(manager).
		WithCryptoManager(crypto.NewMemoryCryptoManager(manager)).
		WithKVStoreProvider(func(uint64) interface{} { return store }).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, svc.Close()) })

	h := &kmsOpsHarness{t: t, svc: svc, reg: NewToolRegistry(svc, log)}
	_, err = svc.KMS().GenerateKey(h.ctx(kmsOpsOwner), &service.GenerateKeyRequest{
		Name:          kmsOpsKeyName,
		KeyAttributes: &xkmssdk.KeyAttributes{CN: kmsOpsKeyName, KeyType: xkmssdk.KeyTypeEncryption, SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM},
		Usage:         []service.KeyUsage{service.KeyUsageEncrypt, service.KeyUsageDecrypt},
	})
	require.NoError(t, err)
	_, err = manager.GenerateKey(h.ctx(kmsOpsOwner), &xkmssdk.KeyAttributes{
		CN:            xkmssign.DefaultKeyFor(kmsOpsOwner),
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.ECDSA,
		ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
	})
	require.NoError(t, err)
	return h
}

func (h *kmsOpsHarness) ctx(tenant string) context.Context {
	return auth.SubjectIntoContext(tenantctx.WithTenant(h.t.Context(), tenant),
		interfaces.Subject{ID: "caller", TenantID: tenant, Authenticated: true})
}

func (h *kmsOpsHarness) call(tenant, tool string, args map[string]interface{}) (map[string]interface{}, error) {
	h.t.Helper()
	res, err := h.reg.ExecuteTool(h.ctx(tenant), tool, args)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(res)
	require.NoError(h.t, err)
	var out map[string]interface{}
	require.NoError(h.t, json.Unmarshal(raw, &out))
	return out, nil
}

func (h *kmsOpsHarness) mustCall(tenant, tool string, args map[string]interface{}) map[string]interface{} {
	h.t.Helper()
	out, err := h.call(tenant, tool, args)
	require.NoError(h.t, err)
	return out
}

// ownerSeal encrypts data under the owner's key through the crypto service.
func (h *kmsOpsHarness) ownerSeal(data, aad string) string {
	h.t.Helper()
	sealed, err := h.svc.Crypto().Encrypt(h.ctx(kmsOpsOwner), &service.EncryptRequest{
		KeyID: kmsOpsKeyName, Plaintext: []byte(data), Context: []byte(aad),
	})
	require.NoError(h.t, err)
	return base64.StdEncoding.EncodeToString(sealed.Ciphertext)
}

// ownerKeyStatus reads the owner's key status through the key service.
func (h *kmsOpsHarness) ownerKeyStatus() service.KeyStatus {
	h.t.Helper()
	key, err := h.svc.KMS().GetKey(h.ctx(kmsOpsOwner), &service.GetKeyRequest{KeyID: kmsOpsKeyName})
	require.NoError(h.t, err)
	return key.Metadata.Status
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestKMSOpsTools_EncryptAndDecryptUseTheTenantsKey(t *testing.T) {
	h := newKMSOpsHarness(t)

	sealed := h.mustCall(kmsOpsOwner, "quicbaas_kms_encrypt", map[string]interface{}{
		"key_id": kmsOpsKeyName, "plaintext": b64("hello"), "context": b64("ctx"),
	})
	require.Equal(t, kmsOpsKeyName, sealed["key_id"])
	require.NotEmpty(t, sealed["ciphertext"])
	require.NotEmpty(t, sealed["timestamp"])

	opened := h.mustCall(kmsOpsOwner, "quicbaas_kms_decrypt", map[string]interface{}{
		"key_id": kmsOpsKeyName, "ciphertext": sealed["ciphertext"], "context": b64("ctx"),
	})
	require.Equal(t, kmsOpsKeyName, opened["key_id"])
	require.Equal(t, b64("hello"), opened["plaintext"])
	require.NotEmpty(t, opened["timestamp"])

	_, err := h.call(kmsOpsOwner, "quicbaas_kms_decrypt", map[string]interface{}{
		"key_id": kmsOpsKeyName, "ciphertext": sealed["ciphertext"], "context": b64("another"),
	})
	require.Error(t, err, "the ciphertext is bound to its context")
}

func TestKMSOpsTools_KeyStatusUpdateChangesTheTenantsKey(t *testing.T) {
	h := newKMSOpsHarness(t)

	for _, status := range []string{"disabled", "enabled"} {
		out := h.mustCall(kmsOpsOwner, "quicbaas_kms_key_status_update", map[string]interface{}{
			"key_id": kmsOpsKeyName, "status": status, "reason": "maintenance",
		})
		require.Equal(t, kmsOpsKeyName, out["key_id"])
		require.Equal(t, status, out["status"])
		require.EqualValues(t, 0, out["version"])
		require.NotEmpty(t, out["timestamp"])
		require.Equal(t, service.KeyStatus(status), h.ownerKeyStatus())
	}
}

func TestKMSOpsTools_KeyStatusUpdateOfOneVersion(t *testing.T) {
	h := newKMSOpsHarness(t)
	_, err := h.svc.KMS().RotateKey(h.ctx(kmsOpsOwner), &service.RotateKeyRequest{KeyID: kmsOpsKeyName})
	require.NoError(t, err)

	out := h.mustCall(kmsOpsOwner, "quicbaas_kms_key_status_update", map[string]interface{}{
		"key_id": kmsOpsKeyName, "version": float64(1), "status": "disabled",
	})
	require.EqualValues(t, 1, out["version"])
	require.Equal(t, service.KeyStatus("enabled"), h.ownerKeyStatus(), "the key itself stays enabled")

	_, err = h.call(kmsOpsOwner, "quicbaas_kms_key_status_update", map[string]interface{}{
		"key_id": kmsOpsKeyName, "version": float64(-1), "status": "disabled",
	})
	require.Error(t, err, "a version that cannot be read names no version")
	require.Equal(t, service.KeyStatus("enabled"), h.ownerKeyStatus())

	versions := h.mustCall(kmsOpsOwner, "quicbaas_kms_key_versions", map[string]interface{}{"key_id": kmsOpsKeyName})
	list, ok := versions["versions"].([]interface{})
	require.True(t, ok)
	require.Len(t, list, 2)
	require.Equal(t, "disabled", list[0].(map[string]interface{})["status"])
	require.Equal(t, "enabled", list[1].(map[string]interface{})["status"])
}

func TestKMSOpsTools_KeyVersionsListsTheTenantsKey(t *testing.T) {
	h := newKMSOpsHarness(t)
	_, err := h.svc.KMS().RotateKey(h.ctx(kmsOpsOwner), &service.RotateKeyRequest{KeyID: kmsOpsKeyName})
	require.NoError(t, err)

	first := h.mustCall(kmsOpsOwner, "quicbaas_kms_key_versions", map[string]interface{}{
		"key_id": kmsOpsKeyName, "limit": float64(1),
	})
	require.Equal(t, kmsOpsKeyName, first["key_id"])
	require.Equal(t, true, first["has_more"])
	require.NotEmpty(t, first["next_cursor"])
	require.NotEmpty(t, first["timestamp"])

	second := h.mustCall(kmsOpsOwner, "quicbaas_kms_key_versions", map[string]interface{}{
		"key_id": kmsOpsKeyName, "limit": float64(1), "cursor": first["next_cursor"],
	})
	require.Equal(t, false, second["has_more"])
	require.Equal(t, "", second["next_cursor"])

	for i, page := range []map[string]interface{}{first, second} {
		list, ok := page["versions"].([]interface{})
		require.True(t, ok)
		require.Len(t, list, 1)
		version, ok := list[0].(map[string]interface{})
		require.True(t, ok)
		require.EqualValues(t, i+1, version["version"])
		require.Equal(t, "enabled", version["status"])
		require.NotEmpty(t, version["algorithm"])
		require.NotEmpty(t, version["created_at"])
	}
}

// kmsOpsKeyCalls are the tools of this file that name a key.
func kmsOpsKeyCalls(ciphertext string) map[string]func(keyID string) map[string]interface{} {
	return map[string]func(keyID string) map[string]interface{}{
		"quicbaas_kms_encrypt": func(keyID string) map[string]interface{} {
			return map[string]interface{}{"key_id": keyID, "plaintext": b64("hello")}
		},
		"quicbaas_kms_decrypt": func(keyID string) map[string]interface{} {
			return map[string]interface{}{"key_id": keyID, "ciphertext": ciphertext}
		},
		"quicbaas_kms_key_versions": func(keyID string) map[string]interface{} {
			return map[string]interface{}{"key_id": keyID}
		},
		"quicbaas_kms_key_status_update": func(keyID string) map[string]interface{} {
			return map[string]interface{}{"key_id": keyID, "status": "disabled"}
		},
	}
}

func TestKMSOpsTools_AnotherTenantsKeyIsNotFound(t *testing.T) {
	h := newKMSOpsHarness(t)
	stored := "tenant/" + kmsOpsOwner + "/" + kmsOpsKeyName
	for tool, args := range kmsOpsKeyCalls(h.ownerSeal("hello", "")) {
		for _, keyID := range []string{kmsOpsKeyName, stored} {
			t.Run(tool+"/"+keyID, func(t *testing.T) {
				_, err := h.call(kmsOpsOther, tool, args(keyID))
				require.Error(t, err)
				require.True(t, errors.IsNotFound(err), "want not found, got %v", err)
				require.Equal(t, service.KeyStatus("enabled"), h.ownerKeyStatus())
			})
		}
	}
}

func TestKMSOpsTools_PolicySigningKeyIsRefused(t *testing.T) {
	h := newKMSOpsHarness(t)
	calls := kmsOpsKeyCalls(h.ownerSeal("hello", ""))
	for _, tool := range []string{"quicbaas_kms_encrypt", "quicbaas_kms_decrypt", "quicbaas_kms_key_status_update"} {
		t.Run(tool, func(t *testing.T) {
			_, err := h.call(kmsOpsOwner, tool, calls[tool](xkmssign.KeyName(kmsOpsOwner)))
			var refused *errors.QBError
			require.True(t, stderrors.As(err, &refused), "want a typed refusal, got %v", err)
			require.Equal(t, errors.ErrForbidden, refused.Code)
			require.Contains(t, err.Error(), "policy signing key")
		})
	}

	// The tenant still reads the versions of its policy signing key.
	out := h.mustCall(kmsOpsOwner, "quicbaas_kms_key_versions", calls["quicbaas_kms_key_versions"](xkmssign.KeyName(kmsOpsOwner)))
	require.Len(t, out["versions"], 1)
}
