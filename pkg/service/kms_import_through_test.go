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

package service

import (
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// =============================================================================
// Key import through the service layer to a REAL KMS
// =============================================================================
//
// This closes the one link in the import path that was verified by READING
// rather than by a test.
//
// The CLI builds an ImportKeyRequest carrying KeyAttributes. This layer does
// NOT pass those attributes down: it collapses them to an algorithm STRING via
// attrsToAlgorithm, and the backend expands that string back into attributes.
// A string round-trip through two independent mappings is the kind of seam
// where a case difference or a renamed constant loses the algorithm silently —
// and the failure would look exactly like the original defect, an import that
// succeeds and yields a key that cannot sign.
//
// So the assertion is again a signature verified against the public half. The
// CLI's half (that it sends PKCS#8 and the right attributes) is covered in
// cmd/quicbaas; the backend's half in pkg/kms. This is the middle.

// realKMSManagerForTest builds a KMS manager over the real go-xkms software
// backend and returns it with a cleanup function.
func realKMSManagerForTest(t *testing.T) (*kms.KMSService, func()) {
	t.Helper()
	return realKMSManagerWithKeyNamesForTest(t, nil)
}

// realKMSManagerWithKeyNamesForTest is realKMSManagerForTest with the key
// ownership store given, so a second node's backend can share it as nodes of
// one cluster do; nil gives the backend a store of its own.
func realKMSManagerWithKeyNamesForTest(t *testing.T, keyNames xkmssdk.StorageBackend) (*kms.KMSService, func()) {
	t.Helper()

	if keyNames == nil {
		var err error
		keyNames, err = xkmssdk.NewMemoryBackend()
		require.NoError(t, err)
	}
	return realKMSManagerOverKeyNamesForTest(t, keyNames), func() { dbxkms.Reset() }
}

// realKMSManagerWithKeyNameStoreForTest is realKMSManagerForTest that also
// returns the persistent key store the XKMSBackend keeps its key records in,
// so a test can stand up a second manager over the same records, as a
// restarted node does.
func realKMSManagerWithKeyNameStoreForTest(t *testing.T) (*kms.KMSService, xkmssdk.StorageBackend, func()) {
	t.Helper()

	keyNames, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	manager, cleanup := realKMSManagerWithKeyNamesForTest(t, keyNames)
	return manager, keyNames, cleanup
}

// realKMSManagerOverKeyNamesForTest resets the go-xkms registry to one
// software backend and builds a KMS manager whose XKMSBackend keeps its key
// records in keyNames.
func realKMSManagerOverKeyNamesForTest(t *testing.T, keyNames xkmssdk.StorageBackend) *kms.KMSService {
	t.Helper()

	dbxkms.Reset()

	keyStorage, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)

	certStorage, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)

	softwareBackend, err := xkmssdk.NewSoftwareBackend(&xkmssdk.SoftwareBackendConfig{
		KeyStorage: keyStorage,
	})
	require.NoError(t, err)

	serviceBackend, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{
		Backend:     softwareBackend,
		CertStorage: certStorage,
	})
	require.NoError(t, err)

	require.NoError(t, dbxkms.Initialize(&dbxkms.Config{
		DefaultBackend: "software",
		Backends:       map[string]xkmssdk.ServiceBackend{"software": serviceBackend},
		Logger:         newMockLogger(),
	}))

	return kmsManagerOverKeyNameStore(t, keyNames)
}

// kmsManagerOverKeyNameStore builds a KMS manager whose software XKMSBackend
// keeps its key records in keyNames.
func kmsManagerOverKeyNameStore(t *testing.T, keyNames xkmssdk.StorageBackend) *kms.KMSService {
	t.Helper()

	backend, err := kms.NewXKMSBackend(&kms.XKMSBackendConfig{
		BackendType:  config.BackendTypeSoftware,
		Logger:       newMockLogger(),
		KeyNameStore: keyNames,
	})
	require.NoError(t, err)

	registry := kms.NewBackendRegistry(nil)
	require.NoError(t, registry.Register("software", backend, 100))

	manager, err := kms.NewKMSService(&kms.KMSServiceOptions{Registry: registry})
	require.NoError(t, err)
	return manager
}

