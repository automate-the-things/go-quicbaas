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

package iam

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// removalTestStorage is a storage whose tenant removal is tested, with the
// contents its cascade removes.
type removalTestStorage interface {
	TenantStorage
	resumableCreateStorage
	CreateRole(ctx context.Context, role *Role) error
	GetRole(ctx context.Context, tenantID, roleID string) (*Role, error)
	CreatePolicy(ctx context.Context, tenantID string, policy *Policy) error
	GetPolicy(ctx context.Context, tenantID, name string) (*Policy, error)
	CreateApp(ctx context.Context, app *Application) error
	GetApp(ctx context.Context, clientID string) (*Application, error)
	UpdateSettings(ctx context.Context, tenantID string, settings *TenantSettings) error
	GetSettings(ctx context.Context, tenantID string) (*TenantSettings, error)
}

func forEachRemovalStore(t *testing.T, fn func(t *testing.T, s removalTestStorage)) {
	t.Helper()
	for name, mk := range map[string]func() removalTestStorage{
		"memory":  func() removalTestStorage { return NewMemoryStorage() },
		"backend": func() removalTestStorage { return NewBackendStorage(qrdbsdk.NewMemoryKVStore()) },
	} {
		t.Run(name, func(t *testing.T) { fn(t, mk()) })
	}
}

// seedContents gives keepid one role, policy, application and settings record.
func seedContents(t *testing.T, s removalTestStorage) {
	t.Helper()
	ctx := tenantctx.WithTenant(context.Background(), "keepid")
	for what, err := range map[string]error{
		"role":     s.CreateRole(ctx, &Role{ID: "role-1", TenantID: "keepid", Name: "custom"}),
		"policy":   s.CreatePolicy(ctx, "keepid", &Policy{APIVersion: "v1", Kind: "Policy", Metadata: PolicyMetadata{Name: "deny", Tenant: "keepid"}}),
		"app":      s.CreateApp(ctx, &Application{ClientID: "client-1", TenantID: "keepid", Name: "app"}),
		"settings": s.UpdateSettings(ctx, "keepid", &TenantSettings{MFARequired: true}),
	} {
		if err != nil {
			t.Fatalf("seed %s: %v", what, err)
		}
	}
}

// requireContents wants every seeded content present, or every one gone.
func requireContents(t *testing.T, s removalTestStorage, present bool) {
	t.Helper()
	ctx := tenantctx.WithTenant(context.Background(), "keepid")
	_, roleErr := s.GetRole(ctx, "keepid", "role-1")
	_, policyErr := s.GetPolicy(ctx, "keepid", "deny")
	_, appErr := s.GetApp(ctx, "client-1")
	settings, settingsErr := s.GetSettings(ctx, "keepid")
	for what, got := range map[string]bool{
		"role": roleErr == nil, "policy": policyErr == nil, "app": appErr == nil,
		"settings": settingsErr == nil && settings != nil && settings.MFARequired,
	} {
		if got != present {
			t.Errorf("%s present = %v, want %v", what, got, present)
		}
	}
}

func attemptCheck(attempt string) func(*Tenant) error {
	return func(t *Tenant) error {
		if t.Provisioning == nil || t.Provisioning.Attempt != attempt {
			return errCreationNotOwned
		}
		return nil
	}
}

// The conditional delete removes the one record its check accepts and nothing
// else; the cascade removes the contents and leaves the record.
func TestRemoveTenantRecord(t *testing.T) {
	forEachRemovalStore(t, func(t *testing.T, s removalTestStorage) {
		ctx := context.Background()
		if !s.swapsTenants() {
			t.Fatal("the storage cannot remove a record conditionally")
		}
		for _, id := range []string{"keepid", "other"} {
			if err := s.CreateTenant(ctx, &Tenant{ID: id, Name: id, Provisioning: &TenantProvisioning{Attempt: "one"}}); err != nil {
				t.Fatal(err)
			}
		}
		seedContents(t, s)

		if err := s.removeTenantRecord(ctx, "keepid", attemptCheck("two")); !errors.Is(err, errCreationNotOwned) {
			t.Fatalf("removal of a changed record error = %v, want the check's refusal", err)
		}
		if _, err := s.GetTenant(ctx, "keepid"); err != nil {
			t.Fatalf("a refused removal took the record: %v", err)
		}

		if err := s.removeTenantRecord(ctx, "keepid", attemptCheck("one")); err != nil {
			t.Fatal(err)
		}
		if _, err := s.GetTenant(ctx, "keepid"); !dberrors.IsNotFound(err) {
			t.Fatalf("record lookup error = %v, want not found", err)
		}
		if _, err := s.GetTenant(ctx, "other"); err != nil {
			t.Fatalf("another tenant's record is gone: %v", err)
		}
		if err := s.removeTenantRecord(ctx, "keepid", attemptCheck("one")); !dberrors.IsNotFound(err) {
			t.Fatalf("removal of a missing record error = %v, want not found", err)
		}
		// The memory storage reads settings only for a tenant with a record.
		if err := s.CreateTenant(ctx, &Tenant{ID: "keepid", Name: "again"}); err != nil {
			t.Fatal(err)
		}
		requireContents(t, s, true)
	})
}

