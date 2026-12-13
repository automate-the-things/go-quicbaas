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

package qrdbadapter

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// newRoleBindingIdentityStore returns an IdentityStore over the adapter and
// its fake, a stored user holding role "role-admin" in its role list, and
// role "role-binder" in testTenant.
func newRoleBindingIdentityStore(t *testing.T) (*iam.IdentityStore, *fakeUserServicer, *iam.User) {
	t.Helper()
	ctx := context.Background()
	fake := newFakeUserServicer()
	storage := newTestUserStorage(t, fake)

	user := newTestUser()
	user.Roles = []string{"role-admin"}
	if err := storage.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	roles := iam.NewMemoryStorage()
	if err := roles.CreateRole(ctx, &iam.Role{ID: "role-binder", Name: "binder", TenantID: testTenant}); err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: storage, RoleStorage: roles})
	fake.lastUpdate = nil
	return store, fake, user
}

// assertOnlyRoleBindings fails unless req changes the role bindings to want
// and nothing else: no role list, lifecycle, auth method, attribute or cert
// binding change rides along with a binding change.
func assertOnlyRoleBindings(t *testing.T, req *qrdbsdk.UpdateUserRequest, want []qrdbsdk.RoleBinding) {
	t.Helper()
	if req == nil {
		t.Fatal("no UpdateUser request reached the store")
	}
	if req.RoleBindings == nil || !slices.Equal(req.RoleBindings, want) {
		t.Errorf("request RoleBindings = %#v, want %#v", req.RoleBindings, want)
	}
	if req.RoleIDs != nil {
		t.Errorf("request RoleIDs = %#v, want nil (role list untouched)", req.RoleIDs)
	}
	if req.Lifecycle != "" {
		t.Errorf("request Lifecycle = %q, want none", req.Lifecycle)
	}
	if req.AuthMethods != nil || req.Attributes != nil || req.CertBindings != nil {
		t.Errorf("request carries other fields: auth=%v attrs=%v certs=%v", req.AuthMethods, req.Attributes, req.CertBindings)
	}
}

func TestIdentityStore_AddUserRoleBinding_WritesOnlyBindingField(t *testing.T) {
	ctx := context.Background()
	store, fake, user := newRoleBindingIdentityStore(t)
	before := fake.users[user.ID].Lifecycle

	if err := store.AddUserRoleBinding(ctx, testTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "role-binder"}); err != nil {
		t.Fatalf("AddUserRoleBinding: %v", err)
	}
	want := []qrdbsdk.RoleBinding{{RoleID: "role-binder", TenantID: testTenant}}
	assertOnlyRoleBindings(t, fake.lastUpdate, want)

	stored := fake.users[user.ID]
	if !slices.Equal(stored.RoleBindings, want) {
		t.Errorf("stored RoleBindings = %#v, want %#v", stored.RoleBindings, want)
	}
	if !slices.Equal(stored.RoleIDs, []string{"role-admin"}) {
		t.Errorf("stored RoleIDs = %v, want [role-admin]", stored.RoleIDs)
	}
	if stored.Lifecycle != before {
		t.Errorf("stored Lifecycle = %q, want %q", stored.Lifecycle, before)
	}

	got, err := store.ListUserRoleBindings(ctx, testTenant, user.ID)
	if err != nil {
		t.Fatalf("ListUserRoleBindings: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("ListUserRoleBindings = %#v, want %#v", got, want)
	}
}

func TestIdentityStore_RemoveUserRoleBinding_WritesOnlyBindingField(t *testing.T) {
	ctx := context.Background()
	store, fake, user := newRoleBindingIdentityStore(t)
	if err := store.AddUserRoleBinding(ctx, testTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "role-binder"}); err != nil {
		t.Fatalf("AddUserRoleBinding: %v", err)
	}
	fake.lastUpdate = nil

	if err := store.RemoveUserRoleBinding(ctx, testTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "role-binder"}); err != nil {
		t.Fatalf("RemoveUserRoleBinding: %v", err)
	}
	// Clearing the last binding sends an empty, non-nil set.
	assertOnlyRoleBindings(t, fake.lastUpdate, []qrdbsdk.RoleBinding{})
	if got := fake.users[user.ID].RoleBindings; len(got) != 0 {
		t.Errorf("stored RoleBindings = %#v, want none", got)
	}
	if got := fake.users[user.ID].RoleIDs; !slices.Equal(got, []string{"role-admin"}) {
		t.Errorf("stored RoleIDs = %v, want [role-admin]", got)
	}
}

