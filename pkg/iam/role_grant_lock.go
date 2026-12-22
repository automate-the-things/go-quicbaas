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
	"hash/maphash"
	"slices"
	"sync"
)

// The role-grant locks make a grant conditional on the role definition it was
// decided on, not only on the user's stored roles (#2866). A grant holds the
// locks of the roles it binds shared, from the role-ceiling decision until the
// user write commits; a role definition write (CreateRole, UpdateRole,
// DeleteRole) holds its role's lock exclusively. So a role cannot be widened,
// or deleted and recreated under its ID, between the ceiling decision and the
// grant that relies on it.
//
// A lock is keyed by the role ID alone: role storage looks a role up by its
// global ID, so two tenants naming the same ID reach the same record. The
// locks are package-level so every IdentityStore over the same storage in
// this process shares them; a fixed stripe count bounds the memory. Like the
// user role swap (QRDBUserStorage.SwapUserRoles), this serialises writers in
// one process; across processes it needs the conditional write the pinned
// go-qrdb does not offer.
var (
	roleGrantSeed  = maphash.MakeSeed()
	roleGrantLocks [256]sync.RWMutex
)

func roleGrantStripe(roleID string) int {
	return int(maphash.String(roleGrantSeed, roleID) % uint64(len(roleGrantLocks)))
}

// HoldRoleGrants holds the role-grant locks of roleIDs shared and returns the
// function that releases them. A caller that decides the role ceiling and
// then writes a grant of those roles through a store that does not decide it
// inside the write (user create and update naming roles, or an unbounded
// service) holds them from before the decision until the write returns, so
// no role definition named can change in between. The stripes are taken in
// ascending order, each once, so two holders never deadlock. A caller holding
// them must not call a bounded grant (AssignRoleBounded,
// AddUserRoleBindingBounded), which takes them itself.
func HoldRoleGrants(roleIDs []string) (release func()) {
	stripes := make([]int, 0, len(roleIDs))
	for _, id := range roleIDs {
		stripes = append(stripes, roleGrantStripe(id))
	}
	slices.Sort(stripes)
	stripes = slices.Compact(stripes)
	for _, i := range stripes {
		roleGrantLocks[i].RLock()
	}
	return func() {
		for j := len(stripes) - 1; j >= 0; j-- {
			roleGrantLocks[stripes[j]].RUnlock()
		}
	}
}

// lockRoleDefinition holds roleID's role-grant lock exclusively for a role
// definition write and returns the function that releases it.
func lockRoleDefinition(roleID string) (release func()) {
	mu := &roleGrantLocks[roleGrantStripe(roleID)]
	mu.Lock()
	return mu.Unlock
}
