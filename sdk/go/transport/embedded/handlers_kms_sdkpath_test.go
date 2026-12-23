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
	"crypto/x509"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	kmsclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/kms"
)

func newKMSTransport(t *testing.T) *Transport {
	t.Helper()
	tr, err := New(&mockQuicBaaS{kmsService: &mockKMSService{}})
	require.NoError(t, err)
	return tr
}

// TestHandleKMSGenerateKey_SDKClientType drives the GenerateKey handler with
// the SDK client request type, exercising sdkAlgToKeyAttributes and
// convertSDKUsagesToService across every algorithm and usage value.
func TestHandleKMSGenerateKey_SDKClientType(t *testing.T) {
	tr := newKMSTransport(t)
	ctx := context.Background()

	algorithms := []kmsclient.KeyAlgorithm{
		kmsclient.AlgorithmAES256GCM,
		kmsclient.AlgorithmChaCha20Poly1305,
		kmsclient.AlgorithmRSA2048,
		kmsclient.AlgorithmRSA4096,
		kmsclient.AlgorithmECDSAP256,
		kmsclient.AlgorithmECDSAP384,
		kmsclient.AlgorithmED25519,
		kmsclient.KeyAlgorithm(9999), // default branch
	}
	usages := []kmsclient.KeyUsage{
		kmsclient.KeyUsageEncrypt,
		kmsclient.KeyUsageDecrypt,
		kmsclient.KeyUsageSign,
		kmsclient.KeyUsageVerify,
		kmsclient.KeyUsageWrap,
		kmsclient.KeyUsageUnwrap,
		kmsclient.KeyUsage(9999), // default branch
	}

	for _, alg := range algorithms {
		req := &kmsclient.GenerateKeyRequest{
			Name:      "k",
			Algorithm: alg,
			Usage:     usages,
		}
		resp, err := tr.Request(ctx, "quicbaas.KMS", "GenerateKey", req)
		require.NoError(t, err)
		assert.NotNil(t, resp)
	}
}

// generateRecordingKMSService keeps the GenerateKey request the handler built so a
// test can assert which SDK fields reached the service layer.
type generateRecordingKMSService struct {
	mockKMSService
	generated *service.GenerateKeyRequest
}

func (r *generateRecordingKMSService) GenerateKey(_ context.Context, req *service.GenerateKeyRequest) (*service.GenerateKeyResponse, error) {
	r.generated = req
	return &service.GenerateKeyResponse{}, nil
}

func TestHandleKMSGenerateKey_CarriesDescriptionTagsOwner(t *testing.T) {
	kmsSvc := &generateRecordingKMSService{}
	tr, err := New(&mockQuicBaaS{kmsService: kmsSvc})
	require.NoError(t, err)

	_, err = tr.Request(context.Background(), "quicbaas.KMS", "GenerateKey", &kmsclient.GenerateKeyRequest{
		Name:        "k",
		Algorithm:   kmsclient.AlgorithmAES256GCM,
		Description: "d",
		Tags:        map[string]string{"env": "prod"},
		Owner:       "svc-a",
	})
	require.NoError(t, err)

	require.NotNil(t, kmsSvc.generated)
	assert.Equal(t, "d", kmsSvc.generated.Description)
	assert.Equal(t, map[string]string{"env": "prod"}, kmsSvc.generated.Tags)
	assert.Equal(t, "svc-a", kmsSvc.generated.Owner)
}

func TestHandleKMSGenerateKey_WrongType(t *testing.T) {
	tr := newKMSTransport(t)
	resp, err := tr.Request(context.Background(), "quicbaas.KMS", "GenerateKey", &service.PutRequest{})
	require.Error(t, err)
	assert.Nil(t, resp)
}

// sdkKeyIDReq mimics the unexported SDK request structs that carry only a
// KeyID, exercising the reflection-based fallback in GetKey/GetPublicKey.
type sdkKeyIDReq struct{ KeyID string }

func TestHandleKMSGetPublicKey_AllPaths(t *testing.T) {
	tr := newKMSTransport(t)
	ctx := context.Background()

	t.Run("service type", func(t *testing.T) {
		resp, err := tr.Request(ctx, "quicbaas.KMS", "GetPublicKey", &service.GetPublicKeyRequest{KeyID: "k1"})
		require.NoError(t, err)
		assert.NotNil(t, resp)
	})

	t.Run("sdk struct via reflection", func(t *testing.T) {
		resp, err := tr.Request(ctx, "quicbaas.KMS", "GetPublicKey", &sdkKeyIDReq{KeyID: "k1"})
		require.NoError(t, err)
		assert.NotNil(t, resp)
	})

	t.Run("non-struct request", func(t *testing.T) {
		bad := "not-a-struct"
		resp, err := tr.Request(ctx, "quicbaas.KMS", "GetPublicKey", &bad)
		require.Error(t, err)
		assert.Nil(t, resp)
	})

	t.Run("struct missing KeyID", func(t *testing.T) {
		resp, err := tr.Request(ctx, "quicbaas.KMS", "GetPublicKey", &struct{ Other string }{})
		require.Error(t, err)
		assert.Nil(t, resp)
	})

	t.Run("not configured", func(t *testing.T) {
		nt, err := New(&mockQuicBaaS{})
		require.NoError(t, err)
		resp, err := nt.Request(ctx, "quicbaas.KMS", "GetPublicKey", &service.GetPublicKeyRequest{})
		require.Error(t, err)
		assert.Nil(t, resp)
	})
}