// TestImportKey_ThroughServiceToRealKMS_SignsWithTheImportedKey proves the
// attribute-to-string-to-attribute round trip preserves the key's algorithm.
func TestImportKey_ThroughServiceToRealKMS_SignsWithTheImportedKey(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	svc := newKMSService(manager, newMockLogger())
	ctx := systemTenantCtx()

	public, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	pkcs8, err := x509.MarshalPKCS8PrivateKey(private)
	require.NoError(t, err)

	// Exactly the request `quicbaas kms key import` builds for an OpenSSH
	// Ed25519 key: attributes describing the key, PKCS#8 material, sign usage.
	const keyName = "agent-commit-signing"
	resp, err := svc.ImportKey(ctx, &ImportKeyRequest{
		KeyAttributes: &xkmssdk.KeyAttributes{
			CN:           keyName,
			KeyAlgorithm: x509.Ed25519,
		},
		Name:        keyName,
		KeyMaterial: pkcs8,
		Usage:       []KeyUsage{KeyUsageSign},
	})
	require.NoError(t, err, "the CLI-shaped import request must survive this layer")
	require.NotNil(t, resp)

	require.Equal(t, KeyAlgorithm("ED25519"), resp.Key.Algorithm,
		"the algorithm must survive the attributes-to-string collapse")

	// The proof. Ed25519 signs the message itself.
	message := []byte("the commit this key exists to sign")

	signature, err := manager.Sign(ctx, keyName, message, "")
	require.NoError(t, err)

	require.True(t, ed25519.Verify(public, message, signature),
		"the key stored through the service is not the key that was imported")
}

// TestImportKey_ThroughServiceToRealKMS_RefusesContradictoryAttributes proves
// the refusal survives the same collapse.
//
// A guard that holds when called directly but is bypassed by the path callers
// actually take is not a guard, so it is asserted where the CLI's request
// enters rather than only at the backend.
func TestImportKey_ThroughServiceToRealKMS_RefusesContradictoryAttributes(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	svc := newKMSService(manager, newMockLogger())
	ctx := systemTenantCtx()

	_, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	pkcs8, err := x509.MarshalPKCS8PrivateKey(private)
	require.NoError(t, err)

	// An Ed25519 key described as ECDSA P-256.
	_, err = svc.ImportKey(ctx, &ImportKeyRequest{
		KeyAttributes: &xkmssdk.KeyAttributes{
			CN:            "mislabelled",
			KeyAlgorithm:  x509.ECDSA,
			ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
		},
		Name:        "mislabelled",
		KeyMaterial: pkcs8,
		Usage:       []KeyUsage{KeyUsageSign},
	})
	require.ErrorIs(t, err, dbxkms.ErrKeyMaterialAlgorithmMismatch,
		"the refusal must survive this path FOR THE SAME REASON: asserting only "+
			"that something failed would pass on an unrelated error and hide a "+
			"guard that had stopped working")
}

// secondKMSManagerForTest builds another manager over the go-xkms state the
// first one wrote. Its metadata cache is empty, so whatever it knows about a
// key comes from go-xkms, not from the copy the import left behind.
func secondKMSManagerForTest(t *testing.T, keyNames xkmssdk.StorageBackend) *kms.KMSService {
	t.Helper()

	return kmsManagerOverKeyNameStore(t, keyNames)
}

// newXKMSRecords returns the go-xkms key records present in after and not in
// before, matched on CN.
func newXKMSRecords(before, after []*xkmssdk.KeyAttributes) []*xkmssdk.KeyAttributes {
	seen := make(map[string]bool, len(before))
	for _, rec := range before {
		if rec != nil {
			seen[rec.CN] = true
		}
	}
	var added []*xkmssdk.KeyAttributes
	for _, rec := range after {
		if rec != nil && !seen[rec.CN] {
			added = append(added, rec)
		}
	}
	return added
}

func randomAES256Key(t *testing.T) []byte {
	t.Helper()
	material := make([]byte, 32)
	_, err := rand.Read(material)
	require.NoError(t, err)
	return material
}

// importWrappingKey imports the AES wrapping key an export or unwrap needs.
func importWrappingKey(t *testing.T, manager *kms.KMSService, keyID string) {
	t.Helper()
	_, err := manager.ImportKey(systemTenantCtx(), keyID, randomAES256Key(t), "AES-256-GCM", false)
	require.NoError(t, err)
}

