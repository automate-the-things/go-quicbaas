package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
)

// writeFleetNodePKI writes a CA and a node certificate it issued for
// 127.0.0.1, the shape `fleet serve` is given: --server-ca and
// --node-cert/--node-key. It returns the three paths.
func writeFleetNodePKI(t *testing.T) (caPath, certPath, keyPath string) {
	t.Helper()
	dir := t.TempDir()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "fleet-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	nodeKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	nodeTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "node"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	nodeDER, err := x509.CreateCertificate(rand.Reader, nodeTmpl, caCert, &nodeKey.PublicKey, caKey)
	require.NoError(t, err)
	nodeKeyDER, err := x509.MarshalECPrivateKey(nodeKey)
	require.NoError(t, err)

	caPath = filepath.Join(dir, "ca.pem")
	certPath = filepath.Join(dir, "node.crt")
	keyPath = filepath.Join(dir, "node.key")
	require.NoError(t, os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600))
	require.NoError(t, os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: nodeDER}), 0o600))
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: nodeKeyDER}), 0o600))
	return caPath, certPath, keyPath
}

// TestBuildFleetServerTLSConfig_ControlPlaneVerifiesTheListener is the
// control plane's side of the handshake: it dials the node with verified TLS
// against the CA, which a plaintext listener fails.
func TestBuildFleetServerTLSConfig_ControlPlaneVerifiesTheListener(t *testing.T) {
	caPath, certPath, keyPath := writeFleetNodePKI(t)
	serverTLS, err := buildFleetServerTLSConfig(&fleet.Config{
		NodeCertFile: certPath,
		NodeKeyFile:  keyPath,
		ServerCAFile: caPath,
	})
	require.NoError(t, err)
	require.NotNil(t, serverTLS)
	assert.Equal(t, tls.VerifyClientCertIfGiven, serverTLS.ClientAuth)
	require.NotNil(t, serverTLS.ClientCAs)

	ln, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS)
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	accepted := make(chan error, 1)
	go func() {
		c, aerr := ln.Accept()
		if aerr != nil {
			accepted <- aerr
			return
		}
		defer func() { _ = c.Close() }()
		tc, ok := c.(*tls.Conn)
		if !ok {
			accepted <- &MessageError{Message: "not a TLS conn"}
			return
		}
		accepted <- tc.Handshake()
	}()

	caPEM, err := os.ReadFile(caPath)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(caPEM))
	conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
	require.NoError(t, err, "the control plane must verify the node listener")
	_ = conn.Close()
	require.NoError(t, <-accepted)
}

func TestBuildFleetServerTLSConfig_MissingKeyPairIsAnError(t *testing.T) {
	_, err := buildFleetServerTLSConfig(&fleet.Config{
		NodeCertFile: "/no/node.crt",
		NodeKeyFile:  "/no/node.key",
	})
	require.Error(t, err)
}

func TestBuildFleetServerTLSConfig_UnparsableCAIsAnError(t *testing.T) {
	caPath, certPath, keyPath := writeFleetNodePKI(t)
	require.NoError(t, os.WriteFile(caPath, []byte("not pem"), 0o600))
	_, err := buildFleetServerTLSConfig(&fleet.Config{
		NodeCertFile: certPath,
		NodeKeyFile:  keyPath,
		ServerCAFile: caPath,
	})
	require.Error(t, err)
}
