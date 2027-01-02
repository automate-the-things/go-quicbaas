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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestTenantInterceptors_NamedTenant checks that the context's tenant travels
// as x-tenant-id metadata on unary and streaming RPCs, and that no metadata
// is added when no tenant is bound.
func TestTenantInterceptors_NamedTenant(t *testing.T) {
	for _, tenantID := range []string{"tenant-a", ""} {
		t.Run("tenant="+tenantID, func(t *testing.T) {
			ctx := context.Background()
			if tenantID != "" {
				ctx = transport.ContextWithTenant(ctx, tenantID)
			}
			want := []string(nil)
			if tenantID != "" {
				want = []string{tenantID}
			}

			var unary []string
			err := tenantUnaryInterceptor(ctx, "/svc/M", nil, nil, nil,
				func(ctx context.Context, _ string, _, _ interface{}, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
					md, _ := metadata.FromOutgoingContext(ctx)
					unary = md.Get(tenantMetadataKey)
					return nil
				})
			require.NoError(t, err)
			assert.Equal(t, want, unary)

			var stream []string
			_, err = tenantStreamInterceptor(ctx, &grpc.StreamDesc{}, nil, "/svc/S",
				func(ctx context.Context, _ *grpc.StreamDesc, _ *grpc.ClientConn, _ string, _ ...grpc.CallOption) (grpc.ClientStream, error) {
					md, _ := metadata.FromOutgoingContext(ctx)
					stream = md.Get(tenantMetadataKey)
					return nil, nil
				})
			require.NoError(t, err)
			assert.Equal(t, want, stream)
		})
	}
}

// TestTenantInterceptors_SingleNamedTenant checks that a call whose outgoing
// metadata already carries an x-tenant-id sends exactly one value, the
// context's named tenant, on unary and streaming RPCs.
func TestTenantInterceptors_SingleNamedTenant(t *testing.T) {
	ctx := metadata.AppendToOutgoingContext(context.Background(), tenantMetadataKey, "tenant-a")
	ctx = transport.ContextWithTenant(ctx, "tenant-b")

	var unary []string
	err := tenantUnaryInterceptor(ctx, "/svc/M", nil, nil, nil,
		func(ctx context.Context, _ string, _, _ interface{}, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
			md, _ := metadata.FromOutgoingContext(ctx)
			unary = md.Get(tenantMetadataKey)
			return nil
		})
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-b"}, unary)

	var stream []string
	_, err = tenantStreamInterceptor(ctx, &grpc.StreamDesc{}, nil, "/svc/S",
		func(ctx context.Context, _ *grpc.StreamDesc, _ *grpc.ClientConn, _ string, _ ...grpc.CallOption) (grpc.ClientStream, error) {
			md, _ := metadata.FromOutgoingContext(ctx)
			stream = md.Get(tenantMetadataKey)
			return nil, nil
		})
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-b"}, stream)

	md, _ := metadata.FromOutgoingContext(ctx)
	assert.Equal(t, []string{"tenant-a"}, md.Get(tenantMetadataKey), "the caller's metadata is not changed")
}
