//go:build !integration

package server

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

var testSerial atomic.Int64

func newTestCA(t *testing.T, name string) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(testSerial.Add(1)),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (ca *testCA) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ca.cert)
	return p
}

func (ca *testCA) issue(t *testing.T, name string, usage x509.ExtKeyUsage) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(testSerial.Add(1)),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

type clusterCAFixture struct {
	own, peer, stranger *testCA
	server              *Server
	base                *tls.Config
}

const testNodeName = "node.test"

func newClusterCAFixture(t *testing.T, mode string) *clusterCAFixture {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	f := &clusterCAFixture{
		own:      newTestCA(t, "own platform CA"),
		peer:     newTestCA(t, "peer platform CA"),
		stranger: newTestCA(t, "stranger CA"),
	}
	f.base = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{f.own.issue(t, testNodeName, x509.ExtKeyUsageServerAuth)},
		ClientCAs:    f.own.pool(),
		ClientAuth:   tls.VerifyClientCertIfGiven,
	}
	cfg := &config.Config{}
	cfg.Server.Mode = mode
	f.server = &Server{config: cfg, logger: log, tlsConfig: f.base}
	return f
}

func stubClusterClientCABundles(t *testing.T, fn func(*Server, context.Context) ([][]byte, error)) {
	t.Helper()
	prevFn, prevInterval := clusterClientCABundlesFn, clusterClientCARefreshInterval
	clusterClientCABundlesFn = fn
	t.Cleanup(func() {
		clusterClientCABundlesFn = prevFn
		clusterClientCARefreshInterval = prevInterval
	})
}

// handshake runs a TLS handshake between a client presenting clientCert and
// the server's unified listener config. It returns the server's view of the
// connection and both sides' errors.
func (f *clusterCAFixture) handshake(t *testing.T, clientCert tls.Certificate) (tls.ConnectionState, error, error) {
	t.Helper()
	cconn, sconn := net.Pipe()
	defer cconn.Close()
	type result struct {
		state tls.ConnectionState
		err   error
	}
	done := make(chan result, 1)
	go func() {
		srv := tls.Server(sconn, f.server.unifiedServerTLSConfig())
		err := srv.Handshake()
		state := srv.ConnectionState()
		_ = srv.Close()
		done <- result{state, err}
	}()
	_ = cconn.SetDeadline(time.Now().Add(10 * time.Second))
	cli := tls.Client(cconn, &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    f.own.pool(),
		ServerName: testNodeName,
		// Always present the certificate, as a PIV login does: Go's default
		// selection withholds one whose issuer the server did not advertise.
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return &clientCert, nil
		},
	})
	clientErr := cli.Handshake()
	if clientErr == nil {
		// TLS 1.3 verifies the client certificate after the client finishes;
		// a refusal arrives as an alert on the first read.
		_, clientErr = cli.Read(make([]byte, 1))
		if errors.Is(clientErr, net.ErrClosed) || clientErr != nil && clientErr.Error() == "EOF" {
			clientErr = nil
		}
	}
	r := <-done
	return r.state, r.err, clientErr
}

func TestUnifiedServerTLSConfig_TrustsAClusterPeerClientCA(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	stubClusterClientCABundles(t, func(*Server, context.Context) ([][]byte, error) {
		return [][]byte{f.peer.pem}, nil
	})

	state, serverErr, clientErr := f.handshake(t, f.peer.issue(t, "principal", x509.ExtKeyUsageClientAuth))
	if serverErr != nil || clientErr != nil {
		t.Fatalf("handshake with a peer-issued client cert failed: server=%v client=%v", serverErr, clientErr)
	}
	if len(state.VerifiedChains) == 0 {
		t.Fatal("server did not verify the client certificate")
	}
	chain := state.VerifiedChains[0]
	if root := chain[len(chain)-1]; !root.Equal(f.peer.cert) {
		t.Fatalf("verified chain root = %q, want the peer CA", root.Subject.CommonName)
	}
	if f.base.ClientCAs.Equal(f.server.serverTLSConfigRef().ClientCAs) == false {
		t.Fatal("the base config's ClientCAs was mutated")
	}
}

func TestUnifiedServerTLSConfig_RefusesAClientCANoMemberPublished(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	stubClusterClientCABundles(t, func(*Server, context.Context) ([][]byte, error) {
		return [][]byte{f.peer.pem}, nil
	})

	_, serverErr, _ := f.handshake(t, f.stranger.issue(t, "intruder", x509.ExtKeyUsageClientAuth))
	if serverErr == nil {
		t.Fatal("a client certificate from a CA no member published was accepted")
	}
}

func TestUnifiedServerTLSConfig_StandaloneKeepsItsOwnClientCAs(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeStandalone)
	stubClusterClientCABundles(t, func(*Server, context.Context) ([][]byte, error) {
		t.Error("standalone mode must not read cluster client CAs")
		return [][]byte{f.peer.pem}, nil
	})

	got, err := f.server.unifiedServerTLSConfig().GetConfigForClient(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if got != f.base {
		t.Fatal("standalone mode did not return the base config")
	}
}

func TestClusterClientCAConfig_KeepsLastGoodOnListError(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	var calls atomic.Int32
	stubClusterClientCABundles(t, func(*Server, context.Context) ([][]byte, error) {
		if calls.Add(1) == 1 {
			return [][]byte{f.peer.pem}, nil
		}
		return nil, errors.New("replicated store unavailable")
	})
	clusterClientCARefreshInterval = 0

	if _, serverErr, clientErr := f.handshake(t, f.peer.issue(t, "principal", x509.ExtKeyUsageClientAuth)); serverErr != nil || clientErr != nil {
		t.Fatalf("first handshake failed: server=%v client=%v", serverErr, clientErr)
	}
	if _, serverErr, clientErr := f.handshake(t, f.peer.issue(t, "principal", x509.ExtKeyUsageClientAuth)); serverErr != nil || clientErr != nil {
		t.Fatalf("handshake after a list error dropped the peer CA: server=%v client=%v", serverErr, clientErr)
	}
	if calls.Load() < 2 {
		t.Fatalf("bundles listed %d times, want a refresh after the first", calls.Load())
	}
}

func TestClusterClientCAConfig_FailsClosedOnAForeignCacheEntry(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	stubClusterClientCABundles(t, func(*Server, context.Context) ([][]byte, error) {
		return [][]byte{f.peer.pem}, nil
	})
	clusterClientCACaches.Store(f.server, "x")
	t.Cleanup(func() { clusterClientCACaches.Delete(f.server) })

	if got := f.server.clusterClientCAConfig(f.base); got != f.base {
		t.Fatalf("clusterClientCAConfig with a foreign cache entry returned %p, want the base config %p", got, f.base)
	}
}
