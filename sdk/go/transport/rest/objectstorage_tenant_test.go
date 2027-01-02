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

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// tenantObjectStore is a fake object route that keeps one object per
// (tenant header, path) and deletes it on DELETE.
type tenantObjectStore struct {
	mu      sync.Mutex
	objects map[string]bool
	tenants []string
}

func (s *tenantObjectStore) has(tenant, path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.objects[tenant+"|"+path]
}

func (s *tenantObjectStore) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tenant := r.Header.Get(objectStorageTenantHeader)
	s.tenants = append(s.tenants, tenant)
	id := tenant + "|" + r.URL.Path
	if r.Method != http.MethodDelete || !s.objects[id] {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	delete(s.objects, id)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"key": "docs:a", "success": true, "permanent": true})
}

// ListByTenant lists the tenant bound to the context when the request names
// none, leaves the caller's request alone, and is refused with nothing sent
// when neither names a tenant.
func TestObjectStorageREST_ListByTenantContextOnly(t *testing.T) {
	var paths []string
	client := newObjectStorageRESTClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"objects":[{"key":"docs:a"}]}`))
	})

	req := &objectstorage.ListByTenantRequest{}
	resp, err := client.ListByTenant(transport.ContextWithTenant(context.Background(), "tenant-b"), req)
	if err != nil {
		t.Fatalf("list under the bound tenant: %v", err)
	}
	if len(resp.Objects) != 1 || resp.Objects[0].Key != "docs:a" {
		t.Fatalf("objects = %+v, want docs:a", resp.Objects)
	}
	if len(paths) != 1 || paths[0] != objectStorageByTenantPath+"tenant-b" {
		t.Fatalf("listed %v, want the bound tenant's route", paths)
	}
	if req.TenantID != "" {
		t.Fatalf("the caller's request now names tenant %q", req.TenantID)
	}

	if _, err := client.ListByTenant(context.Background(), req); !sdkerrors.IsInvalidInput(err) {
		t.Fatalf("no tenant named: got %v, want an invalid-input refusal", err)
	}
	if len(paths) != 1 {
		t.Fatalf("the refused list reached the server: %v", paths)
	}
}

// The tenant bound to the context by transport.ContextWithTenant is the
// target when the request names none, and a request naming another tenant
// is refused before anything is sent: the bound tenant's object survives.
func TestObjectStorageREST_ContextTenant(t *testing.T) {
	const path = objectStorageObjectsPath + "docs:a"
	store := &tenantObjectStore{objects: map[string]bool{
		"tenant-b|" + path: true,
		"tenant-a|" + path: true,
	}}
	client := newObjectStorageRESTClient(t, store.handler)
	bound := transport.ContextWithTenant(context.Background(), "tenant-b")

	_, err := client.DeleteObject(bound, &objectstorage.DeleteObjectRequest{Key: "docs:a", TenantID: "tenant-a", Permanent: true})
	if !sdkerrors.IsInvalidInput(err) {
		t.Fatalf("conflicting tenants: got %v, want an invalid-input refusal", err)
	}
	if len(store.tenants) != 0 {
		t.Fatalf("the refused delete reached the server as %v", store.tenants)
	}
	if !store.has("tenant-a", path) || !store.has("tenant-b", path) {
		t.Fatal("the refused delete removed an object")
	}

	if _, err := client.DeleteObject(bound, &objectstorage.DeleteObjectRequest{Key: "docs:a", Permanent: true}); err != nil {
		t.Fatalf("delete under the bound tenant: %v", err)
	}
	if len(store.tenants) != 1 || store.tenants[0] != "tenant-b" {
		t.Fatalf("the delete named tenants %v, want the bound tenant-b", store.tenants)
	}
	if store.has("tenant-b", path) || !store.has("tenant-a", path) {
		t.Fatal("the delete removed another tenant's object, or not the bound tenant's")
	}

	for name, call := range map[string]func() error{
		"GetObject": func() error {
			_, err := client.GetObject(bound, &objectstorage.GetObjectRequest{Key: "docs:a", TenantID: "tenant-a"})
			return err
		},
		"HeadObject": func() error {
			_, err := client.HeadObject(bound, &objectstorage.HeadObjectRequest{Key: "docs:a", TenantID: "tenant-a"})
			return err
		},
		"ListObjects": func() error {
			_, err := client.ListObjects(bound, &objectstorage.ListObjectsRequest{TenantID: "tenant-a"})
			return err
		},
		"ListByTenant": func() error {
			_, err := client.ListByTenant(bound, &objectstorage.ListByTenantRequest{TenantID: "tenant-a"})
			return err
		},
		"PutObject": func() error {
			_, err := client.PutObject(bound, &objectstorage.PutObjectRequest{Key: "docs:a", Value: []byte("x"), TenantID: "tenant-a"})
			return err
		},
	} {
		if err := call(); !sdkerrors.IsInvalidInput(err) {
			t.Errorf("%s with conflicting tenants: got %v, want an invalid-input refusal", name, err)
		}
	}
	if len(store.tenants) != 1 {
		t.Errorf("refused requests reached the server: %v", store.tenants)
	}
}

// A delete without Permanent is refused before anything is sent, so the
// object stays in the store.
func TestObjectStorageREST_NotPermanentDeleteKeepsObject(t *testing.T) {
	const path = objectStorageObjectsPath + "docs:a"
	store := &tenantObjectStore{objects: map[string]bool{"tenant-a|" + path: true}}
	client := newObjectStorageRESTClient(t, store.handler)
	_, err := client.DeleteObject(context.Background(), &objectstorage.DeleteObjectRequest{Key: "docs:a", TenantID: "tenant-a"})
	if !sdkerrors.IsInvalidInput(err) {
		t.Errorf("got %v, want an invalid-input refusal", err)
	}
	if !store.has("tenant-a", path) {
		t.Error("the refused delete removed the object")
	}
}

// The transport itself refuses a delete without Permanent, not only the
// client over it: nothing is sent.
func TestObjectStorageREST_NotPermanentDeleteSendsNothing(t *testing.T) {
	const path = objectStorageObjectsPath + "docs:a"
	store := &tenantObjectStore{objects: map[string]bool{"tenant-a|" + path: true}}
	server := httptest.NewServer(http.HandlerFunc(store.handler))
	t.Cleanup(server.Close)
	tr := newTestTransport(t, server)
	t.Cleanup(func() { _ = tr.Close() })

	_, err := tr.Request(context.Background(), "quicbaas.ObjectStorage", "DeleteObject",
		&objectstorage.DeleteObjectRequest{Key: "docs:a", TenantID: "tenant-a"})
	if !sdkerrors.IsInvalidInput(err) {
		t.Errorf("got %v, want an invalid-input refusal", err)
	}
	if len(store.tenants) != 0 || !store.has("tenant-a", path) {
		t.Errorf("the refused delete reached the server as %v; object kept: %t", store.tenants, store.has("tenant-a", path))
	}

	if _, err := tr.Request(context.Background(), "quicbaas.ObjectStorage", "DeleteObject",
		&objectstorage.DeleteObjectRequest{Key: "docs:a", TenantID: "tenant-a", Permanent: true}); err != nil {
		t.Fatalf("permanent delete: %v", err)
	}
	if store.has("tenant-a", path) {
		t.Error("the permanent delete kept the object")
	}
}