func TestHandleKMSGetKey_ReflectionPaths(t *testing.T) {
	tr := newKMSTransport(t)
	ctx := context.Background()

	t.Run("sdk struct via reflection", func(t *testing.T) {
		resp, err := tr.Request(ctx, "quicbaas.KMS", "GetKey", &sdkKeyIDReq{KeyID: "k1"})
		require.NoError(t, err)
		assert.NotNil(t, resp)
	})

	t.Run("non-struct request", func(t *testing.T) {
		bad := 42
		resp, err := tr.Request(ctx, "quicbaas.KMS", "GetKey", &bad)
		require.Error(t, err)
		assert.Nil(t, resp)
	})

	t.Run("struct missing KeyID", func(t *testing.T) {
		resp, err := tr.Request(ctx, "quicbaas.KMS", "GetKey", &struct{ Other string }{})
		require.Error(t, err)
		assert.Nil(t, resp)
	})
}

// dekPathReq mimics the dek SDK's unexported getDEKRequest{Path} so the
// dekRequestPath reflection fallback is exercised.
// TestDEKRequestPath_EdgeCases drives the structural extraction helper.
// TestStringToKeyAlgorithm covers every branch of the string->enum mapping.
// TestSDKAlgToKeyAttributes verifies the algorithm-to-attributes mapping.
func TestSDKAlgToKeyAttributes(t *testing.T) {
	assert.Equal(t, xkmssdk.SymmetricAES256GCM, sdkAlgToKeyAttributes(kmsclient.AlgorithmAES256GCM).SymmetricAlgorithm)
	assert.Equal(t, xkmssdk.SymmetricChaCha20Poly1305, sdkAlgToKeyAttributes(kmsclient.AlgorithmChaCha20Poly1305).SymmetricAlgorithm)

	rsa := sdkAlgToKeyAttributes(kmsclient.AlgorithmRSA2048)
	assert.Equal(t, x509.RSA, rsa.KeyAlgorithm)
	require.NotNil(t, rsa.RSAAttributes)
	assert.Equal(t, 2048, rsa.RSAAttributes.KeySize)

	ecdsa := sdkAlgToKeyAttributes(kmsclient.AlgorithmECDSAP384)
	assert.Equal(t, x509.ECDSA, ecdsa.KeyAlgorithm)
	require.NotNil(t, ecdsa.ECCAttributes)

	ed := sdkAlgToKeyAttributes(kmsclient.AlgorithmED25519)
	assert.Equal(t, x509.Ed25519, ed.KeyAlgorithm)

	// Default branch falls back to AES-256-GCM.
	assert.Equal(t, xkmssdk.SymmetricAES256GCM, sdkAlgToKeyAttributes(kmsclient.KeyAlgorithm(9999)).SymmetricAlgorithm)
}

// TestConvertSDKUsageToService covers the usage enum mapping including the
// default branch.
func TestConvertSDKUsageToService(t *testing.T) {
	assert.Equal(t, service.KeyUsageEncrypt, convertSDKUsageToService(kmsclient.KeyUsageEncrypt))
	assert.Equal(t, service.KeyUsageDecrypt, convertSDKUsageToService(kmsclient.KeyUsageDecrypt))
	assert.Equal(t, service.KeyUsageSign, convertSDKUsageToService(kmsclient.KeyUsageSign))
	assert.Equal(t, service.KeyUsageVerify, convertSDKUsageToService(kmsclient.KeyUsageVerify))
	assert.Equal(t, service.KeyUsageWrapKey, convertSDKUsageToService(kmsclient.KeyUsageWrap))
	assert.Equal(t, service.KeyUsageWrapKey, convertSDKUsageToService(kmsclient.KeyUsageUnwrap))
	assert.Equal(t, service.KeyUsageEncrypt, convertSDKUsageToService(kmsclient.KeyUsage(9999)))

	// Empty slice short-circuits to nil.
	assert.Nil(t, convertSDKUsagesToService(nil))
}
