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
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	apigrpc "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// fakeObjectSDK is an SDK object-storage client that records each request
// and returns canned responses. Methods it does not override panic through
// the nil embedded interface, so a verb that strays is caught.
type fakeObjectSDK struct {
	objectstorage.Client

	err error

	putReq     *objectstorage.PutObjectRequest
	getReq     *objectstorage.GetObjectRequest
	deleteReq  *objectstorage.DeleteObjectRequest
	headReq    *objectstorage.HeadObjectRequest
	listReq    *objectstorage.ListObjectsRequest
	byTenantRq *objectstorage.ListByTenantRequest

	getResp    *objectstorage.GetObjectResponse
	deleteResp *objectstorage.DeleteObjectResponse
}

func (f *fakeObjectSDK) PutObject(_ context.Context, req *objectstorage.PutObjectRequest) (*objectstorage.PutObjectResponse, error) {
	f.putReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &objectstorage.PutObjectResponse{Key: req.Key, ObjectID: 1, Size: int64(len(req.Value)), Version: 1}, nil
}

func (f *fakeObjectSDK) GetObject(_ context.Context, req *objectstorage.GetObjectRequest) (*objectstorage.GetObjectResponse, error) {
	f.getReq = req
	if f.err != nil {
		return nil, f.err
	}
	if f.getResp != nil {
		return f.getResp, nil
	}
	return &objectstorage.GetObjectResponse{Key: req.Key, Value: []byte("v")}, nil
}

func (f *fakeObjectSDK) DeleteObject(_ context.Context, req *objectstorage.DeleteObjectRequest) (*objectstorage.DeleteObjectResponse, error) {
	f.deleteReq = req
	if f.err != nil {
		return nil, f.err
	}
	if f.deleteResp != nil {
		return f.deleteResp, nil
	}
	return &objectstorage.DeleteObjectResponse{Key: req.Key, Success: true, Permanent: req.Permanent}, nil
}

func (f *fakeObjectSDK) HeadObject(_ context.Context, req *objectstorage.HeadObjectRequest) (*objectstorage.HeadObjectResponse, error) {
	f.headReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &objectstorage.HeadObjectResponse{Key: req.Key, Exists: true, Status: "active"}, nil
}

func (f *fakeObjectSDK) ListObjects(_ context.Context, req *objectstorage.ListObjectsRequest) (*objectstorage.ListObjectsResponse, error) {
	f.listReq = req
	if f.err != nil {
		return nil, f.err
	}
	return &objectstorage.ListObjectsResponse{Objects: []*objectstorage.ObjectSummary{{Key: "ns:a"}}, TotalCount: 1}, nil
}

func (f *fakeObjectSDK) ListByTenant(_ context.Context, req *objectstorage.ListByTenantRequest) (*objectstorage.ListByTenantResponse, error) {
	f.byTenantRq = req
	if f.err != nil {
		return nil, f.err
	}
	return &objectstorage.ListByTenantResponse{Objects: []*objectstorage.ObjectSummary{{Key: "ns:a"}}, TotalCount: 1}, nil
}

// useFakeObjectSDK swaps objectSDKClientFactory and the object flag globals
// for the test and restores them in t.Cleanup.
func useFakeObjectSDK(t *testing.T, fake *fakeObjectSDK) {
	t.Helper()
	origFactory := objectSDKClientFactory
	origTenant := globalTenantID
	origFile, origContentType, origTags, origMeta := objectFile, objectContentType, objectTags, objectMetadata
	origInclude, origOutput, origPrefix := objectIncludeMeta, objectOutputPath, objectPrefix
	origLimit, origCursor, origFormat := objectLimit, objectCursor, objectOutputFormat
	t.Cleanup(func() {
		objectSDKClientFactory = origFactory
		objectOutputFormat = origFormat
		globalTenantID = origTenant
		objectFile, objectContentType, objectTags, objectMetadata = origFile, origContentType, origTags, origMeta
		objectIncludeMeta, objectOutputPath, objectPrefix = origInclude, origOutput, origPrefix
		objectLimit, objectCursor = origLimit, origCursor
	})
	objectSDKClientFactory = func() (quicbaas.ObjectStorageClient, func(), error) {
		return fake, func() {}, nil
	}
	globalTenantID = "tenant-a"
	objectFile, objectContentType, objectTags, objectMetadata = "", "", nil, ""
	objectIncludeMeta, objectOutputPath, objectPrefix = false, "", ""
	objectLimit, objectCursor, objectOutputFormat = 0, "", "table"
	origPermanent := objectDeletePermanent
	t.Cleanup(func() { objectDeletePermanent = origPermanent })
	objectDeletePermanent = true
}

