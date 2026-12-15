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

package server

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-qrdb/pkg/api/errclass"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// QRDBAuditSinkUnavailableError is returned by the audit sink proxy while the
// node's audit sink is not wired (the node has not started, or has stopped).
// It classifies as Unavailable on every go-qrdb transport: the caller retries.
type QRDBAuditSinkUnavailableError struct{}

// Error implements the error interface.
func (e *QRDBAuditSinkUnavailableError) Error() string {
	return "qrdb audit service unavailable (embedded node audit sink not wired)"
}

// ErrorClass reports the failure class go-qrdb's transports render.
func (e *QRDBAuditSinkUnavailableError) ErrorClass() errclass.Class {
	return errclass.Unavailable
}

// GRPCStatus reports codes.Unavailable for callers that read the gRPC status.
func (e *QRDBAuditSinkUnavailableError) GRPCStatus() *status.Status {
	return status.New(codes.Unavailable, e.Error())
}

// qrdbAuditSinkProxy is the audit logger go-qrdb's qrdb.v1.AuditService is
// registered with on quicbaasd's gRPC server. It resolves the node's audit
// sink (s.qrdbAuditSink) on every call instead of capturing it, for the same
// reason as the barrier proxy: the gRPC server registers its services before
// IAM init or the qrdb node wires the sink, and the node clears the sink when
// it stops. While no sink is wired, calls fail as unavailable.
type qrdbAuditSinkProxy struct {
	s *Server
}

var _ qrdbsdk.NodeAuditLogger = (*qrdbAuditSinkProxy)(nil)

func newQRDBAuditSinkProxy(s *Server) *qrdbAuditSinkProxy {
	return &qrdbAuditSinkProxy{s: s}
}

func (p *qrdbAuditSinkProxy) sink() qrdbsdk.NodeAuditLogger {
	if p == nil || p.s == nil {
		return nil
	}
	return p.s.loadQRDBAuditSink()
}

// Emit records ev on the node's audit sink.
func (p *qrdbAuditSinkProxy) Emit(ctx context.Context, ev qrdbsdk.NodeAuditEvent) error {
	sink := p.sink()
	if sink == nil {
		return &QRDBAuditSinkUnavailableError{}
	}
	return sink.Emit(ctx, ev)
}

// Query reads a page of events from the node's audit sink. go-qrdb's
// AuditService confines f to the caller's tenant before it calls Query.
func (p *qrdbAuditSinkProxy) Query(ctx context.Context, f qrdbsdk.NodeAuditFilter) (*qrdbsdk.NodeAuditPage, error) {
	sink := p.sink()
	if sink == nil {
		return nil, &QRDBAuditSinkUnavailableError{}
	}
	return sink.Query(ctx, f)
}

// Close is a no-op: the node owns its audit sink and closes it on stop.
func (p *qrdbAuditSinkProxy) Close() error {
	return nil
}
