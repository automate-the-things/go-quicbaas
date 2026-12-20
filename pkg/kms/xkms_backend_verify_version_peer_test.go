package kms

import (
	"context"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// Two KMS services over one key store, each with its own backend and metadata
// cache, stand for two cluster nodes. A peer that cached the key before a
// rotation on the other node verifies the new generation's signature: the
// durable version, not the cached one, bounds the generations it accepts.
func TestXKMSBackend_VerifyVersion_PeerWithCachedMetadataAcceptsRotatedGeneration(t *testing.T) {
	cleanup := initXKMSForTest(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	// The nodes share the key store and its key-name (ownership) records, as
	// a cluster's nodes do; each keeps its own metadata cache.
	keyNames, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	newNode := func() *KMSService {
		backend, err := NewXKMSBackend(&XKMSBackendConfig{
			BackendType:  config.BackendTypeSoftware,
			Logger:       &mockLogger{},
			KeyNameStore: keyNames,
		})
		require.NoError(t, err)
		svc, err := NewKMSService(&KMSServiceOptions{Registry: registryWithBackend(backend)})
		require.NoError(t, err)
		return svc
	}
	signer, peer := newNode(), newNode()

	keyID := "peer-verify-key"
	_, err = signer.GenerateKey(ctx, &xkmssdk.KeyAttributes{
		CN:            keyID,
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.ECDSA,
		ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
	})
	require.NoError(t, err)
	sum := sha256.Sum256([]byte("policy document"))

	// The peer verifies generation 1 and so caches the key at version 1.
	sig1, err := signer.SignVersion(ctx, keyID, 1, sum[:], "SHA256")
	require.NoError(t, err)
	ok, err := peer.VerifyVersion(ctx, keyID, 1, sum[:], sig1, "SHA256")
	require.NoError(t, err)
	require.True(t, ok)

	_, err = signer.RotateKey(ctx, keyID)
	require.NoError(t, err)
	current, err := signer.CurrentKeyVersion(ctx, keyID)
	require.NoError(t, err)
	require.Equal(t, 2, current)
	sig2, err := signer.SignVersion(ctx, keyID, 2, sum[:], "SHA256")
	require.NoError(t, err)

	ok, err = peer.VerifyVersion(ctx, keyID, 2, sum[:], sig2, "SHA256")
	require.NoError(t, err)
	require.True(t, ok)

	// A generation past the durable version is still refused.
	_, err = peer.VerifyVersion(ctx, keyID, 3, sum[:], sig2, "SHA256")
	require.ErrorIs(t, err, ErrKeyNotFound)
}
