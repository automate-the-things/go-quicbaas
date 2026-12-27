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
	"fmt"
	"sync"
	"testing"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

const userLimitTestTenant = "limited"

// userLimitFixture is one tenant with a user limit, and the identity store
// that creates its users.
type userLimitFixture struct {
	tenants *DefaultTenantManager
	users   *MemoryStorage
	store   *IdentityStore
}

func newUserLimitFixture(t *testing.T, maxUsers int) *userLimitFixture {
	t.Helper()
	storage := NewMemoryStorage()
	tenants := NewDefaultTenantManager(storage)
	tenants.SetUserStorage(storage)
	if _, err := tenants.CreateTenant(context.Background(), CreateTenantOptions{
		ID:       userLimitTestTenant,
		Name:     "Limited",
		Settings: &TenantSettings{MaxUsers: maxUsers},
	}); err != nil {
		t.Fatal(err)
	}
	return &userLimitFixture{
		tenants: tenants,
		users:   storage,
		store: NewIdentityStore(IdentityStoreOptions{
			UserStorage: storage,
			RoleStorage: storage,
			Tenants:     tenants,
		}),
	}
}

func (f *userLimitFixture) create(ctx context.Context, n int) error {
	_, err := f.store.CreateUser(ctx, userLimitTestTenant, CreateUserOptions{
		Email:    fmt.Sprintf("user%d@example.com", n),
		Username: fmt.Sprintf("user%d", n),
	})
	return err
}

func (f *userLimitFixture) count(t *testing.T) int {
	t.Helper()
	users, err := f.users.ListUsers(context.Background(), userLimitTestTenant, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return len(users)
}

// wantUserQuotaExceeded fails unless err is the quota error of the other
// limits, naming the user limit and the users the tenant holds.
func wantUserQuotaExceeded(t *testing.T, err error, limit, current int64) {
	t.Helper()
	var exceeded *QuotaExceededError
	if !errors.As(err, &exceeded) {
		t.Fatalf("err = %v, want a QuotaExceededError", err)
	}
	if exceeded.Resource != QuotaResourceUsers || exceeded.Limit != limit || exceeded.Current != current {
		t.Fatalf("quota error = %+v, want users limit %d current %d", exceeded, limit, current)
	}
	var qe *dberrors.QBError
	if !errors.As(err, &qe) || qe.Code != dberrors.ErrResourceExhausted {
		t.Fatalf("err = %v, want code ErrResourceExhausted", err)
	}
}

// TestUserLimit_EveryCreatePath fills a tenant to its limit on each path that
// makes a user record, and expects the next one to be refused.
func TestUserLimit_EveryCreatePath(t *testing.T) {
	t.Parallel()
	const limit = 2

	paths := map[string]func(t *testing.T, f *userLimitFixture) func(n int) error{
		"create": func(_ *testing.T, f *userLimitFixture) func(int) error {
			return func(n int) error { return f.create(context.Background(), n) }
		},
		"invite": func(_ *testing.T, f *userLimitFixture) func(int) error {
			invites := newFakeInviteStore()
			return func(n int) error {
				_, _, _, err := f.store.CreateInvitedUser(context.Background(), userLimitTestTenant, CreateUserOptions{
					Email:    fmt.Sprintf("invited%d@example.com", n),
					Username: fmt.Sprintf("invited%d", n),
				}, invites, time.Hour)
				return err
			}
		},
		"first federated sign-in": func(t *testing.T, f *userLimitFixture) func(int) error {
			manager, providers, _, _, _, _ := setupTestFederationManager(t)
			manager.identityStore = f.store
			provider := createTestProvider(userLimitTestTenant, "okta")
			provider.ApplyDefaults()
			provider.ID = "provider-limit"
			provider.AutoProvision = true
			provider.AllowLinking = false
			provider = persistTestProvider(t, providers, provider)
			return func(n int) error {
				_, err := manager.processAuthentication(context.Background(), provider, map[string]interface{}{
					"sub":            fmt.Sprintf("subject-%d", n),
					"email":          fmt.Sprintf("federated%d@example.com", n),
					"email_verified": true,
					"name":           "Federated User",
				}, &FederationCallbackState{Nonce: "n", ProviderID: provider.ID, TenantID: userLimitTestTenant})
				return err
			}
		},
		"fleet node certificate": func(t *testing.T, f *userLimitFixture) func(int) error {
			return func(n int) error {
				_, err := f.store.EnrollFleetNodeCertIdentity(context.Background(), userLimitTestTenant, FleetNodeCertIdentityOptions{
					Certificate: workloadTestSVID(t, fmt.Sprintf("node-%d", n)),
					Permissions: FleetRuntimeGrant(),
				})
				return err
			}
		},
		"workload principal": func(t *testing.T, f *userLimitFixture) func(int) error {
			if err := f.users.CreateRole(context.Background(), &Role{ID: "role-viewer", TenantID: userLimitTestTenant, Name: "viewer"}); err != nil {
				t.Fatal(err)
			}
			binder := &WorkloadRoleBinder{Store: f.store}
			return func(n int) error {
				principal := fmt.Sprintf("spiffe://example.org/tenant/limited/svc/web%d", n)
				return binder.AssignRole(context.Background(), userLimitTestTenant, principal, "viewer", workloadTestSVID(t, principal))
			}
		},
	}
	for name, path := range paths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newUserLimitFixture(t, limit)
			create := path(t, f)
			for n := range limit {
				if err := create(n); err != nil {
					t.Fatalf("user %d of %d: %v", n+1, limit, err)
				}
			}
			wantUserQuotaExceeded(t, create(limit), limit, limit)
			if got := f.count(t); got != limit {
				t.Fatalf("tenant holds %d users, want %d", got, limit)
			}
		})
	}
}

