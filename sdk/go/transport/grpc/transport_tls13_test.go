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

package grpc

import (
	"context"
	"crypto/tls"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/tls12peer"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestTransport_RefusesTLS12 proves the transport refuses a server without
// TLS 1.3 when the caller's configuration names TLS 1.2. gRPC reports a failed
// handshake as a status, so the refusal is read from its message.
func TestTransport_RefusesTLS12(t *testing.T) {
	peer := tls12peer.Start(t, &tls.Config{MaxVersion: tls.VersionTLS12})
	tr, err := New(&transport.Config{
		Address:   strings.TrimPrefix(peer.URL, "https://"),
		Timeout:   10 * time.Second,
		TLSConfig: &tls.Config{RootCAs: peer.Roots, MinVersion: tls.VersionTLS12},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = tr.conn.Invoke(ctx, "/test.Service/Method", &emptypb.Empty{}, &emptypb.Empty{})
	if err == nil || !strings.Contains(err.Error(), "protocol version") {
		t.Fatalf("error = %v, want a refusal on the protocol version", err)
	}
}
