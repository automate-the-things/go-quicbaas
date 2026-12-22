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

import "context"

// routingTenantKey is the context key of the routing tenant. It is distinct
// from go-qrdb's central key on purpose: see WithRoutingTenant.
type routingTenantKey struct{}

// WithRoutingTenant binds tenantID as the tenant whose store a key-value call
// on ctx is routed to, without binding it as the request's authenticated
// tenant. It is for an in-process subsystem (the agent base) that files a
// record under a tenant it already resolved: FromContext and Lookup do not
// read it, so the binding never widens or narrows what the caller may do; only
// the tenant routing store reads it, and only when no tenant is bound under
// the central key.
func WithRoutingTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, routingTenantKey{}, tenantID)
}

// RoutingTenant returns the tenant bound by WithRoutingTenant, or "" when none
// is.
func RoutingTenant(ctx context.Context) string {
	if tenantID, ok := ctx.Value(routingTenantKey{}).(string); ok {
		return tenantID
	}
	return ""
}
