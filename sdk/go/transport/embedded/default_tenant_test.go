package embedded

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestTransport_DefaultTenantBindsInProcessCalls proves that a transport
// built WithDefaultTenant binds that tenant on every in-process call whose
// context names none, that a tenant the call names itself still wins, and
// that a transport without a default keeps binding the system tenant.
// Not parallel: it swaps an entry of the package-level handler map.
func TestTransport_DefaultTenantBindsInProcessCalls(t *testing.T) {
	const key = "test.TenantProbe/Record"
	var bound string
	var boundOK bool
	unaryHandlers[key] = func(ctx context.Context, _ service.QuicBaaS, _ interface{}) (interface{}, error) {
		bound, boundOK = tenantctx.Lookup(ctx)
		return struct{}{}, nil
	}
	t.Cleanup(func() { delete(unaryHandlers, key) })

	cases := []struct {
		name          string
		defaultTenant string
		ctx           context.Context
		want          string
	}{
		{"default binds acme", "acme", context.Background(), "acme"},
		{"named tenant wins", "acme", transport.ContextWithTenant(context.Background(), "beta"), "beta"},
		{"no default binds system", "", context.Background(), tenantctx.SystemTenantID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var opts []Option
			if tc.defaultTenant != "" {
				opts = append(opts, WithDefaultTenant(tc.defaultTenant))
			}
			tr, err := New(&testutil.MockQuicBaaS{}, opts...)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			bound, boundOK = "", false
			if _, err := tr.Request(tc.ctx, "test.TenantProbe", "Record", struct{}{}); err != nil {
				t.Fatalf("Request: %v", err)
			}
			if !boundOK || bound != tc.want {
				t.Fatalf("bound tenant = %q (set=%v), want %q", bound, boundOK, tc.want)
			}
		})
	}
}
