// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-or-later

package quicbaas

import (
	"context"

	qrdbsecure "github.com/jeremyhahn/go-qrdb/pkg/secure"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"google.golang.org/grpc/metadata"
)

// qrdbBearerCredentialClient forwards to go-qrdb's credential client and adds
// the platform bearer as outgoing gRPC authorization metadata on every call,
// the way qrdbBearerCeremonyClient does for the ceremony verbs. Every verb is
// written out so a verb added to the interface fails to compile here instead
// of skipping the bearer.
type qrdbBearerCredentialClient struct {
	inner  QRDBCredentialClient
	bearer string
}

var _ QRDBCredentialClient = (*qrdbBearerCredentialClient)(nil)

func (b *qrdbBearerCredentialClient) ctx(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", b.bearer)
}

// CredentialSubmit forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialSubmit(ctx context.Context, req *qrdbtransport.CredentialSubmitRequest) error {
	return b.inner.CredentialSubmit(b.ctx(ctx), req)
}

// CredentialStrategy forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialStrategy(ctx context.Context) (*qrdbtransport.CredentialStrategyResponse, error) {
	return b.inner.CredentialStrategy(b.ctx(ctx))
}

// CredentialDelete forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialDelete(ctx context.Context, name string) error {
	return b.inner.CredentialDelete(b.ctx(ctx), name)
}

// CredentialList forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialList(ctx context.Context, req *qrdbtransport.CredentialListRequest) (*qrdbtransport.CredentialListResponse, error) {
	return b.inner.CredentialList(b.ctx(ctx), req)
}

// CredentialRotate forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialRotate(ctx context.Context, req *qrdbtransport.CredentialRotateRequest) (*qrdbtransport.CredentialRotateResponse, error) {
	return b.inner.CredentialRotate(b.ctx(ctx), req)
}

// CredentialRetrieveVersionBuffer forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialRetrieveVersionBuffer(ctx context.Context, req *qrdbtransport.CredentialRetrieveVersionRequest) (*qrdbsecure.Buffer, error) {
	return b.inner.CredentialRetrieveVersionBuffer(b.ctx(ctx), req)
}

// CredentialSetRotationPolicy forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialSetRotationPolicy(ctx context.Context, req *qrdbtransport.CredentialSetRotationPolicyRequest) error {
	return b.inner.CredentialSetRotationPolicy(b.ctx(ctx), req)
}

// CredentialRotationPolicy forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialRotationPolicy(ctx context.Context, name string) (*qrdbtransport.CredentialRotationPolicyResponse, error) {
	return b.inner.CredentialRotationPolicy(b.ctx(ctx), name)
}

// CredentialMigrationConflicts forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialMigrationConflicts(ctx context.Context) (*qrdbtransport.CredentialMigrationConflictsResponse, error) {
	return b.inner.CredentialMigrationConflicts(b.ctx(ctx))
}

// CredentialResolveMigrationConflict forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialResolveMigrationConflict(ctx context.Context, req *qrdbtransport.CredentialResolveMigrationConflictRequest) error {
	return b.inner.CredentialResolveMigrationConflict(b.ctx(ctx), req)
}

// CredentialListVersions forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialListVersions(ctx context.Context, req *qrdbtransport.CredentialListVersionsRequest) (*qrdbtransport.CredentialListVersionsResponse, error) {
	return b.inner.CredentialListVersions(b.ctx(ctx), req)
}

// CredentialGCExpired forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialGCExpired(ctx context.Context, req *qrdbtransport.CredentialGCRequest) (*qrdbtransport.CredentialGCResponse, error) {
	return b.inner.CredentialGCExpired(b.ctx(ctx), req)
}

// CredentialStore forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialStore(ctx context.Context, name string, value []byte) error {
	return b.inner.CredentialStore(b.ctx(ctx), name, value)
}

// CredentialRetrieveBuffer forwards with the bearer attached.
func (b *qrdbBearerCredentialClient) CredentialRetrieveBuffer(ctx context.Context, name string) (*qrdbsecure.Buffer, error) {
	return b.inner.CredentialRetrieveBuffer(b.ctx(ctx), name)
}
