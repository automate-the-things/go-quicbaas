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

// Tests for the ObjectStorage gRPC handler. Each verb the CLI uses is driven
// through the real objectstorage SDK client over this transport, against an
// in-process gRPC server on bufconn that registers a fake
// ObjectStorageServiceServer under its generated service name. The fake
// records every request so the tests prove no field is dropped on the way in,
// and returns populated replies so they prove none is dropped on the way out.

package grpc

import (
	"bytes"
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

var osTime = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

type fakeObjectStorageServer struct {
	pb.UnimplementedObjectStorageServiceServer

	err error

	putReq    *pb.PutObjectRequest
	getReq    *pb.GetObjectRequest
	deleteReq *pb.DeleteObjectRequest
	headReq   *pb.HeadObjectRequest
	listReq   *pb.ListObjectsRequest
	tenantReq *pb.ListByTenantRequest
	keysOnly  bool
}

func (f *fakeObjectStorageServer) PutObject(_ context.Context, req *pb.PutObjectRequest) (*pb.PutObjectResponse, error) {
	f.putReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &pb.PutObjectResponse{
		Key: req.Key, ObjectId: 7, Checksum: []byte{1, 2}, Size: int64(len(req.Value)),
		Backend: "local", Version: 3, CreatedAt: timestamppb.New(osTime),
	}, nil
}

func (f *fakeObjectStorageServer) GetObject(_ context.Context, req *pb.GetObjectRequest) (*pb.GetObjectResponse, error) {
	f.getReq = req
	if f.err != nil {
		return nil, f.err
	}
	resp := &pb.GetObjectResponse{
		Key: req.Key, Value: []byte("data"), ContentType: "text/plain", Checksum: []byte{3},
		Size: 4, Version: 2, Found: true, TenantId: osOwnerTenant,
	}
	if req.Key == osLargeKey {
		resp.Value = osLargeValue
		resp.Size = int64(len(osLargeValue))
	}
	// Like the server, tags go back only when metadata is asked for.
	if req.GetIncludeMetadata() {
		resp.Tags = map[string]string{"k": "v"}
	}
	return resp, nil
}

func (f *fakeObjectStorageServer) DeleteObject(_ context.Context, req *pb.DeleteObjectRequest) (*pb.DeleteObjectResponse, error) {
	f.deleteReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &pb.DeleteObjectResponse{Key: req.Key, Deleted: true, DeletedAt: timestamppb.New(osTime)}, nil
}

func (f *fakeObjectStorageServer) HeadObject(_ context.Context, req *pb.HeadObjectRequest) (*pb.HeadObjectResponse, error) {
	f.headReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &pb.HeadObjectResponse{
		Key: req.Key, Exists: true, Size: 4, Checksum: []byte{3}, ContentType: "text/plain",
		Version: 2, ModifiedAt: timestamppb.New(osTime), Tags: map[string]string{"k": "v"},
		Status: pb.ObjectStatus_OBJECT_STATUS_PENDING_DELETE, TenantId: osOwnerTenant,
	}, nil
}

func (f *fakeObjectStorageServer) ListObjects(_ context.Context, req *pb.ListObjectsRequest) (*pb.ListObjectsResponse, error) {
	f.listReq = req
	if f.err != nil {
		return nil, f.err
	}
	info := osInfo("docs:a")
	// Like the server, tags go back only when metadata is asked for.
	if !req.GetIncludeMetadata() {
		info.Tags = nil
	}
	return &pb.ListObjectsResponse{
		Objects: []*pb.ObjectInfo{info}, NextCursor: "next", HasMore: true, Total: 9,
	}, nil
}

func (f *fakeObjectStorageServer) ListByTenant(_ context.Context, req *pb.ListByTenantRequest) (*pb.ListByTenantResponse, error) {
	f.tenantReq = req
	if f.err != nil {
		return nil, f.err
	}
	resp := &pb.ListByTenantResponse{Keys: []string{"docs:a"}, NextCursor: "next", HasMore: true, Total: 1}
	// Like the server, objects go with the keys only when metadata is asked
	// for; keysOnly is a server that never sends them.
	if req.GetIncludeMetadata() && !f.keysOnly {
		resp.Objects = []*pb.ObjectInfo{osInfo("docs:a")}
	}
	return resp, nil
}

// osOwnerTenant is the tenant the fake server reports as an object's owner.
const osOwnerTenant = "tenant-owner"

// The owner of an object read is the one the server reports, not the tenant
// the request named: a request that names none (the tenant then comes from
// authentication) still learns the owner.
func TestObjectStorageHandler_ReadsReportTheServersOwner(t *testing.T) {
	ctx := context.Background()
	client := newObjectStorageClientFor(t, &fakeObjectStorageServer{})

	got, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a"})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	if got.TenantID != osOwnerTenant {
		t.Errorf("GetObject TenantID = %q, want the server's owner %q", got.TenantID, osOwnerTenant)
	}
	head, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a", TenantID: "requested"})
	if err != nil {
		t.Fatalf("HeadObject: %v", err)
	}
	if head.TenantID != osOwnerTenant {
		t.Errorf("HeadObject TenantID = %q, want the server's owner %q", head.TenantID, osOwnerTenant)
	}
}

