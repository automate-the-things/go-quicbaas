//go:build !integration && hashicorpmetrics && local

package main

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

var (
	pssTestKeyOnce sync.Once
	pssTestKey     *rsa.PrivateKey
	pssTestKeyDER  []byte
)

// pssKey returns the RSA key shared by the RSA-PSS reply tests and its
// PKIX DER public key.
func pssKey(t *testing.T) (*rsa.PrivateKey, []byte) {
	t.Helper()
	pssTestKeyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
		if err != nil {
			panic(err)
		}
		pssTestKey, pssTestKeyDER = k, der
	})
	return pssTestKey, pssTestKeyDER
}

func pssSign(t *testing.T, digest []byte) []byte {
	t.Helper()
	k, _ := pssKey(t)
	sig, err := rsa.SignPSS(rand.Reader, k, crypto.SHA256, digest, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	require.NoError(t, err)
	return sig
}

func pkcs1Sign(t *testing.T, digest []byte) []byte {
	t.Helper()
	k, _ := pssKey(t)
	sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, digest)
	require.NoError(t, err)
	return sig
}

// pssDispatchTransport answers a sign ("Sign" or any "MCP" tool call) with
// signResp and "GetPublicKey" with the shared key, counting the lookups.
type pssDispatchTransport struct {
	signResp    interface{}
	der         []byte
	pubErr      error
	pubCalls    int
	lastBody    interface{}
	lastPubBody interface{}
}

func (m *pssDispatchTransport) Request(_ context.Context, svc, method string, body interface{}) (interface{}, error) {
	switch {
	case method == "GetPublicKey":
		m.pubCalls++
		m.lastPubBody = body
		if m.pubErr != nil {
			return nil, m.pubErr
		}
		return &service.GetPublicKeyResponse{PublicKey: m.der, Version: 1}, nil
	case method == "Sign" || svc == "MCP":
		m.lastBody = body
		return m.signResp, nil
	}
	return nil, fmt.Errorf("unexpected call %s/%s", svc, method)
}

func (m *pssDispatchTransport) RequestStream(_ context.Context, _, _ string, _ interface{}) (sdktransport.Stream, error) {
	return nil, nil
}

func (m *pssDispatchTransport) Conn() interface{} { return nil }
func (m *pssDispatchTransport) Close() error      { return nil }
func (m *pssDispatchTransport) Healthy() bool     { return true }

func TestVerifyPSSSignatureDER(t *testing.T) {
	_, der := pssKey(t)
	msg := []byte("message to sign")
	digest := sha256.Sum256(msg)

	t.Run("PSSMessage", func(t *testing.T) {
		sig := pssSign(t, digest[:])
		require.NoError(t, verifyPSSSignatureDER(der, msg, false, service.HashAlgSHA256, 0, sig))
		require.NoError(t, verifyPSSSignatureDER(der, msg, false, "", 0, sig))
	})

	t.Run("PSSPreHashed", func(t *testing.T) {
		sig := pssSign(t, digest[:])
		require.NoError(t, verifyPSSSignatureDER(der, digest[:], true, service.HashAlgSHA256, 0, sig))
	})

	t.Run("RefusesPKCS1v15", func(t *testing.T) {
		sig := pkcs1Sign(t, digest[:])
		assert.Error(t, verifyPSSSignatureDER(der, msg, false, service.HashAlgSHA256, 0, sig))
	})

	t.Run("RefusesECDSAKey", func(t *testing.T) {
		ek, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		ecDER, err := x509.MarshalPKIXPublicKey(&ek.PublicKey)
		require.NoError(t, err)
		assert.Error(t, verifyPSSSignatureDER(ecDER, msg, false, service.HashAlgSHA256, 0, pssSign(t, digest[:])))
	})

	t.Run("EnforcesRequestedSaltLength", func(t *testing.T) {
		k, _ := pssKey(t)
		salt32, err := rsa.SignPSS(rand.Reader, k, crypto.SHA256, digest[:], &rsa.PSSOptions{SaltLength: 32})
		require.NoError(t, err)
		assert.Error(t, verifyPSSSignatureDER(der, msg, false, service.HashAlgSHA256, 20, salt32), "wire salt 20")
		require.NoError(t, verifyPSSSignatureDER(der, msg, false, service.HashAlgSHA256, 32, salt32))
		require.NoError(t, verifyPSSSignatureDER(der, msg, false, service.HashAlgSHA256, service.PSSSaltLengthAuto, salt32))

		salt20, err := rsa.SignPSS(rand.Reader, k, crypto.SHA256, digest[:], &rsa.PSSOptions{SaltLength: 20})
		require.NoError(t, err)
		assert.Error(t, verifyPSSSignatureDER(der, msg, false, service.HashAlgSHA256, 0, salt20), "wire 0 is a salt equal to the hash")
		require.NoError(t, verifyPSSSignatureDER(der, msg, false, service.HashAlgSHA256, 0, pssSign(t, digest[:])))
	})

	t.Run("RefusesSHA3", func(t *testing.T) {
		assert.Error(t, verifyPSSSignatureDER(der, msg, false, service.HashAlgorithm("SHA3-256"), 0, pssSign(t, digest[:])))
	})
}

