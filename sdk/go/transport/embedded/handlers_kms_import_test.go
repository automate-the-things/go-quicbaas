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

package embedded

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	kmsclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/kms"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// importVersionsKMS is a KMS fake that records imports and keeps a status
// per key version, so the SDK client can be driven end to end over the
// embedded transport.
type importVersionsKMS struct {
	mockKMSService
	imported []*service.ImportKeyRequest
	versions map[uint64]*service.KeyVersionInfo
}

func (k *importVersionsKMS) ImportKey(_ context.Context, req *service.ImportKeyRequest) (*service.ImportKeyResponse, error) {
	k.imported = append(k.imported, req)
	return &service.ImportKeyResponse{
		Key:      &service.KeyHandle{KeyID: "imported-1", Version: 1},
		Metadata: &service.KeyMetadata{KeyID: "imported-1", Name: req.Name},
	}, nil
}

func (k *importVersionsKMS) UpdateKeyStatus(_ context.Context, req *service.UpdateKeyStatusRequest) (*service.UpdateKeyStatusResponse, error) {
	v, ok := k.versions[req.Version]
	if !ok {
		return nil, assert.AnError
	}
	old := v.Status
	v.Status = req.Status
	if req.Status == service.KeyStatusDisabled {
		now := time.Now().UTC()
		v.DisabledAt = &now
	} else {
		v.DisabledAt = nil
	}
	return &service.UpdateKeyStatusResponse{
		KeyID:     req.KeyID,
		Version:   req.Version,
		OldStatus: old,
		NewStatus: req.Status,
		Status:    req.Status,
	}, nil
}

func (k *importVersionsKMS) ListKeyVersions(_ context.Context, req *service.ListKeyVersionsRequest) (*service.ListKeyVersionsResponse, error) {
	resp := &service.ListKeyVersionsResponse{KeyID: req.KeyID}
	for _, v := range k.versions {
		resp.Versions = append(resp.Versions, v)
	}
	sort.Slice(resp.Versions, func(i, j int) bool { return resp.Versions[i].Version < resp.Versions[j].Version })
	return resp, nil
}

func newImportVersionsClient(t *testing.T) (kmsclient.Client, *importVersionsKMS, *Transport) {
	t.Helper()
	kms := &importVersionsKMS{versions: map[uint64]*service.KeyVersionInfo{
		1: {KeyID: "key-1", Version: 1, Status: service.KeyStatusEnabled},
		2: {KeyID: "key-1", Version: 2, Status: service.KeyStatusEnabled},
	}}
	tr, err := New(&mockQuicBaaS{kmsService: kms})
	require.NoError(t, err)
	return kmsclient.NewClient(tr), kms, tr
}

// An SDK ImportKeyRequest imports a key over the embedded transport, with
// every field carried to the service request.
func TestEmbeddedKMS_ImportKey_SDKRequest(t *testing.T) {
	client, kms, _ := newImportVersionsClient(t)

	resp, err := client.ImportKey(context.Background(), &kmsclient.ImportKeyRequest{
		KeyMaterial:   []byte("0123456789abcdef0123456789abcdef"),
		WrappingKeyID: "wrap-1",
		Name:          "imported",
		Description:   "an imported key",
		Algorithm:     kmsclient.AlgorithmAES256GCM,
		Usage:         []kmsclient.KeyUsage{kmsclient.KeyUsageEncrypt, kmsclient.KeyUsageDecrypt},
		Tags:          map[string]string{"team": "a"},
	})
	require.NoError(t, err)
	assert.Equal(t, "imported-1", resp.KeyID)
	assert.Equal(t, 1, resp.Version)

	require.Len(t, kms.imported, 1)
	got := kms.imported[0]
	assert.Equal(t, []byte("0123456789abcdef0123456789abcdef"), got.KeyMaterial)
	assert.Equal(t, "wrap-1", got.WrappingKeyID)
	assert.Equal(t, "imported", got.Name)
	assert.Equal(t, "an imported key", got.Description)
	assert.Equal(t, []service.KeyUsage{service.KeyUsageEncrypt, service.KeyUsageDecrypt}, got.Usage)
	assert.Equal(t, map[string]string{"team": "a"}, got.Tags)
	require.NotNil(t, got.KeyAttributes)
	assert.Equal(t, xkmssdk.SymmetricAES256GCM, got.KeyAttributes.SymmetricAlgorithm)
}

