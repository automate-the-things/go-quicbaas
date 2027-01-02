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
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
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

// objectStorageMutations are the verbs sent once, never replayed: the server
// cannot tell a replay from a new request, so after a lost reply a retried
// delete could remove an object written since, and a retried put could
// overwrite one.
var objectStorageMutations = map[string]bool{
	"PutObject":    true,
	"DeleteObject": true,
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

// osRequestTenant is the tenant an object request names: the request's, else
// the one bound to ctx by transport.ContextWithTenant, which also travels as
// x-tenant-id metadata. A request and a context naming different tenants are
// refused before anything is sent.
func osRequestTenant(ctx context.Context, method, tenantID string) (string, error) {
	bound := transport.TenantFromContext(ctx)
	if tenantID != "" && bound != "" && tenantID != bound {
		return "", errors.NewInvalidInput("grpc.objectstorage."+method,
			"the request names tenant "+strconv.Quote(tenantID)+" and the context is bound to tenant "+strconv.Quote(bound))
	}
	if tenantID == "" {
		return bound, nil
	}
	return tenantID, nil
}

func osPutObject(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.PutObjectRequest)
	if !ok || r == nil {
		return nil, osInvalidRequest("PutObject")
	}
	replication, err := osReplicationPolicyToProto(r.ReplicationPolicy)
	if err != nil {
		return nil, err
	}
	archive, err := osArchivePolicyToProto(r.ArchivePolicy)
	if err != nil {
		return nil, err
	}
	retention, err := osRetentionPolicyToProto(r.RetentionPolicy)
	if err != nil {
		return nil, err
	}
	tenantID, err := osRequestTenant(ctx, "PutObject", r.TenantID)
	if err != nil {
		return nil, err
	}
	resp, err := client.PutObject(ctx, &pb.PutObjectRequest{
		Key:               r.Key,
		Value:             r.Value,
		ContentType:       r.ContentType,
		TenantId:          tenantID,
		ShardId:           r.ShardID,
		Tags:              r.Tags,
		TargetBackend:     r.TargetBackend,
		Checksum:          r.Checksum,
		ReplicationPolicy: replication,
		ArchivePolicy:     archive,
		RetentionPolicy:   retention,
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

// osGetObjectMaxMsgSize lets a download carry any object the node's gRPC
// server accepts on upload (a 10 MiB message) plus the reply's metadata and
// framing; gRPC's default 4 MiB receive limit would refuse an object the same
// client could store.
const osGetObjectMaxMsgSize = 10<<20 + 1<<20

func osGetObject(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.GetObjectRequest)
	if !ok || r == nil {
		return nil, osInvalidRequest("GetObject")
	}
	tenantID, err := osRequestTenant(ctx, "GetObject", r.TenantID)
	if err != nil {
		return nil, err
	}
	resp, err := client.GetObject(ctx, &pb.GetObjectRequest{
		Key:             r.Key,
		TenantId:        tenantID,
		IncludeMetadata: r.IncludeMetadata,
	}, grpc.MaxCallRecvMsgSize(osGetObjectMaxMsgSize))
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
		TenantID:    osStringField(resp, "tenant_id", osGetTenantIDField),
		CreatedAt:   osTimestampField(resp, "created_at", osGetCreatedAtField),
		ModifiedAt:  osTimestampField(resp, "modified_at", osGetModifiedAtField),
		Backend:     osStringField(resp, "backend", osGetBackendField),
	}, nil
}

// The owner, timestamps, backend and replica count of the object replies
// are read by field name, not through generated accessors: the SDK module
// requires a released root module whose generated types may predate those
// fields, and Go ignores the SDK's replace directive in a consumer's build.
// A field the linked generated type lacks is decoded from the message's
// unknown fields by its number, so a newer server's values survive.

// Field numbers of the reply fields read by name, from api/proto/objectstorage.proto.
const (
	osGetTenantIDField      protowire.Number = 16
	osGetCreatedAtField     protowire.Number = 17
	osGetModifiedAtField    protowire.Number = 18
	osGetBackendField       protowire.Number = 19
	osHeadTenantIDField     protowire.Number = 16
	osHeadBackendField      protowire.Number = 17
	osHeadReplicaCountField protowire.Number = 18
	osHeadCreatedAtField    protowire.Number = 19
	osDeleteSizeField       protowire.Number = 16
)

// osField returns the value of m's field name, and whether m sets it.
func osField(m proto.Message, name protoreflect.Name) (protoreflect.Value, protoreflect.FieldDescriptor, bool) {
	msg := m.ProtoReflect()
	fd := msg.Descriptor().Fields().ByName(name)
	if fd == nil || fd.IsList() || fd.IsMap() || !msg.Has(fd) {
		return protoreflect.Value{}, nil, false
	}
	return msg.Get(fd), fd, true
}

// osStringField returns m's string field name, or "".
func osStringField(m proto.Message, name protoreflect.Name, num protowire.Number) string {
	v, fd, ok := osField(m, name)
	if ok {
		if fd.Kind() != protoreflect.StringKind {
			return ""
		}
		return v.String()
	}
	if osDeclares(m, name) {
		return ""
	}
	b, found := osUnknownBytes(m, num)
	if !found || !utf8.Valid(b) {
		return ""
	}
	return string(b)
}

// osInt32Field returns m's int32 field name, or 0.
func osInt32Field(m proto.Message, name protoreflect.Name, num protowire.Number) int {
	v, fd, ok := osField(m, name)
	if ok {
		if fd.Kind() != protoreflect.Int32Kind {
			return 0
		}
		return int(v.Int())
	}
	if osDeclares(m, name) {
		return 0
	}
	u, found := osUnknownVarint(m, num)
	if !found || u > math.MaxInt32 {
		return 0
	}
	return int(u)
}

// osInt64Field returns m's 64-bit integer field, or 0 when m does not carry
// it. Only sizes are read with it, so a negative value reads as 0.
func osInt64Field(m proto.Message, name protoreflect.Name, num protowire.Number) int64 {
	v, fd, ok := osField(m, name)
	if ok {
		if fd.Kind() != protoreflect.Int64Kind {
			return 0
		}
		return max(v.Int(), 0)
	}
	if osDeclares(m, name) {
		return 0
	}
	u, found := osUnknownVarint(m, num)
	if !found || u > math.MaxInt64 {
		return 0
	}
	return int64(u)
}

// osTimestampField returns m's google.protobuf.Timestamp field name as Unix
// nanoseconds, or 0.
func osTimestampField(m proto.Message, name protoreflect.Name, num protowire.Number) int64 {
	v, fd, ok := osField(m, name)
	if ok {
		if fd.Kind() != protoreflect.MessageKind {
			return 0
		}
		ts, isTS := v.Message().Interface().(*timestamppb.Timestamp)
		if !isTS {
			return 0
		}
		return timestampToUnixNano(ts)
	}
	if osDeclares(m, name) {
		return 0
	}
	b, found := osUnknownBytes(m, num)
	if !found {
		return 0
	}
	ts := &timestamppb.Timestamp{}
	if err := proto.Unmarshal(b, ts); err != nil {
		return 0
	}
	return timestampToUnixNano(ts)
}

// osDeclares reports whether m's linked descriptor declares the field name.
func osDeclares(m proto.Message, name protoreflect.Name) bool {
	return m.ProtoReflect().Descriptor().Fields().ByName(name) != nil
}

// osUnknownField returns the last occurrence of field num of wire type typ
// among m's unknown fields. A generated type that predates a field keeps the
// field's bytes as unknown, so the SDK reads it by its number.
func osUnknownField(m proto.Message, num protowire.Number, typ protowire.Type) ([]byte, bool) {
	raw := m.ProtoReflect().GetUnknown()
	var (
		value []byte
		found bool
	)
	for len(raw) > 0 {
		n, t, tagLen := protowire.ConsumeTag(raw)
		if tagLen < 0 {
			return nil, false
		}
		valLen := protowire.ConsumeFieldValue(n, t, raw[tagLen:])
		if valLen < 0 {
			return nil, false
		}
		if n == num && t == typ {
			value, found = raw[tagLen:tagLen+valLen], true
		}
		raw = raw[tagLen+valLen:]
	}
	return value, found
}

// osUnknownBytes returns the payload of the length-delimited unknown field num.
func osUnknownBytes(m proto.Message, num protowire.Number) ([]byte, bool) {
	v, ok := osUnknownField(m, num, protowire.BytesType)
	if !ok {
		return nil, false
	}
	b, n := protowire.ConsumeBytes(v)
	if n < 0 {
		return nil, false
	}
	return b, true
}

// osUnknownVarint returns the value of the varint unknown field num.
func osUnknownVarint(m proto.Message, num protowire.Number) (uint64, bool) {
	v, ok := osUnknownField(m, num, protowire.VarintType)
	if !ok {
		return 0, false
	}
	u, n := protowire.ConsumeVarint(v)
	if n < 0 {
		return 0, false
	}
	return u, true
}

// errSoftDeleteUnsupported refuses a DeleteObject without Permanent: the
// server keeps no soft-deleted copy.
var errSoftDeleteUnsupported = errors.NewInvalidInput("grpc.objectstorage.DeleteObject",
	"soft delete is not supported: set Permanent to delete the object and its backend copies")

func osDeleteObject(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.DeleteObjectRequest)
	if !ok || r == nil {
		return nil, osInvalidRequest("DeleteObject")
	}
	// permanent=false is the contract's soft delete, which the server does
	// not keep (it removes the object and its backend copies): refuse it
	// here, before any request is sent.
	if !r.Permanent {
		return nil, errSoftDeleteUnsupported
	}
	tenantID, err := osRequestTenant(ctx, "DeleteObject", r.TenantID)
	if err != nil {
		return nil, err
	}
	resp, err := client.DeleteObject(ctx, &pb.DeleteObjectRequest{
		Key:       r.Key,
		TenantId:  tenantID,
		Permanent: r.Permanent,
	})
	if err != nil {
		return nil, convertGRPCError(err, "grpc.objectstorage.DeleteObject")
	}
	return &objectstorage.DeleteObjectResponse{
		Key:       resp.GetKey(),
		Success:   resp.GetDeleted(),
		Timestamp: timestampToUnixNano(resp.GetDeletedAt()),
		Permanent: resp.GetPermanent(),
		Size:      osInt64Field(resp, "size", osDeleteSizeField),
	}, nil
}

