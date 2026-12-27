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
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/common/safeconv"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
)

// ObjectSDKClientFactory returns the SDK object-storage client the object
// verbs use and the function that releases it. A verb defers the release on
// success and error alike; on --transport embedded it also stops the
// in-process node, whose catalog and objects stay in its store
// (embeddedDataDir) for the next invocation. The release is nil
// only when the error is not.
type ObjectSDKClientFactory func() (quicbaas.ObjectStorageClient, func(), error)

// objectSDKClientFactory is overridden in tests.
var objectSDKClientFactory ObjectSDKClientFactory = createSDKObjectStorageClient

// objectSDKClient is the SDK client the object verbs share until
// releaseObjectSDKClient. It is built apart from the shared SDK client
// because its retry policy comes from the object command's --max-retries
// and --retry-backoff flags.
var (
	objectSDKClientMu sync.Mutex
	objectSDKClient   quicbaas.Client
)

// objectSDKNewClient creates the object verbs' SDK client; tests override it.
var objectSDKNewClient = quicbaas.NewClient

// createSDKObjectStorageClient returns the object-storage client of an SDK
// client bound to the active --transport and the stored session token, with
// the retry policy of --max-retries and --retry-backoff. Reads retry under
// that policy; every transport sends a put or delete once.
func createSDKObjectStorageClient() (quicbaas.ObjectStorageClient, func(), error) {
	objectSDKClientMu.Lock()
	defer objectSDKClientMu.Unlock()
	if objectSDKClient != nil {
		return objectSDKClient.ObjectStorage(), releaseObjectSDKClient, nil
	}
	if address == "" {
		return nil, nil, ErrEmptyAddress
	}
	opts, err := buildObjectSDKClientOptions()
	if err != nil {
		// Building the options may already have started the embedded node.
		_ = shutdownEmbeddedServer()
		setEmbeddedStateDir("")
		return nil, nil, err
	}
	client, err := objectSDKNewClient(address, opts...)
	if err != nil {
		_ = shutdownEmbeddedServer()
		setEmbeddedStateDir("")
		return nil, nil, errors.Wrapf(err, errors.ErrUnavailable, "createSDKObjectStorageClient", "failed to create SDK client")
	}
	objectSDKClient = client
	return client.ObjectStorage(), releaseObjectSDKClient, nil
}

// releaseObjectSDKClient closes the object verbs' SDK client and shuts down
// the embedded node, which unlocks its store for the next invocation.
// Both steps are no-ops when there is nothing to release.
func releaseObjectSDKClient() {
	objectSDKClientMu.Lock()
	client := objectSDKClient
	objectSDKClient = nil
	objectSDKClientMu.Unlock()
	if client != nil {
		_ = client.Close()
	}
	_ = shutdownEmbeddedServer()
	setEmbeddedStateDir("")
}

// embeddedObjectStateDir is the store of the object verbs' embedded node when
// neither --data-dir nor QUICBAAS_EMBEDDED_DATA_DIR names one
// (embeddedDataDir): <storage.data_dir>/embedded, where storage.data_dir comes
// from QUICBAAS_STORAGE_DATA_DIR, the config file or the default.
// embeddedObjectCaller is the subject of the object verbs on --transport
// embedded.
const embeddedObjectCaller = "embedded-cli"

// objectCallContext is the context the object verbs call the SDK with. On
// --transport embedded no server authenticates the caller, so the context
// names it: the operator of this machine's node, who acts for the system
// tenant. It never follows --tenant, which only names the tenant a call is
// about: the service refuses one that is not the caller's, as a server does.
// On every other transport the server authenticates the session token.
func objectCallContext() context.Context {
	if transport != "embedded" {
		return context.Background()
	}
	return qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject:  embeddedObjectCaller,
		TenantID: qrdbsdk.SystemTenantID,
	})
}

func embeddedObjectStateDir() string {
	dir := dataDir
	if cfg != nil && cfg.Storage.DataDir != "" {
		dir = cfg.Storage.DataDir
	}
	if dir == "" {
		dir = "data"
	}
	return filepath.Join(dir, "embedded")
}

