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

//go:build integration

package init

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// sealedMCPStubError dials the SDK's MCP client, uncredentialed, at a TLS stub
// running handler and returns the error of the Liveness call, so the
// classifier sees the error chain the sealed-window check sees.
func sealedMCPStubError(t *testing.T, handler http.HandlerFunc, timeout time.Duration) error {
	t.Helper()
	ports, dataDir := sealedMCPStub(t, handler)

	client, err := newSDKClient("mcp", ports, dataDir, "")
	if err != nil {
		t.Fatalf("newSDKClient(mcp): %v", err)
	}
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, err = client.Transport().Request(ctx, "quicbaas.Health", "Liveness", struct{}{})
	return err
}

// sealedMCPStub serves handler over TLS and returns the port bundle and a
// data directory whose CA chain trusts the stub's certificate.
func sealedMCPStub(t *testing.T, handler http.HandlerFunc) (PortBundle, string) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)

	port := srv.Listener.Addr().(*net.TCPAddr).Port
	return PortBundle{MCP: port}, dataDirTrusting(t, srv)
}

// dataDirTrusting returns a daemon data directory whose CA chain trusts srv's
// certificate.
func dataDirTrusting(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	dataDir := t.TempDir()
	certsDir := filepath.Join(dataDir, "certs")
	if err := os.MkdirAll(certsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(filepath.Join(certsDir, "ca-chain.crt"), caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return dataDir
}

// TestLoadDaemonCATLSConfig_TLS13Only proves the init helper's client reaches
// a daemon that speaks TLS 1.3 and refuses one that stops at TLS 1.2.
func TestLoadDaemonCATLSConfig_TLS13Only(t *testing.T) {
	handshake := func(t *testing.T, maxVersion uint16) (uint16, error) {
		t.Helper()
		srv := httptest.NewUnstartedServer(http.NotFoundHandler())
		srv.TLS = &tls.Config{MaxVersion: maxVersion}
		srv.StartTLS()
		t.Cleanup(srv.Close)

		tlsCfg, err := loadDaemonCATLSConfig(dataDirTrusting(t, srv))
		if err != nil {
			t.Fatalf("loadDaemonCATLSConfig: %v", err)
		}
		conn, err := tls.Dial("tcp", srv.Listener.Addr().String(), tlsCfg)
		if err != nil {
			return 0, err
		}
		defer func() { _ = conn.Close() }()
		return conn.ConnectionState().Version, nil
	}
	t.Run("TLS 1.3 daemon is reached", func(t *testing.T) {
		version, err := handshake(t, tls.VersionTLS13)
		if err != nil {
			t.Fatalf("handshake: %v", err)
		}
		if version != tls.VersionTLS13 {
			t.Fatalf("negotiated %s, want TLS 1.3", tls.VersionName(version))
		}
	})
	t.Run("TLS 1.2 daemon is refused", func(t *testing.T) {
		_, err := handshake(t, tls.VersionTLS12)
		if err == nil {
			t.Fatal("a daemon that stops at TLS 1.2 was accepted")
		}
		if !strings.Contains(err.Error(), "protocol version") {
			t.Fatalf("refused for another reason than the protocol version: %v", err)
		}
	})
}

// TestCheckSealedMCPWindow proves the check probes initialize alone: a
// node that answers initialize and refuses only the next call with 401
// fails it, and a node that refuses initialize with 401 passes it.
func TestCheckSealedMCPWindow(t *testing.T) {
	t.Run("initialize allowed then 401 fails", func(t *testing.T) {
		var calls atomic.Int32
		handler := func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Mcp-Session-Id", "stub-session")
				_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26",`+
					`"capabilities":{"tools":{}},"serverInfo":{"name":"stub","version":"0.0.0"}}}`)
				return
			}
			http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		}
		ports, dataDir := sealedMCPStub(t, handler)
		err := checkSealedMCPWindow(ports, dataDir)
		if err == nil {
			t.Fatal("a stub that served initialize and refused the next call with 401 passed the sealed check")
		}
		if !strings.Contains(err.Error(), "HTTP 200") {
			t.Fatalf("want the initialize probe to report HTTP 200, got: %v", err)
		}
	})
	t.Run("initialize refused with 401 passes", func(t *testing.T) {
		ports, dataDir := sealedMCPStub(t, statusHandler(http.StatusUnauthorized))
		if err := checkSealedMCPWindow(ports, dataDir); err != nil {
			t.Fatalf("a stub that refused initialize with 401 failed the sealed check: %v", err)
		}
	})
}

