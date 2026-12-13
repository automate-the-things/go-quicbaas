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

package grpc

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// metadataObjectStorageServer answers reads and deletes with every metadata
// field the service fills.
type metadataObjectStorageServer struct {
	fakeObjectStorageServer
	created, modified time.Time
	permanent         bool
}

func (m *metadataObjectStorageServer) GetObject(_ context.Context, req *pb.GetObjectRequest) (*pb.GetObjectResponse, error) {
	return &pb.GetObjectResponse{
		Key: req.Key, Value: []byte("data"), Found: true, TenantId: osOwnerTenant,
		CreatedAt: timestamppb.New(m.created), ModifiedAt: timestamppb.New(m.modified), Backend: "s3-east",
	}, nil
}

func (m *metadataObjectStorageServer) HeadObject(_ context.Context, req *pb.HeadObjectRequest) (*pb.HeadObjectResponse, error) {
	return &pb.HeadObjectResponse{
		Key: req.Key, Exists: true, TenantId: osOwnerTenant, Backend: "s3-east", ReplicaCount: 3,
	}, nil
}

func (m *metadataObjectStorageServer) DeleteObject(_ context.Context, req *pb.DeleteObjectRequest) (*pb.DeleteObjectResponse, error) {
	m.deleteReq = req
	return &pb.DeleteObjectResponse{Key: req.Key, Deleted: true, Permanent: m.permanent}, nil
}

// GetObject and HeadObject carry the service's creation and modification
// times, backend and replica count, and DeleteObject carries the requested
// mode out and the server's actual outcome back.
func TestObjectStorageHandler_MetadataSurvivesTheWire(t *testing.T) {
	ctx := context.Background()
	created := time.Date(2026, 3, 4, 5, 6, 7, 8, time.UTC)
	modified := created.Add(time.Hour)
	srv := &metadataObjectStorageServer{created: created, modified: modified}
	hs := newHandlerServer(t, func(s *grpc.Server) { pb.RegisterObjectStorageServiceServer(s, srv) })
	client := objectstorage.NewClient(&Transport{cfg: &transport.Config{Timeout: 5 * time.Second}, conn: hs.dial(t)})

	got, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a", IncludeMetadata: true})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	if got.TenantID != osOwnerTenant || got.Backend != "s3-east" {
		t.Errorf("GetObject owner/backend = %q/%q", got.TenantID, got.Backend)
	}
	if got.CreatedAt != created.UnixNano() || got.ModifiedAt != modified.UnixNano() {
		t.Errorf("GetObject times = %d/%d, want %d/%d", got.CreatedAt, got.ModifiedAt, created.UnixNano(), modified.UnixNano())
	}

	head, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a"})
	if err != nil {
		t.Fatalf("HeadObject: %v", err)
	}
	if head.TenantID != osOwnerTenant || head.Backend != "s3-east" || head.ReplicaCount != 3 {
		t.Errorf("HeadObject owner/backend/replicas = %q/%q/%d", head.TenantID, head.Backend, head.ReplicaCount)
	}

	del, err := client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a", Permanent: true})
	if err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	if srv.deleteReq == nil || !srv.deleteReq.GetPermanent() {
		t.Error("DeleteObject did not send the permanent mode")
	}
	if del.Permanent {
		t.Error("DeleteObject reported permanent although the server did not")
	}
	srv.permanent = true
	del, err = client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a", Permanent: true})
	if err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	if !del.Permanent {
		t.Error("DeleteObject lost the server's permanent outcome")
	}
}

// The field readers return zero for a field the message does not declare or
// leaves unset, so the SDK reads an older root module's responses safely.
func TestObjectStorageFieldReaders(t *testing.T) {
	older := &pb.DeleteObjectResponse{Key: "docs:a"}
	if got := osStringField(older, "tenant_id"); got != "" {
		t.Errorf("osStringField on an undeclared field = %q", got)
	}
	if got := osInt32Field(older, "replica_count"); got != 0 {
		t.Errorf("osInt32Field on an undeclared field = %d", got)
	}
	if got := osTimestampField(older, "created_at"); got != 0 {
		t.Errorf("osTimestampField on an undeclared field = %d", got)
	}
	if got := osStringField(older, "key"); got != "docs:a" {
		t.Errorf("osStringField(key) = %q", got)
	}
	if got := osTimestampField(&pb.GetObjectResponse{}, "created_at"); got != 0 {
		t.Errorf("osTimestampField on an unset field = %d", got)
	}
	if got := osInt32Field(&pb.HeadObjectResponse{Key: "k"}, "key"); got != 0 {
		t.Errorf("osInt32Field on a string field = %d", got)
	}
	ts := time.Date(2026, 1, 1, 0, 0, 0, 1, time.UTC)
	if got := osTimestampField(&pb.GetObjectResponse{CreatedAt: timestamppb.New(ts)}, "created_at"); got != ts.UnixNano() {
		t.Errorf("osTimestampField = %d, want %d", got, ts.UnixNano())
	}
}
