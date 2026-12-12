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
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// interleavingBindingSwapStorage runs a competing role-binding change
// between the caller's read and its first swap, which is exactly the window
// in which a read-modify-write of the whole list loses the other writer's
// change.
type interleavingBindingSwapStorage struct {
	*MemoryStorage
	// between, when set, runs once, just before the first swap goes through.
	between func()
	once    sync.Once
	swaps   atomic.Int32
}

func (s *interleavingBindingSwapStorage) SwapUserRoleBindings(ctx context.Context, tenantID string, userID uint64, prev, next []qrdbsdk.RoleBinding) (bool, error) {
	s.swaps.Add(1)
	if s.between != nil {
		s.once.Do(s.between)
	}
	return s.MemoryStorage.SwapUserRoleBindings(ctx, tenantID, userID, prev, next)
}

// alwaysLosingBindingSwapStorage reports every swap as lost, as if another
// writer changed the bindings each time.
type alwaysLosingBindingSwapStorage struct {
	*MemoryStorage
	swaps atomic.Int32
}

func (s *alwaysLosingBindingSwapStorage) SwapUserRoleBindings(context.Context, string, uint64, []qrdbsdk.RoleBinding, []qrdbsdk.RoleBinding) (bool, error) {
	s.swaps.Add(1)
	return false, nil
}

// newBindingRaceFixture creates roles A and B in cascadeTenant and returns
// them with a store over users (which wraps mem) and RoleStorage mem.
func newBindingRaceFixture(t *testing.T, mem *MemoryStorage, users UserStorage) (*IdentityStore, *Role, *Role) {
	t.Helper()
	store := NewIdentityStore(IdentityStoreOptions{UserStorage: users, RoleStorage: mem})
	ctx := context.Background()
	a, err := store.CreateRole(ctx, cascadeTenant, CreateRoleOptions{Name: "Binding Role A"})
	if err != nil {
		t.Fatalf("CreateRole A: %v", err)
	}
	b, err := store.CreateRole(ctx, cascadeTenant, CreateRoleOptions{Name: "Binding Role B"})
	if err != nil {
		t.Fatalf("CreateRole B: %v", err)
	}
	return store, a, b
}

func createBindingRaceUser(t *testing.T, mem *MemoryStorage, i int, bindings ...qrdbsdk.RoleBinding) uint64 {
	t.Helper()
	u := &User{
		TenantID:     cascadeTenant,
		Email:        fmt.Sprintf("bindrace%d@example.com", i),
		Username:     fmt.Sprintf("bindrace%d", i),
		RoleBindings: bindings,
	}
	if err := mem.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("CreateUser %d: %v", i, err)
	}
	return u.ID
}

