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
	"strings"

	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// objectStorageService is the service name the objectstorage SDK client
// sends.
const objectStorageService = "quicbaas.ObjectStorage"

// objectStatusProtoPrefix is the prefix of the generated ObjectStatus names.
const objectStatusProtoPrefix = "OBJECT_STATUS_"

// isObjectStorageService reports whether svc names the ObjectStorage service.
func isObjectStorageService(svc string) bool {
	return svc == objectStorageService || svc == pb.ObjectStorageService_ServiceDesc.ServiceName
}

// objectStorageHandler relays the objectstorage SDK client's verbs through
// the generated ObjectStorage proto service.
type objectStorageHandler struct {
	conn *grpc.ClientConn
}

// newObjectStorageHandler returns a handler over conn.
func newObjectStorageHandler(conn *grpc.ClientConn) *objectStorageHandler {
	return &objectStorageHandler{conn: conn}
}

// objectStorageMethod handles one ObjectStorage verb.
type objectStorageMethod func(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error)

// objectStorageMethods are the ObjectStorage verbs this transport serves.
var objectStorageMethods = map[string]objectStorageMethod{
	"PutObject":    osPutObject,
	"GetObject":    osGetObject,
	"DeleteObject": osDeleteObject,
	"HeadObject":   osHeadObject,
	"ListObjects":  osListObjects,
	"ListByTenant": osListByTenant,
}

// handleRequest dispatches one ObjectStorage verb.
func (h *objectStorageHandler) handleRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	fn, ok := objectStorageMethods[method]
	if !ok {
		return nil, errors.NewUnimplemented("grpc.objectstorage."+method,
			"ObjectStorage method is not served by the gRPC transport")
	}
	return fn(ctx, pb.NewObjectStorageServiceClient(h.conn), req)
}

// osInvalidRequest is the error for a request of the wrong type.
func osInvalidRequest(method string) error {
	return errors.NewInvalidInput("grpc.objectstorage."+method,
		"invalid request type, expected *objectstorage."+method+"Request")
}

func osPutObject(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.PutObjectRequest)
	if !ok || r == nil {
		return nil, osInvalidRequest("PutObject")
	}
	resp, err := client.PutObject(ctx, &pb.PutObjectRequest{
		Key:           r.Key,
		Value:         r.Value,
		ContentType:   r.ContentType,
		TenantId:      r.TenantID,
		ShardId:       r.ShardID,
		Tags:          r.Tags,
		TargetBackend: r.TargetBackend,
		Checksum:      r.Checksum,
	})
	if err != nil {
		return nil, convertGRPCError(err, "grpc.objectstorage.PutObject")
	}
	return &objectstorage.PutObjectResponse{
		Key:       resp.GetKey(),
		ObjectID:  resp.GetObjectId(),
		Checksum:  resp.GetChecksum(),
		Size:      resp.GetSize(),
		Backend:   resp.GetBackend(),
		Version:   resp.GetVersion(),
		CreatedAt: timestampToUnixNano(resp.GetCreatedAt()),
	}, nil
}

func osGetObject(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.GetObjectRequest)
	if !ok || r == nil {
		return nil, osInvalidRequest("GetObject")
	}
	resp, err := client.GetObject(ctx, &pb.GetObjectRequest{
		Key:             r.Key,
		TenantId:        r.TenantID,
		IncludeMetadata: r.IncludeMetadata,
	})
	if err != nil {
		return nil, convertGRPCError(err, "grpc.objectstorage.GetObject")
	}
	if !resp.GetFound() {
		return nil, errors.NewNotFound("grpc.objectstorage.GetObject", "object not found: "+r.Key)
	}
	return &objectstorage.GetObjectResponse{
		Key:         resp.GetKey(),
		Value:       resp.GetValue(),
		ContentType: resp.GetContentType(),
		Size:        resp.GetSize(),
		Checksum:    resp.GetChecksum(),
		Version:     resp.GetVersion(),
		Tags:        resp.GetTags(),
		TenantID:    r.TenantID,
	}, nil
}

