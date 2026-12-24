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

package kms

import (
	"context"
	stderrors "errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// versionedBackend is the mock backend with the optional key-version
// interfaces: a durable current version, a per-version public key and a
// per-version verify, each answering with a scripted result.
type versionedBackend struct {
	*MockBackend

	current    int
	currentErr error

	publicKey    []byte
	publicKeyErr error
	exported     []int

	valid     bool
	verifyErr error
	verified  []int
}

func (b *versionedBackend) CurrentVersion(context.Context, string) (int, error) {
	return b.current, b.currentErr
}

func (b *versionedBackend) ExportPublicKeyVersion(_ context.Context, _ string, version int) ([]byte, error) {
	b.exported = append(b.exported, version)
	return b.publicKey, b.publicKeyErr
}

func (b *versionedBackend) VerifyVersion(_ context.Context, _ string, version int, _, _ []byte, _ string) (bool, error) {
	b.verified = append(b.verified, version)
	return b.valid, b.verifyErr
}

// requireQBCode fails unless err is a *QBError with code.
func requireQBCode(t *testing.T, err error, code qberrors.ErrorCode) {
	t.Helper()
	var qb *qberrors.QBError
	require.True(t, stderrors.As(err, &qb), "error %v is not a QBError", err)
	assert.Equal(t, code, qb.Code, "error %v", err)
}

// newVersionService returns a service over backend with one ECDSA signing
// key, keyID, already generated.
func newVersionService(t *testing.T, backend Backend, keyID string) *KMSService {
	t.Helper()
	service, err := NewKMSService(&KMSServiceOptions{Registry: registryWithBackend(backend)})
	require.NoError(t, err)
	_, err = service.GenerateKey(context.Background(), testKeyAttrs(keyID, AlgECDSAP256))
	require.NoError(t, err)
	return service
}

func cancelledContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestKMSService_CurrentKeyVersion_RefusesAnEmptyKeyID(t *testing.T) {
	service := newVersionService(t, NewMockBackend(), "version-key")
	_, err := service.CurrentKeyVersion(context.Background(), "")
	requireQBCode(t, err, qberrors.ErrInvalidInput)
	assert.ErrorIs(t, err, ErrKeyIDEmpty)
}

// Without a durable version record the version comes from the backend's
// metadata.
func TestKMSService_CurrentKeyVersion_FromMetadata(t *testing.T) {
	backend := NewMockBackend()
	service := newVersionService(t, backend, "version-key")

	version, err := service.CurrentKeyVersion(context.Background(), "version-key")
	require.NoError(t, err)
	assert.Equal(t, 1, version)
	assert.Positive(t, backend.GetCallCount("GetKeyMetadata"))
}

// A durable version newer than the cached one refreshes the cache's Version
// and leaves the key's State as it is.
func TestKMSService_CurrentKeyVersion_RefreshesAStaleCache(t *testing.T) {
	backend := &versionedBackend{MockBackend: NewMockBackend()}
	service := newVersionService(t, backend, "version-key")
	ctx := context.Background()
	require.NoError(t, service.DisableKey(ctx, "version-key"))
	before, err := service.store.Get("version-key")
	require.NoError(t, err)
	require.Equal(t, 1, before.Version)
	state := before.State

	backend.current = 4
	version, err := service.CurrentKeyVersion(ctx, "version-key")
	require.NoError(t, err)
	assert.Equal(t, 4, version)
	after, err := service.store.Get("version-key")
	require.NoError(t, err)
	assert.Equal(t, 4, after.Version, "the cached version must be refreshed")
	assert.Equal(t, state, after.State, "the refresh must not change the key's state")
}

func TestKMSService_CurrentKeyVersion_BackendErrors(t *testing.T) {
	backend := &versionedBackend{MockBackend: NewMockBackend()}
	service := newVersionService(t, backend, "version-key")
	ctx := context.Background()

	backend.currentErr = fmt.Errorf("lookup: %w", ErrKeyNotFound)
	_, err := service.CurrentKeyVersion(ctx, "version-key")
	requireQBCode(t, err, qberrors.ErrNotFound)
	assert.ErrorIs(t, err, ErrKeyNotFound)

	backend.currentErr = stderrors.New("backend offline")
	_, err = service.CurrentKeyVersion(ctx, "version-key")
	requireQBCode(t, err, qberrors.ErrInternal)
}

func TestKMSService_CurrentKeyVersion_UnknownKey(t *testing.T) {
	service := newVersionService(t, NewMockBackend(), "version-key")
	_, err := service.CurrentKeyVersion(context.Background(), "no-such-key")
	require.Error(t, err)
}

func TestKMSService_GetPublicKeyVersion_RefusesBadInput(t *testing.T) {
	service := newVersionService(t, NewMockBackend(), "version-key")

	_, err := service.GetPublicKeyVersion(context.Background(), "", 1)
	requireQBCode(t, err, qberrors.ErrInvalidInput)
	assert.ErrorIs(t, err, ErrKeyIDEmpty)

	_, err = service.GetPublicKeyVersion(cancelledContext(), "version-key", 1)
	requireQBCode(t, err, qberrors.ErrTimeout)
	assert.ErrorIs(t, err, context.Canceled)
}

// A backend without per-version export serves version 1 from its public
// key and refuses any other version.
func TestKMSService_GetPublicKeyVersion_WithoutTheVersionInterface(t *testing.T) {
	backend := NewMockBackend()
	service := newVersionService(t, backend, "version-key")
	ctx := context.Background()

	want, err := service.GetPublicKey(ctx, "version-key")
	require.NoError(t, err)
	got, err := service.GetPublicKeyVersion(ctx, "version-key", 1)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	_, err = service.GetPublicKeyVersion(ctx, "version-key", 2)
	requireQBCode(t, err, qberrors.ErrInvalidInput)

	_, err = service.GetPublicKeyVersion(ctx, "no-such-key", 1)
	require.Error(t, err)
}

func TestKMSService_GetPublicKeyVersion_WithTheVersionInterface(t *testing.T) {
	backend := &versionedBackend{MockBackend: NewMockBackend(), publicKey: []byte("version-3-der")}
	service := newVersionService(t, backend, "version-key")
	ctx := context.Background()

	got, err := service.GetPublicKeyVersion(ctx, "version-key", 3)
	require.NoError(t, err)
	assert.Equal(t, []byte("version-3-der"), got)
	assert.Equal(t, []int{3}, backend.exported)

	backend.publicKeyErr = fmt.Errorf("version 9: %w", ErrKeyNotFound)
	_, err = service.GetPublicKeyVersion(ctx, "version-key", 9)
	requireQBCode(t, err, qberrors.ErrNotFound)

	backend.publicKeyErr = stderrors.New("backend offline")
	_, err = service.GetPublicKeyVersion(ctx, "version-key", 3)
	requireQBCode(t, err, qberrors.ErrInternal)
}

func TestKMSService_VerifyVersion_RefusesBadInput(t *testing.T) {
	service := newVersionService(t, NewMockBackend(), "version-key")
	ctx := context.Background()
	digest, signature := []byte("digest"), []byte("signature")

	_, err := service.VerifyVersion(ctx, "", 1, digest, signature, "")
	requireQBCode(t, err, qberrors.ErrInvalidInput)
	assert.ErrorIs(t, err, ErrKeyIDEmpty)

	_, err = service.VerifyVersion(ctx, "version-key", 1, nil, signature, "")
	requireQBCode(t, err, qberrors.ErrInvalidInput)
	assert.ErrorIs(t, err, ErrDigestEmpty)

	_, err = service.VerifyVersion(ctx, "version-key", 1, digest, nil, "")
	requireQBCode(t, err, qberrors.ErrInvalidInput)
	assert.ErrorIs(t, err, ErrSignatureEmpty)

	_, err = service.VerifyVersion(cancelledContext(), "version-key", 1, digest, signature, "")
	requireQBCode(t, err, qberrors.ErrTimeout)

	_, err = service.VerifyVersion(ctx, "no-such-key", 1, digest, signature, "")
	require.Error(t, err)
}

// A backend without per-version verify is refused, and Verify is never
// called in its place.
func TestKMSService_VerifyVersion_WithoutTheVersionInterface(t *testing.T) {
	backend := NewMockBackend()
	service := newVersionService(t, backend, "version-key")

	valid, err := service.VerifyVersion(context.Background(), "version-key", 1, []byte("digest"), []byte("signature"), "")
	assert.False(t, valid)
	requireQBCode(t, err, qberrors.ErrInvalidInput)
	assert.ErrorIs(t, err, ErrVersionVerifyNotSupported)
	assert.Zero(t, backend.GetCallCount("Verify"), "VerifyVersion must not fall back to Verify")
}

func TestKMSService_VerifyVersion_WithTheVersionInterface(t *testing.T) {
	backend := &versionedBackend{MockBackend: NewMockBackend(), valid: true}
	service := newVersionService(t, backend, "version-key")
	ctx := context.Background()
	digest, signature := []byte("digest"), []byte("signature")

	valid, err := service.VerifyVersion(ctx, "version-key", 2, digest, signature, "")
	require.NoError(t, err)
	assert.True(t, valid)
	assert.Equal(t, []int{2}, backend.verified)

	backend.valid = false
	valid, err = service.VerifyVersion(ctx, "version-key", 2, digest, signature, "")
	require.NoError(t, err)
	assert.False(t, valid)

	backend.verifyErr = fmt.Errorf("version 5: %w", ErrKeyNotFound)
	_, err = service.VerifyVersion(ctx, "version-key", 5, digest, signature, "")
	requireQBCode(t, err, qberrors.ErrNotFound)

	backend.verifyErr = stderrors.New("backend offline")
	_, err = service.VerifyVersion(ctx, "version-key", 2, digest, signature, "")
	requireQBCode(t, err, qberrors.ErrInternal)
	assert.Zero(t, backend.GetCallCount("Verify"), "VerifyVersion must not fall back to Verify")
}
