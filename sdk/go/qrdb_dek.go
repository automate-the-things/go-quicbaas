// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-or-later

package quicbaas

import (
	"context"

	"google.golang.org/grpc/metadata"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// qrdbDEK returns go-qrdb's DEK service client, taken from the client's one
// go-qrdb SDK client (qrdbClient); it builds no second client.
//
//   - Closed client: Unavailable.
//   - Embedded (WithEmbeddedQRDB): QRDBEmbeddedServicers.DEK serves the
//     calls, with the tenant named by transport.ContextWithTenant bound as
//     go-qrdb's tenant; without a DEK servicer it answers Unimplemented.
//   - REST, QUIC and MCP with a credential (WithAuthToken, or
//     WithMCPAuthToken / WithMCPCredentials on MCP): Unimplemented, because
//     go-qrdb's SDK transports there take no credential and the call would
//     go out unauthenticated.
//   - gRPC and Unix: go-qrdb's client, with the WithAuthToken bearer as
//     authorization metadata on every call when one is set.
//
// go-qrdb decides whether the caller may act on a keyring: every call acts
// on the caller's own tenant, and a request naming another tenant is
// refused there. This accessor adds no tenant check and no grant.
func (c *client) qrdbDEK() (QRDBDEKClient, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return nil, sdkerrors.NewUnavailable("QRDBDEK", "the client is closed")
	}
	if c.opts == nil {
		return nil, sdkerrors.NewUnavailable("QRDBDEK", "the client has no options")
	}
	if s := c.opts.embeddedQRDB; s != nil {
		if s.DEK == nil {
			return nil, sdkerrors.NewUnimplemented("QRDBDEK",
				"the embedded QRDB transport has no DEK service (QRDBEmbeddedServicers.DEK is nil)")
		}
		dc, err := c.qrdbDEKFromClient()
		if err != nil {
			return nil, err
		}
		return &qrdbEmbeddedTenantDEKClient{inner: dc}, nil
	}
	if err := c.refuseUncredentialedQRDBDEK(); err != nil {
		return nil, err
	}
	dc, err := c.qrdbDEKFromClient()
	if err != nil {
		return nil, err
	}
	if c.opts.authToken != "" {
		return &qrdbBearerDEKClient{inner: dc, bearer: "Bearer " + c.opts.authToken}, nil
	}
	return dc, nil
}

// refuseUncredentialedQRDBDEK refuses a client whose credential go-qrdb's
// REST, QUIC or MCP SDK transport cannot carry, the same refusal QRDBData
// makes.
func (c *client) refuseUncredentialedQRDBDEK() error {
	if c.opts.authToken != "" {
		switch c.opts.transportType {
		case TransportREST, TransportQUIC, TransportMCP:
			return sdkerrors.NewUnimplemented("QRDBDEK",
				"go-qrdb "+qrdbSeamlessTransportVersion+"'s REST, QUIC and MCP SDK transports have "+qrdbMissingCredentialSeam+
					", so the client's bearer token cannot reach the node; the call is refused rather than sent unauthenticated: use the gRPC or Unix transport for an authenticated QRDBDEK")
		}
	}
	if c.opts.transportType == TransportMCP &&
		(c.opts.mcpAuthToken != "" || c.opts.mcpUsername != "" || c.opts.mcpPassword != "") {
		return sdkerrors.NewUnimplemented("QRDBDEK",
			"go-qrdb "+qrdbSeamlessTransportVersion+"'s MCP SDK transport has "+qrdbMissingCredentialSeam+
				", so the client's MCP credentials cannot reach the node; the call is refused rather than sent unauthenticated: use the gRPC or Unix transport for an authenticated QRDBDEK")
	}
	return nil
}

// qrdbDEKFromClient returns the DEK client of the client's go-qrdb SDK
// client, or the error that kept it from being built.
func (c *client) qrdbDEKFromClient() (QRDBDEKClient, error) {
	qrdb, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	if qrdb == nil {
		return nil, sdkerrors.NewUnavailable("QRDBDEK", "the qrdb client is not configured")
	}
	dc := qrdb.DEK()
	if dc == nil {
		return nil, sdkerrors.NewUnimplemented("QRDBDEK", "the qrdb transport does not serve the DEK service")
	}
	return dc, nil
}

// qrdbBearerDEKClient forwards to go-qrdb's DEK client and adds the platform
// bearer as outgoing gRPC authorization metadata on every call, the way the
// SDK's own gRPC transport does.
type qrdbBearerDEKClient struct {
	inner  QRDBDEKClient
	bearer string
}

var _ QRDBDEKClient = (*qrdbBearerDEKClient)(nil)

func (b *qrdbBearerDEKClient) auth(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", b.bearer)
}

