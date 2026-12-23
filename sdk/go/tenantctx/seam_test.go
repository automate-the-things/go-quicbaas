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

package tenantctx_test

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	pkgtenantctx "github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// Issue #2987: WithTenant alone sets the tenant the pkg/iam tenant check
// reads. The check acts for the bound tenant and refuses another one.
func TestWithTenantAloneReachesIAMTenantCheck(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	got, err := iam.ResolveRequestTenant(ctx, "")
	if err != nil || got != "acme" {
		t.Fatalf("ResolveRequestTenant(unnamed) = %q, %v; want acme, nil", got, err)
	}
	got, err = iam.ResolveRequestTenant(ctx, "acme")
	if err != nil || got != "acme" {
		t.Fatalf("ResolveRequestTenant(acme) = %q, %v; want acme, nil", got, err)
	}

	_, err = iam.ResolveRequestTenant(ctx, "globex")
	var mismatch *iam.TenantScopeMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("ResolveRequestTenant(globex) err = %v; want TenantScopeMismatchError", err)
	}
	if mismatch.CallerTenant != "acme" || mismatch.RequestedTenant != "globex" {
		t.Fatalf("mismatch = %+v; want caller acme, requested globex", mismatch)
	}
}

// Issue #2987: WithTenant alone scopes a go-qrdb PEP check: it writes the key
// qrdbsdk.ContextWithTenant writes, so the host needs no second setter.
func TestWithTenantAloneScopesQRDBPEP(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	got, ok := qrdbsdk.TenantFromContext(ctx)
	if !ok || got != "acme" {
		t.Fatalf("qrdbsdk.TenantFromContext = %q, %v; want acme, true", got, ok)
	}

	// And the reverse: a go-qrdb binding is the tenant the SDK reads.
	got, err := tenantctx.FromContext(qrdbsdk.ContextWithTenant(context.Background(), "globex"), "op")
	if err != nil || got != "globex" {
		t.Fatalf("FromContext(qrdb binding) = %q, %v; want globex, nil", got, err)
	}
}

// An empty tenant binds nothing: the IAM check and the go-qrdb key both see no
// tenant, and the IAM check refuses rather than reading the system tenant.
func TestWithTenantEmptyBindsNothing(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "")

	if got, ok := qrdbsdk.TenantFromContext(ctx); ok && got != "" {
		t.Fatalf("qrdbsdk.TenantFromContext = %q, true; want no tenant", got)
	}
	_, err := iam.ResolveRequestTenant(ctx, "")
	var missing *pkgtenantctx.MissingTenantError
	if !errors.As(err, &missing) {
		t.Fatalf("ResolveRequestTenant err = %v; want MissingTenantError", err)
	}
}

// transport.ContextWithTenant is request metadata for a call through a
// transport, not the server's binding: alone it does not reach an in-process
// IAM check (refused, never read as the system tenant), and it never
// overwrites a tenant already bound under go-qrdb's key.
func TestTransportTenantIsNotTheServerBinding(t *testing.T) {
	named := transport.ContextWithTenant(context.Background(), "acme")
	_, err := iam.ResolveRequestTenant(named, "")
	var missing *pkgtenantctx.MissingTenantError
	if !errors.As(err, &missing) {
		t.Fatalf("ResolveRequestTenant(transport tenant only) err = %v; want MissingTenantError", err)
	}

	bound := transport.ContextWithTenant(tenantctx.WithTenant(context.Background(), "acme"), "globex")
	got, err := tenantctx.FromContext(bound, "op")
	if err != nil || got != "acme" {
		t.Fatalf("FromContext = %q, %v; want the bound acme, nil", got, err)
	}
}