func TestObjectSDK_PutPassesKeyValueAndTenant(t *testing.T) {
	fake := &fakeObjectSDK{}
	useFakeObjectSDK(t, fake)

	path := filepath.Join(t.TempDir(), "data.bin")
	require.NoError(t, os.WriteFile(path, []byte("hello"), 0600))
	objectFile = path
	objectContentType = "text/plain"
	objectTags = map[string]string{"env": "test"}

	require.NoError(t, runObjectPutCommand(nil, []string{"ns:obj"}))
	require.NotNil(t, fake.putReq)
	assert.Equal(t, "ns:obj", fake.putReq.Key)
	assert.Equal(t, []byte("hello"), fake.putReq.Value)
	assert.Equal(t, "text/plain", fake.putReq.ContentType)
	assert.Equal(t, map[string]string{"env": "test"}, fake.putReq.Tags)
	assert.Equal(t, "tenant-a", fake.putReq.TenantID)
}

func TestObjectSDK_GetPrintsValueAndMapsFound(t *testing.T) {
	fake := &fakeObjectSDK{getResp: &objectstorage.GetObjectResponse{Key: "ns:obj", Value: []byte("payload")}}
	useFakeObjectSDK(t, fake)
	objectIncludeMeta = true
	objectOutputPath = filepath.Join(t.TempDir(), "out.bin")

	require.NoError(t, runObjectGetCommand(nil, []string{"ns:obj"}))
	require.NotNil(t, fake.getReq)
	assert.Equal(t, "ns:obj", fake.getReq.Key)
	assert.Equal(t, "tenant-a", fake.getReq.TenantID)
	assert.True(t, fake.getReq.IncludeMetadata)
	got, err := os.ReadFile(objectOutputPath)
	require.NoError(t, err)
	assert.Equal(t, []byte("payload"), got)

	objectOutputPath = ""
	require.NoError(t, runObjectGetCommand(nil, []string{"ns:obj"}))
	assert.True(t, objectGetRespToProto(fake.getResp).Found)
}

func TestObjectSDK_GetNotFoundIsError(t *testing.T) {
	fake := &fakeObjectSDK{err: sdkerrors.NewNotFound("GetObject", "object not found")}
	useFakeObjectSDK(t, fake)

	assert.Error(t, runObjectGetCommand(nil, []string{"ns:missing"}))
	require.NotNil(t, fake.getReq)
	assert.Equal(t, "tenant-a", fake.getReq.TenantID)
}

func TestObjectSDK_DeleteHeadListListByTenant(t *testing.T) {
	fake := &fakeObjectSDK{}
	useFakeObjectSDK(t, fake)
	objectPrefix = "docs/"
	objectLimit = 7
	objectCursor = "c1"
	objectIncludeMeta = true

	require.NoError(t, runObjectDeleteCommand(nil, []string{"ns:obj"}))
	require.NotNil(t, fake.deleteReq)
	assert.Equal(t, "ns:obj", fake.deleteReq.Key)
	assert.Equal(t, "tenant-a", fake.deleteReq.TenantID)
	assert.True(t, fake.deleteReq.Permanent)

	require.NoError(t, runObjectHeadCommand(nil, []string{"ns:obj"}))
	require.NotNil(t, fake.headReq)
	assert.Equal(t, "ns:obj", fake.headReq.Key)
	assert.Equal(t, "tenant-a", fake.headReq.TenantID)

	require.NoError(t, runObjectListCommand(nil, []string{"ns"}))
	require.NotNil(t, fake.listReq)
	assert.Equal(t, "ns:docs/", fake.listReq.Prefix)
	assert.Equal(t, "tenant-a", fake.listReq.TenantID)
	assert.Equal(t, 7, fake.listReq.Limit)
	assert.Equal(t, "c1", fake.listReq.Cursor)
	assert.True(t, fake.listReq.IncludeTags)

	require.NoError(t, runObjectListByTenantCommand(nil, nil))
	require.NotNil(t, fake.byTenantRq)
	assert.Equal(t, "tenant-a", fake.byTenantRq.TenantID)
	assert.Equal(t, 7, fake.byTenantRq.Limit)
	assert.Equal(t, "c1", fake.byTenantRq.Cursor)
	assert.True(t, fake.byTenantRq.IncludeTags)
}

