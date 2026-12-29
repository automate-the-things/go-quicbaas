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

//go:build quicbaas_signal

package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge"
)

func TestBuildSignalBridgeTLSConfig_RefusesTLS12Server(t *testing.T) {
	requireTLS13Only(t, func(caPath string) *http.Client {
		tlsCfg, err := buildSignalBridgeTLSConfig(&signalbridge.BotConfig{QuicBaaSCA: caPath})
		require.NoError(t, err)
		return &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	})
}

func TestBuildSignalBridgeTLSConfig_NothingConfigured(t *testing.T) {
	tlsCfg, err := buildSignalBridgeTLSConfig(&signalbridge.BotConfig{})
	require.NoError(t, err)
	assert.Nil(t, tlsCfg)
}

func TestBuildSignalBridgeTLSConfig_LoadsClientCert(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "bot.crt"), filepath.Join(dir, "bot.key")
	writeSelfSignedKeyPair(t, certPath, keyPath)
	tlsCfg, err := buildSignalBridgeTLSConfig(&signalbridge.BotConfig{QuicBaaSCert: certPath, QuicBaaSKey: keyPath})
	require.NoError(t, err)
	assert.Len(t, tlsCfg.Certificates, 1)
}

// TestBuildSignalBridgeTLSConfig_UnusableFileIsAnError: the bridge never
// connects without the client certificate or the CA its config names.
func TestBuildSignalBridgeTLSConfig_UnusableFileIsAnError(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "bot.crt"), filepath.Join(dir, "bot.key")
	writeSelfSignedKeyPair(t, certPath, keyPath)
	garbage := filepath.Join(dir, "garbage.pem")
	require.NoError(t, os.WriteFile(garbage, []byte("not a PEM"), 0o600))

	for _, tc := range []struct {
		name string
		cfg  signalbridge.BotConfig
	}{
		{name: "certificate without key", cfg: signalbridge.BotConfig{QuicBaaSCert: certPath}},
		{name: "key without certificate", cfg: signalbridge.BotConfig{QuicBaaSKey: keyPath}},
		{name: "unparseable certificate", cfg: signalbridge.BotConfig{QuicBaaSCert: garbage, QuicBaaSKey: keyPath}},
		{name: "missing CA", cfg: signalbridge.BotConfig{QuicBaaSCA: filepath.Join(dir, "missing.pem")}},
		{name: "unparseable CA", cfg: signalbridge.BotConfig{QuicBaaSCA: garbage}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tlsCfg, err := buildSignalBridgeTLSConfig(&tc.cfg)
			require.Error(t, err)
			assert.Nil(t, tlsCfg)
		})
	}
}
