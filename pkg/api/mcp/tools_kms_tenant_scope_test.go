//go:build mcp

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

package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/kmstenant"
)

type kmsScopeRaftNode struct{ interfaces.RaftNode }

// kmsScopeCryptoManager seals under the key ids kmsManager holds, in the
// production ciphertext form.
type kmsScopeCryptoManager struct {
	interfaces.CryptoManager
	keys *kmstenant.Manager
}

func (m kmsScopeCryptoManager) Encrypt(ctx context.Context, keyID string, plaintext, _ []byte) ([]byte, error) {
	if _, err := m.keys.GetKey(ctx, keyID); err != nil {
		return nil, err
	}
	return json.Marshal(xkmssdk.EncryptedData{Ciphertext: plaintext, Metadata: map[string][]byte{"kv": []byte("1")}})
}

func (m kmsScopeCryptoManager) Decrypt(ctx context.Context, keyID string, ciphertext, _ []byte) ([]byte, error) {
	if _, err := m.keys.GetKey(ctx, keyID); err != nil {
		return nil, err
	}
	var sealed xkmssdk.EncryptedData
	if err := json.Unmarshal(ciphertext, &sealed); err != nil {
		return nil, err
	}
	return sealed.Ciphertext, nil
}

// kmsScopeManager keeps the status a whole-key enable or disable sets, which
// kmstenant.Manager drops.
type kmsScopeManager struct{ *kmstenant.Manager }

func (m kmsScopeManager) setState(ctx context.Context, keyID string, state kms.KeyState) error {
	key, err := m.GetKey(ctx, keyID)
	if err != nil {
		return err
	}
	key.(*kms.KeyMetadata).State = state
	return nil
}

func (m kmsScopeManager) EnableKey(ctx context.Context, keyID string) error {
	return m.setState(ctx, keyID, kms.KeyStateEnabled)
}

func (m kmsScopeManager) DisableKey(ctx context.Context, keyID string) error {
	return m.setState(ctx, keyID, kms.KeyStateDisabled)
}

type kmsScopeCall func(context.Context, map[string]interface{}) (interface{}, error)

// TestKMSToolsAreTenantScoped proves that the encrypt, decrypt, key
// versions and key status tools serve the owner's key by its name, and
// answer not-found for another tenant naming that key, by name or by the
// id it is stored under.
func TestKMSToolsAreTenantScoped(t *testing.T) {
	store := qrdbsdk.NewMemoryKVStore()
	manager := kmstenant.NewManager()
	svc, err := service.NewServiceBuilder().
		WithConfig(&service.ServiceConfig{NodeID: 1, RequestTimeout: 5 * time.Second}).
		WithRaftNode(&kmsScopeRaftNode{}).
		WithKMSManager(kmsScopeManager{manager}).
		WithCryptoManager(kmsScopeCryptoManager{keys: manager}).
		WithKVStoreProvider(func(uint64) interface{} { return store }).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, svc.Close()) })

	// Each caller carries an authenticated principal of its own tenant, as a
	// served call does.
	caller := func(tenant string) context.Context {
		return auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), tenant),
			interfaces.Subject{ID: tenant + "-admin", TenantID: tenant, Authenticated: true})
	}
	owner := caller(kmstenant.OwnerTenant)
	other := caller(kmstenant.OtherTenant)
	_, err = svc.KMS().GenerateKey(owner, &service.GenerateKeyRequest{
		Name:          kmstenant.KeyName,
		KeyAttributes: &xkmssdk.KeyAttributes{CN: kmstenant.KeyName, SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM},
		Usage:         []service.KeyUsage{service.KeyUsageEncrypt, service.KeyUsageDecrypt},
	})
	require.NoError(t, err)
	storedID := "tenant/" + kmstenant.OwnerTenant + "/" + kmstenant.KeyName
	_, err = manager.GetKey(context.Background(), storedID)
	require.NoError(t, err, "the owner's key is stored under %s", storedID)

	r := NewToolRegistry(svc, nil)

	encrypted, err := r.executeKMSEncrypt(owner, map[string]interface{}{
		"key_id": kmstenant.KeyName, "plaintext": base64.StdEncoding.EncodeToString([]byte("hello")),
	})
	require.NoError(t, err)
	ciphertext, ok := encrypted.(map[string]interface{})["ciphertext"].(string)
	require.True(t, ok, "encrypt result: %v", encrypted)
	decrypted, err := r.executeKMSDecrypt(owner, map[string]interface{}{
		"key_id": kmstenant.KeyName, "ciphertext": ciphertext,
	})
	require.NoError(t, err)
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte("hello")),
		decrypted.(map[string]interface{})["plaintext"])

	calls := map[string]struct {
		call kmsScopeCall
		args map[string]interface{}
	}{
		"versions": {r.executeKMSKeyVersions, map[string]interface{}{}},
		"disable":  {r.executeKMSKeyStatusUpdate, map[string]interface{}{"status": "disabled"}},
		"enable":   {r.executeKMSKeyStatusUpdate, map[string]interface{}{"status": "enabled"}},
		"encrypt":  {r.executeKMSEncrypt, map[string]interface{}{"plaintext": "aGVsbG8="}},
		"decrypt":  {r.executeKMSDecrypt, map[string]interface{}{"ciphertext": ciphertext}},
	}
	for name, tc := range calls {
		t.Run(name, func(t *testing.T) {
			for _, keyID := range []string{kmstenant.KeyName, storedID, kmstenant.MissingID} {
				args := map[string]interface{}{"key_id": keyID}
				for k, v := range tc.args {
					args[k] = v
				}
				_, err := tc.call(other, args)
				require.Error(t, err, "another tenant names %s", keyID)
				require.Equal(t, mcptransport.MCPResourceNotFound, toolErrorCode(err),
					"another tenant names %s: %v", keyID, err)
			}
		})
	}

	// listedStatus reads the status of the key's one version.
	listedStatus := func(t *testing.T) string {
		t.Helper()
		listed, err := r.executeKMSKeyVersions(owner, map[string]interface{}{"key_id": kmstenant.KeyName})
		require.NoError(t, err)
		raw, err := json.Marshal(listed)
		require.NoError(t, err)
		var got struct {
			Versions []struct {
				Version uint64 `json:"version"`
				Status  string `json:"status"`
			} `json:"versions"`
		}
		require.NoError(t, json.Unmarshal(raw, &got))
		require.Len(t, got.Versions, 1)
		require.Equal(t, uint64(1), got.Versions[0].Version)
		return got.Versions[0].Status
	}

	// Without a version the update sets the status of the whole key. This
	// runs before any update of version 1, whose own status would then be the
	// one listed.
	for _, status := range []string{"disabled", "enabled"} {
		_, err = r.executeKMSKeyStatusUpdate(owner, map[string]interface{}{
			"key_id": kmstenant.KeyName, "status": status,
		})
		require.NoError(t, err)
		key, err := svc.KMS().GetKey(owner, &service.GetKeyRequest{KeyID: kmstenant.KeyName})
		require.NoError(t, err)
		require.Equal(t, status, string(key.Metadata.Status), "status of the key")
		require.Equal(t, status, listedStatus(t), "status of the key's version")
	}

	// The owner's verbs work by name, and a disable of a version takes effect.
	for _, status := range []string{"disabled", "enabled"} {
		_, err = r.executeKMSKeyStatusUpdate(owner, map[string]interface{}{
			"key_id": kmstenant.KeyName, "version": float64(1), "status": status,
		})
		require.NoError(t, err)
		require.Equal(t, status, listedStatus(t))
	}
}