// P1: without --tenant the root flag holds the system tenant, which a tenant
// user may not name. The verbs leave the request's tenant empty, so the
// server acts for the authenticated tenant, instead of asking for the system
// tenant's objects.
func TestObjectSDK_NoTenantFlagNamesNoTenant(t *testing.T) {
	fake := &fakeObjectSDK{getResp: &objectstorage.GetObjectResponse{Key: "ns:obj", Value: []byte("v")}}
	useFakeObjectSDK(t, fake)
	globalTenantID = qrdbsdk.SystemTenantID
	require.False(t, rootCmd.PersistentFlags().Lookup("tenant").Changed)

	in := filepath.Join(t.TempDir(), "in.bin")
	require.NoError(t, os.WriteFile(in, []byte("v"), 0600))
	objectFile = in
	require.NoError(t, runObjectPutCommand(nil, []string{"ns:obj"}))
	objectFile, objectOutputPath = "", filepath.Join(t.TempDir(), "out.bin")
	require.NoError(t, runObjectGetCommand(nil, []string{"ns:obj"}))
	require.NoError(t, runObjectDeleteCommand(nil, []string{"ns:obj"}))
	require.NoError(t, runObjectHeadCommand(nil, []string{"ns:obj"}))
	require.NoError(t, runObjectListCommand(nil, []string{"ns"}))

	assert.Empty(t, fake.putReq.TenantID, "put")
	assert.Empty(t, fake.getReq.TenantID, "get")
	assert.Empty(t, fake.deleteReq.TenantID, "delete")
	assert.Empty(t, fake.headReq.TenantID, "head")
	assert.Empty(t, fake.listReq.TenantID, "list")
}

// objectTenantToken is the platform token writeValidTokenFile stores; the
// authorizer below issues it to a user of tenant-a.
const objectTenantToken = "test-platform-token"

// objectTenantAuthorizer accepts objectTenantToken alone, for the object
// permissions the put and get need, as a user of tenant-a.
type objectTenantAuthorizer struct{}

func (objectTenantAuthorizer) Authorize(_ context.Context, token, requiredPerm, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	if token != objectTenantToken {
		return nil, errors.New("unknown token")
	}
	if !strings.HasPrefix(requiredPerm, "objstore:") {
		return nil, errors.New("permission not granted: " + requiredPerm)
	}
	return &platformtoken.AuthorizedContext{Subject: "u1", Username: "alice", TenantID: "tenant-a", Scopes: []string{requiredPerm}}, nil
}

// objectTenantRBAC allows a user of tenant-a.
type objectTenantRBAC struct{}

func (objectTenantRBAC) Authorize(_ context.Context, identity *qrdbsdk.Identity, _, _ string) error {
	if identity == nil || identity.TenantID != "tenant-a" {
		return errors.New("not a user of tenant-a")
	}
	return nil
}

// objectCallLog records, per gRPC method, the tenants the caller named in
// x-tenant-id metadata.
type objectCallLog struct {
	mu    sync.Mutex
	named map[string][]string
}

func (l *objectCallLog) intercept(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	l.mu.Lock()
	l.named[path.Base(info.FullMethod)] = append([]string{}, md.Get("x-tenant-id")...)
	l.mu.Unlock()
	return handler(ctx, req)
}