// unavailableObjectStorageServer answers every verb Unavailable and counts
// the calls, as a server whose replies are lost.
type unavailableObjectStorageServer struct {
	pb.UnimplementedObjectStorageServiceServer

	mu    sync.Mutex
	calls map[string]int
}

func (u *unavailableObjectStorageServer) record(verb string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.calls[verb]++
	return status.Error(codes.Unavailable, "reply lost")
}

func (u *unavailableObjectStorageServer) count(verb string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.calls[verb]
}

func (u *unavailableObjectStorageServer) PutObject(context.Context, *pb.PutObjectRequest) (*pb.PutObjectResponse, error) {
	return nil, u.record("PutObject")
}

func (u *unavailableObjectStorageServer) DeleteObject(context.Context, *pb.DeleteObjectRequest) (*pb.DeleteObjectResponse, error) {
	return nil, u.record("DeleteObject")
}

func (u *unavailableObjectStorageServer) GetObject(context.Context, *pb.GetObjectRequest) (*pb.GetObjectResponse, error) {
	return nil, u.record("GetObject")
}

func (u *unavailableObjectStorageServer) HeadObject(context.Context, *pb.HeadObjectRequest) (*pb.HeadObjectResponse, error) {
	return nil, u.record("HeadObject")
}

func (u *unavailableObjectStorageServer) ListObjects(context.Context, *pb.ListObjectsRequest) (*pb.ListObjectsResponse, error) {
	return nil, u.record("ListObjects")
}

// Put and delete are sent once even when the transport retries: a replay
// after a lost reply could overwrite or delete a later write. Reads are
// retried as configured.
func TestObjectStorageHandler_MutationsAreNeverReplayed(t *testing.T) {
	ctx := context.Background()
	fake := &unavailableObjectStorageServer{calls: map[string]int{}}
	hs := newHandlerServer(t, func(s *grpc.Server) {
		pb.RegisterObjectStorageServiceServer(s, fake)
	})
	const maxRetries = 2
	client := objectstorage.NewClient(&Transport{cfg: &transport.Config{
		Timeout: 5 * time.Second, MaxRetries: maxRetries,
		RetryBackoff: time.Millisecond, MaxRetryBackoff: time.Millisecond,
	}, conn: hs.dial(t)})

	calls := map[string]func() error{
		"PutObject": func() error {
			_, err := client.PutObject(ctx, &objectstorage.PutObjectRequest{Key: "docs:a", Value: []byte("x")})
			return err
		},
		"DeleteObject": func() error {
			_, err := client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a", Permanent: true})
			return err
		},
		"GetObject": func() error {
			_, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a"})
			return err
		},
		"HeadObject": func() error {
			_, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a"})
			return err
		},
		"ListObjects": func() error {
			_, err := client.ListObjects(ctx, &objectstorage.ListObjectsRequest{Prefix: "docs:"})
			return err
		},
	}
	want := map[string]int{
		"PutObject": 1, "DeleteObject": 1,
		"GetObject": maxRetries + 1, "HeadObject": maxRetries + 1, "ListObjects": maxRetries + 1,
	}
	for verb, call := range calls {
		err := call()
		if err == nil {
			t.Fatalf("%s: expected the Unavailable error", verb)
		}
		if !sdkerrors.IsUnavailable(err) {
			t.Errorf("%s: got %v, want a typed Unavailable error", verb, err)
		}
		if got := fake.count(verb); got != want[verb] {
			t.Errorf("%s reached the server %d times, want %d", verb, got, want[verb])
		}
	}
}

