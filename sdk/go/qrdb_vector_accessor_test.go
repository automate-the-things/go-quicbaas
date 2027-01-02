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

package quicbaas

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	qbauth "github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

// qvecCall is one vector verb called with an empty request.
type qvecCall struct {
	name string
	call func() error
}

// everyQVecCall lists all twenty verbs of go-qrdb's vector client.
func everyQVecCall(ctx context.Context, vc QRDBVectorClient) []qvecCall {
	return []qvecCall{
		{"CreateNamespace", func() error {
			_, err := vc.CreateNamespace(ctx, &qrdbtransport.CreateNamespaceRequest{})
			return err
		}},
		{"DeleteNamespace", func() error {
			_, err := vc.DeleteNamespace(ctx, &qrdbtransport.DeleteNamespaceRequest{})
			return err
		}},
		{"ListNamespaces", func() error {
			_, err := vc.ListNamespaces(ctx, &qrdbtransport.ListNamespacesRequest{})
			return err
		}},
		{"GetNamespaceInfo", func() error {
			_, err := vc.GetNamespaceInfo(ctx, &qrdbtransport.GetNamespaceInfoRequest{})
			return err
		}},
		{"UpsertVector", func() error {
			_, err := vc.UpsertVector(ctx, &qrdbtransport.UpsertVectorRequest{})
			return err
		}},
		{"GetVector", func() error {
			_, err := vc.GetVector(ctx, &qrdbtransport.GetVectorRequest{})
			return err
		}},
		{"DeleteVector", func() error {
			_, err := vc.DeleteVector(ctx, &qrdbtransport.DeleteVectorRequest{})
			return err
		}},
		{"BatchUpsert", func() error {
			_, err := vc.BatchUpsert(ctx, &qrdbtransport.BatchUpsertRequest{})
			return err
		}},
		{"BatchDeleteVectors", func() error {
			_, err := vc.BatchDeleteVectors(ctx, &qrdbtransport.BatchDeleteVectorsRequest{})
			return err
		}},
		{"ListVectors", func() error {
			_, err := vc.ListVectors(ctx, &qrdbtransport.ListVectorsRequest{})
			return err
		}},
		{"UpdateMetadata", func() error {
			_, err := vc.UpdateMetadata(ctx, &qrdbtransport.UpdateVectorMetadataRequest{})
			return err
		}},
		{"SearchSimilar", func() error {
			_, err := vc.SearchSimilar(ctx, &qrdbtransport.SearchSimilarRequest{})
			return err
		}},
		{"SearchByMetadata", func() error {
			_, err := vc.SearchByMetadata(ctx, &qrdbtransport.SearchByMetadataRequest{})
			return err
		}},
		{"HybridSearch", func() error {
			_, err := vc.HybridSearch(ctx, &qrdbtransport.HybridSearchRequest{})
			return err
		}},
		{"SearchByID", func() error {
			_, err := vc.SearchByID(ctx, &qrdbtransport.SearchByIDRequest{})
			return err
		}},
		{"RebuildIndex", func() error {
			_, err := vc.RebuildIndex(ctx, &qrdbtransport.RebuildIndexRequest{})
			return err
		}},
		{"GetRebuildProgress", func() error {
			_, err := vc.GetRebuildProgress(ctx, &qrdbtransport.GetRebuildProgressRequest{})
			return err
		}},
		{"GetIndexStats", func() error {
			_, err := vc.GetIndexStats(ctx, &qrdbtransport.GetIndexStatsRequest{})
			return err
		}},
		{"CompactNamespace", func() error {
			_, err := vc.CompactNamespace(ctx, &qrdbtransport.CompactNamespaceRequest{})
			return err
		}},
		{"GetCompactionProgress", func() error {
			_, err := vc.GetCompactionProgress(ctx, &qrdbtransport.GetCompactionProgressRequest{})
			return err
		}},
	}
}