// startObjectTenantServer serves the module's object handler over svc behind
// its authorization interceptor and TLS. It returns the address, the file of
// the CA the client trusts and the log of the calls it got.
func startObjectTenantServer(t *testing.T, svc service.ObjectStorageService) (addr, caFile string, calls *objectCallLog) {
	t.Helper()
	// httptest supplies the certificate for 127.0.0.1; it serves nothing.
	certSource := httptest.NewTLSServer(http.NotFoundHandler())
	certSource.Close()
	caFile = filepath.Join(t.TempDir(), "ca.crt")
	require.NoError(t, os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certSource.Certificate().Raw}), 0600))

	calls = &objectCallLog{named: map[string][]string{}}
	srv := grpc.NewServer(
		grpc.Creds(credentials.NewServerTLSFromCert(&certSource.TLS.Certificates[0])),
		grpc.ChainUnaryInterceptor(calls.intercept, apigrpc.UnaryAuthorizationInterceptor(objectTenantAuthorizer{}, apigrpc.WithRBACAuthorizer(objectTenantRBAC{}))),
	)
	apigrpc.RegisterObjectStorageServer(srv, svc)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.Stop()
		require.NoError(t, <-served)
	})
	return lis.Addr().String(), caFile, calls
}

// A tenant user who names no --tenant stores and reads the object as their
// own tenant: the put and the get run through the real SDK client against
// the authenticating server, the stored owner is the credential's tenant,
// and neither call names the system tenant the flag defaults to.
func TestObjectSDK_NoTenantFlagStoresUnderCredentialTenant(t *testing.T) {
	svc := newRealCatalogObjectService(t)
	addr, caFile, calls := startObjectTenantServer(t, svc)

	useFakeObjectSDK(t, &fakeObjectSDK{})
	tenantFlag, transportFlag := rootCmd.PersistentFlags().Lookup("tenant"), rootCmd.PersistentFlags().Lookup("transport")
	origTenantChanged, origTransportChanged := tenantFlag.Changed, transportFlag.Changed
	origAddr, origTransport, origTimeout, origDataDir := address, transport, globalTimeout, dataDir
	origCA, origCert, origKey, origTokenFile := tlsCA, tlsCert, tlsKey, authTokenFile
	origClient := objectSDKClient
	t.Cleanup(func() {
		releaseObjectSDKClient()
		tenantFlag.Changed, transportFlag.Changed = origTenantChanged, origTransportChanged
		address, transport, globalTimeout, dataDir = origAddr, origTransport, origTimeout, origDataDir
		tlsCA, tlsCert, tlsKey, authTokenFile = origCA, origCert, origKey, origTokenFile
		objectSDKClient = origClient
	})
	objectSDKClient, objectSDKClientFactory = nil, createSDKObjectStorageClient
	address, transport, globalTimeout, dataDir = addr, "grpc", 10*time.Second, t.TempDir()
	tlsCA, tlsCert, tlsKey, authTokenFile = caFile, "", "", writeValidTokenFile(t)
	globalTenantID = qrdbsdk.SystemTenantID
	tenantFlag.Changed, transportFlag.Changed = false, true

	dir := t.TempDir()
	objectFile = filepath.Join(dir, "in.bin")
	require.NoError(t, os.WriteFile(objectFile, []byte("tenant bytes"), 0600))
	require.NoError(t, runObjectPutCommand(nil, []string{"docs/a.txt"}))

	objectFile, objectOutputPath = "", filepath.Join(dir, "out.bin")
	require.NoError(t, runObjectGetCommand(nil, []string{"docs/a.txt"}))
	got, err := os.ReadFile(objectOutputPath)
	require.NoError(t, err)
	assert.Equal(t, "tenant bytes", string(got))

	stored, err := svc.GetObject(tenantctx.WithTenant(context.Background(), "tenant-a"), &service.GetObjectRequest{Key: "docs:a.txt"})
	require.NoError(t, err)
	assert.Equal(t, "tenant-a", stored.TenantID, "the stored owner")
	_, err = svc.GetObject(tenantctx.WithTenant(context.Background(), qrdbsdk.SystemTenantID), &service.GetObjectRequest{Key: "docs:a.txt"})
	require.Error(t, err, "the system tenant holds the object")

	calls.mu.Lock()
	defer calls.mu.Unlock()
	assert.Equal(t, map[string][]string{"PutObject": {}, "GetObject": {}}, calls.named, "tenants named in the metadata")
}

