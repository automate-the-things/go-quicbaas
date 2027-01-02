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
	"net"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	kvclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/kv"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestTransport_KVGet_NamedTenant pins that a tenant bound on the call's
// context reaches the server over the Unix socket as x-tenant-id metadata.
func TestTransport_KVGet_NamedTenant(t *testing.T) {
	serverTLS, clientTLS := unixTestTLS(t)
	socket := filepath.Join(t.TempDir(), "quicbaas.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	seen := make(chan []string, 1)
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)),
		grpc.UnknownServiceHandler(func(_ interface{}, stream grpc.ServerStream) error {
			md, _ := metadata.FromIncomingContext(stream.Context())
			seen <- md.Get("x-tenant-id")
			return status.Error(codes.NotFound, "not found")
		}))
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	defer func() {
		server.Stop()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	}()

	tr, err := New(&transport.Config{Address: socket, Timeout: 5 * time.Second, TLSConfig: clientTLS})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = tr.Close() }()

	ctx := transport.ContextWithTenant(context.Background(), "tenant-a")
	_, _ = kvclient.NewClient(tr).Get(ctx, &service.GetRequest{EntityType: "users", ID: 1})

	select {
	case got := <-seen:
		if len(got) != 1 || got[0] != "tenant-a" {
			t.Errorf("x-tenant-id = %v, want [tenant-a]", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call never reached the server")
	}
}
