//go:build !integration && hashicorpmetrics && local

package main

import (
	"context"
	"crypto"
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

func TestMCPCryptoClient_KMSSign_ChecksPSSReply(t *testing.T) {
	ctx := context.Background()
	_, der := pssKey(t)
	msg := []byte("message to sign")
	digest := sha256.Sum256(msg)

	// reply builds an MCP tool result; padding "" omits the confirmation,
	// as a server that predates it does.
	reply := func(sig []byte, padding string, salt int) map[string]interface{} {
		m := map[string]interface{}{
			"key_id":      "sign-key",
			"key_version": float64(1),
			"signature":   base64.StdEncoding.EncodeToString(sig),
		}
		if padding != "" {
			m["padding"] = padding
			m["pss_salt_length"] = float64(salt)
		}
		return m
	}
	pssReq := func() *service.SignRequest {
		return &service.SignRequest{KeyID: "sign-key", Message: msg, HashAlgorithm: service.HashAlgSHA256, Padding: service.SignaturePaddingPSS}
	}
	lookupDenied := fmt.Errorf("permission denied: keys:get")

	t.Run("RefusesLegacyReply", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pkcs1Sign(t, digest[:]), "", 0), der: der}
		c := &mcpCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "did not confirm RSA-PSS")
		assert.Nil(t, resp)
		assert.Equal(t, 0, tr.pubCalls)
	})

	t.Run("RefusesOtherSalt", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pssSign(t, digest[:]), string(service.SignaturePaddingPSS), -1), der: der}
		c := &mcpCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.Error(t, err)
		assert.Nil(t, resp)
	})

	t.Run("ConfirmedReplyNeedsNoPublicKeyLookup", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pssSign(t, digest[:]), string(service.SignaturePaddingPSS), 0), der: der, pubErr: lookupDenied}
		c := &mcpCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "sign-key", resp.KeyID)
		assert.Equal(t, service.SignaturePaddingPSS, resp.Padding)
		assert.Equal(t, 0, tr.pubCalls)
	})

	t.Run("PKCS1v15RequestAcceptsLegacyReply", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pkcs1Sign(t, digest[:]), "", 0), der: der}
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
}

func TestSDKCryptoClient_KMSSign_ChecksPSSReply(t *testing.T) {
	ctx := context.Background()
	_, der := pssKey(t)
	msg := []byte("message to sign")
	digest := sha256.Sum256(msg)

	// reply builds a sign reply; padding "" is a server that predates the
	// confirmation.
	reply := func(sig []byte, padding service.SignaturePadding, salt int) *service.SignResponse {
		return &service.SignResponse{KeyID: "sign-key", KeyVersion: 1, Signature: sig, Padding: padding, PSSSaltLength: salt}
	}
	pssReq := func() *service.SignRequest {
		return &service.SignRequest{KeyID: "sign-key", Message: msg, HashAlgorithm: service.HashAlgSHA256, Padding: service.SignaturePaddingPSS}
	}
	lookupDenied := fmt.Errorf("permission denied: keys:get")

	t.Run("RefusesLegacyReply", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pkcs1Sign(t, digest[:]), "", 0), der: der}
		c := &sdkCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "did not confirm RSA-PSS")
		assert.Nil(t, resp)
		assert.Equal(t, 0, tr.pubCalls)
	})

	t.Run("RefusesOtherSalt", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pssSign(t, digest[:]), service.SignaturePaddingPSS, -1), der: der}
		c := &sdkCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.Error(t, err)
		assert.Nil(t, resp)
	})

	t.Run("ConfirmedReplyNeedsNoPublicKeyLookup", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pssSign(t, digest[:]), service.SignaturePaddingPSS, 0), der: der, pubErr: lookupDenied}
		c := &sdkCryptoClient{sdk: &sdkTestClient{mockTransport: tr}}
		resp, err := c.KMSSign(ctx, pssReq())
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "sign-key", resp.KeyID)
		assert.Equal(t, 0, tr.pubCalls)
	})

	t.Run("PKCS1v15RequestAcceptsLegacyReply", func(t *testing.T) {
		tr := &pssDispatchTransport{signResp: reply(pkcs1Sign(t, digest[:]), "", 0), der: der}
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
}
