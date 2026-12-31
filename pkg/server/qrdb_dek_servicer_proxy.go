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

package server

import (
	"context"

	qrdbgrpc "github.com/jeremyhahn/go-qrdb/pkg/api/grpc"
	"github.com/jeremyhahn/go-qrdb/pkg/dek"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
)

// qrdbDEKServicerProxy serves the qrdb.v1.QRDBService TenantDEK* RPCs on
// QuicBaaS's own gRPC servers from the embedded qrdb node's tenant DEK
// keyring service.
//
// Registration runs before the node is built and unsealed, so the servicer is
// resolved PER CALL instead of being captured at registration time. While it
// is absent or sealed, every call fails closed with go-qrdb's
// ServiceNotConfiguredError, which go-qrdb answers as Unimplemented. Each
// call that resolves a servicer is delegated unchanged: the node's service
// scopes every request to the caller's own tenant.
//
// A populated node service graph does not establish that the server is
// unsealed (a seal-disabled node can sit beside a sealed data-plane barrier),
// so every dispatch, embedded or network, first consults the server's
// canonical seal state (SealedWindowProbe) and fails closed while it reports
// sealed.
type qrdbDEKServicerProxy struct {
	resolve func() qrdbservice.DEKServicer
	sealed  func() bool
}

var _ qrdbservice.DEKServicer = (*qrdbDEKServicerProxy)(nil)

// newQRDBDEKServicerProxy returns a proxy that resolves s's embedded node
// DEK service per call. A nil s yields a proxy that always fails closed.
func newQRDBDEKServicerProxy(s *Server) *qrdbDEKServicerProxy {
	p := &qrdbDEKServicerProxy{}
	if s != nil {
		p.resolve = s.GetQRDBDEKServicer
		p.sealed = s.SealedWindowProbe().IsSealed
	}
	return p
}

// QRDBDEKServicer returns a DEK servicer that resolves the embedded node's
// tenant DEK service on every call, so it serves once the node is unsealed
// and fails closed while the node is absent or sealed. Every dispatch,
// embedded included, checks the server's canonical seal state
// (SealedWindowProbe) first and fails closed while the server is sealed.
func (s *Server) QRDBDEKServicer() qrdbservice.DEKServicer {
	return newQRDBDEKServicerProxy(s)
}

func (p *qrdbDEKServicerProxy) servicer() (qrdbservice.DEKServicer, error) {
	if p.sealed != nil && p.sealed() {
		return nil, &qrdbgrpc.ServiceNotConfiguredError{
			Service: "dek",
			Hint:    "server sealed",
		}
	}
	if p.resolve != nil {
		if svc := p.resolve(); svc != nil {
			return svc, nil
		}
	}
	return nil, &qrdbgrpc.ServiceNotConfiguredError{
		Service: "dek",
		Hint:    "embedded qrdb node absent or sealed",
	}
}

// Status delegates to the node's DEK service.
func (p *qrdbDEKServicerProxy) Status(ctx context.Context, tenantID string) (*dek.Status, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.Status(ctx, tenantID)
}

// Rotate delegates to the node's DEK service.
func (p *qrdbDEKServicerProxy) Rotate(ctx context.Context, tenantID string) (*dek.Status, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.Rotate(ctx, tenantID)
}

// Retire delegates to the node's DEK service.
func (p *qrdbDEKServicerProxy) Retire(ctx context.Context, tenantID string, version uint64) (*dek.Status, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.Retire(ctx, tenantID, version)
}

// Encrypt delegates to the node's DEK service.
func (p *qrdbDEKServicerProxy) Encrypt(ctx context.Context, tenantID string, plaintext, aad []byte) (*dek.Sealed, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.Encrypt(ctx, tenantID, plaintext, aad)
}

// Decrypt delegates to the node's DEK service.
func (p *qrdbDEKServicerProxy) Decrypt(ctx context.Context, tenantID string, ciphertext, aad []byte) (*dek.Opened, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.Decrypt(ctx, tenantID, ciphertext, aad)
}

// Rewrap delegates to the node's DEK service.
func (p *qrdbDEKServicerProxy) Rewrap(ctx context.Context, tenantID string, ciphertext, aad []byte) (*dek.Rewrapped, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.Rewrap(ctx, tenantID, ciphertext, aad)
}
