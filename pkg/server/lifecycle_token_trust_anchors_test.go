//go:build !integration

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
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// An operator's security.tls_ca_file is their client trust-anchor set, which
// initializeCA leaves alone and which need not hold the platform CA. The
// token client of a self-issued listener trusts the platform CA's chain, not
// that file.
func TestServer_TokenTrustKeepsTheOperatorClientAnchorsOutOfTheServingTrust(t *testing.T) {
	tokenURL, servingCert := operatorTokenServer(t)
	servingPEM, err := os.ReadFile(servingCert)
	require.NoError(t, err)
	platform := newFakeTrustedCA(t)
	platform.bundlePEM = servingPEM

	// The operator's anchor file holds another CA only.
	anchors, _ := writeOperatorPair(t, t.TempDir())
	cfg := &config.Config{}
	cfg.Security.TLSCAFile = anchors
	srv := &Server{config: cfg, xkmsCA: platform}

	p := newRemoteBackendPool(nil, &OrchestratorDaemonClient{ClientID: "c", ClientSecret: "s"},
		tokenURL, filepath.Join(t.TempDir(), "absent-ca-chain.crt"), config.SchedulerHostAffinityConfig{}, nil)
	srv.configureTokenTrust(p)
	assert.NotEqual(t, anchors, p.caCertPath, "the operator anchors are not the serving trust")

	tok, err := p.newTokenSource().Token(context.Background())
	require.NoError(t, err, "the token refresh must trust the platform CA that signed the listener")
	assert.Equal(t, "abc.def", tok.AccessToken)
}

// When this boot defaulted tls_ca_file, initializeCA writes the platform
// chain there, and the token client trusts that file.
func TestServer_TokenTrustUsesADefaultedChainFile(t *testing.T) {
	cfg := &config.Config{}
	cfg.Security.TLSCAFile = filepath.Join(t.TempDir(), "ca-chain.crt")
	srv := &Server{config: cfg, xkmsCA: newFakeTrustedCA(t), tlsCAFileDefaulted: true}
	p := newRemoteBackendPool(nil, &OrchestratorDaemonClient{ClientID: "c", ClientSecret: "s"},
		"https://127.0.0.1:1/oauth2/token", "", config.SchedulerHostAffinityConfig{}, nil)
	srv.configureTokenTrust(p)
	assert.Equal(t, cfg.Security.TLSCAFile, p.caCertPath)
	assert.Nil(t, p.tokenCABundle)
}