// buildObjectSDKClientOptions is the shared SDK client's options followed by
// the object command's retry policy.
func buildObjectSDKClientOptions() ([]quicbaas.Option, error) {
	if objectMaxRetries < 0 {
		return nil, errors.Newf(errors.ErrInvalidInput, "object", "--max-retries cannot be negative: %d", objectMaxRetries)
	}
	if objectRetryBackoff < 0 {
		return nil, errors.Newf(errors.ErrInvalidInput, "object", "--retry-backoff cannot be negative: %s", objectRetryBackoff)
	}
	// On --transport embedded the node keeps its catalog and objects in a
	// persistent store even when the invocation names none, so an object put
	// by one invocation is there for the next; other transports never start the node and ignore it.
	setEmbeddedStateDir(embeddedObjectStateDir())
	opts, err := buildSDKClientOptions()
	if err != nil {
		return nil, err
	}
	return append(opts, quicbaas.WithRetry(objectMaxRetries, objectRetryBackoff)), nil
}

// objectKeyArg converts the CLI's documented bucket/key spelling to the
// catalog's namespace:path key: the first slash becomes the colon. A key
// whose bucket part (before the first slash) already has a colon is
// canonical and passes unchanged, as does a key with no slash, which the
// server validates. A colon after the first slash belongs to the path.
func objectKeyArg(key string) string {
	bucket, path, ok := strings.Cut(key, "/")
	if !ok || strings.Contains(bucket, ":") {
		return key
	}
	return bucket + ":" + path
}

// objectStorageKey maps a CLI key (objectKeyArg) and refuses, before any
// request, one the catalog cannot store: the catalog's ParseKey is the
// storage key contract, and its path takes no colon, so docs/a:b is refused
// here instead of by the server after the client is built.
func objectStorageKey(arg string) (string, error) {
	key := objectKeyArg(arg)
	if _, err := catalog.ParseKey(key); err != nil {
		return "", errors.Wrapf(err, errors.ErrInvalidInput, "object",
			"object key %q is not a storage key (<bucket>/<key>, no ':' in the key)", arg)
	}
	return key, nil
}

// objectKeyDisplay converts a catalog namespace:path key back to the
// bucket/key spelling the verbs accept, so output names an object the way
// the user typed it: the first colon becomes the slash.
func objectKeyDisplay(key string) string {
	if bucket, path, ok := strings.Cut(key, ":"); ok {
		return bucket + "/" + path
	}
	return key
}

// objectListPrefix builds the catalog prefix of object list from its
// optional positional bucket and --prefix. With a bucket the prefix is
// bucket:prefix; without one, --prefix takes the same bucket/key
// translation as a key.
func objectListPrefix(bucket, prefix string) string {
	if bucket == "" {
		return objectKeyArg(prefix)
	}
	return strings.TrimSuffix(bucket, ":") + ":" + strings.TrimPrefix(prefix, "/")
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
		Key:       objectKeyDisplay(r.Key),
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
		Key:         objectKeyDisplay(r.Key),
		Value:       r.Value,
		ContentType: r.ContentType,
		Checksum:    r.Checksum,
		Size:        r.Size,
		Version:     r.Version,
		Tags:        r.Tags,
		Found:       true,
		TenantId:    r.TenantID,
		CreatedAt:   nanosToTimestamp(r.CreatedAt),
		ModifiedAt:  nanosToTimestamp(r.ModifiedAt),
		Backend:     r.Backend,
	}
}

// objectDeleteRespToProto reports the server's outcome: Permanent only when
// the server removed every backend copy.
func objectDeleteRespToProto(r *objectstorage.DeleteObjectResponse) *pb.DeleteObjectResponse {
	return &pb.DeleteObjectResponse{
		Key:       objectKeyDisplay(r.Key),
		Deleted:   r.Success,
		Permanent: r.Success && r.Permanent,
		DeletedAt: nanosToTimestamp(r.Timestamp),
		Size:      r.Size,
	}
}

func objectHeadRespToProto(r *objectstorage.HeadObjectResponse) *pb.HeadObjectResponse {
	return &pb.HeadObjectResponse{
		Key:          objectKeyDisplay(r.Key),
		Exists:       r.Exists,
		Size:         r.Size,
		Checksum:     r.Checksum,
		ContentType:  r.ContentType,
		Version:      r.Version,
		CreatedAt:    nanosToTimestamp(r.CreatedAt),
		ModifiedAt:   nanosToTimestamp(r.ModifiedAt),
		Tags:         r.Tags,
		Status:       objectStatusToProto(r.Status),
		TenantId:     r.TenantID,
		Backend:      r.Backend,
		ReplicaCount: safeconv.IntToInt32(r.ReplicaCount),
	}
}

func objectSummaryToProtoInfo(s *objectstorage.ObjectSummary) *pb.ObjectInfo {
	return &pb.ObjectInfo{
		Key:         objectKeyDisplay(s.Key),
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
			keys = append(keys, objectKeyDisplay(s.Key))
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