func osInfo(key string) *pb.ObjectInfo {
	return &pb.ObjectInfo{
		Key: key, Size: 4, ContentType: "text/plain", Version: 2,
		CreatedAt: timestamppb.New(osTime), ModifiedAt: timestamppb.New(osTime),
		Tags: map[string]string{"k": "v"}, Status: pb.ObjectStatus_OBJECT_STATUS_ACTIVE,
	}
}

func osSummary(key string) *objectstorage.ObjectSummary {
	return &objectstorage.ObjectSummary{
		Key: key, Size: 4, ContentType: "text/plain", Version: 2, Status: "active",
		Tags: map[string]string{"k": "v"}, CreatedAt: osTime.UnixNano(), ModifiedAt: osTime.UnixNano(),
	}
}

func newObjectStorageClientFor(t *testing.T, fake *fakeObjectStorageServer) objectstorage.Client {
	t.Helper()
	hs := newHandlerServer(t, func(s *grpc.Server) {
		pb.RegisterObjectStorageServiceServer(s, fake)
	})
	return objectstorage.NewClient(&Transport{cfg: &transport.Config{Timeout: 5 * time.Second}, conn: hs.dial(t)})
}

func TestIsObjectStorageService(t *testing.T) {
	for svc, want := range map[string]bool{
		"quicbaas.ObjectStorage":                        true,
		pb.ObjectStorageService_ServiceDesc.ServiceName: true,
		"quicbaas.ObjectStorageAdmin":                   false,
		"ObjectStorage":                                 false,
	} {
		if got := isObjectStorageService(svc); got != want {
			t.Errorf("isObjectStorageService(%q) = %v, want %v", svc, got, want)
		}
	}
}

