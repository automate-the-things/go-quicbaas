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

package iam

import (
	"context"
	"encoding/json"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// plainClientID names no tenant, so a lookup without a tenant in its context
// finds the client only through its legacy copy.
const plainClientID = "plain-client"

func plainApp(secret string) *Application {
	return &Application{ClientID: plainClientID, TenantID: guardTenant, Name: "plain", ClientSecret: secret}
}

// scopedSwapLosesKV lets another writer commit to the scoped key of
// plainClientID right before each compare-and-swap of that key.
type scopedSwapLosesKV struct {
	*routingTestKV
	competitor []byte
}

func (k *scopedSwapLosesKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if key == appKey(guardTenant, plainClientID) && k.competitor != nil {
		if err := k.routingTestKV.Put(ctx, key, k.competitor); err != nil {
			return false, err
		}
		k.competitor = nil
	}
	return k.routingTestKV.CompareAndSwap(ctx, key, expected, next)
}

func mustMarshalApp(t *testing.T, app *Application) []byte {
	t.Helper()
	raw, err := json.Marshal(app)
	if err != nil {
		t.Fatalf("marshal app: %v", err)
	}
	return raw
}

// A replacement that loses its scoped swap leaves nothing it did not commit
// where a lookup without a tenant finds it: GetApp returns the record the
// other writer committed.
func TestBackendStorage_LostScopedSwapServesTheCommittedRecord(t *testing.T) {
	ctx := guardCtx()
	kv := &scopedSwapLosesKV{routingTestKV: newRoutingTestKV()}
	storage := NewBackendStorage(kv)
	if err := storage.CreateApp(ctx, plainApp("written")); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	kv.competitor = mustMarshalApp(t, plainApp("competitor"))

	ok, err := storage.ReplaceAppIf(ctx, guardTenant, plainClientID, holdsSecret("written"), plainApp("never committed"))
	if err != nil || ok {
		t.Fatalf("ReplaceAppIf over a competing write = (%v, %v), want false", ok, err)
	}
	app, err := storage.GetApp(context.Background(), plainClientID)
	if err != nil {
		t.Fatalf("GetApp without a tenant: %v", err)
	}
	if app.ClientSecret != "competitor" {
		t.Fatalf("GetApp without a tenant returned %q, want the committed record", app.ClientSecret)
	}
}

// A won replacement leaves only the owner entry under the legacy key, and GetApp
// without a tenant serves the scoped record even when a stale full copy is there.
func TestBackendStorage_GetAppServesTheScopedRecordOverTheLegacyCopy(t *testing.T) {
	ctx := guardCtx()
	storage := NewBackendStorage(newRoutingTestKV())
	if err := storage.CreateApp(ctx, plainApp("written")); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	if ok, err := storage.ReplaceAppIf(ctx, guardTenant, plainClientID, holdsSecret("written"), plainApp("replaced")); err != nil || !ok {
		t.Fatalf("ReplaceAppIf = (%v, %v), want true", ok, err)
	}
	legacy, err := storage.get(ctx, legacyAppKey(plainClientID))
	if err != nil {
		t.Fatalf("get legacy: %v", err)
	}
	var entry map[string]any
	if err := json.Unmarshal(legacy, &entry); err != nil {
		t.Fatalf("decode the legacy value %s: %v", legacy, err)
	}
	if len(entry) != 3 || entry["tenant_id"] != guardTenant || entry["client_id"] != plainClientID || entry["owner_entry"] != true {
		t.Fatalf("the legacy key holds %s, want the owner entry of %s and nothing else", legacy, guardTenant)
	}

	if err := storage.put(ctx, legacyAppKey(plainClientID), mustMarshalApp(t, plainApp("stale"))); err != nil {
		t.Fatalf("put legacy: %v", err)
	}
	app, err := storage.GetApp(context.Background(), plainClientID)
	if err != nil || app.ClientSecret != "replaced" {
		t.Fatalf("GetApp without a tenant = (%v, %v), want the scoped record", app, err)
	}

	// A record of an older build, with no scoped copy, is the legacy copy.
	if err := storage.delete(ctx, appKey(guardTenant, plainClientID)); err != nil {
		t.Fatalf("delete scoped: %v", err)
	}
	app, err = storage.GetApp(context.Background(), plainClientID)
	if err != nil || app.ClientSecret != "stale" {
		t.Fatalf("GetApp of a legacy-only record = (%v, %v), want the legacy copy", app, err)
	}
}

// A removal leaves no copy of the client behind when its legacy copy holds
// other bytes than the scoped record, so the removed client cannot come back
// through a lookup without a tenant.
func TestBackendStorage_RemovalLeavesNoLegacyCopyBehind(t *testing.T) {
	ctx := guardCtx()
	storage := NewBackendStorage(newRoutingTestKV())
	if err := storage.CreateApp(ctx, plainApp("written")); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	if err := storage.put(ctx, legacyAppKey(plainClientID), mustMarshalApp(t, plainApp("stale"))); err != nil {
		t.Fatalf("put legacy: %v", err)
	}

	if ok, err := storage.DeleteAppIf(ctx, guardTenant, plainClientID, holdsSecret("written")); err != nil || !ok {
		t.Fatalf("DeleteAppIf = (%v, %v), want true", ok, err)
	}
	if _, err := storage.get(ctx, legacyAppKey(plainClientID)); !dberrors.IsNotFound(err) {
		t.Fatalf("the legacy copy outlived the removal: %v", err)
	}
	if app, err := storage.GetApp(context.Background(), plainClientID); !dberrors.IsNotFound(err) {
		t.Fatalf("GetApp without a tenant after the removal = (%v, %v), want not found", app, err)
	}
}