// TestSearchQRDBVector_GRPC_SendsPlatformBearer pins that every vector RPC
// over gRPC carries the platform bearer, and none is invented without a token.
func TestSearchQRDBVector_GRPC_SendsPlatformBearer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options []Option
		want    string
	}{
		{"with token", []Option{WithAuthToken("t-1670")}, "Bearer t-1670"},
		{"without token", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, rec := startQTSRecorder(t)
			c := newQTSGRPCClient(t, addr, tc.options...)
			vc, err := c.Search().QRDBVector()
			if err != nil {
				t.Fatalf("QRDBVector: %v", err)
			}
			for _, verb := range everyQVecCall(context.Background(), vc) {
				before := len(rec.snapshot())
				if err := verb.call(); err == nil {
					t.Errorf("%s against the recorder succeeded, want Unimplemented", verb.name)
				}
				calls := rec.snapshot()[before:]
				if len(calls) == 0 {
					t.Errorf("%s reached no RPC", verb.name)
				}
				for _, call := range calls {
					if got := strings.Join(call.auth, ","); got != tc.want {
						t.Errorf("%s authorization = %q, want %q", call.method, got, tc.want)
					}
				}
			}
		})
	}
}

// TestSearchQRDBVector_GRPC_NotFoundHasAnSDKName pins that a consumer matches
// a missing namespace or vector over gRPC with sdk/go names alone.
func TestSearchQRDBVector_GRPC_NotFoundHasAnSDKName(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer(grpc.UnknownServiceHandler(func(any, grpc.ServerStream) error {
		return status.Error(codes.NotFound, "namespace not found: docs")
	}))
	served := make(chan error, 1)
	go func() { served <- srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.Stop()
		<-served
	})

	vc, err := newQTSGRPCClient(t, lis.Addr().String()).Search().QRDBVector()
	if err != nil {
		t.Fatalf("QRDBVector: %v", err)
	}
	ctx := context.Background()
	_, infoErr := vc.GetNamespaceInfo(ctx, &QRDBGetNamespaceInfoRequest{Namespace: "docs"})
	_, getErr := vc.GetVector(ctx, &QRDBGetVectorRequest{Namespace: "docs", ID: 1})
	for call, err := range map[string]error{"GetNamespaceInfo": infoErr, "GetVector": getErr} {
		if !errors.As(err, new(*QRDBKeyNotFoundError)) {
			t.Errorf("%s: got %T: %v, want a *QRDBKeyNotFoundError", call, err, err)
		}
	}
}

// TestSearchQRDBVector_BuildErrorReturned proves a go-qrdb client that cannot
// be built surfaces as an error, never as a nil client.
func TestSearchQRDBVector_BuildErrorReturned(t *testing.T) {
	c := &client{opts: defaultOptions(), address: "embedded://local"}
	c.opts.transportType = TransportEmbedded // no qrdb servicers installed

	vc, err := c.Search().QRDBVector()
	if !sdkerrors.IsInvalidInput(err) {
		t.Errorf("want InvalidInput, got %T: %v", err, err)
	}
	if vc != nil {
		t.Errorf("want a nil client with the error, got %T", vc)
	}
}

// TestSearchQRDBVector_NoUnauthenticatedFallback pins that a REST, QUIC or MCP
// selection without its concrete transport is refused rather than dialed
// through go-qrdb's unauthenticated sub-client.
func TestSearchQRDBVector_NoUnauthenticatedFallback(t *testing.T) {
	for _, tt := range []TransportType{TransportREST, TransportQUIC, TransportMCP} {
		opts := defaultOptions()
		opts.transportType = tt
		c := &client{opts: opts, address: "127.0.0.1:1"}

		vc, err := c.Search().QRDBVector()
		if !sdkerrors.IsInvalidInput(err) {
			t.Errorf("%v: want InvalidInput, got %T: %v", tt, err, err)
		}
		if vc != nil {
			t.Errorf("%v: want a nil client with the error, got %T", tt, vc)
		}
	}
}

// countingVectorStub counts the deletes that reach the servicer.
type countingVectorStub struct {
	qrdbservice.VectorServicer
	deletes atomic.Int32
}

func (s *countingVectorStub) DeleteVector(context.Context, *qrdbservice.DeleteVectorRequest) (*qrdbservice.DeleteVectorResponse, error) {
	s.deletes.Add(1)
	return &qrdbservice.DeleteVectorResponse{Success: true}, nil
}

