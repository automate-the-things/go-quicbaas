// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

//go:build integration && rest

package login

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
	webauthnclient "github.com/jeremyhahn/go-xkms/sdk/go/webauthnclient"
	"github.com/quic-go/quic-go/http3"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"

	"github.com/stretchr/testify/require"
)

// oidcSigningKeyRotatePath is the hosted rotation of the platform OIDC signing
// key, for a caller in the system tenant.
const oidcSigningKeyRotatePath = "/api/v1/xkms/keys/oidc-replicated:::oidc-signing/rotate"

// signingKeySpread is how long the nodes have to publish a rotated signing key.
// Each node rereads the key versions every second.
const signingKeySpread = 15 * time.Second

// jwksSource is one transport that serves the published key set.
type jwksSource struct {
	transport loginTransport
	client    *http.Client
	baseURL   string
}

// jwksSources returns the first node's key set over REST and over QUIC. Neither
// client presents a certificate: the key set is public.
func jwksSources(t *testing.T) []jwksSource {
	t.Helper()

	rest := &http.Transport{TLSClientConfig: noCertTLSConfig(t), TLSHandshakeTimeout: 10 * time.Second}
	t.Cleanup(rest.CloseIdleConnections)
	quic := &http3.Transport{TLSClientConfig: helpers.QUICTLSConfig(noCertTLSConfig(t))}
	t.Cleanup(func() { _ = quic.Close() })

	return []jwksSource{
		{
			transport: transportREST,
			client:    &http.Client{Transport: rest, Timeout: 30 * time.Second},
			baseURL:   helpers.GetRESTEndpoints()[0],
		},
		{
			transport: transportQUIC,
			client:    &http.Client{Transport: quic, Timeout: 30 * time.Second},
			baseURL:   "https://" + helpers.GetQUICEndpoints()[0],
		},
	}
}

// fetchPublishedJWKS reads /.well-known/jwks.json with no credential.
func fetchPublishedJWKS(ctx context.Context, client *http.Client, baseURL string) (*jose.JSONWebKeySet, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(baseURL, "/")+"/.well-known/jwks.json", nil)
	if err != nil {
		return nil, &BearerValidationError{Reason: "build jwks request: " + err.Error()}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &BearerValidationError{Reason: "jwks request: " + err.Error()}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &BearerValidationError{Reason: "read jwks: " + err.Error()}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &BearerValidationError{Reason: fmt.Sprintf("jwks returned %d: %s", resp.StatusCode, body)}
	}
	var keys jose.JSONWebKeySet
	if err := json.Unmarshal(body, &keys); err != nil {
		return nil, &BearerValidationError{Reason: "decode jwks: " + err.Error()}
	}
	return &keys, nil
}

// verifyWithJWKS verifies token as an outside relying party does, with a
// standard JWT library and nothing but the key set, and returns the kid of the
// key that verified it.
func verifyWithJWKS(token string, keys *jose.JSONWebKeySet) (string, error) {
	var kid string
	_, err := jwt.Parse(token, func(parsed *jwt.Token) (any, error) {
		kid, _ = parsed.Header["kid"].(string)
		if kid == "" {
			return nil, &BearerValidationError{Reason: "token header carries no kid"}
		}
		matches := keys.Key(kid)
		if len(matches) != 1 {
			return nil, &BearerValidationError{
				Reason: fmt.Sprintf("key set holds %d keys with kid %q, want 1", len(matches), kid),
			}
		}
		return matches[0].Public().Key, nil
	}, jwt.WithValidMethods([]string{"ES256"}))
	if err != nil {
		return "", err
	}
	return kid, nil
}

