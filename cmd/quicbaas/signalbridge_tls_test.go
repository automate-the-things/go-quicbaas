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
	"crypto/fips140"
	"crypto/tls"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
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
	require.NotNil(t, tlsCfg, "the TLS 1.3 policy holds with no file configured")
	assert.Equal(t, uint16(tls.VersionTLS13), tlsCfg.MinVersion)
	assert.Nil(t, tlsCfg.RootCAs, "the system roots")
	assert.Empty(t, tlsCfg.Certificates)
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

// TestSignalBridgeSDKOptions_PresentsQuicBaaSCredentials: on each TCP
// transport the SDK client trusts quicbaasCA and presents quicbaasCert to a
// TLS 1.3 endpoint, and completes no handshake with one that stops at TLS 1.2.
func TestSignalBridgeSDKOptions_PresentsQuicBaaSCredentials(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "bot.crt"), filepath.Join(dir, "bot.key")
	writeSelfSignedKeyPair(t, certPath, keyPath)
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	require.NoError(t, err)

	// handshakes returns the client certificate of each completed handshake.
	handshakes := func(t *testing.T, transport string, maxVersion uint16) <-chan []byte {
		t.Helper()
		seen := make(chan []byte, 16)
		srv := httptest.NewUnstartedServer(http.NotFoundHandler())
		srv.EnableHTTP2 = true
		srv.TLS = &tls.Config{
			MaxVersion: maxVersion,
			ClientAuth: tls.RequestClientCert,
			VerifyConnection: func(state tls.ConnectionState) error {
				var leaf []byte
				if len(state.PeerCertificates) > 0 {
					leaf = state.PeerCertificates[0].Raw
				}
				select {
				case seen <- leaf:
				default:
				}
				return nil
			},
		}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		caPath := filepath.Join(t.TempDir(), "ca.pem")
		block := &pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}
		require.NoError(t, os.WriteFile(caPath, pem.EncodeToMemory(block), 0o600))

		cfg := &signalbridge.BotConfig{
			QuicBaaSAddr:      srv.Listener.Addr().String(),
			QuicBaaSTransport: transport,
			QuicBaaSCA:        caPath,
			QuicBaaSCert:      certPath,
			QuicBaaSKey:       keyPath,
		}
		opts, err := signalBridgeSDKOptions(cfg)
		require.NoError(t, err)
		client, err := quicbaas.NewClient(cfg.QuicBaaSAddr, opts...)
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// The stub serves no API; only the handshake is under test.
		_, err = client.Transport().Request(ctx, "quicbaas.Health", "Liveness", struct{}{})
		require.Error(t, err)
		return seen
	}

	for _, transport := range []string{"", "grpc", "rest", "mcp"} {
		t.Run("transport "+transport, func(t *testing.T) {
			select {
			case leaf := <-handshakes(t, transport, tls.VersionTLS13):
				assert.Equal(t, pair.Certificate[0], leaf, "the configured client certificate")
			default:
				t.Error("no handshake completed with a TLS 1.3 endpoint")
			}
			assert.Empty(t, handshakes(t, transport, tls.VersionTLS12), "a TLS 1.2 endpoint is refused")
		})
	}
}

// TestSignalBridgeSDKOptions_Transports: each transport builds a client with
// no certificate file set; a plain-text address and an unknown transport do
// not.
func TestSignalBridgeSDKOptions_Transports(t *testing.T) {
	for transport, addr := range map[string]string{
		"": "127.0.0.1:1", "grpc": "127.0.0.1:1", "rest": "https://127.0.0.1:1", "quic": "127.0.0.1:1",
		"mcp": "https://127.0.0.1:1", "unix": filepath.Join(t.TempDir(), "q.sock"),
	} {
		t.Run("transport "+transport, func(t *testing.T) {
			opts, err := signalBridgeSDKOptions(&signalbridge.BotConfig{QuicBaaSAddr: addr, QuicBaaSTransport: transport})
			require.NoError(t, err)
			client, err := quicbaas.NewClient(addr, opts...)
			require.NoError(t, err)
			require.NoError(t, client.Close())
		})
	}
	for _, addr := range []string{"http://127.0.0.1:1", "HTTP://127.0.0.1:1"} {
		_, err := signalBridgeSDKOptions(&signalbridge.BotConfig{QuicBaaSAddr: addr, QuicBaaSTransport: "rest"})
		require.ErrorContains(t, err, "TLS only", addr)
	}
	_, err := signalBridgeSDKOptions(&signalbridge.BotConfig{QuicBaaSAddr: "x:1", QuicBaaSTransport: "smoke"})
	var unsupported *UnsupportedTransportError
	require.ErrorAs(t, err, &unsupported)
}