// TestSearchQRDBVector_EmbeddedHandleRefusedAfterClose pins that a vector
// handle taken before Close refuses every verb afterwards. The stub embeds a
// nil servicer, so a verb that got through would panic.
func TestSearchQRDBVector_EmbeddedHandleRefusedAfterClose(t *testing.T) {
	stub := &countingVectorStub{}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: stubKVService{}, Admin: stubAdminService{}, Vector: stub})
	vc, err := c.Search().QRDBVector()
	if err != nil {
		t.Fatalf("Search().QRDBVector(): %v", err)
	}
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")
	if _, err := vc.DeleteVector(ctx, &qrdbtransport.DeleteVectorRequest{Namespace: "n", ID: 1}); err != nil {
		t.Fatalf("DeleteVector before Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for _, verb := range everyQVecCall(ctx, vc) {
		if err := verb.call(); !errors.As(err, new(*qrdbtransport.ClosedError)) {
			t.Errorf("%s after Close: got %v, want a *transport.ClosedError", verb.name, err)
		}
	}
	if n := stub.deletes.Load(); n != 1 {
		t.Errorf("deletes that reached the servicer: got %d, want 1", n)
	}
}

// qvecStubHandler answers go-qrdb's create, upsert and search routes and
// refuses a request without the bearer.
func qvecStubHandler(t *testing.T, bearer string, proto int, seen *sync.Map) http.Handler {
	t.Helper()
	answers := map[string]string{
		"/vector/namespace":      `{"namespace":"docs","dimension":3,"success":true}`,
		"/vector/upsert":         `{"id":42,"version":1,"success":true}`,
		"/vector/search/similar": `{"results":[{"id":42,"score":0.5,"rank":1}]}`,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.ProtoMajor != proto {
			t.Errorf("%s protocol: got %s, want HTTP/%d", r.URL.Path, r.Proto, proto)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != bearer {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		seen.Store(r.URL.Path, string(body))
		_, _ = w.Write([]byte(answer))
	})
}

// storeAndSearchQVec creates an HNSW namespace of dimension 3, stores a vector
// and searches for it, and checks what the server received and answered.
func storeAndSearchQVec(t *testing.T, vc qrdbtransport.VectorClient, seen *sync.Map) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := vc.CreateNamespace(ctx, &qrdbtransport.CreateNamespaceRequest{
		Namespace: "docs", Dimension: 3,
		DistanceMetric: string(qrdbtransport.DistanceCosine), IndexType: string(qrdbtransport.IndexHNSW),
	}); err != nil {
		t.Fatalf("CreateNamespace: %v", err)
	}
	if _, err := vc.UpsertVector(ctx, &qrdbtransport.UpsertVectorRequest{Namespace: "docs", ID: 42, Vector: []float32{1, 0, 0}}); err != nil {
		t.Fatalf("UpsertVector: %v", err)
	}
	found, err := vc.SearchSimilar(ctx, &qrdbtransport.SearchSimilarRequest{Namespace: "docs", QueryVector: []float32{1, 0, 0}, K: 1})
	if err != nil {
		t.Fatalf("SearchSimilar: %v", err)
	}
	if len(found.Results) != 1 || found.Results[0].ID != 42 {
		t.Errorf("SearchSimilar results = %+v, want the server's ID 42", found.Results)
	}

	raw, ok := seen.Load("/vector/namespace")
	if !ok {
		t.Fatal("the create did not reach go-qrdb's route")
	}
	var sent qrdbtransport.CreateNamespaceRequest
	if err := json.Unmarshal([]byte(raw.(string)), &sent); err != nil {
		t.Fatalf("decode the create sent: %v", err)
	}
	if sent.Dimension != 3 || sent.IndexType != string(qrdbtransport.IndexHNSW) {
		t.Errorf("create sent = %+v, want dimension 3 under HNSW", sent)
	}
}

// TestSearchQRDBVector_ReExportsGoQRDBClient proves the accessor returns
// go-qrdb's own client interface and reaches go-qrdb's routes over REST.
func TestSearchQRDBVector_ReExportsGoQRDBClient(t *testing.T) {
	var seen sync.Map
	srv := httptest.NewTLSServer(qvecStubHandler(t, "Bearer t-1670", 1, &seen))
	t.Cleanup(srv.Close)

	opts := defaultOptions()
	opts.transportType = TransportREST
	opts.tlsEnabled = true
	opts.tlsConfig = stubTLSConfig(t, srv)
	opts.authToken = "t-1670"
	c := &client{opts: opts, address: strings.TrimPrefix(srv.URL, "https://")}
	tr, err := createRESTTransport(c.address, c.opts)
	if err != nil {
		t.Fatalf("createRESTTransport: %v", err)
	}
	c.transport = tr
	t.Cleanup(func() { _ = tr.Close() })

	vc, err := c.Search().QRDBVector()
	if err != nil {
		t.Fatalf("Search().QRDBVector(): %v", err)
	}
	storeAndSearchQVec(t, vc, &seen)
}

