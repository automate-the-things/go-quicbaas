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

package main

import (
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
)

// ObjectSDKClientFactory returns the SDK object-storage client the object
// verbs use. The client belongs to the shared SDK client; callers must not
// close it.
type ObjectSDKClientFactory func() (quicbaas.ObjectStorageClient, error)

// objectSDKClientFactory is overridden in tests.
var objectSDKClientFactory ObjectSDKClientFactory = createSDKObjectStorageClient

// createSDKObjectStorageClient returns the object-storage client of the SDK
// client bound to the active --transport and the stored session token.
func createSDKObjectStorageClient() (quicbaas.ObjectStorageClient, error) {
	sdk, err := sdkClientFactory()
	if err != nil {
		return nil, err
	}
	return sdk.ObjectStorage(), nil
}

// nanosToTimestamp converts Unix nanoseconds to a protobuf timestamp; zero
// maps to nil.
func nanosToTimestamp(ns int64) *timestamppb.Timestamp {
	if ns == 0 {
		return nil
	}
	return timestamppb.New(time.Unix(0, ns))
}

// objectStatusToProto maps an SDK status string ("active", "archived", ...)
// to the protobuf enum; an unknown status maps to UNSPECIFIED.
func objectStatusToProto(status string) pb.ObjectStatus {
	return pb.ObjectStatus(pb.ObjectStatus_value["OBJECT_STATUS_"+strings.ToUpper(status)])
}

func objectPutRespToProto(r *objectstorage.PutObjectResponse) *pb.PutObjectResponse {
	return &pb.PutObjectResponse{
		Key:       r.Key,
		ObjectId:  r.ObjectID,
		Checksum:  r.Checksum,
		Size:      r.Size,
		Backend:   r.Backend,
		Version:   r.Version,
		CreatedAt: nanosToTimestamp(r.CreatedAt),
	}
}

// objectGetRespToProto marks the object found: the SDK reports a missing
// object as an error, not as a response.
func objectGetRespToProto(r *objectstorage.GetObjectResponse) *pb.GetObjectResponse {
	return &pb.GetObjectResponse{
		Key:         r.Key,
		Value:       r.Value,
		ContentType: r.ContentType,
		Checksum:    r.Checksum,
		Size:        r.Size,
		Version:     r.Version,
		Tags:        r.Tags,
		Found:       true,
	}
}

// objectDeleteRespToProto marks a successful deletion permanent: the
// service's DeleteObject removes every backend copy and the catalog entry and
// keeps no recoverable tombstone.
func objectDeleteRespToProto(r *objectstorage.DeleteObjectResponse) *pb.DeleteObjectResponse {
	return &pb.DeleteObjectResponse{
		Key:       r.Key,
		Deleted:   r.Success,
		Permanent: r.Success,
		DeletedAt: nanosToTimestamp(r.Timestamp),
	}
}

func objectHeadRespToProto(r *objectstorage.HeadObjectResponse) *pb.HeadObjectResponse {
	return &pb.HeadObjectResponse{
		Key:         r.Key,
		Exists:      r.Exists,
		Size:        r.Size,
		Checksum:    r.Checksum,
		ContentType: r.ContentType,
		Version:     r.Version,
		ModifiedAt:  nanosToTimestamp(r.ModifiedAt),
		Tags:        r.Tags,
		Status:      objectStatusToProto(r.Status),
	}
}

func objectSummaryToProtoInfo(s *objectstorage.ObjectSummary) *pb.ObjectInfo {
	return &pb.ObjectInfo{
		Key:         s.Key,
		Size:        s.Size,
		ContentType: s.ContentType,
		Version:     s.Version,
		CreatedAt:   nanosToTimestamp(s.CreatedAt),
		ModifiedAt:  nanosToTimestamp(s.ModifiedAt),
		Tags:        s.Tags,
		Status:      objectStatusToProto(s.Status),
	}
}

func objectSummariesToProto(objects []*objectstorage.ObjectSummary) []*pb.ObjectInfo {
	out := make([]*pb.ObjectInfo, 0, len(objects))
	for _, s := range objects {
		if s != nil {
			out = append(out, objectSummaryToProtoInfo(s))
		}
	}
	return out
}

func objectListRespToProto(r *objectstorage.ListObjectsResponse) *pb.ListObjectsResponse {
	return &pb.ListObjectsResponse{
		Objects:    objectSummariesToProto(r.Objects),
		NextCursor: r.NextCursor,
		HasMore:    r.HasMore,
		Total:      r.TotalCount,
	}
}

// objectListByTenantRespToProto fills Keys from the objects and carries the
// objects themselves only when --include-metadata was given.
func objectListByTenantRespToProto(r *objectstorage.ListByTenantResponse, includeMetadata bool) *pb.ListByTenantResponse {
	keys := make([]string, 0, len(r.Objects))
	for _, s := range r.Objects {
		if s != nil {
			keys = append(keys, s.Key)
		}
	}
	out := &pb.ListByTenantResponse{
		Keys:       keys,
		NextCursor: r.NextCursor,
		HasMore:    r.HasMore,
		Total:      r.TotalCount,
	}
	if includeMetadata {
		out.Objects = objectSummariesToProto(r.Objects)
	}
	return out
}
