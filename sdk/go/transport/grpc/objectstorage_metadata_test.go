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
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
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
		CreatedAt: timestamppb.New(m.created),
	}, nil
}

func (m *metadataObjectStorageServer) DeleteObject(_ context.Context, req *pb.DeleteObjectRequest) (*pb.DeleteObjectResponse, error) {
	m.deleteReq = req
	return &pb.DeleteObjectResponse{Key: req.Key, Deleted: true, Permanent: m.permanent, Size: 5 << 30}, nil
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
	if head.CreatedAt != created.UnixNano() {
		t.Errorf("HeadObject created_at = %d, want %d", head.CreatedAt, created.UnixNano())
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
	if del.Size != 5<<30 {
		t.Errorf("DeleteObject size = %d, want %d", del.Size, int64(5<<30))
	}
}

// The field readers return zero for a field the message does not declare or
// leaves unset, so the SDK reads an older root module's responses safely.
func TestObjectStorageFieldReaders(t *testing.T) {
	older := &pb.DeleteObjectResponse{Key: "docs:a"}
	if got := osStringField(older, "tenant_id", osGetTenantIDField); got != "" {
		t.Errorf("osStringField on an undeclared field = %q", got)
	}
	if got := osInt32Field(older, "replica_count", osHeadReplicaCountField); got != 0 {
		t.Errorf("osInt32Field on an undeclared field = %d", got)
	}
	if got := osTimestampField(older, "created_at", osGetCreatedAtField); got != 0 {
		t.Errorf("osTimestampField on an undeclared field = %d", got)
	}
	if got := osStringField(older, "key", 1); got != "docs:a" {
		t.Errorf("osStringField(key) = %q", got)
	}
	if got := osTimestampField(&pb.GetObjectResponse{}, "created_at", osGetCreatedAtField); got != 0 {
		t.Errorf("osTimestampField on an unset field = %d", got)
	}
	if got := osInt32Field(&pb.HeadObjectResponse{Key: "k"}, "key", 1); got != 0 {
		t.Errorf("osInt32Field on a string field = %d", got)
	}
	if got := osInt64Field(older, "size", osDeleteSizeField); got != 0 {
		t.Errorf("osInt64Field on an unset field = %d", got)
	}
	if got := osInt64Field(older, "key", 1); got != 0 {
		t.Errorf("osInt64Field on a string field = %d", got)
	}
	if got := osInt64Field(&pb.DeleteObjectResponse{Size: -1}, "size", osDeleteSizeField); got != 0 {
		t.Errorf("osInt64Field on a negative size = %d", got)
	}
	ts := time.Date(2026, 1, 1, 0, 0, 0, 1, time.UTC)
	if got := osTimestampField(&pb.GetObjectResponse{CreatedAt: timestamppb.New(ts)}, "created_at", osGetCreatedAtField); got != ts.UnixNano() {
		t.Errorf("osTimestampField = %d, want %d", got, ts.UnixNano())
	}
}

// A generated type that predates the metadata fields keeps them as unknown
// fields; the readers decode them by number, so a client linked against an
// older root module still reports a newer server's owner, backend, times and
// replica count. emptypb.Empty stands in for that older type: it declares no
// field, so every field of the reply arrives unknown.
func TestObjectStorageFieldReaders_UnknownFields(t *testing.T) {
	ts := time.Date(2026, 1, 1, 0, 0, 0, 7, time.UTC)
	getWire, err := proto.Marshal(&pb.GetObjectResponse{
		Key: "docs:a", TenantId: "tenant-a", Backend: "s3-east",
		CreatedAt: timestamppb.New(ts), ModifiedAt: timestamppb.New(ts.Add(time.Second)),
	})
	if err != nil {
		t.Fatal(err)
	}
	older := &emptypb.Empty{}
	if err := proto.Unmarshal(getWire, older); err != nil {
		t.Fatal(err)
	}
	if got := osStringField(older, "tenant_id", osGetTenantIDField); got != "tenant-a" {
		t.Errorf("tenant_id from unknown fields = %q", got)
	}
	if got := osStringField(older, "backend", osGetBackendField); got != "s3-east" {
		t.Errorf("backend from unknown fields = %q", got)
	}
	if got := osTimestampField(older, "created_at", osGetCreatedAtField); got != ts.UnixNano() {
		t.Errorf("created_at from unknown fields = %d, want %d", got, ts.UnixNano())
	}
	if got := osTimestampField(older, "modified_at", osGetModifiedAtField); got != ts.Add(time.Second).UnixNano() {
		t.Errorf("modified_at from unknown fields = %d", got)
	}

	headWire, err := proto.Marshal(&pb.HeadObjectResponse{Key: "docs:a", ReplicaCount: 3, Backend: "s3-west"})
	if err != nil {
		t.Fatal(err)
	}
	olderHead := &emptypb.Empty{}
	if err := proto.Unmarshal(headWire, olderHead); err != nil {
		t.Fatal(err)
	}
	if got := osInt32Field(olderHead, "replica_count", osHeadReplicaCountField); got != 3 {
		t.Errorf("replica_count from unknown fields = %d", got)
	}
	if got := osStringField(olderHead, "backend", osHeadBackendField); got != "s3-west" {
		t.Errorf("head backend from unknown fields = %q", got)
	}

	delWire, err := proto.Marshal(&pb.DeleteObjectResponse{Key: "docs:a", Size: 5 << 30})
	if err != nil {
		t.Fatal(err)
	}
	olderDel := &emptypb.Empty{}
	if err := proto.Unmarshal(delWire, olderDel); err != nil {
		t.Fatal(err)
	}
	if got := osInt64Field(olderDel, "size", osDeleteSizeField); got != 5<<30 {
		t.Errorf("deleted size from unknown fields = %d, want %d", got, int64(5<<30))
	}
	// A field number carried with another wire type is not misread.
	if got := osInt64Field(older, "tenant_id", osGetTenantIDField); got != 0 {
		t.Errorf("64-bit varint read of a string field = %d", got)
	}
	if got := osInt32Field(older, "tenant_id", osGetTenantIDField); got != 0 {
		t.Errorf("varint read of a string field = %d", got)
	}
}