func TestObjectStorageHandler_AllVerbs(t *testing.T) {
	ctx := context.Background()
	fake := &fakeObjectStorageServer{}
	client := newObjectStorageClientFor(t, fake)

	put, err := client.PutObject(ctx, &objectstorage.PutObjectRequest{
		Key: "docs:a", Value: []byte("data"), ContentType: "text/plain", TenantID: "acme",
		ShardID: 4, Tags: map[string]string{"k": "v"}, TargetBackend: "local", Checksum: []byte{9},
	})
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	assertProtoEqual(t, "PutObject", fake.putReq, &pb.PutObjectRequest{
		Key: "docs:a", Value: []byte("data"), ContentType: "text/plain", TenantId: "acme",
		ShardId: 4, Tags: map[string]string{"k": "v"}, TargetBackend: "local", Checksum: []byte{9},
	})
	assertDeepEqual(t, "PutObject", put, &objectstorage.PutObjectResponse{
		Key: "docs:a", ObjectID: 7, Checksum: []byte{1, 2}, Size: 4, Backend: "local",
		Version: 3, CreatedAt: osTime.UnixNano(),
	})

	get, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a", TenantID: "acme", IncludeMetadata: true})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	assertProtoEqual(t, "GetObject", fake.getReq, &pb.GetObjectRequest{Key: "docs:a", TenantId: "acme", IncludeMetadata: true})
	assertDeepEqual(t, "GetObject", get, &objectstorage.GetObjectResponse{
		Key: "docs:a", Value: []byte("data"), ContentType: "text/plain", Size: 4, Checksum: []byte{3},
		Version: 2, Tags: map[string]string{"k": "v"}, TenantID: osOwnerTenant,
	})

	del, err := client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a", TenantID: "acme", Permanent: true})
	if err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	assertProtoEqual(t, "DeleteObject", fake.deleteReq, &pb.DeleteObjectRequest{Key: "docs:a", TenantId: "acme", Permanent: true})
	assertDeepEqual(t, "DeleteObject", del, &objectstorage.DeleteObjectResponse{
		Key: "docs:a", Success: true, Timestamp: osTime.UnixNano(),
	})

	head, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a", TenantID: "acme"})
	if err != nil {
		t.Fatalf("HeadObject: %v", err)
	}
	assertProtoEqual(t, "HeadObject", fake.headReq, &pb.HeadObjectRequest{Key: "docs:a", TenantId: "acme"})
	assertDeepEqual(t, "HeadObject", head, &objectstorage.HeadObjectResponse{
		Key: "docs:a", Exists: true, ContentType: "text/plain", Size: 4, Checksum: []byte{3},
		Version: 2, Tags: map[string]string{"k": "v"}, TenantID: osOwnerTenant, Status: "pending_delete",
		ModifiedAt: osTime.UnixNano(),
	})

	list, err := client.ListObjects(ctx, &objectstorage.ListObjectsRequest{
		Prefix: "docs:", TenantID: "acme", Limit: 10, Cursor: "c1", IncludeTags: true,
	})
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	assertProtoEqual(t, "ListObjects", fake.listReq, &pb.ListObjectsRequest{
		Prefix: "docs:", TenantId: "acme", Limit: 10, Cursor: "c1", IncludeMetadata: true,
	})
	assertDeepEqual(t, "ListObjects", list, &objectstorage.ListObjectsResponse{
		Objects: []*objectstorage.ObjectSummary{osSummary("docs:a")}, NextCursor: "next", HasMore: true, TotalCount: 9,
	})

	byTenant, err := client.ListByTenant(ctx, &objectstorage.ListByTenantRequest{
		TenantID: "acme", Limit: 10, Cursor: "c1", IncludeTags: true,
	})
	if err != nil {
		t.Fatalf("ListByTenant: %v", err)
	}
	assertProtoEqual(t, "ListByTenant", fake.tenantReq, &pb.ListByTenantRequest{
		TenantId: "acme", Limit: 10, Cursor: "c1", IncludeMetadata: true,
	})
	assertDeepEqual(t, "ListByTenant", byTenant, &objectstorage.ListByTenantResponse{
		Objects: []*objectstorage.ObjectSummary{osSummary("docs:a")}, NextCursor: "next", HasMore: true, TotalCount: 1,
	})
}

// A delete without Permanent asks for a soft delete the server does not keep:
// the handler refuses it and sends nothing.
func TestObjectStorageHandler_SoftDeleteRefusedBeforeSending(t *testing.T) {
	fake := &fakeObjectStorageServer{}
	client := newObjectStorageClientFor(t, fake)

	_, err := client.DeleteObject(context.Background(), &objectstorage.DeleteObjectRequest{Key: "docs:a", TenantID: "acme"})
	if !sdkerrors.IsInvalidInput(err) {
		t.Fatalf("DeleteObject without Permanent: got %v, want an invalid-input refusal", err)
	}
	if fake.deleteReq != nil {
		t.Fatalf("the refused soft delete reached the server: %v", fake.deleteReq)
	}
}

// A tenant listing without tags still returns each object's size, version and
// times: the SDK asks the server for summaries on every call and drops only
// the tags.
func TestObjectStorageHandler_ListByTenantSummariesWithoutTags(t *testing.T) {
	fake := &fakeObjectStorageServer{}
	client := newObjectStorageClientFor(t, fake)
	resp, err := client.ListByTenant(context.Background(), &objectstorage.ListByTenantRequest{TenantID: "acme"})
	if err != nil {
		t.Fatalf("ListByTenant: %v", err)
	}
	if !fake.tenantReq.GetIncludeMetadata() {
		t.Fatal("the tenant listing must ask the server for summaries")
	}
	want := osSummary("docs:a")
	want.Tags = nil
	assertDeepEqual(t, "ListByTenant", resp.Objects, []*objectstorage.ObjectSummary{want})
}

// A reply with keys but no objects is refused, with or without tags: a
// summary made from the key alone would show zero size and version as the
// object's.
func TestObjectStorageHandler_ListByTenantMetadataNeverFabricated(t *testing.T) {
	client := newObjectStorageClientFor(t, &fakeObjectStorageServer{keysOnly: true})
	for _, includeTags := range []bool{false, true} {
		resp, err := client.ListByTenant(context.Background(), &objectstorage.ListByTenantRequest{TenantID: "acme", IncludeTags: includeTags})
		if !sdkerrors.IsUnimplemented(err) {
			t.Fatalf("IncludeTags %v: got %v (%+v), want an unimplemented error", includeTags, err, resp)
		}
	}
}