// TestUserLimit_ConcurrentCreates: creates that run together stop at the
// limit as creates one after another do.
func TestUserLimit_ConcurrentCreates(t *testing.T) {
	t.Parallel()
	const limit, attempts = 3, 24
	f := newUserLimitFixture(t, limit)

	start := make(chan struct{})
	errs := make([]error, attempts)
	var wg sync.WaitGroup
	for n := range attempts {
		wg.Go(func() {
			<-start
			errs[n] = f.create(context.Background(), n)
		})
	}
	close(start)
	wg.Wait()

	created := 0
	for _, err := range errs {
		if err == nil {
			created++
			continue
		}
		wantUserQuotaExceeded(t, err, limit, limit)
	}
	if got := f.count(t); created != limit || got != limit {
		t.Fatalf("%d creates succeeded and the tenant holds %d users, want %d", created, got, limit)
	}
}

// TestUserLimit_ZeroIsNoLimit: a tenant with no limit set takes any number.
func TestUserLimit_ZeroIsNoLimit(t *testing.T) {
	t.Parallel()
	f := newUserLimitFixture(t, 0)
	for n := range 5 {
		if err := f.create(context.Background(), n); err != nil {
			t.Fatal(err)
		}
	}
}

// TestUserLimit_LoweredBelowTheCount: a limit below the present count keeps
// every user and refuses a new one until enough are gone.
func TestUserLimit_LoweredBelowTheCount(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newUserLimitFixture(t, 0)
	for n := range 4 {
		if err := f.create(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.tenants.UpdateTenant(ctx, userLimitTestTenant, UpdateTenantOptions{
		Settings: &TenantSettings{MaxUsers: 2},
	}); err != nil {
		t.Fatal(err)
	}
	wantUserQuotaExceeded(t, f.create(ctx, 4), 2, 4)
	if got := f.count(t); got != 4 {
		t.Fatalf("tenant holds %d users after the limit was lowered, want 4", got)
	}

	users, err := f.users.ListUsers(ctx, userLimitTestTenant, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users[:3] {
		if err := f.users.DeleteUser(ctx, userLimitTestTenant, u.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.create(ctx, 5); err != nil {
		t.Fatalf("create below the limit again: %v", err)
	}
}

// TestUserLimit_KnownPrincipalAtTheLimit: a machine principal that already
// has its record is served at the limit; it takes no new place.
func TestUserLimit_KnownPrincipalAtTheLimit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newUserLimitFixture(t, 1)
	opts := FleetNodeCertIdentityOptions{
		Certificate: workloadTestSVID(t, "node-1"),
		Permissions: FleetRuntimeGrant(),
	}
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for n := range errs {
		wg.Go(func() {
			_, errs[n] = f.store.EnrollFleetNodeCertIdentity(ctx, userLimitTestTenant, opts)
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("enrolling one daemon more than once at the limit: %v", err)
		}
	}
	if got := f.count(t); got != 1 {
		t.Fatalf("tenant holds %d users, want 1", got)
	}
}

// TestCheckQuota_UserLimitWithoutAUserStore: a limit that cannot be counted
// refuses the create instead of admitting it.
func TestCheckQuota_UserLimitWithoutAUserStore(t *testing.T) {
	t.Parallel()
	f := newUserLimitFixture(t, 1)
	f.tenants.SetUserStorage(nil)
	err := f.tenants.CheckQuota(context.Background(), userLimitTestTenant, QuotaResourceUsers)
	var qe *dberrors.QBError
	if !errors.As(err, &qe) || qe.Code != dberrors.ErrConfiguration {
		t.Fatalf("err = %v, want code ErrConfiguration", err)
	}
}
