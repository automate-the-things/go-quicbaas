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

package iam

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"slices"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// Token endpoint auth method constants (RFC 8705).
const (
	// AuthMethodClientSecretBasic is the default HTTP Basic client auth method.
	AuthMethodClientSecretBasic = "client_secret_basic"

	// AuthMethodClientSecretPost sends the secret as a form parameter.
	AuthMethodClientSecretPost = "client_secret_post"

	// AuthMethodTLSClientAuth validates the client cert against a PKI trust chain
	// and matches by Subject DN or SAN dNSName (RFC 8705 §2.1).
	AuthMethodTLSClientAuth = "tls_client_auth"

	// AuthMethodSelfSignedTLSClientAuth validates by the certificates the client
	// has registered, without requiring a PKI chain (RFC 8705 §2.2).
	AuthMethodSelfSignedTLSClientAuth = "self_signed_tls_client_auth"
)

// methodAcceptsSecret reports whether a client registered with method may
// authenticate with its client secret. A client registered or switched to a
// certificate method is refused a secret on every path that takes one, so a
// secret it was once issued never outlives its certificates. A record with no
// method (written before the method was recorded) keeps its secret.
func methodAcceptsSecret(method string) bool {
	return method != AuthMethodTLSClientAuth && method != AuthMethodSelfSignedTLSClientAuth
}

// methodNeedsSecret reports whether a client of method authenticates with a
// client secret and with nothing else.
func methodNeedsSecret(method string) bool {
	return method == AuthMethodClientSecretBasic || method == AuthMethodClientSecretPost
}

// MTLSClientAuthenticator authenticates a confidential OAuth2 client that
// presents an X.509 client certificate at the token endpoint (RFC 8705).
type MTLSClientAuthenticator interface {
	// AuthenticateClient verifies the presented certificate and returns the
	// matching OAuth2 client, or an error if authentication fails.
	AuthenticateClient(ctx context.Context, cert *x509.Certificate, clientID string) (*Application, error)
}

