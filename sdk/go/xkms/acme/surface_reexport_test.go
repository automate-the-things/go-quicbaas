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

package acme_test

import (
	"errors"
	"testing"

	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/xkms/acme"
)

// Compile-time identity: each re-exported name is go-xkms's own type, so a
// go-xkms value flows through the go-quicbaas name with no conversion.
var (
	_ xkmsacme.TransportType                  = acme.TransportREST
	_ *xkmsacme.ACMEPreIssuanceHookRegistry   = (*acme.ACMEPreIssuanceHookRegistry)(nil)
	_ *xkmsacme.ACMEOrderFinalizeHookRegistry = (*acme.ACMEOrderFinalizeHookRegistry)(nil)
	_ xkmsacme.ACMEPreIssuanceHook            = acme.ACMEPreIssuanceHook(nil)
	_ *xkmsacme.ACMEEnrollmentResult          = (*acme.ACMEEnrollmentResult)(nil)
	_ *xkmsacme.ACMEChallengeClient           = (*acme.ACMEChallengeClient)(nil)
	_ xkmsacme.AdminAccountClient             = acme.AdminAccountClient(nil)
	_ xkmsacme.AdminOrderClient               = acme.AdminOrderClient(nil)
	_ xkmsacme.AdminCertificateClient         = acme.AdminCertificateClient(nil)
	_ xkmsacme.AdminEABClient                 = acme.AdminEABClient(nil)
	_ xkmsacme.AdminTenantClient              = acme.AdminTenantClient(nil)
	_ xkmsacme.AdminTenantCAClient            = acme.AdminTenantCAClient(nil)
	_ xkmsacme.AdminUserClient                = acme.AdminUserClient(nil)
	_ xkmsacme.AdminRoleClient                = acme.AdminRoleClient(nil)
	_ xkmsacme.AdminStatusClient              = acme.AdminStatusClient(nil)
	_ xkmsacme.WorkflowInterface              = acme.WorkflowInterface(nil)
	_ *xkmsacme.Directory                     = (*acme.Directory)(nil)
	_ *xkmsacme.Order                         = (*acme.Order)(nil)
	_ *xkmsacme.Authorization                 = (*acme.Authorization)(nil)
	_ *xkmsacme.Challenge                     = (*acme.Challenge)(nil)
	_ *xkmsacme.ACMERenewalInfo               = (*acme.ACMERenewalInfo)(nil)
	_ *xkmsacme.HTTP01Responder               = (*acme.HTTP01Responder)(nil)
)

// TestSurface_EveryTransport proves the go-xkms ACME client's six
// transports are reachable through sdk/go: each selector is go-xkms's own
// value and the six are distinct.
func TestSurface_EveryTransport(t *testing.T) {
	pairs := []struct {
		ours, theirs acme.TransportType
	}{
		{acme.TransportREST, xkmsacme.TransportREST},
		{acme.TransportGRPC, xkmsacme.TransportGRPC},
		{acme.TransportQUIC, xkmsacme.TransportQUIC},
		{acme.TransportMCP, xkmsacme.TransportMCP},
		{acme.TransportUnix, xkmsacme.TransportUnix},
		{acme.TransportEmbedded, xkmsacme.TransportEmbedded},
	}
	seen := map[string]bool{}
	for _, p := range pairs {
		assert.Equal(t, p.theirs, p.ours)
		name := p.ours.String()
		require.NotEmpty(t, name)
		assert.False(t, seen[name], "transport %q twice", name)
		seen[name] = true
	}
	assert.Len(t, seen, 6)

	// The transport options are go-xkms's own constructors.
	opts := []acme.Option{
		acme.WithEmbedded(nil),
		acme.WithInsecure(),
		acme.WithLogger(nil),
		acme.WithTLSConfig(nil),
	}
	for _, o := range opts {
		require.NotNil(t, o)
	}
}

// TestSurface_ProblemTypes proves each RFC 8555 problem type re-exported is
// go-xkms's sentinel, so errors.Is matches a go-xkms error by the
// go-quicbaas name.
func TestSurface_ProblemTypes(t *testing.T) {
	pairs := map[string][2]error{
		"badNonce":                {acme.ErrBadNonce, xkmsacme.ErrBadNonce},
		"badCSR":                  {acme.ErrBadCSR, xkmsacme.ErrBadCSR},
		"orderNotReady":           {acme.ErrOrderNotReady, xkmsacme.ErrOrderNotReady},
		"externalAccountRequired": {acme.ErrExternalAccountRequired, xkmsacme.ErrExternalAccountRequired},
		"badAttestationStatement": {acme.ErrBadAttestationStatement, xkmsacme.ErrBadAttestationStatement},
		"unauthorized":            {acme.ErrUnauthorized, xkmsacme.ErrUnauthorized},
		"enrollCAUnsupported":     {acme.ErrACMEEnrollCAUnsupported, xkmsacme.ErrACMEEnrollCAUnsupported},
		"accountNotFound":         {acme.ACMEErrAccountNotFound, xkmsacme.ACMEErrAccountNotFound},
	}
	for name, p := range pairs {
		require.NotNil(t, p[0], name)
		assert.True(t, errors.Is(p[1], p[0]), name)
	}
	assert.False(t, errors.Is(acme.ErrBadNonce, acme.ErrBadCSR))
}

// TestSurface_IssuanceSeams proves the pre-issuance hook registry and the
// attestation challenge verifiers are go-xkms's, served by go-xkms's own
// constructors.
func TestSurface_IssuanceSeams(t *testing.T) {
	reg := acme.NewACMEPreIssuanceHookRegistry()
	require.NotNil(t, reg)
	var _ *xkmsacme.ACMEPreIssuanceHookRegistry = reg

	verifiers := acme.ACMEAttestationVerifiers(nil, true, true)
	assert.Contains(t, verifiers, string(acme.ACMEChallengeTypeEnroll01))
	assert.Contains(t, verifiers, string(acme.ACMEChallengeTypeEndorse01))
	assert.Equal(t, len(xkmsacme.ACMEAttestationVerifiers(nil, true, true)), len(verifiers))
	assert.Empty(t, acme.ACMEAttestationVerifiers(nil, false, false))
}