func TestObjectSDK_FactoryErrorPropagates(t *testing.T) {
	useFakeObjectSDK(t, &fakeObjectSDK{})
	want := errors.New("no sdk client")
	objectSDKClientFactory = func() (quicbaas.ObjectStorageClient, func(), error) { return nil, nil, want }

	path := filepath.Join(t.TempDir(), "data.bin")
	require.NoError(t, os.WriteFile(path, []byte("x"), 0600))
	objectFile = path

	assert.ErrorIs(t, runObjectPutCommand(nil, []string{"ns:obj"}), want)
	assert.ErrorIs(t, runObjectGetCommand(nil, []string{"ns:obj"}), want)
	assert.ErrorIs(t, runObjectDeleteCommand(nil, []string{"ns:obj"}), want)
	assert.ErrorIs(t, runObjectHeadCommand(nil, []string{"ns:obj"}), want)
	assert.ErrorIs(t, runObjectListCommand(nil, []string{"ns"}), want)
	assert.ErrorIs(t, runObjectListByTenantCommand(nil, nil), want)
}

// The server keeps no soft-deleted copy, so `object delete` needs
// --permanent: without it the verb is refused before any client is built,
// and with it the request asks for a permanent delete.
func TestObjectSDK_DeleteNeedsPermanent(t *testing.T) {
	fake := &fakeObjectSDK{}
	useFakeObjectSDK(t, fake)
	built := 0
	objectSDKClientFactory = func() (quicbaas.ObjectStorageClient, func(), error) {
		built++
		return fake, func() {}, nil
	}

	require.NotNil(t, newObjectDeleteCommand().Flags().Lookup("permanent"))
	assert.NotNil(t, newObjectMigrateCommand().Flags().Lookup("delete-source"))

	objectDeletePermanent = false
	err := runObjectDeleteCommand(nil, []string{"bucket/obj"})
	require.ErrorIs(t, err, errObjectSoftDeleteUnsupported)
	assert.Contains(t, err.Error(), "pass --permanent")
	assert.Zero(t, built, "no client is built for a refused delete")
	assert.Nil(t, fake.deleteReq)

	objectDeletePermanent = true
	require.NoError(t, runObjectDeleteCommand(nil, []string{"bucket/obj"}))
	require.NotNil(t, fake.deleteReq)
	assert.Equal(t, "bucket:obj", fake.deleteReq.Key)
	assert.True(t, fake.deleteReq.Permanent)
}

// `object list [bucket]` takes the bucket as a positional argument and
// lists the catalog prefix bucket:prefix.
func TestObjectSDK_ListTakesBucketArgument(t *testing.T) {
	cmd := newObjectListCommand()
	require.NoError(t, cmd.Args(cmd, []string{"mybucket"}))
	require.NoError(t, cmd.Args(cmd, nil))
	require.Error(t, cmd.Args(cmd, []string{"a", "b"}))
	assert.NotNil(t, cmd.Flags().Lookup("prefix"))

	fake := &fakeObjectSDK{}
	useFakeObjectSDK(t, fake)
	objectPrefix = "images/"
	require.NoError(t, runObjectListCommand(nil, []string{"mybucket"}))
	require.NotNil(t, fake.listReq)
	assert.Equal(t, "mybucket:images/", fake.listReq.Prefix)

	objectPrefix = "mybucket/images/"
	require.NoError(t, runObjectListCommand(nil, nil))
	assert.Equal(t, "mybucket:images/", fake.listReq.Prefix)
}

func TestObjectKeyArgAndListPrefix(t *testing.T) {
	assert.Equal(t, "ns:obj", objectKeyArg("ns:obj"))
	assert.Equal(t, "ns:a/b", objectKeyArg("ns:a/b"))
	assert.Equal(t, "bucket:a/b.txt", objectKeyArg("bucket/a/b.txt"))
	assert.Equal(t, "plain", objectKeyArg("plain"))
	// A colon after the first slash stays in the path, where the catalog
	// refuses it (TestObjectStorageKey_MatchesTheCatalogContract).
	assert.Equal(t, "docs:a:b", objectKeyArg("docs/a:b"))

	// Output shows the bucket/key spelling the verbs accept.
	assert.Equal(t, "docs/2026/report.pdf", objectKeyDisplay("docs:2026/report.pdf"))
	assert.Equal(t, "docs/a:b", objectKeyDisplay("docs:a:b"))
	assert.Equal(t, "plain", objectKeyDisplay("plain"))
	assert.Equal(t, "", objectKeyDisplay(""))

	assert.Equal(t, "", objectListPrefix("", ""))
	assert.Equal(t, "b:docs/", objectListPrefix("", "b/docs/"))
	assert.Equal(t, "b:docs/", objectListPrefix("b", "docs/"))
	assert.Equal(t, "b:docs/", objectListPrefix("b:", "/docs/"))
	assert.Equal(t, "b:", objectListPrefix("b", ""))
}