// Without the metadata bit the server sends no tags on get or list, and the
// SDK reports none; with it, both carry the object's tags.
func TestObjectStorageHandler_TagsFollowTheMetadataBit(t *testing.T) {
	ctx := context.Background()
	fake := &fakeObjectStorageServer{}
	client := newObjectStorageClientFor(t, fake)

	get, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a"})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	if fake.getReq.GetIncludeMetadata() || get.Tags != nil {
		t.Fatalf("GetObject without metadata: sent %v, tags %v", fake.getReq.GetIncludeMetadata(), get.Tags)
	}
	list, err := client.ListObjects(ctx, &objectstorage.ListObjectsRequest{Prefix: "docs:"})
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	if fake.listReq.GetIncludeMetadata() || list.Objects[0].Tags != nil {
		t.Fatalf("ListObjects without tags: sent %v, tags %v", fake.listReq.GetIncludeMetadata(), list.Objects[0].Tags)
	}
	list, err = client.ListObjects(ctx, &objectstorage.ListObjectsRequest{Prefix: "docs:", IncludeTags: true})
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	assertDeepEqual(t, "ListObjects tags", list.Objects[0].Tags, map[string]string{"k": "v"})
}

// An object above gRPC's default 4 MiB receive limit, which the node accepts
// on upload, downloads over the same client.
func TestObjectStorageHandler_GetObjectAboveDefaultReceiveLimit(t *testing.T) {
	client := newObjectStorageClientFor(t, &fakeObjectStorageServer{})
	got, err := client.GetObject(context.Background(), &objectstorage.GetObjectRequest{Key: osLargeKey})
	if err != nil {
		t.Fatalf("GetObject of %d bytes: %v", len(osLargeValue), err)
	}
	if !bytes.Equal(got.Value, osLargeValue) {
		t.Fatalf("GetObject returned %d bytes, want the %d stored", len(got.Value), len(osLargeValue))
	}
}

// osLargeKey names the fake's object of osLargeValue, 5 MiB.
const osLargeKey = "docs:large"

var osLargeValue = bytes.Repeat([]byte("0123456789abcdef"), 5<<20/16)

// TestObjectStorageHandler_ListLimitOnTheWire proves both list verbs put a
// limit outside the proto's int32 range on the wire clamped (a negative one
// as 0, the server's default; one past math.MaxInt32 as math.MaxInt32), never
// wrapped into a negative or small number.
func TestObjectStorageHandler_ListLimitOnTheWire(t *testing.T) {
	cases := map[int]int32{-1: 0, 0: 0, 25: 25, math.MaxInt32 + 1: math.MaxInt32}
	for limit, want := range cases {
		srv := &fakeObjectStorageServer{}
		client := newObjectStorageClientFor(t, srv)
		if _, err := client.ListObjects(context.Background(), &objectstorage.ListObjectsRequest{TenantID: "acme", Limit: limit}); err != nil {
			t.Fatalf("ListObjects(limit %d): %v", limit, err)
		}
		if got := srv.listReq.GetLimit(); got != want {
			t.Errorf("ListObjects(limit %d) sent limit %d, want %d", limit, got, want)
		}
		if _, err := client.ListByTenant(context.Background(), &objectstorage.ListByTenantRequest{TenantID: "acme", Limit: limit}); err != nil {
			t.Fatalf("ListByTenant(limit %d): %v", limit, err)
		}
		if got := srv.tenantReq.GetLimit(); got != want {
			t.Errorf("ListByTenant(limit %d) sent limit %d, want %d", limit, got, want)
		}
	}
}

