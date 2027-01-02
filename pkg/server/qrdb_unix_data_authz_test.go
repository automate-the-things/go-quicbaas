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

package server

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbv1 "github.com/jeremyhahn/go-qrdb/sdk/go/proto/qrdb/v1"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// qrdbScopedAuthorizer is a stand-in for the platform-token validator that
// decides scope: every known bearer is the acme tenant, unless tenants names
// another for it, and holds only the permissions granted to it. It records
// each permission the gate asks.
type qrdbScopedAuthorizer struct {
	mu      sync.Mutex
	grants  map[string]map[string]bool
	tenants map[string]string
	asked   []string
}

// Authorize grants requiredPerm only when the token holds it.
func (a *qrdbScopedAuthorizer) Authorize(_ context.Context, token, requiredPerm, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, requiredPerm)
	held, ok := a.grants[token]
	if !ok {
		return nil, &platformtoken.InvalidTokenError{Detail: "unknown token"}
	}
	if !held[requiredPerm] {
		return nil, &platformtoken.ScopeDeniedError{Required: requiredPerm}
	}
	tenantID := "acme"
	if id, ok := a.tenants[token]; ok {
		tenantID = id
	}
	return &platformtoken.AuthorizedContext{
		Subject:  "row1652-" + token,
		Username: token,
		TenantID: tenantID,
		Scopes:   []string{requiredPerm},
	}, nil
}

func (a *qrdbScopedAuthorizer) take() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	asked := a.asked
	a.asked = nil
	return asked
}

// qrdbUnixDataMethods is every qrdb.v1.QRDBService data RPC the platform
// serves on the Unix socket under its authorization gate. The tests check it
// against the data RPCs the service descriptor declares, so a method declared
// but neither listed here nor named unsupported, or listed but no longer
// declared, fails them.
var qrdbUnixDataMethods = []string{
	"Put", "PutIfAbsent", "CompareAndSwap", "Get", "Delete", "CompareAndDelete", "List", "Scan",
	"PutWithLease", "GetRevision", "GetAtRevision", "Range", "Compact", "CurrentRevision", "RestoreToRevision",
	"Transaction", "Batch", "ImportBegin", "ImportAppend", "ImportCommit", "ImportAbort",
	"IndexCreate", "IndexDrop", "IndexQuery", "IndexScan", "IndexList",
	"CreateCollection", "GetCollectionInfo", "ListCollections", "DropCollection",
	"InsertDocument", "GetDocument", "UpdateDocument", "DeleteDocument", "ListDocuments",
	"VectorCreateNamespace", "VectorDeleteNamespace", "VectorListNamespaces", "VectorGetNamespaceInfo",
	"VectorUpsert", "VectorGet", "VectorDelete", "VectorBatchUpsert", "VectorBatchDelete", "VectorList",
	"VectorUpdateMetadata", "VectorSearchSimilar", "VectorSearchByMetadata", "VectorHybridSearch", "VectorSearchByID",
	"VectorRebuildIndex", "VectorGetRebuildProgress", "VectorGetIndexStats",
	"VectorCompactNamespace", "VectorGetCompactionProgress",
}

// qrdbServiceMethod returns the descriptor of a qrdb.v1.QRDBService method.
func qrdbServiceMethod(t *testing.T, method string) protoreflect.MethodDescriptor {
	t.Helper()
	d, err := protoregistry.GlobalFiles.FindDescriptorByName("qrdb.v1.QRDBService")
	require.NoError(t, err)
	md := d.(protoreflect.ServiceDescriptor).Methods().ByName(protoreflect.Name(method))
	require.NotNil(t, md, "QRDBService has no method %s", method)
	return md
}

// qrdbServiceMethods returns the names of every qrdb.v1.QRDBService method.
func qrdbServiceMethods(t *testing.T) []string {
	t.Helper()
	d, err := protoregistry.GlobalFiles.FindDescriptorByName("qrdb.v1.QRDBService")
	require.NoError(t, err)
	ms := d.(protoreflect.ServiceDescriptor).Methods()
	names := make([]string, 0, ms.Len())
	for i := range ms.Len() {
		names = append(names, string(ms.Get(i).Name()))
	}
	return names
}