// TestSearchQRDBVector_QUICReachesHTTP3 pins that the QUIC selection sends the
// vector verbs over HTTP/3 with the platform bearer. The server listens on UDP
// only, so a TCP fallback would fail.
func TestSearchQRDBVector_QUICReachesHTTP3(t *testing.T) {
	var seen sync.Map
	cert := h3BarrierTestCert(t)
	mux := http.NewServeMux()
	mux.Handle("/", qvecStubHandler(t, "Bearer t-1670", 3, &seen))
	addr := startUDPOnlyHTTP3Server(t, cert, mux)
	roots := x509.NewCertPool()
	roots.AddCert(cert.Leaf)
	c, err := NewClient(addr,
		WithQUIC(),
		WithTLSConfig(&tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}),
		WithAuthToken("t-1670"),
	)
	if err != nil {
		t.Fatalf("NewClient over QUIC: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	vc, err := c.Search().QRDBVector()
	if err != nil {
		t.Fatalf("Search().QRDBVector(): %v", err)
	}
	storeAndSearchQVec(t, vc, &seen)
}

// tenantVectorStub records the go-qrdb tenant each DeleteVector runs as.
type tenantVectorStub struct {
	qrdbservice.VectorServicer
	mu      sync.Mutex
	tenants []string
}

func (s *tenantVectorStub) DeleteVector(ctx context.Context, _ *qrdbservice.DeleteVectorRequest) (*qrdbservice.DeleteVectorResponse, error) {
	id, _ := qrdbsdk.TenantFromContext(ctx)
	s.mu.Lock()
	s.tenants = append(s.tenants, id)
	s.mu.Unlock()
	return &qrdbservice.DeleteVectorResponse{Success: true}, nil
}

func (s *tenantVectorStub) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.tenants...)
}

// embeddedTenantVector returns an embedded vector handle over stub, built
// with WithTenant(tenant) when tenant is not empty.
func embeddedTenantVector(t *testing.T, stub *tenantVectorStub, tenant string) QRDBVectorClient {
	t.Helper()
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: stubKVService{}, Admin: stubAdminService{}, Vector: stub})
	if tenant != "" {
		if err := WithTenant(tenant)(c.opts); err != nil {
			t.Fatalf("WithTenant: %v", err)
		}
	}
	t.Cleanup(func() { _ = c.Close() })
	vc, err := c.Search().QRDBVector()
	if err != nil {
		t.Fatalf("Search().QRDBVector(): %v", err)
	}
	return vc
}

// TestSearchQRDBVector_EmbeddedUsesConfiguredTenant pins that an embedded
// call on a plain context acts for the WithTenant tenant, and that a call
// whose context binds one tenant acts for that one.
func TestSearchQRDBVector_EmbeddedUsesConfiguredTenant(t *testing.T) {
	stub := &tenantVectorStub{}
	vc := embeddedTenantVector(t, stub, "acme")
	req := &qrdbtransport.DeleteVectorRequest{Namespace: "n", ID: 1}
	if _, err := vc.DeleteVector(context.Background(), req); err != nil {
		t.Fatalf("DeleteVector on a plain context: %v", err)
	}
	if _, err := vc.DeleteVector(transport.ContextWithTenant(context.Background(), "acme"), req); err != nil {
		t.Fatalf("DeleteVector on a context naming the same tenant: %v", err)
	}
	if got, want := strings.Join(stub.seen(), ","), "acme,acme"; got != want {
		t.Errorf("tenants the servicer ran as: got %q, want %q", got, want)
	}
}

