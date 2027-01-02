//go:build !integration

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
	"errors"
	"testing"

	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// stepRecorder stands in for the steps of a tenant deletion that remove
// something before the storage does, and records which ran.
type stepRecorder struct{ ran []string }

func (r *stepRecorder) SeedTenant(context.Context, string) error { return nil }

func (r *stepRecorder) PurgeTenant(context.Context, string) error {
	r.ran = append(r.ran, "prompts")
	return nil
}

func (r *stepRecorder) ProvisionDEK(context.Context, string) error { return nil }

func (r *stepRecorder) DeprovisionDEK(context.Context, string) error {
	r.ran = append(r.ran, "key")
	return nil
}

// TestTenantManager_DeleteAsksTheStoreOfTheTenant proves the deletion of a
// tenant is refused before its first step when the store the router resolves
// for that tenant cannot decide a guarded write or does not resolve, although
// the router and the shared store have the methods.
func TestTenantManager_DeleteAsksTheStoreOfTheTenant(t *testing.T) {
	const tenantID = "tenant-kept"
	for name, tt := range map[string]struct {
		prepare func(*fakeStoreResolver)
		want    error
	}{
		"store without guarded writes": {
			prepare: func(r *fakeStoreResolver) { r.stores[tenantID] = kvstore.NewMemory() },
			want:    ErrTenantStoreNotAtomic,
		},
		"sealed store": {
			prepare: func(r *fakeStoreResolver) { r.sealTenant(tenantID) },
			want:    qrdbtenant.ErrTenantSealed,
		},
		"store with guarded writes": {prepare: func(r *fakeStoreResolver) { r.barrierTenant(tenantID) }},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			resolver := newFakeStoreResolver(qrdbsdk.NewMemoryKVStore())
			storage := iam.NewBackendStorage(newTenantRoutingKVStore(resolver))
			if err := storage.CreateTenant(ctx, &iam.Tenant{ID: tenantID, Name: tenantID}); err != nil {
				t.Fatalf("CreateTenant: %v", err)
			}
			tt.prepare(resolver)
			own := resolver.stores[tenantID]
			if own != nil {
				if err := own.Put(ctx, "kept", []byte("value")); err != nil {
					t.Fatalf("Put: %v", err)
				}
			}

			users := iam.NewMemoryStorage()
			if err := users.CreateUser(ctx, &iam.User{ID: 1, TenantID: tenantID, Username: "ada", Email: "ada@example.com"}); err != nil {
				t.Fatalf("CreateUser: %v", err)
			}
			steps := &stepRecorder{}
			mgr := iam.NewDefaultTenantManager(storage)
			mgr.SetUserStorage(users)
			mgr.SetPromptSeeder(steps)
			mgr.SetDEKProvisioner(steps)

			err := mgr.DeleteTenant(ctx, tenantID)
			_, userErr := users.GetUser(ctx, tenantID, 1)
			_, tenantErr := storage.GetTenant(ctx, tenantID)
			if tt.want == nil {
				if err != nil || userErr == nil || tenantErr == nil || len(steps.ran) != 2 {
					t.Fatalf("DeleteTenant = %v after steps %v, user %v, tenant %v, want everything gone", err, steps.ran, userErr, tenantErr)
				}
				return
			}
			if !errors.Is(err, tt.want) {
				t.Errorf("DeleteTenant = %v, want %v", err, tt.want)
			}
			if userErr != nil {
				t.Errorf("the user after the refusal: %v", userErr)
			}
			if tenantErr != nil {
				t.Errorf("the tenant after the refusal: %v", tenantErr)
			}
			if len(steps.ran) != 0 {
				t.Errorf("the refused deletion removed %v", steps.ran)
			}
			// The storage itself refuses too, for a caller without the manager.
			if err := storage.DeleteTenant(ctx, tenantID); !errors.Is(err, tt.want) {
				t.Errorf("BackendStorage.DeleteTenant = %v, want %v", err, tt.want)
			}
		})
	}
}

// TestTenantRoutingKVStore_RequireGuardedWrites proves the router answers for
// the store of the context's tenant and not for itself.
func TestTenantRoutingKVStore_RequireGuardedWrites(t *testing.T) {
	resolver := newFakeStoreResolver(qrdbsdk.NewMemoryKVStore())
	resolver.stores["plain"] = kvstore.NewMemory()
	resolver.sealTenant("sealed")
	kv := newTenantRoutingKVStore(resolver)
	for tenantID, want := range map[string]error{
		"shared": nil,
		"plain":  ErrTenantStoreNotAtomic,
		"sealed": qrdbtenant.ErrTenantSealed,
	} {
		if err := kv.RequireGuardedWrites(tenantctx.WithTenant(context.Background(), tenantID)); !errors.Is(err, want) {
			t.Errorf("RequireGuardedWrites for %s = %v, want %v", tenantID, err, want)
		}
	}
}
