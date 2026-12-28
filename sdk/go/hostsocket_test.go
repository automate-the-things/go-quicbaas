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

package quicbaas

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// hostPKI is a test CA with the host socket's server certificate.
type hostPKI struct {
	ca     *x509.Certificate
	caKey  *ecdsa.PrivateKey
	caPEM  []byte
	server tls.Certificate
	dir    string
}

func newHostPKI(t *testing.T) *hostPKI {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "host-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	p := &hostPKI{ca: ca, caKey: caKey, caPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), dir: t.TempDir()}
	certPEM, keyPEM := p.issue(t, "host", x509.ExtKeyUsageServerAuth, 2)
	p.server, err = tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// issue signs a leaf for cn and returns its certificate and key PEM.
func (p *hostPKI) issue(t *testing.T, cn string, usage x509.ExtKeyUsage, serial int64) ([]byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.ca, &key.PublicKey, p.caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}

// writeIdentity writes a client identity for cn to the unit's identity
// files, replacing any there, as the node agent does on renewal.
func (p *hostPKI) writeIdentity(t *testing.T, cn string, serial int64) (certFile, keyFile string) {
	t.Helper()
	certPEM, keyPEM := p.issue(t, cn, x509.ExtKeyUsageClientAuth, serial)
	certFile = filepath.Join(p.dir, "identity.crt")
	keyFile = filepath.Join(p.dir, "identity.key")
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

func (p *hostPKI) caFile(t *testing.T) string {
	t.Helper()
	f := filepath.Join(p.dir, "bundle.pem")
	if err := os.WriteFile(f, p.caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// hostCall is one call the test host socket saw: its method and the common
// name of the client certificate it was made under.
type hostCall struct {
	method string
	cn     string
}

// hostServer is a gRPC server on a Unix socket that requires a client
// certificate from the test CA and answers every method Unimplemented,
// recording who called what.
type hostServer struct {
	mu    sync.Mutex
	calls []hostCall
	srv   *grpc.Server
}

func serveHost(t *testing.T, p *hostPKI, socket string) *hostServer {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(p.ca)
	h := &hostServer{}
	creds := credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{p.server},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	})
	h.srv = grpc.NewServer(grpc.Creds(creds), grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		method, _ := grpc.MethodFromServerStream(stream)
		cn := ""
		if pr, ok := peer.FromContext(stream.Context()); ok {
			if info, ok := pr.AuthInfo.(credentials.TLSInfo); ok && len(info.State.PeerCertificates) > 0 {
				cn = info.State.PeerCertificates[0].Subject.CommonName
			}
		}
		h.mu.Lock()
		h.calls = append(h.calls, hostCall{method: method, cn: cn})
		h.mu.Unlock()
		return status.Error(codes.Unimplemented, "test host")
	}))
	lis, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = h.srv.Serve(lis) }()
	return h
}

func (h *hostServer) seen() []hostCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]hostCall(nil), h.calls...)
}

// setHostEnv sets the unit environment and returns the socket path.
func setHostEnv(t *testing.T, p *hostPKI, cn string) string {
	t.Helper()
	socket := filepath.Join(shortSocketDir(t), "host.sock")
	certFile, keyFile := p.writeIdentity(t, cn, 10)
	t.Setenv(HostSocketEnv, socket)
	t.Setenv(IdentityCertEnv, certFile)
	t.Setenv(IdentityKeyEnv, keyFile)
	t.Setenv(IdentityCAEnv, p.caFile(t))
	return socket
}