// TestSearchQRDBVector_EmbeddedConflictingTenantRefused pins that an embedded
// call whose context names a tenant other than one it already binds, or
// carries an authenticated identity without a tenant, is refused as
// forbidden on every verb and never reaches the servicer.
func TestSearchQRDBVector_EmbeddedConflictingTenantRefused(t *testing.T) {
	for name, ctx := range map[string]context.Context{
		"go-qrdb and SDK bindings disagree": transport.ContextWithTenant(
			qrdbsdk.ContextWithTenant(context.Background(), "acme"), "other"),
		"identity names another tenant": qrdbsdk.WithIdentity(
			transport.ContextWithTenant(context.Background(), "acme"),
			&qrdbsdk.Identity{Subject: "u", TenantID: "other"}),
		"identity without a tenant": qrdbsdk.WithIdentity(
			transport.ContextWithTenant(context.Background(), "acme"),
			&qrdbsdk.Identity{Subject: "u"}),
	} {
		t.Run(name, func(t *testing.T) {
			stub := &tenantVectorStub{}
			vc := embeddedTenantVector(t, stub, "acme")
			for _, verb := range everyQVecCall(ctx, vc) {
				if err := verb.call(); !sdkerrors.IsForbidden(err) {
					t.Errorf("%s: got %T: %v, want Forbidden", verb.name, err, err)
				}
			}
			if got := stub.seen(); len(got) != 0 {
				t.Errorf("calls that reached the servicer: %q, want none", got)
			}
		})
	}
}

// TestSearchQRDBVector_EmbeddedNoTenantRefused pins that an embedded call
// with neither a WithTenant tenant nor a tenant on its context is refused as
// invalid input on every verb and never reaches the servicer.
func TestSearchQRDBVector_EmbeddedNoTenantRefused(t *testing.T) {
	stub := &tenantVectorStub{}
	vc := embeddedTenantVector(t, stub, "")
	for _, verb := range everyQVecCall(context.Background(), vc) {
		if err := verb.call(); !sdkerrors.IsInvalidInput(err) {
			t.Errorf("%s: got %T: %v, want InvalidInput", verb.name, err, err)
		}
	}
	if got := stub.seen(); len(got) != 0 {
		t.Errorf("calls that reached the servicer: %q, want none", got)
	}
}

// subjectCtx returns a context carrying an authenticated QuicBaaS subject
// with the given tenant (none when tenant is empty).
func subjectCtx(parent context.Context, tenant string) context.Context {
	return qbauth.SubjectIntoContext(parent, interfaces.Subject{ID: "u-1670", TenantID: tenant, Authenticated: true})
}

// TestSearchQRDBVector_EmbeddedTenantlessSubjectRefused pins that an
// authenticated QuicBaaS subject without a tenant never inherits the
// client's WithTenant default, the system tenant included: every verb is
// refused as forbidden and none reaches the servicer.
func TestSearchQRDBVector_EmbeddedTenantlessSubjectRefused(t *testing.T) {
	for _, tenant := range []string{"acme", "system", ""} {
		t.Run("WithTenant="+tenant, func(t *testing.T) {
			stub := &tenantVectorStub{}
			vc := embeddedTenantVector(t, stub, tenant)
			for _, verb := range everyQVecCall(subjectCtx(context.Background(), ""), vc) {
				if err := verb.call(); !sdkerrors.IsForbidden(err) {
					t.Errorf("%s: got %T: %v, want Forbidden", verb.name, err, err)
				}
			}
			if got := stub.seen(); len(got) != 0 {
				t.Errorf("calls that reached the servicer: %q, want none", got)
			}
		})
	}
}