func TestSwapUserRoleBindings_OnlyWritesOverTheBindingsThatWereRead(t *testing.T) {
	ctx := context.Background()
	svc := newFakeUserServicer()
	bindA := qrdbsdk.RoleBinding{RoleID: "role-a", TenantID: testTenant}
	bindB := qrdbsdk.RoleBinding{RoleID: "role-b", TenantID: testTenant}
	bindC := qrdbsdk.RoleBinding{RoleID: "role-c", TenantID: testTenant}
	u := svc.seed(&qrdbsdk.User{Username: "bswap", Email: "bswap@example.com", TenantID: testTenant, RoleBindings: []qrdbsdk.RoleBinding{bindA}})
	users := newTestUserStorage(t, svc)

	swapped, err := users.SwapUserRoleBindings(ctx, testTenant, u.ID, []qrdbsdk.RoleBinding{bindB}, []qrdbsdk.RoleBinding{bindC})
	if err != nil || swapped {
		t.Fatalf("stale swap = (%v, %v), want (false, nil)", swapped, err)
	}
	if got := svc.users[u.ID].RoleBindings; !slices.Equal(got, []qrdbsdk.RoleBinding{bindA}) {
		t.Fatalf("bindings after stale swap = %v, want [role-a]", got)
	}

	swapped, err = users.SwapUserRoleBindings(ctx, testTenant, u.ID, []qrdbsdk.RoleBinding{bindA}, []qrdbsdk.RoleBinding{bindA, bindB})
	if err != nil || !swapped {
		t.Fatalf("matching swap = (%v, %v), want (true, nil)", swapped, err)
	}
	if got := svc.users[u.ID].RoleBindings; !slices.Equal(got, []qrdbsdk.RoleBinding{bindA, bindB}) {
		t.Fatalf("bindings after swap = %v, want [role-a role-b]", got)
	}
}

// Many concurrent remove-A / add-B pairs over the qrdb adapter, each side on
// its own adapter instance in this process: every user ends without A and
// with B.
func TestConcurrentRoleBindingRemoveAndAdd_QRDBAdapter(t *testing.T) {
	const (
		rounds = 200
		roleA  = "binding-race-a"
		roleB  = "binding-race-b"
	)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	fake := newFakeUserServicer()
	svc := &lockedUserServicer{svc: fake}
	roles := iam.NewMemoryStorage()
	for _, id := range []string{roleA, roleB} {
		if err := roles.CreateRole(ctx, &iam.Role{ID: id, TenantID: testTenant, Name: id}); err != nil {
			t.Fatalf("CreateRole %s: %v", id, err)
		}
	}
	remover := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: newTestUserStorage(t, svc), RoleStorage: roles})
	adder := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: newTestUserStorage(t, svc), RoleStorage: roles})
	hasRole := func(bindings []qrdbsdk.RoleBinding, roleID string) bool {
		return slices.ContainsFunc(bindings, func(b qrdbsdk.RoleBinding) bool { return b.RoleID == roleID })
	}

	for i := range rounds {
		svc.mu.Lock()
		u := fake.seed(&qrdbsdk.User{
			Username:     fmt.Sprintf("brace%d", i),
			Email:        fmt.Sprintf("brace%d@example.com", i),
			TenantID:     testTenant,
			RoleBindings: []qrdbsdk.RoleBinding{{RoleID: roleA, TenantID: testTenant}},
		})
		svc.mu.Unlock()

		var wg sync.WaitGroup
		var removeErr, addErr error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			removeErr = remover.RemoveUserRoleBinding(ctx, testTenant, u.ID, qrdbsdk.RoleBinding{RoleID: roleA})
		}()
		go func() {
			defer wg.Done()
			<-start
			addErr = adder.AddUserRoleBinding(ctx, testTenant, u.ID, qrdbsdk.RoleBinding{RoleID: roleB})
		}()
		close(start)
		wg.Wait()
		if removeErr != nil || addErr != nil {
			t.Fatalf("round %d: remove err = %v, add err = %v", i, removeErr, addErr)
		}

		svc.mu.Lock()
		got := slices.Clone(fake.users[u.ID].RoleBindings)
		svc.mu.Unlock()
		if hasRole(got, roleA) || !hasRole(got, roleB) {
			t.Fatalf("round %d: bindings = %v, want %s removed and %s added", i, got, roleA, roleB)
		}
	}
}

