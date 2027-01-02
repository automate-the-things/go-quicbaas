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

	"google.golang.org/grpc/metadata"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	qbmcp "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

// qrdbContextDEKClient forwards to a go-qrdb tenant DEK client after binding
// the call's context: a bearer as outgoing gRPC authorization metadata, and,
// for an embedded client, a tenant under go-qrdb's tenant context key. The
// embedded tenant is the one the call's context binds (its own go-qrdb
// tenant, its QuicBaaS SDK tenant from transport.ContextWithTenant, or its
// authenticated identity's tenant; sources that disagree are refused), else
// WithTenant's. An authenticated identity with no tenant is refused whatever
// else the context binds, and WithTenant's default never stands in for it.
// An embedded call with none of them is refused before it reaches go-qrdb.
type qrdbContextDEKClient struct {
	inner    QRDBDEKClient
	bearer   string
	tenant   string
	embedded bool
}

var _ QRDBDEKClient = (*qrdbContextDEKClient)(nil)

func (b *qrdbContextDEKClient) bind(ctx context.Context) (context.Context, error) {
	if b.bearer != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", b.bearer)
	}
	if !b.embedded {
		return ctx, nil
	}
	// A tenantless identity is refused before any binding is chosen: an SDK
	// or go-qrdb binding, or WithTenant's default, never stands in for the
	// tenant the authenticated caller lacks.
	if identity := qrdbsdk.IdentityFromContext(ctx); identity != nil && identity.TenantID == "" {
		return nil, sdkerrors.NewForbidden("QRDBData",
			"the call's authenticated identity carries no tenant")
	}
	id, bound, err := qrdbCallTenant(ctx)
	if err != nil {
		return nil, err
	}
	if bound {
		return qrdbsdk.ContextWithTenant(ctx, qrdbsdk.NormalizeTenantID(id)), nil
	}
	if b.tenant != "" {
		return qrdbsdk.ContextWithTenant(ctx, b.tenant), nil
	}
	return nil, errEmbeddedDEKNoTenant()
}

// errEmbeddedDEKNoTenant refuses an embedded tenant DEK call that names no
// tenant: go-qrdb would otherwise act on the system tenant's keyring.
func errEmbeddedDEKNoTenant() error {
	return sdkerrors.NewInvalidInput("TenantDEK", "an embedded tenant DEK call names no tenant; bind one with qrdbsdk.ContextWithTenant, transport.ContextWithTenant or WithTenant")
}

// TenantDEKStatus forwards to go-qrdb's TenantDEKStatus on the bound context.
func (b *qrdbContextDEKClient) TenantDEKStatus(ctx context.Context, req *QRDBTenantDEKRequest) (*QRDBTenantDEKStatusResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.inner.TenantDEKStatus(ctx, req)
}

// TenantDEKRotate forwards to go-qrdb's TenantDEKRotate on the bound context.
func (b *qrdbContextDEKClient) TenantDEKRotate(ctx context.Context, req *QRDBTenantDEKRequest) (*QRDBTenantDEKStatusResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.inner.TenantDEKRotate(ctx, req)
}

// TenantDEKRetire forwards to go-qrdb's TenantDEKRetire on the bound context.
func (b *qrdbContextDEKClient) TenantDEKRetire(ctx context.Context, req *QRDBTenantDEKRetireRequest) (*QRDBTenantDEKStatusResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.inner.TenantDEKRetire(ctx, req)
}

// TenantDEKEncrypt forwards to go-qrdb's TenantDEKEncrypt on the bound context.
func (b *qrdbContextDEKClient) TenantDEKEncrypt(ctx context.Context, req *QRDBTenantDEKEncryptRequest) (*QRDBTenantDEKEncryptResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.inner.TenantDEKEncrypt(ctx, req)
}

// TenantDEKDecrypt forwards to go-qrdb's TenantDEKDecrypt on the bound context.
func (b *qrdbContextDEKClient) TenantDEKDecrypt(ctx context.Context, req *QRDBTenantDEKDecryptRequest) (*QRDBTenantDEKDecryptResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.inner.TenantDEKDecrypt(ctx, req)
}

// TenantDEKRewrap forwards to go-qrdb's TenantDEKRewrap on the bound context.
func (b *qrdbContextDEKClient) TenantDEKRewrap(ctx context.Context, req *QRDBTenantDEKRewrapRequest) (*QRDBTenantDEKRewrapResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.inner.TenantDEKRewrap(ctx, req)
}

// qrdbTenantDEK returns the tenant DEK keyring client for the active
// transport, carrying the caller's identity on every call. The installed
// transport decides, whether NewClient or NewClientWithTransport installed it:
//
//   - REST and QUIC: the SDK's own REST transport (QUIC on its HTTP/3
//     client) carries the call, so the bearer set by WithAuthToken is sent;
//     go-qrdb's REST sub-client sets no Authorization header.
//   - MCP: the SDK's own MCP transport carries the call, so the bearer set by
//     WithMCPAuthToken (or WithAuthToken) rides the session's initialize and
//     every tool call.
//   - gRPC and Unix: go-qrdb's sub-client carries the call, and the bearer
//     set by WithAuthToken rides each call as authorization metadata.
//   - Embedded (WithEmbeddedQRDB): the call dispatches in-process, where no
//     bearer exists, so a tenant is bound under go-qrdb's tenant context key:
//     the tenant the call's context binds (its own go-qrdb tenant, its
//     QuicBaaS SDK tenant from transport.ContextWithTenant, or its
//     authenticated identity's tenant, refused as forbidden when they
//     disagree or the identity carries no tenant), else WithTenant's. A call
//     with none of them is refused with an invalid-input error and never
//     reaches go-qrdb, whose keyring service would otherwise act on the
//     system tenant.
func (c *client) qrdbTenantDEK() (QRDBDEKClient, error) {
	embedded := c.opts != nil && c.opts.embeddedQRDB != nil
	if !embedded {
		if rt, ok := c.transport.(interface{ QRDBDEK() *rest.QRDBDEKClient }); ok {
			return rt.QRDBDEK(), nil
		}
		if mt, ok := c.transport.(*qbmcp.Transport); ok {
			return mt.QRDBDEK(), nil
		}
		// A transport injected by NewClientWithTransport carries no address,
		// so never dial a default connection on its behalf.
		if c.transport != nil && c.address == "" {
			return nil, sdkerrors.NewUnimplemented("TenantDEK", "the transport installed by NewClientWithTransport carries no tenant DEK client; use REST, QUIC or MCP, or NewClient for gRPC and Unix")
		}
	}
	qrdb, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	dek := qrdb.DEK()
	if c.opts == nil {
		return dek, nil
	}
	if embedded {
		tenant := ""
		if c.opts.tenantID != "" {
			tenant = qrdbsdk.NormalizeTenantID(c.opts.tenantID)
		}
		return &qrdbContextDEKClient{inner: dek, tenant: tenant, embedded: true}, nil
	}
	if c.opts.authToken != "" && qrdbSubClientSpeaksGRPC(c.opts.transportType) {
		return &qrdbContextDEKClient{inner: dek, bearer: "Bearer " + c.opts.authToken}, nil
	}
	return dek, nil
}