// The handler refuses an SDK request without key material or name, before
// the service is called.
func TestEmbeddedKMS_ImportKey_RefusesIncompleteSDKRequest(t *testing.T) {
	_, kms, tr := newImportVersionsClient(t)
	ctx := context.Background()

	_, err := tr.Request(ctx, "quicbaas.KMS", "ImportKey", &kmsclient.ImportKeyRequest{Name: "imported"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "key material is required")

	_, err = tr.Request(ctx, "quicbaas.KMS", "ImportKey", &kmsclient.ImportKeyRequest{KeyMaterial: []byte("k")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "key name is required")

	assert.Empty(t, kms.imported)
}

func TestEmbeddedKMS_ImportKey_RefusesWrappingKey(t *testing.T) {
	_, kms, tr := newImportVersionsClient(t)

	_, err := tr.Request(context.Background(), "quicbaas.KMS", "ImportKey", &kmsclient.ImportKeyRequest{
		Name:          "imported",
		KeyMaterial:   []byte("wrapped-ciphertext"),
		WrappingKeyID: "wrapping-key",
		Algorithm:     kmsclient.AlgorithmAES256GCM,
		Usage:         []kmsclient.KeyUsage{kmsclient.KeyUsageEncrypt},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "wrapped key import is not supported")
	assert.Empty(t, kms.imported)
}

func TestEmbeddedKMS_ImportKey_RefusesUnknownAlgorithm(t *testing.T) {
	_, kms, tr := newImportVersionsClient(t)

	_, err := tr.Request(context.Background(), "quicbaas.KMS", "ImportKey", &kmsclient.ImportKeyRequest{
		Name:        "imported",
		KeyMaterial: []byte("k"),
		Algorithm:   kmsclient.KeyAlgorithm(999),
		Usage:       []kmsclient.KeyUsage{kmsclient.KeyUsageEncrypt},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown key algorithm")
	assert.Empty(t, kms.imported)
}

func TestEmbeddedKMS_ImportKey_RefusesUnknownUsage(t *testing.T) {
	cases := map[string][]kmsclient.KeyUsage{
		"alone":          {kmsclient.KeyUsage(999)},
		"mixed-with-one": {kmsclient.KeyUsageEncrypt, kmsclient.KeyUsage(999)},
	}
	for name, usage := range cases {
		t.Run(name, func(t *testing.T) {
			_, kms, tr := newImportVersionsClient(t)

			_, err := tr.Request(context.Background(), "quicbaas.KMS", "ImportKey", &kmsclient.ImportKeyRequest{
				Name:        "imported",
				KeyMaterial: []byte("k"),
				Algorithm:   kmsclient.AlgorithmAES256GCM,
				Usage:       usage,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "unknown key usage")
			assert.Empty(t, kms.imported)
		})
	}
}

// A request of neither accepted type is refused, and the error names both.
func TestEmbeddedKMS_ImportKey_WrongType(t *testing.T) {
	_, kms, tr := newImportVersionsClient(t)

	_, err := tr.Request(context.Background(), "quicbaas.KMS", "ImportKey", &kmsclient.GenerateKeyRequest{Name: "k"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "*service.ImportKeyRequest or *kms.ImportKeyRequest")
	assert.Empty(t, kms.imported)
}

// The service request type is still accepted as is.
func TestEmbeddedKMS_ImportKey_ServiceRequest(t *testing.T) {
	_, kms, tr := newImportVersionsClient(t)

	req := &service.ImportKeyRequest{KeyMaterial: []byte("k"), Name: "svc"}
	_, err := tr.Request(context.Background(), "quicbaas.KMS", "ImportKey", req)
	require.NoError(t, err)
	require.Len(t, kms.imported, 1)
	assert.Same(t, req, kms.imported[0])
}

// An SDK UpdateKeyStatusRequest disables one key version over the embedded
// transport; the other version stays enabled.
func TestEmbeddedKMS_UpdateKeyStatus_SDKRequestDisablesVersion(t *testing.T) {
	client, kms, _ := newImportVersionsClient(t)

	resp, err := client.UpdateKeyStatus(context.Background(), &kmsclient.UpdateKeyStatusRequest{
		KeyID: "key-1", Version: 2, Status: kmsclient.KeyStatusDisabled,
	})
	require.NoError(t, err)
	assert.Equal(t, kmsclient.KeyStatusDisabled, resp.Status)
	assert.Equal(t, 2, resp.Version)
	assert.Equal(t, service.KeyStatusDisabled, kms.versions[2].Status)
	assert.Equal(t, service.KeyStatusEnabled, kms.versions[1].Status)
}

// After a version is disabled, ListKeyVersions returns when it was
// disabled; a version that is still enabled has the zero time.
func TestEmbeddedKMS_ListKeyVersions_ReturnsDisabledAt(t *testing.T) {
	client, _, _ := newImportVersionsClient(t)
	ctx := context.Background()

	before := time.Now().UTC()
	_, err := client.UpdateKeyStatus(ctx, &kmsclient.UpdateKeyStatusRequest{
		KeyID: "key-1", Version: 2, Status: kmsclient.KeyStatusDisabled,
	})
	require.NoError(t, err)

	resp, err := client.ListKeyVersions(ctx, "key-1")
	require.NoError(t, err)
	require.Len(t, resp.Versions, 2)

	enabled, disabled := resp.Versions[0], resp.Versions[1]
	assert.Equal(t, 1, enabled.Version)
	assert.True(t, enabled.DisabledAt.IsZero())
	assert.Equal(t, 2, disabled.Version)
	assert.Equal(t, kmsclient.KeyStatusDisabled, disabled.Status)
	assert.False(t, disabled.DisabledAt.IsZero())
	assert.False(t, disabled.DisabledAt.Before(before))
}
