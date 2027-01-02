// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spf13/cobra"

	sdkiam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// resetOAuth2RegisterFlags clears the package-level register flags and restores
// them after the test, so each case starts from a known state.
func resetOAuth2RegisterFlags(t *testing.T) {
	t.Helper()
	origName := oauth2ClientName
	origMethod := oauth2ClientAuthMethod
	origGrant := oauth2ClientGrantTypes
	origScopes := oauth2ClientScopes
	origCert := oauth2ClientCertPEM
	origJWKS := oauth2ClientJWKS
	origJWKSURI := oauth2ClientJWKSURI
	t.Cleanup(func() {
		oauth2ClientName = origName
		oauth2ClientAuthMethod = origMethod
		oauth2ClientGrantTypes = origGrant
		oauth2ClientScopes = origScopes
		oauth2ClientCertPEM = origCert
		oauth2ClientJWKS = origJWKS
		oauth2ClientJWKSURI = origJWKSURI
	})
	oauth2ClientName = "svc"
	oauth2ClientGrantTypes = []string{"client_credentials"}
	oauth2ClientScopes = nil
	oauth2ClientCertPEM = ""
	oauth2ClientJWKS = ""
	oauth2ClientJWKSURI = ""
}

func TestBuildRegisterRequest_ClientSecretPost(t *testing.T) {
	resetOAuth2RegisterFlags(t)
	oauth2ClientAuthMethod = "CLIENT_SECRET_POST" // exercises ToLower normalization

	method, req, err := buildRegisterRequest(&cobra.Command{})
	require.NoError(t, err)
	assert.Equal(t, "client_secret_post", method)
	assert.Equal(t, sdkiam.TokenEndpointAuthClientSecretPost, req.TokenEndpointAuthMethod)
	assert.Equal(t, "svc", req.Name)
}

func TestBuildRegisterRequest_TLSClientAuthThumbprintIsTheCertificates(t *testing.T) {
	resetOAuth2RegisterFlags(t)
	certPath, cert := writePEMCert(t)
	oauth2ClientAuthMethod = "tls_client_auth"
	oauth2ClientCertPEM = certPath

	method, req, err := buildRegisterRequest(&cobra.Command{})
	require.NoError(t, err)
	assert.Equal(t, "tls_client_auth", method)
	assert.Equal(t, sdkiam.TokenEndpointAuthTLSClientAuth, req.TokenEndpointAuthMethod)
	assert.Equal(t, certThumbprint(cert), req.MTLSCertThumbprint)
}

func TestBuildRegisterRequest_TLSClientAuthWithPEM(t *testing.T) {
	resetOAuth2RegisterFlags(t)
	certPath, _ := writePEMCert(t)
	oauth2ClientAuthMethod = "tls_client_auth"
	oauth2ClientCertPEM = certPath

	_, req, err := buildRegisterRequest(&cobra.Command{})
	require.NoError(t, err)
	assert.NotEmpty(t, req.MTLSCertThumbprint)
	// tls_client_auth (unlike self_signed) records the subject DN.
	assert.Contains(t, req.MTLSSubjectDN, "test-client")
}

func TestBuildRegisterRequest_TLSClientAuthMissingCert(t *testing.T) {
	resetOAuth2RegisterFlags(t)
	oauth2ClientAuthMethod = "tls_client_auth"

	_, _, err := buildRegisterRequest(&cobra.Command{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tls_client_auth")
}

func TestBuildRegisterRequest_SelfSignedWithAddress(t *testing.T) {
	resetOAuth2RegisterFlags(t)
	oauth2ClientAuthMethod = "self_signed_tls_client_auth"
	oauth2ClientJWKSURI = "https://client.example.com/jwks.json"

	_, req, err := buildRegisterRequest(&cobra.Command{})
	require.NoError(t, err)
	assert.Equal(t, "https://client.example.com/jwks.json", req.JWKSURI)
	// self_signed does not populate the subject DN.
	assert.Empty(t, req.MTLSSubjectDN)
}

func TestBuildRegisterRequest_BadPEMPath(t *testing.T) {
	resetOAuth2RegisterFlags(t)
	oauth2ClientAuthMethod = "tls_client_auth"
	oauth2ClientCertPEM = "/nonexistent/path/cert.pem"

	_, _, err := buildRegisterRequest(&cobra.Command{})
	require.Error(t, err)
}

func TestBuildRegisterRequest_UnsupportedAuthMethod(t *testing.T) {
	resetOAuth2RegisterFlags(t)
	oauth2ClientAuthMethod = "none"

	_, _, err := buildRegisterRequest(&cobra.Command{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported --auth-method")
}
