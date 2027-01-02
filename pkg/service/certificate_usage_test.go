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

package service

import (
	"context"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// certUsageCases is the usage rule on the pinned go-xkms release, whose
// default registry has no tls-peer profile: profile is what the CA is asked
// for, refusal the sentinel returned instead of asking it.
var certUsageCases = []struct {
	name    string
	usage   string
	profile string
	refusal *errors.QBError
}{
	{name: "client", usage: "client", profile: "client"},
	{name: "server", usage: "server", profile: "server"},
	{name: "empty", usage: "", profile: "server"},
	{name: "both", usage: "both", refusal: errCertBothUsageRefused},
	{name: "unknown", usage: "codesigning", refusal: errCertUnknownUsageRefused},
	{name: "wrong case", usage: "Client", refusal: errCertUnknownUsageRefused},
	{name: "profile name", usage: "tls-peer", refusal: errCertUnknownUsageRefused},
}

// checkCertUsageOutcome compares by identity: errors.Is matches a QBError by
// its code alone, so it cannot tell the two refusals apart.
func checkCertUsageOutcome(t *testing.T, err error, profiles []string, profile string, refusal *errors.QBError) {
	t.Helper()
	if refusal != nil {
		assert.Same(t, refusal, err)
		assert.Empty(t, profiles, "the CA was called for a refused usage")
		return
	}
	require.NoError(t, err)
	assert.Equal(t, []string{profile}, profiles)
}

func TestCertificateService_IssueCertificate_UsageProfile(t *testing.T) {
	for _, tt := range certUsageCases {
		t.Run(tt.name, func(t *testing.T) {
			var profiles []string
			svc := NewCertificateService(&mockCAService{
				issueCertificateFunc: func(_ context.Context, req *xkmstransport.IssueCertificateRequest) (*xkmstransport.IssueCertificateResponse, error) {
					profiles = append(profiles, req.Profile)
					return &xkmstransport.IssueCertificateResponse{}, nil
				},
			})
			_, err := svc.IssueCertificate(systemTenantCtx(), &IssueCertificateRequest{CommonName: "usage.example.com", Usage: tt.usage})
			checkCertUsageOutcome(t, err, profiles, tt.profile, tt.refusal)
		})
	}
}

func TestCertificateService_SignCSR_UsageProfile(t *testing.T) {
	for _, tt := range certUsageCases {
		t.Run(tt.name, func(t *testing.T) {
			var profiles []string
			svc := NewCertificateService(&mockCAService{
				signCSRFunc: func(_ context.Context, req *xkmstransport.SignCSRRequest) (*xkmstransport.SignCSRResponse, error) {
					profiles = append(profiles, req.Profile)
					return &xkmstransport.SignCSRResponse{}, nil
				},
			})
			_, err := svc.SignCSR(systemTenantCtx(), &SignCSRRequest{CSRPEM: "csr", Usage: tt.usage})
			checkCertUsageOutcome(t, err, profiles, tt.profile, tt.refusal)
		})
	}
}

// TestUsageToProfile_BothWithTLSPeer: once the registry carries tls-peer,
// both maps to it.
func TestUsageToProfile_BothWithTLSPeer(t *testing.T) {
	registry := xkmssdk.NewDefaultProfileRegistry()
	require.NoError(t, registry.Register("tls-peer", xkmssdk.NewServerProfile()))

	profile, err := usageToProfile("both", registry)
	require.NoError(t, err)
	assert.Equal(t, "tls-peer", profile)
}

func TestCertUsageRefusals_AreInvalidInput(t *testing.T) {
	assert.Equal(t, errors.ErrInvalidInput, errCertUnknownUsageRefused.Code)
	assert.Equal(t, errors.ErrInvalidInput, errCertBothUsageRefused.Code)
	assert.Contains(t, errCertBothUsageRefused.Error(), "the server's go-xkms release has no profile for both usages")
}
