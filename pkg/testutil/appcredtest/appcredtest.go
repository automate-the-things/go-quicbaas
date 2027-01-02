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

// Package appcredtest is the application the transport tests update to check
// who may change how a client logs in. Each transport sends the same changes
// for the same two callers, so the grant cannot differ by transport.
package appcredtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"testing"

	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/rbactest"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

const (
	// Tenant owns the application.
	Tenant = "t1"
	// AllowedRole holds apps:update and tenants:create.
	AllowedRole = "client-credential-admin"
	// RefusedRole holds apps:update and tenants:update, and not
	// tenants:create.
	RefusedRole = "app-editor"
)

// Fixture is one client that logs in with a pinned self-signed certificate.
type Fixture struct {
	Apps     *iam.AppManager
	ClientID string
}

// New registers the client in Tenant.
func New(t *testing.T) *Fixture {
	t.Helper()
	apps := iam.NewAppManager(iam.NewMemoryStorage(), nil,
		iam.WithGrantorPermissions(rbactest.New(map[string][]string{
			AllowedRole: {"apps:update", "tenants:create"},
			RefusedRole: {"apps:update", "tenants:update"},
		})))
	app, err := apps.RegisterApp(context.Background(), Tenant, iam.RegisterAppOptions{
		Name:         "Certificate Client",
		RedirectURIs: []string{"https://client.example/callback"},
		GrantTypes:   []string{iam.GrantTypeClientCredentials},
	})
	require.NoError(t, err)
	method, pin := iam.AuthMethodSelfSignedTLSClientAuth, thumbprint([]byte("registered"))
	_, err = apps.UpdateAppEmbedded(Caller(context.Background(), AllowedRole), Tenant, app.ClientID,
		iam.UpdateAppOptions{TokenEndpointAuthMethod: &method, MTLSCertThumbprint: &pin})
	require.NoError(t, err)
	return &Fixture{Apps: apps, ClientID: app.ClientID}
}

// Caller binds an authenticated caller of Tenant that holds role.
func Caller(ctx context.Context, role string) context.Context {
	return rbactest.CallerContext(ctx, "alice", Tenant, role)
}

// Stored reads the client back.
func (f *Fixture) Stored(t *testing.T) *iam.Application {
	t.Helper()
	app, err := f.Apps.GetAppInTenant(context.Background(), Tenant, f.ClientID)
	require.NoError(t, err)
	return app
}

// Change is one update that changes how the client logs in.
type Change struct {
	// Field is the JSON name of the one field the update sends.
	Field string
	// Value is the value it sends.
	Value string
	// Read returns the stored value of the field.
	Read func(*iam.Application) string
}

// Changes returns one change for each field of a client's credential.
func Changes(t *testing.T) []Change {
	t.Helper()
	return []Change{
		{"token_endpoint_auth_method", iam.AuthMethodTLSClientAuth,
			func(a *iam.Application) string { return a.TokenEndpointAuthMethod }},
		{"mtls_cert_thumbprint", thumbprint([]byte("replacement")),
			func(a *iam.Application) string { return a.MTLSCertThumbprint }},
		{"jwks", keySet(t), func(a *iam.Application) string { return a.JWKS }},
		{"jwks_uri", "https://client.example/jwks.json",
			func(a *iam.Application) string { return a.JWKSURI }},
	}
}

func thumbprint(der []byte) string {
	sum := sha256.Sum256(der)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// keySet returns a JWK Set with one self-signed certificate.
func keySet(t *testing.T) string {
	t.Helper()
	cert := rootCertificate(t)
	set, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: cert.PublicKey, Certificates: []*x509.Certificate{cert}},
	}})
	require.NoError(t, err)
	return string(set)
}

// rootCertificate returns the self-signed root of a go-xkms test CA. go-xkms
// owns the key; only the public certificate leaves the CA.
func rootCertificate(t *testing.T) *x509.Certificate {
	t.Helper()
	bundle, err := xkmsca.New(t, "client.example").CABundle()
	require.NoError(t, err)
	for block, rest := pem.Decode(bundle); block != nil; block, rest = pem.Decode(rest) {
		cert, err := x509.ParseCertificate(block.Bytes)
		require.NoError(t, err)
		if bytes.Equal(cert.RawIssuer, cert.RawSubject) {
			return cert
		}
	}
	require.FailNow(t, "the CA bundle holds no self-signed certificate")
	return nil
}