// TestSearchQRDBVector_EmbeddedSubjectTenant pins that an authenticated
// QuicBaaS subject's tenant is the tenant the call acts for, with or without
// a WithTenant default; that a tenantless subject on a call that binds its
// tenant itself acts for that binding; and that a subject whose tenant
// differs from the call's binding is refused as forbidden.
func TestSearchQRDBVector_EmbeddedSubjectTenant(t *testing.T) {
	req := &qrdbtransport.DeleteVectorRequest{Namespace: "n", ID: 1}
	for _, tc := range []struct {
		name, def string
		ctx       context.Context
		want      string
	}{
		{"subject tenant, no default", "", subjectCtx(context.Background(), "globex"), "globex"},
		{"subject tenant over the default", "acme", subjectCtx(context.Background(), "globex"), "globex"},
		{"subject and binding agree", "acme", subjectCtx(transport.ContextWithTenant(context.Background(), "globex"), "globex"), "globex"},
		{"tenantless subject, call binds its tenant", "acme", subjectCtx(qrdbsdk.ContextWithTenant(context.Background(), "globex"), ""), "globex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &tenantVectorStub{}
			vc := embeddedTenantVector(t, stub, tc.def)
			if _, err := vc.DeleteVector(tc.ctx, req); err != nil {
				t.Fatalf("DeleteVector: %v", err)
			}
			if got := strings.Join(stub.seen(), ","); got != tc.want {
				t.Errorf("tenants the servicer ran as: got %q, want %q", got, tc.want)
			}
		})
	}
	for name, ctx := range map[string]context.Context{
		"subject and SDK binding disagree":     subjectCtx(transport.ContextWithTenant(context.Background(), "acme"), "globex"),
		"subject and go-qrdb binding disagree": subjectCtx(qrdbsdk.ContextWithTenant(context.Background(), "acme"), "globex"),
		"subject and identity disagree": subjectCtx(qrdbsdk.WithIdentity(context.Background(),
			&qrdbsdk.Identity{Subject: "u", TenantID: "acme"}), "globex"),
	} {
		t.Run(name, func(t *testing.T) {
			stub := &tenantVectorStub{}
			vc := embeddedTenantVector(t, stub, "acme")
			for _, verb := range everyQVecCall(ctx, vc) {
				if err := verb.call(); !sdkerrors.IsForbidden(err) {
					t.Errorf("%s: got %T: %v, want Forbidden", verb.name, err, err)
				}
			}
			if got := stub.seen(); len(got) != 0 {
				t.Errorf("calls that reached the servicer: %q, want none", got)
			}
		})
	}
}

// TestSearchQRDBVector_EmbeddedClosedBeforeTenant pins that a handle used
// after Client.Close() reports *transport.ClosedError on every verb even
// when its context would be refused for its tenant: a plain context on a
// client without a default, conflicting bindings, and a tenantless subject.
func TestSearchQRDBVector_EmbeddedClosedBeforeTenant(t *testing.T) {
	stub := &tenantVectorStub{}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: stubKVService{}, Admin: stubAdminService{}, Vector: stub})
	vc, err := c.Search().QRDBVector()
	if err != nil {
		t.Fatalf("Search().QRDBVector(): %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for name, ctx := range map[string]context.Context{
		"plain context": context.Background(),
		"conflicting bindings": transport.ContextWithTenant(
			qrdbsdk.ContextWithTenant(context.Background(), "acme"), "other"),
		"tenantless subject": subjectCtx(context.Background(), ""),
	} {
		for _, verb := range everyQVecCall(ctx, vc) {
			if err := verb.call(); !errors.As(err, new(*qrdbtransport.ClosedError)) {
				t.Errorf("%s, %s after Close: got %T: %v, want a *transport.ClosedError", name, verb.name, err, err)
			}
		}
	}
	if got := stub.seen(); len(got) != 0 {
		t.Errorf("calls that reached the servicer: %q, want none", got)
	}
}

// TestSearchQRDBVector_GRPC_ReplacesCallerBearer pins that a context already
// carrying another session's bearer sends only the configured one, keeps its
// other metadata, and is itself left unchanged.
func TestSearchQRDBVector_GRPC_ReplacesCallerBearer(t *testing.T) {
	addr, rec := startQTSRecorder(t)
	vc, err := newQTSGRPCClient(t, addr, WithAuthToken("t-1670")).Search().QRDBVector()
	if err != nil {
		t.Fatalf("QRDBVector: %v", err)
	}
	ctx := metadata.AppendToOutgoingContext(context.Background(),
		"authorization", "Bearer other-session", "x-request-id", "r-1")
	for _, verb := range everyQVecCall(ctx, vc) {
		before := len(rec.snapshot())
		if err := verb.call(); err == nil {
			t.Errorf("%s against the recorder succeeded, want Unimplemented", verb.name)
		}
		calls := rec.snapshot()[before:]
		if len(calls) == 0 {
			t.Errorf("%s reached no RPC", verb.name)
		}
		for _, call := range calls {
			if got := strings.Join(call.auth, ","); got != "Bearer t-1670" {
				t.Errorf("%s authorization = %q, want only %q", call.method, got, "Bearer t-1670")
			}
		}
	}
	md, _ := metadata.FromOutgoingContext(ctx)
	if got := strings.Join(md.Get("authorization"), ","); got != "Bearer other-session" {
		t.Errorf("caller's context authorization = %q, want it unchanged", got)
	}
}

