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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// ownDPoPKey is a key a client binds its tokens to. A nil key binds nothing.
type ownDPoPKey struct {
	private *ecdsa.PrivateKey
	jwk     map[string]string
}

func newOwnDPoPKey(t *testing.T) *ownDPoPKey {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	point, err := private.PublicKey.ECDH()
	require.NoError(t, err)
	// An uncompressed point is 0x04, then the two 32-byte coordinates.
	raw := point.Bytes()
	return &ownDPoPKey{private: private, jwk: map[string]string{
		"kty": "EC", "crv": "P-256",
		"x": base64.RawURLEncoding.EncodeToString(raw[1:33]),
		"y": base64.RawURLEncoding.EncodeToString(raw[33:]),
	}}
}

// thumbprint is the RFC 7638 thumbprint of the key, "" for no key.
func (k *ownDPoPKey) thumbprint() string {
	if k == nil {
		return ""
	}
	sum := sha256.Sum256([]byte(`{"crv":"P-256","kty":"EC","x":"` + k.jwk["x"] + `","y":"` + k.jwk["y"] + `"}`))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// renewal is the request that renews refresh, with the proof of the key.
func (k *ownDPoPKey) renewal(t *testing.T, refresh string) iam.SessionRefreshRequest {
	t.Helper()
	req := iam.SessionRefreshRequest{RefreshToken: refresh}
	if k == nil {
		return req
	}
	req.DPoPMethod, req.DPoPURI = http.MethodPost, "https://issuer.test/refresh"
	proof := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{
		"htm": req.DPoPMethod, "htu": req.DPoPURI, "jti": rand.Text(), "iat": time.Now().Unix(),
	})
	proof.Header["typ"], proof.Header["jwk"] = "dpop+jwt", k.jwk
	signed, err := proof.SignedString(k.private)
	require.NoError(t, err)
	req.DPoPProof = signed
	return req
}
