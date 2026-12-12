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
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

// interleavingSwapStorage runs a competing role-list change between the
// caller's read and its first swap, which is exactly the window in which a
// read-modify-write of the whole list loses the other writer's change.
type interleavingSwapStorage struct {
	*MemoryStorage
	// between, when set, runs once, just before the first swap goes through.
	between func()
	once    sync.Once
	swaps   atomic.Int32
}

func (s *interleavingSwapStorage) SwapUserRoles(ctx context.Context, tenantID string, userID uint64, prev, next []string) (bool, error) {
	s.swaps.Add(1)
	if s.between != nil {
		s.once.Do(s.between)
	}
	return s.MemoryStorage.SwapUserRoles(ctx, tenantID, userID, prev, next)
}

// alwaysLosingSwapStorage reports every swap as lost, as if another writer
// changed the list each time.
type alwaysLosingSwapStorage struct {
	*MemoryStorage
	swaps atomic.Int32
}

func (s *alwaysLosingSwapStorage) SwapUserRoles(context.Context, string, uint64, []string, []string) (bool, error) {
	s.swaps.Add(1)
	return false, nil
}

// newRoleRaceFixture creates roles A and B in mem and returns them with a
// store over users (which wraps mem) and RoleStorage mem.
func newRoleRaceFixture(t *testing.T, mem *MemoryStorage, users UserStorage) (*IdentityStore, *Role, *Role) {
	t.Helper()
	store := NewIdentityStore(IdentityStoreOptions{UserStorage: users, RoleStorage: mem})
	ctx := context.Background()
	a, err := store.CreateRole(ctx, cascadeTenant, CreateRoleOptions{Name: "Role A"})
	if err != nil {
		t.Fatalf("CreateRole A: %v", err)
	}
	b, err := store.CreateRole(ctx, cascadeTenant, CreateRoleOptions{Name: "Role B"})
	if err != nil {
		t.Fatalf("CreateRole B: %v", err)
	}
	return store, a, b
}

func createRaceUser(t *testing.T, mem *MemoryStorage, i int, roles ...string) uint64 {
	t.Helper()
	u := &User{
		TenantID: cascadeTenant,
		Email:    fmt.Sprintf("race%d@example.com", i),
		Username: fmt.Sprintf("race%d", i),
		Roles:    roles,
	}
	if err := mem.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("CreateUser %d: %v", i, err)
	}
	return u.ID
}

