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

// Package transport provides the transport abstraction layer for the QuicBaaS SDK.
package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"time"
)

// ErrStreamClosed reports that the server finished and closed the stream.
// A subscription that receives it has ended cleanly. It is deliberately not
// io.EOF: a reader that must see an explicit last chunk, such as an object
// download, still treats a stream closed early as truncated.
var ErrStreamClosed = errors.New("the server finished and closed the stream")

// Transport is the interface for protocol-specific communication.
type Transport interface {
	// Request sends a unary request and returns the response.
	Request(ctx context.Context, service, method string, req interface{}) (interface{}, error)

	// RequestStream initiates a streaming request.
	RequestStream(ctx context.Context, service, method string, req interface{}) (Stream, error)

	// Conn returns the underlying connection for advanced usage.
	Conn() interface{}

	// Close closes the transport connection.
	Close() error

	// Healthy returns true if the transport is healthy.
	Healthy() bool
}

// Stream represents a bidirectional stream.
type Stream interface {
	// Send sends a message on the stream.
	Send(msg interface{}) error

	// Recv receives a message from the stream.
	Recv() (interface{}, error)

	// CloseSend closes the send side of the stream.
	CloseSend() error

	// Close closes the stream entirely.
	Close() error
}

// Config holds common transport configuration.
type Config struct {
	// Address is the server address.
	Address string

	// AddressType is the parsed address type.
	AddressType AddressType

	// Timeout is the request timeout.
	Timeout time.Duration

	// TLSConfig is the TLS configuration for secure connections.
	TLSConfig *tls.Config

	// KeepaliveTime is the keepalive ping interval.
	KeepaliveTime time.Duration

	// KeepaliveTimeout is the keepalive ping timeout.
	KeepaliveTimeout time.Duration

	// MaxRetries is the maximum number of retry attempts. 0 means one
	// attempt; the SDK client's default is 3.
	MaxRetries int

	// RetryBackoff is the initial retry backoff duration.
	RetryBackoff time.Duration

	// MaxRetryBackoff is the maximum retry backoff duration.
	MaxRetryBackoff time.Duration

	// AuthToken is an optional platform bearer token. When non-empty the
	// transport attaches it as "Authorization: Bearer <token>" (REST header /
	// gRPC+Unix metadata / QUIC stream auth) so the caller authenticates against
	// the server's default-deny scope -> RBAC gate. Empty means anonymous.
	AuthToken string

	// Pool configuration (gRPC only)
	PoolEnabled        bool
	PoolMinSize        int
	PoolMaxSize        int
	PoolMaxAge         time.Duration
	PoolHealthInterval time.Duration
}

// Factory creates transports of a specific type.
type Factory interface {
	// Create creates a new transport with the given configuration.
	Create(cfg *Config) (Transport, error)
}

// tenantContextKey is the context key for tenant ID propagation across transports.
type tenantContextKey struct{}

// ContextWithTenant returns a new context with the tenant ID set.
// The embedded transport binds it as the server's tenant on every call,
// refusing it when it names a tenant other than the caller's authenticated
// one. Over the wire it reaches only the calls that carry it: gRPC sends it
// as x-tenant-id metadata on every call, which the server reads on KV and
// secrets calls only, and REST and MCP add it on some services' calls
// (docs/go-sdk/api.md lists them). No network transport scopes a PEP call
// with it: that call names its tenant in CheckRequest.TenantID and
// CheckRequest.Subject.TenantID.
//
// It is request metadata, not the server's tenant binding: it never writes
// go-qrdb's central tenant key, so a named tenant cannot overwrite an
// authenticated one. A host that calls the IAM or policy (PEP) layer in
// process binds the tenant those layers read with sdk/go/tenantctx.WithTenant.
func ContextWithTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, tenantContextKey{}, tenantID)
}

// TenantFromContext extracts the tenant ID from context, if set.
func TenantFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(tenantContextKey{}).(string); ok {
		return v
	}
	return ""
}
