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
	"context"
	"crypto/tls"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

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
	require.NotNil(t, tlsCfg)
	assert.Equal(t, uint16(tls.VersionTLS13), tlsCfg.MinVersion)
	assert.Empty(t, tlsCfg.Certificates)
	assert.Nil(t, tlsCfg.RootCAs)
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

// TestSignalBridgePeers_CredentialsReachQuicBaaSOnly: QuicBaaS is shown the
// configured client certificate, and go-signal is reached without the
// QuicBaaS CA.
func TestSignalBridgePeers_CredentialsReachQuicBaaSOnly(t *testing.T) {
	var presented atomic.Pointer[[]byte]
	quicbaasSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) > 0 {
			presented.Store(&r.TLS.PeerCertificates[0].Raw)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"healthy"}`))
	}))
	quicbaasSrv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAnyClientCert}
	quicbaasSrv.StartTLS()
	t.Cleanup(quicbaasSrv.Close)

	var signalHits atomic.Int32
	signalSrv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		signalHits.Add(1)
	}))
	t.Cleanup(signalSrv.Close)

	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "bot.crt"), filepath.Join(dir, "bot.key")
	writeSelfSignedKeyPair(t, certPath, keyPath)
	caPath := filepath.Join(dir, "ca.pem")
	var caPEM []byte
	for _, srv := range []*httptest.Server{quicbaasSrv, signalSrv} {
		caPEM = append(caPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})...)
	}
	require.NoError(t, os.WriteFile(caPath, caPEM, 0o600))

	httpT, client, err := newSignalBridgePeers(&signalbridge.BotConfig{
		GoSignalURL:  signalSrv.URL,
		QuicBaaSAddr: quicbaasSrv.URL,
		QuicBaaSCA:   caPath,
		QuicBaaSCert: certPath,
		QuicBaaSKey:  keyPath,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err = client.Transport().Request(ctx, "quicbaas.Health", "Liveness", struct{}{})
	require.NoError(t, err)
	want, err := tls.LoadX509KeyPair(certPath, keyPath)
	require.NoError(t, err)
	got := presented.Load()
	require.NotNil(t, got, "QuicBaaS was shown no client certificate")
	assert.Equal(t, want.Certificate[0], *got)

	_, err = httpT.CreateVerificationSession(ctx, "+15551234567")
	require.ErrorContains(t, err, "unknown authority")
	assert.Zero(t, signalHits.Load(), "go-signal handled a request")
}

// TestSignalBridgePeers_GRPCAddressTakesTheTLSConfig: the SDK's gRPC transport
// refuses a client without a TLS config, so a host:port address proves that
// it gets one.
func TestSignalBridgePeers_GRPCAddressTakesTheTLSConfig(t *testing.T) {
	_, client, err := newSignalBridgePeers(&signalbridge.BotConfig{
		GoSignalURL:  "https://signal.example.com",
		QuicBaaSAddr: "127.0.0.1:1",
	})
	require.NoError(t, err)
	require.NoError(t, client.Close())
}

func TestSignalBridgePeers_RefusesPlaintextQuicBaaS(t *testing.T) {
	for _, addr := range []string{"http://quicbaas.example.com", "HTTP://quicbaas.example.com"} {
		t.Run(addr, func(t *testing.T) {
			httpT, client, err := newSignalBridgePeers(&signalbridge.BotConfig{
				GoSignalURL:  "https://signal.example.com",
				QuicBaaSAddr: addr,
			})
			require.ErrorContains(t, err, "over TLS only")
			assert.Nil(t, httpT)
			assert.Nil(t, client)
		})
	}
}