func TestCascadeTenant_LeavesTheRecord(t *testing.T) {
	forEachRemovalStore(t, func(t *testing.T, s removalTestStorage) {
		ctx := context.Background()
		if err := s.CreateTenant(ctx, &Tenant{ID: "keepid", Name: "keepid"}); err != nil {
			t.Fatal(err)
		}
		seedContents(t, s)
		for _, part := range []cascadePart{cascadeTenantStore, cascadeTenantPolicies, cascadeCatalog} {
			if err := s.cascadeTenant(ctx, "keepid", part, nil); err != nil {
				t.Fatal(err)
			}
		}
		requireContents(t, s, false)
		if _, err := s.GetTenant(ctx, "keepid"); err != nil {
			t.Fatalf("the cascade took the record: %v", err)
		}
	})
}

// changingKV runs change before each conditional delete, as a concurrent
// writer does between the read and the delete.
type changingKV struct {
	*qrdbsdk.MemoryKVStore
	change func()
	calls  int
}

func (k *changingKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	k.calls++
	k.change()
	return k.MemoryKVStore.CompareAndDelete(ctx, key, expected)
}

// A record that changes between the read and the delete is read again: the
// check decides on the new record, and the re-reads are bounded.
func TestRemoveTenantRecord_ChangedUnderneath(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		next func(n int) string
		want func(error) bool
	}{
		"to_another_owner": {
			next: func(int) string { return "two" },
			want: func(err error) bool { return errors.Is(err, errCreationNotOwned) },
		},
		"all_the_time": {
			next: func(int) string { return "one" },
			want: func(err error) bool {
				var claim *SelfRegistrationClaimError
				return errors.As(err, &claim) && claim.Reason == SelfRegistrationClaimLost
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			kv := &changingKV{MemoryKVStore: qrdbsdk.NewMemoryKVStore()}
			s := NewBackendStorage(kv)
			if err := s.CreateTenant(ctx, &Tenant{ID: "keepid", Name: "a", Provisioning: &TenantProvisioning{Attempt: "one"}}); err != nil {
				t.Fatal(err)
			}
			kv.change = func() {
				_, err := s.swapSelfRegistration(ctx, "keepid", func(*Tenant) error { return nil }, func(cur Tenant) Tenant {
					cur.Name += "x"
					cur.Provisioning = &TenantProvisioning{Attempt: tc.next(kv.calls)}
					return cur
				})
				if err != nil {
					t.Error(err)
				}
			}
			if err := s.removeTenantRecord(ctx, "keepid", attemptCheck("one")); !tc.want(err) {
				t.Fatalf("removal error = %v", err)
			}
			if kv.calls > selfRegistrationClaimAttempts {
				t.Fatalf("conditional deletes = %d, want at most %d", kv.calls, selfRegistrationClaimAttempts)
			}
			if _, err := s.GetTenant(ctx, "keepid"); err != nil {
				t.Fatalf("the changed record is gone: %v", err)
			}
		})
	}
}

// swapOnlyKV offers the guarded create and swap but no conditional delete.
type swapOnlyKV struct {
	interfaces.KVStore
	guarded *qrdbsdk.MemoryKVStore
}

func (k swapOnlyKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return k.guarded.PutIfAbsent(ctx, key, value)
}

func (k swapOnlyKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return k.guarded.CompareAndSwap(ctx, key, expected, next)
}

// A store without the conditional delete does not swap tenants, and refuses
// the removal instead of deleting without the condition.
func TestRemoveTenantRecord_Unsupported(t *testing.T) {
	ctx := context.Background()
	kv := qrdbsdk.NewMemoryKVStore()
	s := NewBackendStorage(swapOnlyKV{KVStore: kv, guarded: kv})
	if s.swapsTenants() {
		t.Fatal("a store without a conditional delete reports that it swaps tenants")
	}
	if err := s.CreateTenant(ctx, &Tenant{ID: "keepid", Name: "a"}); err != nil {
		t.Fatal(err)
	}
	err := s.removeTenantRecord(ctx, "keepid", func(*Tenant) error { return nil })
	requireClaimReason(t, err, SelfRegistrationClaimUnsupported)
	if _, err := s.GetTenant(ctx, "keepid"); err != nil {
		t.Fatalf("the record is gone: %v", err)
	}

	// The public calls refuse too, before they change anything.
	seedContents(t, s)
	mgr := NewDefaultTenantManager(s)
	users := NewMemoryStorage()
	contents := logContents(mgr, users)
	seedTenantUsers(t, users, "keepid", 3)
	if err := mgr.DeleteTenant(ctx, "keepid"); !errors.Is(err, errTenantSwapUnsupported) {
		t.Fatalf("DeleteTenant error = %v, want errTenantSwapUnsupported", err)
	}
	requireContents(t, s, true)
	left, err := users.ListUsers(ctx, "keepid", ListOptions{})
	if err != nil || len(left) != 3 || len(contents.steps) != 0 {
		t.Fatalf("users = %d (%v), steps = %q, want nothing removed", len(left), err, contents.steps)
	}
	engine := newTombstoneEngine()
	mgr.SetQRDBTenantProvisioner(engine)
	if _, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "newid", Name: "new"}); !errors.Is(err, errTenantSwapUnsupported) {
		t.Fatalf("CreateTenant error = %v, want errTenantSwapUnsupported", err)
	}
	if _, err := s.GetTenant(ctx, "newid"); !dberrors.IsNotFound(err) || engine.live["newid"] {
		t.Fatalf("record lookup error = %v, want no record and no engine tenant", err)
	}
}
