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

package embedded

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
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

// identityCtx returns a context carrying an authenticated identity for tenant.
func identityCtx(tenant string) context.Context {
	return qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "u", TenantID: tenant})
}

// probeTenantHandlers installs a unary and a stream probe that record the
// tenant each call is bound to and whether it ran.
func probeTenantHandlers(t *testing.T) (bound *string, ran *bool) {
	t.Helper()
	const svc = "test.TenantProbe/Record"
	var b string
	var r bool
	unaryHandlers[svc] = func(ctx context.Context, _ service.QuicBaaS, _ interface{}) (interface{}, error) {
		r = true
		b, _ = tenantctx.Lookup(ctx)
		return struct{}{}, nil
	}
	streamHandlers[svc] = func(ctx context.Context, _ service.QuicBaaS, _ interface{}, _ *stream) error {
		r = true
		return nil
	}
	t.Cleanup(func() {
		delete(unaryHandlers, svc)
		delete(streamHandlers, svc)
	})
	return &b, &r
}

func newTenantProbeTransport(t *testing.T, defaultTenant string) *Transport {
	t.Helper()
	tr, err := New(&testutil.MockQuicBaaS{}, WithDefaultTenant(defaultTenant))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return tr
}

// TestTransport_IdentityTenantWinsOverDefault pins that an identity-only call
// acts for the identity's tenant, not the transport's default.
func TestTransport_IdentityTenantWinsOverDefault(t *testing.T) {
	bound, _ := probeTenantHandlers(t)
	tr := newTenantProbeTransport(t, "acme")
	if _, err := tr.Request(identityCtx("beta"), "test.TenantProbe", "Record", struct{}{}); err != nil {
		t.Fatalf("Request: %v", err)
	}
	if *bound != "beta" {
		t.Fatalf("bound tenant = %q, want beta", *bound)
	}
}

// TestTransport_ConflictingTenantSourcesRefused pins that an identity for one
// tenant and SDK metadata naming another are refused on unary and stream
// calls before any handler runs.
func TestTransport_ConflictingTenantSourcesRefused(t *testing.T) {
	_, ran := probeTenantHandlers(t)
	tr := newTenantProbeTransport(t, "")
	ctx := transport.ContextWithTenant(identityCtx("beta"), "acme")

	if _, err := tr.Request(ctx, "test.TenantProbe", "Record", struct{}{}); err == nil {
		t.Fatal("unary call with conflicting tenants succeeded")
	}
	if _, err := tr.RequestStream(ctx, "test.TenantProbe", "Record", struct{}{}); err == nil {
		t.Fatal("stream call with conflicting tenants succeeded")
	}
	if *ran {
		t.Fatal("a handler ran for a refused call")
	}
}

// TestTransport_TenantlessIdentityRefused pins that an authenticated identity
// with no tenant is refused even when the transport has a default tenant.
func TestTransport_TenantlessIdentityRefused(t *testing.T) {
	_, ran := probeTenantHandlers(t)
	tr := newTenantProbeTransport(t, "acme")
	ctx := identityCtx("")

	if _, err := tr.Request(ctx, "test.TenantProbe", "Record", struct{}{}); err == nil {
		t.Fatal("unary call with a tenantless identity succeeded")
	}
	if _, err := tr.RequestStream(ctx, "test.TenantProbe", "Record", struct{}{}); err == nil {
		t.Fatal("stream call with a tenantless identity succeeded")
	}
	if *ran {
		t.Fatal("a handler ran for a refused call")
	}
}