func storedRoles(t *testing.T, mem *MemoryStorage, userID uint64) []string {
	t.Helper()
	u, err := mem.GetUser(context.Background(), cascadeTenant, userID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	return u.Roles
}

// A revoke whose read is overtaken by an assign must not write back the list
// it read: the revoked role stays gone and the assigned role stays.
func TestRoleRace_RevokeOvertakenByAssignKeepsBoth(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStorage()
	users := &interleavingSwapStorage{MemoryStorage: mem}
	store, a, b := newRoleRaceFixture(t, mem, users)
	uid := createRaceUser(t, mem, 0, a.ID)

	other := NewIdentityStore(IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	users.between = func() {
		if err := other.AssignRole(ctx, cascadeTenant, uid, b.ID); err != nil {
			t.Errorf("interleaved AssignRole: %v", err)
		}
	}
	if err := store.RevokeRole(ctx, cascadeTenant, uid, a.ID); err != nil {
		t.Fatalf("RevokeRole: %v", err)
	}

	got := storedRoles(t, mem, uid)
	if slices.Contains(got, a.ID) || !slices.Contains(got, b.ID) {
		t.Fatalf("roles = %v, want %s revoked and %s kept", got, a.ID, b.ID)
	}
	if n := users.swaps.Load(); n != 2 {
		t.Fatalf("swaps = %d, want 2 (one lost, one retried on the fresh read)", n)
	}
}

// An assign whose read is overtaken by a revoke must not resurrect the
// revoked role.
func TestRoleRace_AssignOvertakenByRevokeDoesNotResurrect(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStorage()
	users := &interleavingSwapStorage{MemoryStorage: mem}
	store, a, b := newRoleRaceFixture(t, mem, users)
	uid := createRaceUser(t, mem, 0, a.ID)

	other := NewIdentityStore(IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	users.between = func() {
		if err := other.RevokeRole(ctx, cascadeTenant, uid, a.ID); err != nil {
			t.Errorf("interleaved RevokeRole: %v", err)
		}
	}
	if err := store.AssignRole(ctx, cascadeTenant, uid, b.ID); err != nil {
		t.Fatalf("AssignRole: %v", err)
	}

	got := storedRoles(t, mem, uid)
	if slices.Contains(got, a.ID) || !slices.Contains(got, b.ID) {
		t.Fatalf("roles = %v, want %s revoked and %s assigned", got, a.ID, b.ID)
	}
}

// ErrRoleAlreadyAssigned is decided on the fresh read: an assign overtaken by
// the same assign reports the conflict instead of writing a duplicate.
func TestRoleRace_AssignOvertakenBySameAssignIsAlreadyAssigned(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStorage()
	users := &interleavingSwapStorage{MemoryStorage: mem}
	store, _, b := newRoleRaceFixture(t, mem, users)
	uid := createRaceUser(t, mem, 0)

	other := NewIdentityStore(IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	users.between = func() {
		if err := other.AssignRole(ctx, cascadeTenant, uid, b.ID); err != nil {
			t.Errorf("interleaved AssignRole: %v", err)
		}
	}
	if err := store.AssignRole(ctx, cascadeTenant, uid, b.ID); err != ErrRoleAlreadyAssigned {
		t.Fatalf("AssignRole err = %v, want ErrRoleAlreadyAssigned", err)
	}
	if got := storedRoles(t, mem, uid); !slices.Equal(got, []string{b.ID}) {
		t.Fatalf("roles = %v, want exactly [%s]", got, b.ID)
	}
}

// A swap that keeps losing ends in an error after the bounded attempts and
// writes nothing.
func TestSwapUserRoles_ContendedSwapGivesUp(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStorage()
	users := &alwaysLosingSwapStorage{MemoryStorage: mem}
	store, a, b := newRoleRaceFixture(t, mem, users)
	uid := createRaceUser(t, mem, 0, a.ID)

	if err := store.AssignRole(ctx, cascadeTenant, uid, b.ID); err == nil {
		t.Fatal("AssignRole succeeded although every swap was lost")
	}
	if n := users.swaps.Load(); n != roleSwapAttempts {
		t.Fatalf("swaps = %d, want %d", n, roleSwapAttempts)
	}
	if got := storedRoles(t, mem, uid); !slices.Equal(got, []string{a.ID}) {
		t.Fatalf("roles = %v, want unchanged [%s]", got, a.ID)
	}
}

// Many concurrent revoke-A / assign-B pairs: every user ends without A and
// with B, whichever order the writes land in.
func TestConcurrentRoleRevokeAndAssign_MemoryStorage(t *testing.T) {
	const rounds = 200
	ctx := context.Background()
	mem := NewMemoryStorage()
	store, a, b := newRoleRaceFixture(t, mem, mem)

	for i := range rounds {
		uid := createRaceUser(t, mem, i, a.ID)
		var wg sync.WaitGroup
		var revokeErr, assignErr error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			revokeErr = store.RevokeRole(ctx, cascadeTenant, uid, a.ID)
		}()
		go func() {
			defer wg.Done()
			<-start
			assignErr = store.AssignRole(ctx, cascadeTenant, uid, b.ID)
		}()
		close(start)
		wg.Wait()
		if revokeErr != nil || assignErr != nil {
			t.Fatalf("round %d: revoke err = %v, assign err = %v", i, revokeErr, assignErr)
		}
		got := storedRoles(t, mem, uid)
		if slices.Contains(got, a.ID) || !slices.Contains(got, b.ID) {
			t.Fatalf("round %d: roles = %v, want %s revoked and %s assigned", i, got, a.ID, b.ID)
		}
	}
}
