//go:build rest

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

package server_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
)

// TestSealedBoot_GRPCRefusesQuicBaaSHealth pins the sealed-window gRPC
// surface to go-qrdb v0.58.7's sealed table: per the maintainer decision of
// 2026-12-11 that release seals Health with the rest of the data plane
// (sealedwindow.Table), so a node booted sealed (a shamir node before its
// officers unseal it) answers /quicbaas.v1.QuicBaaS/Health with the
// "barrier sealed" refusal on its gRPC listeners, and an off-allowlist verb
// stays refused too.
func TestSealedBoot_GRPCRefusesQuicBaaSHealth(t *testing.T) {
	cfg := server.NewSealedBootTestConfig(t)
	// The sealed-window gRPC server always serves TLS, the way the init
	// matrix daemon does; the node issues its own server certificate.
	cfg.Security.TLSEnabled = true
	caFile := pinSealedBootCAFile(t, cfg)

	srv, err := server.NewServer(cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})

	startErr := make(chan error, 1)
	go func() { startErr <- srv.Start() }()

	socket := cfg.Server.Unix.Socket
	sdkWaitFor(t, startErr, "the sealed-window unix gRPC listener", func() bool {
		// The socket file exists once the listener is bound, a moment before
		// it listens; only an accepted connection shows that it serves.
		probe, dialErr := net.DialTimeout("unix", socket, time.Second)
		if dialErr != nil {
			return false
		}
		_ = probe.Close()
		return true
	})
	require.Nil(t, srv.GetQRDBNodeClient(), "the node must still be sealed")

	conn, err := ggrpc.NewClient("unix://"+socket,
		ggrpc.WithTransportCredentials(credentials.NewTLS(sealedBootClientTLS(t, caFile))))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = pb.NewQuicBaaSClient(conn).Health(ctx, &pb.HealthRequest{})
	require.Error(t, err, "a sealed node must refuse QuicBaaS Health (go-qrdb v0.58.7 seals it)")
	assert.Equal(t, codes.Unavailable, status.Code(err), "sealed Health refusal: %v", err)
	assert.ErrorContains(t, err, "barrier sealed")

	// Off the allowlist stays sealed: the registration adds the service, not
	// its data plane.
	_, err = pb.NewQuicBaaSClient(conn).Get(ctx, &pb.GetRequest{EntityType: "sealed", Id: 1})
	require.Error(t, err, "an off-allowlist QuicBaaS verb must stay refused while sealed")
}

// pinSealedBootCAFile returns where a TLS-enabled node that issues its own
// server certificate writes the issuing CA chain: the data dir's
// certs/ca-chain.crt. The test leaves security.tls_ca_file unset, because a
// configured tls_ca_file is the operator's trust-anchor set and must already
// exist.
func pinSealedBootCAFile(t *testing.T, cfg *config.Config) string {
	t.Helper()
	return filepath.Join(cfg.Storage.DataDir, "certs", "ca-chain.crt")
}

// sealedBootClientTLS returns a client TLS config that verifies the node's
// server certificate against the CA chain the node wrote to caFile. The
// node's certificate always carries the "localhost" SAN.
func sealedBootClientTLS(t *testing.T, caFile string) *tls.Config {
	t.Helper()
	caPEM, err := os.ReadFile(caFile)
	require.NoError(t, err, "the node writes the CA chain that issued its server certificate")
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(caPEM), "the CA chain parses")
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    roots,
		ServerName: "localhost",
	}
}