// readHookUserServicer runs onRead once, after the first GetUser read that
// follows arming, and before that read is returned: it lets a test start a
// second writer between a swap's read and its write.
type readHookUserServicer struct {
	*lockedUserServicer
	armed  atomic.Bool
	onRead func()
}

func (h *readHookUserServicer) GetUser(ctx context.Context, id uint64) (*qrdbsdk.User, error) {
	u, err := h.lockedUserServicer.GetUser(ctx, id)
	if h.armed.CompareAndSwap(true, false) {
		h.onRead()
	}
	return u, err
}

// swapAgainstBulkWrite seeds a user bound to role-a, then swaps [role-a] for
// [role-a role-b] while, between the swap's read and its write, a second
// writer replaces the bindings with [role-c] through write. The second writer
// is the later one, so the stored bindings must end as [role-c]: if its write
// landed between the swap's compare and the swap's write, the swap's stale
// copy would win.
func swapAgainstBulkWrite(t *testing.T, write func(ctx context.Context, users *QRDBUserStorage, u *iam.User) error) {
	t.Helper()
	ctx := context.Background()
	bindA := qrdbsdk.RoleBinding{RoleID: "role-a", TenantID: testTenant}
	bindB := qrdbsdk.RoleBinding{RoleID: "role-b", TenantID: testTenant}
	bulk := []qrdbsdk.RoleBinding{{RoleID: "role-c", TenantID: testTenant}}

	fake := newFakeUserServicer()
	svc := &readHookUserServicer{lockedUserServicer: &lockedUserServicer{svc: fake}}
	seeded := fake.seed(&qrdbsdk.User{Username: "bulk", Email: "bulk@example.com", TenantID: testTenant, RoleBindings: []qrdbsdk.RoleBinding{bindA}})
	users := newTestUserStorage(t, svc)
	bulkUser, err := users.GetUser(ctx, testTenant, seeded.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	bulkUser.RoleBindings = slices.Clone(bulk)

	done := make(chan error, 1)
	svc.onRead = func() {
		go func() { done <- write(ctx, users, bulkUser) }()
		select {
		case err := <-done:
			done <- err
		case <-time.After(200 * time.Millisecond):
		}
	}
	svc.armed.Store(true)

	swapped, err := users.SwapUserRoleBindings(ctx, testTenant, seeded.ID, []qrdbsdk.RoleBinding{bindA}, []qrdbsdk.RoleBinding{bindA, bindB})
	if err != nil || !swapped {
		t.Fatalf("swap = (%v, %v), want (true, nil)", swapped, err)
	}
	if err := <-done; err != nil {
		t.Fatalf("bulk write: %v", err)
	}

	svc.mu.Lock()
	got := slices.Clone(fake.users[seeded.ID].RoleBindings)
	svc.mu.Unlock()
	if !slices.Equal(got, bulk) {
		t.Fatalf("stored bindings = %v, want %v (the bulk write came last)", got, bulk)
	}
}

func TestSwapUserRoleBindings_BulkReplacementWaitsForTheSwap(t *testing.T) {
	swapAgainstBulkWrite(t, func(ctx context.Context, users *QRDBUserStorage, u *iam.User) error {
		_, err := users.UpdateUserFields(ctx, u, iam.UserFieldRoleBindings)
		return err
	})
}

func TestSwapUserRoleBindings_FullUpdateWaitsForTheSwap(t *testing.T) {
	swapAgainstBulkWrite(t, func(ctx context.Context, users *QRDBUserStorage, u *iam.User) error {
		return users.UpdateUser(ctx, u)
	})
}
