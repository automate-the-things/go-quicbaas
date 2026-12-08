package service

import (
	"testing"

	"github.com/stretchr/testify/require"

	qbcrypto "github.com/jeremyhahn/go-quicbaas/pkg/crypto"
)

// TestCryptoVerify_AfterRotation signs, rotates and verifies on a real
// manager: a signature is checked against the key version it names, not the
// key's current version, so rotation does not break verifying a signature
// made before it.
func TestCryptoVerify_AfterRotation(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())
	const keyName = "verify-rotated-key"
	generateRSASigningKeyForTest(t, kmsSvc, keyName)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)
	cryptoSvc.kmsSvc = kmsSvc
	sign := func(msg []byte) *SignResponse {
		t.Helper()
		resp, err := cryptoSvc.Sign(ctx, &SignRequest{KeyID: keyName, Message: msg, HashAlgorithm: HashAlgSHA256})
		require.NoError(t, err)
		require.Equal(t, uint64(1), resp.KeyVersion, "PKCS#1 v1.5 signs with the base key, version 1")
		return resp
	}
	verify := func(msg, sig []byte, version uint64) (*VerifyResponse, error) {
		return cryptoSvc.Verify(ctx, &VerifyRequest{KeyID: keyName, Message: msg, Signature: sig, HashAlgorithm: HashAlgSHA256, KeyVersion: version})
	}

	m1 := []byte("signed before rotation")
	sig1 := sign(m1)

	rot, err := kmsSvc.RotateKey(ctx, &RotateKeyRequest{KeyID: keyName})
	require.NoError(t, err)
	require.Equal(t, uint64(2), rot.NewVersion)

	m2 := []byte("signed after rotation")
	sig2 := sign(m2)

	for _, c := range []struct {
		name string
		msg  []byte
		sig  *SignResponse
	}{{"before rotation", m1, sig1}, {"after rotation", m2, sig2}} {
		resp, err := verify(c.msg, c.sig.Signature, c.sig.KeyVersion)
		require.NoError(t, err, c.name)
		require.True(t, resp.Valid, c.name)
		require.Equal(t, uint64(1), resp.KeyVersion, c.name)
	}

	resp, err := verify(m1, sig1.Signature, 0)
	require.NoError(t, err)
	require.True(t, resp.Valid, "version 0 means 1, the version Sign reports")
	require.Equal(t, uint64(1), resp.KeyVersion)

	resp, err = verify(m1, sig1.Signature, 2)
	require.NoError(t, err)
	require.False(t, resp.Valid, "the version 2 material did not make this signature")
	require.Equal(t, uint64(2), resp.KeyVersion)

	resp, err = verify(m1, sig1.Signature, 3)
	require.Error(t, err)
	require.Nil(t, resp)
	require.True(t, IsInvalidInput(err), "got %v", err)
}