func statusHandler(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, http.StatusText(code), code)
	}
}

// TestClassifySealedMCPRefusal pins what the shamir MCP cell accepts as the
// sealed window's refusal: only the 401 on the uncredentialed initialize.
func TestClassifySealedMCPRefusal(t *testing.T) {
	t.Run("401 passes", func(t *testing.T) {
		err := sealedMCPStubError(t, statusHandler(http.StatusUnauthorized), 10*time.Second)
		if verdict := classifySealedMCPRefusal(err); verdict != nil {
			t.Fatalf("401 refusal rejected: %v", verdict)
		}
	})

	for _, tc := range []struct {
		name string
		code int
		want string
	}{
		{name: "404 fails", code: http.StatusNotFound, want: "non-401 HTTP 4xx"},
		{name: "500 fails", code: http.StatusInternalServerError, want: "HTTP 500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := sealedMCPStubError(t, statusHandler(tc.code), 10*time.Second)
			verdict := classifySealedMCPRefusal(err)
			if verdict == nil {
				t.Fatalf("HTTP %d accepted as the sealed refusal (call error: %v)", tc.code, err)
			}
			if !strings.Contains(verdict.Error(), tc.want) {
				t.Errorf("verdict %q does not name %q", verdict, tc.want)
			}
		})
	}

	t.Run("timeout fails", func(t *testing.T) {
		// The handler outlives the client's deadline but returns on its own,
		// so the stub's Close does not wait on a held connection.
		hang := func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
		}
		err := sealedMCPStubError(t, hang, 500*time.Millisecond)
		verdict := classifySealedMCPRefusal(err)
		if verdict == nil {
			t.Fatalf("timeout accepted as the sealed refusal (call error: %v)", err)
		}
		if !strings.Contains(verdict.Error(), "timed out") {
			t.Errorf("verdict %q does not name the timeout", verdict)
		}
	})

	t.Run("success fails", func(t *testing.T) {
		verdict := classifySealedMCPRefusal(nil)
		if verdict == nil {
			t.Fatal("a served uncredentialed call accepted as the sealed refusal")
		}
		if !strings.Contains(verdict.Error(), "served") {
			t.Errorf("verdict %q does not name the served session", verdict)
		}
	})
}

// TestProbeAnonymousMCPDataToolCall pins the unsealed node's MCP refusal: an
// uncredentialed call of a data tool must be refused with 401, and a node
// that serves it fails the probe.
func TestProbeAnonymousMCPDataToolCall(t *testing.T) {
	probe := func(t *testing.T, code int) error {
		t.Helper()
		var sawCall atomic.Bool
		ports, dataDir := sealedMCPStub(t, func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"tools/call"`) && strings.Contains(string(body), "qrdb_user_list") {
				sawCall.Store(true)
			}
			w.WriteHeader(code)
		})
		tlsCfg, err := loadDaemonCATLSConfig(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err = probeAnonymousMCPDataToolCall(ctx, fmt.Sprintf("https://127.0.0.1:%d/mcp", ports.MCP), tlsCfg)
		if !sawCall.Load() {
			t.Fatal("the probe did not send a tools/call of qrdb_user_list")
		}
		return err
	}
	t.Run("401 passes", func(t *testing.T) {
		if err := probe(t, http.StatusUnauthorized); err != nil {
			t.Fatalf("a 401 refusal failed the probe: %v", err)
		}
	})
	t.Run("served call fails", func(t *testing.T) {
		err := probe(t, http.StatusOK)
		if err == nil || !strings.Contains(err.Error(), "HTTP 200") {
			t.Fatalf("a served anonymous data tool call passed the probe: %v", err)
		}
	})
}