// qrdbInvoke calls a qrdb.v1.QRDBService method with an empty request and
// returns the call's error: for a streaming method, the first error the
// stream reports.
func qrdbInvoke(ctx context.Context, t *testing.T, conn *ggrpc.ClientConn, method string) error {
	t.Helper()
	md := qrdbServiceMethod(t, method)
	in, err := protoregistry.GlobalTypes.FindMessageByName(md.Input().FullName())
	require.NoError(t, err)
	out, err := protoregistry.GlobalTypes.FindMessageByName(md.Output().FullName())
	require.NoError(t, err)
	full := "/qrdb.v1.QRDBService/" + method
	if !md.IsStreamingClient() && !md.IsStreamingServer() {
		return conn.Invoke(ctx, full, in.New().Interface(), out.New().Interface())
	}
	desc := &ggrpc.StreamDesc{StreamName: method, ClientStreams: md.IsStreamingClient(), ServerStreams: md.IsStreamingServer()}
	cs, err := conn.NewStream(ctx, desc, full)
	if err != nil {
		return err
	}
	if err := cs.SendMsg(in.New().Interface()); err != nil && !md.IsStreamingClient() {
		return err
	}
	if err := cs.CloseSend(); err != nil {
		return err
	}
	return cs.RecvMsg(out.New().Interface())
}

// qrdbProtoPermission returns the permission go-qrdb declares in the
// (qrdb.v1.permission) option of a qrdb.v1.QRDBService method.
func qrdbProtoPermission(t *testing.T, method string) string {
	t.Helper()
	md := qrdbServiceMethod(t, method)
	perm, ok := proto.GetExtension(md.Options(), qrdbv1.E_Permission).(string)
	require.True(t, ok && perm != "", "%s carries no qrdb.v1.permission option", method)
	return perm
}

// qrdbHandlerResult is what a data RPC's handler answers the empty request
// qrdbInvoke sends: the status code and a part of the message that only the
// backing service gives.
type qrdbHandlerResult struct {
	code codes.Code
	msg  string
}

// qrdbEmptyRequestResults is, for every data RPC in qrdbUnixDataMethods, the
// result its handler gives the empty request once the call is past the
// authorization gate. A registered RPC whose backing service is missing
// answers Unimplemented, which matches none of them.
var qrdbEmptyRequestResults = map[string]qrdbHandlerResult{
	"Put":                         {codes.OK, ""},
	"PutIfAbsent":                 {codes.OK, ""},
	"CompareAndSwap":              {codes.OK, ""},
	"Get":                         {codes.OK, ""},
	"Delete":                      {codes.OK, ""},
	"CompareAndDelete":            {codes.OK, ""},
	"List":                        {codes.OK, ""},
	"Scan":                        {codes.OK, ""},
	"PutWithLease":                {codes.OK, ""},
	"GetRevision":                 {codes.OK, ""},
	"GetAtRevision":               {codes.NotFound, "revision not found"},
	"Range":                       {codes.InvalidArgument, "start is required"},
	"Compact":                     {codes.InvalidArgument, "compaction revision 0 is invalid"},
	"CurrentRevision":             {codes.OK, ""},
	"RestoreToRevision":           {codes.InvalidArgument, "target revision must be greater than zero"},
	"Transaction":                 {codes.OK, ""},
	"Batch":                       {codes.OK, ""},
	"ImportBegin":                 {codes.InvalidArgument, "import keyField is required"},
	"ImportAppend":                {codes.NotFound, "import session \"\" not found"},
	"ImportCommit":                {codes.NotFound, "import session \"\" not found"},
	"ImportAbort":                 {codes.NotFound, "import session \"\" not found"},
	"IndexCreate":                 {codes.OK, ""},
	"IndexDrop":                   {codes.OK, ""},
	"IndexQuery":                  {codes.NotFound, "index not found"},
	"IndexScan":                   {codes.NotFound, "index not found"},
	"IndexList":                   {codes.OK, ""},
	"CreateCollection":            {codes.InvalidArgument, "database name must not be empty"},
	"GetCollectionInfo":           {codes.InvalidArgument, "database name must not be empty"},
	"ListCollections":             {codes.InvalidArgument, "database name must not be empty"},
	"DropCollection":              {codes.InvalidArgument, "database name must not be empty"},
	"InsertDocument":              {codes.InvalidArgument, "failed to unmarshal document"},
	"GetDocument":                 {codes.InvalidArgument, "database name must not be empty"},
	"UpdateDocument":              {codes.InvalidArgument, "failed to unmarshal document"},
	"DeleteDocument":              {codes.InvalidArgument, "database name must not be empty"},
	"ListDocuments":               {codes.InvalidArgument, "database name must not be empty"},
	"VectorCreateNamespace":       {codes.InvalidArgument, "dimension must be greater than 0"},
	"VectorDeleteNamespace":       {codes.NotFound, "namespace not found"},
	"VectorListNamespaces":        {codes.OK, ""},
	"VectorGetNamespaceInfo":      {codes.NotFound, "namespace not found"},
	"VectorUpsert":                {codes.InvalidArgument, "ID must be greater than 0"},
	"VectorGet":                   {codes.InvalidArgument, "ID must be greater than 0"},
	"VectorDelete":                {codes.InvalidArgument, "ID must be greater than 0"},
	"VectorBatchUpsert":           {codes.InvalidArgument, "vectors is required"},
	"VectorBatchDelete":           {codes.InvalidArgument, "vector IDs must not be empty"},
	"VectorList":                  {codes.NotFound, "namespace not found"},
	"VectorUpdateMetadata":        {codes.InvalidArgument, "vector ID is required"},
	"VectorSearchSimilar":         {codes.InvalidArgument, "query vector is required"},
	"VectorSearchByMetadata":      {codes.OK, ""},
	"VectorHybridSearch":          {codes.InvalidArgument, "query vector is required"},
	"VectorSearchByID":            {codes.InvalidArgument, "source vector ID is required"},
	"VectorRebuildIndex":          {codes.NotFound, "namespace not found"},
	"VectorGetRebuildProgress":    {codes.NotFound, "vector rebuild job not found"},
	"VectorGetIndexStats":         {codes.NotFound, "namespace not found"},
	"VectorCompactNamespace":      {codes.NotFound, "namespace not found"},
	"VectorGetCompactionProgress": {codes.NotFound, "vector compaction job not found"},
}