// TenantDEKStatus forwards with the bearer attached.
func (b *qrdbBearerDEKClient) TenantDEKStatus(ctx context.Context, req *QRDBTenantDEKRequest) (*QRDBTenantDEKStatusResponse, error) {
	return b.inner.TenantDEKStatus(b.auth(ctx), req)
}

// TenantDEKRotate forwards with the bearer attached.
func (b *qrdbBearerDEKClient) TenantDEKRotate(ctx context.Context, req *QRDBTenantDEKRequest) (*QRDBTenantDEKStatusResponse, error) {
	return b.inner.TenantDEKRotate(b.auth(ctx), req)
}

// TenantDEKRetire forwards with the bearer attached.
func (b *qrdbBearerDEKClient) TenantDEKRetire(ctx context.Context, req *QRDBTenantDEKRetireRequest) (*QRDBTenantDEKStatusResponse, error) {
	return b.inner.TenantDEKRetire(b.auth(ctx), req)
}

// TenantDEKEncrypt forwards with the bearer attached.
func (b *qrdbBearerDEKClient) TenantDEKEncrypt(ctx context.Context, req *QRDBTenantDEKEncryptRequest) (*QRDBTenantDEKEncryptResponse, error) {
	return b.inner.TenantDEKEncrypt(b.auth(ctx), req)
}

// TenantDEKDecrypt forwards with the bearer attached.
func (b *qrdbBearerDEKClient) TenantDEKDecrypt(ctx context.Context, req *QRDBTenantDEKDecryptRequest) (*QRDBTenantDEKDecryptResponse, error) {
	return b.inner.TenantDEKDecrypt(b.auth(ctx), req)
}

// TenantDEKRewrap forwards with the bearer attached.
func (b *qrdbBearerDEKClient) TenantDEKRewrap(ctx context.Context, req *QRDBTenantDEKRewrapRequest) (*QRDBTenantDEKRewrapResponse, error) {
	return b.inner.TenantDEKRewrap(b.auth(ctx), req)
}

// qrdbEmbeddedTenantDEKClient forwards to the embedded transport's DEK client
// with the caller's tenant bound as go-qrdb's tenant (qrdbAuditTenantContext:
// a tenant already bound under go-qrdb's key wins, else the one named with
// transport.ContextWithTenant). With neither, go-qrdb acts on the system
// tenant, as for any unbound in-process caller.
type qrdbEmbeddedTenantDEKClient struct {
	inner QRDBDEKClient
}

var _ QRDBDEKClient = (*qrdbEmbeddedTenantDEKClient)(nil)

// TenantDEKStatus forwards with the caller's tenant bound.
func (e *qrdbEmbeddedTenantDEKClient) TenantDEKStatus(ctx context.Context, req *QRDBTenantDEKRequest) (*QRDBTenantDEKStatusResponse, error) {
	return e.inner.TenantDEKStatus(qrdbAuditTenantContext(ctx), req)
}

// TenantDEKRotate forwards with the caller's tenant bound.
func (e *qrdbEmbeddedTenantDEKClient) TenantDEKRotate(ctx context.Context, req *QRDBTenantDEKRequest) (*QRDBTenantDEKStatusResponse, error) {
	return e.inner.TenantDEKRotate(qrdbAuditTenantContext(ctx), req)
}

// TenantDEKRetire forwards with the caller's tenant bound.
func (e *qrdbEmbeddedTenantDEKClient) TenantDEKRetire(ctx context.Context, req *QRDBTenantDEKRetireRequest) (*QRDBTenantDEKStatusResponse, error) {
	return e.inner.TenantDEKRetire(qrdbAuditTenantContext(ctx), req)
}

// TenantDEKEncrypt forwards with the caller's tenant bound.
func (e *qrdbEmbeddedTenantDEKClient) TenantDEKEncrypt(ctx context.Context, req *QRDBTenantDEKEncryptRequest) (*QRDBTenantDEKEncryptResponse, error) {
	return e.inner.TenantDEKEncrypt(qrdbAuditTenantContext(ctx), req)
}

// TenantDEKDecrypt forwards with the caller's tenant bound.
func (e *qrdbEmbeddedTenantDEKClient) TenantDEKDecrypt(ctx context.Context, req *QRDBTenantDEKDecryptRequest) (*QRDBTenantDEKDecryptResponse, error) {
	return e.inner.TenantDEKDecrypt(qrdbAuditTenantContext(ctx), req)
}

// TenantDEKRewrap forwards with the caller's tenant bound.
func (e *qrdbEmbeddedTenantDEKClient) TenantDEKRewrap(ctx context.Context, req *QRDBTenantDEKRewrapRequest) (*QRDBTenantDEKRewrapResponse, error) {
	return e.inner.TenantDEKRewrap(qrdbAuditTenantContext(ctx), req)
}
