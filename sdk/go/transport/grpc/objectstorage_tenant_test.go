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

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// Every object verb names the tenant bound to the context when the request
// names none, and a request naming another one is refused before it is sent.
func TestObjectStorageHandler_ContextTenant(t *testing.T) {
	for name, tc := range map[string]struct {
		call func(ctx context.Context, c objectstorage.Client, tenantID string) error
		sent func(f *fakeObjectStorageServer) (tenantID string, ok bool)
	}{
		"PutObject": {
			func(ctx context.Context, c objectstorage.Client, tenantID string) error {
				_, err := c.PutObject(ctx, &objectstorage.PutObjectRequest{Key: "docs:a", Value: []byte("x"), TenantID: tenantID})
				return err
			},
			func(f *fakeObjectStorageServer) (string, bool) { return f.putReq.GetTenantId(), f.putReq != nil },
		},
		"GetObject": {
			func(ctx context.Context, c objectstorage.Client, tenantID string) error {
				_, err := c.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a", TenantID: tenantID})
				return err
			},
			func(f *fakeObjectStorageServer) (string, bool) { return f.getReq.GetTenantId(), f.getReq != nil },
		},
		"DeleteObject": {
			func(ctx context.Context, c objectstorage.Client, tenantID string) error {
				_, err := c.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a", TenantID: tenantID, Permanent: true})
				return err
			},
			func(f *fakeObjectStorageServer) (string, bool) { return f.deleteReq.GetTenantId(), f.deleteReq != nil },
		},
		"HeadObject": {
			func(ctx context.Context, c objectstorage.Client, tenantID string) error {
				_, err := c.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a", TenantID: tenantID})
				return err
			},
			func(f *fakeObjectStorageServer) (string, bool) { return f.headReq.GetTenantId(), f.headReq != nil },
		},
		"ListObjects": {
			func(ctx context.Context, c objectstorage.Client, tenantID string) error {
				_, err := c.ListObjects(ctx, &objectstorage.ListObjectsRequest{TenantID: tenantID})
				return err
			},
			func(f *fakeObjectStorageServer) (string, bool) { return f.listReq.GetTenantId(), f.listReq != nil },
		},
		"ListByTenant": {
			func(ctx context.Context, c objectstorage.Client, tenantID string) error {
				_, err := c.ListByTenant(ctx, &objectstorage.ListByTenantRequest{TenantID: tenantID})
				return err
			},
			func(f *fakeObjectStorageServer) (string, bool) { return f.tenantReq.GetTenantId(), f.tenantReq != nil },
		},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeObjectStorageServer{}
			client := newObjectStorageClientFor(t, fake)
			bound := transport.ContextWithTenant(context.Background(), "tenant-b")

			if err := tc.call(bound, client, "tenant-a"); !sdkerrors.IsInvalidInput(err) {
				t.Errorf("conflicting tenants: got %v, want an invalid-input refusal", err)
			}
			if tenantID, sent := tc.sent(fake); sent {
				t.Fatalf("the refused request was sent for tenant %q", tenantID)
			}
			for _, requested := range []string{"", "tenant-b"} {
				if err := tc.call(bound, client, requested); err != nil {
					t.Fatalf("request naming %q under the bound tenant: %v", requested, err)
				}
				if tenantID, _ := tc.sent(fake); tenantID != "tenant-b" {
					t.Errorf("request naming %q was sent for tenant %q, want the bound tenant-b", requested, tenantID)
				}
			}
			if err := tc.call(context.Background(), client, "tenant-a"); err != nil {
				t.Fatalf("request naming a tenant without a bound one: %v", err)
			}
			if tenantID, _ := tc.sent(fake); tenantID != "tenant-a" {
				t.Errorf("sent for tenant %q, want the request's tenant-a", tenantID)
			}
		})
	}
}
