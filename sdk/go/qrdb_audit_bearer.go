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

package quicbaas

import (
	"context"

	"google.golang.org/grpc/metadata"
)

// qrdbBearerAuditClient sends the platform bearer as gRPC metadata on every
// audit call. go-qrdb's gRPC and Unix transports carry no token of their own.
type qrdbBearerAuditClient struct {
	inner  QRDBAuditClient
	bearer string
}

var _ QRDBAuditClient = (*qrdbBearerAuditClient)(nil)

// EmitAudit forwards to go-qrdb's EmitAudit with the bearer attached.
func (b *qrdbBearerAuditClient) EmitAudit(ctx context.Context, ev QRDBAuditEvent) error {
	return b.inner.EmitAudit(metadata.AppendToOutgoingContext(ctx, "authorization", b.bearer), ev)
}

// QueryAudit forwards to go-qrdb's QueryAudit with the bearer attached.
func (b *qrdbBearerAuditClient) QueryAudit(ctx context.Context, f QRDBAuditFilter) (*QRDBAuditPage, error) {
	return b.inner.QueryAudit(metadata.AppendToOutgoingContext(ctx, "authorization", b.bearer), f)
}