// requireQRDBHandlerResult requires err, the result of qrdbInvoke for method
// by a caller the gate authorizes, to be the result the method's handler
// gives the empty request: proof that the backing service served the call,
// and that it was not answered Unimplemented.
func requireQRDBHandlerResult(t *testing.T, method string, err error) {
	t.Helper()
	want, ok := qrdbEmptyRequestResults[method]
	require.True(t, ok, "%s has no expected handler result", method)
	got := status.Convert(err)
	require.NotEqual(t, codes.Unimplemented, got.Code(), "%s is registered but not served: %v", method, err)
	require.Equal(t, want.code, got.Code(), "%s handler result: %v", method, err)
	require.Contains(t, got.Message(), want.msg, "%s handler result: %v", method, err)
}

// TestServer_QRDBServiceOnUnixSocket_GrantsOnlyTheProtoPermission proves the
// Unix socket's qrdb data RPCs are under the platform's authorization gate,
// each with the permission go-qrdb declares for it in its proto: the gate
// asks for exactly that permission, refuses a token that lacks it, and
// serves a token that holds only it.
func TestServer_QRDBServiceOnUnixSocket_GrantsOnlyTheProtoPermission(t *testing.T) {
	authz := &qrdbScopedAuthorizer{grants: map[string]map[string]bool{"tok-none": {}}}
	ctx, cl := qrdbUnixAuthedDataServer(t, authz, "acme")
	guarded, ok := cl.KV().(qrdbtransport.GuardedKVClient)
	require.True(t, ok)
	db := tenant.DefaultDatabase
	put := []qrdbtransport.Op{{Type: qrdbtransport.OpPut, Key: []byte("row1652/authz-batch"), Value: []byte("v")}}

	cases := []struct {
		method string
		call   func(context.Context) error
	}{
		{"Put", func(c context.Context) error { return cl.KV().Put(c, "row1652/authz", []byte("v")) }},
		{"Get", func(c context.Context) error { _, err := cl.KV().Get(c, "row1652/authz"); return err }},
		{"Delete", func(c context.Context) error { return cl.KV().Delete(c, "row1652/authz") }},
		{"PutIfAbsent", func(c context.Context) error {
			_, err := guarded.PutIfAbsent(c, "row1652/authz-g", []byte("v"))
			return err
		}},
		{"CompareAndDelete", func(c context.Context) error {
			_, err := guarded.CompareAndDelete(c, "row1652/authz-g", []byte("v"))
			return err
		}},
		{"Batch", func(c context.Context) error { _, err := cl.Batch().ExecuteBatch(c, put); return err }},
		{"Transaction", func(c context.Context) error {
			_, err := cl.Transaction().ExecuteTransaction(c, &qrdbtransport.TransactionRequest{SuccessOps: put})
			return err
		}},
		{"CurrentRevision", func(c context.Context) error { _, err := cl.MVCC().CurrentRevision(c); return err }},
		{"IndexList", func(c context.Context) error { _, err := cl.Index().IndexList(c); return err }},
		{"CreateCollection", func(c context.Context) error {
			_, err := cl.Collections().CreateCollection(c, qrdbtransport.CreateCollectionRequest{Database: db, Name: "row1652authz"})
			return err
		}},
		{"ListCollections", func(c context.Context) error { _, err := cl.Collections().ListCollections(c, db); return err }},
	}
	as := func(tok string) context.Context {
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tok)
	}
	// Seed the key the Get case reads, so any one case can run on its own.
	authz.grants["tok-seed"] = map[string]bool{qrdbProtoPermission(t, "Put"): true}
	require.NoError(t, cl.KV().Put(as("tok-seed"), "row1652/authz", []byte("v")), "seed the key Get reads")
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			want := qrdbProtoPermission(t, tc.method)
			authz.take()

			err := tc.call(as("tok-none"))
			require.Equal(t, codes.PermissionDenied, status.Code(err), "a token without %s: %v", want, err)
			require.Equal(t, []string{want}, authz.take(), "the permission the gate asks for %s", tc.method)

			tok := "tok-" + tc.method
			authz.mu.Lock()
			authz.grants[tok] = map[string]bool{want: true}
			authz.mu.Unlock()
			err = tc.call(as(tok))
			require.NoError(t, err, "a token holding only %s", want)
			require.Equal(t, []string{want}, authz.take(), "the permission the gate asks for %s", tc.method)
		})
	}
}

