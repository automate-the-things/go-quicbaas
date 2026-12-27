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
	"context"
	"crypto/elliptic"
	"crypto/x509"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestServer_KeyUseReachesTheNodeAuditChain uses KMS keys through the service
// a started server composes, and reads each use back from the server's own
// audit chain.
func TestServer_KeyUseReachesTheNodeAuditChain(t *testing.T) {
	const tenant = "acme"
	srv := withTempServer(t)
	srv.config.KMS.Enabled = true
	require.NoError(t, srv.initialize())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		assert.NoError(t, srv.Shutdown(ctx))
	})

	kmsSvc, cryptoSvc := srv.quicBaaSService.KMS(), srv.quicBaaSService.Crypto()
	require.NotNil(t, kmsSvc)
	require.NotNil(t, cryptoSvc)

	tenantCtx := tenantctx.WithTenant(context.Background(), tenant)
	as := func(id, name string) context.Context {
		return auth.SubjectIntoContext(tenantCtx, interfaces.Subject{
			ID: id, Username: name, TenantID: tenant, Authenticated: true,
		})
	}
	alice, mallory := as("user-1", "alice"), as("user-2", "mallory")

	_, err := kmsSvc.GenerateKey(alice, &service.GenerateKeyRequest{
		Name:          "data-key",
		KeyAttributes: &xkmssdk.KeyAttributes{CN: "data-key", SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM},
		Usage:         []service.KeyUsage{service.KeyUsageEncrypt, service.KeyUsageDecrypt},
	})
	require.NoError(t, err)
	_, err = kmsSvc.GenerateKey(alice, &service.GenerateKeyRequest{
		Name: "signing-key",
		KeyAttributes: &xkmssdk.KeyAttributes{
			CN:            "signing-key",
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.ECDSA,
			ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
		},
		Usage: []service.KeyUsage{service.KeyUsageSign, service.KeyUsageVerify},
	})
	require.NoError(t, err)
	_, err = kmsSvc.SetKeyPolicy(alice, &service.SetKeyPolicyRequest{
		KeyID:  "data-key",
		Policy: &service.KeyPolicy{KeyID: "data-key", AllowedPrincipals: []string{"alice"}},
	})
	require.NoError(t, err)

	sealed, err := cryptoSvc.Encrypt(alice, &service.EncryptRequest{KeyID: "data-key", Plaintext: []byte("hello")})
	require.NoError(t, err)
	_, err = cryptoSvc.Decrypt(alice, &service.DecryptRequest{KeyID: "data-key", Ciphertext: sealed.Ciphertext})
	require.NoError(t, err)
	_, err = cryptoSvc.Sign(alice, &service.SignRequest{KeyID: "signing-key", Message: []byte("hello")})
	require.NoError(t, err)
	_, err = cryptoSvc.Decrypt(mallory, &service.DecryptRequest{KeyID: "data-key", Ciphertext: sealed.Ciphertext})
	require.Error(t, err)

	events, _, err := iam.NewNodeAuditLogger(srv.ensureQRDBAuditSink()).Query(tenantCtx, &iam.AuditFilter{TenantID: tenant, Limit: 1000})
	require.NoError(t, err)

	type use struct {
		actor, key, action string
		outcome            iam.AuditOutcome
	}
	var got []use
	for _, e := range events {
		if e.Resource != nil && e.Resource.Type == "kms_key" {
			got = append(got, use{e.Actor.UserID, e.Resource.ID, e.Action, e.Outcome})
			assert.Equal(t, "1", e.Details["key_version"], "%s", e.Action)
		}
	}
	assert.ElementsMatch(t, []use{
		{"user-1", "data-key", "encrypt", iam.AuditOutcomeSuccess},
		{"user-1", "data-key", "decrypt", iam.AuditOutcomeSuccess},
		{"user-1", "signing-key", "sign", iam.AuditOutcomeSuccess},
		{"user-2", "data-key", "decrypt", iam.AuditOutcomeDenied},
	}, got)
}