func osDeleteObject(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.DeleteObjectRequest)
	if !ok || r == nil {
		return nil, osInvalidRequest("DeleteObject")
	}
	resp, err := client.DeleteObject(ctx, &pb.DeleteObjectRequest{
		Key:      r.Key,
		TenantId: r.TenantID,
	})
	if err != nil {
		return nil, convertGRPCError(err, "grpc.objectstorage.DeleteObject")
	}
	return &objectstorage.DeleteObjectResponse{
		Key:       resp.GetKey(),
		Success:   resp.GetDeleted(),
		Timestamp: timestampToUnixNano(resp.GetDeletedAt()),
	}, nil
}

func osHeadObject(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.HeadObjectRequest)
	if !ok || r == nil {
		return nil, osInvalidRequest("HeadObject")
	}
	resp, err := client.HeadObject(ctx, &pb.HeadObjectRequest{
		Key:      r.Key,
		TenantId: r.TenantID,
	})
	if err != nil {
		return nil, convertGRPCError(err, "grpc.objectstorage.HeadObject")
	}
	return &objectstorage.HeadObjectResponse{
		Key:         resp.GetKey(),
		Exists:      resp.GetExists(),
		ContentType: resp.GetContentType(),
		Size:        resp.GetSize(),
		Checksum:    resp.GetChecksum(),
		Version:     resp.GetVersion(),
		Tags:        resp.GetTags(),
		TenantID:    r.TenantID,
		Status:      osObjectStatusFromProto(resp.GetStatus()),
		ModifiedAt:  timestampToUnixNano(resp.GetModifiedAt()),
	}, nil
}

func osListObjects(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.ListObjectsRequest)
	if !ok || r == nil {
		return nil, osInvalidRequest("ListObjects")
	}
	resp, err := client.ListObjects(ctx, &pb.ListObjectsRequest{
		Prefix:   r.Prefix,
		TenantId: r.TenantID,
		Limit:    int32(r.Limit), //nolint:gosec // validated by the client
		Cursor:   r.Cursor,
	})
	if err != nil {
		return nil, convertGRPCError(err, "grpc.objectstorage.ListObjects")
	}
	return &objectstorage.ListObjectsResponse{
		Objects:    osObjectSummariesFromProto(resp.GetObjects()),
		NextCursor: resp.GetNextCursor(),
		HasMore:    resp.GetHasMore(),
		TotalCount: resp.GetTotal(),
	}, nil
}

func osListByTenant(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.ListByTenantRequest)
	if !ok || r == nil {
		return nil, osInvalidRequest("ListByTenant")
	}
	resp, err := client.ListByTenant(ctx, &pb.ListByTenantRequest{
		TenantId:        r.TenantID,
		Limit:           int32(r.Limit), //nolint:gosec // validated by the client
		Cursor:          r.Cursor,
		IncludeMetadata: r.IncludeTags,
	})
	if err != nil {
		return nil, convertGRPCError(err, "grpc.objectstorage.ListByTenant")
	}
	objects := osObjectSummariesFromProto(resp.GetObjects())
	if len(objects) == 0 {
		// The server sends keys only unless it was asked for metadata.
		for _, key := range resp.GetKeys() {
			objects = append(objects, &objectstorage.ObjectSummary{Key: key})
		}
	}
	return &objectstorage.ListByTenantResponse{
		Objects:    objects,
		NextCursor: resp.GetNextCursor(),
		HasMore:    resp.GetHasMore(),
		TotalCount: resp.GetTotal(),
	}, nil
}

// osObjectSummariesFromProto converts listed objects.
func osObjectSummariesFromProto(in []*pb.ObjectInfo) []*objectstorage.ObjectSummary {
	out := make([]*objectstorage.ObjectSummary, 0, len(in))
	for _, o := range in {
		if o == nil {
			continue
		}
		out = append(out, &objectstorage.ObjectSummary{
			Key:         o.GetKey(),
			Size:        o.GetSize(),
			ContentType: o.GetContentType(),
			Version:     o.GetVersion(),
			Status:      osObjectStatusFromProto(o.GetStatus()),
			Tags:        o.GetTags(),
			CreatedAt:   timestampToUnixNano(o.GetCreatedAt()),
			ModifiedAt:  timestampToUnixNano(o.GetModifiedAt()),
		})
	}
	return out
}

// osObjectStatusFromProto returns the service's status name ("active",
// "pending_delete") for a generated ObjectStatus, and "" when unspecified.
func osObjectStatusFromProto(s pb.ObjectStatus) string {
	if s == pb.ObjectStatus_OBJECT_STATUS_UNSPECIFIED {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(s.String(), objectStatusProtoPrefix))
}