// TestServer_QRDBServiceOnUnixSocket_GuardsEveryDataRPC proves every data RPC
// the Unix socket serves is under the platform's authorization gate with the
// permission go-qrdb declares for it: every QRDBService method whose declared
// permission names a data resource is either unsupported and refused, or in
// qrdbUnixDataMethods and refused to a token without the permission after the
// gate asks for exactly that permission; a token holding only that permission
// gets past the gate and the result the method's handler gives the request,
// so a registered RPC whose backing service is missing (Unimplemented) fails.
func TestServer_QRDBServiceOnUnixSocket_GuardsEveryDataRPC(t *testing.T) {
	authz := &qrdbScopedAuthorizer{grants: map[string]map[string]bool{"tok-none": {}}, tenants: map[string]string{}}
	ctx, _, sock := qrdbUnixAuthedDataSocket(t, authz, "acme")
	conn, err := ggrpc.NewClient("unix://"+sock, ggrpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	as := func(tok string) context.Context {
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tok)
	}

	// The data RPCs are derived from the service descriptor, independently of
	// what the gate does: every method whose declared permission names a data
	// resource. Each is either served, and listed in qrdbUnixDataMethods, or
	// unsupported on the socket and listed here; an unsupported method is
	// refused without the validator being asked.
	dataResources := []string{"kv", "mvcc", "transaction", "batch", "index", "collections", "vector"}
	unsupported := []string{
		"SQLQuery", // the gate maps no SQL RPC, so it default-denies it
		// go-qrdb v0.58.7 declares mvcc:compact for this database-settings
		// update; it is an admin call, not a data RPC, and the gate maps no
		// admin route for it on the socket, so it default-denies it.
		"DatabaseUpdateCompaction",
	}
	var expected []string
	authz.take()
	for _, m := range qrdbServiceMethods(t) {
		perm, _ := proto.GetExtension(qrdbServiceMethod(t, m).Options(), qrdbv1.E_Permission).(string)
		resource, _, _ := strings.Cut(perm, ":")
		if !slices.Contains(dataResources, resource) {
			continue
		}
		err := qrdbInvoke(as("tok-none"), t, conn, m)
		require.Equal(t, codes.PermissionDenied, status.Code(err), "%s with a token holding nothing: %v", m, err)
		asked := authz.take()
		if slices.Contains(unsupported, m) {
			require.Empty(t, asked, "unsupported %s is refused without asking the validator", m)
			continue
		}
		require.Equal(t, []string{perm}, asked, "%s asks the validator for its declared permission", m)
		expected = append(expected, m)
	}
	for _, m := range unsupported {
		_, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName("qrdb.v1.QRDBService." + m))
		require.NoError(t, err, "unsupported %s is a QRDBService method", m)
	}
	slices.Sort(expected)
	listed := slices.Clone(qrdbUnixDataMethods)
	slices.Sort(listed)
	require.Equal(t, listed, expected, "the data RPCs the Unix socket serves under the gate")
	handled := slices.Collect(maps.Keys(qrdbEmptyRequestResults))
	slices.Sort(handled)
	require.Equal(t, listed, handled, "every served data RPC has the handler result its empty request gets")

	for _, m := range qrdbUnixDataMethods {
		t.Run(m, func(t *testing.T) {
			want := qrdbProtoPermission(t, m)
			authz.take()

			err := qrdbInvoke(as("tok-none"), t, conn, m)
			require.Equal(t, codes.PermissionDenied, status.Code(err), "a token without %s: %v", want, err)
			require.Equal(t, []string{want}, authz.take(), "the permission the gate asks for %s", m)

			tok := "tok-raw-" + m
			authz.mu.Lock()
			authz.grants[tok] = map[string]bool{want: true}
			if m == "Compact" {
				// Compaction is store-global: past the gate, the service
				// serves it to the system tenant only.
				authz.tenants[tok] = qrdbsdk.SystemTenantID
			}
			authz.mu.Unlock()
			err = qrdbInvoke(as(tok), t, conn, m)
			requireQRDBHandlerResult(t, m, err)
			require.Equal(t, []string{want}, authz.take(), "the permission the gate asks for %s", m)
		})
	}
}