// P1: the CLI accepts only keys the real catalog stores. catalog.ParseKey is
// the storage key contract; its path takes no colon, so docs/a:b, which maps
// to docs:a:b, is refused before any request, and every accepted spelling
// parses.
func TestObjectStorageKey_MatchesTheCatalogContract(t *testing.T) {
	for _, arg := range []string{"ns:obj", "ns:a/b", "bucket/a/b.txt", "docs/2026/report.pdf"} {
		key, err := objectStorageKey(arg)
		require.NoError(t, err, arg)
		_, err = catalog.ParseKey(key)
		require.NoError(t, err, "the catalog stores %q (%q)", arg, key)
	}
	for _, arg := range []string{"docs/a:b", "docs/2026/q1:final.pdf", "plain", "/a", "docs/"} {
		_, err := catalog.ParseKey(objectKeyArg(arg))
		require.Error(t, err, "the catalog refuses %q", arg)
		_, err = objectStorageKey(arg)
		require.Error(t, err, "the CLI refuses %q", arg)
	}

	fake := &fakeObjectSDK{}
	useFakeObjectSDK(t, fake)
	require.Error(t, runObjectDeleteCommand(nil, []string{"docs/a:b"}))
	assert.Nil(t, fake.deleteReq, "a key the catalog cannot store is refused before the request")
}

// --max-retries and --retry-backoff reach the SDK client: the object client
// is built with one option beyond the root options (WithRetry), negative
// values are refused before any client is built, and the client is built once.
func TestObjectSDK_RetryFlagsReachClient(t *testing.T) {
	origAddr, origRetries, origBackoff := address, objectMaxRetries, objectRetryBackoff
	origNew, origClient := objectSDKNewClient, objectSDKClient
	origTransport, origTimeout := transport, globalTimeout
	t.Cleanup(func() {
		address, objectMaxRetries, objectRetryBackoff = origAddr, origRetries, origBackoff
		objectSDKNewClient, objectSDKClient = origNew, origClient
		transport, globalTimeout = origTransport, origTimeout
	})
	address, transport, globalTimeout = "127.0.0.1:1", "grpc", 0
	objectSDKClient = nil

	calls := 0
	var gotOpts []quicbaas.Option
	want := errors.New("stop before dialing")
	objectSDKNewClient = func(_ string, opts ...quicbaas.Option) (quicbaas.Client, error) {
		calls++
		gotOpts = opts
		return nil, want
	}

	objectMaxRetries, objectRetryBackoff = -1, 0
	_, _, err := createSDKObjectStorageClient()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--max-retries cannot be negative")
	objectMaxRetries, objectRetryBackoff = 0, -time.Second
	_, _, err = createSDKObjectStorageClient()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--retry-backoff cannot be negative")
	assert.Zero(t, calls)

	objectMaxRetries, objectRetryBackoff = 0, 5*time.Millisecond
	base, err := buildSDKClientOptions()
	require.NoError(t, err)
	_, _, err = createSDKObjectStorageClient()
	require.ErrorIs(t, err, want)
	assert.Equal(t, 1, calls)
	assert.Len(t, gotOpts, len(base)+1)

	address = ""
	_, _, err = createSDKObjectStorageClient()
	require.ErrorIs(t, err, ErrEmptyAddress)
}

// TestObjectSDK_ListByTenantRequiresExplicitTenant pins that list-by-tenant
// refuses to run on the root --tenant flag's default and runs once --tenant
// is given.
func TestObjectSDK_ListByTenantRequiresExplicitTenant(t *testing.T) {
	newRoot := func() *cobra.Command {
		root := &cobra.Command{Use: "quicbaas", SilenceUsage: true, SilenceErrors: true}
		root.PersistentFlags().StringVar(&globalTenantID, "tenant", "default-tenant", "tenant")
		object := &cobra.Command{Use: "object"}
		object.AddCommand(newObjectListByTenantCommand())
		root.AddCommand(object)
		return root
	}

	fake := &fakeObjectSDK{}
	useFakeObjectSDK(t, fake)

	root := newRoot()
	root.SetArgs([]string{"object", "list-by-tenant"})
	err := root.Execute()
	require.ErrorIs(t, err, errListByTenantNeedsTenant)
	assert.Contains(t, err.Error(), "requires an explicit --tenant")
	assert.Nil(t, fake.byTenantRq, "no request is sent without --tenant")

	root = newRoot()
	root.SetArgs([]string{"object", "list-by-tenant", "--tenant", "tenant-a"})
	require.NoError(t, root.Execute())
	require.NotNil(t, fake.byTenantRq)
	assert.Equal(t, "tenant-a", fake.byTenantRq.TenantID)
}

