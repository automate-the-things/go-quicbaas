//go:build quicbaas_signal

package signal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// newLimitedTenant provisions a tenant that admits maxAccounts accounts and
// returns the service, its backing store and a context bound to the tenant.
func newLimitedTenant(t *testing.T, tenantID string, maxAccounts int) (*signalService, *serviceTestKVClient, context.Context) {
	t.Helper()
	svc, kv := newEnabledService(t)
	impl, ok := svc.(*signalService)
	if !ok {
		t.Fatalf("expected *signalService, got %T", svc)
	}
	cfg := &SignalTenantConfig{Enabled: true, MaxAccounts: maxAccounts, MaxDevices: 6}
	if err := svc.ProvisionTenant(context.Background(), tenantID, cfg); err != nil {
		t.Fatalf("ProvisionTenant failed: %v", err)
	}
	return impl, kv, tenantCtx(tenantID)
}

// registerNthAccount registers an account with a number derived from n.
func registerNthAccount(ctx context.Context, svc SignalService, n int) (*RegisterResponse, error) {
	return svc.RegisterAccount(ctx, &RegisterRequest{
		Number:     fmt.Sprintf("+1555555%04d", n),
		Password:   "pw",
		DeviceName: "dev",
	})
}

// TestCountAccounts_IndexKeysDoNotCount registers accounts through go-signal's
// own account store, which writes the index keys, so it also fails when a new
// go-signal version adds an index that countAccounts does not pass over.
func TestCountAccounts_IndexKeysDoNotCount(t *testing.T) {
	const registered = 3
	const tenantID = "count-tenant"
	svc, kv, ctx := newLimitedTenant(t, tenantID, 100)

	var last *RegisterResponse
	for n := 1; n <= registered; n++ {
		resp, err := registerNthAccount(ctx, svc, n)
		if err != nil {
			t.Fatalf("RegisterAccount %d failed: %v", n, err)
		}
		last = resp

		got, err := svc.countAccounts(ctx)
		if err != nil {
			t.Fatalf("countAccounts failed: %v", err)
		}
		if got != n {
			t.Fatalf("expected %d accounts after %d registrations, got %d", n, n, got)
		}
	}

	// The count above proves nothing unless the store did write both indexes.
	for _, index := range []string{"by-number/", "by-pni/"} {
		keys := 0
		for k := range kv.data {
			if strings.HasPrefix(k, tenantID+"/signal/accounts/"+index) {
				keys++
			}
		}
		if keys != registered {
			t.Fatalf("expected %d %s index keys in the store, got %d", registered, index, keys)
		}
	}

	if err := svc.DeleteAccount(ctx, last.UUID); err != nil {
		t.Fatalf("DeleteAccount failed: %v", err)
	}
	got, err := svc.countAccounts(ctx)
	if err != nil {
		t.Fatalf("countAccounts failed: %v", err)
	}
	if got != registered-1 {
		t.Fatalf("expected %d accounts after a delete, got %d", registered-1, got)
	}
}

func TestSignalService_RegisterAccount_LimitAdmitsThatManyAccounts(t *testing.T) {
	const limit = 4
	svc, _, ctx := newLimitedTenant(t, "limit-tenant", limit)

	for n := 1; n <= limit; n++ {
		if _, err := registerNthAccount(ctx, svc, n); err != nil {
			t.Fatalf("account %d of %d refused: %v", n, limit, err)
		}
	}

	_, err := registerNthAccount(ctx, svc, limit+1)
	var exceeded *AccountQuotaExceededError
	if !errors.As(err, &exceeded) {
		t.Fatalf("expected AccountQuotaExceededError past the limit, got %T: %v", err, err)
	}
	if exceeded.MaxAccounts != limit {
		t.Fatalf("expected MaxAccounts %d in the error, got %d", limit, exceeded.MaxAccounts)
	}
}