// CertThumbprintS256 returns the base64url-encoded SHA-256 thumbprint of the
// given certificate's raw DER bytes as defined in RFC 8705 §3.1 and RFC 7517.
func CertThumbprintS256(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// supportedTokenEndpointAuthMethods lists every token endpoint auth method
// the authorization server accepts, in discovery order.
var supportedTokenEndpointAuthMethods = []string{
	AuthMethodClientSecretBasic,
	AuthMethodClientSecretPost,
	AuthMethodTLSClientAuth,
	AuthMethodSelfSignedTLSClientAuth,
}

// ValidateTokenEndpointAuthMethod reports ErrInvalidTokenEndpointAuthMethod
// when method is not a supported token endpoint auth method.
func ValidateTokenEndpointAuthMethod(method string) error {
	if !slices.Contains(supportedTokenEndpointAuthMethods, method) {
		return ErrInvalidTokenEndpointAuthMethod
	}
	return nil
}

// ValidateCertThumbprint reports ErrMTLSInvalidThumbprint when thumbprint is
// not an unpadded base64url SHA-256 digest, the form CertThumbprintS256
// produces.
func ValidateCertThumbprint(thumbprint string) error {
	sum, err := base64.RawURLEncoding.Strict().DecodeString(thumbprint)
	if err != nil || len(sum) != sha256.Size {
		return ErrMTLSInvalidThumbprint
	}
	return nil
}

// pkiClientAuth authenticates clients whose certificate chains to an operator-
// trusted root pool and whose Subject DN or SAN dNSName matches the registered
// client metadata (RFC 8705 §2.1).
type pkiClientAuth struct {
	roots       *x509.CertPool
	rootsSource func() *x509.CertPool
	storage     AppStorage
}

// NewPKIClientAuth creates a PKI-based client authenticator.
// roots is the operator-managed pool of trusted CA certificates.
func NewPKIClientAuth(roots *x509.CertPool, storage AppStorage) MTLSClientAuthenticator {
	return &pkiClientAuth{roots: roots, storage: storage}
}

// NewPKIClientAuthFromSource creates a PKI-based client authenticator that
// reads the trusted pool from source at each authentication, so a trust set
// that changes while the server runs (a cluster's member CAs) is the one each
// chain is verified against. A nil pool from source falls back to roots.
func NewPKIClientAuthFromSource(roots *x509.CertPool, source func() *x509.CertPool, storage AppStorage) MTLSClientAuthenticator {
	return &pkiClientAuth{roots: roots, rootsSource: source, storage: storage}
}

// trustedRoots returns the pool a client chain is verified against.
func (a *pkiClientAuth) trustedRoots() *x509.CertPool {
	if a.rootsSource != nil {
		if pool := a.rootsSource(); pool != nil {
			return pool
		}
	}
	return a.roots
}

// AuthenticateClient verifies the cert chain and resolves the OAuth2 client by
// Subject DN or SAN dNSName match per RFC 8705 §2.1.
func (a *pkiClientAuth) AuthenticateClient(ctx context.Context, cert *x509.Certificate, clientID string) (*Application, error) {
	if cert == nil {
		return nil, ErrMTLSNoCertificate
	}

	// Verify the certificate chain against the trusted root pool.
	opts := x509.VerifyOptions{
		Roots:     a.trustedRoots(),
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if _, err := cert.Verify(opts); err != nil {
		return nil, &MTLSCertVerificationError{Cause: err}
	}

	app, err := a.storage.GetApp(ctx, clientID)
	if err != nil {
		// An unknown or undecodable client is a credential failure; a store
		// fault says nothing about the client and answers unavailable.
		if dberrors.IsNotFound(err) || errors.As(err, new(*appRecordCorruptError)) {
			return nil, ErrMTLSClientNotFound
		}
		return nil, dberrors.Wrap(&clientStoreUnavailableError{ClientID: clientID, Cause: err}, dberrors.ErrUnavailable, "iam.mtls.authenticate_client")
	}

	// A disabled client gets the answer an unknown one gets.
	if app.Disabled {
		return nil, ErrMTLSClientNotFound
	}

	if app.TokenEndpointAuthMethod != AuthMethodTLSClientAuth {
		return nil, ErrMTLSAuthMethodMismatch
	}

	// Match by Subject DN or SAN dNSName per RFC 8705 §2.1.
	if !a.matchesClient(cert, app) {
		return nil, ErrMTLSCertMismatch
	}

	return app, nil
}

// matchesClient returns true when the certificate's Subject DN or any SAN
// dNSName matches the registered client metadata.
func (a *pkiClientAuth) matchesClient(cert *x509.Certificate, app *Application) bool {
	if app.MTLSSubjectDN != "" && cert.Subject.String() == app.MTLSSubjectDN {
		return true
	}
	if app.MTLSSANDNS != "" {
		for _, san := range cert.DNSNames {
			if san == app.MTLSSANDNS {
				return true
			}
		}
	}
	return false
}

// selfSignedClientAuth authenticates clients by the certificates they have
// registered (RFC 8705 §2.2). No PKI chain validation is performed; being one
// of the registered certificates is the binding.
type selfSignedClientAuth struct {
	storage      AppStorage
	certificates *ClientCertificateVerifier
}

// SelfSignedClientAuthOption configures NewSelfSignedClientAuth.
type SelfSignedClientAuthOption func(*selfSignedClientAuthOptions)

type selfSignedClientAuthOptions struct {
	keySetTransport ClientKeySetTransport
}

// WithClientKeySetTransport sets the transport a client's jwks_uri is read
// with. Without it no jwks_uri is read: such clients are refused, and clients
// with a registered jwks or a pinned thumbprint are not affected.
func WithClientKeySetTransport(transport ClientKeySetTransport) SelfSignedClientAuthOption {
	return func(o *selfSignedClientAuthOptions) { o.keySetTransport = transport }
}

// NewSelfSignedClientAuth creates an authenticator for clients of the method
// self_signed_tls_client_auth.
func NewSelfSignedClientAuth(storage AppStorage, opts ...SelfSignedClientAuthOption) MTLSClientAuthenticator {
	var o selfSignedClientAuthOptions
	for _, opt := range opts {
		opt(&o)
	}
	return &selfSignedClientAuth{storage: storage, certificates: NewClientCertificateVerifier(o.keySetTransport)}
}

// AuthenticateClient verifies that cert is one of the client's certificates
// and is within its validity period.
func (a *selfSignedClientAuth) AuthenticateClient(ctx context.Context, cert *x509.Certificate, clientID string) (*Application, error) {
	if cert == nil {
		return nil, ErrMTLSNoCertificate
	}

	app, err := a.storage.GetApp(ctx, clientID)
	if err != nil {
		// An unknown or undecodable client is a credential failure; a store
		// fault says nothing about the client and answers unavailable.
		if dberrors.IsNotFound(err) || errors.As(err, new(*appRecordCorruptError)) {
			return nil, ErrMTLSClientNotFound
		}
		return nil, dberrors.Wrap(&clientStoreUnavailableError{ClientID: clientID, Cause: err}, dberrors.ErrUnavailable, "iam.mtls.authenticate_client")
	}

	// A disabled client gets the answer an unknown one gets.
	if app.Disabled {
		return nil, ErrMTLSClientNotFound
	}

	if app.TokenEndpointAuthMethod != AuthMethodSelfSignedTLSClientAuth {
		return nil, ErrMTLSAuthMethodMismatch
	}

	if err := a.certificates.Verify(ctx, app, cert); err != nil {
		return nil, err
	}

	return app, nil
}

// PinMTLSCert parses a PEM-encoded certificate and stores its SHA-256
// thumbprint on the application for self_signed_tls_client_auth registration.
func (app *Application) PinMTLSCert(certPEM []byte) error {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return ErrMTLSInvalidCertPEM
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return &MTLSCertParseError{Cause: err}
	}
	app.MTLSCertThumbprint = CertThumbprintS256(cert)
	app.TokenEndpointAuthMethod = AuthMethodSelfSignedTLSClientAuth
	return nil
}

// VerifyMTLSBoundToken checks that the token's cnf.x5t#S256 claim matches
// the SHA-256 thumbprint of the peer certificate presented by the caller.
// Call this from resource-server handlers to enforce RFC 8705 §3.1 binding.
func VerifyMTLSBoundToken(claims map[string]interface{}, peerCert *x509.Certificate) error {
	if peerCert == nil {
		return ErrMTLSNoCertificate
	}

	cnf, ok := claims["cnf"].(map[string]interface{})
	if !ok {
		return ErrMTLSMissingCNFClaim
	}

	pinned, ok := cnf["x5t#S256"].(string)
	if !ok || pinned == "" {
		return ErrMTLSMissingCNFClaim
	}

	presented := CertThumbprintS256(peerCert)
	if presented != pinned {
		return ErrMTLSThumbprintMismatch
	}

	return nil
}