// mdVectorStub records the outgoing metadata of each GetVector.
type mdVectorStub struct {
	qrdbtransport.VectorClient
	md metadata.MD
}

func (s *mdVectorStub) GetVector(ctx context.Context, _ *qrdbtransport.GetVectorRequest) (*qrdbtransport.GetVectorResponse, error) {
	s.md, _ = metadata.FromOutgoingContext(ctx)
	return &qrdbtransport.GetVectorResponse{}, nil
}

// TestQRDBVectorBearer_KeepsOtherMetadata pins that the bearer wrapper sets
// exactly one authorization value and forwards every other key.
func TestQRDBVectorBearer_KeepsOtherMetadata(t *testing.T) {
	stub := &mdVectorStub{}
	ctx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs(
		"authorization", "Bearer other-session", "x-request-id", "r-1"))
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer appended", "x-trace", "t-1")
	if _, err := newQRDBVectorBearer(stub, "t-1670").GetVector(ctx, &qrdbtransport.GetVectorRequest{}); err != nil {
		t.Fatalf("GetVector: %v", err)
	}
	if got := strings.Join(stub.md.Get("authorization"), ","); got != "Bearer t-1670" {
		t.Errorf("authorization = %q, want only %q", got, "Bearer t-1670")
	}
	for key, want := range map[string]string{"x-request-id": "r-1", "x-trace": "t-1"} {
		if got := strings.Join(stub.md.Get(key), ","); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	md, _ := metadata.FromOutgoingContext(ctx)
	if got := strings.Join(md.Get("authorization"), ","); got != "Bearer other-session,Bearer appended" {
		t.Errorf("caller's context authorization = %q, want it unchanged", got)
	}
}

// TestSearchQRDBVector_NewClientWithTransport pins that a transport installed
// by NewClientWithTransport serves the vector verbs through its own adapter
// when it is REST or MCP, and is refused before any go-qrdb sub-client is
// built when it has none.
func TestSearchQRDBVector_NewClientWithTransport(t *testing.T) {
	t.Run("rest", func(t *testing.T) {
		var seen sync.Map
		srv := httptest.NewTLSServer(qvecStubHandler(t, "", 1, &seen))
		t.Cleanup(srv.Close)
		rt, err := rest.New(&transport.Config{Address: srv.URL, TLSConfig: stubTLSConfig(t, srv)})
		if err != nil {
			t.Fatalf("rest.New: %v", err)
		}
		c := NewClientWithTransport(rt)
		t.Cleanup(func() { _ = c.Close() })
		vc, err := c.Search().QRDBVector()
		if err != nil {
			t.Fatalf("QRDBVector: %v", err)
		}
		if _, ok := vc.(*rest.QRDBVectorClient); !ok {
			t.Errorf("client is %T, want *rest.QRDBVectorClient", vc)
		}
		storeAndSearchQVec(t, vc, &seen)
	})
	t.Run("mcp", func(t *testing.T) {
		mt, err := mcp.New(&transport.Config{Address: "https://127.0.0.1:1"})
		if err != nil {
			t.Fatalf("mcp.New: %v", err)
		}
		c := NewClientWithTransport(mt)
		t.Cleanup(func() { _ = c.Close() })
		vc, err := c.Search().QRDBVector()
		if err != nil {
			t.Fatalf("QRDBVector: %v", err)
		}
		if _, ok := vc.(*mcp.QRDBVectorClient); !ok {
			t.Errorf("client is %T, want *mcp.QRDBVectorClient", vc)
		}
	})
	t.Run("addressless injected transport", func(t *testing.T) {
		c := NewClientWithTransport(&sshRecordingTransport{})
		t.Cleanup(func() { _ = c.Close() })
		vc, err := c.Search().QRDBVector()
		if !sdkerrors.IsInvalidInput(err) {
			t.Errorf("want InvalidInput, got %T: %v", err, err)
		}
		if vc != nil {
			t.Errorf("want a nil client with the error, got %T", vc)
		}
		if inner, ok := c.(*client); !ok {
			t.Errorf("client is %T, want *client", c)
		} else if inner.qrdb.client != nil {
			t.Errorf("a go-qrdb sub-client was built for the injected transport")
		}
	})
}