// TestFIDO2_LoginTokenVerifiesFromPublishedJWKS proves that a passkey login's
// bearer verifies with the published key set alone, over both transports that
// serve it, and that one rotation of the signing key breaks neither a token
// signed before it nor a token signed after it, with the key set of any node.
//
// It is not parallel and rotates exactly once: the key manager keeps one
// superseded key, so a second rotation would invalidate the live tokens of
// other tests on the shared cluster.
func TestFIDO2_LoginTokenVerifiesFromPublishedJWKS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	c, err := newLoginClient(t, transportREST, mtlsTLSConfig(t))
	require.NoError(t, err, "build login client")
	defer c.Close()

	adapter := webauthnclient.NewSoftwareAdapter()
	require.NotEmpty(t, enrollAdminPasskey(ctx, t, c, adapter), "enrolment must mint a credential id")
	admin := resolveEnrolledAdmin(ctx, t, c, transportREST)
	require.NotEmpty(t, admin.Email, "the enrolled admin must carry an email login key")

	sources := jwksSources(t)

	first, err := passkeyLogin(ctx, c, adapter, admin.Email)
	require.NoError(t, err, "passkey login before the rotation")
	require.NotEmpty(t, first.Bearer, "login must mint a bearer")

	var before *jose.JSONWebKeySet
	var oldKID string
	for _, src := range sources {
		keys, err := fetchPublishedJWKS(ctx, src.client, src.baseURL)
		require.NoError(t, err, "[%s] fetch the key set before the rotation", src.transport)
		kid, err := verifyWithJWKS(first.Bearer, keys)
		require.NoError(t, err, "[%s] the bearer must verify from the published key set", src.transport)
		if src.transport == transportREST {
			before, oldKID = keys, kid
		}
	}
	require.NotNil(t, before, "the REST key set before the rotation")

	body, status, err := newRESTCeremonyClient(t, mtlsTLSConfig(t)).post(ctx, oidcSigningKeyRotatePath, nil)
	require.NoError(t, err, "rotate the OIDC signing key")
	require.Equal(t, http.StatusOK, status, "rotate the OIDC signing key: %s", string(body))

	second, err := passkeyLogin(ctx, c, adapter, admin.Email)
	require.NoError(t, err, "passkey login after the rotation")
	require.NotEmpty(t, second.Bearer, "login must mint a bearer")

	var rotatedKID string
	for _, src := range sources {
		keys, err := fetchPublishedJWKS(ctx, src.client, src.baseURL)
		require.NoError(t, err, "[%s] fetch the key set after the rotation", src.transport)

		newKID, err := verifyWithJWKS(second.Bearer, keys)
		require.NoError(t, err, "[%s] the bearer signed after the rotation must verify", src.transport)
		require.NotEqual(t, oldKID, newKID, "[%s] the rotation must change the signing key", src.transport)

		kid, err := verifyWithJWKS(first.Bearer, keys)
		require.NoError(t, err, "[%s] the bearer signed before the rotation must still verify", src.transport)
		require.Equal(t, oldKID, kid, "[%s] the first bearer keeps its kid", src.transport)
		rotatedKID = newKID
	}

	// The rotation ran on the first node. Every node must take the new key: one
	// that does not refuses each bearer signed after the rotation.
	require.NoError(t, helpers.WaitForSigningKeyOnEveryNode(ctx, rotatedKID, signingKeySpread))
	rest := sources[0].client
	for _, node := range helpers.GetRESTEndpoints() {
		keys, err := fetchPublishedJWKS(ctx, rest, node)
		require.NoError(t, err, "[%s] fetch the node's key set after the rotation", node)
		kid, err := verifyWithJWKS(second.Bearer, keys)
		require.NoError(t, err, "[%s] the first node's new bearer must verify from this node's key set", node)
		require.Equal(t, rotatedKID, kid, "[%s] the new bearer keeps its kid", node)
		kid, err = verifyWithJWKS(first.Bearer, keys)
		require.NoError(t, err, "[%s] the bearer signed before the rotation must still verify from this node's key set", node)
		require.Equal(t, oldKID, kid, "[%s] the first bearer keeps its kid", node)
	}

	// Control: the key set from before the rotation does not hold the new key,
	// so the verifications above did depend on the published keys.
	_, err = verifyWithJWKS(second.Bearer, before)
	var unknownKey *BearerValidationError
	require.ErrorAs(t, err, &unknownKey, "the new bearer must not verify from the old key set")
}
