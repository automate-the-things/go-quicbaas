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

package quicbaas

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// tenantTransport binds the client's WithTenant tenant onto the context of
// every call it forwards, so the wire transports carry it as the named tenant
// (X-Tenant-ID on REST and QUIC, x-tenant-id metadata on gRPC and Unix). A
// tenant the caller already bound with transport.ContextWithTenant wins. The
// server decides whether the named tenant may be used; naming one grants
// nothing.
type tenantTransport struct {
	Transport
	tenantID string
}

// withNamedTenant wraps t so its calls name tenantID; an empty tenantID
// returns t unchanged.
func withNamedTenant(t Transport, tenantID string) Transport {
	if tenantID == "" || t == nil {
		return t
	}
	return &tenantTransport{Transport: t, tenantID: tenantID}
}

// namedTenantTransport is the client's transport wrapped to name the
// WithTenant tenant, or the bare transport when no tenant is set.
func (c *client) namedTenantTransport() Transport {
	// The embedded transport resolves its own tenant: a go-qrdb binding or
	// authenticated identity on the call first, then its WithTenant default.
	if c.opts == nil || c.opts.transportType == TransportEmbedded {
		return c.transport
	}
	return withNamedTenant(c.transport, c.opts.tenantID)
}

func (t *tenantTransport) bind(ctx context.Context) context.Context {
	if transport.TenantFromContext(ctx) != "" {
		return ctx
	}
	return transport.ContextWithTenant(ctx, t.tenantID)
}

// Request forwards a unary call with the named tenant bound.
func (t *tenantTransport) Request(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
	return t.Transport.Request(t.bind(ctx), service, method, req)
}

// RequestStream forwards a streaming call with the named tenant bound.
func (t *tenantTransport) RequestStream(ctx context.Context, service, method string, req interface{}) (transport.Stream, error) {
	return t.Transport.RequestStream(t.bind(ctx), service, method, req)
}