func osHeadObject(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.HeadObjectRequest)
	if !ok || r == nil {
		return nil, osInvalidRequest("HeadObject")
	}
	tenantID, err := osRequestTenant(ctx, "HeadObject", r.TenantID)
	if err != nil {
		return nil, err
	}
	resp, err := client.HeadObject(ctx, &pb.HeadObjectRequest{
		Key:      r.Key,
		TenantId: tenantID,
	})
	if err != nil {
		return nil, convertGRPCError(err, "grpc.objectstorage.HeadObject")
	}
	return &objectstorage.HeadObjectResponse{
		Key:          resp.GetKey(),
		Exists:       resp.GetExists(),
		ContentType:  resp.GetContentType(),
		Size:         resp.GetSize(),
		Checksum:     resp.GetChecksum(),
		Version:      resp.GetVersion(),
		Tags:         resp.GetTags(),
		TenantID:     osStringField(resp, "tenant_id", osHeadTenantIDField),
		Status:       osObjectStatusFromProto(resp.GetStatus()),
		CreatedAt:    osTimestampField(resp, "created_at", osHeadCreatedAtField),
		ModifiedAt:   timestampToUnixNano(resp.GetModifiedAt()),
		Backend:      osStringField(resp, "backend", osHeadBackendField),
		ReplicaCount: osInt32Field(resp, "replica_count", osHeadReplicaCountField),
	}, nil
}

