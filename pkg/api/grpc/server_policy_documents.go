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

package grpc

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// PolicyDocumentServer — a tenant's signed policy documents over gRPC
// =============================================================================

// PolicyDocumentServer implements pb.PolicyDocumentServiceServer over the
// documents service. The Unix transport serves the same instance.
type PolicyDocumentServer struct {
	svc    documents.Servicer
	logger *logger.Logger
}

var _ pb.PolicyDocumentServiceServer = (*PolicyDocumentServer)(nil)

// NewPolicyDocumentServer serves a tenant's signed policy documents.
func NewPolicyDocumentServer(svc documents.Servicer, log *logger.Logger) *PolicyDocumentServer {
	s := &PolicyDocumentServer{svc: svc}
	if log != nil {
		s.logger = log.WithField("component", "policy-documents-grpc-server")
	}
	return s
}

// PutPolicyDocument implements pb.PolicyDocumentServiceServer.
func (s *PolicyDocumentServer) PutPolicyDocument(ctx context.Context, req *pb.PutPolicyDocumentRequest) (*pb.PolicyDocumentResponse, error) {
	tenantID, err := s.tenant(ctx, req.GetTenantId())
	if err != nil {
		return nil, err
	}
	sd, err := s.svc.Put(ctx, tenantID, policy.Document{
		Kind:    policy.Kind(req.GetKind()),
		Name:    req.GetName(),
		Tenant:  tenantID,
		Version: req.GetVersion(),
		Spec:    req.GetSpec(),
	})
	if err != nil {
		return nil, s.statusError(err)
	}
	out := policyDocumentToProto(sd.Document)
	out.KeyId = sd.KeyID
	return out, nil
}

// GetPolicyDocument implements pb.PolicyDocumentServiceServer.
func (s *PolicyDocumentServer) GetPolicyDocument(ctx context.Context, req *pb.GetPolicyDocumentRequest) (*pb.PolicyDocumentResponse, error) {
	tenantID, err := s.tenant(ctx, req.GetTenantId())
	if err != nil {
		return nil, err
	}
	doc, err := s.svc.Get(ctx, tenantID, policy.Kind(req.GetKind()), req.GetName())
	if err != nil {
		return nil, s.statusError(err)
	}
	return policyDocumentToProto(doc), nil
}

// tenant resolves the tenant a request acts on: the caller's own; naming
// another is refused for every caller before the service is reached.
func (s *PolicyDocumentServer) tenant(ctx context.Context, requested string) (string, error) {
	if s.svc == nil {
		return "", status.Error(codes.Unavailable, documents.ErrUnavailable.Error())
	}
	tenantID, err := tenantctx.Target(ctx, "grpc.PolicyDocuments", requested)
	if err != nil {
		return "", toProtoError(err)
	}
	return tenantID, nil
}

func policyDocumentToProto(d policy.Document) *pb.PolicyDocumentResponse {
	return &pb.PolicyDocumentResponse{
		Tenant:  d.Tenant,
		Kind:    string(d.Kind),
		Name:    d.Name,
		Version: d.Version,
		Spec:    []byte(d.Spec),
	}
}

// policyDocumentCodes maps the documents service's sentinels to status codes,
// checked in order with errors.Is.
var policyDocumentCodes = []struct {
	sentinel error
	code     codes.Code
}{
	{documents.ErrUnavailable, codes.Unavailable},
	{policy.ErrNotFound, codes.NotFound},
	{policy.ErrStaleVersion, codes.FailedPrecondition},
	{policy.ErrWrongTenant, codes.PermissionDenied},
	{policy.ErrOwnedKind, codes.PermissionDenied},
	{policy.ErrSystemKind, codes.PermissionDenied},
	{policy.ErrTenantRequired, codes.InvalidArgument},
	{policy.ErrUnknownKind, codes.InvalidArgument},
	{policy.ErrIAMKind, codes.InvalidArgument},
	{policy.ErrInvalidSpec, codes.InvalidArgument},
	{policy.ErrInvalidDoc, codes.InvalidArgument},
	{policy.ErrEmptyKind, codes.InvalidArgument},
}

// policyDocumentInternal is the fixed message of an unclassified failure: no
// internal error text reaches the caller.
const policyDocumentInternal = "policy documents: internal error"

func (s *PolicyDocumentServer) statusError(err error) error {
	for _, row := range policyDocumentCodes {
		if errors.Is(err, row.sentinel) {
			return status.Error(row.code, err.Error())
		}
	}
	if s.logger != nil {
		s.logger.Errorf("policy documents: %v", err)
	}
	return status.Error(codes.Internal, policyDocumentInternal)
}