// callsWith returns the calls whose method has prefix.
func callsWith(calls []hostCall, prefix string) []hostCall {
	var out []hostCall
	for _, c := range calls {
		if strings.HasPrefix(c.method, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// TestWithHostSocket_MutualTLSOnBothSubClients builds a client from the
// unit's environment alone and checks that the quicbaas transport and the
// go-qrdb sub-client both reach the host socket under the unit's
// certificate.
func TestWithHostSocket_MutualTLSOnBothSubClients(t *testing.T) {
	p := newHostPKI(t)
	socket := setHostEnv(t, p, "unit-a")
	h := serveHost(t, p, socket)
	defer h.srv.Stop()

	c, err := NewClient("host", WithHostSocket(), WithTimeout(5*time.Second))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = c.Health().Ping(ctx) // the host answers Unimplemented; the call is what counts

	qc, err := c.(*client).buildQRDBClient()
	if err == nil {
		defer qc.Close()
	}

	calls := h.seen()
	if len(calls) == 0 {
		t.Fatal("the host socket saw no call: no mutual TLS handshake completed")
	}
	qrdbCalls := callsWith(calls, "/qrdb.")
	if len(qrdbCalls) == 0 {
		t.Fatalf("the go-qrdb sub-client made no call over the host socket (buildQRDBClient: %v); calls: %v", err, calls)
	}
	if len(qrdbCalls) == len(calls) {
		t.Fatalf("the quicbaas transport made no call over the host socket; calls: %v", calls)
	}
	for _, call := range calls {
		if call.cn != "unit-a" {
			t.Fatalf("call %s was made under %q, want unit-a", call.method, call.cn)
		}
	}
}

// TestWithHostSocket_RenewedCertificateOnNextHandshake replaces the unit's
// identity files and checks that the same client presents the new
// certificate on its next connection.
func TestWithHostSocket_RenewedCertificateOnNextHandshake(t *testing.T) {
	p := newHostPKI(t)
	socket := setHostEnv(t, p, "unit-a")
	h := serveHost(t, p, socket)

	c, err := NewClient("host", WithHostSocket(), WithTimeout(5*time.Second))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = c.Health().Ping(ctx)
	if calls := h.seen(); len(calls) == 0 || calls[0].cn != "unit-a" {
		h.srv.Stop()
		t.Fatalf("first handshake: calls %v, want one under unit-a", calls)
	}

	// The node agent renews the identity in place; the host restarts, so
	// the client's next call needs a new handshake.
	p.writeIdentity(t, "unit-b", 11)
	h.srv.Stop()
	h2 := serveHost(t, p, socket)
	defer h2.srv.Stop()

	for ctx.Err() == nil && len(h2.seen()) == 0 {
		_ = c.Health().Ping(ctx)
		if len(h2.seen()) == 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	calls := h2.seen()
	if len(calls) == 0 {
		t.Fatal("the client never reached the restarted host")
	}
	if calls[0].cn != "unit-b" {
		t.Fatalf("after renewal the client presented %q, want unit-b", calls[0].cn)
	}
}

// TestWithHostSocket_RefusesHostWithoutTheBundle checks that the client
// verifies the host: a host certificate from another CA is refused.
func TestWithHostSocket_RefusesHostWithoutTheBundle(t *testing.T) {
	p := newHostPKI(t)
	socket := setHostEnv(t, p, "unit-a")
	other := newHostPKI(t)
	t.Setenv(IdentityCAEnv, other.caFile(t))
	h := serveHost(t, p, socket)
	defer h.srv.Stop()

	c, err := NewClient("host", WithHostSocket(), WithTimeout(2*time.Second))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Health().Ping(ctx); err == nil {
		t.Fatal("Ping succeeded against a host outside the trust bundle")
	}
	if calls := h.seen(); len(calls) != 0 {
		t.Fatalf("a call reached a host outside the trust bundle: %v", calls)
	}
}

// TestWithHostSocket_RefusesIncompleteEnvironment checks that every unset
// variable and every unusable file is a *HostEnvError naming the variable.
func TestWithHostSocket_RefusesIncompleteEnvironment(t *testing.T) {
	p := newHostPKI(t)
	missing := filepath.Join(p.dir, "missing.pem")
	regular := filepath.Join(p.dir, "regular-file")
	if err := os.WriteFile(regular, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	notPEM := filepath.Join(p.dir, "not-pem")
	if err := os.WriteFile(notPEM, []byte("no certificate here"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		variable string
		value    string // "" unsets it
		wantPath bool
	}{
		{"socket unset", HostSocketEnv, "", false},
		{"socket missing", HostSocketEnv, missing, true},
		{"socket not a socket", HostSocketEnv, regular, true},
		{"cert unset", IdentityCertEnv, "", false},
		{"cert missing", IdentityCertEnv, missing, true},
		{"cert not PEM", IdentityCertEnv, notPEM, true},
		{"key unset", IdentityKeyEnv, "", false},
		{"key missing", IdentityKeyEnv, missing, true},
		{"bundle unset", IdentityCAEnv, "", false},
		{"bundle missing", IdentityCAEnv, missing, true},
		{"bundle not PEM", IdentityCAEnv, notPEM, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			socket := setHostEnv(t, p, "unit-a")
			lis, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			defer lis.Close()
			if tc.value == "" {
				t.Setenv(tc.variable, "")
				if err := os.Unsetenv(tc.variable); err != nil {
					t.Fatal(err)
				}
			} else {
				t.Setenv(tc.variable, tc.value)
			}
			_, err = NewClient("host", WithHostSocket())
			var envErr *HostEnvError
			if !errors.As(err, &envErr) {
				t.Fatalf("NewClient error = %v, want a *HostEnvError", err)
			}
			if envErr.Variable != tc.variable {
				t.Fatalf("error names %s, want %s: %v", envErr.Variable, tc.variable, err)
			}
			if tc.wantPath && envErr.Path != tc.value {
				t.Fatalf("error path = %q, want %q", envErr.Path, tc.value)
			}
			if !strings.Contains(err.Error(), tc.variable) {
				t.Fatalf("error text %q does not name %s", err, tc.variable)
			}
		})
	}

	t.Run("key does not match the certificate", func(t *testing.T) {
		socket := setHostEnv(t, p, "unit-a")
		lis, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		defer lis.Close()
		_, otherKey := p.issue(t, "other", x509.ExtKeyUsageClientAuth, 20)
		otherKeyFile := filepath.Join(p.dir, "other.key")
		if err := os.WriteFile(otherKeyFile, otherKey, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(IdentityKeyEnv, otherKeyFile)
		_, err = NewClient("host", WithHostSocket())
		var envErr *HostEnvError
		if !errors.As(err, &envErr) || envErr.Variable != IdentityCertEnv {
			t.Fatalf("NewClient error = %v, want a *HostEnvError naming %s", err, IdentityCertEnv)
		}
	})
}