func storedBindings(t *testing.T, mem *MemoryStorage, userID uint64) []qrdbsdk.RoleBinding {
	t.Helper()
	u, err := mem.GetUser(context.Background(), cascadeTenant, userID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	return u.RoleBindings
}

func bindsRole(bindings []qrdbsdk.RoleBinding, roleID string) bool {
	return slices.ContainsFunc(bindings, func(b qrdbsdk.RoleBinding) bool { return b.RoleID == roleID })
}

func bindingTo(roleID string) qrdbsdk.RoleBinding {
	return qrdbsdk.RoleBinding{RoleID: roleID, TenantID: cascadeTenant}
}

// A remove whose read is overtaken by an add must not write back the
// bindings it read: the removed binding stays gone and the added one stays.
func TestRoleBindingRace_RemoveOvertakenByAddKeepsBoth(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStorage()
	users := &interleavingBindingSwapStorage{MemoryStorage: mem}
	store, a, b := newBindingRaceFixture(t, mem, users)
	uid := createBindingRaceUser(t, mem, 0, bindingTo(a.ID))

	other := NewIdentityStore(IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	users.between = func() {
		if err := other.AddUserRoleBinding(ctx, cascadeTenant, uid, bindingTo(b.ID)); err != nil {
			t.Errorf("interleaved AddUserRoleBinding: %v", err)
		}
	}
	if err := store.RemoveUserRoleBinding(ctx, cascadeTenant, uid, bindingTo(a.ID)); err != nil {
		t.Fatalf("RemoveUserRoleBinding: %v", err)
	}

	got := storedBindings(t, mem, uid)
	if bindsRole(got, a.ID) || !bindsRole(got, b.ID) {
		t.Fatalf("bindings = %v, want %s removed and %s kept", got, a.ID, b.ID)
	}
	if n := users.swaps.Load(); n != 2 {
		t.Fatalf("swaps = %d, want 2 (one lost, one retried on the fresh read)", n)
	}
}

// An add whose read is overtaken by the same add reports the binding as
// already bound and leaves exactly one binding.
func TestRoleBindingRace_AddOvertakenBySameAddIsAlreadyBound(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStorage()
	users := &interleavingBindingSwapStorage{MemoryStorage: mem}
	store, _, b := newBindingRaceFixture(t, mem, users)
	uid := createBindingRaceUser(t, mem, 0)

	other := NewIdentityStore(IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	users.between = func() {
		if err := other.AddUserRoleBinding(ctx, cascadeTenant, uid, bindingTo(b.ID)); err != nil {
			t.Errorf("interleaved AddUserRoleBinding: %v", err)
		}
	}
	if err := store.AddUserRoleBinding(ctx, cascadeTenant, uid, bindingTo(b.ID)); !errors.Is(err, ErrRoleBindingAlreadyBound) {
		t.Fatalf("AddUserRoleBinding err = %v, want ErrRoleBindingAlreadyBound", err)
	}
	if got := storedBindings(t, mem, uid); !slices.Equal(got, []qrdbsdk.RoleBinding{bindingTo(b.ID)}) {
		t.Fatalf("bindings = %v, want exactly [%s]", got, b.ID)
	}
}

// A swap that keeps losing ends in an error after the bounded attempts and
// writes nothing.
func TestSwapUserRoleBindings_ContendedSwapGivesUp(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStorage()
	users := &alwaysLosingBindingSwapStorage{MemoryStorage: mem}
	store, a, b := newBindingRaceFixture(t, mem, users)
	uid := createBindingRaceUser(t, mem, 0, bindingTo(a.ID))

	if err := store.AddUserRoleBinding(ctx, cascadeTenant, uid, bindingTo(b.ID)); err == nil {
		t.Fatal("AddUserRoleBinding succeeded although every swap was lost")
	}
	if n := users.swaps.Load(); n != roleSwapAttempts {
		t.Fatalf("swaps = %d, want %d", n, roleSwapAttempts)
	}
	if got := storedBindings(t, mem, uid); !slices.Equal(got, []qrdbsdk.RoleBinding{bindingTo(a.ID)}) {
		t.Fatalf("bindings = %v, want unchanged [%s]", got, a.ID)
	}
}

// Many concurrent remove-A / add-B pairs: every user ends without A and with
// B, whichever order the writes land in.
func TestConcurrentRoleBindingRemoveAndAdd_MemoryStorage(t *testing.T) {
	const rounds = 200
	ctx := context.Background()
	mem := NewMemoryStorage()
	store, a, b := newBindingRaceFixture(t, mem, mem)

	for i := range rounds {
		uid := createBindingRaceUser(t, mem, i, bindingTo(a.ID))
		var wg sync.WaitGroup
		var removeErr, addErr error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			removeErr = store.RemoveUserRoleBinding(ctx, cascadeTenant, uid, bindingTo(a.ID))
		}()
		go func() {
			defer wg.Done()
			<-start
			addErr = store.AddUserRoleBinding(ctx, cascadeTenant, uid, bindingTo(b.ID))
		}()
		close(start)
		wg.Wait()
		if removeErr != nil || addErr != nil {
			t.Fatalf("round %d: remove err = %v, add err = %v", i, removeErr, addErr)
		}
		got := storedBindings(t, mem, uid)
		if bindsRole(got, a.ID) || !bindsRole(got, b.ID) {
			t.Fatalf("round %d: bindings = %v, want %s removed and %s added", i, got, a.ID, b.ID)
		}
	}
}

// A stored binding with a blank tenant is bound in its user's tenant: adding
// the same role there is already bound, and removing it succeeds.
func TestRoleBinding_BlankStoredTenantMatches(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStorage()
	store, a, _ := newBindingRaceFixture(t, mem, mem)
	uid := createBindingRaceUser(t, mem, 0, qrdbsdk.RoleBinding{RoleID: a.ID})

	if err := store.AddUserRoleBinding(ctx, cascadeTenant, uid, bindingTo(a.ID)); !errors.Is(err, ErrRoleBindingAlreadyBound) {
		t.Fatalf("AddUserRoleBinding err = %v, want ErrRoleBindingAlreadyBound", err)
	}
	if err := store.RemoveUserRoleBinding(ctx, cascadeTenant, uid, bindingTo(a.ID)); err != nil {
		t.Fatalf("RemoveUserRoleBinding: %v", err)
	}
	if got := storedBindings(t, mem, uid); len(got) != 0 {
		t.Fatalf("bindings = %v, want none", got)
	}
}
