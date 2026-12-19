package kms

import (
	"context"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

func newSignVersionService(t *testing.T) (*KMSService, string) {
	t.Helper()
	cleanup := initXKMSForTest(t)
	t.Cleanup(cleanup)
	backend, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType: config.BackendTypeSoftware,
		Logger:      &mockLogger{},
	})
	require.NoError(t, err)
	svc, err := NewKMSService(&KMSServiceOptions{Registry: registryWithBackend(backend)})
	require.NoError(t, err)
	keyID := "sign-version-key"
	_, err = svc.GenerateKey(context.Background(), &xkmssdk.KeyAttributes{
		CN:            keyID,
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.ECDSA,
		ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
	})
	require.NoError(t, err)
	return svc, keyID
}

func TestKMSService_SignVersion_CountsUsage(t *testing.T) {
	svc, keyID := newSignVersionService(t)
	sum := sha256.Sum256([]byte("payload"))
	before, err := svc.store.GetUsage(keyID)
	require.NoError(t, err)
	_, err = svc.SignVersion(context.Background(), keyID, 1, sum[:], "SHA256")
	require.NoError(t, err)
	after, err := svc.store.GetUsage(keyID)
	require.NoError(t, err)
	assert.Equal(t, before+1, after)
}

func TestKMSService_SignVersion_RefusesDisabledGeneration(t *testing.T) {
	svc, keyID := newSignVersionService(t)
	sum := sha256.Sum256([]byte("payload"))
	var asked []int
	svc.SetVersionStatusGuard(func(_ context.Context, id string, version int) error {
		asked = append(asked, version)
		if id == keyID && version == 1 {
			return ErrKeyVersionDisabled
		}
		return nil
	})
	before, err := svc.store.GetUsage(keyID)
	require.NoError(t, err)

	_, err = svc.SignVersion(context.Background(), keyID, 1, sum[:], "SHA256")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrKeyVersionDisabled)
	assert.Equal(t, []int{1}, asked)
	after, err := svc.store.GetUsage(keyID)
	require.NoError(t, err)
	assert.Equal(t, before, after, "a refused signature is not counted")
}

func TestKMSService_SignVersion_StatusLookupFailureFailsClosed(t *testing.T) {
	svc, keyID := newSignVersionService(t)
	sum := sha256.Sum256([]byte("payload"))
	lookup := errors.New("status store unavailable")
	svc.SetVersionStatusGuard(func(context.Context, string, int) error { return lookup })
	sig, err := svc.SignVersion(context.Background(), keyID, 1, sum[:], "SHA256")
	require.Error(t, err)
	assert.ErrorIs(t, err, lookup)
	assert.Nil(t, sig)

	svc.SetVersionStatusGuard(nil)
	_, err = svc.SignVersion(context.Background(), keyID, 1, sum[:], "SHA256")
	require.NoError(t, err)
}
