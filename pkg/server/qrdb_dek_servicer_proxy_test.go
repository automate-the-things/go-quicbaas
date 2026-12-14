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

package server

import (
	"context"
	"testing"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestQRDBDEKOverQuicBaaSGRPC_ServesNodeKeyring drives the TenantDEK RPCs on
// QuicBaaS's own gRPC listener and checks they reach the embedded node's
// keyring: a rotate is visible to the following status.
func TestQRDBDEKOverQuicBaaSGRPC_ServesNodeKeyring(t *testing.T) {
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	require.NotNil(t, srv.GetQRDBDEKServicer(), "the embedded node must expose its DEK service")

	client := serveQuicBaaSQRDBOverTCP(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	before, err := client.TenantDEKStatus(ctx, &qrdbv1.TenantDEKRequest{})
	require.NoError(t, err, "TenantDEKStatus must reach the node's DEK service")

	_, err = client.TenantDEKRotate(ctx, &qrdbv1.TenantDEKRequest{})
	require.NoError(t, err, "TenantDEKRotate must reach the node's DEK service")

	after, err := client.TenantDEKStatus(ctx, &qrdbv1.TenantDEKRequest{})
	require.NoError(t, err)
	assert.Equal(t, before.GetCurrentVersion()+1, after.GetCurrentVersion(),
		"a rotate must advance the current version by one")
}

// TestQRDBDEKOverQuicBaaSGRPC_UnimplementedWithoutNode checks the TenantDEK
// RPCs fail closed as Unimplemented while no node is present.
func TestQRDBDEKOverQuicBaaSGRPC_UnimplementedWithoutNode(t *testing.T) {
	srv := withTempServer(t)
	client := serveQuicBaaSQRDBOverTCP(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := client.TenantDEKStatus(ctx, &qrdbv1.TenantDEKRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.Unimplemented, status.Code(err), "want Unimplemented, not Internal: %v", err)
}
