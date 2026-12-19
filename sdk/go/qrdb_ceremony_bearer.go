// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-or-later

package quicbaas

import (
	"context"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"google.golang.org/grpc/metadata"
)

// qrdbBearerCeremonyClient forwards to go-qrdb's ceremony client and adds
// the platform bearer as outgoing gRPC authorization metadata on every call,
// the way qrdbBearerBarrierClient does for the barrier verbs. Every verb is
// written out so a verb added to the interface fails to compile here instead
// of skipping the bearer.
type qrdbBearerCeremonyClient struct {
	inner  QRDBCeremonyClient
	bearer string
}

var _ QRDBCeremonyClient = (*qrdbBearerCeremonyClient)(nil)

func (b *qrdbBearerCeremonyClient) ctx(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", b.bearer)
}

// CeremonyInitialize forwards with the bearer attached.
func (b *qrdbBearerCeremonyClient) CeremonyInitialize(ctx context.Context, req *qrdbtransport.CeremonyInitializeRequest) (*qrdbtransport.CeremonyInitializeResponse, error) {
	return b.inner.CeremonyInitialize(b.ctx(ctx), req)
}

// CeremonyStatus forwards with the bearer attached.
func (b *qrdbBearerCeremonyClient) CeremonyStatus(ctx context.Context) (*qrdbtransport.CeremonyStatusResponse, error) {
	return b.inner.CeremonyStatus(b.ctx(ctx))
}

// CeremonySignCSR forwards with the bearer attached.
func (b *qrdbBearerCeremonyClient) CeremonySignCSR(ctx context.Context, req *qrdbtransport.SignCSRInitRequest) (*qrdbtransport.SignCSRInitResponse, error) {
	return b.inner.CeremonySignCSR(b.ctx(ctx), req)
}

