//go:build rest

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

package apimodule

import (
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// v0587Tenant is the tenant the leaves below name. At go-qrdb v0.58.7 a tenant
// is a SPIFFE trust domain, and a certificate names it only when its first
// Subject OU and its SPIFFE ID's trust domain both say so.
const v0587Tenant = "acme"

// v0587Leaf returns TLS state whose verified chain is a leaf carrying spiffeID
// as its URI SAN (none when empty) and ou as its Subject OU (none when empty).
func v0587Leaf(t *testing.T, spiffeID, ou string) *tls.ConnectionState {
	t.Helper()
	leaf := &x509.Certificate{Subject: pkix.Name{CommonName: "admin"}}
	if ou != "" {
		leaf.Subject.OrganizationalUnit = []string{ou}
	}
	if spiffeID != "" {
		uri, err := url.Parse(spiffeID)
		require.NoError(t, err)
		leaf.URIs = []*url.URL{uri}
	}
	return &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{leaf}}}
}

func TestCertLoginTenantModule_SPIFFEAndOUBindTheTenant(t *testing.T) {
	state := v0587Leaf(t, "spiffe://"+v0587Tenant+"/user/admin", v0587Tenant)

	rec := serveCertLogin(certLoginRouter(t, fixtureTrustDomain), certLoginRoute, state)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, qrdbsdk.NormalizeTenantID(v0587Tenant), rec.Body.String())
}

func TestCertLoginTenantModule_MissingOUIsRefused(t *testing.T) {
	for _, spiffeID := range []string{
		"spiffe://" + v0587Tenant + "/user/admin",
		"spiffe://" + fixtureTrustDomain + "/user/admin",
	} {
		t.Run(spiffeID, func(t *testing.T) {
			rec := serveCertLogin(certLoginRouter(t, fixtureTrustDomain), certLoginRoute, v0587Leaf(t, spiffeID, ""))

			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.NotContains(t, rec.Body.String(), v0587Tenant)
		})
	}
}

func TestCertLoginTenantModule_MissingSPIFFEIDIsRefused(t *testing.T) {
	rec := serveCertLogin(certLoginRouter(t, fixtureTrustDomain), certLoginRoute, v0587Leaf(t, "", v0587Tenant))

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.NotContains(t, rec.Body.String(), v0587Tenant)
}