func TestMCPCryptoClient_KMSSign_ChecksPSSReply(t *testing.T) {
	ctx := context.Background()
	_, der := pssKey(t)
	msg := []byte("message to sign")
	digest := sha256.Sum256(msg)

	reply := func(sig []byte) map[string]interface{} {
		return map[string]interface{}{
			"key_id":      "sign-key",
			"key_version": float64(1),
			"signature":   base64.StdEncoding.EncodeToString(sig),
		}
	}
	pssReq := func() *service.SignRequest {
		return &service.SignRequest{KeyID: "sign-key", Message: msg, HashAlgorithm: service.HashAlgSHA256, Padding: service.SignaturePaddingPSS}
	}

	t.Run("RefusesPKCS1v15Reply", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pkcs1Sign(t, digest[:])), der: der}
		c := &mcpCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.Error(t, err)
		assert.Nil(t, resp)
		assert.Equal(t, 1, tr.pubCalls)
	})

	t.Run("AcceptsPSSReply", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pssSign(t, digest[:])), der: der}
		c := &mcpCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "sign-key", resp.KeyID)
	})

	t.Run("PKCS1v15RequestNoLookup", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pkcs1Sign(t, digest[:])), der: der}
		c := &mcpCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		req := pssReq()
		req.Padding = service.SignaturePaddingPKCS1v15
		_, err := c.KMSSign(ctx, req)
		require.NoError(t, err)
		req.Padding = ""
		_, err = c.KMSSign(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, 0, tr.pubCalls)
	})

	t.Run("LookupError", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pssSign(t, digest[:])), der: der, pubErr: fmt.Errorf("lookup down")}
		c := &mcpCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "lookup down")
		assert.Nil(t, resp)
	})
}

func TestSDKCryptoClient_KMSSign_ChecksPSSReply(t *testing.T) {
	ctx := context.Background()
	_, der := pssKey(t)
	msg := []byte("message to sign")
	digest := sha256.Sum256(msg)

	reply := func(sig []byte) *service.SignResponse {
		return &service.SignResponse{KeyID: "sign-key", KeyVersion: 1, Signature: sig}
	}
	pssReq := func() *service.SignRequest {
		return &service.SignRequest{KeyID: "sign-key", Message: msg, HashAlgorithm: service.HashAlgSHA256, Padding: service.SignaturePaddingPSS}
	}

	t.Run("RefusesPKCS1v15Reply", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pkcs1Sign(t, digest[:])), der: der}
		c := &sdkCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.Error(t, err)
		assert.Nil(t, resp)
		assert.Equal(t, 1, tr.pubCalls)
	})

	t.Run("AcceptsPSSReply", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pssSign(t, digest[:])), der: der}
		c := &sdkCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "sign-key", resp.KeyID)
	})

	t.Run("PKCS1v15RequestNoLookup", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pkcs1Sign(t, digest[:])), der: der}
		c := &sdkCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		req := pssReq()
		req.Padding = service.SignaturePaddingPKCS1v15
		_, err := c.KMSSign(ctx, req)
		require.NoError(t, err)
		req.Padding = ""
		_, err = c.KMSSign(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, 0, tr.pubCalls)
	})

	t.Run("LookupError", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pssSign(t, digest[:])), der: der, pubErr: fmt.Errorf("lookup down")}
		c := &sdkCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "lookup down")
		assert.Nil(t, resp)
	})
}
