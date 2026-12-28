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

package tenantctx

import (
	"context"
	"testing"
)

func TestRoutingTenant_ReadsTheBoundTenant(t *testing.T) {
	ctx := WithRoutingTenant(context.Background(), "acme")
	if got := RoutingTenant(ctx); got != "acme" {
		t.Fatalf("RoutingTenant = %q, want acme", got)
	}
}

func TestRoutingTenant_EmptyWhenUnbound(t *testing.T) {
	if got := RoutingTenant(context.Background()); got != "" {
		t.Fatalf("RoutingTenant of an unbound context = %q, want empty", got)
	}
	// The central key is not the routing key: a request tenant is not
	// reported as a routing tenant.
	if got := RoutingTenant(WithTenant(context.Background(), "acme")); got != "" {
		t.Fatalf("RoutingTenant of a request tenant = %q, want empty", got)
	}
}

func TestRoutingTenant_NeverBindsTheRequestTenant(t *testing.T) {
	ctx := WithRoutingTenant(context.Background(), "acme")
	if tenantID, ok := Lookup(ctx); ok {
		t.Fatalf("Lookup of a routing-only context = (%q, true), want unbound", tenantID)
	}
	if _, err := FromContext(ctx, "test.op"); err == nil {
		t.Fatal("FromContext accepted a routing-only context; it must refuse it")
	}
}