// Another tenant's object is NotFound and a refused tenant is PermissionDenied
// on the server; the caller sees the typed SDK error for every verb.
func TestObjectStorageHandler_ServerErrors(t *testing.T) {
	ctx := context.Background()
	verbs := map[string]func(objectstorage.Client) error{
		"PutObject": func(c objectstorage.Client) error {
			_, err := c.PutObject(ctx, &objectstorage.PutObjectRequest{Key: "docs:a", Value: []byte("x")})
			return err
		},
		"GetObject": func(c objectstorage.Client) error {
			_, err := c.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a"})
			return err
		},
		"DeleteObject": func(c objectstorage.Client) error {
			_, err := c.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a", Permanent: true})
			return err
		},
		"HeadObject": func(c objectstorage.Client) error {
			_, err := c.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a"})
			return err
		},
		"ListObjects": func(c objectstorage.Client) error {
			_, err := c.ListObjects(ctx, &objectstorage.ListObjectsRequest{Prefix: "docs:"})
			return err
		},
		"ListByTenant": func(c objectstorage.Client) error {
			_, err := c.ListByTenant(ctx, &objectstorage.ListByTenantRequest{TenantID: "other"})
			return err
		},
	}
	failures := []struct {
		name  string
		code  codes.Code
		check func(error) bool
	}{
		{"NotFound", codes.NotFound, sdkerrors.IsNotFound},
		{"PermissionDenied", codes.PermissionDenied, sdkerrors.IsForbidden},
	}
	for _, failure := range failures {
		client := newObjectStorageClientFor(t, &fakeObjectStorageServer{err: status.Error(failure.code, "refused")})
		for verb, call := range verbs {
			t.Run(verb+"/"+failure.name, func(t *testing.T) {
				err := call(client)
				if err == nil {
					t.Fatal("expected an error")
				}
				if !failure.check(err) {
					t.Errorf("got %v, want a typed %s error", err, failure.name)
				}
			})
		}
	}
}

// A verb this transport does not serve is refused as unimplemented, not sent
// to a method the server does not have.
func TestObjectStorageHandler_UnservedVerb(t *testing.T) {
	h := &objectStorageHandler{}
	_, err := h.handleRequest(context.Background(), "CopyObject", &objectstorage.CopyObjectRequest{})
	if !sdkerrors.IsUnimplemented(err) {
		t.Fatalf("got %v, want an unimplemented error", err)
	}
}

func TestObjectStorageHandler_WrongRequestType(t *testing.T) {
	for method, fn := range objectStorageMethods {
		_, err := fn(context.Background(), nil, struct{}{})
		if !sdkerrors.IsInvalidInput(err) {
			t.Errorf("%s: got %v, want an invalid-input error", method, err)
		}
	}
}

func TestObjectStatusFromProto(t *testing.T) {
	for in, want := range map[pb.ObjectStatus]string{
		pb.ObjectStatus_OBJECT_STATUS_UNSPECIFIED:    "",
		pb.ObjectStatus_OBJECT_STATUS_ACTIVE:         "active",
		pb.ObjectStatus_OBJECT_STATUS_ARCHIVED:       "archived",
		pb.ObjectStatus_OBJECT_STATUS_PENDING_DELETE: "pending_delete",
	} {
		if got := osObjectStatusFromProto(in); got != want {
			t.Errorf("osObjectStatusFromProto(%v) = %q, want %q", in, got, want)
		}
	}
}

