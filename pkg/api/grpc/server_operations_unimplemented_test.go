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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/api"
)

// TestOperationsVerbs_RefusedAsUnimplemented sends each operations verb a
// valid request while the service refuses it: gRPC answers Unimplemented,
// names the verb and returns no response, so no operation id reaches a caller.
func TestOperationsVerbs_RefusedAsUnimplemented(t *testing.T) {
	cases := map[string]func(*Server) (any, error){
		"MigrateData": func(s *Server) (any, error) {
			resp, err := s.MigrateData(context.Background(), &pb.MigrateDataRequest{
				SourceBackend: "pebble", DestinationBackend: "rocksdb",
			})
			return resp, err
		},
		"GetMigrationProgress": func(s *Server) (any, error) {
			resp, err := s.GetMigrationProgress(context.Background(), &pb.GetMigrationProgressRequest{
				OperationId: "migration-1",
			})
			return resp, err
		},
		"ReplaceNode": func(s *Server) (any, error) {
			resp, err := s.ReplaceNode(context.Background(), &pb.ReplaceNodeRequest{
				FailedNodeId: 1, ReplacementNodeId: 4, ReplacementAddress: "node4:50051",
			})
			return resp, err
		},
		"UpgradeNode": func(s *Server) (any, error) {
			resp, err := s.UpgradeNode(context.Background(), &pb.UpgradeNodeRequest{
				NodeId: 1, TargetVersion: "v2.0.0",
			})
			return resp, err
		},
		"GetUpgradeStatus": func(s *Server) (any, error) {
			resp, err := s.GetUpgradeStatus(context.Background(), &pb.GetUpgradeStatusRequest{
				OperationId: "upgrade-1",
			})
			return resp, err
		},
	}
	for verb, call := range cases {
		t.Run(verb, func(t *testing.T) {
			srv, mockSvc := createTestServerForOperations(t)
			mockSvc.On(verb, mock.Anything, mock.Anything).
				Return(nil, api.NewUnimplementedOperationError("service."+verb, verb)).Once()

			resp, err := call(srv)

			require.Error(t, err)
			assert.Nil(t, resp)
			st, ok := status.FromError(err)
			require.True(t, ok)
			assert.Equal(t, codes.Unimplemented, st.Code())
			assert.Contains(t, st.Message(), verb)
			mockSvc.AssertExpectations(t)
		})
	}
}
