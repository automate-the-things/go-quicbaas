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

package unix

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// localhostCert is a self-signed server certificate for localhost.
func localhostCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:         true,

		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

// answeringTransport talks over a Unix socket to a server that answers every
// RPC with answer.
func answeringTransport(t *testing.T, answer error) *Transport {
	t.Helper()
	// t.TempDir can be longer than the path of a socket may be.
	dir, err := os.MkdirTemp("/tmp", "qb")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)

	cert := localhostCert(t)
	server := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}})),
		grpc.UnknownServiceHandler(func(interface{}, grpc.ServerStream) error { return answer }))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	roots := x509.NewCertPool()
	roots.AddCert(cert.Leaf)
	tr, err := New(&transport.Config{
		Address:   socket,
		Timeout:   5 * time.Second,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: "localhost"},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

// TestSessionConflictOverUnix_Codes: an ambiguous session is a conflict on
// every verb that ends sessions; each other answer, and each other verb, keeps
// its code.
func TestSessionConflictOverUnix_Codes(t *testing.T) {
	byID := map[string]interface{}{"session_id": "s-1"}
	keep := map[string]interface{}{"keep_session_id": "s-1"}
	account := map[string]interface{}{"tenant_id": "t-1", "user_id": "10001"}
	ending := []struct {
		service, method string
		req             interface{}
	}{
		{"quicbaas.IAM.Session", "Revoke", byID},
		{"quicbaas.IAM.Session", "RevokeAll", account},
		{"quicbaas.IAM.Session", "RevokeOther", keep},
		{"quicbaas.IAM.Session", "RevokeOthers", keep},
		{"quicbaas.Auth", "RevokeSession", byID},
		{"quicbaas.Auth", "RevokeAllSessions", nil},
		{"quicbaas.Auth", "Logout", &service.LogoutRequest{AccessToken: "token"}},
	}
	code := func(t *testing.T, service, method string, req interface{}, answer error) errors.ErrorCode {
		t.Helper()
		_, err := answeringTransport(t, answer).Request(context.Background(), service, method, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), status.Convert(answer).Message())
		return errors.Code(err)
	}
	ambiguous := status.Error(codes.FailedPrecondition,
		"the session cannot be told apart from another login; ending all sessions ends it")
	unavailable := status.Error(codes.FailedPrecondition, "session ending is not available")
	duplicate := status.Error(codes.AlreadyExists, "user exists")
	for _, tt := range ending {
		t.Run(tt.service+"/"+tt.method, func(t *testing.T) {
			assert.Equal(t, errors.CodeConflict, code(t, tt.service, tt.method, tt.req, ambiguous))
			assert.Equal(t, errors.CodePreconditionFailed, code(t, tt.service, tt.method, tt.req, unavailable))
			assert.Equal(t, errors.CodeAlreadyExists, code(t, tt.service, tt.method, tt.req, duplicate))
		})
	}
	t.Run("another route", func(t *testing.T) {
		assert.Equal(t, errors.CodePreconditionFailed, code(t, "quicbaas.IAM.Session", "Get", byID, ambiguous))
		user := map[string]interface{}{"tenant_id": "t-1", "request": map[string]interface{}{
			"email": "a@example.com", "username": "alice"}}
		assert.Equal(t, errors.CodeAlreadyExists, code(t, "quicbaas.IAM.User", "Create", user, duplicate))
	})
}
