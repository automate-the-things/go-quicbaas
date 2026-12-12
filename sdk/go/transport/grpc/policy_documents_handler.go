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
	"strings"

	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// SupportsPolicyDocuments declares the signed policy documents service on the
// gRPC transport (PolicyDocumentService).
func (t *Transport) SupportsPolicyDocuments() bool { return true }

var _ policydocuments.CapableTransport = (*Transport)(nil)

// isPolicyDocumentsService matches the SDK's policy documents service name.
func isPolicyDocumentsService(service string) bool {
	svc := service
	if idx := strings.LastIndex(service, "."); idx >= 0 {
		svc = service[idx+1:]
	}
	return svc == "PolicyDocuments"
}

// handlePolicyDocumentRequest carries one policy documents verb on conn.
func handlePolicyDocumentRequest(ctx context.Context, conn *grpc.ClientConn, method string, req interface{}) (interface{}, error) {
	client := pb.NewPolicyDocumentServiceClient(conn)
	switch method {
	case "Put":
		const op = "grpc.policydocuments.Put"
		r, err := sdkRequest[policydocuments.PutRequest](op, req)
		if err != nil {
			return nil, err
		}
		resp, err := client.PutPolicyDocument(ctx, &pb.PutPolicyDocumentRequest{
			TenantId: r.TenantID, Kind: r.Kind, Name: r.Name, Version: r.Version, Spec: r.Spec,
		})
		if err != nil {
			return nil, convertGRPCError(err, op)
		}
		return policyDocumentFromProto(resp), nil
	case "Get":
		const op = "grpc.policydocuments.Get"
		r, err := sdkRequest[policydocuments.GetRequest](op, req)
		if err != nil {
			return nil, err
		}
		resp, err := client.GetPolicyDocument(ctx, &pb.GetPolicyDocumentRequest{
			TenantId: r.TenantID, Kind: r.Kind, Name: r.Name,
		})
		if err != nil {
			return nil, convertGRPCError(err, op)
		}
		return policyDocumentFromProto(resp), nil
	default:
		return nil, errors.NewInvalidInput("grpc.policydocuments."+method, "unknown policy documents method")
	}
}

func policyDocumentFromProto(resp *pb.PolicyDocumentResponse) *policydocuments.Document {
	return &policydocuments.Document{
		Tenant:  resp.GetTenant(),
		Kind:    resp.GetKind(),
		Name:    resp.GetName(),
		Version: resp.GetVersion(),
		Spec:    append([]byte(nil), resp.GetSpec()...),
		KeyID:   resp.GetKeyId(),
	}
}
