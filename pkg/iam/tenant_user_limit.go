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
	"errors"
	"hash/maphash"
	"strings"
	"sync"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// userLimitCountPage is the page size used to count the users of a tenant
// that is at its limit.
const userLimitCountPage = 500

// checkUserLimit refuses a user create in a tenant that already holds
// Settings.MaxUsers users. Every user record counts, whatever its lifecycle
// and whether it is a person or a machine principal. Zero means no limit. A
// limit set below the present count refuses new users and removes none.
//
// The user store is asked for the users themselves: no usage counter is kept
// for them. A tenant below its limit costs one page of one record.
func (m *DefaultTenantManager) checkUserLimit(ctx context.Context, tenantID string) error {
	tenant, err := m.storage.GetTenant(ctx, tenantID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil
		}
		return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CheckQuota", "failed to get tenant")
	}
	limit := tenant.Settings.MaxUsers
	if limit <= 0 {
		return nil
	}
	if m.userStorage == nil {
		return &dberrors.QBError{
			Code: dberrors.ErrConfiguration,
			Op:   "iam.CheckQuota",
			Err:  &IAMMessageError{Message: "the tenant has a user limit and no user store is configured to count its users"},
		}
	}

	last, err := m.userStorage.ListUsers(ctx, tenantID, ListOptions{Limit: 1, Offset: limit - 1})
	if err != nil {
		return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CheckQuota", "failed to count users")
	}
	if len(last) == 0 {
		return nil
	}

	current := 0
	for {
		page, err := m.userStorage.ListUsers(ctx, tenantID, ListOptions{Limit: userLimitCountPage, Offset: current})
		if err != nil {
			return dberrors.Wrapf(err, dberrors.ErrStorage, "iam.CheckQuota", "failed to count users")
		}
		current += len(page)
		if len(page) < userLimitCountPage {
			break
		}
	}
	return NewQuotaExceededError(tenantID, QuotaResourceUsers, int64(limit), int64(current))
}

// userCreateLocks serialises the user creates of a tenant from the limit
// check to the write, so two creates in this process cannot both take the
// last place. Across server processes the store needs a create that is
// conditional on the count, which the pinned go-qrdb does not offer. The
// locks are package-level so two identity stores over one user store share
// them; a fixed stripe count keeps the memory bounded.
var (
	userCreateSeed  = maphash.MakeSeed()
	userCreateLocks [64]sync.Mutex
)

func userCreateLock(tenantID string) *sync.Mutex {
	return &userCreateLocks[maphash.String(userCreateSeed, strings.ToLower(tenantID))%uint64(len(userCreateLocks))]
}

// createMachineUser writes the record of a certificate-bound principal under
// the same limit as every other user. A principal whose record already
// exists takes no new place: it gets the already-exists error, not the quota
// error, so a caller that lost a race converges onto the record.
func (s *IdentityStore) createMachineUser(ctx context.Context, user *User) error {
	mu := userCreateLock(user.TenantID)
	mu.Lock()
	defer mu.Unlock()

	if s.tenants != nil {
		if err := s.tenants.CheckQuota(ctx, user.TenantID, QuotaResourceUsers); err != nil {
			var exceeded *QuotaExceededError
			if !errors.As(err, &exceeded) {
				return err
			}
			existing, getErr := s.userStorage.GetUserByUsername(ctx, user.TenantID, user.Username)
			if getErr == nil && existing != nil {
				return ErrUserAlreadyExists
			}
			return err
		}
	}
	return s.userStorage.CreateUser(ctx, user)
}
