// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package embedded

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	qbconfig "github.com/jeremyhahn/go-quicbaas/pkg/config"
	qblogger "github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	objclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// newIsolationObjectStorageEmbedded builds the real ObjectStorageService over
// an in-memory catalog and a memory backend.
func newIsolationObjectStorageEmbedded(t *testing.T) service.ObjectStorageService {
	t.Helper()

	log, err := qblogger.New(qblogger.LogConfig{Level: "warn", Format: "json", Output: "stdout", Component: "objstore-isolation"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	logAdapter := qblogger.NewAdapter(log)

	storage, err := catalog.NewKVStorage(catalog.NewMemoryKV())
	if err != nil {
		t.Fatalf("kv storage: %v", err)
	}
	cat, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: storage, Logger: logAdapter})
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	t.Cleanup(func() { _ = cat.Close() })

	bm, err := catalog.NewBackendManager(catalog.DefaultBackendManagerConfig())
	if err != nil {
		t.Fatalf("backend manager: %v", err)
	}
	t.Cleanup(func() { _ = bm.Close() })
	if err := bm.RegisterBackend("primary", &catalog.BackendConfig{
		Type: "memory", Enabled: true, Default: true, Tier: catalog.TierHot, Region: "us-east-1",
	}); err != nil {
		t.Fatalf("register backend: %v", err)
	}

	resolver := qbconfig.NewObjectStoreResolver(&qbconfig.ObjectStoreFullConfig{
		Defaults: qbconfig.ObjectStoreDefaults{PrimaryBackend: "primary", ValueThreshold: 1024, Compression: "none"},
	}, nil)

	svc, err := service.NewObjectStorageService(cat, bm, resolver, nil, logAdapter)
	if err != nil {
		t.Fatalf("object storage service: %v", err)
	}
	return svc
}

// TestEmbedded_ObjectStorage_TenantIsolation drives the objectstorage client
// through the embedded transport over the real service: another tenant's
// object is not found on read and delete, absent from list, naming another
// tenant is refused, and the owner still reads its object.
func TestEmbedded_ObjectStorage_TenantIsolation(t *testing.T) {
	svc := newIsolationObjectStorageEmbedded(t)
	ctx := context.Background()
	const key = "docs:b/secret.txt"

	trB, err := New(&mockQuicBaaS{objectStorageService: svc}, WithDefaultTenant("tenant-b"))
	if err != nil {
		t.Fatalf("New tenant-b transport: %v", err)
	}
	t.Cleanup(func() { _ = trB.Close() })
	trA, err := New(&mockQuicBaaS{objectStorageService: svc}, WithDefaultTenant("tenant-a"))
	if err != nil {
		t.Fatalf("New tenant-a transport: %v", err)
	}
	t.Cleanup(func() { _ = trA.Close() })

	cb := objclient.NewClient(trB)
	ca := objclient.NewClient(trA)

	if _, err := cb.PutObject(ctx, &objclient.PutObjectRequest{Key: key, Value: []byte("tenant-b data")}); err != nil {
		t.Fatalf("tenant-b PutObject: %v", err)
	}

	wantCode := func(t *testing.T, op string, err error, want errors.ErrorCode) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: got nil error, want %v", op, want)
		}
		if got := errors.Code(err); got != want {
			t.Fatalf("%s: got code %v (%v), want %v", op, got, err, want)
		}
	}

	_, err = ca.GetObject(ctx, &objclient.GetObjectRequest{Key: key})
	wantCode(t, "tenant-a GetObject own scope", err, errors.CodeNotFound)

	_, err = ca.GetObject(ctx, &objclient.GetObjectRequest{Key: key, TenantID: "tenant-b"})
	wantCode(t, "tenant-a GetObject naming tenant-b", err, errors.CodeForbidden)

	list, err := ca.ListObjects(ctx, &objclient.ListObjectsRequest{})
	if err != nil {
		t.Fatalf("tenant-a ListObjects: %v", err)
	}
	if len(list.Objects) != 0 {
		t.Fatalf("tenant-a ListObjects: got %d objects, want 0", len(list.Objects))
	}

	_, err = ca.ListByTenant(ctx, &objclient.ListByTenantRequest{TenantID: "tenant-b"})
	wantCode(t, "tenant-a ListByTenant tenant-b", err, errors.CodeForbidden)

	_, err = ca.DeleteObject(ctx, &objclient.DeleteObjectRequest{Key: key, Permanent: true})
	wantCode(t, "tenant-a DeleteObject", err, errors.CodeNotFound)

	crossCtx := transport.ContextWithTenant(tenantctx.WithTenant(ctx, "tenant-a"), "tenant-b")
	_, err = ca.GetObject(crossCtx, &objclient.GetObjectRequest{Key: key})
	wantCode(t, "tenant-a GetObject with tenant-b context", err, errors.CodeForbidden)

	got, err := cb.GetObject(ctx, &objclient.GetObjectRequest{Key: key})
	if err != nil {
		t.Fatalf("tenant-b GetObject after attempts: %v", err)
	}
	if string(got.Value) != "tenant-b data" {
		t.Fatalf("tenant-b GetObject: got %q, want %q", got.Value, "tenant-b data")
	}
}

// A delete without Permanent is refused and the object can still be read.
func TestEmbedded_ObjectStorage_NotPermanentDeleteKeepsObject(t *testing.T) {
	tr, err := New(&mockQuicBaaS{objectStorageService: newIsolationObjectStorageEmbedded(t)}, WithDefaultTenant("tenant-a"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	client, ctx := objclient.NewClient(tr), context.Background()
	const key = "docs:kept"
	if _, err := client.PutObject(ctx, &objclient.PutObjectRequest{Key: key, Value: []byte("kept")}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	if _, err := client.DeleteObject(ctx, &objclient.DeleteObjectRequest{Key: key}); !errors.IsInvalidInput(err) {
		t.Errorf("DeleteObject: got %v, want an invalid-input refusal", err)
	}
	if _, err := client.BatchDeleteObjects(ctx, &objclient.BatchDeleteObjectsRequest{Keys: []string{key}}); !errors.IsInvalidInput(err) {
		t.Errorf("BatchDeleteObjects: got %v, want an invalid-input refusal", err)
	}
	got, err := client.GetObject(ctx, &objclient.GetObjectRequest{Key: key})
	if err != nil || string(got.Value) != "kept" {
		t.Fatalf("GetObject after the refusals: %v, %v", got, err)
	}
}