// The upload's per-object replication, archive and retention overrides reach
// the server, field for field.
func TestObjectStorageHandler_PutCarriesPolicies(t *testing.T) {
	fake := &fakeObjectStorageServer{}
	client := newObjectStorageClientFor(t, fake)

	_, err := client.PutObject(context.Background(), &objectstorage.PutObjectRequest{
		Key: "docs:a", Value: []byte("data"), TenantID: "acme",
		ReplicationPolicy: &objectstorage.ReplicationPolicy{
			Enabled: true, MinReplicas: 3, TargetStores: []string{"s3-east", "s3-west"},
			Mode: objectstorage.ReplicationModeQuorum, Priority: 8,
		},
		ArchivePolicy: &objectstorage.ArchivePolicy{
			Enabled: true, ArchiveAfterDays: 30, TargetStore: "glacier", DeleteFromPrimary: true, CompressionLevel: 6,
		},
		RetentionPolicy: &objectstorage.RetentionPolicy{Enabled: true, RetentionDays: 365, MaxVersions: 5},
	})
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	assertProtoEqual(t, "PutObject", fake.putReq, &pb.PutObjectRequest{
		Key: "docs:a", Value: []byte("data"), TenantId: "acme",
		ReplicationPolicy: &pb.ReplicationPolicy{
			Enabled: true, MinReplicas: 3, TargetStores: []string{"s3-east", "s3-west"},
			Mode: pb.ReplicationMode_REPLICATION_MODE_QUORUM, Priority: 8,
		},
		ArchivePolicy: &pb.ArchivePolicy{
			Enabled: true, ArchiveAfterDays: 30, TargetStore: "glacier", DeleteFromPrimary: true, CompressionLevel: 6,
		},
		RetentionPolicy: &pb.RetentionPolicy{Enabled: true, RetentionDays: 365, MaxVersions: 5},
	})

	for mode, want := range map[objectstorage.ReplicationMode]pb.ReplicationMode{
		"":                                 pb.ReplicationMode_REPLICATION_MODE_UNSPECIFIED,
		objectstorage.ReplicationModeSync:  pb.ReplicationMode_REPLICATION_MODE_SYNC,
		objectstorage.ReplicationModeAsync: pb.ReplicationMode_REPLICATION_MODE_ASYNC,
	} {
		_, err := client.PutObject(context.Background(), &objectstorage.PutObjectRequest{
			Key: "docs:a", Value: []byte("data"), ReplicationPolicy: &objectstorage.ReplicationPolicy{Mode: mode},
		})
		if err != nil {
			t.Fatalf("PutObject mode %q: %v", mode, err)
		}
		if got := fake.putReq.GetReplicationPolicy().GetMode(); got != want {
			t.Errorf("mode %q sent %v, want %v", mode, got, want)
		}
	}
}

// An override the proto cannot carry exactly is refused before the upload,
// never stored without it.
func TestObjectStorageHandler_PutRefusesPoliciesItCannotCarry(t *testing.T) {
	cases := map[string]struct {
		req   *objectstorage.PutObjectRequest
		check func(error) bool
	}{
		"unknown replication mode": {
			&objectstorage.PutObjectRequest{ReplicationPolicy: &objectstorage.ReplicationPolicy{Mode: "eventual"}},
			sdkerrors.IsInvalidInput,
		},
		"negative min replicas": {
			&objectstorage.PutObjectRequest{ReplicationPolicy: &objectstorage.ReplicationPolicy{MinReplicas: -1}},
			sdkerrors.IsInvalidInput,
		},
		"priority past int32": {
			&objectstorage.PutObjectRequest{ReplicationPolicy: &objectstorage.ReplicationPolicy{Priority: math.MaxInt32 + 1}},
			sdkerrors.IsInvalidInput,
		},
		"negative archive days": {
			&objectstorage.PutObjectRequest{ArchivePolicy: &objectstorage.ArchivePolicy{ArchiveAfterDays: -1}},
			sdkerrors.IsInvalidInput,
		},
		"compression level past int32": {
			&objectstorage.PutObjectRequest{ArchivePolicy: &objectstorage.ArchivePolicy{CompressionLevel: math.MaxInt32 + 1}},
			sdkerrors.IsInvalidInput,
		},
		"negative retention days": {
			&objectstorage.PutObjectRequest{RetentionPolicy: &objectstorage.RetentionPolicy{RetentionDays: -1}},
			sdkerrors.IsInvalidInput,
		},
		"negative max versions": {
			&objectstorage.PutObjectRequest{RetentionPolicy: &objectstorage.RetentionPolicy{MaxVersions: -1}},
			sdkerrors.IsInvalidInput,
		},
		"retention delete-after time": {
			&objectstorage.PutObjectRequest{RetentionPolicy: &objectstorage.RetentionPolicy{Enabled: true, DeleteAfter: osTime.Unix()}},
			sdkerrors.IsUnimplemented,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fake := &fakeObjectStorageServer{}
			client := newObjectStorageClientFor(t, fake)
			tc.req.Key, tc.req.Value = "docs:a", []byte("data")
			_, err := client.PutObject(context.Background(), tc.req)
			if !tc.check(err) {
				t.Errorf("got %v, want the upload refused", err)
			}
			if fake.putReq != nil {
				t.Errorf("a refused upload reached the server: %v", fake.putReq)
			}
		})
	}
}