// requireExportFollowsRecord exports keyID through a service over a second
// manager, whose metadata is rebuilt from go-xkms rather than taken from the
// import's cached copy, and requires the outcome the go-xkms record dictates.
func requireExportFollowsRecord(t *testing.T, keyNames xkmssdk.StorageBackend, keyID, wrappingKeyID string, exportable bool) {
	t.Helper()

	restarted := secondKMSManagerForTest(t, keyNames)
	recorded, err := restarted.KeyExportable(systemTenantCtx(), keyID)
	require.NoError(t, err)
	require.Equal(t, exportable, recorded,
		"a manager over the same key records must report the exportability the key was stored with")

	svc := newKMSService(restarted, newMockLogger())
	resp, err := svc.ExportKey(systemTenantCtx(), &ExportKeyRequest{
		KeyID:             keyID,
		WrappingKeyID:     wrappingKeyID,
		WrappingAlgorithm: "AES-KWP",
	})
	if exportable {
		// Only a key that passed the exportability check gets this far.
		requireExportNotImplemented(t, resp, err)
		return
	}
	require.Error(t, err)
	requireQBErrorCode(t, err, qberrors.ErrForbidden)
}

func TestImportKey_ThroughServiceToRealKMS_RecordsExportable(t *testing.T) {
	for _, exportable := range []bool{true, false} {
		t.Run(fmt.Sprintf("exportable=%t", exportable), func(t *testing.T) {
			manager, keyNames, cleanup := realKMSManagerWithKeyNameStoreForTest(t)
			defer cleanup()

			svc := newKMSService(manager, newMockLogger())
			ctx := systemTenantCtx()

			const keyName = "imported-aes-key"
			const wrappingKeyID = "export-wrapping-key"
			importWrappingKey(t, manager, wrappingKeyID)

			before, err := dbxkms.ListKeys(ctx, "software")
			require.NoError(t, err)

			_, err = svc.ImportKey(ctx, &ImportKeyRequest{
				KeyAttributes: &xkmssdk.KeyAttributes{
					CN:                 keyName,
					SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
					Exportable:         exportable,
				},
				Name:        keyName,
				KeyMaterial: randomAES256Key(t),
			})
			require.NoError(t, err)

			after, err := dbxkms.ListKeys(ctx, "software")
			require.NoError(t, err)

			added := newXKMSRecords(before, after)
			require.Len(t, added, 1, "the import must store exactly one go-xkms record")

			recorded, err := manager.KeyExportable(ctx, keyName)
			require.NoError(t, err)
			require.Equal(t, exportable, recorded,
				"the backend must record the Exportable flag the import asked for")

			requireExportFollowsRecord(t, keyNames, keyName, wrappingKeyID, exportable)
		})
	}
}

func TestUnwrapKey_ThroughServiceToRealKMS_RecordsExportable(t *testing.T) {
	for _, exportable := range []bool{true, false} {
		t.Run(fmt.Sprintf("exportable=%t", exportable), func(t *testing.T) {
			manager, keyNames, cleanup := realKMSManagerWithKeyNameStoreForTest(t)
			defer cleanup()

			svc := newKMSService(manager, newMockLogger())
			ctx := systemTenantCtx()

			const keyName = "unwrapped-aes-key"
			const sourceKeyID = "exported-source-key"
			const wrappingKeyID = "unwrap-wrapping-key"
			importWrappingKey(t, manager, wrappingKeyID)

			// The blob ExportKey would produce for sourceKeyID version 0.
			aad := []byte(fmt.Sprintf("export:%s:v0", sourceKeyID))
			wrapped, err := manager.Encrypt(ctx, wrappingKeyID, randomAES256Key(t), aad)
			require.NoError(t, err)

			before, err := dbxkms.ListKeys(ctx, "software")
			require.NoError(t, err)

			_, err = svc.UnwrapKey(ctx, &UnwrapKeyRequest{
				KeyID:             keyName,
				WrappedKey:        wrapped,
				WrappingKeyID:     wrappingKeyID,
				WrappingAlgorithm: "AES-KWP",
				Algorithm:         "AES-256-GCM",
				SourceKeyID:       sourceKeyID,
				KeyAttributes:     &xkmssdk.KeyAttributes{Exportable: exportable},
				Name:              keyName,
			})
			require.NoError(t, err)

			after, err := dbxkms.ListKeys(ctx, "software")
			require.NoError(t, err)

			added := newXKMSRecords(before, after)
			require.Len(t, added, 1, "the unwrap must store exactly one go-xkms record")

			recorded, err := manager.KeyExportable(ctx, keyName)
			require.NoError(t, err)
			require.Equal(t, exportable, recorded,
				"the backend must record the Exportable flag the unwrap asked for")

			requireExportFollowsRecord(t, keyNames, keyName, wrappingKeyID, exportable)
		})
	}
}