// goSignalPeers are the go-signal servers neither command may talk to, with
// the text each refusal carries. The last one is trusted by quicbaasCA only:
// the bridge does not extend the QuicBaaS trust to the go-signal server.
func goSignalPeers(t *testing.T) []struct{ name, url, caPath, want string } {
	t.Helper()
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the plain-text go-signal server was reached")
	}))
	t.Cleanup(plain.Close)
	tls12URL, tls12CA := startTLSServerCappedAt(t, tls.VersionTLS12)
	tls13URL, tls13CA := startTLSServerCappedAt(t, tls.VersionTLS13)
	return []struct{ name, url, caPath, want string }{
		{name: "plain text", url: plain.URL, caPath: tls13CA, want: "https://"},
		{name: "TLS 1.2", url: tls12URL, caPath: tls12CA, want: "protocol version"},
		{name: "trusted by quicbaasCA only", url: tls13URL, caPath: tls13CA, want: "certificate"},
	}
}

func TestSignalBridgeRegister_GoSignalTLSPolicy(t *testing.T) {
	savedURL, savedState, savedConfig, savedIdentity := sbGoSignalURL, sbStatePath, sbConfigPath, sbBotIdentity
	t.Cleanup(func() {
		sbGoSignalURL, sbStatePath, sbConfigPath, sbBotIdentity = savedURL, savedState, savedConfig, savedIdentity
	})
	for _, peer := range goSignalPeers(t) {
		t.Run(peer.name, func(t *testing.T) {
			sbGoSignalURL, sbStatePath, sbConfigPath, sbBotIdentity = peer.url, t.TempDir(), "", "+15551234567"
			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())
			require.ErrorContains(t, runSignalBridgeRegister(cmd, nil), peer.want)
		})
	}
}

func TestSignalBridgeServe_GoSignalTLSPolicy(t *testing.T) {
	if fips140.Enforced() {
		t.Skip("in FIPS-only mode serve refuses the WebSocket handshake before it dials")
	}
	savedConfig := sbConfigPath
	t.Cleanup(func() { sbConfigPath = savedConfig })
	for _, peer := range goSignalPeers(t) {
		t.Run(peer.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := signalbridge.NewFileStateStore(filepath.Join(dir, "state.json"), true)
			require.NoError(t, err)
			keys, err := signalbridge.NewLibSignalAdapter().GenerateIdentityKeyPair()
			require.NoError(t, err)
			require.NoError(t, store.SaveAccount(&signalbridge.SignalAccount{
				ACI: "aci", DeviceID: 1, RegistrationID: 1, IdentityKeyPairSerialized: keys.Serialized,
			}))
			require.NoError(t, store.Close())

			sbConfigPath = filepath.Join(dir, "bridge.yaml")
			require.NoError(t, os.WriteFile(sbConfigPath, []byte("botIdentity: \"+15551234567\"\n"+
				"goSignalURL: "+peer.url+"\n"+
				"quicbaasAddr: 127.0.0.1:1\n"+
				"quicbaasCA: "+peer.caPath+"\n"+
				"serviceAccount: bridge\n"+
				"statePath: "+dir+"\n"), 0o600))
			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())
			require.ErrorContains(t, runSignalBridgeServe(cmd, nil), peer.want)
		})
	}
}
