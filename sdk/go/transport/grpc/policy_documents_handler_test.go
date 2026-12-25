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
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
)

type recordingPolicyDocumentServer struct {
	pb.UnimplementedPolicyDocumentServiceServer
	lastPut *pb.PutPolicyDocumentRequest
	lastGet *pb.GetPolicyDocumentRequest
}

func (s *recordingPolicyDocumentServer) PutPolicyDocument(_ context.Context, req *pb.PutPolicyDocumentRequest) (*pb.PolicyDocumentResponse, error) {
	s.lastPut = req
	return &pb.PolicyDocumentResponse{
		Tenant: req.GetTenantId(), Kind: req.GetKind(), Name: req.GetName(),
		Version: req.GetVersion(), Spec: req.GetSpec(), KeyId: "policy-" + req.GetTenantId(),
	}, nil
}

func (s *recordingPolicyDocumentServer) GetPolicyDocument(_ context.Context, req *pb.GetPolicyDocumentRequest) (*pb.PolicyDocumentResponse, error) {
	s.lastGet = req
	if req.GetName() == "missing" {
		return nil, status.Error(codes.NotFound, "policy document not found")
	}
	return &pb.PolicyDocumentResponse{Tenant: "t1", Kind: req.GetKind(), Name: req.GetName(), Version: 7, Spec: []byte(`{}`)}, nil
}

func TestPolicyDocuments_OverGRPC(t *testing.T) {
	fake := &recordingPolicyDocumentServer{}
	srv := newHandlerServer(t, func(s *grpc.Server) { pb.RegisterPolicyDocumentServiceServer(s, fake) })
	conn := srv.dial(t)
	ctx := context.Background()

	resp, err := handlePolicyDocumentRequest(ctx, conn, "Put", &policydocuments.PutRequest{
		TenantID: "t1", Kind: "admission", Name: "default", Version: 2, Spec: json.RawMessage(`{"max":1}`),
	})
	require.NoError(t, err)
	assert.Equal(t, "t1", fake.lastPut.GetTenantId())
	assert.Equal(t, "admission", fake.lastPut.GetKind())
	assert.Equal(t, uint64(2), fake.lastPut.GetVersion())
	assert.JSONEq(t, `{"max":1}`, string(fake.lastPut.GetSpec()))
	doc, ok := resp.(*policydocuments.Document)
	require.Truef(t, ok, "response is %T", resp)
	assert.Equal(t, "policy-t1", doc.KeyID)

	resp, err = handlePolicyDocumentRequest(ctx, conn, "Get", &policydocuments.GetRequest{Kind: "admission", Name: "default"})
	require.NoError(t, err)
	assert.Empty(t, fake.lastGet.GetTenantId())
	assert.Equal(t, uint64(7), resp.(*policydocuments.Document).Version)

	_, err = handlePolicyDocumentRequest(ctx, conn, "Get", &policydocuments.GetRequest{Kind: "admission", Name: "missing"})
	require.Error(t, err)
}

func TestPolicyDocuments_GRPCRefusesWrongRequest(t *testing.T) {
	for _, method := range []string{"Put", "Get", "Delete"} {
		_, err := handlePolicyDocumentRequest(context.Background(), nil, method, &struct{}{})
		require.Errorf(t, err, "%s accepted a wrong request", method)
	}
	assert.True(t, isPolicyDocumentsService(policydocuments.ServiceName))
	assert.False(t, isPolicyDocumentsService("quicbaas.Prompts"))
}