func TestObjectSDK_ConvertersMapFields(t *testing.T) {
	ts := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	ns := ts.UnixNano()
	tags := map[string]string{"k": "v"}

	assert.Nil(t, nanosToTimestamp(0))
	assert.Equal(t, ts, nanosToTimestamp(ns).AsTime())
	assert.Equal(t, pb.ObjectStatus_OBJECT_STATUS_ARCHIVED, objectStatusToProto("archived"))
	assert.Equal(t, pb.ObjectStatus_OBJECT_STATUS_ACTIVE, objectStatusToProto("active"))
	assert.Equal(t, pb.ObjectStatus_OBJECT_STATUS_UNSPECIFIED, objectStatusToProto("bogus"))

	put := objectPutRespToProto(&objectstorage.PutObjectResponse{
		Key: "ns:a", ObjectID: 9, Checksum: []byte{1}, Size: 5, Backend: "local", Version: 2, CreatedAt: ns,
	})
	assert.Equal(t, "ns/a", put.Key)
	assert.Equal(t, uint64(9), put.ObjectId)
	assert.Equal(t, []byte{1}, put.Checksum)
	assert.Equal(t, int64(5), put.Size)
	assert.Equal(t, "local", put.Backend)
	assert.Equal(t, uint64(2), put.Version)
	assert.Equal(t, ts, put.CreatedAt.AsTime())
	assert.Nil(t, objectPutRespToProto(&objectstorage.PutObjectResponse{}).CreatedAt)

	get := objectGetRespToProto(&objectstorage.GetObjectResponse{
		Key: "ns:a", Value: []byte("v"), ContentType: "text/plain", Checksum: []byte{2}, Size: 1, Version: 3, Tags: tags,
	})
	assert.Equal(t, "ns/a", get.Key)
	assert.Equal(t, []byte("v"), get.Value)
	assert.Equal(t, "text/plain", get.ContentType)
	assert.Equal(t, []byte{2}, get.Checksum)
	assert.Equal(t, int64(1), get.Size)
	assert.Equal(t, uint64(3), get.Version)
	assert.Equal(t, tags, get.Tags)
	assert.True(t, get.Found)

	del := objectDeleteRespToProto(&objectstorage.DeleteObjectResponse{Key: "ns:a", Success: true, Timestamp: ns, Size: 9})
	assert.Equal(t, "ns/a", del.Key)
	assert.True(t, del.Deleted)
	assert.Equal(t, ts, del.DeletedAt.AsTime())
	assert.Equal(t, int64(9), del.Size)
	assert.False(t, del.Permanent, "permanent only when the server says so")
	assert.True(t, objectDeleteRespToProto(&objectstorage.DeleteObjectResponse{Success: true, Permanent: true}).Permanent)
	assert.False(t, objectDeleteRespToProto(&objectstorage.DeleteObjectResponse{Permanent: true}).Permanent)
	missing := objectDeleteRespToProto(&objectstorage.DeleteObjectResponse{})
	assert.Nil(t, missing.DeletedAt)
	assert.False(t, missing.Permanent)

	created := ns - int64(time.Hour) // unlike ModifiedAt, so the two cannot be swapped
	head := objectHeadRespToProto(&objectstorage.HeadObjectResponse{
		Key: "ns:a", Exists: true, Size: 4, Checksum: []byte{3}, ContentType: "a/b", Version: 4,
		CreatedAt: created, ModifiedAt: ns, Tags: tags, Status: "archived",
	})
	assert.Equal(t, "ns/a", head.Key)
	assert.True(t, head.Exists)
	assert.Equal(t, int64(4), head.Size)
	assert.Equal(t, []byte{3}, head.Checksum)
	assert.Equal(t, "a/b", head.ContentType)
	assert.Equal(t, uint64(4), head.Version)
	assert.Equal(t, created, head.CreatedAt.AsTime().UnixNano())
	assert.Equal(t, ts, head.ModifiedAt.AsTime())
	assert.Equal(t, tags, head.Tags)
	assert.Equal(t, pb.ObjectStatus_OBJECT_STATUS_ARCHIVED, head.Status)

	summary := &objectstorage.ObjectSummary{
		Key: "ns:a", Size: 6, ContentType: "c/d", Version: 5, Status: "active", Tags: tags, CreatedAt: ns, ModifiedAt: ns,
	}
	info := objectSummaryToProtoInfo(summary)
	assert.Equal(t, "ns/a", info.Key)
	assert.Equal(t, int64(6), info.Size)
	assert.Equal(t, "c/d", info.ContentType)
	assert.Equal(t, uint64(5), info.Version)
	assert.Equal(t, pb.ObjectStatus_OBJECT_STATUS_ACTIVE, info.Status)
	assert.Equal(t, tags, info.Tags)
	assert.Equal(t, ts, info.CreatedAt.AsTime())
	assert.Equal(t, ts, info.ModifiedAt.AsTime())

	list := objectListRespToProto(&objectstorage.ListObjectsResponse{
		Objects: []*objectstorage.ObjectSummary{summary}, NextCursor: "n", HasMore: true, TotalCount: 11,
	})
	require.Len(t, list.Objects, 1)
	assert.Equal(t, "ns/a", list.Objects[0].Key)
	assert.Equal(t, "n", list.NextCursor)
	assert.True(t, list.HasMore)
	assert.Equal(t, int64(11), list.Total)

	byTenant := &objectstorage.ListByTenantResponse{
		Objects: []*objectstorage.ObjectSummary{summary}, NextCursor: "m", HasMore: true, TotalCount: 12,
	}
	withMeta := objectListByTenantRespToProto(byTenant, true)
	assert.Equal(t, []string{"ns/a"}, withMeta.Keys)
	assert.Equal(t, "m", withMeta.NextCursor)
	assert.True(t, withMeta.HasMore)
	assert.Equal(t, int64(12), withMeta.Total)
	require.Len(t, withMeta.Objects, 1)
	assert.Equal(t, "ns/a", withMeta.Objects[0].Key)
	withoutMeta := objectListByTenantRespToProto(byTenant, false)
	assert.Equal(t, []string{"ns/a"}, withoutMeta.Keys)
	assert.Empty(t, withoutMeta.Objects)
}