func osListObjects(ctx context.Context, client pb.ObjectStorageServiceClient, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.ListObjectsRequest)
	if !ok || r == nil {
		return nil, osInvalidRequest("ListObjects")
	}
	tenantID, err := osRequestTenant(ctx, "ListObjects", r.TenantID)
	if err != nil {
		return nil, err
	}
	resp, err := client.ListObjects(ctx, &pb.ListObjectsRequest{
		Prefix:          r.Prefix,
		TenantId:        tenantID,
		Limit:           wireInt32(r.Limit),
		Cursor:          r.Cursor,
		IncludeMetadata: r.IncludeTags,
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
	tenantID, err := osRequestTenant(ctx, "ListByTenant", r.TenantID)
	if err != nil {
		return nil, err
	}
	resp, err := client.ListByTenant(ctx, &pb.ListByTenantRequest{
		TenantId:        tenantID,
		Limit:           wireInt32(r.Limit),
		Cursor:          r.Cursor,
		IncludeMetadata: true,
	})
	if err != nil {
		return nil, convertGRPCError(err, "grpc.objectstorage.ListByTenant")
	}
	// The SDK's summaries carry size, version and times on every call;
	// IncludeTags decides the tags alone. The wire's metadata bit asks for
	// both, so it is always set and the tags are dropped when not wanted.
	objects := osObjectSummariesFromProto(resp.GetObjects())
	if len(objects) == 0 && len(resp.GetKeys()) > 0 {
		// A server that sends keys only has no summaries to give; one made
		// from the key alone would report zero size and version as the
		// object's.
		return nil, errors.NewUnimplemented("grpc.objectstorage.ListByTenant",
			"the server returned no object metadata for the tenant listing")
	}
	if !r.IncludeTags {
		for _, o := range objects {
			o.Tags = nil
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

// osPutPolicyOp is the operation the per-object upload policy errors name.
const osPutPolicyOp = "grpc.objectstorage.PutObject"

// osPolicyInt32 is v as the proto's int32, refusing a value the field cannot
// carry rather than clamping it.
func osPolicyInt32(field string, v int) (int32, error) {
	if v < 0 || v > math.MaxInt32 {
		return 0, errors.NewInvalidInput(osPutPolicyOp,
			field+" must be between 0 and "+strconv.Itoa(math.MaxInt32)+", got "+strconv.Itoa(v))
	}
	return int32(v), nil
}

// osReplicationPolicyToProto converts the upload's replication override; nil
// stays nil so the namespace policy applies.
func osReplicationPolicyToProto(p *objectstorage.ReplicationPolicy) (*pb.ReplicationPolicy, error) {
	if p == nil {
		return nil, nil
	}
	mode := pb.ReplicationMode_REPLICATION_MODE_UNSPECIFIED
	if p.Mode != "" {
		v, ok := pb.ReplicationMode_value["REPLICATION_MODE_"+strings.ToUpper(string(p.Mode))]
		if !ok {
			return nil, errors.NewInvalidInput(osPutPolicyOp, "unknown replication mode "+strconv.Quote(string(p.Mode)))
		}
		mode = pb.ReplicationMode(v)
	}
	minReplicas, err := osPolicyInt32("replication min replicas", p.MinReplicas)
	if err != nil {
		return nil, err
	}
	priority, err := osPolicyInt32("replication priority", p.Priority)
	if err != nil {
		return nil, err
	}
	return &pb.ReplicationPolicy{
		Enabled:      p.Enabled,
		MinReplicas:  minReplicas,
		TargetStores: p.TargetStores,
		Mode:         mode,
		Priority:     priority,
	}, nil
}

// osArchivePolicyToProto converts the upload's archive override; nil stays
// nil so the namespace policy applies.
func osArchivePolicyToProto(p *objectstorage.ArchivePolicy) (*pb.ArchivePolicy, error) {
	if p == nil {
		return nil, nil
	}
	afterDays, err := osPolicyInt32("archive after days", p.ArchiveAfterDays)
	if err != nil {
		return nil, err
	}
	level, err := osPolicyInt32("archive compression level", p.CompressionLevel)
	if err != nil {
		return nil, err
	}
	return &pb.ArchivePolicy{
		Enabled:           p.Enabled,
		ArchiveAfterDays:  afterDays,
		TargetStore:       p.TargetStore,
		DeleteFromPrimary: p.DeleteFromPrimary,
		CompressionLevel:  level,
	}, nil
}

// osRetentionPolicyToProto converts the upload's retention override; nil
// stays nil so the namespace policy applies. The proto has no delete-after
// time, so a policy that sets one is refused rather than stored without it.
func osRetentionPolicyToProto(p *objectstorage.RetentionPolicy) (*pb.RetentionPolicy, error) {
	if p == nil {
		return nil, nil
	}
	if p.DeleteAfter != 0 {
		return nil, errors.NewUnimplemented(osPutPolicyOp,
			"a retention delete-after time is not carried by the gRPC upload; use retention days")
	}
	days, err := osPolicyInt32("retention days", p.RetentionDays)
	if err != nil {
		return nil, err
	}
	versions, err := osPolicyInt32("retention max versions", p.MaxVersions)
	if err != nil {
		return nil, err
	}
	return &pb.RetentionPolicy{
		Enabled:       p.Enabled,
		RetentionDays: days,
		MaxVersions:   versions,
	}, nil
}