// TestObjectCommands_UseRootTLSFlags checks that the object command group does
// not register its own TLS flags, so the root --tls, --tls-ca, --tls-cert and
// --tls-key flags reach the SDK client.
func TestObjectCommands_UseRootTLSFlags(t *testing.T) {
	cmd := newObjectStorageCommands()
	for _, name := range []string{"tls", "tls-ca", "tls-cert", "tls-key"} {
		assert.Nil(t, cmd.PersistentFlags().Lookup(name), "object command must not shadow root flag --%s", name)
	}
}

// The delete verb reports what the server did: a permanent delete when
// every copy was removed, and never a recoverable soft delete otherwise.
func TestObjectSDK_DeleteReportsServerOutcome(t *testing.T) {
	useFakeObjectSDK(t, &fakeObjectSDK{})

	var runErr error
	out := captureStdoutOutput(func() { runErr = runObjectDeleteCommand(nil, []string{"ns:obj"}) })
	require.NoError(t, runErr)
	assert.Contains(t, out, "Object deleted successfully: ns/obj")
	assert.Contains(t, out, "Deletion type: permanent")
	assert.NotContains(t, out, "recoverable")

	useFakeObjectSDK(t, &fakeObjectSDK{deleteResp: &objectstorage.DeleteObjectResponse{Key: "ns:obj", Success: true}})
	out = captureStdoutOutput(func() { runErr = runObjectDeleteCommand(nil, []string{"ns:obj"}) })
	require.NoError(t, runErr)
	assert.NotContains(t, out, "Deletion type: permanent")
	assert.Contains(t, out, "backend copy may remain")
	assert.NotContains(t, out, "recoverable")
}
